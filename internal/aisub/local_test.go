package aisub

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/media"
)

func TestLocalConfiguration(t *testing.T) {
	if !(Config{}).Normalized().IsZero() {
		t.Fatal("default settings must stay empty")
	}
	cfg := Config{LocalASR: true, TranslateMode: TranslateLocal, BaseURL: "https://example.org/v1", APIKey: "retained"}.Normalized()
	if cfg.IsZero() || cfg.WhisperModel != "tiny" || cfg.TranslationModel != "qwen-0.5b" || cfg.TranslateMode != TranslateLocal {
		t.Fatalf("unexpected configuration %+v", cfg)
	}
	if LocalSupported() {
		t.Setenv("AppData", t.TempDir())
	}
	if cfg.Ready() {
		t.Fatal("missing local models must not fall back to saved API settings")
	}
	cfg.LocalASR = false
	if cfg.Ready() {
		t.Fatal("local translation missing")
	}
	cfg.TranslateMode = TranslateOff
	if !cfg.Ready() || cfg.APIKey != "retained" {
		t.Fatal("saved API settings must still work")
	}
}

func TestLocalLegacyFolderMigration(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"localASR":true,"modelDir":"old"}`, "old"},
		{`{"localASR":true,"modelDir":"old","downloadDir":"chosen"}`, "chosen"},
		{`{"localASR":true,"downloadDir":"chosen"}`, "chosen"},
		{`{"localASR":true}`, ""},
	} {
		var cfg Config
		if err := json.Unmarshal([]byte(tc.raw), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.DownloadDir != tc.want || !cfg.LocalASR {
			t.Fatalf("unexpected config %+v", cfg)
		}
		cfg.DownloadDir = ""
		data, err := json.Marshal(cfg)
		if err != nil || strings.Contains(string(data), "modelDir") || strings.Contains(string(data), "downloadDir") {
			t.Fatalf("reset retained a folder: %s, %v", data, err)
		}
	}
}

func TestLocalASRDoesNotForwardSavedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("hidden ASR key sent to translation service")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()
	cfg := Config{LocalASR: true, APIKey: "retained", LLMBaseURL: srv.URL}
	if _, err := requestLLMTranslation(t.Context(), srv.Client(), cfg, nil, []string{"Hi"}); err != nil {
		t.Fatal(err)
	}
}

func TestWhisperTimeline(t *testing.T) {
	r, err := parseWhisper([]byte(`{"result":{"language":"ja"},"transcription":[{"offsets":{"from":230,"to":3500},"text":" こんにちは "},{"offsets":{"from":3500,"to":5000},"text":"outside"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cues := r.cues(media.SubtitlePCM{Start: time.Second, End: 3 * time.Second})
	if r.Language != "ja" || len(cues) != 1 || cues[0] != (Cue{Start: 1230 * time.Millisecond, End: 3 * time.Second, Text: "こんにちは"}) {
		t.Fatalf("bad transcript: %+v", cues)
	}
	if _, err := parseWhisper([]byte(`{}`)); err == nil {
		t.Fatal("accepted missing timeline")
	}
	if _, err := parseWhisper([]byte(`{"transcription":[]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestLocalDownloadChecksAndCleanup(t *testing.T) {
	const data = "verified bytes"
	const size = int64(len(data))
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, data) }))
	defer srv.Close()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	for _, tc := range []struct {
		digest string
		size   int64
		cancel bool
	}{{"wrong", size, false}, {hash, size + 1, false}, {hash, size, true}, {hash, size, false}} {
		ctx, cancel := context.WithCancel(t.Context())
		var downloaded int64
		file, err := downloadLocal(ctx, srv.Client(), dir, srv.URL, tc.size, tc.digest, func(n int64) {
			downloaded = n
			if tc.cancel {
				cancel()
			}
		})
		cancel()
		if tc.cancel || tc.digest != hash || tc.size != size {
			files, _ := os.ReadDir(dir)
			if err == nil || len(files) != 0 {
				t.Fatalf("failed download published a file: %v %v", files, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(file)
		if err != nil || string(got) != data || downloaded != size {
			t.Fatalf("downloaded %q, %v", got, err)
		}
	}
}

func TestLocalDownloadFallback(t *testing.T) {
	const data = "verified"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/octet-stream" {
			t.Error("unexpected download headers")
		}
		if r.URL.Path == "/primary" {
			fmt.Fprint(w, "tampered")
			return
		}
		fmt.Fprint(w, data)
	}))
	defer srv.Close()
	dir := t.TempDir()
	file, err := downloadFromSources(t.Context(), srv.Client(), dir, []string{srv.URL + "/primary", srv.URL + "/alternate"}, int64(len(data)), fmt.Sprintf("%x", sha256.Sum256([]byte(data))), func(int64) {})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != data {
		t.Fatalf("got %q, %v", got, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("leftover files: %v, %v", files, err)
	}
}

func TestLocalInstallFromScratch(t *testing.T) {
	if os.Getenv("AISUB_TEST_DOWNLOAD") != "1" || !LocalSupported() {
		t.Skip("opt in to downloading Whisper Tiny and its Windows runtime")
	}
	t.Setenv("AppData", t.TempDir())
	cfg := Config{LocalASR: true, TranslateMode: TranslateOff, DownloadDir: filepath.Join(t.TempDir(), "字幕模型")}
	m := cfg.LocalModel(false)
	if cfg.Ready() {
		t.Fatal("unexpected preinstalled files")
	}
	var last, size int64
	if err := m.Install(t.Context(), func(done, total int64) { last, size = done, total }); err != nil {
		t.Fatal(err)
	}
	if last != size || size != m.Size+m.engine.size || !cfg.Ready() {
		t.Fatalf("installation incomplete: %d/%d, %v", last, size, cfg.Validate())
	}
	if m.verifiedPath(t.Context()) != filepath.Join(cfg.DownloadDir, m.Filename) {
		t.Fatal("weights not installed in the selected directory")
	}
	if _, err := os.Stat(filepath.Join(ModelDirectory(), m.Filename)); !os.IsNotExist(err) {
		t.Fatal("unexpected duplicate weights in default directory")
	}
	if _, err := NewEngine().TestConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := m.Install(t.Context(), func(int64, int64) { t.Fatal("redownloaded verified files") }); err != nil {
		t.Fatal(err)
	}
}

func TestExistingModelInstallsRuntimeOnly(t *testing.T) {
	dir := os.Getenv("AISUB_TEST_FIXTURES")
	if dir == "" || os.Getenv("AISUB_TEST_DOWNLOAD") != "1" || !LocalSupported() {
		t.Skip("requires Windows x64, existing weights and permission to download runtimes")
	}
	t.Setenv("AppData", t.TempDir())
	cfg := Config{LocalASR: true, TranslateMode: TranslateLocal, DownloadDir: dir, UseGPU: os.Getenv("AISUB_TEST_GPU") == "1"}
	for _, translation := range []bool{false, true} {
		m := cfg.LocalModel(translation)
		if st := m.Status(); !st.ModelReady || st.RuntimeReady {
			t.Fatalf("%s status: %+v", m.Name, st)
		}
		var last, size int64
		if err := m.Install(t.Context(), func(n, total int64) { last, size = n, total }); err != nil {
			t.Fatal(err)
		}
		want := m.engine.size
		if cfg.UseGPU {
			want += m.GPUSize()
		}
		if last != size || size != want || !m.Status().RuntimeReady {
			t.Fatalf("%s downloaded %d/%d, want runtime only", m.Name, last, size)
		}
	}
	if !cfg.Ready() {
		t.Fatal(cfg.Validate())
	}
}

// Opt-in offline test with the two pinned release zips, Tiny and Qwen 0.5B
// weights and whisper.cpp samples/jfk.wav (named sample.wav) in one directory.
func TestLocalInferenceOffline(t *testing.T) {
	dir := os.Getenv("AISUB_TEST_FIXTURES")
	if dir == "" || !LocalSupported() {
		t.Skip("requires Windows x64 and offline model fixtures")
	}
	t.Setenv("AppData", t.TempDir())
	cfg := Config{LocalASR: true, TranslateMode: TranslateLocal, DownloadDir: dir, BaseURL: "http://127.0.0.1:1", LLMBaseURL: "http://127.0.0.1:1"}.Normalized()
	for _, tr := range []bool{false, true} {
		m := cfg.LocalModel(tr)
		e := m.engine
		installTestEngine(t, dir, e)
		if m.verifiedPath(t.Context()) == "" {
			t.Fatalf("missing %s", m.Filename)
		}
	}
	if msg, err := NewEngine().TestConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	} else {
		t.Log(msg)
	}
	wav, err := os.ReadFile(filepath.Join(dir, "sample.wav"))
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, (len(wav)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(wav[44+2*i:]))
	}
	// Exercise the same queue, session timing and cue store as the player.
	engine := subtitleEngine{openAudio: func(context.Context, StreamSource) (subtitleAudio, error) {
		return subtitleAudioFunc(func(ctx context.Context, at, length time.Duration) (media.SubtitlePCM, error) {
			return media.SubtitlePCM{Start: at, End: at + length, Samples: pcm}, ctx.Err()
		}), nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	session, err := engine.Start(ctx, cfg, StreamSource{Duration: 11 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	start := time.Now()
	session.UpdatePlayhead(0, false)
	var asrTime time.Duration
	waitForSubtitle(t, ctx, func() bool {
		status, cue, ok := session.Snapshot(time.Second)
		if status.Kind == StatusError || status.Detail != "" {
			t.Fatal(status.Detail)
		}
		if ok && asrTime == 0 {
			asrTime = time.Since(start)
		}
		return ok && cue.Translated != ""
	})
	st, cue, _ := session.Snapshot(time.Second)
	if st.DetectedLang != "en" || !strings.Contains(strings.ToLower(cue.Text), "americans") || strings.Contains(cue.Translated, "[end of text]") {
		t.Fatalf("unexpected subtitle %+v, %+v", st, cue)
	}
	t.Logf("ASR: %v, translation: %v, %+v", asrTime, time.Since(start)-asrTime, cue)
}
