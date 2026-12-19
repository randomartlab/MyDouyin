package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/dy"
	"douyin/internal/tiktok"
	"douyin/internal/yt"
)

type fakeAISubEngine struct {
	mu       sync.Mutex
	starts   []aisub.StreamSource
	lastCfg  aisub.Config
	testMsg  string
	testErr  error
	sessions []*fakeAISubSession
	cue      aisub.Cue
	hasCue   bool
	status   aisub.Status
}

func (e *fakeAISubEngine) Start(_ context.Context, cfg aisub.Config, src aisub.StreamSource, _ func()) (aisub.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastCfg = cfg
	e.starts = append(e.starts, src)
	s := &fakeAISubSession{
		status: e.status,
		cue:    e.cue,
		hasCue: e.hasCue,
	}
	e.sessions = append(e.sessions, s)
	return s, nil
}

func (e *fakeAISubEngine) TestConfig(_ context.Context, cfg aisub.Config) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastCfg = cfg
	return e.testMsg, e.testErr
}

type fakeAISubSession struct {
	mu        sync.Mutex
	lastAt    time.Duration
	lastPause bool
	closed    bool
	status    aisub.Status
	cue       aisub.Cue
	hasCue    bool
}

func (s *fakeAISubSession) UpdatePlayhead(at time.Duration, paused bool) {
	s.mu.Lock()
	s.lastAt = at
	s.lastPause = paused
	s.mu.Unlock()
}

func (s *fakeAISubSession) Snapshot(time.Duration) (aisub.Status, aisub.Cue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, s.cue, s.hasCue
}

func (s *fakeAISubSession) Cues() []aisub.Cue {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasCue {
		return nil
	}
	return []aisub.Cue{s.cue}
}

func (s *fakeAISubSession) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func TestAISubSettingsPresetPersistAndTestConnection(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	eng := &fakeAISubEngine{testMsg: "Groq 接口正常"}

	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.aiSub.engine = eng
	a.loadSettings(file)

	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("播放与弹幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "AI 实时字幕接口")
	tt.Frame()

	// Clicking a preset fills BaseURL and Model without downloading anything.
	tvClickScrolled(t, a, tt, "填入 Groq 模板")
	tt.Frame()
	if a.aiSub.cfg.BaseURL != "https://api.groq.com/openai/v1" || a.aiSub.cfg.Model != "whisper-large-v3-turbo" {
		t.Fatalf("preset not applied: %+v", a.aiSub.cfg)
	}
	if a.aiSub.cfg.APIKey != "" {
		t.Fatalf("preset must not ship an API key: %q", a.aiSub.cfg.APIKey)
	}

	a.aiSub.cfg.APIKey = "sk-test-key"
	tvClickScrolled(t, a, tt, "AI 字幕双语显示开关")
	tvClickScrolled(t, a, tt, "无字幕时自动开启 AI 字幕")
	tt.Frame()

	// Switch to custom LLM translation and verify conditional LLM fields appear.
	tvClickScrolled(t, a, tt, "字幕翻译方式")
	tt.Frame()
	if err := tt.Click("自定义 AI 翻译"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("翻译接口地址") || !tt.HasText("翻译模型名") {
		t.Fatalf("LLM translation fields did not appear: %q", tt.Texts())
	}
	a.aiSub.cfg.LLMBaseURL = "https://api.openai.com/v1"
	a.aiSub.cfg.LLMModel = "gpt-4o-mini"

	// Scroll back up to 测试连接 inside the AI 实时字幕接口 disclosure.
	tt.Scroll(550, 200, 0, -500)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tvClickScrolled(t, a, tt, "测试连接")
	waitUntil(t, a, tt, "test connection finished", func() bool {
		return !a.aiSub.testBusy && tt.HasText("可用：Groq 接口正常")
	})

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.aiSub.cfg.BaseURL != "https://api.groq.com/openai/v1" ||
		next.aiSub.cfg.APIKey != "sk-test-key" ||
		next.aiSub.cfg.Model != "whisper-large-v3-turbo" ||
		next.aiSub.cfg.TranslateMode != aisub.TranslateLLM ||
		next.aiSub.cfg.LLMBaseURL != "https://api.openai.com/v1" ||
		next.aiSub.cfg.LLMModel != "gpt-4o-mini" ||
		!next.aiSub.cfg.Bilingual ||
		!next.aiSub.autoEnable {
		t.Fatalf("AI subtitle settings did not round-trip: cfg=%+v auto=%v", next.aiSub.cfg, next.aiSub.autoEnable)
	}
}

func TestAISubPlayerMenuRedirectAndBilingualOverlay(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	s := p.list[0]
	s.v = dy.Video{ID: "vid-foreign-1", PlayURL: "https://example.com/movie.mp4", Duration: 2 * time.Minute}
	ready(t, s)

	eng := &fakeAISubEngine{
		status: aisub.Status{Kind: aisub.StatusRunning, CueCount: 1},
		cue: aisub.Cue{
			Start:      0,
			End:        10 * time.Second,
			Text:       "May the force be with you",
			Translated: "愿原力与你同在",
		},
		hasCue: true,
	}
	a := withRoots(&app{pages: []*page{p}})
	a.aiSub.engine = eng
	tt := newTester(a)
	tt.Frame()

	// Unconfigured click on AI 实时字幕 opens 设置 -> AI 字幕 instead of failing silently.
	if err := tt.Click("字幕：字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("AI 实时字幕（未配置）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsWatch || !a.settingsAISubOpen {
		t.Fatalf("expected settings dialog on 观影 with AI 实时字幕 expanded, open=%v page=%v aiSubOpen=%v", a.settingsOpen, a.settingsPage, a.settingsAISubOpen)
	}

	// Configure endpoint + bilingual display, close settings, and enable AI subtitles.
	a.aiSub.cfg = aisub.Config{
		BaseURL:   "http://127.0.0.1:8080/v1",
		Model:     "whisper-1",
		Bilingual: true,
	}
	a.settingsOpen = false
	// Advance past the 4s unconfigured-warning toast before re-interacting with the bottom bar.
	tt.Advance(5 * time.Second)
	tt.Frame()
	tt.Move(500, 400)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if err := tt.Click("字幕：字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("AI 实时字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !a.aiSub.on {
		t.Fatal("AI subtitles should be enabled")
	}
	if !tt.HasText("愿原力与你同在") || !tt.HasText("May the force be with you") {
		t.Fatalf("expected bilingual AI subtitle cue on stage, texts=%q", tt.Texts())
	}
	eng.mu.Lock()
	started := len(eng.starts)
	var sess *fakeAISubSession
	if len(eng.sessions) > 0 {
		sess = eng.sessions[0]
	}
	eng.mu.Unlock()
	if started != 1 || sess == nil {
		t.Fatalf("expected 1 started session, got %d", started)
	}

	// Turning off closes the session and hides the overlay.
	if err := tt.Click("字幕：AI 字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("关闭字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	sess.mu.Lock()
	closed := sess.closed
	sess.mu.Unlock()
	if a.aiSub.on || !closed {
		t.Fatalf("expected AI subtitles off and session closed, on=%v closed=%v", a.aiSub.on, closed)
	}
	if tt.HasText("愿原力与你同在") {
		t.Fatal("AI subtitle cue should disappear after turning off")
	}
}

func TestAISubRecognitionProgressOnlyWhileBehind(t *testing.T) {
	t.Parallel()
	const recognizing = "AI 字幕识别中…"
	const warning = "字幕翻译暂不可用，请检查翻译服务设置"
	for _, tc := range []struct {
		name     string
		ahead    time.Duration
		duration time.Duration
		live     bool
		clear    bool
		hasCue   bool
		detail   string
		want     string
	}{
		{name: "recognition behind", ahead: 9 * time.Second, duration: time.Minute, want: recognizing},
		{name: "unknown duration", ahead: 9 * time.Second, want: recognizing},
		{name: "buffered dialogue pause", ahead: 20 * time.Second, duration: time.Minute},
		{name: "small timing difference", ahead: 9500 * time.Millisecond, duration: time.Minute},
		{name: "video ended", ahead: 9 * time.Second, duration: 10 * time.Second},
		{name: "live delay", ahead: 9 * time.Second, live: true},
		{name: "clear mode", ahead: 9 * time.Second, clear: true},
		{name: "warning takes priority", ahead: 9 * time.Second, detail: warning, want: warning},
		{name: "active cue takes priority", ahead: 9 * time.Second, hasCue: true, want: "Recognized words"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := &fakeAISubEngine{
				status: aisub.Status{Kind: aisub.StatusRunning, AheadTo: tc.ahead, Detail: tc.detail},
				cue:    aisub.Cue{Start: 9 * time.Second, End: 11 * time.Second, Text: "Recognized words"},
				hasCue: tc.hasCue,
			}
			a := &app{clear: tc.clear}
			a.aiSub.cfg = aisub.Config{BaseURL: "http://localhost:8080/v1", Model: "whisper-1"}
			a.aiSub.engine, a.aiSub.manualOn = eng, true
			t.Cleanup(a.closeAISubSession)
			src := aisub.StreamSource{Key: "progress-test", Duration: tc.duration, Live: tc.live}
			tt := ui.NewTester(func(c *ui.Context) {
				a.syncAndDrawAISubtitle(c, "progress", src, 10*time.Second, false, false, 0, 720)
			}, 960, 720)
			tt.Frame()
			if got := tt.HasText(recognizing); got != (tc.want == recognizing) {
				t.Fatalf("recognition progress visible=%v, want %v; texts=%q", got, tc.want == recognizing, tt.Texts())
			}
			if tc.want != "" && !tt.HasText(tc.want) {
				t.Fatalf("missing %q; texts=%q", tc.want, tt.Texts())
			}
		})
	}
	if got := english(recognizing); got != "Recognizing AI subtitles…" {
		t.Fatalf("missing recognition progress translation: %q", got)
	}
}

func TestAISubWarningVisibleWithActiveCueAndVerticalOffset(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	p := stub("推荐", 1)
	s := p.list[0]
	s.v = dy.Video{ID: "vid-hardsub-1", PlayURL: "https://example.com/hardsub.mp4", Duration: 3 * time.Minute}
	ready(t, s)

	const warnText = "字幕翻译暂不可用，请检查翻译服务设置"
	eng := &fakeAISubEngine{
		status: aisub.Status{
			Kind:     aisub.StatusRunning,
			Detail:   warnText,
			CueCount: 1,
		},
		cue: aisub.Cue{
			Start: 0,
			End:   10 * time.Second,
			Text:  "Original foreign subtitle",
		},
		hasCue: true,
	}

	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
	a.aiSub.engine = eng
	a.loadSettings(file)
	a.aiSub.cfg = aisub.Config{
		BaseURL: "http://127.0.0.1:8080/v1",
		Model:   "whisper-1",
	}
	a.setAISubEnabled(true)

	tt := newTester(a)
	tt.Frame()

	if !tt.HasText("Original foreign subtitle") || !tt.HasText(warnText) {
		t.Fatalf("expected active cue and translation warning both visible, texts=%q", tt.Texts())
	}
	baseRect, ok := tt.Find("Original foreign subtitle")
	if !ok {
		t.Fatal("failed to locate subtitle cue bounds")
	}

	// Open AI subtitle settings and switch subtitle position to avoid burnt-in hard subtitles.
	a.openAISubSettings()
	tt.Frame()
	tvClickScrolled(t, a, tt, "AI 字幕位置")
	tt.Frame()
	if err := tt.Click("上移避让硬字幕"); err != nil {
		t.Fatal(err)
	}
	a.settingsOpen = false
	tt.Frame()

	if a.aiSub.cfg.VerticalOffset != 64 {
		t.Fatalf("expected VerticalOffset=64, got %d", a.aiSub.cfg.VerticalOffset)
	}
	shiftedRect, ok := tt.Find("Original foreign subtitle")
	if !ok {
		t.Fatal("failed to locate shifted subtitle cue bounds")
	}
	if baseRect.Y-shiftedRect.Y < 50 {
		t.Fatalf("expected subtitle to shift upward by ~64px, baseY=%.1f shiftedY=%.1f", baseRect.Y, shiftedRect.Y)
	}

	// Changing vertical position must not tear down or restart the active ASR session.
	eng.mu.Lock()
	starts := len(eng.starts)
	eng.mu.Unlock()
	if starts != 1 {
		t.Fatalf("changing display offset restarted session %d times, want 1", starts)
	}

	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if reloaded.aiSub.cfg.VerticalOffset != 64 {
		t.Fatalf("VerticalOffset did not persist: %+v", reloaded.aiSub.cfg)
	}
}

func TestAISubManualToggleSurvivesFeedNavigation(t *testing.T) {
	p := stub("推荐", 4)
	for i, s := range p.list {
		s.v.ID = fmt.Sprintf("clip-%d", i)
		ready(t, s)
	}
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
	file := filepath.Join(t.TempDir(), "settings.json")
	a.loadSettings(file)
	a.aiSub.cfg = aisub.Config{BaseURL: "http://localhost:8080/v1", Model: "whisper-1"}
	eng := &fakeAISubEngine{hasCue: true, cue: aisub.Cue{Text: "测试字幕"}}
	a.aiSub.engine = eng
	t.Cleanup(a.closeAISubSession)
	tt := newTester(a)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	next := func(want int) {
		t.Helper()
		a.lastNav = time.Time{} // bypass the navigation debounce between synthetic key presses
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if p.idx != want {
			t.Fatalf("clip %d, want %d", p.idx, want)
		}
	}
	tt.Frame()
	if a.aiSub.on || len(eng.starts) != 0 {
		t.Fatal("configuring an API must not start a subtitle session")
	}
	a.setAISubAuto(true)
	tt.Frame()
	if len(eng.starts) != 1 || !tt.HasText("测试字幕") {
		t.Fatal("automatic subtitles did not start")
	}
	click("字幕：AI 字幕")
	click("关闭字幕")
	next(1)
	if len(eng.starts) != 1 || !eng.sessions[0].closed || a.aiSub.on || tt.HasText("测试字幕") {
		t.Fatal("disabled subtitles restarted on the next clip")
	}
	toggleAutoSetting := func() {
		t.Helper()
		a.openAISubSettings()
		tt.Frame()
		tvClickScrolled(t, a, tt, "无字幕时自动开启 AI 字幕")
		tt.Frame()
		a.settingsOpen = false
		tt.Frame()
	}
	yt := &ytPlayer{}
	yt.video.ID = "other-player"
	ui.NewTester(func(c *ui.Context) {
		a.syncAndDrawAISubtitle(c, "yt", yt.aiSubSource(), 0, false, false, 0, 720)
	}, 960, 720).Frame()
	if a.aiSub.on || len(eng.starts) != 1 {
		t.Fatal("closing subtitles in Douyin restarted the engine in YouTube")
	}
	flushTestSettings(t, a)
	restarted := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	restarted.loadSettings(file)
	restartedEngine := &fakeAISubEngine{}
	restarted.aiSub.engine = restartedEngine
	restartedSlot := restarted.pages[0].list[0]
	restartedSlot.v.ID = "after-restart"
	ready(t, restartedSlot)
	newTester(restarted).Frame()
	if !restarted.aiSub.cfg.Ready() || restarted.aiSub.autoEnable || len(restartedEngine.starts) != 0 {
		t.Fatal("closing captions should keep automatic AI subtitles off after restarting")
	}
	click("字幕：字幕")
	click("AI 实时字幕")
	next(2)
	if len(eng.starts) != 3 || eng.starts[2].Key != "dy:clip-2" || !tt.HasText("测试字幕") {
		t.Fatalf("manual on did not follow the clip: %+v", eng.starts)
	}
	click("字幕：AI 字幕")
	click("AI 实时字幕")
	next(3)
	if len(eng.starts) != 3 || a.aiSub.on || tt.HasText("测试字幕") {
		t.Fatal("the AI toggle did not keep subtitles off")
	}

	// Re-enabling the global preference overrides the last manual OFF.
	toggleAutoSetting()
	if !a.aiSub.on || len(eng.starts) != 4 || !tt.HasText("测试字幕") {
		t.Fatal("Settings did not restore automatic subtitles")
	}
}

func TestAISubAutomaticYieldsToNativeOnNextClip(t *testing.T) {
	p := stub("推荐", 3)
	for i, s := range p.list {
		s.v.ID = fmt.Sprintf("native-%d", i)
		ready(t, s)
	}
	s := p.list[1]
	s.v.Subtitles = []dy.SubtitleTrack{{Lang: "zh", Label: "中文", URL: "https://example.test/track.vtt", Format: "webvtt"}}
	s.subPicked = true
	s.subLoadedURL = s.v.Subtitles[0].URL
	s.subRawCues = []tiktok.SubtitleCue{{End: 10 * time.Second, Text: "原生字幕"}}
	a := withRoots(&app{mode: modeTikTok, pages: []*page{p}, posted: make(chan func(), 16)})
	a.aiSub.cfg = aisub.Config{BaseURL: "http://localhost:8080/v1", Model: "whisper-1"}
	a.aiSub.autoEnable = true
	eng := &fakeAISubEngine{hasCue: true, cue: aisub.Cue{Text: "自动字幕"}}
	a.aiSub.engine = eng
	t.Cleanup(a.closeAISubSession)
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("自动字幕") {
		t.Fatal("missing auto captions")
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if p.idx != 1 || !tt.HasText("原生字幕") || tt.HasText("自动字幕") || len(eng.starts) != 1 || !eng.sessions[0].closed {
		t.Fatalf("native clip did not release AI: %q", tt.Texts())
	}
	for _, label := range []string{"字幕：中文字幕", "AI 实时字幕", "字幕：AI 字幕", "中文"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if a.aiSub.on || !tt.HasText("原生字幕") || len(eng.starts) != 2 || !eng.sessions[1].closed {
		t.Fatal("selecting the native track did not release manual AI")
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if p.idx != 2 || !tt.HasText("自动字幕") || len(eng.starts) != 3 {
		t.Fatal("automatic subtitles did not resume on the uncaptained clip")
	}
}

// Picking 自定义 AI 翻译 offers a DeepSeek template, and 测试连接 reaches the
// engine with only translation configured, no speech recognition.
func TestAISubDeepSeekTemplateTestsWithoutSpeechRecognition(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	eng := &fakeAISubEngine{testMsg: "AI 翻译接口连接成功"}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.aiSub.engine = eng
	a.loadSettings(file)

	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("播放与弹幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "AI 实时字幕接口")
	tt.Frame()
	tvClickScrolled(t, a, tt, "字幕翻译方式")
	tt.Frame()
	if err := tt.Click("自定义 AI 翻译"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "填入 DeepSeek 模板")
	tt.Frame()
	if a.aiSub.cfg.LLMBaseURL != "https://api.deepseek.com/v1" || a.aiSub.cfg.LLMModel != "deepseek-chat" || a.aiSub.cfg.LLMAPIKey != "" {
		t.Fatalf("DeepSeek template not applied: %+v", a.aiSub.cfg)
	}
	if a.aiSub.cfg.BaseURL != "" || a.aiSub.cfg.Model != "" {
		t.Fatalf("translation template touched speech recognition: %+v", a.aiSub.cfg)
	}
	a.aiSub.cfg.LLMAPIKey = "sk-deepseek"

	tt.Scroll(550, 200, 0, -500)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tvClickScrolled(t, a, tt, "测试连接")
	waitUntil(t, a, tt, "translation-only test finished", func() bool {
		return !a.aiSub.testBusy && tt.HasText("可用：AI 翻译接口连接成功")
	})
	eng.mu.Lock()
	tested := eng.lastCfg
	eng.mu.Unlock()
	if tested.LLMBaseURL != "https://api.deepseek.com/v1" || tested.LLMAPIKey != "sk-deepseek" {
		t.Fatalf("engine tested %+v", tested)
	}
	flushTestSettings(t, a)
}

// echoTranslator is an OpenAI-compatible chat completions endpoint that
// translates each line as "译:<line>", or fails every request.
func echoTranslator(t *testing.T, fail bool) (*httptest.Server, *atomic.Int32) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if fail || r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var req struct{ Messages []struct{ Content string } }
		var in struct{ Lines []string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &in) != nil {
			t.Error("bad chat completions request")
			return
		}
		out := make([]string, len(in.Lines))
		for i, l := range in.Lines {
			out[i] = "译:" + l
		}
		body, _ := json.Marshal(out)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

func customTranslateApp(baseURL string) *app {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.aiSub.cfg = aisub.Config{TranslateMode: aisub.TranslateLLM, LLMBaseURL: baseURL, LLMAPIKey: "sk-test", LLMModel: "deepseek-chat"}
	return a
}

// With 自定义 AI 翻译 set up and no speech recognition, TikTok descriptions,
// comments and subtitle tracks are translated by the custom endpoint.
func TestCustomAITranslatesTikTokTextWithoutSpeechRecognition(t *testing.T) {
	t.Parallel()
	srv, requests := echoTranslator(t, false)
	a := customTranslateApp(srv.URL + "/v1")

	s := &slot{v: dy.Video{ID: "7", Desc: "What a view"}}
	a.toggleDescTranslation(s)
	drainPostedUntil(t, a, 5*time.Second, func() bool { return !s.descTranslating })
	if s.descTrans != "译:What a view" || !s.descShowTrans {
		t.Fatalf("description translation = %q (toast %q)", s.descTrans, a.toast)
	}

	sh := &sheet{}
	a.toggleCommentTranslation(sh, dy.Comment{ID: "c1", Text: "so beautiful"})
	drainPostedUntil(t, a, 5*time.Second, func() bool { return !sh.trans["c1"].busy })
	if got := sh.trans["c1"]; got.text != "译:so beautiful" || !got.show {
		t.Fatalf("comment translation = %+v (toast %q)", got, a.toast)
	}

	s.subLoadedURL = "vtt"
	a.translateSubtitleCues(s, "vtt", []tiktok.SubtitleCue{{Text: "first"}, {Text: "已经是中文"}, {Text: "second"}})
	drainPostedUntil(t, a, 5*time.Second, func() bool { return !s.subTranslating })
	if len(s.subTransCues) != 3 || s.subTransCues[0].Text != "译:first" || s.subTransCues[1].Text != "已经是中文" || s.subTransCues[2].Text != "译:second" {
		t.Fatalf("subtitle translation = %+v", s.subTransCues)
	}
	if requests.Load() != 3 {
		t.Fatalf("custom endpoint got %d requests, want one per translation", requests.Load())
	}
}

// YouTube subtitles use the custom translator instead of the free chain, and
// fall back to the free chain when the custom endpoint fails.
func TestYouTubeSubtitlesPreferCustomAITranslation(t *testing.T) {
	t.Parallel()
	var freeCalls atomic.Int32
	svc := &stubYTService{
		fetchSubFn: func(context.Context, yt.SubtitleTrack) ([]yt.SubtitleCue, error) {
			return []yt.SubtitleCue{{End: 5 * time.Second, Text: "Hello YouTube"}}, nil
		},
		transSubFn: func(_ context.Context, cues []yt.SubtitleCue, _ string) ([]yt.SubtitleCue, error) {
			freeCalls.Add(1)
			out := make([]yt.SubtitleCue, len(cues))
			for i, c := range cues {
				c.Translated = "免费:" + c.Text
				out[i] = c
			}
			return out, nil
		},
	}
	for _, tc := range []struct {
		name      string
		fail      bool
		want      string
		wantFree  int32
		wantAsked bool
	}{
		{"custom", false, "译:Hello YouTube", 0, true},
		{"custom fails", true, "免费:Hello YouTube", 1, true},
	} {
		freeCalls.Store(0)
		srv, requests := echoTranslator(t, tc.fail)
		a := customTranslateApp(srv.URL + "/v1/chat/completions")
		yp := &ytPlayer{subtitles: []yt.SubtitleTrack{{Lang: "en"}}}
		a.yt = &ytApp{svc: svc, player: yp}
		a.ytSelectSubtitle(yp, 0)
		drainPostedUntil(t, a, 10*time.Second, func() bool {
			return len(yp.subCues) == 1 && yp.subCues[0].Translated != ""
		})
		if got := yp.subCues[0].Translated; got != tc.want || freeCalls.Load() != tc.wantFree || (requests.Load() > 0) != tc.wantAsked {
			t.Fatalf("%s: Translated=%q free=%d custom=%d", tc.name, got, freeCalls.Load(), requests.Load())
		}
	}
}
