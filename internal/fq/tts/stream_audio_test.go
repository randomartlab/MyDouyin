// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package tts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeStreamSource struct {
	id    string
	fetch func(ctx context.Context, ch ChapterInput, toneID int64, taskID string) (StreamBatch, error)
	calls atomic.Int32
}

func (s *fakeStreamSource) ID() string {
	if s.id != "" {
		return s.id
	}
	return ProviderFanqie
}

func (s *fakeStreamSource) FetchBatch(ctx context.Context, ch ChapterInput, toneID int64, taskID string) (StreamBatch, error) {
	s.calls.Add(1)
	if s.fetch != nil {
		return s.fetch(ctx, ch, toneID, taskID)
	}
	return StreamBatch{}, errors.New("stream source not configured")
}

type testFallbackReasonErr struct {
	reason string
	msg    string
}

func (e testFallbackReasonErr) Error() string                { return e.msg }
func (e testFallbackReasonErr) StreamFallbackReason() string { return e.reason }

func TestEngineStreamTTSPollingDedupPrefetchHighlightAndChapterDone(t *testing.T) {
	ch := ChapterInput{
		SourceID: "fanqie",
		BookID:   "7143038691944959011",
		ItemID:   "7173216089122439711",
		Title:    "第一章",
		Paragraphs: []string{
			"第一段正文。",
			"第二段正文。",
			"第三段正文。",
		},
	}

	decryptKey := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

	var pollMu sync.Mutex
	var seenTaskIDs []string
	src := &fakeStreamSource{
		fetch: func(_ context.Context, _ ChapterInput, toneID int64, taskID string) (StreamBatch, error) {
			pollMu.Lock()
			seenTaskIDs = append(seenTaskIDs, taskID)
			pollMu.Unlock()

			if taskID == "" {
				return StreamBatch{
					TaskID:               "task-page-1",
					ToneID:               toneID,
					ToneLabel:            "多角色 · 升级版",
					DecryptKey:           decryptKey,
					IsEnd:                false,
					ReqGap:               10 * time.Millisecond,
					PredictTotalDuration: 15 * time.Second,
					Segments: []StreamSegment{
						{
							PartNo:        1,
							SentenceIndex: 1,
							URL:           "https://cdn.example/seg1.mp4",
							Duration:      5 * time.Second,
							ParaIndex:     0,
							HasParaIndex:  true,
						},
						{
							PartNo:        2,
							SentenceIndex: 2,
							URL:           "", // empty URL must be skipped
							Duration:      2 * time.Second,
						},
					},
				}, nil
			}
			// Page 2 repeats seg1 (must be deduplicated) and adds seg2 + seg3.
			return StreamBatch{
				TaskID:               taskID,
				ToneID:               toneID,
				ToneLabel:            "多角色 · 升级版",
				IsEnd:                true,
				PredictTotalDuration: 15 * time.Second,
				Segments: []StreamSegment{
					{
						PartNo:        1,
						SentenceIndex: 1,
						URL:           "https://cdn.example/seg1-dup.mp4",
						Duration:      5 * time.Second,
						ParaIndex:     0,
						HasParaIndex:  true,
					},
					{
						PartNo:        2,
						SentenceIndex: 2,
						URL:           "https://cdn.example/seg2.mp4",
						Duration:      4 * time.Second,
						ParaIndex:     1,
						HasParaIndex:  true,
					},
					{
						PartNo:        3,
						SentenceIndex: 3,
						URL:           "https://cdn.example/seg3.mp4",
						Duration:      6 * time.Second,
						ParaIndex:     2,
						HasParaIndex:  true,
					},
				},
			}, nil
		},
	}

	var playersMu sync.Mutex
	var players []*fakeChapterPlayer
	var statesMu sync.Mutex
	var chapterDoneCount int

	eng := NewEngine(EngineOptions{
		StreamSource: src,
		NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
			fp := &fakeChapterPlayer{audio: audio, dur: audio.Duration}
			playersMu.Lock()
			players = append(players, fp)
			playersMu.Unlock()
			return fp, nil
		},
		ToneID:              80,
		ChapterPollInterval: 10 * time.Millisecond,
		Speed:               1.25,
		Volume:              0.75,
		OnState: func(st State) {
			if st.ChapterDone {
				statesMu.Lock()
				chapterDoneCount++
				statesMu.Unlock()
			}
		},
	})
	defer func() {
		eng.Stop()
		eng.Wait()
	}()

	eng.Start(ch, 0)

	// Wait until seg 0 is playing AND seg 1 has been pre-opened in background after page 2 arrives.
	waitCond(t, 2*time.Second, "seg0 playing and seg1 prefetched", func() bool {
		st := eng.State()
		playersMu.Lock()
		n := len(players)
		playersMu.Unlock()
		return st.Playing && st.StreamTTS && st.ChapterAudio && st.ParaIdx == 0 && n >= 2
	})

	st := eng.State()
	if st.ToneID != 80 || st.ToneLabel != "多角色 · 升级版" || st.Duration != 15*time.Second {
		t.Fatalf("unexpected initial stream state: %+v", st)
	}

	playersMu.Lock()
	p0, p1 := players[0], players[1]
	playersMu.Unlock()

	if p0.audio.StreamURL != "https://cdn.example/seg1.mp4" || len(p0.audio.DecryptKey) != 16 {
		t.Fatalf("unexpected p0 audio: url=%q keyLen=%d", p0.audio.StreamURL, len(p0.audio.DecryptKey))
	}
	if p1.audio.StreamURL != "https://cdn.example/seg2.mp4" {
		t.Fatalf("expected seg2 pre-opened (deduping seg1), got %q", p1.audio.StreamURL)
	}
	p0.mu.Lock()
	if !p0.playing || p0.speed != 1.25 || p0.volume != 0.75 {
		t.Fatalf("p0 init wrong: playing=%v speed=%v vol=%v", p0.playing, p0.speed, p0.volume)
	}
	p0.mu.Unlock()
	p1.mu.Lock()
	if p1.playing {
		t.Fatal("prefetched p1 must remain paused until p0 ends")
	}
	p1.mu.Unlock()

	// Advance p0 to 2s -> cumulative position reflects 2s.
	p0.setPos(2 * time.Second)
	waitCond(t, 2*time.Second, "seg0 position 2s", func() bool {
		return eng.State().Position == 2*time.Second
	})

	// Finish p0 -> switches immediately to prefetched p1 (para 1, baseOffset 5s) and pre-opens seg3.
	p0.setEnded()
	waitCond(t, 2*time.Second, "seg1 playing at para 1 and seg2 prefetched", func() bool {
		s := eng.State()
		playersMu.Lock()
		n := len(players)
		playersMu.Unlock()
		return s.Playing && s.ParaIdx == 1 && s.Position == 5*time.Second && n == 3
	})

	p0.mu.Lock()
	if !p0.closed {
		t.Fatal("expected p0 closed after transitioning to p1")
	}
	p0.mu.Unlock()

	// Advance p1 to 2s -> cumulative position is 5s + 2s = 7s.
	p1.setPos(2 * time.Second)
	waitCond(t, 2*time.Second, "cumulative position 7s", func() bool {
		return eng.State().Position == 7*time.Second
	})

	// Finish p1 -> moves to p2 (para 2, baseOffset 9s).
	p1.setEnded()
	waitCond(t, 2*time.Second, "seg2 playing at para 2", func() bool {
		s := eng.State()
		return s.Playing && s.ParaIdx == 2 && s.Position == 9*time.Second
	})

	playersMu.Lock()
	p2 := players[2]
	playersMu.Unlock()
	if p2.audio.StreamURL != "https://cdn.example/seg3.mp4" {
		t.Fatalf("p2 url = %q, want seg3.mp4", p2.audio.StreamURL)
	}

	// Finish final segment -> ChapterDone emitted once and all players closed.
	p2.setEnded()
	waitCond(t, 2*time.Second, "chapter done after final segment", func() bool {
		statesMu.Lock()
		done := chapterDoneCount
		statesMu.Unlock()
		return done == 1 && !eng.State().Active
	})
	eng.Wait()

	pollMu.Lock()
	if len(seenTaskIDs) != 2 || seenTaskIDs[0] != "" || seenTaskIDs[1] != "task-page-1" {
		t.Fatalf("unexpected poll task IDs: %v", seenTaskIDs)
	}
	pollMu.Unlock()

	playersMu.Lock()
	for i, p := range players {
		p.mu.Lock()
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			t.Errorf("player %d was not closed", i)
		}
	}
	playersMu.Unlock()
}

func TestEngineStreamTTSOffAudioSwitchesToWholeChapterWithoutPolling(t *testing.T) {
	ch := ChapterInput{
		SourceID: "fanqie",
		BookID:   "7143038691944959011",
		ItemID:   "7173216089122439711",
		Paragraphs: []string{
			"第一段。",
			"第二段。",
		},
	}

	src := &fakeStreamSource{
		fetch: func(_ context.Context, _ ChapterInput, toneID int64, _ string) (StreamBatch, error) {
			return StreamBatch{
				ToneID:    toneID,
				ToneLabel: "多角色 · 经典版",
				OffAudio: &ChapterAudio{
					StreamURL: "https://cdn.example/off-ch1.mp4",
					Duration:  20 * time.Second,
					ToneID:    toneID,
					ToneLabel: "多角色 · 经典版",
					ParaStartMS: map[int]int64{
						0: 0,
						1: 10000,
					},
				},
			}, nil
		},
	}

	var playersMu sync.Mutex
	var players []*fakeChapterPlayer
	var doneCount atomic.Int32

	eng := NewEngine(EngineOptions{
		StreamSource: src,
		NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
			fp := &fakeChapterPlayer{audio: audio, dur: audio.Duration}
			playersMu.Lock()
			players = append(players, fp)
			playersMu.Unlock()
			return fp, nil
		},
		ToneID:              51,
		ChapterPollInterval: 10 * time.Millisecond,
		OnState: func(st State) {
			if st.ChapterDone {
				doneCount.Add(1)
			}
		},
	})
	defer func() {
		eng.Stop()
		eng.Wait()
	}()

	eng.Start(ch, 1)
	waitCond(t, 2*time.Second, "off_audio whole-chapter playing at para 1", func() bool {
		st := eng.State()
		return st.Playing && st.ChapterAudio && !st.StreamTTS && st.ParaIdx == 1 && st.Position == 10*time.Second
	})

	if got := src.calls.Load(); got != 1 {
		t.Fatalf("OffAudio should not poll stream source, calls=%d", got)
	}

	playersMu.Lock()
	cp := players[0]
	playersMu.Unlock()
	if cp.audio.StreamURL != "https://cdn.example/off-ch1.mp4" {
		t.Fatalf("off audio url = %q", cp.audio.StreamURL)
	}

	cp.setEnded()
	waitCond(t, 2*time.Second, "off_audio chapter done", func() bool {
		return doneCount.Load() == 1 && !eng.State().Active
	})
}

func TestEngineStreamTTSStepParagraphControlsAndStopCleanly(t *testing.T) {
	ch := ChapterInput{
		SourceID: "fanqie",
		BookID:   "7143038691944959011",
		ItemID:   "7173216089122439711",
		Paragraphs: []string{
			"第一段。",
			"第二段。",
			"第三段。",
			"第四段。",
		},
	}

	src := &fakeStreamSource{
		fetch: func(_ context.Context, _ ChapterInput, toneID int64, _ string) (StreamBatch, error) {
			return StreamBatch{
				ToneID:    toneID,
				ToneLabel: "多角色 · 升级版",
				IsEnd:     true,
				Segments: []StreamSegment{
					{PartNo: 1, SentenceIndex: 1, URL: "https://cdn.example/s0.mp4", Duration: 3 * time.Second, ParaIndex: 0, HasParaIndex: true},
					{PartNo: 2, SentenceIndex: 2, URL: "https://cdn.example/s1.mp4", Duration: 4 * time.Second, ParaIndex: 1, HasParaIndex: true},
					{PartNo: 3, SentenceIndex: 3, URL: "https://cdn.example/s2.mp4", Duration: 5 * time.Second, ParaIndex: 2, HasParaIndex: true},
					{PartNo: 4, SentenceIndex: 4, URL: "https://cdn.example/s3.mp4", Duration: 6 * time.Second, ParaIndex: 3, HasParaIndex: true},
				},
			}, nil
		},
	}

	var playersMu sync.Mutex
	var players []*fakeChapterPlayer
	var byURL = map[string][]*fakeChapterPlayer{}

	eng := NewEngine(EngineOptions{
		StreamSource: src,
		NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
			fp := &fakeChapterPlayer{audio: audio, dur: audio.Duration}
			playersMu.Lock()
			players = append(players, fp)
			byURL[audio.StreamURL] = append(byURL[audio.StreamURL], fp)
			playersMu.Unlock()
			return fp, nil
		},
		ToneID:              80,
		ChapterPollInterval: 10 * time.Millisecond,
	})
	defer func() {
		eng.Stop()
		eng.Wait()
	}()

	// Start at para 1 -> skips s0, plays s1 and pre-opens s2.
	eng.Start(ch, 1)
	waitCond(t, 2*time.Second, "s1 playing and s2 prefetched", func() bool {
		st := eng.State()
		playersMu.Lock()
		n := len(players)
		playersMu.Unlock()
		return st.Playing && st.StreamTTS && st.ParaIdx == 1 && st.Position == 3*time.Second && n >= 2
	})

	// StepParagraph(+1) jumps to para 2 (s2, already prefetched -> reused, pre-opens s3).
	eng.StepParagraph(1)
	waitCond(t, 2*time.Second, "jumped to para 2 (s2)", func() bool {
		st := eng.State()
		playersMu.Lock()
		s2List := byURL["https://cdn.example/s2.mp4"]
		var s2Playing bool
		if len(s2List) > 0 {
			s2List[len(s2List)-1].mu.Lock()
			s2Playing = s2List[len(s2List)-1].playing
			s2List[len(s2List)-1].mu.Unlock()
		}
		playersMu.Unlock()
		return st.Playing && st.ParaIdx == 2 && st.Position == 7*time.Second && s2Playing
	})

	// StepParagraph(-1) jumps back to para 1 (s1) and cancels/closes obsolete prefetched s3!
	eng.StepParagraph(-1)
	waitCond(t, 2*time.Second, "jumped back to para 1 (s1)", func() bool {
		st := eng.State()
		playersMu.Lock()
		s1List := byURL["https://cdn.example/s1.mp4"]
		var s1SecondPlaying bool
		if len(s1List) >= 2 {
			s1List[len(s1List)-1].mu.Lock()
			s1SecondPlaying = s1List[len(s1List)-1].playing
			s1List[len(s1List)-1].mu.Unlock()
		}
		playersMu.Unlock()
		return st.Playing && st.ParaIdx == 1 && s1SecondPlaying
	})

	// Verify Pause / Resume / SetSpeed / SetVolume propagate to the active segment player.
	eng.Pause()
	eng.SetSpeed(1.5)
	eng.SetVolume(0.35)
	playersMu.Lock()
	curS1 := byURL["https://cdn.example/s1.mp4"][len(byURL["https://cdn.example/s1.mp4"])-1]
	playersMu.Unlock()
	curS1.mu.Lock()
	if curS1.playing || curS1.speed != 1.5 || curS1.volume != 0.35 {
		t.Fatalf("after pause/speed/vol: playing=%v speed=%v vol=%v", curS1.playing, curS1.speed, curS1.volume)
	}
	curS1.mu.Unlock()

	eng.Resume()
	curS1.mu.Lock()
	if !curS1.playing {
		t.Fatal("expected active segment player playing after Resume")
	}
	curS1.mu.Unlock()

	// Stop + Wait closes every opened player (including prefetched ones) with zero leaks.
	eng.Stop()
	eng.Wait()

	playersMu.Lock()
	for i, p := range players {
		p.mu.Lock()
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			t.Errorf("player %d (%s) not closed after Stop+Wait", i, p.audio.StreamURL)
		}
	}
	playersMu.Unlock()
}

func TestEngineStreamTTSThreeTierFallback(t *testing.T) {
	ch := ChapterInput{
		SourceID:   "fanqie",
		BookID:     "7143038691944959011",
		ItemID:     "7173216089122439711",
		Paragraphs: []string{"第一段", "第二段"},
	}

	t.Run("stream gate error falls back to chapter audio", func(t *testing.T) {
		var noticesMu sync.Mutex
		var notices []string

		streamSrc := &fakeStreamSource{
			fetch: func(_ context.Context, _ ChapterInput, _ int64, _ string) (StreamBatch, error) {
				return StreamBatch{}, testFallbackReasonErr{reason: StreamFallbackGate, msg: "code 102049"}
			},
		}
		chapSrc := &fakeChapterSource{
			resolve: func(_ context.Context, _ ChapterInput, toneID int64) (ChapterAudio, error) {
				return ChapterAudio{
					StreamURL: "https://cdn.example/ch-fallback.mp4",
					Duration:  25 * time.Second,
					ToneID:    toneID,
					ToneLabel: "多角色 · 升级版",
				}, nil
			},
		}
		fallback := &fakeProvider{id: ProviderSystem}

		eng := NewEngine(EngineOptions{
			StreamSource:  streamSrc,
			StreamFirst:   true,
			ChapterSource: chapSrc,
			NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
				return &fakeChapterPlayer{audio: audio, dur: audio.Duration}, nil
			},
			Fallback:            fallback,
			FallbackSystem:      true,
			ToneID:              80,
			ChapterPollInterval: 10 * time.Millisecond,
			NewPlayer: func(clip AudioClip) (AudioPlayer, error) {
				return &fakePlayer{clip: clip}, nil
			},
			OnState: func(st State) {
				if st.StreamFallbackNotice {
					noticesMu.Lock()
					notices = append(notices, st.StreamFallbackReason)
					noticesMu.Unlock()
				}
			},
		})
		defer func() {
			eng.Stop()
			eng.Wait()
		}()

		eng.Start(ch, 0)
		waitCond(t, 2*time.Second, "chapter audio fallback playing", func() bool {
			st := eng.State()
			return st.Playing && st.ChapterAudio && !st.StreamTTS && !st.UsingFallback
		})

		noticesMu.Lock()
		gotNotices := append([]string(nil), notices...)
		noticesMu.Unlock()
		if len(gotNotices) != 1 || gotNotices[0] != StreamFallbackGate {
			t.Fatalf("StreamFallbackNotice reasons = %v, want [%q]", gotNotices, StreamFallbackGate)
		}
		if fallback.calls.Load() != 0 {
			t.Fatalf("system fallback should not have run when chapter source succeeded, calls=%d", fallback.calls.Load())
		}
	})

	t.Run("stream auth error and chapter failure falls back to system TTS", func(t *testing.T) {
		logs := captureLog(t)
		var mu sync.Mutex
		var streamReasons []string
		var sysFallbackNotices int

		streamSrc := &fakeStreamSource{
			fetch: func(_ context.Context, _ ChapterInput, _ int64, _ string) (StreamBatch, error) {
				return StreamBatch{}, testFallbackReasonErr{reason: StreamFallbackAuth, msg: "not signed in"}
			},
		}
		chapSrc := &fakeChapterSource{
			resolve: func(_ context.Context, _ ChapterInput, _ int64) (ChapterAudio, error) {
				return ChapterAudio{}, errors.New("playinfo 502")
			},
		}
		fallback := &fakeProvider{id: ProviderSystem}

		eng := NewEngine(EngineOptions{
			StreamSource:  streamSrc,
			StreamFirst:   true,
			ChapterSource: chapSrc,
			NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
				return &fakeChapterPlayer{audio: audio, dur: audio.Duration}, nil
			},
			Fallback:            fallback,
			FallbackSystem:      true,
			ToneID:              80,
			ChapterPollInterval: 10 * time.Millisecond,
			NewPlayer: func(clip AudioClip) (AudioPlayer, error) {
				return &fakePlayer{clip: clip}, nil
			},
			OnState: func(st State) {
				mu.Lock()
				if st.StreamFallbackNotice {
					streamReasons = append(streamReasons, st.StreamFallbackReason)
				}
				if st.FallbackNotice {
					sysFallbackNotices++
				}
				mu.Unlock()
			},
		})
		defer func() {
			eng.Stop()
			eng.Wait()
		}()

		eng.Start(ch, 0)
		waitCond(t, 2*time.Second, "3-tier system fallback playing", func() bool {
			st := eng.State()
			return st.Playing && st.UsingFallback && !st.ChapterAudio && !st.StreamTTS
		})

		mu.Lock()
		gotReasons := append([]string(nil), streamReasons...)
		gotSysNotices := sysFallbackNotices
		mu.Unlock()
		if len(gotReasons) != 1 || gotReasons[0] != StreamFallbackAuth {
			t.Fatalf("StreamFallbackNotice reasons = %v, want [%q]", gotReasons, StreamFallbackAuth)
		}
		if gotSysNotices != 1 {
			t.Fatalf("FallbackNotice count = %d, want 1", gotSysNotices)
		}
		if chapSrc.calls.Load() != 1 || fallback.calls.Load() < 1 {
			t.Fatalf("expected chapSrc=1 and fallback>=1, got chap=%d fallback=%d", chapSrc.calls.Load(), fallback.calls.Load())
		}
		got := logs.String()
		for _, want := range []string{
			"streaming TTS failed (" + StreamFallbackAuth + "), trying whole-chapter audio: not signed in",
			"falling back to the system voice: playinfo 502",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("log = %q, want it to carry %q", got, want)
			}
		}
	})
}

// Fanqie renders a tone's whole-chapter audio only for some chapters (成熟大叔音
// past a book's first chapters, 升级版 for chapters nobody has listened to) and
// streams the rest; those chapters must stay in the official voice.
func TestEngineStreamsChapterWithoutPrebuiltAudio(t *testing.T) {
	ch := ChapterInput{
		SourceID:   "fanqie",
		BookID:     "7623686597409508376",
		ItemID:     "7707068923190968894",
		Paragraphs: []string{"第一段", "第二段"},
	}
	noAudio := func(_ context.Context, _ ChapterInput, _ int64) (ChapterAudio, error) {
		return ChapterAudio{}, fmt.Errorf("%w: NO_THIS_TONE", ErrNoChapterAudio)
	}
	newEngine := func(stream *fakeStreamSource, chap *fakeChapterSource, sys *fakeProvider, notices *atomic.Int32) *Engine {
		return NewEngine(EngineOptions{
			StreamSource:  stream,
			ChapterSource: chap,
			NewChapterPlayer: func(_ context.Context, audio ChapterAudio) (ChapterPlayer, error) {
				return &fakeChapterPlayer{audio: audio, dur: audio.Duration}, nil
			},
			Fallback:            sys,
			FallbackSystem:      true,
			ToneID:              4,
			ChapterPollInterval: 10 * time.Millisecond,
			NewPlayer: func(clip AudioClip) (AudioPlayer, error) {
				return &fakePlayer{clip: clip}, nil
			},
			OnState: func(st State) {
				if st.FallbackNotice {
					notices.Add(1)
				}
			},
		})
	}

	t.Run("plays the official stream", func(t *testing.T) {
		stream := &fakeStreamSource{
			fetch: func(_ context.Context, _ ChapterInput, toneID int64, _ string) (StreamBatch, error) {
				return StreamBatch{
					TaskID: "task-1",
					ToneID: toneID,
					IsEnd:  true,
					Segments: []StreamSegment{
						{PartNo: 1, SentenceIndex: 0, URL: "https://cdn.example/s1.mp3", Duration: 3 * time.Second, ParaIndex: 0, HasParaIndex: true},
						{PartNo: 2, SentenceIndex: 1, URL: "https://cdn.example/s2.mp3", Duration: 3 * time.Second, ParaIndex: 1, HasParaIndex: true},
					},
				}, nil
			},
		}
		chap := &fakeChapterSource{resolve: noAudio}
		sys := &fakeProvider{id: ProviderSystem}
		var notices atomic.Int32
		eng := newEngine(stream, chap, sys, &notices)
		defer func() {
			eng.Stop()
			eng.Wait()
		}()

		eng.Start(ch, 0)
		waitCond(t, 2*time.Second, "official stream playing", func() bool {
			st := eng.State()
			return st.Playing && st.StreamTTS && !st.UsingFallback && st.ToneID == 4
		})
		if sys.calls.Load() != 0 || notices.Load() != 0 {
			t.Fatalf("system voice ran: calls=%d notices=%d", sys.calls.Load(), notices.Load())
		}
	})

	t.Run("falls back to the system voice once when streaming fails too", func(t *testing.T) {
		logs := captureLog(t)
		stream := &fakeStreamSource{
			fetch: func(_ context.Context, _ ChapterInput, _ int64, _ string) (StreamBatch, error) {
				return StreamBatch{}, testFallbackReasonErr{reason: StreamFallbackAuth, msg: "code 102049"}
			},
		}
		chap := &fakeChapterSource{resolve: noAudio}
		sys := &fakeProvider{id: ProviderSystem}
		var notices atomic.Int32
		eng := newEngine(stream, chap, sys, &notices)
		defer func() {
			eng.Stop()
			eng.Wait()
		}()

		eng.Start(ch, 0)
		waitCond(t, 2*time.Second, "system voice playing", func() bool {
			st := eng.State()
			return st.Playing && st.UsingFallback
		})
		if chap.calls.Load() != 1 || stream.calls.Load() != 1 || notices.Load() != 1 {
			t.Fatalf("chapter=%d stream=%d notices=%d, want 1 each", chap.calls.Load(), stream.calls.Load(), notices.Load())
		}
		// The one toast hides two causes; the log keeps both.
		got := logs.String()
		for _, want := range []string{
			"no whole-chapter audio, trying streaming TTS: " + ErrNoChapterAudio.Error() + ": NO_THIS_TONE",
			"falling back to the system voice: code 102049",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("log = %q, want it to carry %q", got, want)
			}
		}
	})
}
