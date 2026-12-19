// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeChapterSource struct {
	id      string
	resolve func(ctx context.Context, ch ChapterInput, toneID int64) (ChapterAudio, error)
	calls   atomic.Int32
}

func (s *fakeChapterSource) ID() string {
	if s.id != "" {
		return s.id
	}
	return ProviderFanqie
}

func (s *fakeChapterSource) ResolveChapter(ctx context.Context, ch ChapterInput, toneID int64) (ChapterAudio, error) {
	s.calls.Add(1)
	if s.resolve != nil {
		return s.resolve(ctx, ch, toneID)
	}
	return ChapterAudio{}, errors.New("not configured")
}

type fakeChapterPlayer struct {
	mu      sync.Mutex
	audio   ChapterAudio
	playing bool
	closed  bool
	speed   float64
	volume  float64
	pos     time.Duration
	dur     time.Duration
	ended   bool
	err     error
	seeks   []time.Duration
}

func (p *fakeChapterPlayer) Play()  { p.mu.Lock(); p.playing = true; p.mu.Unlock() }
func (p *fakeChapterPlayer) Pause() { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *fakeChapterPlayer) Close() { p.mu.Lock(); p.playing = false; p.closed = true; p.mu.Unlock() }

func (p *fakeChapterPlayer) Seek(at time.Duration) {
	p.mu.Lock()
	p.pos = at
	p.seeks = append(p.seeks, at)
	p.ended = false
	p.mu.Unlock()
}

func (p *fakeChapterPlayer) SetSpeed(rate float64) { p.mu.Lock(); p.speed = rate; p.mu.Unlock() }
func (p *fakeChapterPlayer) SetVolume(v float64)   { p.mu.Lock(); p.volume = v; p.mu.Unlock() }

func (p *fakeChapterPlayer) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pos
}

func (p *fakeChapterPlayer) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dur
}

func (p *fakeChapterPlayer) Ended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

func (p *fakeChapterPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakeChapterPlayer) setPos(d time.Duration) {
	p.mu.Lock()
	p.pos = d
	p.mu.Unlock()
}

func (p *fakeChapterPlayer) setDur(d time.Duration) {
	p.mu.Lock()
	p.dur = d
	p.mu.Unlock()
}

func (p *fakeChapterPlayer) setEnded() {
	p.mu.Lock()
	p.playing = false
	p.ended = true
	p.mu.Unlock()
}

func (p *fakeChapterPlayer) setErr(err error) {
	p.mu.Lock()
	p.playing = false
	p.err = err
	p.mu.Unlock()
}

func TestNormalizeProviderSupportsFanqieAndPreservesDefault(t *testing.T) {
	cases := map[string]string{
		"fanqie":   ProviderFanqie,
		" FANQIE ": ProviderFanqie,
		"openai":   ProviderOpenAI,
		"system":   ProviderSystem,
		"":         ProviderSystem,
		"unknown":  ProviderSystem,
	}
	for in, want := range cases {
		if got := NormalizeProvider(in); got != want {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChapterTimelineExactInterpolatedAndWeightedFallback(t *testing.T) {
	paras := []string{
		"第一段短句。",
		"   ", // non-speakable blank paragraph
		"第二段稍微长一些的正文。",
		"第三段紧接着上文展开。",
		"第四段收尾。",
	}
	dur := 40 * time.Second

	// 1) Aligned paraStartMS with an unmapped middle paragraph (para 3) is accepted and interpolated.
	exact := NewChapterTimeline(paras, dur, map[int]int64{
		0: 0,
		2: 8000,
		4: 30000,
	})
	if exact.StartOf(0) != 0 || exact.StartOf(2) != 8*time.Second || exact.StartOf(4) != 30*time.Second {
		t.Fatalf("exact timeline starts wrong: p0=%v p2=%v p4=%v", exact.StartOf(0), exact.StartOf(2), exact.StartOf(4))
	}
	p3Start := exact.StartOf(3)
	if p3Start <= 8*time.Second || p3Start >= 30*time.Second {
		t.Fatalf("expected interpolated p3 start strictly inside (8s, 30s), got %v", p3Start)
	}
	if got := exact.ParaAt(0); got != 0 {
		t.Fatalf("ParaAt(0) = %d, want 0", got)
	}
	if got := exact.ParaAt(9 * time.Second); got != 2 {
		t.Fatalf("ParaAt(9s) = %d, want 2 (skipping blank para 1)", got)
	}
	if got := exact.ParaAt(p3Start + time.Millisecond); got != 3 {
		t.Fatalf("ParaAt(p3Start+1ms) = %d, want 3", got)
	}
	if got := exact.ParaAt(35 * time.Second); got != 4 {
		t.Fatalf("ParaAt(35s) = %d, want 4", got)
	}
	if got := exact.ParaAt(-time.Second); got != 0 {
		t.Fatalf("ParaAt(-1s) = %d, want clamped 0", got)
	}
	if got := exact.ParaAt(99 * time.Second); got != 4 {
		t.Fatalf("ParaAt(99s) = %d, want clamped 4", got)
	}

	// 2) Audiobook intro-jingle distortion: short para 0 (<80 runes) with >20s gap to para 2 is rejected.
	distorted := NewChapterTimeline(paras, 120*time.Second, map[int]int64{
		0: 0,
		2: 26500,
		3: 33520,
		4: 45000,
	})
	if distorted.StartOf(2) == 26500*time.Millisecond {
		t.Fatalf("audiobook-distorted paraStartMS should have been rejected, got StartOf(2)=%v", distorted.StartOf(2))
	}
	if distorted.StartOf(0) != 0 {
		t.Fatalf("weighted fallback StartOf(0) = %v, want 0", distorted.StartOf(0))
	}

	// 3) Second distortion guard: >=6 speakable paragraphs with start[p1] > duration/3 is rejected
	// even when p0 has >= 80 runes.
	longFirst := "这是一段非常长的前情提要段落用来测试超过八十个汉字时依然会被章首占比保护规则拦截的边界情况，春江潮水连海平，海上明月共潮生，滟滟随波千万里，何处春江无月明，江流宛转绕芳甸，月照花林皆似霰。"
	sixParas := []string{longFirst, "第二段", "第三段", "第四段", "第五段", "第六段"}
	distortedRatio := NewChapterTimeline(sixParas, 60*time.Second, map[int]int64{
		0: 0,
		1: 25000, // > 60s/3 = 20s
		2: 30000,
	})
	if distortedRatio.StartOf(1) == 25*time.Second {
		t.Fatalf("expected >duration/3 first-gap timestamps to be rejected, got StartOf(1)=%v", distortedRatio.StartOf(1))
	}

	// 4) Non-monotonic timestamps are rejected in favor of rune-weighted timeline.
	nonMono := NewChapterTimeline(paras, dur, map[int]int64{
		0: 0,
		2: 15000,
		3: 10000,
	})
	if nonMono.StartOf(2) >= nonMono.StartOf(3) {
		t.Fatalf("expected monotonic weighted timeline after rejecting non-monotonic timestamps: p2=%v p3=%v", nonMono.StartOf(2), nonMono.StartOf(3))
	}

	// 5) Rune-weighted StartOf / ParaAt round-trip on all speakable paragraphs.
	weighted := NewChapterTimeline(paras, 100*time.Second, nil)
	for _, idx := range []int{0, 2, 3, 4} {
		at := weighted.StartOf(idx)
		if got := weighted.ParaAt(at); got != idx {
			t.Errorf("weighted round-trip para %d: StartOf=%v -> ParaAt=%d", idx, at, got)
		}
	}
	// Nearest speakable for blank para 1 is para 2 (tie broken forward).
	if weighted.StartOf(1) != weighted.StartOf(2) {
		t.Errorf("StartOf(blank 1) = %v, want nearest speakable %v", weighted.StartOf(1), weighted.StartOf(2))
	}
}

func TestEngineChapterAudioPlaybackSeekControlsAndChapterDone(t *testing.T) {
	ch := ChapterInput{
		SourceID: "fanqie",
		BookID:   "7143038691944959011",
		ItemID:   "7173216089122439711",
		Title:    "第一章",
		Paragraphs: []string{
			"第一段正文内容。",
			"",
			"第二段正文内容。",
			"第三段正文内容。",
			"第四段正文内容。",
		},
	}

	var playersMu sync.Mutex
	var players []*fakeChapterPlayer
	var gotToneID int64

	src := &fakeChapterSource{
		resolve: func(_ context.Context, _ ChapterInput, toneID int64) (ChapterAudio, error) {
			gotToneID = toneID
			return ChapterAudio{
				StreamURL:  "https://cdn.example/ch1.mp4",
				DecryptKey: make([]byte, 16),
				Duration:   40 * time.Second,
				ToneID:     80,
				ToneLabel:  "多角色 · 升级版",
				ParaStartMS: map[int]int64{
					0: 0,
					2: 10000,
					3: 20000,
					4: 30000,
				},
			}, nil
		},
	}

	var statesMu sync.Mutex
	var states []State
	chapterDoneCount := 0

	eng := NewEngine(EngineOptions{
		ChapterSource: src,
		NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
			fp := &fakeChapterPlayer{audio: audio, dur: audio.Duration}
			playersMu.Lock()
			players = append(players, fp)
			playersMu.Unlock()
			return fp, nil
		},
		ToneID:              80,
		ChapterPollInterval: 15 * time.Millisecond,
		Speed:               1.25,
		Volume:              0.8,
		OnState: func(st State) {
			statesMu.Lock()
			states = append(states, st)
			if st.ChapterDone {
				chapterDoneCount++
			}
			statesMu.Unlock()
		},
	})
	defer func() {
		eng.Stop()
		eng.Wait()
	}()

	// Start at paragraph 2 -> seeks to 10s and highlights para 2.
	eng.Start(ch, 2)
	waitCond(t, 2*time.Second, "chapter audio playing at para 2", func() bool {
		st := eng.State()
		return st.Playing && st.ChapterAudio && !st.Loading && st.ParaIdx == 2
	})

	if gotToneID != 80 {
		t.Fatalf("ResolveChapter toneID = %d, want 80", gotToneID)
	}
	st := eng.State()
	if st.ToneID != 80 || st.ToneLabel != "多角色 · 升级版" || st.Duration != 40*time.Second || st.Position != 10*time.Second {
		t.Fatalf("unexpected chapter state: %+v", st)
	}

	playersMu.Lock()
	cp := players[0]
	playersMu.Unlock()

	cp.mu.Lock()
	if !cp.playing || cp.speed != 1.25 || cp.volume != 0.8 || len(cp.seeks) != 1 || cp.seeks[0] != 10*time.Second {
		t.Fatalf("unexpected player init: playing=%v speed=%v vol=%v seeks=%v", cp.playing, cp.speed, cp.volume, cp.seeks)
	}
	cp.mu.Unlock()

	// Advance playback position to 22s -> poll moves active paragraph to 3 and updates Position.
	cp.setPos(22 * time.Second)
	waitCond(t, 2*time.Second, "poll advances to para 3", func() bool {
		s := eng.State()
		return s.ParaIdx == 3 && s.Position == 22*time.Second
	})

	// StepParagraph(+1) seeks to para 4 (30s); StepParagraph(-1) seeks back to para 3 (20s).
	eng.StepParagraph(1)
	if s := eng.State(); s.ParaIdx != 4 || s.Position != 30*time.Second {
		t.Fatalf("after StepParagraph(+1): para=%d pos=%v, want 4 / 30s", s.ParaIdx, s.Position)
	}
	eng.StepParagraph(-1)
	if s := eng.State(); s.ParaIdx != 3 || s.Position != 20*time.Second {
		t.Fatalf("after StepParagraph(-1): para=%d pos=%v, want 3 / 20s", s.ParaIdx, s.Position)
	}

	// Seek directly to 5s (para 0) and verify clamping past duration.
	eng.Seek(5 * time.Second)
	if s := eng.State(); s.ParaIdx != 0 || s.Position != 5*time.Second {
		t.Fatalf("after Seek(5s): para=%d pos=%v, want 0 / 5s", s.ParaIdx, s.Position)
	}
	eng.Seek(999 * time.Second)
	if s := eng.State(); s.Position != 40*time.Second || s.ParaIdx != 4 {
		t.Fatalf("after clamped Seek(999s): para=%d pos=%v, want 4 / 40s", s.ParaIdx, s.Position)
	}

	// Pause, Resume, SetSpeed, SetVolume propagate to ChapterPlayer.
	eng.Pause()
	cp.mu.Lock()
	if cp.playing {
		t.Fatal("expected ChapterPlayer paused")
	}
	cp.mu.Unlock()

	eng.SetSpeed(1.5)
	eng.SetVolume(0.4)
	eng.Resume()
	cp.mu.Lock()
	if !cp.playing || cp.speed != 1.5 || cp.volume != 0.4 {
		t.Fatalf("after resume/speed/vol: playing=%v speed=%v vol=%v", cp.playing, cp.speed, cp.volume)
	}
	cp.mu.Unlock()

	// Ended() emits ChapterDone once and closes player.
	cp.setEnded()
	waitCond(t, 2*time.Second, "chapter done", func() bool {
		statesMu.Lock()
		defer statesMu.Unlock()
		return chapterDoneCount == 1 && !eng.State().Active
	})
	eng.Wait()

	cp.mu.Lock()
	if !cp.closed {
		t.Fatal("expected ChapterPlayer closed after Ended")
	}
	cp.mu.Unlock()
}

func TestEngineChapterAudioFallbackOnResolveAndPlayerErrors(t *testing.T) {
	ch := ChapterInput{
		SourceID:   "fanqie",
		BookID:     "7143038691944959011",
		ItemID:     "7173216089122439711",
		Paragraphs: []string{"第一段", "第二段"},
	}

	for _, tc := range []struct {
		name       string
		resolveErr error
		playerErr  error
	}{
		{name: "resolve error", resolveErr: errors.New("upstream 503")},
		// What Media Foundation says on Windows when it cannot open a stream.
		{name: "player open error", playerErr: errors.New("media: MFCreateSourceReaderFromURL: 0xC00D36C4")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			fallback := &fakeProvider{id: ProviderSystem}
			var fbNoticeCount atomic.Int32
			src := &fakeChapterSource{
				resolve: func(_ context.Context, _ ChapterInput, _ int64) (ChapterAudio, error) {
					if tc.resolveErr != nil {
						return ChapterAudio{}, tc.resolveErr
					}
					return ChapterAudio{
						StreamURL: "https://cdn.example/a.mp4",
						Duration:  20 * time.Second,
						ToneID:    80,
						ToneLabel: "多角色 · 升级版",
					}, nil
				},
			}
			eng := NewEngine(EngineOptions{
				ChapterSource: src,
				NewChapterPlayer: func(_ context.Context, _ ChapterAudio) (ChapterPlayer, error) {
					if tc.playerErr != nil {
						return nil, tc.playerErr
					}
					return &fakeChapterPlayer{}, nil
				},
				Fallback:            fallback,
				FallbackSystem:      true,
				FallbackVoice:       "Tingting",
				ChapterPollInterval: 15 * time.Millisecond,
				NewPlayer: func(clip AudioClip) (AudioPlayer, error) {
					return &fakePlayer{clip: clip}, nil
				},
				OnState: func(st State) {
					if st.FallbackNotice {
						fbNoticeCount.Add(1)
					}
				},
			})
			defer func() {
				eng.Stop()
				eng.Wait()
			}()

			eng.Start(ch, 0)
			waitCond(t, 2*time.Second, "fallback playing", func() bool {
				st := eng.State()
				return st.Playing && st.UsingFallback && !st.ChapterAudio && st.ParaIdx == 0
			})
			if got := fbNoticeCount.Load(); got != 1 {
				t.Fatalf("FallbackNotice count = %d, want 1", got)
			}
			if fallback.calls.Load() < 1 {
				t.Fatalf("expected fallback provider to synthesize, calls=%d", fallback.calls.Load())
			}
			cause := errors.Join(tc.resolveErr, tc.playerErr)
			if want := "falling back to the system voice: " + cause.Error(); !strings.Contains(logs.String(), want) {
				t.Fatalf("log = %q, want it to carry %q", logs.String(), want)
			}
		})
	}
}

// lockedLog holds the log package's lines, which the engine writes from its
// goroutines.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLog sends the log package's lines to the returned buffer for the
// rest of the test.
func captureLog(t *testing.T) *lockedLog {
	t.Helper()
	l := &lockedLog{}
	prev := log.Writer()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev) })
	return l
}

func TestEngineChapterAudioStopCancelsInFlightResolveWithoutFallback(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	fallback := &fakeProvider{id: ProviderSystem}

	src := &fakeChapterSource{
		resolve: func(ctx context.Context, _ ChapterInput, _ int64) (ChapterAudio, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return ChapterAudio{}, ctx.Err()
		},
	}

	eng := NewEngine(EngineOptions{
		ChapterSource: src,
		NewChapterPlayer: func(_ context.Context, _ ChapterAudio) (ChapterPlayer, error) {
			return &fakeChapterPlayer{}, nil
		},
		Fallback:       fallback,
		FallbackSystem: true,
		NewPlayer: func(clip AudioClip) (AudioPlayer, error) {
			return &fakePlayer{clip: clip}, nil
		},
	})

	eng.Start(ChapterInput{
		BookID:     "b1",
		ItemID:     "c1",
		Paragraphs: []string{"慢速解析章节"},
	}, 0)

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("chapter resolve never started")
	}

	eng.Stop()

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("Stop did not cancel in-flight chapter resolve")
	}
	eng.Wait()

	if fallback.calls.Load() != 0 {
		t.Fatalf("fallback ran %d times on canceled chapter resolve, want 0", fallback.calls.Load())
	}
	if st := eng.State(); st.Active || st.Playing || st.Loading || st.ChapterAudio {
		t.Fatalf("engine not idle after Stop: %+v", st)
	}
}

func TestEngineChapterAudioRuntimeErrorAndRetry(t *testing.T) {
	var attempts atomic.Int32
	var playersMu sync.Mutex
	var players []*fakeChapterPlayer

	src := &fakeChapterSource{
		resolve: func(_ context.Context, _ ChapterInput, _ int64) (ChapterAudio, error) {
			attempts.Add(1)
			return ChapterAudio{
				StreamURL: "https://cdn.example/ch.mp4",
				Duration:  20 * time.Second,
				ToneID:    51,
				ToneLabel: "多角色 · 经典版",
			}, nil
		},
	}

	eng := NewEngine(EngineOptions{
		ChapterSource: src,
		NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
			fp := &fakeChapterPlayer{audio: audio, dur: audio.Duration}
			playersMu.Lock()
			players = append(players, fp)
			playersMu.Unlock()
			return fp, nil
		},
		ChapterPollInterval: 15 * time.Millisecond,
	})
	defer func() {
		eng.Stop()
		eng.Wait()
	}()

	eng.Start(ChapterInput{
		BookID:     "b1",
		ItemID:     "c1",
		Paragraphs: []string{"第一段", "第二段"},
	}, 0)
	waitCond(t, 2*time.Second, "initial play", func() bool { return eng.State().Playing })

	playersMu.Lock()
	p0 := players[0]
	playersMu.Unlock()
	p0.setErr(errors.New("stream disconnected"))

	waitCond(t, 2*time.Second, "runtime error paused state", func() bool {
		st := eng.State()
		return st.Active && st.Paused && !st.Playing && st.ErrMsg == "stream disconnected"
	})

	// Resume retries chapter playback.
	eng.Resume()
	waitCond(t, 2*time.Second, "resumed after retry", func() bool {
		st := eng.State()
		return st.Playing && st.ErrMsg == "" && attempts.Load() == 2
	})
}
