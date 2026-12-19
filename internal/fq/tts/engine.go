// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
)

// State is the observable snapshot emitted by Engine on each transition.
type State struct {
	Active               bool
	Playing              bool
	Paused               bool
	Loading              bool
	SourceID             string
	BookID               string
	ItemID               string
	ParaIdx              int
	TotalParas           int
	Speed                float64
	Volume               float64
	ChapterDone          bool
	ErrMsg               string
	UsingFallback        bool
	FallbackNotice       bool // true once when automatic fallback to system TTS triggers
	ChapterAudio         bool
	StreamTTS            bool
	StreamFallbackNotice bool   // true once when StreamSource falls back to ChapterSource
	StreamFallbackReason string // StreamFallbackAuth, StreamFallbackGate, StreamFallbackError, or ""
	Position             time.Duration
	Duration             time.Duration
	ToneID               int64
	ToneLabel            string
}

// EngineOptions configures an Engine instance.
type EngineOptions struct {
	Primary             Provider
	Fallback            Provider
	FallbackSystem      bool
	Voice               string
	FallbackVoice       string
	Format              string // preferred format ("wav" or "mp3")
	Cache               *Cache
	NewPlayer           PlayerFactory
	StreamSource        StreamAudioSource
	StreamFirst         bool // try StreamSource before ChapterSource; otherwise only for chapters ChapterSource has no audio for
	ChapterSource       ChapterAudioSource
	NewChapterPlayer    ChapterPlayerFactory
	ToneID              int64
	ChapterPollInterval time.Duration
	Speed               float64
	Volume              float64
	OnState             func(State)
}

type emitFlags struct {
	chapterDone          bool
	fallbackNotice       bool
	streamFallbackNotice bool
	streamFallbackReason string
}

type prefetchSlot struct {
	chapterGen uint64
	paraIdx    int
	cancel     context.CancelFunc
	done       chan struct{}
	clip       AudioClip
	err        error
}

// Engine manages paragraph-by-paragraph TTS synthesis, next-paragraph
// background prefetch, optional fallback to offline system TTS, and audio
// playback via an injectable PlayerFactory.
type Engine struct {
	mu                sync.Mutex
	opts              EngineOptions
	chapter           ChapterInput
	chapterGen        uint64
	stepGen           uint64
	emitSeq           uint64
	active            bool
	playing           bool
	paused            bool
	loading           bool
	paraIdx           int
	errMsg            string
	usingFallback     bool
	fallbackAnnounced bool
	speed             float64
	volume            float64

	synthCancel context.CancelFunc
	prefetch    *prefetchSlot
	player      AudioPlayer
	onEndOff    func()

	chapterMode     bool
	streamMode      bool
	streamQueue     *streamQueue
	streamCurSeg    int
	streamJumpCh    chan int
	chapterPlayer   ChapterPlayer
	chapterPollStop chan struct{}
	chapterParaMS   map[int]int64
	timeline        ChapterTimeline
	position        time.Duration
	duration        time.Duration
	toneID          int64
	toneLabel       string

	// Official routes the current chapter has ruled out, so whole-chapter
	// audio and streaming fall through to each other at most once before the
	// system voice.
	noChapterAudio bool
	streamFailed   bool

	wg sync.WaitGroup

	playerMu    sync.Mutex // serializes Play/Pause/Seek/Close calls against player races
	emitMu      sync.Mutex
	lastEmitted uint64
}

type stoppedPlayback struct {
	player        AudioPlayer
	onEndOff      func()
	chapterPlayer ChapterPlayer
	pollStop      chan struct{}
}

// NewEngine creates an idle TTS playback engine.
func NewEngine(opts EngineOptions) *Engine {
	if opts.NewPlayer == nil {
		opts.NewPlayer = DefaultPlayerFactory
	}
	if opts.ChapterPollInterval <= 0 {
		opts.ChapterPollInterval = defaultChapterPollInterval
	}
	opts.Format = NormalizeFormat(opts.Format)
	speed := ClampSpeed(opts.Speed)
	vol := 1.0
	if opts.Volume > 0 {
		vol = ClampVolume(opts.Volume)
	}
	return &Engine{
		opts:   opts,
		speed:  speed,
		volume: vol,
	}
}

// Reconfigure updates provider, voice, fallback, and cache settings for
// subsequent synthesis calls without interrupting unrelated callers.
func (e *Engine) Reconfigure(opts EngineOptions) {
	e.playerMu.Lock()
	e.mu.Lock()
	if opts.NewPlayer == nil {
		if e.opts.NewPlayer != nil {
			opts.NewPlayer = e.opts.NewPlayer
		} else {
			opts.NewPlayer = DefaultPlayerFactory
		}
	}
	if opts.OnState == nil {
		opts.OnState = e.opts.OnState
	}
	if opts.ChapterPollInterval <= 0 {
		opts.ChapterPollInterval = defaultChapterPollInterval
	}
	opts.Format = NormalizeFormat(opts.Format)
	e.opts = opts
	e.fallbackAnnounced = false
	e.usingFallback = false
	var p AudioPlayer
	var cp ChapterPlayer
	var speed float64
	if opts.Speed > 0 {
		e.speed = ClampSpeed(opts.Speed)
		speed = e.speed
		p = e.player
		cp = e.chapterPlayer
	}
	e.cancelPrefetchLocked()
	e.mu.Unlock()

	if p != nil {
		p.SetSpeed(speed)
		p.SetPreservesPitch(true)
	}
	if cp != nil {
		cp.SetSpeed(speed)
	}
	e.playerMu.Unlock()
}

// State returns a snapshot of the engine's current playback state.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(emitFlags{})
}

// Start begins reading chapter from startPara (skipping empty paragraphs).
func (e *Engine) Start(chapter ChapterInput, startPara int) {
	chapter.Paragraphs = append([]string(nil), chapter.Paragraphs...)

	e.mu.Lock()
	old := e.stopPlaybackLocked()
	e.cancelPrefetchLocked()
	e.chapterGen++
	e.chapter = chapter
	e.errMsg = ""
	e.usingFallback = false
	e.fallbackAnnounced = false
	e.noChapterAudio = false
	e.streamFailed = false
	e.resetChapterStateLocked()

	if len(chapter.Paragraphs) == 0 {
		e.active, e.playing, e.paused, e.loading = false, false, false, false
		e.paraIdx = 0
		e.errMsg = ErrEmptyText.Error()
		seq, st, cb := e.nextEmitLocked(emitFlags{})
		e.mu.Unlock()
		e.closeStopped(old)
		e.deliver(seq, st, cb)
		return
	}
	if startPara < 0 {
		startPara = 0
	}
	if startPara >= len(chapter.Paragraphs) {
		startPara = len(chapter.Paragraphs) - 1
	}
	idx := findNextSpeakable(chapter.Paragraphs, startPara)
	if idx < 0 {
		idx = findPrevSpeakable(chapter.Paragraphs, startPara)
	}
	if idx < 0 {
		e.active, e.playing, e.paused, e.loading = false, false, false, false
		e.paraIdx = 0
		e.errMsg = ErrEmptyText.Error()
		seq, st, cb := e.nextEmitLocked(emitFlags{})
		e.mu.Unlock()
		e.closeStopped(old)
		e.deliver(seq, st, cb)
		return
	}
	e.active = true
	e.paused = false
	e.playing = false
	var seq uint64
	var st State
	var cb func(State)
	var startFn func()
	if e.opts.StreamSource != nil && e.opts.NewChapterPlayer != nil && (e.opts.StreamFirst || e.opts.ChapterSource == nil) {
		seq, st, cb, startFn = e.launchStreamLocked(idx)
	} else if e.opts.ChapterSource != nil && e.opts.NewChapterPlayer != nil {
		seq, st, cb, startFn = e.launchChapterLocked(idx, emitFlags{})
	} else {
		seq, st, cb, startFn = e.launchParagraphLocked(idx, false)
	}
	e.mu.Unlock()

	e.closeStopped(old)
	e.deliver(seq, st, cb)
	if startFn != nil {
		startFn()
	}
}

// Pause pauses active playback (or holds a loading paragraph/chapter paused once ready).
func (e *Engine) Pause() {
	e.playerMu.Lock()
	e.mu.Lock()
	if !e.active || e.paused {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	e.paused = true
	e.playing = false
	p := e.player
	cp := e.chapterPlayer
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.mu.Unlock()

	if p != nil {
		p.Pause()
	}
	if cp != nil {
		cp.Pause()
	}
	e.playerMu.Unlock()
	e.deliver(seq, st, cb)
}

// Resume resumes paused playback.
func (e *Engine) Resume() {
	e.playerMu.Lock()
	e.mu.Lock()
	if !e.active || !e.paused {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	e.paused = false
	p := e.player
	cp := e.chapterPlayer
	if p != nil || cp != nil {
		e.playing = true
		seq, st, cb := e.nextEmitLocked(emitFlags{})
		e.mu.Unlock()
		if p != nil {
			p.Play()
		}
		if cp != nil {
			cp.Play()
		}
		e.playerMu.Unlock()
		e.deliver(seq, st, cb)
		return
	}
	// If synthesis/resolution failed while paused, retry current paragraph/chapter.
	if !e.loading && e.errMsg != "" {
		e.errMsg = ""
		var seq uint64
		var st State
		var cb func(State)
		var startFn func()
		if e.streamMode && e.opts.StreamSource != nil && e.opts.NewChapterPlayer != nil {
			seq, st, cb, startFn = e.launchStreamLocked(e.paraIdx)
		} else if e.chapterMode && e.opts.ChapterSource != nil && e.opts.NewChapterPlayer != nil {
			seq, st, cb, startFn = e.launchChapterLocked(e.paraIdx, emitFlags{})
		} else {
			seq, st, cb, startFn = e.launchParagraphLocked(e.paraIdx, false)
		}
		e.mu.Unlock()
		e.playerMu.Unlock()
		e.deliver(seq, st, cb)
		if startFn != nil {
			startFn()
		}
		return
	}
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.mu.Unlock()
	e.playerMu.Unlock()
	e.deliver(seq, st, cb)
}

// Toggle pauses when active and playing/loading, or resumes when paused.
func (e *Engine) Toggle() {
	e.mu.Lock()
	active, paused := e.active, e.paused
	e.mu.Unlock()
	if !active {
		return
	}
	if paused {
		e.Resume()
	} else {
		e.Pause()
	}
}

// Stop halts playback, cancels all in-flight synthesis/prefetch requests, and
// closes the active audio player.
func (e *Engine) Stop() {
	e.mu.Lock()
	wasActive := e.active || e.playing || e.paused || e.loading || e.errMsg != "" || e.player != nil || e.chapterPlayer != nil
	old := e.stopPlaybackLocked()
	e.cancelPrefetchLocked()
	e.chapterGen++
	e.active = false
	e.playing = false
	e.paused = false
	e.loading = false
	e.errMsg = ""
	e.usingFallback = false
	e.fallbackAnnounced = false
	e.noChapterAudio = false
	e.streamFailed = false
	e.resetChapterStateLocked()
	var seq uint64
	var st State
	var cb func(State)
	if wasActive {
		seq, st, cb = e.nextEmitLocked(emitFlags{})
	}
	e.mu.Unlock()

	e.closeStopped(old)
	if wasActive {
		e.deliver(seq, st, cb)
	}
}

// StepParagraph moves forward (delta > 0) or backward (delta < 0) by speakable
// paragraphs inside the active chapter.
func (e *Engine) StepParagraph(delta int) {
	if delta == 0 {
		return
	}
	e.playerMu.Lock()
	e.mu.Lock()
	if !e.active || len(e.chapter.Paragraphs) == 0 {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	target := e.paraIdx
	steps := delta
	if steps > 0 {
		for steps > 0 {
			next := findNextSpeakable(e.chapter.Paragraphs, target+1)
			if next < 0 {
				break
			}
			target = next
			steps--
		}
	} else {
		for steps < 0 {
			prev := findPrevSpeakable(e.chapter.Paragraphs, target-1)
			if prev < 0 {
				break
			}
			target = prev
			steps++
		}
	}
	if target == e.paraIdx && e.errMsg == "" {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	if e.streamMode {
		if e.streamQueue != nil && e.streamJumpCh != nil {
			if jumpIdx, ok := e.streamQueue.findIndexForStep(target, delta, e.streamCurSeg); ok {
				e.paraIdx = target
				e.position = e.streamQueue.prefixDuration(jumpIdx)
				select {
				case <-e.streamJumpCh:
				default:
				}
				e.streamJumpCh <- jumpIdx
				seq, st, cb := e.nextEmitLocked(emitFlags{})
				e.mu.Unlock()
				e.playerMu.Unlock()
				e.deliver(seq, st, cb)
				return
			}
		}
		if e.loading {
			e.paraIdx = target
			seq, st, cb := e.nextEmitLocked(emitFlags{})
			e.mu.Unlock()
			e.playerMu.Unlock()
			e.deliver(seq, st, cb)
			return
		}
		old := e.stopPlaybackLocked()
		e.errMsg = ""
		e.playing = false
		e.paused = false
		seq, st, cb, startFn := e.launchStreamLocked(target)
		e.mu.Unlock()
		e.playerMu.Unlock()
		e.closeStopped(old)
		e.deliver(seq, st, cb)
		startFn()
		return
	}
	if e.chapterMode {
		if cp := e.chapterPlayer; cp != nil {
			targetPos := e.timeline.StartOf(target)
			e.paraIdx = target
			e.position = targetPos
			seq, st, cb := e.nextEmitLocked(emitFlags{})
			e.mu.Unlock()
			cp.Seek(targetPos)
			e.playerMu.Unlock()
			e.deliver(seq, st, cb)
			return
		}
		if e.loading {
			e.paraIdx = target
			seq, st, cb := e.nextEmitLocked(emitFlags{})
			e.mu.Unlock()
			e.playerMu.Unlock()
			e.deliver(seq, st, cb)
			return
		}
		old := e.stopPlaybackLocked()
		e.errMsg = ""
		e.playing = false
		e.paused = false
		seq, st, cb, startFn := e.launchChapterLocked(target, emitFlags{})
		e.mu.Unlock()
		e.playerMu.Unlock()
		e.closeStopped(old)
		e.deliver(seq, st, cb)
		startFn()
		return
	}
	old := e.stopPlaybackLocked()
	e.errMsg = ""
	e.playing = false
	seq, st, cb, startFn := e.launchParagraphLocked(target, false)
	e.mu.Unlock()
	e.playerMu.Unlock()

	e.closeStopped(old)
	e.deliver(seq, st, cb)
	startFn()
}

// Seek jumps the active whole-chapter audio player to at (clamped to
// [0, duration]) and updates the active paragraph highlight immediately.
func (e *Engine) Seek(at time.Duration) {
	e.playerMu.Lock()
	e.mu.Lock()
	if !e.active || !e.chapterMode {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	if at < 0 {
		at = 0
	}
	if e.duration > 0 && at > e.duration {
		at = e.duration
	}
	if e.streamMode {
		if e.streamQueue == nil || e.streamJumpCh == nil {
			e.mu.Unlock()
			e.playerMu.Unlock()
			return
		}
		jumpIdx, segPara, hasPara, ok := e.streamQueue.findIndexForOffset(at)
		if !ok {
			e.mu.Unlock()
			e.playerMu.Unlock()
			return
		}
		e.position = e.streamQueue.prefixDuration(jumpIdx)
		if hasPara && segPara >= 0 && segPara < len(e.chapter.Paragraphs) {
			e.paraIdx = segPara
		}
		select {
		case <-e.streamJumpCh:
		default:
		}
		e.streamJumpCh <- jumpIdx
		seq, st, cb := e.nextEmitLocked(emitFlags{})
		e.mu.Unlock()
		e.playerMu.Unlock()
		e.deliver(seq, st, cb)
		return
	}
	if e.chapterPlayer == nil {
		e.mu.Unlock()
		e.playerMu.Unlock()
		return
	}
	e.position = at
	if e.duration > 0 {
		e.paraIdx = e.timeline.ParaAt(at)
	}
	cp := e.chapterPlayer
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.mu.Unlock()

	cp.Seek(at)
	e.playerMu.Unlock()
	e.deliver(seq, st, cb)
}

// SetSpeed updates playback speed (clamped to 0.5..2.0) and preserves pitch on
// the active player immediately.
func (e *Engine) SetSpeed(speed float64) float64 {
	s := ClampSpeed(speed)
	e.playerMu.Lock()
	e.mu.Lock()
	changed := e.speed != s
	e.speed = s
	p := e.player
	cp := e.chapterPlayer
	active := e.active
	var seq uint64
	var st State
	var cb func(State)
	if changed && active {
		seq, st, cb = e.nextEmitLocked(emitFlags{})
	}
	e.mu.Unlock()

	if p != nil {
		p.SetSpeed(s)
		p.SetPreservesPitch(true)
	}
	if cp != nil {
		cp.SetSpeed(s)
	}
	e.playerMu.Unlock()
	if changed && active {
		e.deliver(seq, st, cb)
	}
	return s
}

// SetVolume updates playback gain (clamped to 0..1) on the active player.
func (e *Engine) SetVolume(vol float64) float64 {
	v := ClampVolume(vol)
	e.playerMu.Lock()
	e.mu.Lock()
	e.volume = v
	p := e.player
	cp := e.chapterPlayer
	e.mu.Unlock()
	if p != nil {
		p.SetVolume(v)
	}
	if cp != nil {
		cp.SetVolume(v)
	}
	e.playerMu.Unlock()
	return v
}

// Wait blocks until all background synthesis, chapter resolve/poll, and
// prefetch goroutines finish. Intended for graceful shutdown and deterministic
// leak checks in tests.
func (e *Engine) Wait() {
	e.wg.Wait()
}

func (e *Engine) resetChapterStateLocked() {
	e.chapterMode = false
	e.streamMode = false
	e.streamQueue = nil
	e.streamCurSeg = 0
	e.streamJumpCh = nil
	e.chapterParaMS = nil
	e.timeline = ChapterTimeline{}
	e.position = 0
	e.duration = 0
	e.toneID = 0
	e.toneLabel = ""
}

func (e *Engine) stopPlaybackLocked() stoppedPlayback {
	e.stepGen++
	if e.synthCancel != nil {
		e.synthCancel()
		e.synthCancel = nil
	}
	old := stoppedPlayback{
		player:        e.player,
		onEndOff:      e.onEndOff,
		chapterPlayer: e.chapterPlayer,
		pollStop:      e.chapterPollStop,
	}
	e.player = nil
	e.onEndOff = nil
	e.chapterPlayer = nil
	e.chapterPollStop = nil
	e.streamQueue = nil
	e.streamJumpCh = nil
	return old
}

func (e *Engine) closeStopped(s stoppedPlayback) {
	if s.pollStop != nil {
		close(s.pollStop)
	}
	closePlayer(s.player, s.onEndOff)
	if s.chapterPlayer != nil {
		e.playerMu.Lock()
		s.chapterPlayer.Close()
		e.playerMu.Unlock()
	}
}

func (e *Engine) cancelPrefetchLocked() {
	if e.prefetch != nil {
		e.prefetch.cancel()
		e.prefetch = nil
	}
}

func (e *Engine) snapshotLocked(flags emitFlags) State {
	return State{
		Active:               e.active,
		Playing:              e.playing,
		Paused:               e.paused,
		Loading:              e.loading,
		SourceID:             e.chapter.SourceID,
		BookID:               e.chapter.BookID,
		ItemID:               e.chapter.ItemID,
		ParaIdx:              e.paraIdx,
		TotalParas:           len(e.chapter.Paragraphs),
		Speed:                e.speed,
		Volume:               e.volume,
		ChapterDone:          flags.chapterDone,
		ErrMsg:               e.errMsg,
		UsingFallback:        e.usingFallback,
		FallbackNotice:       flags.fallbackNotice,
		ChapterAudio:         e.chapterMode,
		StreamTTS:            e.streamMode,
		StreamFallbackNotice: flags.streamFallbackNotice,
		StreamFallbackReason: flags.streamFallbackReason,
		Position:             e.position,
		Duration:             e.duration,
		ToneID:               e.toneID,
		ToneLabel:            e.toneLabel,
	}
}

func (e *Engine) nextEmitLocked(flags emitFlags) (uint64, State, func(State)) {
	e.emitSeq++
	return e.emitSeq, e.snapshotLocked(flags), e.opts.OnState
}

func (e *Engine) deliver(seq uint64, st State, cb func(State)) {
	if cb == nil {
		return
	}
	e.emitMu.Lock()
	if seq <= e.lastEmitted {
		e.emitMu.Unlock()
		return
	}
	e.lastEmitted = seq
	cb(st)
	e.emitMu.Unlock()
}

func (e *Engine) paragraphOptsLocked() EngineOptions {
	opts := e.opts
	if (opts.ChapterSource != nil || opts.StreamSource != nil) && e.usingFallback && opts.Fallback != nil {
		opts.Primary = opts.Fallback
		opts.Voice = opts.FallbackVoice
		opts.Format = FormatWAV
	}
	return opts
}

type streamPrefetch struct {
	segIdx int
	cancel context.CancelFunc
	done   chan struct{}
	hasSeg bool
	seg    StreamSegment
	cp     ChapterPlayer
	err    error
}

func (e *Engine) launchStreamLocked(startPara int) (uint64, State, func(State), func()) {
	e.stepGen++
	stepGen := e.stepGen
	chGen := e.chapterGen
	e.paraIdx = startPara
	e.loading = true
	e.playing = false
	e.errMsg = ""
	e.chapterMode = true
	e.streamMode = true
	e.streamQueue = nil
	e.streamCurSeg = 0
	e.streamJumpCh = nil
	e.chapterParaMS = nil
	e.timeline = ChapterTimeline{}
	e.position = 0
	e.duration = 0
	e.toneID = e.opts.ToneID
	e.toneLabel = ""

	ctx, cancel := context.WithCancel(context.Background())
	e.synthCancel = cancel
	e.cancelPrefetchLocked()

	opts := e.opts
	ch := e.chapter
	pollInterval := opts.ChapterPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultChapterPollInterval
	}

	e.wg.Add(1)
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	startFn := func() {
		go func() {
			defer e.wg.Done()
			defer cancel()

			batch, err := opts.StreamSource.FetchBatch(ctx, ch, opts.ToneID, "")
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				e.handleStreamFailure(chGen, stepGen, startPara, err)
				return
			}

			if batch.OffAudio != nil {
				off := *batch.OffAudio
				if off.ToneID <= 0 {
					off.ToneID = batch.ToneID
				}
				if off.ToneLabel == "" {
					off.ToneLabel = batch.ToneLabel
				}
				e.openAndRunChapterAudio(ctx, chGen, stepGen, startPara, ch, opts, off, pollInterval, func(oerr error) {
					e.handleStreamFailure(chGen, stepGen, startPara, oerr)
				})
				return
			}

			if len(batch.Segments) == 0 && (batch.IsEnd || strings.TrimSpace(batch.TaskID) == "") {
				e.handleStreamFailure(chGen, stepGen, startPara, errors.New("tts: stream tts returned no audio segments"))
				return
			}

			q := newStreamQueue(batch)
			jumpCh := make(chan int, 1)
			qToneID, qToneLabel, _ := q.meta()

			e.mu.Lock()
			if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
				e.mu.Unlock()
				return
			}
			desiredPara := e.paraIdx
			e.streamQueue = q
			e.streamJumpCh = jumpCh
			if qToneID > 0 {
				e.toneID = qToneID
			}
			if qToneLabel != "" {
				e.toneLabel = qToneLabel
			}
			e.mu.Unlock()

			pollCtx, pollCancel := context.WithCancel(ctx)
			defer pollCancel()

			if !batch.IsEnd && strings.TrimSpace(batch.TaskID) != "" {
				usedTone := batch.ToneID
				if usedTone <= 0 {
					usedTone = opts.ToneID
				}
				e.wg.Add(1)
				go e.runStreamPoller(pollCtx, q, opts.StreamSource, ch, usedTone, strings.TrimSpace(batch.TaskID), batch.ReqGap)
			}

			initialSegIdx, ok, err := q.waitForStartIndex(ctx, batch.StartSentenceIndex, desiredPara)
			if ctx.Err() != nil {
				return
			}
			if !ok {
				if err == nil {
					err = errors.New("tts: stream tts returned no audio segments")
				}
				e.handleStreamFailure(chGen, stepGen, startPara, err)
				return
			}

			e.runStreamPlayback(ctx, chGen, stepGen, startPara, initialSegIdx, ch, opts, q, jumpCh, pollInterval)
		}()
	}
	return seq, st, cb, startFn
}

func (e *Engine) runStreamPoller(
	ctx context.Context,
	q *streamQueue,
	src StreamAudioSource,
	ch ChapterInput,
	toneID int64,
	taskID string,
	initialGap time.Duration,
) {
	defer e.wg.Done()

	const maxConsecErrs = 2
	gap := clampStreamGap(initialGap)
	consecErrs := 0

	for {
		timer := time.NewTimer(gap)
		select {
		case <-ctx.Done():
			timer.Stop()
			q.finish(ctx.Err())
			return
		case <-timer.C:
		}

		batch, err := src.FetchBatch(ctx, ch, toneID, taskID)
		if ctx.Err() != nil {
			q.finish(ctx.Err())
			return
		}
		if err != nil {
			consecErrs++
			if consecErrs >= maxConsecErrs {
				q.finish(err)
				return
			}
			continue
		}
		consecErrs = 0
		if t := strings.TrimSpace(batch.TaskID); t != "" {
			taskID = t
		}
		if batch.ReqGap > 0 {
			gap = clampStreamGap(batch.ReqGap)
		}
		q.appendBatch(batch)
		if batch.IsEnd {
			return
		}
	}
}

func (e *Engine) runStreamPlayback(
	ctx context.Context,
	chGen, stepGen uint64,
	startPara, initialSegIdx int,
	ch ChapterInput,
	opts EngineOptions,
	q *streamQueue,
	jumpCh chan int,
	pollInterval time.Duration,
) {
	startPrefetch := func(targetIdx int) *streamPrefetch {
		preCtx, preCancel := context.WithCancel(ctx)
		pf := &streamPrefetch{
			segIdx: targetIdx,
			cancel: preCancel,
			done:   make(chan struct{}),
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			defer close(pf.done)
			defer preCancel()

			seg, ok, err := q.waitForIndex(preCtx, targetIdx)
			if preCtx.Err() != nil {
				pf.err = preCtx.Err()
				return
			}
			if !ok {
				pf.err = err
				return
			}
			pf.hasSeg = true
			pf.seg = seg

			toneID, toneLabel, key := q.meta()
			audio := segmentToChapterAudio(seg, key, toneID, toneLabel)
			cp, err := opts.NewChapterPlayer(preCtx, audio)
			if preCtx.Err() != nil {
				if cp != nil {
					cp.Close()
				}
				pf.err = preCtx.Err()
				return
			}
			pf.cp = cp
			pf.err = err
		}()
		return pf
	}

	discardPrefetch := func(pf *streamPrefetch) {
		if pf == nil {
			return
		}
		pf.cancel()
		select {
		case <-pf.done:
			if pf.cp != nil {
				pf.cp.Close()
				pf.cp = nil
			}
		default:
			e.wg.Add(1)
			go func() {
				defer e.wg.Done()
				<-pf.done
				if pf.cp != nil {
					pf.cp.Close()
				}
			}()
		}
	}

	closeSegPlayer := func(cp ChapterPlayer) {
		if cp == nil {
			return
		}
		e.playerMu.Lock()
		e.mu.Lock()
		owned := e.chapterPlayer == cp
		if owned {
			e.chapterPlayer = nil
		}
		e.mu.Unlock()
		if owned {
			cp.Close()
		}
		e.playerMu.Unlock()
	}

	var nextPF *streamPrefetch
	defer func() {
		discardPrefetch(nextPF)
	}()

	segIdx := initialSegIdx
	hadProgress := false

	for {
		select {
		case <-ctx.Done():
			return
		case target := <-jumpCh:
			if nextPF != nil && nextPF.segIdx != target {
				discardPrefetch(nextPF)
				nextPF = nil
			}
			segIdx = target
		default:
		}

		var seg StreamSegment
		var cp ChapterPlayer
		haveCP := false

		if nextPF != nil && nextPF.segIdx == segIdx {
			select {
			case <-ctx.Done():
				return
			case target := <-jumpCh:
				if nextPF.segIdx != target {
					discardPrefetch(nextPF)
					nextPF = nil
				}
				segIdx = target
				continue
			case <-nextPF.done:
				pf := nextPF
				nextPF = nil
				if pf.err != nil {
					if errors.Is(pf.err, context.Canceled) && ctx.Err() == nil {
						// Retry directly under runner ctx below.
					} else if segIdx == initialSegIdx && !hadProgress {
						e.handleStreamFailure(chGen, stepGen, startPara, pf.err)
						return
					} else {
						e.handleChapterRuntimeError(chGen, stepGen, pf.err)
						return
					}
				} else if !pf.hasSeg {
					if segIdx == initialSegIdx && !hadProgress {
						e.handleStreamFailure(chGen, stepGen, startPara, errors.New("tts: stream tts returned no audio segments"))
						return
					}
					e.handleChapterEnd(chGen, stepGen)
					return
				} else {
					seg = pf.seg
					cp = pf.cp
					haveCP = true
				}
			}
		}

		if !haveCP {
			if nextPF != nil && nextPF.segIdx != segIdx+1 {
				discardPrefetch(nextPF)
				nextPF = nil
			}
			s, ok, target, jumped, err := q.waitForIndexOrJump(ctx, segIdx, jumpCh)
			if ctx.Err() != nil {
				return
			}
			if jumped {
				if nextPF != nil && nextPF.segIdx != target {
					discardPrefetch(nextPF)
					nextPF = nil
				}
				segIdx = target
				continue
			}
			if !ok {
				if err != nil {
					if segIdx == initialSegIdx && !hadProgress {
						e.handleStreamFailure(chGen, stepGen, startPara, err)
					} else {
						e.handleChapterRuntimeError(chGen, stepGen, err)
					}
					return
				}
				if segIdx == initialSegIdx && !hadProgress {
					e.handleStreamFailure(chGen, stepGen, startPara, errors.New("tts: stream tts returned no audio segments"))
					return
				}
				e.handleChapterEnd(chGen, stepGen)
				return
			}
			seg = s
			toneID, toneLabel, key := q.meta()
			audio := segmentToChapterAudio(seg, key, toneID, toneLabel)
			opened, err := opts.NewChapterPlayer(ctx, audio)
			if ctx.Err() != nil {
				if opened != nil {
					opened.Close()
				}
				return
			}
			if err != nil {
				if segIdx == initialSegIdx && !hadProgress {
					e.handleStreamFailure(chGen, stepGen, startPara, err)
				} else {
					e.handleChapterRuntimeError(chGen, stepGen, err)
				}
				return
			}
			cp = opened
		}

		// Discard freshly opened segment if a jump arrived while opening.
		select {
		case target := <-jumpCh:
			cp.Close()
			if nextPF != nil && nextPF.segIdx != target {
				discardPrefetch(nextPF)
				nextPF = nil
			}
			segIdx = target
			continue
		default:
		}

		segDur := seg.Duration
		if segDur <= 0 {
			if d := cp.Duration(); d > 0 {
				segDur = d
				q.updateSegmentDuration(segIdx, d)
			}
		}
		baseOffset := q.prefixDuration(segIdx)
		totalDur := q.totalDuration()
		if endOff := baseOffset + segDur; endOff > totalDur {
			totalDur = endOff
		}
		toneID, toneLabel, _ := q.meta()

		e.playerMu.Lock()
		e.mu.Lock()
		if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
			e.mu.Unlock()
			e.playerMu.Unlock()
			cp.Close()
			return
		}
		speed := e.speed
		vol := e.volume
		paused := e.paused
		e.chapterMode = true
		e.streamMode = true
		e.chapterPlayer = cp
		e.streamCurSeg = segIdx
		e.loading = false
		e.playing = !paused
		e.errMsg = ""
		if toneID > 0 {
			e.toneID = toneID
		}
		if toneLabel != "" {
			e.toneLabel = toneLabel
		}
		if seg.HasParaIndex && seg.ParaIndex >= 0 && seg.ParaIndex < len(ch.Paragraphs) {
			e.paraIdx = seg.ParaIndex
		}
		e.position = baseOffset
		e.duration = totalDur
		seq, st, cb := e.nextEmitLocked(emitFlags{})
		e.mu.Unlock()

		cp.SetVolume(vol)
		cp.SetSpeed(speed)
		if !paused {
			cp.Play()
		}
		e.playerMu.Unlock()

		e.deliver(seq, st, cb)

		// Pre-open the next segment while this segment plays.
		if nextPF != nil && nextPF.segIdx != segIdx+1 {
			discardPrefetch(nextPF)
			nextPF = nil
		}
		if nextPF == nil {
			cnt, done := q.status()
			if !done || segIdx+1 < cnt {
				nextPF = startPrefetch(segIdx + 1)
			}
		}

		ticker := time.NewTicker(pollInterval)
		nextStep := false
		for !nextStep {
			select {
			case <-ctx.Done():
				ticker.Stop()
				closeSegPlayer(cp)
				return
			case target := <-jumpCh:
				ticker.Stop()
				closeSegPlayer(cp)
				if nextPF != nil && nextPF.segIdx != target {
					discardPrefetch(nextPF)
					nextPF = nil
				}
				segIdx = target
				nextStep = true
			case <-ticker.C:
				e.playerMu.Lock()
				e.mu.Lock()
				stillCurrent := e.chapterGen == chGen && e.stepGen == stepGen && e.active && e.chapterPlayer == cp
				e.mu.Unlock()
				if !stillCurrent {
					e.playerMu.Unlock()
					ticker.Stop()
					return
				}
				ended := cp.Ended()
				perr := cp.Err()
				var pos, cpDur time.Duration
				if !ended && perr == nil {
					pos = cp.Position()
					cpDur = cp.Duration()
				}
				e.playerMu.Unlock()

				if ended {
					hadProgress = true
					ticker.Stop()
					closeSegPlayer(cp)
					select {
					case target := <-jumpCh:
						if nextPF != nil && nextPF.segIdx != target {
							discardPrefetch(nextPF)
							nextPF = nil
						}
						segIdx = target
					default:
						segIdx++
					}
					nextStep = true
					continue
				}
				if perr != nil {
					ticker.Stop()
					closeSegPlayer(cp)
					if segIdx == initialSegIdx && !hadProgress && pos == 0 {
						e.handleStreamFailure(chGen, stepGen, startPara, perr)
					} else {
						e.handleChapterRuntimeError(chGen, stepGen, perr)
					}
					return
				}

				if pos < 0 {
					pos = 0
				}
				if pos > 0 {
					hadProgress = true
				}
				if cpDur > 0 && segDur <= 0 {
					segDur = cpDur
					q.updateSegmentDuration(segIdx, cpDur)
				}
				curPos := baseOffset + pos
				curDur := q.totalDuration()
				if endOff := baseOffset + segDur; endOff > curDur {
					curDur = endOff
				}
				if curDur > 0 && curPos > curDur {
					curPos = curDur
				}

				var emit bool
				var tSeq uint64
				var tSt State
				var tCB func(State)

				e.mu.Lock()
				if e.chapterGen != chGen || e.stepGen != stepGen || !e.active || e.chapterPlayer != cp {
					e.mu.Unlock()
					ticker.Stop()
					return
				}
				oldPos := e.position
				oldDur := e.duration
				if !e.paused {
					e.position = curPos
				}
				e.duration = curDur
				if int64(e.position/time.Second) != int64(oldPos/time.Second) || e.duration != oldDur {
					emit = true
					tSeq, tSt, tCB = e.nextEmitLocked(emitFlags{})
				}
				e.mu.Unlock()

				if emit {
					e.deliver(tSeq, tSt, tCB)
				}
			}
		}
	}
}

func (e *Engine) handleStreamFailure(chGen, stepGen uint64, startPara int, err error) {
	reason := streamFallbackReason(err)
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	targetPara := e.paraIdx
	if targetPara < 0 || targetPara >= len(e.chapter.Paragraphs) {
		targetPara = startPara
	}
	e.streamFailed = true
	if e.opts.ChapterSource != nil && e.opts.NewChapterPlayer != nil && !e.noChapterAudio {
		log.Printf("tts: streaming TTS failed (%s), trying whole-chapter audio: %v", reason, err)
		e.resetChapterStateLocked()
		seq, st, cb, startFn := e.launchChapterLocked(targetPara, emitFlags{
			streamFallbackNotice: true,
			streamFallbackReason: reason,
		})
		e.mu.Unlock()
		e.deliver(seq, st, cb)
		startFn()
		return
	}
	e.mu.Unlock()
	e.handleChapterFailure(chGen, stepGen, targetPara, err)
}

func (e *Engine) launchChapterLocked(startPara int, flags emitFlags) (uint64, State, func(State), func()) {
	e.stepGen++
	stepGen := e.stepGen
	chGen := e.chapterGen
	e.paraIdx = startPara
	e.loading = true
	e.playing = false
	e.errMsg = ""
	e.chapterMode = true
	e.streamMode = false
	e.streamQueue = nil
	e.streamCurSeg = 0
	e.streamJumpCh = nil
	e.chapterParaMS = nil
	e.timeline = ChapterTimeline{}
	e.position = 0
	e.duration = 0
	e.toneID = e.opts.ToneID
	e.toneLabel = ""

	ctx, cancel := context.WithCancel(context.Background())
	e.synthCancel = cancel
	e.cancelPrefetchLocked()

	opts := e.opts
	ch := e.chapter
	pollInterval := opts.ChapterPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultChapterPollInterval
	}

	e.wg.Add(1)
	seq, st, cb := e.nextEmitLocked(flags)
	startFn := func() {
		go func() {
			defer e.wg.Done()
			defer cancel()

			audio, err := opts.ChapterSource.ResolveChapter(ctx, ch, opts.ToneID)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				e.handleChapterFailure(chGen, stepGen, startPara, err)
				return
			}

			e.openAndRunChapterAudio(ctx, chGen, stepGen, startPara, ch, opts, audio, pollInterval, func(oerr error) {
				e.handleChapterFailure(chGen, stepGen, startPara, oerr)
			})
		}()
	}
	return seq, st, cb, startFn
}

func (e *Engine) openAndRunChapterAudio(
	ctx context.Context,
	chGen, stepGen uint64,
	startPara int,
	ch ChapterInput,
	opts EngineOptions,
	audio ChapterAudio,
	pollInterval time.Duration,
	onErr func(error),
) {
	cp, err := opts.NewChapterPlayer(ctx, audio)
	if ctx.Err() != nil {
		if cp != nil {
			cp.Close()
		}
		return
	}
	if err != nil {
		onErr(err)
		return
	}

	dur := cp.Duration()
	if dur <= 0 {
		dur = audio.Duration
	}
	tl := NewChapterTimeline(ch.Paragraphs, dur, audio.ParaStartMS)

	e.playerMu.Lock()
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		e.playerMu.Unlock()
		cp.Close()
		return
	}
	targetPara := e.paraIdx
	seekPos := time.Duration(0)
	if targetPara > 0 && dur > 0 {
		seekPos = tl.StartOf(targetPara)
	}
	speed := e.speed
	vol := e.volume
	paused := e.paused
	e.chapterMode = true
	e.streamMode = false
	e.streamQueue = nil
	e.streamJumpCh = nil
	e.chapterPlayer = cp
	e.chapterParaMS = audio.ParaStartMS
	e.timeline = tl
	e.duration = dur
	e.position = seekPos
	e.toneID = audio.ToneID
	e.toneLabel = audio.ToneLabel
	e.loading = false
	e.playing = !paused
	e.errMsg = ""
	pollStop := make(chan struct{})
	e.chapterPollStop = pollStop
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.wg.Add(1)
	e.mu.Unlock()

	cp.SetVolume(vol)
	cp.SetSpeed(speed)
	if seekPos > 0 {
		cp.Seek(seekPos)
	}
	if !paused {
		cp.Play()
	}
	e.playerMu.Unlock()

	e.deliver(seq, st, cb)
	go e.runChapterPoll(chGen, stepGen, cp, pollStop, pollInterval)
}

func (e *Engine) handleChapterFailure(chGen, stepGen uint64, startPara int, err error) {
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	targetPara := e.paraIdx
	if targetPara < 0 || targetPara >= len(e.chapter.Paragraphs) {
		targetPara = startPara
	}
	if errors.Is(err, ErrNoChapterAudio) && !e.streamFailed && e.opts.StreamSource != nil && e.opts.NewChapterPlayer != nil {
		log.Printf("tts: no whole-chapter audio, trying streaming TTS: %v", err)
		e.noChapterAudio = true
		e.resetChapterStateLocked()
		seq, st, cb, startFn := e.launchStreamLocked(targetPara)
		e.mu.Unlock()
		e.deliver(seq, st, cb)
		startFn()
		return
	}
	if e.opts.FallbackSystem && e.opts.Fallback != nil {
		log.Printf("tts: official reading failed, falling back to the system voice: %v", err)
		e.resetChapterStateLocked()
		e.usingFallback = true
		fallbackNotice := !e.fallbackAnnounced
		e.fallbackAnnounced = true
		seq, st, cb, startFn := e.launchParagraphLocked(targetPara, fallbackNotice)
		e.mu.Unlock()
		e.deliver(seq, st, cb)
		startFn()
		return
	}
	e.mu.Unlock()
	log.Printf("tts: official reading failed: %v", err)
	e.finishSynthError(stepGen, err)
}

func (e *Engine) runChapterPoll(chGen, stepGen uint64, cp ChapterPlayer, pollStop chan struct{}, interval time.Duration) {
	defer e.wg.Done()
	select {
	case <-pollStop:
		return
	default:
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-pollStop:
			return
		case <-t.C:
		}

		e.playerMu.Lock()
		select {
		case <-pollStop:
			e.playerMu.Unlock()
			return
		default:
		}
		ended := cp.Ended()
		perr := cp.Err()
		var pos, dur time.Duration
		if !ended && perr == nil {
			pos = cp.Position()
			dur = cp.Duration()
		}
		e.playerMu.Unlock()

		if ended {
			e.handleChapterEnd(chGen, stepGen)
			return
		}
		if perr != nil {
			e.handleChapterRuntimeError(chGen, stepGen, perr)
			return
		}
		if pos < 0 {
			pos = 0
		}

		var emit bool
		var seq uint64
		var st State
		var cb func(State)

		e.mu.Lock()
		if e.chapterGen != chGen || e.stepGen != stepGen || !e.active || e.chapterPlayer != cp {
			e.mu.Unlock()
			return
		}
		oldDur := e.duration
		oldPos := e.position
		oldPara := e.paraIdx
		if dur > 0 && dur != e.duration {
			e.duration = dur
			e.timeline = NewChapterTimeline(e.chapter.Paragraphs, dur, e.chapterParaMS)
		}
		if !e.paused {
			if e.duration > 0 && pos > e.duration {
				pos = e.duration
			}
			e.position = pos
			if e.duration > 0 {
				e.paraIdx = e.timeline.ParaAt(pos)
			}
		}
		if e.paraIdx != oldPara || int64(e.position/time.Second) != int64(oldPos/time.Second) || e.duration != oldDur {
			emit = true
			seq, st, cb = e.nextEmitLocked(emitFlags{})
		}
		e.mu.Unlock()

		if emit {
			e.deliver(seq, st, cb)
		}
	}
}

func (e *Engine) handleChapterEnd(chGen, stepGen uint64) {
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	old := e.stopPlaybackLocked()
	e.cancelPrefetchLocked()
	e.active = false
	e.playing = false
	e.paused = false
	e.loading = false
	if e.duration > 0 {
		e.position = e.duration
	}
	seq, st, cb := e.nextEmitLocked(emitFlags{chapterDone: true})
	e.mu.Unlock()

	e.closeStopped(old)
	e.deliver(seq, st, cb)
}

func (e *Engine) handleChapterRuntimeError(chGen, stepGen uint64, err error) {
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	old := e.stopPlaybackLocked()
	e.loading = false
	e.playing = false
	e.paused = true
	e.errMsg = err.Error()
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.mu.Unlock()

	e.closeStopped(old)
	e.deliver(seq, st, cb)
}

func (e *Engine) launchParagraphLocked(paraIdx int, fallbackNotice bool) (uint64, State, func(State), func()) {
	e.stepGen++
	stepGen := e.stepGen
	chGen := e.chapterGen
	e.paraIdx = paraIdx
	e.loading = true
	e.playing = false
	e.errMsg = ""

	ctx, cancel := context.WithCancel(context.Background())
	e.synthCancel = cancel

	// Take ownership of matching in-flight prefetch, otherwise discard stale slot.
	var pf *prefetchSlot
	if e.prefetch != nil && e.prefetch.chapterGen == chGen && e.prefetch.paraIdx == paraIdx {
		pf = e.prefetch
		e.prefetch = nil
	} else {
		e.cancelPrefetchLocked()
	}

	opts := e.paragraphOptsLocked()
	ch := e.chapter
	text := ch.Paragraphs[paraIdx]

	e.wg.Add(1)
	seq, st, cb := e.nextEmitLocked(emitFlags{fallbackNotice: fallbackNotice})
	startFn := func() {
		go func() {
			defer e.wg.Done()
			defer cancel()

			var clip AudioClip
			var err error
			if pf != nil {
				select {
				case <-pf.done:
					clip, err = pf.clip, pf.err
				case <-ctx.Done():
					pf.cancel()
					return
				}
				// If prefetch was canceled externally, retry under this step's ctx.
				if errors.Is(err, context.Canceled) && ctx.Err() == nil {
					clip, err = synthesizeClip(ctx, opts, ch, text)
				}
			} else {
				clip, err = synthesizeClip(ctx, opts, ch, text)
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				e.finishSynthError(stepGen, err)
				return
			}
			e.finishSynthSuccess(chGen, stepGen, paraIdx, clip, opts.NewPlayer)
		}()
	}

	return seq, st, cb, startFn
}

func (e *Engine) finishSynthError(stepGen uint64, err error) {
	e.mu.Lock()
	if e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	e.loading = false
	e.playing = false
	e.paused = true
	e.errMsg = err.Error()
	seq, st, cb := e.nextEmitLocked(emitFlags{})
	e.mu.Unlock()
	e.deliver(seq, st, cb)
}

func (e *Engine) finishSynthSuccess(chGen, stepGen uint64, paraIdx int, clip AudioClip, factory PlayerFactory) {
	p, err := factory(clip)
	if err != nil {
		e.finishSynthError(stepGen, err)
		return
	}

	e.mu.Lock()
	if e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		p.Close()
		return
	}
	speed := e.speed
	vol := e.volume
	paused := e.paused
	e.player = p
	e.loading = false
	e.playing = !paused
	e.errMsg = ""

	fallbackNotice := false
	if clip.UsedFallback {
		e.usingFallback = true
		if !e.fallbackAnnounced {
			e.fallbackAnnounced = true
			fallbackNotice = true
		}
	}

	off := p.OnEnd(func() {
		e.handleTrackEnd(chGen, stepGen, paraIdx)
	})
	e.onEndOff = off

	// Prefetch next speakable paragraph while this one plays.
	if nextIdx := findNextSpeakable(e.chapter.Paragraphs, paraIdx+1); nextIdx >= 0 {
		e.startPrefetchLocked(chGen, nextIdx)
	}

	seq, st, cb := e.nextEmitLocked(emitFlags{fallbackNotice: fallbackNotice})
	e.mu.Unlock()

	p.SetVolume(vol)
	p.SetSpeed(speed)
	p.SetPreservesPitch(true)
	if !paused {
		e.playerMu.Lock()
		e.mu.Lock()
		stillPlay := e.player == p && e.stepGen == stepGen && e.active && !e.paused
		e.mu.Unlock()
		if stillPlay {
			p.Play()
		}
		e.playerMu.Unlock()
	}
	e.deliver(seq, st, cb)
}

func (e *Engine) startPrefetchLocked(chGen uint64, paraIdx int) {
	if e.prefetch != nil && e.prefetch.chapterGen == chGen && e.prefetch.paraIdx == paraIdx {
		return
	}
	e.cancelPrefetchLocked()
	ctx, cancel := context.WithCancel(context.Background())
	slot := &prefetchSlot{
		chapterGen: chGen,
		paraIdx:    paraIdx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	e.prefetch = slot
	opts := e.paragraphOptsLocked()
	ch := e.chapter
	text := ch.Paragraphs[paraIdx]

	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(slot.done)
		defer cancel()
		slot.clip, slot.err = synthesizeClip(ctx, opts, ch, text)
	}()
}

func (e *Engine) handleTrackEnd(chGen, stepGen uint64, finishedIdx int) {
	e.mu.Lock()
	if e.chapterGen != chGen || e.stepGen != stepGen || !e.active {
		e.mu.Unlock()
		return
	}
	old := e.stopPlaybackLocked()
	nextIdx := findNextSpeakable(e.chapter.Paragraphs, finishedIdx+1)
	if nextIdx < 0 {
		e.cancelPrefetchLocked()
		e.active = false
		e.playing = false
		e.paused = false
		e.loading = false
		seq, st, cb := e.nextEmitLocked(emitFlags{chapterDone: true})
		e.mu.Unlock()
		e.closeStopped(old)
		e.deliver(seq, st, cb)
		return
	}
	e.paused = false
	seq, st, cb, startFn := e.launchParagraphLocked(nextIdx, false)
	e.mu.Unlock()

	e.closeStopped(old)
	e.deliver(seq, st, cb)
	startFn()
}

func synthesizeClip(ctx context.Context, opts EngineOptions, ch ChapterInput, text string) (AudioClip, error) {
	norm := NormalizeText(text)
	if norm == "" {
		return AudioClip{}, ErrEmptyText
	}
	if opts.Primary == nil {
		return AudioClip{}, ErrUnavailable
	}
	bookKey := ch.BookKey()
	itemID := ch.ItemID
	primaryID := opts.Primary.ID()
	primaryFmt := NormalizeFormat(opts.Format)
	if primaryID == ProviderSystem {
		primaryFmt = FormatWAV
	}

	if opts.Cache != nil {
		if data, ok := opts.Cache.Get(bookKey, itemID, primaryID, opts.Voice, primaryFmt, norm); ok {
			return AudioClip{Data: data, Format: primaryFmt}, nil
		}
	}

	clip, err := opts.Primary.Synthesize(ctx, norm, opts.Voice)
	if err == nil {
		clip.Format = NormalizeFormat(clip.Format)
		if opts.Cache != nil && len(clip.Data) > 0 {
			_ = opts.Cache.Put(bookKey, itemID, primaryID, opts.Voice, clip.Format, norm, clip.Data)
		}
		return clip, nil
	}
	if ctx.Err() != nil {
		return AudioClip{}, ctx.Err()
	}

	// Automatic fallback to offline system provider when custom provider fails.
	if opts.FallbackSystem && opts.Fallback != nil && primaryID != opts.Fallback.ID() {
		fbID := opts.Fallback.ID()
		if opts.Cache != nil {
			if data, ok := opts.Cache.Get(bookKey, itemID, fbID, opts.FallbackVoice, FormatWAV, norm); ok {
				return AudioClip{Data: data, Format: FormatWAV, UsedFallback: true}, nil
			}
		}
		fbClip, fbErr := opts.Fallback.Synthesize(ctx, norm, opts.FallbackVoice)
		if fbErr == nil {
			fbClip.Format = NormalizeFormat(fbClip.Format)
			fbClip.UsedFallback = true
			if opts.Cache != nil && len(fbClip.Data) > 0 {
				_ = opts.Cache.Put(bookKey, itemID, fbID, opts.FallbackVoice, fbClip.Format, norm, fbClip.Data)
			}
			return fbClip, nil
		}
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
	}
	return AudioClip{}, err
}

func closePlayer(p AudioPlayer, off func()) {
	if off != nil {
		off()
	}
	if p != nil {
		p.Close()
	}
}

func findNextSpeakable(paras []string, start int) int {
	if start < 0 {
		start = 0
	}
	for i := start; i < len(paras); i++ {
		if NormalizeText(paras[i]) != "" {
			return i
		}
	}
	return -1
}

func findPrevSpeakable(paras []string, start int) int {
	if start >= len(paras) {
		start = len(paras) - 1
	}
	for i := start; i >= 0; i-- {
		if NormalizeText(paras[i]) != "" {
			return i
		}
	}
	return -1
}
