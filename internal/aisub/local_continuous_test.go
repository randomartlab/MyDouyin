package aisub

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Opt-in regression using two minutes of continuous speech, the installed
// runtime and real model weights. Unlike the single-request probes, this
// exercises extraction, look-ahead scheduling, and cue playback end to end.
func TestLocalContinuousPlayback(t *testing.T) {
	audio := os.Getenv("AISUB_TEST_CONTINUOUS_AUDIO")
	if !LocalSupported() || audio == "" {
		t.Skip("requires a two-minute speech recording and installed runtime")
	}
	cfg := Config{
		LocalASR: true, WhisperModel: "small", TranslateMode: TranslateOff,
		DownloadDir: os.Getenv("AISUB_TEST_EXTRA"),
		UseGPU:      os.Getenv("AISUB_TEST_GPU") == "1", KeepLoaded: true,
	}.Normalized()
	m := cfg.LocalModel(false)
	if cfg.UseGPU && !m.gpu().verified(t.Context(), m.gpu().dir()) {
		t.Fatal("installed GPU runtime is not verified")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	const duration = 120 * time.Second
	session, err := NewEngine().Start(ctx, cfg, StreamSource{Key: "continuous-regression", URL: audio, Duration: duration}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if os.Getenv("AISUB_TEST_REALTIME") == "1" {
		testLocalRealtimePlayback(t, ctx, session, duration)
		return
	}
	started := time.Now()
	for at := time.Duration(0); at < duration; at += 15 * time.Second {
		session.UpdatePlayhead(at, true)
		target := min(at+15*time.Second, duration)
		waitForSubtitle(t, ctx, func() bool {
			st, _, _ := session.Snapshot(at)
			if st.Kind == StatusError || st.Detail != "" {
				t.Fatalf("playback at %s: %+v", at, st)
			}
			// A resampler can finish one 16 kHz sample before the container
			// duration. This is not a missing subtitle at end of media.
			return st.AheadTo+time.Millisecond >= target
		})
		st, _, _ := session.Snapshot(at)
		t.Logf("at=%s ahead=%s cues=%d elapsed=%s", at, st.AheadTo, st.CueCount, time.Since(started))
	}
	cues := session.Cues()
	for start := time.Duration(0); start < duration; start += 30 * time.Second {
		found := false
		for _, cue := range cues {
			if cue.Start < start+30*time.Second && cue.End > start && strings.TrimSpace(cue.Text) != "" {
				_, visible, ok := session.Snapshot(max(start, cue.Start))
				found = ok && visible.Text != ""
				if found {
					break
				}
			}
		}
		if !found {
			t.Errorf("no visible subtitles in speech interval %s..%s", start, start+30*time.Second)
		}
	}
	if len(cues) < 10 {
		t.Fatalf("only %d cues for two minutes of speech", len(cues))
	}
}

func testLocalRealtimePlayback(t *testing.T, ctx context.Context, session Session, duration time.Duration) {
	t.Helper()
	started := time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	seen := make(map[time.Duration]bool)
	var visible [4]int
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
		at := time.Since(started)
		if at >= duration {
			break
		}
		session.UpdatePlayhead(at, false)
		st, cue, ok := session.Snapshot(at)
		if st.Kind == StatusError || st.Detail != "" {
			t.Fatalf("real-time playback at %s: %+v", at, st)
		}
		if ok && strings.TrimSpace(cue.Text) != "" {
			seen[cue.Start] = true
			visible[int(at/(30*time.Second))]++
		}
	}
	for i, count := range visible {
		if count == 0 {
			t.Errorf("no visible real-time subtitles in interval %ds..%ds", i*30, (i+1)*30)
		}
	}
	if len(seen) < 10 {
		t.Fatalf("only %d subtitles appeared during two minutes of real-time playback", len(seen))
	}
	t.Logf("real-time playback: %d visible cues, active frames per 30s: %v", len(seen), visible)
}
