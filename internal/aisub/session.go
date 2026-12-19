package aisub

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/media"
)

const (
	lookAhead              = 20 * time.Second
	vodChunk               = 11 * time.Second
	liveChunk              = 4500 * time.Millisecond
	pcmFrame               = time.Second / media.SubtitleSampleRate
	defaultChunkRetryDelay = 250 * time.Millisecond
	maxChunkRetries        = 2
	maxStartupFailures     = 2
	maxMidPlaybackFailures = 4
)

type timeRange struct{ start, end time.Duration }

type translationJob struct {
	cues      []Cue
	preceding []string
	detected  string
}

type subtitleSession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	onUpdate   func()
	store      *CueStore
	live       bool
	wake       chan struct{}
	retryDelay time.Duration

	mu        sync.Mutex
	status    Status
	chunkWarn string
	transWarn string
	at        time.Duration
	ready     bool
	paused    bool
	window    timeRange
	stopWork  context.CancelFunc
	liveCueAt time.Duration
	liveReady time.Time
}

func newSession(parent context.Context, cfg Config, src StreamSource, open func(context.Context, StreamSource) (subtitleAudio, error), freeHTTP *http.Client, retryDelay time.Duration, onUpdate func()) *subtitleSession {
	if retryDelay <= 0 {
		retryDelay = defaultChunkRetryDelay
	}
	ctx, cancel := context.WithCancel(parent)
	s := &subtitleSession{
		ctx: ctx, cancel: cancel, onUpdate: onUpdate, store: NewCueStore(), live: src.Live,
		status: Status{Kind: StatusPreparing}, wake: make(chan struct{}, 1), retryDelay: retryDelay,
	}
	go s.run(cfg, src, open, freeHTTP)
	return s
}

func (s *subtitleSession) UpdatePlayhead(at time.Duration, paused bool) {
	at = max(0, at.Truncate(pcmFrame))
	s.mu.Lock()
	wake := !s.ready || !s.live && (at != s.at || paused != s.paused)
	s.ready, s.at, s.paused = true, at, paused
	if !s.live && s.stopWork != nil && (at < s.window.start-time.Second || at >= s.window.end) {
		s.stopWork()
	}
	s.mu.Unlock()
	if wake {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *subtitleSession) Snapshot(at time.Duration) (Status, Cue, bool) {
	s.mu.Lock()
	st, liveAt, liveReady := s.status, s.liveCueAt, s.liveReady
	st.CueCount, st.AheadTo = s.store.Stats()
	s.mu.Unlock()
	cue, ok := s.store.Active(at)
	if !ok && s.live && !liveReady.IsZero() {
		// When recognition finishes after playback passed the line, show it on
		// a slightly delayed clock while preserving the original cue timestamps.
		cue, ok = s.store.Active(min(at, liveAt+time.Since(liveReady)))
	}
	return st, cue, ok
}

func (s *subtitleSession) Cues() []Cue { return s.store.Cues() }
func (s *subtitleSession) Close()      { s.cancel() }

func (s *subtitleSession) notify() {
	if s.onUpdate != nil && s.ctx.Err() == nil {
		s.onUpdate()
	}
}

func (s *subtitleSession) syncDetailLocked() bool {
	if s.status.Kind == StatusError {
		return false
	}
	detail := s.chunkWarn
	if detail == "" {
		detail = s.transWarn
	}
	if s.status.Detail == detail {
		return false
	}
	s.status.Detail = detail
	return true
}

func (s *subtitleSession) fail(err error) {
	s.mu.Lock()
	s.status.Kind, s.status.Detail = StatusError, err.Error()
	s.mu.Unlock()
	s.notify()
}

func (s *subtitleSession) run(cfg Config, src StreamSource, open func(context.Context, StreamSource) (subtitleAudio, error), freeHTTP *http.Client) {
	if cfg.LocalASR || cfg.TranslateMode == TranslateLocal {
		cfg.workers = &localWorkers{}
		defer cfg.workers.speech.close()
	}
	s.notify()
	select {
	case <-s.ctx.Done():
		return
	case <-s.wake:
	}
	audio, err := open(s.ctx, src)
	if err != nil {
		s.fail(err)
		return
	}
	defer audio.Close()
	client := configuredClient(src.Client)
	var jobs chan translationJob
	if cfg.TranslateMode != TranslateOff {
		jobs = make(chan translationJob, 8)
		defer close(jobs)
		t := translator{cfg: cfg, http: client}
		if cfg.TranslateMode == TranslateFree {
			if freeHTTP != nil {
				t.free = newFreeTranslator(freeHTTP, 20*time.Second)
			} else {
				t.free = freeTranslation
			}
		}
		go s.translate(t, jobs)
	}

	var coverage []timeRange
	var liveAt, endOfAudio time.Duration
	var audioEnded, everSucceeded bool
	var consecutiveFailures int
	s.mu.Lock()
	liveAt = s.at
	s.mu.Unlock()
	for s.ctx.Err() == nil {
		s.mu.Lock()
		at := s.at
		start, end := uncovered(coverage, at, at+lookAhead+2*time.Second)
		if src.Duration > 0 {
			end = min(end, src.Duration.Truncate(pcmFrame))
		}
		if audioEnded {
			end = min(end, endOfAudio)
		}
		if src.Live {
			start, end = liveAt, liveAt+liveChunk
		}
		if start >= end || !src.Live && start >= at+15*time.Second {
			s.mu.Unlock()
			select {
			case <-s.ctx.Done():
				return
			case <-s.wake:
				continue
			}
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.window, s.stopWork = timeRange{at, at + lookAhead + 2*time.Second}, cancel
		s.mu.Unlock()

		length := min(end-start, vodChunk)
		res := s.readAndTranscribeChunk(ctx, audio, client, cfg, src.Live, start, length, everSucceeded)
		s.mu.Lock()
		obsolete := ctx.Err() != nil
		s.stopWork = nil
		cancel()
		if obsolete {
			s.mu.Unlock()
			continue
		}
		if res.err != nil {
			log.Printf("aisub: chunk %.2f..%.2f failed: %v", start.Seconds(), (start + length).Seconds(), res.err)
			consecutiveFailures++
			limit := maxMidPlaybackFailures
			if !everSucceeded {
				limit = maxStartupFailures
			}
			if res.permanent || (!everSucceeded && !res.audioOK) || consecutiveFailures >= limit {
				s.mu.Unlock()
				s.fail(res.err)
				return
			}
			skippedEnd := max(start+length, res.chunk.End)
			coverage = addCoverage(coverage, timeRange{start, skippedEnd})
			liveAt = skippedEnd
			changed := s.status.Kind != StatusRunning
			s.status.Kind = StatusRunning
			s.chunkWarn = "当前片段识别失败，后续将自动恢复：" + res.err.Error()
			changed = s.syncDetailLocked() || changed
			s.mu.Unlock()
			if changed {
				s.notify()
			}
			continue
		}
		if !src.Live && res.eof {
			// EOF after a seek past the media only bounds audio length from above.
			endOfAudio, audioEnded = max(start, res.chunk.End), true
		}
		processed := max(start, res.chunk.End)
		everSucceeded = true
		consecutiveFailures = 0
		coverage = addCoverage(coverage, timeRange{start, processed})
		liveAt = processed
		cues := res.reply.cues(res.chunk)
		var preceding []string
		if cfg.TranslateMode == TranslateLLM && len(cues) > 0 {
			preceding = s.store.preceding(cues[0].Start)
		}
		added := s.store.Append(cues...)
		s.store.SetAhead(processed)
		changed := s.status.Kind != StatusRunning
		s.status.Kind = StatusRunning
		s.chunkWarn = cfg.localASRWarning()
		changed = s.syncDetailLocked() || changed
		if res.reply.Language != "" && s.status.DetectedLang != res.reply.Language {
			s.status.DetectedLang = res.reply.Language
			changed = true
		}
		if s.live && added > 0 {
			s.liveCueAt, s.liveReady = cues[0].Start, time.Now()
		}
		detected := s.status.DetectedLang
		s.mu.Unlock()
		if changed || added > 0 || processed > start {
			s.notify()
		}
		if jobs != nil && added > 0 {
			select {
			case jobs <- translationJob{cues, preceding, detected}:
			case <-s.ctx.Done():
				return
			}
		}
	}
}

type chunkResult struct {
	chunk     media.SubtitlePCM
	reply     transcription
	err       error
	permanent bool
	audioOK   bool
	eof       bool
}

func (s *subtitleSession) readAndTranscribeChunk(ctx context.Context, audio subtitleAudio, client *http.Client, cfg Config, live bool, start, length time.Duration, everSucceeded bool) chunkResult {
	started := time.Now()
	var chunk media.SubtitlePCM
	var readErr error
	for attempt := 0; ; attempt++ {
		readCtx, stopRead := context.WithTimeout(ctx, 35*time.Second)
		chunk, readErr = audio.Read(readCtx, start, length)
		timedOut := errors.Is(readErr, context.DeadlineExceeded) && ctx.Err() == nil
		stopRead()
		if timedOut {
			readErr = errors.New("读取音频超时，请检查播放网络或切换音轨")
		}
		if ctx.Err() != nil {
			return chunkResult{err: ctx.Err()}
		}
		if readErr == nil {
			if live && len(chunk.Samples) == 0 {
				readErr = errors.New("直播音频已中断，请重新打开 AI 字幕")
			} else if !live && max(start, chunk.End) == start {
				readErr = errors.New("音频解码器未返回可用的媒体时间")
			}
		}
		if readErr == nil || errors.Is(readErr, io.EOF) {
			break
		}
		if attempt >= maxChunkRetries || !sleepContext(ctx, s.retryDelay*time.Duration(attempt+1)) {
			return chunkResult{chunk: chunk, err: readErr}
		}
	}

	readTime := time.Since(started)
	isEOF := errors.Is(readErr, io.EOF)
	var reply transcription
	speech := hasSpeechEnergy(chunk.Samples)
	if speech {
		if !live && !isEOF {
			cutAtPause(&chunk)
		}
		for attempt := 0; ; attempt++ {
			var asrErr error
			reply, asrErr = transcribe(ctx, client, cfg, chunk.Samples)
			if asrErr == nil {
				break
			}
			if ctx.Err() != nil {
				return chunkResult{chunk: chunk, err: ctx.Err(), audioOK: true, eof: isEOF}
			}
			if cfg.LocalASR || isPermanentASRError(asrErr, everSucceeded) {
				return chunkResult{chunk: chunk, err: asrErr, permanent: true, audioOK: true, eof: isEOF}
			}
			if attempt >= maxChunkRetries || !sleepContext(ctx, s.retryDelay*time.Duration(attempt+1)) {
				return chunkResult{chunk: chunk, err: asrErr, audioOK: true, eof: isEOF}
			}
		}
	}
	if cfg.LocalASR {
		device := ""
		if cfg.workers != nil {
			device = cfg.workers.speech.device
		}
		log.Printf("aisub: %s chunk=%.2f..%.2f read=%s asr=%s speech=%t rms=%.5f cues=%d lang=%q device=%q",
			cfg.LocalModel(false).Name, chunk.Start.Seconds(), chunk.End.Seconds(), readTime.Round(time.Millisecond),
			(time.Since(started) - readTime).Round(time.Millisecond), speech, rms(chunk.Samples), len(reply.cues(chunk)), reply.Language, device)
	}
	return chunkResult{chunk: chunk, reply: reply, audioOK: true, eof: isEOF}
}

func isPermanentASRError(err error, everSucceeded bool) bool {
	if err == nil {
		return false
	}
	var status endpointStatus
	if errors.As(err, &status) {
		code := int(status)
		return code != http.StatusRequestTimeout && code != http.StatusTooManyRequests && code < 500
	}
	if !everSucceeded && errors.Is(err, errEndpointJSON) {
		return true
	}
	return strings.Contains(err.Error(), "接口地址无效")
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *subtitleSession) translate(t translator, jobs <-chan translationJob) {
	if t.cfg.workers != nil {
		defer t.cfg.workers.translation.close()
	}
	for job := range jobs {
		if s.ctx.Err() != nil {
			return
		}
		values, err := t.translate(s.ctx, job.cues, job.preceding, job.detected)
		if s.ctx.Err() != nil {
			return
		}
		var changed bool
		for i, value := range values {
			cue := job.cues[i]
			changed = s.store.SetTranslation(cue.Start, cue.Text, value) || changed
		}
		s.mu.Lock()
		if s.status.Kind == StatusRunning {
			s.transWarn = ""
			if err != nil {
				s.transWarn = "字幕翻译暂不可用，请检查翻译服务设置"
				if t.cfg.TranslateMode == TranslateLocal {
					s.transWarn = err.Error()
				}
			}
			changed = s.syncDetailLocked() || changed
		}
		s.mu.Unlock()
		if changed {
			s.notify()
		}
	}
}

func uncovered(ranges []timeRange, start, end time.Duration) (time.Duration, time.Duration) {
	for _, r := range ranges {
		if r.start > start {
			return start, min(end, r.start)
		}
		start = max(start, r.end)
		if start >= end {
			break
		}
	}
	return start, end
}

func addCoverage(ranges []timeRange, next timeRange) []timeRange {
	if next.end <= next.start {
		return ranges
	}
	first := 0
	for first < len(ranges) && ranges[first].end < next.start {
		first++
	}
	last := first
	for last < len(ranges) && ranges[last].start <= next.end {
		next.start = min(next.start, ranges[last].start)
		next.end = max(next.end, ranges[last].end)
		last++
	}
	return slices.Replace(ranges, first, last, next)
}

func cutAtPause(chunk *media.SubtitlePCM) {
	const frame = media.SubtitleSampleRate / 10
	for end := (len(chunk.Samples) - frame) / frame * frame; end >= 8*media.SubtitleSampleRate; end -= frame {
		if rms(chunk.Samples[end-frame:end+frame]) < 0.006 {
			chunk.Samples = chunk.Samples[:end]
			chunk.End = chunk.Start + time.Duration(end)*time.Second/media.SubtitleSampleRate
			return
		}
	}
}
