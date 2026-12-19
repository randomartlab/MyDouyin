// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"math"
	"sort"
	"time"
	"unicode/utf8"
)

const (
	defaultChapterPollInterval   = 150 * time.Millisecond
	timelineMaxShortFirstParaGap = 20 * time.Second
	timelineShortFirstParaRunes  = 80
	timelineRuneWeightBias       = 4
)

// ChapterAudio describes a resolved whole-chapter audio stream ready for
// playback through a ChapterPlayer.
type ChapterAudio struct {
	StreamURL   string
	BackupURL   string
	DecryptKey  []byte
	Headers     map[string]string
	Duration    time.Duration
	Loudness    float64
	Peak        float64
	ToneID      int64
	ToneLabel   string
	ParaStartMS map[int]int64
}

// ChapterAudioSource resolves a chapter into a playable whole-chapter audio
// stream for the requested tone.
type ChapterAudioSource interface {
	ID() string
	ResolveChapter(ctx context.Context, ch ChapterInput, toneID int64) (ChapterAudio, error)
}

// ChapterPlayer abstracts a streaming whole-chapter audio player (such as
// media.Music) so Engine stays pure Go and independently testable.
type ChapterPlayer interface {
	Play()
	Pause()
	Close()
	Seek(at time.Duration)
	SetSpeed(rate float64)
	SetVolume(v float64)
	Position() time.Duration
	Duration() time.Duration
	Ended() bool
	Err() error
}

// ChapterPlayerFactory opens a paused ChapterPlayer for audio.
type ChapterPlayerFactory func(ctx context.Context, audio ChapterAudio) (ChapterPlayer, error)

type timelineEntry struct {
	paraIdx int
	start   time.Duration
}

// ChapterTimeline maps speakable chapter paragraph indices to audio offsets
// and vice versa. It is immutable after construction.
type ChapterTimeline struct {
	entries  []timelineEntry
	duration time.Duration
	exact    bool
}

type speakablePara struct {
	idx    int
	runes  int
	weight float64
}

// NewChapterTimeline builds a monotonic timeline over all speakable paragraphs
// in paragraphs. It uses paraStartMS when plausibly aligned to this chapter's
// AI audio and falls back to a deterministic rune-weighted timeline otherwise.
func NewChapterTimeline(paragraphs []string, duration time.Duration, paraStartMS map[int]int64) ChapterTimeline {
	if duration < 0 {
		duration = 0
	}
	speakable := make([]speakablePara, 0, len(paragraphs))
	for i, p := range paragraphs {
		norm := NormalizeText(p)
		if norm == "" {
			continue
		}
		rc := utf8.RuneCountInString(norm)
		speakable = append(speakable, speakablePara{
			idx:    i,
			runes:  rc,
			weight: float64(rc + timelineRuneWeightBias),
		})
	}
	if len(speakable) == 0 {
		return ChapterTimeline{duration: duration}
	}

	if starts, ok := alignedTimelineStarts(speakable, duration, paraStartMS); ok {
		entries := make([]timelineEntry, len(speakable))
		for k, sp := range speakable {
			entries[k] = timelineEntry{paraIdx: sp.idx, start: starts[k]}
		}
		return ChapterTimeline{
			entries:  entries,
			duration: duration,
			exact:    true,
		}
	}

	return ChapterTimeline{
		entries:  weightedTimelineEntries(speakable, duration),
		duration: duration,
		exact:    false,
	}
}

func alignedTimelineStarts(speakable []speakablePara, duration time.Duration, paraStartMS map[int]int64) ([]time.Duration, bool) {
	if duration <= 0 || len(paraStartMS) < 2 {
		return nil, false
	}

	type mappedPoint struct {
		pos   int
		start time.Duration
	}
	mapped := make([]mappedPoint, 0, len(speakable))
	var prev time.Duration
	for k, sp := range speakable {
		ms, ok := paraStartMS[sp.idx]
		if !ok {
			continue
		}
		if ms < 0 {
			return nil, false
		}
		st := time.Duration(ms) * time.Millisecond
		if st >= duration {
			return nil, false
		}
		if len(mapped) > 0 && st < prev {
			return nil, false
		}
		prev = st
		mapped = append(mapped, mappedPoint{pos: k, start: st})
	}
	if len(mapped) < 2 {
		return nil, false
	}

	// Reject timestamps distorted by human-narrated audiobook intro jingles.
	if len(speakable) >= 2 && mapped[0].pos == 0 && mapped[1].pos == 1 {
		s0, s1 := mapped[0].start, mapped[1].start
		if speakable[0].runes < timelineShortFirstParaRunes && s1-s0 > timelineMaxShortFirstParaGap {
			return nil, false
		}
		if len(speakable) >= 6 && s1 > duration/3 {
			return nil, false
		}
	}

	starts := make([]time.Duration, len(speakable))
	for _, mp := range mapped {
		starts[mp.pos] = mp.start
	}

	// Interpolate unmapped prefix before the first mapped paragraph.
	if first := mapped[0]; first.pos > 0 {
		interpolateRange(starts, speakable, 0, first.pos, 0, first.start, true)
	}

	// Interpolate unmapped gaps between consecutive mapped paragraphs.
	for i := 0; i < len(mapped)-1; i++ {
		left, right := mapped[i], mapped[i+1]
		if right.pos > left.pos+1 {
			interpolateRange(starts, speakable, left.pos, right.pos, left.start, right.start, false)
		}
	}

	// Interpolate unmapped suffix after the last mapped paragraph.
	if last := mapped[len(mapped)-1]; last.pos < len(speakable)-1 {
		interpolateRange(starts, speakable, last.pos, len(speakable), last.start, duration, false)
	}

	return starts, true
}

func interpolateRange(starts []time.Duration, speakable []speakablePara, from, to int, startAt, endAt time.Duration, includeFrom bool) {
	span := endAt - startAt
	if span < 0 {
		span = 0
	}
	totalW := 0.0
	for k := from; k < to; k++ {
		totalW += speakable[k].weight
	}
	if totalW <= 0 {
		for k := from; k < to; k++ {
			if k == from && !includeFrom {
				continue
			}
			starts[k] = startAt
		}
		return
	}
	cum := 0.0
	for k := from; k < to; k++ {
		if k > from || includeFrom {
			offset := time.Duration(math.Round(float64(span) * cum / totalW))
			at := startAt + offset
			if at > endAt {
				at = endAt
			}
			starts[k] = at
		}
		cum += speakable[k].weight
	}
}

func weightedTimelineEntries(speakable []speakablePara, duration time.Duration) []timelineEntry {
	entries := make([]timelineEntry, len(speakable))
	totalW := 0.0
	for _, sp := range speakable {
		totalW += sp.weight
	}
	cum := 0.0
	for k, sp := range speakable {
		var st time.Duration
		if k > 0 && duration > 0 && totalW > 0 {
			st = time.Duration(math.Round(float64(duration) * cum / totalW))
			if st > duration {
				st = duration
			}
		}
		entries[k] = timelineEntry{paraIdx: sp.idx, start: st}
		cum += sp.weight
	}
	return entries
}

// StartOf returns the audio start offset for paraIdx, or the nearest speakable
// paragraph when paraIdx is non-speakable or out of range. Returns 0 when empty.
func (t ChapterTimeline) StartOf(paraIdx int) time.Duration {
	if len(t.entries) == 0 {
		return 0
	}
	i := sort.Search(len(t.entries), func(k int) bool {
		return t.entries[k].paraIdx >= paraIdx
	})
	if i == 0 {
		return t.entries[0].start
	}
	if i >= len(t.entries) {
		return t.entries[len(t.entries)-1].start
	}
	if t.entries[i].paraIdx == paraIdx {
		return t.entries[i].start
	}
	prev := t.entries[i-1]
	next := t.entries[i]
	if next.paraIdx-paraIdx <= paraIdx-prev.paraIdx {
		return next.start
	}
	return prev.start
}

// ParaAt returns the active speakable paragraph index at playback position pos,
// clamped to the first and last speakable paragraphs.
func (t ChapterTimeline) ParaAt(pos time.Duration) int {
	if len(t.entries) == 0 {
		return 0
	}
	if pos <= t.entries[0].start {
		return t.entries[0].paraIdx
	}
	idx := sort.Search(len(t.entries), func(k int) bool {
		return t.entries[k].start > pos
	}) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(t.entries) {
		idx = len(t.entries) - 1
	}
	return t.entries[idx].paraIdx
}
