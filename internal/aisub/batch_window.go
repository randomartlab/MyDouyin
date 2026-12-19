package aisub

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"douyin/internal/media"
)

const (
	batchRate                = media.SubtitleSampleRate
	batchTick                = time.Second / batchRate
	batchSegmentCore         = 28 * batchRate
	batchTextCore            = 30 * batchRate
	batchDeepSeekCore        = 120 * batchRate
	batchDeepSeekPauseSearch = 5 * batchRate
	batchContext             = batchRate
	batchBufferLimit         = 128 * batchRate
	// Reserve room for a read result and SubtitleAudio's prior read result.
	batchReadLimit  = (batchBufferLimit - batchDeepSeekCore) / 2
	batchQuietFrame = batchRate / 20
	batchQuietMin   = 1200 * batchRate / 1000
	batchQuietGuard = 350 * batchRate / 1000
)

var (
	errBatchRead  = errors.New("无法读取视频音频，请检查音轨或播放连接")
	errBatchClock = errors.New("音频读取未返回连续的媒体时间")
	errBatchEOF   = errors.New("音频提前结束，已保留处理完成的部分")
)

// batchWindows keeps the short overlap and lookahead locally, so each decoder
// read starts exactly where the previous read ended.
type batchWindows struct {
	audio subtitleAudio
	base  time.Duration
	pcm   []int16
	eof   bool
}

func newBatchWindows(audio subtitleAudio, from, to time.Duration) batchWindows {
	return newBatchWindowsWithCapacity(audio, from, to, batchTextCore)
}

func newBatchWindowsWithCapacity(audio subtitleAudio, from, to time.Duration, capacity int) batchWindows {
	return batchWindows{audio: audio, base: from, pcm: make([]int16, 0, min(capacity, int((to-from)/batchTick)))}
}

func (w *batchWindows) fill(ctx context.Context, from, to time.Duration) error {
	if used := int((from - w.base) / batchTick); used > 0 {
		w.pcm = w.pcm[:copy(w.pcm, w.pcm[used:])]
		w.base = from
	}
	for !w.eof {
		at := w.end()
		if at >= to {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(int((to-at)/batchTick), batchReadLimit, cap(w.pcm)-len(w.pcm))
		readCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		chunk, err := w.audio.Read(readCtx, at, time.Duration(n)*batchTick)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.eof = errors.Is(err, io.EOF)
		if err != nil && !w.eof {
			return errBatchRead
		}
		if len(chunk.Samples) == 0 && w.eof {
			break
		}
		if len(chunk.Samples) == 0 || len(chunk.Samples) > n || chunk.Start != at || chunk.End != at+time.Duration(len(chunk.Samples))*batchTick {
			return errBatchClock
		}
		w.pcm = append(w.pcm, chunk.Samples...)
	}
	return nil
}

func (w *batchWindows) end() time.Duration {
	return w.base + time.Duration(len(w.pcm))*batchTick
}

func (w *batchWindows) interval(from, to time.Duration) []int16 {
	return w.pcm[(from-w.base)/batchTick : (to-w.base)/batchTick]
}

// textCoreSamples chooses the latest start of a confirmed quiet run within the
// final two seconds. It never omits the samples after the cut.
func textCoreSamples(pcm []int16) int {
	const quietCut = 300 * batchRate / 1000
	cut, run := len(pcm), 0
	for from := max(0, len(pcm)-2*batchRate); from+batchQuietFrame <= len(pcm); from += batchQuietFrame {
		if !quietBatchFrame(pcm[from : from+batchQuietFrame]) {
			run = 0
			continue
		}
		run += batchQuietFrame
		if run == quietCut {
			cut = from + batchQuietFrame - run
		}
	}
	return cut
}

// deepSeekCoreSamples cuts in the middle of a confirmed pause near the
// upload limit. The remaining samples stay in the window for the next call.
func deepSeekCoreSamples(pcm []int16) int {
	const pause = 300 * batchRate / 1000
	cut, run := len(pcm), 0
	for from := max(0, len(pcm)-batchDeepSeekPauseSearch); from+batchQuietFrame <= len(pcm); from += batchQuietFrame {
		if !quietBatchFrame(pcm[from : from+batchQuietFrame]) {
			run = 0
			continue
		}
		run += batchQuietFrame
		if run >= pause {
			cut = from + batchQuietFrame - run/2
		}
	}
	return cut
}

func quietBatchFrame(pcm []int16) bool {
	for _, v := range pcm {
		if v < -65 || v > 65 {
			return false
		}
	}
	return rms(pcm) <= 0.0005
}

func quietBatchEdge(pcm []int16, tail bool) int {
	n := 0
	for len(pcm) != 0 {
		size := min(batchQuietFrame, len(pcm))
		start := 0
		if tail {
			if remainder := len(pcm) % batchQuietFrame; remainder != 0 {
				size = remainder
			}
			start = len(pcm) - size
		}
		if !quietBatchFrame(pcm[start : start+size]) {
			break
		}
		n += size
		if tail {
			pcm = pcm[:start]
		} else {
			pcm = pcm[size:]
		}
	}
	return n
}

func trimBatchEdges(pcm []int16, cfg DigestEndpoint) (left, right int) {
	front := quietBatchEdge(pcm, false)
	if front == len(pcm) {
		return 0, 0
	}
	if front >= batchQuietMin {
		left = front - batchQuietGuard
	}
	if back := quietBatchEdge(pcm, true); back >= batchQuietMin {
		right = back - batchQuietGuard
	}
	minimum := int64(cfg.MinBilledSeconds) * 1000
	if digestBatchBilledMs(len(pcm)-left-right, cfg, minimum) >= digestBatchBilledMs(len(pcm), cfg, minimum) {
		return 0, 0
	}
	return left, right
}

func batchUploadMs(samples int) int64 {
	return int64((time.Duration(samples)*batchTick + time.Millisecond - 1) / time.Millisecond)
}

func batchCoreCues(reply transcription, upload, core BatchRange) []Cue {
	cues := reply.cues(media.SubtitlePCM{Start: upload.Start, End: upload.End})
	n := 0
	for _, cue := range cues {
		if cue.Start < core.End && cue.End > core.Start {
			cues[n] = cue
			n++
		}
	}
	return cues[:n]
}

// Only the immediately preceding core can contribute a duplicate. Preserve
// the winner's full time span, including time outside that core.
func mergeBatchCues(previous, current []Cue, prior, core BatchRange) (int, int) {
	const near = 1500 * time.Millisecond
	boundary := core.Start
	var matched []bool
	n := 0
	for _, cue := range current {
		keep := true
		if cue.Start <= boundary+near && cue.End >= boundary-near {
			var normalized string
			for i, old := range previous {
				if old.Text == "" || (matched != nil && matched[i]) || old.Start > boundary+near || old.End < boundary-near || old.Start >= cue.End || old.End <= cue.Start {
					continue
				}
				if normalized == "" {
					normalized = batchCueText(cue.Text)
				}
				if normalized != batchCueText(old.Text) {
					continue
				}
				newMid, newOverlap := batchCueRank(cue, core)
				oldMid, oldOverlap := batchCueRank(old, prior)
				if newMid && !oldMid || newMid == oldMid && newOverlap > oldOverlap {
					previous[i] = Cue{}
				} else {
					if matched == nil {
						matched = make([]bool, len(previous))
					}
					matched[i], keep = true, false
				}
				break
			}
		}
		if keep {
			current[n] = cue
			n++
		}
	}
	m := 0
	for _, cue := range previous {
		if cue.Text != "" {
			previous[m] = cue
			m++
		}
	}
	clear(previous[m:])
	return m, n
}

func batchCueText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func batchCueRank(cue Cue, core BatchRange) (bool, time.Duration) {
	mid := cue.Start + (cue.End-cue.Start)/2
	return mid >= core.Start && mid < core.End, min(cue.End, core.End) - max(cue.Start, core.Start)
}
