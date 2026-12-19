package aisub

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/media"
)

const testDigestSec = time.Second

var testDigestCfg = DigestEndpoint{BaseURL: "http://127.0.0.1/v1", Model: "test"}

type digestPCMSource struct {
	t         *testing.T
	next      time.Duration
	end       time.Duration
	quiet     BatchRange
	amplitude int16
	stalled   bool
	closed    bool
}

func (a *digestPCMSource) open(_ context.Context, _ StreamSource) (subtitleAudio, error) {
	return a, nil
}

func (a *digestPCMSource) Read(_ context.Context, at, length time.Duration) (media.SubtitlePCM, error) {
	a.t.Helper()
	if at != a.next || at%batchTick != 0 || length%batchTick != 0 || length <= 0 || length > 32*time.Second {
		a.t.Fatalf("invalid read at %v for %v; next is %v", at, length, a.next)
	}
	if a.stalled {
		return media.SubtitlePCM{Start: at, End: at}, nil
	}
	if at >= a.end {
		return media.SubtitlePCM{}, io.EOF
	}
	end := min(at+length, a.end)
	pcm := make([]int16, (end-at)/batchTick)
	for i := range pcm {
		pos := at + time.Duration(i)*batchTick
		if pos < a.quiet.Start || pos >= a.quiet.End {
			pcm[i] = a.amplitude
			if i%2 != 0 {
				pcm[i] = -a.amplitude
			}
		}
	}
	a.next = end
	var err error
	if end < at+length {
		err = io.EOF
	}
	return media.SubtitlePCM{Start: at, End: end, Samples: pcm}, err
}

func (a *digestPCMSource) Close() { a.closed = true }

func digestTestSegment(start, end float64, text string) transcription {
	return transcription{Text: text, Language: "en", Segments: []transcriptionSegment{{Start: start, End: end, Text: text}}}
}

func TestEstimateDigestBatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		duration  time.Duration
		format    string
		minimum   int
		wantMs    int64
		wantCalls int
		wantErr   error
		live      bool
	}{
		{name: "segment windows with overlap", duration: 84 * time.Second, wantMs: 88_000, wantCalls: 3},
		{name: "text windows including shortened cores", duration: 61 * time.Second, format: "text", wantMs: 65_000, wantCalls: 3},
		{name: "provider minimum per request", duration: 61 * time.Second, format: "text", minimum: 30, wantMs: 90_000, wantCalls: 3},
		{name: "one second", duration: time.Second, wantMs: 1_000, wantCalls: 1},
		{name: "live stream", duration: 60 * time.Second, live: true, wantErr: errBatchDuration},
		{name: "over maximum duration", duration: 2*time.Hour + time.Second, wantErr: errBatchDuration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testDigestCfg
			cfg.ASRFormat, cfg.MinBilledSeconds = tc.format, tc.minimum
			got, err := EstimateDigestBatch(StreamSource{Duration: tc.duration, Live: tc.live}, cfg)
			if !errors.Is(err, tc.wantErr) || (err == nil && (got.MaxInputMs != tc.wantMs || got.MaxRequests != tc.wantCalls)) {
				t.Fatalf("estimate = %+v, %v; want ms=%d calls=%d err=%v", got, err, tc.wantMs, tc.wantCalls, tc.wantErr)
			}
		})
	}
}

func TestDeepSeekVODPrefersPausesWithinUploadLimit(t *testing.T) {
	const total = 240 * time.Second
	const pauseStart = 117 * time.Second
	const pauseEnd = pauseStart + 300*time.Millisecond
	cfg := DigestEndpoint{BaseURL: "http://127.0.0.1", ASRProtocol: "deepseek_tools_asr", MinBilledSeconds: 10, BillingIncrementMs: 1000}
	for _, tc := range []struct {
		name     string
		quiet    BatchRange
		firstCut time.Duration
		calls    int
	}{
		{"pause near limit", BatchRange{pauseStart, pauseEnd}, pauseStart + 150*time.Millisecond, 3},
		{"continuous speech", BatchRange{}, 120 * time.Second, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := StreamSource{Duration: total}
			estimate, err := EstimateDigestBatch(src, cfg)
			if err != nil {
				t.Fatal(err)
			}
			audio := &digestPCMSource{t: t, end: total, quiet: tc.quiet, amplitude: 200}
			var sent time.Duration
			result, err := transcribeVOD(context.Background(), cfg, "", src, BatchOptions{MaxInputMs: estimate.MaxInputMs, MaxRequests: estimate.MaxRequests}, BatchResult{}, nil, audio.open, func(_ context.Context, _ DigestEndpoint, _ string, pcm []int16) (transcription, error) {
				length := time.Duration(len(pcm)) * batchTick
				if length <= 0 || length > 120*time.Second || digestWAVBytes(len(pcm)) > estimate.MaxUploadBytes {
					t.Fatalf("upload exceeds limit: %s", length)
				}
				for i, v := range pcm {
					at := sent + time.Duration(i)*batchTick
					if (v == 0) != (at >= tc.quiet.Start && at < tc.quiet.End) {
						t.Fatalf("unexpected PCM at %s", at)
					}
				}
				sent += length
				return transcription{Text: "测试片段"}, nil
			})
			if err != nil || !result.Complete || sent != total || result.SkippedMs != 0 || len(result.Cues) != tc.calls {
				t.Fatalf("coverage=%+v sent=%s err=%v", result, sent, err)
			}
			if result.Cues[0].End != tc.firstCut || result.Cues[1].Start != tc.firstCut {
				t.Fatalf("first boundary = %s / %s, want %s", result.Cues[0].End, result.Cues[1].Start, tc.firstCut)
			}
		})
	}
}

func TestTranscribeVOD(t *testing.T) {
	const total = 84 * testDigestSec
	src := StreamSource{Duration: total}
	opt := BatchOptions{MaxInputMs: 90_000, MaxRequests: 3}
	for _, tc := range []struct {
		name, format string
		trim         bool
		quiet        BatchRange
		wantUploads  []int64
		wantSkipped  int64
	}{
		{name: "continuous", wantUploads: []int64{29_000, 30_000, 29_000}},
		{name: "preserve quiet core", quiet: BatchRange{28 * testDigestSec, 56 * testDigestSec}, wantUploads: []int64{29_000, 30_000, 29_000}},
		{name: "skip quiet core", trim: true, quiet: BatchRange{28 * testDigestSec, 56 * testDigestSec}, wantUploads: []int64{29_000, 29_000}, wantSkipped: 28_000},
		{name: "text cut retains tail", format: "text", quiet: BatchRange{28500 * time.Millisecond, total}, wantUploads: []int64{28_500, 28_000, 27_500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, opts := testDigestCfg, opt
			cfg.ASRFormat, opts.TrimQuiet = tc.format, tc.trim
			audio := &digestPCMSource{t: t, end: total, quiet: tc.quiet, amplitude: 200}
			var uploads []int64
			var progress []BatchProgress
			result, err := transcribeVOD(context.Background(), cfg, "", src, opts, BatchResult{}, func(p BatchProgress) {
				progress = append(progress, p)
			}, audio.open, func(_ context.Context, _ DigestEndpoint, _ string, pcm []int16) (transcription, error) {
				uploads = append(uploads, batchUploadMs(len(pcm)))
				if p := progress[len(progress)-1]; p.Requests != len(uploads) || p.Processed >= total {
					t.Fatalf("attempt not recorded before request: %+v", p)
				}
				return digestTestSegment(1, 2, fmt.Sprint(len(uploads))), nil
			})
			if err != nil || !result.Complete || !audio.closed || audio.next != total || result.Processed != total || result.SkippedMs != tc.wantSkipped || result.EstimateMs != result.UploadedMs || result.DetectedLang != "en" || !slices.Equal(uploads, tc.wantUploads) {
				t.Fatalf("result=%+v uploads=%v, err=%v", result, uploads, err)
			}
			if tc.trim && (!slices.Equal(result.QuietRanges, []BatchRange{tc.quiet}) || len(result.Cues) != 2 || result.Cues[1].Start != 56*testDigestSec) {
				t.Fatalf("quiet coverage shifted remaining cues: %+v", result)
			}
			if tc.format == "text" && (!result.ApproximateTiming || len(result.Cues) != 3 || result.Cues[0].Start != 0 || result.Cues[0].End != 28500*time.Millisecond || result.Cues[2].End != total) {
				t.Fatalf("text timing = %+v", result)
			}
		})
	}

	t.Run("source and short EOF", func(t *testing.T) {
		noRequest := func(context.Context, DigestEndpoint, string, []int16) (transcription, error) {
			t.Fatal("unexpected request")
			return transcription{}, nil
		}
		noOpen := func(context.Context, StreamSource) (subtitleAudio, error) {
			t.Fatal("unexpected audio open")
			return nil, nil
		}
		for _, src := range []StreamSource{{}, {Duration: 999 * time.Millisecond}, {Duration: 2*time.Hour + 1}, {Duration: total, Live: true}} {
			if _, err := transcribeVOD(context.Background(), testDigestCfg, "", src, opt, BatchResult{}, nil, noOpen, noRequest); !errors.Is(err, errBatchDuration) {
				t.Fatalf("invalid source %+v: %v", src, err)
			}
		}
		stalled := &digestPCMSource{t: t, stalled: true}
		if got, err := transcribeVOD(context.Background(), testDigestCfg, "", src, opt, BatchResult{}, nil, stalled.open, noRequest); got.Processed != 0 || !errors.Is(err, errBatchClock) || !stalled.closed {
			t.Fatalf("stalled audio: %+v, %v", got, err)
		}
		for _, tc := range []struct {
			end, total time.Duration
			wantErr    error
		}{
			{end: total},
			{end: 31 * testDigestSec, total: total, wantErr: errBatchEOF},
			{end: 3 * testDigestSec, total: 3*testDigestSec + 13*batchTick},
			{end: 3 * testDigestSec, total: 3*testDigestSec + 16*batchTick + 1, wantErr: errBatchEOF},
		} {
			if tc.total == 0 {
				tc.total = total + time.Nanosecond
			}
			audio := &digestPCMSource{t: t, end: tc.end, amplitude: 200}
			got, err := transcribeVOD(context.Background(), testDigestCfg, "", StreamSource{Duration: tc.total}, opt, BatchResult{}, nil, audio.open, func(context.Context, DigestEndpoint, string, []int16) (transcription, error) {
				return digestTestSegment(.1, .2, "spoken"), nil
			})
			if got.Processed != tc.end || got.Total != tc.total || got.Complete != (tc.wantErr == nil) || !errors.Is(err, tc.wantErr) {
				t.Fatalf("duration %v for EOF %v: %+v, %v", tc.total, tc.end, got, err)
			}
		}
	})

	t.Run("billing, interrupted attempt, and resume", func(t *testing.T) {
		cfg := testDigestCfg
		cfg.MinBilledSeconds = 30
		small := BatchOptions{MaxInputMs: 29_999, MaxRequests: 3}
		audio := &digestPCMSource{t: t, end: total, amplitude: 200}
		sends := 0
		recognize := func(ctx context.Context, _ DigestEndpoint, _ string, _ []int16) (transcription, error) {
			sends++
			if sends == 2 {
				return transcription{}, context.DeadlineExceeded
			}
			return digestTestSegment(2, 3, fmt.Sprint(sends)), nil
		}
		if got, err := transcribeVOD(context.Background(), cfg, "", src, small, BatchResult{}, nil, audio.open, recognize); got.Requests != 0 || sends != 0 || !errors.Is(err, errBatchBudget) {
			t.Fatalf("allowed request below minimum bill: %+v, %v", got, err)
		}
		audio = &digestPCMSource{t: t, end: total, amplitude: 200}
		got, err := transcribeVOD(context.Background(), cfg, "", src, opt, BatchResult{}, nil, audio.open, recognize)
		if !errors.Is(err, context.DeadlineExceeded) || !got.LastRequestUncertain || got.Processed != 28*testDigestSec || got.Requests != 2 || got.UploadedMs != 59_000 || got.EstimateMs != 60_000 {
			t.Fatalf("interrupted attempt: %+v, %v", got, err)
		}
		audio = &digestPCMSource{t: t, next: 27 * testDigestSec, end: total, amplitude: 200}
		next, err := transcribeVOD(context.Background(), cfg, "", src, opt, got, nil, audio.open, recognize)
		if !errors.Is(err, errBatchBudget) || next.Processed != 56*testDigestSec || next.Requests != 3 || next.LastRequestUncertain || len(got.Cues) != 1 {
			t.Fatalf("cumulative budget or resume: %+v, %v", next, err)
		}
		audio = &digestPCMSource{t: t, next: 55 * testDigestSec, end: total, amplitude: 200}
		more := BatchOptions{MaxInputMs: 120_000, MaxRequests: 4}
		done, err := transcribeVOD(context.Background(), cfg, "", src, more, next, nil, audio.open, recognize)
		if err != nil || !done.Complete || done.Requests != 4 || done.EstimateMs != 120_000 || len(done.Cues) != 3 {
			t.Fatalf("resume completion: %+v, %v", done, err)
		}
	})

	t.Run("partial millisecond is billed conservatively", func(t *testing.T) {
		duration := time.Second + batchTick
		src := StreamSource{Duration: duration}
		audio := &digestPCMSource{t: t, end: duration, amplitude: 200}
		opts := BatchOptions{MaxInputMs: 1000, MaxRequests: 1}
		recognize := func(context.Context, DigestEndpoint, string, []int16) (transcription, error) {
			return digestTestSegment(.1, .2, "heard"), nil
		}
		if got, err := transcribeVOD(context.Background(), testDigestCfg, "", src, opts, BatchResult{}, nil, audio.open, recognize); !errors.Is(err, errBatchBudget) || got.Requests != 0 {
			t.Fatalf("fractional millisecond crossed budget: %+v, %v", got, err)
		}
		audio = &digestPCMSource{t: t, end: duration, amplitude: 200}
		opts.MaxInputMs++
		if got, err := transcribeVOD(context.Background(), testDigestCfg, "", src, opts, BatchResult{}, nil, audio.open, recognize); err != nil || !got.Complete || got.Processed != duration || got.UploadedMs != 1001 {
			t.Fatalf("fractional millisecond not charged: %+v, %v", got, err)
		}
	})

	t.Run("cancel during recognition", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		audio := &digestPCMSource{t: t, end: total, amplitude: 200}
		calls := 0
		got, err := transcribeVOD(ctx, testDigestCfg, "", src, opt, BatchResult{}, nil, audio.open, func(ctx context.Context, _ DigestEndpoint, _ string, _ []int16) (transcription, error) {
			calls++
			if calls == 1 {
				return digestTestSegment(2, 3, "first"), nil
			}
			cancel()
			return transcription{}, ctx.Err()
		})
		if !errors.Is(err, context.Canceled) || !audio.closed || !got.LastRequestUncertain || got.Complete || got.Processed != 28*testDigestSec || got.Requests != 2 || len(got.Cues) != 1 {
			t.Fatalf("canceled batch: %+v, %v", got, err)
		}
	})
}

func TestDigestWindowBoundaryCues(t *testing.T) {
	const total = 56 * testDigestSec
	audio := &digestPCMSource{t: t, end: total, amplitude: 10}
	result, err := transcribeVOD(context.Background(), testDigestCfg, "", StreamSource{Duration: total}, BatchOptions{TrimQuiet: false, MaxInputMs: 60_000, MaxRequests: 2}, BatchResult{}, nil, audio.open, func(_ context.Context, _ DigestEndpoint, _ string, _ []int16) (transcription, error) {
		if audio.next < total {
			return transcription{Segments: []transcriptionSegment{
				{Start: 27.75, End: 28.75, Text: "Repeat   Me"},
				{Start: 27.875, End: 28.875, Text: "Only seen on left"},
				{Start: 28.125, End: 28.625, Text: "Context only"},
			}}, nil
		}
		return transcription{Segments: []transcriptionSegment{
			{Start: .75, End: 1.875, Text: "repeat me"},
			{Start: 1.5, End: 2, Text: "Different speech"},
		}}, nil
	})
	if err != nil || !result.Complete || len(result.Cues) != 3 || result.Cues[0].Text != "Only seen on left" || result.Cues[0].End <= 28*testDigestSec || result.Cues[1].Text != "repeat me" || result.Cues[1].End != 28875*time.Millisecond || result.Cues[2].Text != "Different speech" {
		t.Fatalf("bad boundary reconciliation: %+v, %v", result, err)
	}
	for _, tc := range []struct {
		name       string
		quiet      BatchRange
		amplitude  int16
		minimum    int
		wantUpload int64
		wantStart  time.Duration
	}{
		{name: "short low voice", quiet: BatchRange{0, 7750 * time.Millisecond}, amplitude: 25, wantUpload: 600, wantStart: 7450 * time.Millisecond},
		{name: "loud background", amplitude: 300, wantUpload: 8000, wantStart: 50 * time.Millisecond},
		{name: "not cheaper under provider minimum", quiet: BatchRange{0, 7 * testDigestSec}, amplitude: 200, minimum: 10, wantUpload: 8000, wantStart: 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testDigestCfg
			cfg.MinBilledSeconds = tc.minimum
			audio := &digestPCMSource{t: t, end: 8 * testDigestSec, quiet: tc.quiet, amplitude: tc.amplitude}
			got, err := transcribeVOD(context.Background(), cfg, "", StreamSource{Duration: audio.end}, BatchOptions{TrimQuiet: true, MaxInputMs: 10_000, MaxRequests: 1}, BatchResult{}, nil, audio.open, func(context.Context, DigestEndpoint, string, []int16) (transcription, error) {
				return digestTestSegment(.05, .15, "voice"), nil
			})
			if err != nil || !got.Complete || got.UploadedMs != tc.wantUpload || len(got.Cues) != 1 || got.Cues[0].Start != tc.wantStart || got.SkippedMs != 8000-tc.wantUpload {
				t.Fatalf("unexpected trimming: %+v, %v", got, err)
			}
		})
	}
}

func TestDigestASRResponseFormat(t *testing.T) {
	const key = "fixture-secret"
	for _, tc := range []struct {
		name, format, response string
		status                 int
		wantErr                error
		wantText               string
		wantSegments           int
	}{
		{name: "segments", format: "segments", response: `{"segments":[{"start":0,"end":0.75,"text":"hello"}]}`, wantSegments: 1},
		{name: "segments must not fall back", format: "segments", response: `{"text":"no timestamps"}`, wantErr: errBatchSegments},
		{name: "segments explicit silence", format: "segments", response: `{"text":"","segments":[]}`},
		{name: "segments null is not silence", format: "segments", response: `{"text":"","segments":null}`, wantErr: errBatchReply},
		{name: "invalid segment clock", format: "segments", response: `{"text":"hello","segments":[{"end":0.75}]}`, wantErr: errBatchReply},
		{name: "interrupted response", format: "segments", response: `{"segments":[`, wantErr: errBatchIncompleteResponse},
		{name: "text ignores auxiliary segments", format: "text", response: `{"text":"whole window","segments":"unused"}`, wantText: "whole window"},
		{name: "text explicit silence", format: "text", response: `{"text":""}`},
		{name: "text null", format: "text", response: `{"text":null}`, wantErr: errBatchReply},
		{name: "text missing", format: "text", response: `{}`, wantErr: errBatchReply},
		{name: "text trailing payload", format: "text", response: `{"text":"hello"} {}`, wantErr: errBatchReply},
		{name: "error object", format: "text", response: `{"text":"","error":{}}`, wantErr: errBatchReply},
		{name: "no format retry", format: "segments", status: http.StatusUnprocessableEntity, response: key, wantErr: endpointStatus(http.StatusUnprocessableEntity)},
		{name: "no redirect", format: "segments", status: http.StatusTemporaryRedirect, response: key, wantErr: endpointStatus(http.StatusTemporaryRedirect)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected digest request method, path, or headers")
				}
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Errorf("invalid multipart: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				wantFormat, wantStamp := "json", ""
				if tc.format == "segments" {
					wantFormat, wantStamp = "verbose_json", "segment"
				}
				if r.FormValue("response_format") != wantFormat || r.FormValue("timestamp_granularities[]") != wantStamp || r.FormValue("model") != "model" || r.FormValue("language") != "ja" {
					t.Errorf("incorrect model, language, or response format")
				}
				file, _, err := r.FormFile("file")
				if err != nil {
					t.Errorf("missing WAV file: %v", err)
				} else {
					wav, err := io.ReadAll(file)
					_ = file.Close()
					if err != nil || len(wav) != 44+2*batchRate || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint32(wav[24:28]) != batchRate {
						t.Errorf("malformed WAV, %d bytes: %v", len(wav), err)
					}
				}
				if tc.status != 0 {
					w.Header().Set("Location", "/do-not-follow")
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			cfg := DigestEndpoint{BaseURL: srv.URL + "/v1", Model: "model", Language: "ja", ASRFormat: tc.format, Auth: "session"}
			got, err := recognizeDigestChunk(context.Background(), cfg, key, make([]int16, batchRate))
			if !errors.Is(err, tc.wantErr) || (err != nil && (strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "Authorization"))) || got.Text != tc.wantText || len(got.Segments) != tc.wantSegments || requests.Load() != 1 {
				t.Fatalf("recognition = %+v, %v after %d requests", got, err, requests.Load())
			}
		})
	}
}

func TestSampleDigestASR(t *testing.T) {
	const end = 15 * time.Second
	audio := &digestPCMSource{t: t, next: 5 * time.Second, end: end, amplitude: 1}
	cfg := testDigestCfg
	cfg.ASRFormat = "text"
	calls := 0
	got, err := sampleDigestASR(context.Background(), cfg, "", StreamSource{Duration: end}, 14*time.Second, 12*time.Second, audio.open, func(_ context.Context, _ DigestEndpoint, _ string, pcm []int16) (transcription, error) {
		calls++
		if len(pcm) != 10*batchRate {
			t.Fatalf("incorrect sample size: %d", len(pcm))
		}
		return digestTestSegment(0, 1, "sample"), nil
	})
	if err != nil || !audio.closed || calls != 1 || !slices.Equal(got, []Cue{{Start: 5 * time.Second, End: end, Text: "sample"}}) {
		t.Fatalf("sample = %+v, %v; %d calls", got, err, calls)
	}
	audio = &digestPCMSource{t: t, end: end}
	if _, err := sampleDigestASR(context.Background(), cfg, "", StreamSource{Duration: end}, 0, time.Second, audio.open, func(context.Context, DigestEndpoint, string, []int16) (transcription, error) {
		t.Fatal("sent a silent sample")
		return transcription{}, nil
	}); !errors.Is(err, errBatchSample) {
		t.Fatalf("silent sample: %v", err)
	}
}
