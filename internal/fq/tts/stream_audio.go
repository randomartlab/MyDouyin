// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	StreamFallbackAuth  = "auth"
	StreamFallbackGate  = "gate"
	StreamFallbackError = "error"
)

const (
	defaultStreamReqGap = 500 * time.Millisecond
	maxStreamReqGap     = 5 * time.Second
)

// StreamSegment is one synthesized audio segment from a streaming TTS session.
type StreamSegment struct {
	PartNo        int
	SentenceIndex int
	URL           string
	Duration      time.Duration
	ParaIndex     int
	HasParaIndex  bool
	Text          string
}

// StreamBatch is one paginated poll response from a streaming TTS source.
type StreamBatch struct {
	TaskID               string
	ToneID               int64
	ToneLabel            string
	OffAudio             *ChapterAudio
	Segments             []StreamSegment
	DecryptKey           []byte
	IsEnd                bool
	ReqGap               time.Duration
	PredictTotalDuration time.Duration
	StartSentenceIndex   int
}

// StreamAudioSource fetches paginated streaming TTS batches for a chapter.
type StreamAudioSource interface {
	ID() string
	FetchBatch(ctx context.Context, ch ChapterInput, toneID int64, taskID string) (StreamBatch, error)
}

// StreamFallbackReasonError is optionally implemented by errors returned from
// StreamAudioSource.FetchBatch to tell callers why streaming fell back
// ("auth", "gate", or "error").
type StreamFallbackReasonError interface {
	error
	StreamFallbackReason() string
}

func clampStreamGap(gap time.Duration) time.Duration {
	if gap <= 0 {
		return defaultStreamReqGap
	}
	if gap > maxStreamReqGap {
		return maxStreamReqGap
	}
	return gap
}

func streamFallbackReason(err error) string {
	var rerr StreamFallbackReasonError
	if errors.As(err, &rerr) {
		if reason := strings.TrimSpace(rerr.StreamFallbackReason()); reason != "" {
			return reason
		}
	}
	return StreamFallbackError
}

func streamSegmentKey(seg StreamSegment) (string, bool) {
	u := strings.TrimSpace(seg.URL)
	if u == "" {
		return "", false
	}
	if seg.PartNo > 0 || seg.SentenceIndex > 0 {
		return fmt.Sprintf("p:%d:%d", seg.PartNo, seg.SentenceIndex), true
	}
	return "u:" + u, true
}

// streamQueue buffers deduplicated StreamSegments arriving from a background
// poller and broadcasts availability to concurrent readers (playback and
// 1-ahead pre-opening) via channel-close notification.
type streamQueue struct {
	mu           sync.Mutex
	notify       chan struct{}
	segments     []StreamSegment
	seen         map[string]struct{}
	decryptKey   []byte
	toneID       int64
	toneLabel    string
	predictTotal time.Duration
	isEnd        bool
	done         bool
	pollErr      error
}

func newStreamQueue(initial StreamBatch) *streamQueue {
	q := &streamQueue{
		notify: make(chan struct{}),
		seen:   make(map[string]struct{}),
	}
	q.appendBatch(initial)
	if initial.IsEnd || strings.TrimSpace(initial.TaskID) == "" {
		q.finish(nil)
	}
	return q
}

func (q *streamQueue) signalLocked() {
	close(q.notify)
	q.notify = make(chan struct{})
}

func (q *streamQueue) appendBatch(b StreamBatch) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(b.DecryptKey) > 0 && len(q.decryptKey) == 0 {
		q.decryptKey = append([]byte(nil), b.DecryptKey...)
	}
	if b.ToneID > 0 && q.toneID == 0 {
		q.toneID = b.ToneID
	}
	if b.ToneLabel != "" && q.toneLabel == "" {
		q.toneLabel = b.ToneLabel
	}
	if b.PredictTotalDuration > q.predictTotal {
		q.predictTotal = b.PredictTotalDuration
	}

	for _, seg := range b.Segments {
		seg.URL = strings.TrimSpace(seg.URL)
		key, ok := streamSegmentKey(seg)
		if !ok {
			continue
		}
		if _, dup := q.seen[key]; dup {
			continue
		}
		q.seen[key] = struct{}{}
		if seg.Duration < 0 {
			seg.Duration = 0
		}
		q.segments = append(q.segments, seg)
	}
	if b.IsEnd {
		q.isEnd = true
		q.done = true
	}
	q.signalLocked()
}

func (q *streamQueue) finish(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if !q.done {
		q.done = true
		if err != nil && q.pollErr == nil {
			q.pollErr = err
		}
		q.signalLocked()
	}
}

func (q *streamQueue) waitForIndex(ctx context.Context, idx int) (StreamSegment, bool, error) {
	if idx < 0 {
		return StreamSegment{}, false, nil
	}
	for {
		q.mu.Lock()
		if idx < len(q.segments) {
			seg := q.segments[idx]
			q.mu.Unlock()
			return seg, true, nil
		}
		if q.done {
			err := q.pollErr
			q.mu.Unlock()
			return StreamSegment{}, false, err
		}
		waitCh := q.notify
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return StreamSegment{}, false, ctx.Err()
		case <-waitCh:
		}
	}
}

func (q *streamQueue) waitForIndexOrJump(ctx context.Context, idx int, jumpCh <-chan int) (seg StreamSegment, ok bool, jumpedTo int, jumped bool, err error) {
	if idx < 0 {
		return StreamSegment{}, false, 0, false, nil
	}
	for {
		q.mu.Lock()
		if idx < len(q.segments) {
			s := q.segments[idx]
			q.mu.Unlock()
			return s, true, 0, false, nil
		}
		if q.done {
			perr := q.pollErr
			q.mu.Unlock()
			return StreamSegment{}, false, 0, false, perr
		}
		waitCh := q.notify
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return StreamSegment{}, false, 0, false, ctx.Err()
		case target := <-jumpCh:
			return StreamSegment{}, false, target, true, nil
		case <-waitCh:
		}
	}
}

func (q *streamQueue) waitForStartIndex(ctx context.Context, startSentenceIdx, startPara int) (int, bool, error) {
	for {
		q.mu.Lock()
		if startSentenceIdx > 0 {
			for i, seg := range q.segments {
				if seg.SentenceIndex >= startSentenceIdx {
					q.mu.Unlock()
					return i, true, nil
				}
			}
			if q.done {
				if len(q.segments) > 0 {
					q.mu.Unlock()
					return 0, true, nil
				}
				err := q.pollErr
				q.mu.Unlock()
				return 0, false, err
			}
		} else if startPara > 0 {
			if len(q.segments) > 0 {
				hasPara := false
				for i, seg := range q.segments {
					if !seg.HasParaIndex {
						continue
					}
					hasPara = true
					if seg.ParaIndex >= startPara {
						q.mu.Unlock()
						return i, true, nil
					}
				}
				if !hasPara {
					q.mu.Unlock()
					return 0, true, nil
				}
				if q.done {
					last := len(q.segments) - 1
					q.mu.Unlock()
					return last, true, nil
				}
			} else if q.done {
				err := q.pollErr
				q.mu.Unlock()
				return 0, false, err
			}
		} else {
			if len(q.segments) > 0 {
				q.mu.Unlock()
				return 0, true, nil
			}
			if q.done {
				err := q.pollErr
				q.mu.Unlock()
				return 0, false, err
			}
		}
		waitCh := q.notify
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return 0, false, ctx.Err()
		case <-waitCh:
		}
	}
}

func (q *streamQueue) findIndexForPara(paraIdx int) (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, seg := range q.segments {
		if seg.HasParaIndex && seg.ParaIndex >= paraIdx {
			return i, true
		}
	}
	return -1, false
}

func (q *streamQueue) findIndexForStep(targetPara, delta, curSeg int) (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	n := len(q.segments)
	if n == 0 {
		return -1, false
	}

	hasPara := false
	for i, seg := range q.segments {
		if !seg.HasParaIndex {
			continue
		}
		hasPara = true
		if seg.ParaIndex == targetPara {
			return i, true
		}
	}
	if !hasPara {
		idx := curSeg + delta
		if idx < 0 {
			idx = 0
		}
		if idx >= n {
			idx = n - 1
		}
		return idx, true
	}

	if delta > 0 {
		for i, seg := range q.segments {
			if seg.HasParaIndex && seg.ParaIndex >= targetPara {
				return i, true
			}
		}
		return n - 1, true
	}

	// Stepping backward when targetPara has no exact segment: jump to the start
	// of the nearest preceding mapped paragraph.
	lastBefore := -1
	lastPara := -1
	for i, seg := range q.segments {
		if seg.HasParaIndex && seg.ParaIndex <= targetPara {
			if seg.ParaIndex != lastPara {
				lastPara = seg.ParaIndex
				lastBefore = i
			}
		}
	}
	if lastBefore >= 0 {
		return lastBefore, true
	}
	return 0, true
}

func (q *streamQueue) findIndexForOffset(at time.Duration) (idx int, segPara int, hasPara bool, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.segments) == 0 {
		return 0, 0, false, false
	}
	var acc time.Duration
	for i, seg := range q.segments {
		next := acc + seg.Duration
		if at < next || i == len(q.segments)-1 {
			return i, seg.ParaIndex, seg.HasParaIndex, true
		}
		acc = next
	}
	last := q.segments[len(q.segments)-1]
	return len(q.segments) - 1, last.ParaIndex, last.HasParaIndex, true
}

func (q *streamQueue) prefixDuration(idx int) time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	var sum time.Duration
	limit := idx
	if limit > len(q.segments) {
		limit = len(q.segments)
	}
	for i := 0; i < limit; i++ {
		if q.segments[i].Duration > 0 {
			sum += q.segments[i].Duration
		}
	}
	return sum
}

func (q *streamQueue) totalDuration() time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	var sum time.Duration
	for _, seg := range q.segments {
		if seg.Duration > 0 {
			sum += seg.Duration
		}
	}
	if q.predictTotal > sum {
		return q.predictTotal
	}
	return sum
}

func (q *streamQueue) updateSegmentDuration(idx int, dur time.Duration) {
	if dur <= 0 {
		return
	}
	q.mu.Lock()
	if idx >= 0 && idx < len(q.segments) && q.segments[idx].Duration <= 0 {
		q.segments[idx].Duration = dur
	}
	q.mu.Unlock()
}

func (q *streamQueue) status() (count int, done bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.segments), q.done
}

func (q *streamQueue) meta() (toneID int64, toneLabel string, decryptKey []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.toneID, q.toneLabel, q.decryptKey
}

func segmentToChapterAudio(seg StreamSegment, decryptKey []byte, toneID int64, toneLabel string) ChapterAudio {
	return ChapterAudio{
		StreamURL:  seg.URL,
		DecryptKey: decryptKey,
		Duration:   seg.Duration,
		ToneID:     toneID,
		ToneLabel:  toneLabel,
	}
}
