// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/fq/tts"
)

type stubTTSProvider struct {
	id     string
	voices []tts.Voice
	err    error
	mu     sync.Mutex
	calls  []string
}

func (s *stubTTSProvider) ID() string { return s.id }

func (s *stubTTSProvider) ListVoices(context.Context) ([]tts.Voice, error) {
	return append([]tts.Voice(nil), s.voices...), nil
}

func (s *stubTTSProvider) Synthesize(_ context.Context, text, _ string) (tts.AudioClip, error) {
	s.mu.Lock()
	s.calls = append(s.calls, text)
	s.mu.Unlock()
	if s.err != nil {
		return tts.AudioClip{}, s.err
	}
	return tts.AudioClip{Data: []byte("RIFF\x24\x00\x00\x00WAVE"), Format: tts.FormatWAV}, nil
}

type stubTTSPlayer struct {
	mu             sync.Mutex
	playing        bool
	closed         bool
	speed          float64
	volume         float64
	preservesPitch bool
	onEnd          func()
}

func (p *stubTTSPlayer) Play()  { p.mu.Lock(); p.playing = true; p.mu.Unlock() }
func (p *stubTTSPlayer) Pause() { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *stubTTSPlayer) Stop()  { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *stubTTSPlayer) Close() { p.mu.Lock(); p.playing = false; p.closed = true; p.mu.Unlock() }

func (p *stubTTSPlayer) SetVolume(v float64) { p.mu.Lock(); p.volume = v; p.mu.Unlock() }
func (p *stubTTSPlayer) SetSpeed(s float64)  { p.mu.Lock(); p.speed = s; p.mu.Unlock() }
func (p *stubTTSPlayer) SetPreservesPitch(on bool) {
	p.mu.Lock()
	p.preservesPitch = on
	p.mu.Unlock()
}

func (p *stubTTSPlayer) OnEnd(fn func()) func() {
	p.mu.Lock()
	p.onEnd = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.onEnd = nil
		p.mu.Unlock()
	}
}

func (p *stubTTSPlayer) triggerEnd() {
	p.mu.Lock()
	p.playing = false
	fn := p.onEnd
	p.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

func installStubTTS(a *app, sys, oai *stubTTSProvider) *struct {
	mu   sync.Mutex
	list []*stubTTSPlayer
} {
	players := &struct {
		mu   sync.Mutex
		list []*stubTTSPlayer
	}{}
	a.fqTTS.newProvider = func(id string, _ tts.OpenAIConfig) tts.Provider {
		if id == tts.ProviderOpenAI && oai != nil {
			return oai
		}
		return sys
	}
	a.fqTTS.newPlayer = func(tts.AudioClip) (tts.AudioPlayer, error) {
		p := &stubTTSPlayer{}
		players.mu.Lock()
		players.list = append(players.list, p)
		players.mu.Unlock()
		return p, nil
	}
	return players
}

func TestFQTTSReaderPlaybackControlsHighlightAndAutoAdvance(t *testing.T) {
	const bookID = "7300000000000000001"
	const ch1ID = "7300000000000000101"
	const ch2ID = "7300000000000000102"
	ch1Paras := makeFQParagraphs(12, "第一章")
	ch2Paras := []string{
		"第二章第一段：黎明微光穿透云层，城门缓缓开启。",
		"第二章第二段：旅人背起行囊踏上青石大道。",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "长夜行", "墨客", "第一章 夜风", "", ch2ID, ch1Paras, nil))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "长夜行", "墨客", "第二章 晨光", ch1ID, "", ch2Paras, nil))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer a.fqTTSStop()
	sys := &stubTTSProvider{id: tts.ProviderSystem}
	players := installStubTTS(a, sys, nil)

	tt.SetSize(1024, 680)
	a.fqPaperTheme = "sepia"
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()
	tt.Frame()

	// Scroll down slightly so currentParagraphIndex() > 0 before clicking 「听书」.
	rd := &a.fq.reader
	if rd.scroll.MaxY > 120 {
		rd.scroll.Y = rd.paraY[2]
		tt.Frame()
	}
	startIdx := rd.currentParagraphIndex()
	if startIdx < 1 {
		t.Fatalf("expected scrolled startIdx >= 1, got %d (MaxY=%v paraY=%v)", startIdx, rd.scroll.MaxY, rd.paraY)
	}

	// Click toolbar button 「听书」.
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click 听书: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.ParaIdx == startIdx
	}, "tts start at current paragraph")
	tt.Frame()

	wantCounter := fmt.Sprintf("第 %d / %d 段", startIdx+1, len(ch1Paras))
	if !tt.HasText(wantCounter) {
		t.Fatalf("floating bar missing %q; texts=%q", wantCounter, tt.Texts())
	}
	if _, ok := a.fqTTSHighlightPara(a.fq, rd); !ok {
		t.Fatal("expected active TTS paragraph highlight")
	}

	// Verify NowPlaying metadata is published when main pane is modeFanqie.
	if info, showing := mygo.NowPlaying.Info(); !showing || info.Title != "第一章 夜风" || info.Artist != "长夜行" {
		t.Fatalf("NowPlaying mismatch: showing=%v info=%+v", showing, info)
	}

	// Optional headless screenshot capture for visual verification.
	if shotPath := os.Getenv("FQ_TTS_SHOT_PATH"); shotPath != "" {
		tt.Frame()
		f, err := os.Create(shotPath)
		if err != nil {
			t.Fatalf("create screenshot: %v", err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatalf("encode screenshot: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close screenshot: %v", err)
		}
	}

	// Cycle speed 1.0x -> 1.25x.
	if !tt.HasText("1.0x") {
		t.Fatalf("expected 1.0x speed pill; texts=%q", tt.Texts())
	}
	if err := tt.Click("切换语速"); err != nil {
		t.Fatalf("click speed pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("1.25x") || a.fqTTSSpeedValue() != 1.25 {
		t.Fatalf("expected speed 1.25x, got %v texts=%q", a.fqTTSSpeedValue(), tt.Texts())
	}
	players.mu.Lock()
	curP := players.list[len(players.list)-1]
	players.mu.Unlock()
	curP.mu.Lock()
	if curP.speed != 1.25 || !curP.preservesPitch {
		t.Errorf("player speed=%v preservesPitch=%v, want 1.25/true", curP.speed, curP.preservesPitch)
	}
	curP.mu.Unlock()

	a.setVolume(.5, false)
	a.volumeStepPct = 3
	tt.Key(ui.Shift, ui.KeyMinus)
	curP.mu.Lock()
	if curP.volume != .47 {
		t.Errorf("TTS volume after 3%% step = %g", curP.volume)
	}
	curP.mu.Unlock()

	// The bar's own 音量 popover mutes and restores the reading.
	if err := tt.Click("音量"); err != nil {
		t.Fatalf("click volume: %v", err)
	}
	tt.Frame()
	if !tt.HasText("47") {
		t.Fatalf("volume popover missing 47; texts=%q", tt.Texts())
	}
	if shotPath := os.Getenv("FQ_TTS_VOLUME_SHOT_PATH"); shotPath != "" {
		f, err := os.Create(shotPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}
	for _, step := range []struct {
		click string
		want  float64
	}{{"静音", 0}, {"取消静音", .47}} {
		if err := tt.Click(step.click); err != nil {
			t.Fatalf("click %s: %v", step.click, err)
		}
		tt.Frame()
		curP.mu.Lock()
		got := curP.volume
		curP.mu.Unlock()
		if got != step.want {
			t.Errorf("TTS volume after %s = %g, want %g", step.click, got, step.want)
		}
	}
	if err := tt.Click("音量"); err != nil {
		t.Fatalf("close volume: %v", err)
	}
	tt.Frame()

	// Pause via floating bar toggle, then resume via toolbar button 「听书」.
	if err := tt.Click("暂停朗读"); err != nil {
		t.Fatalf("click pause: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Paused }, "tts paused")
	tt.Frame()
	if !tt.HasText("已暂停") {
		t.Fatalf("expected 已暂停 indicator; texts=%q", tt.Texts())
	}
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click toolbar 听书 to resume: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && !a.fq.tts.state.Paused }, "tts resumed")
	tt.Frame()

	// Paragraph advance updates highlight index.
	players.mu.Lock()
	p0 := players.list[len(players.list)-1]
	players.mu.Unlock()
	p0.triggerEnd()
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && a.fq.tts.state.ParaIdx == startIdx+1 }, "advance to next para")
	tt.Frame()
	if hi, ok := a.fqTTSHighlightPara(a.fq, rd); !ok || hi != startIdx+1 {
		t.Fatalf("highlight para = (%d, %v), want (%d, true)", hi, ok, startIdx+1)
	}

	// Jump to last paragraph and finish -> auto-advances to chapter 2 para 0.
	a.fqTTSStartFromReader(len(ch1Paras) - 1)
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.ItemID == ch1ID && a.fq.tts.state.ParaIdx == len(ch1Paras)-1
	}, "start last paragraph of ch1")
	players.mu.Lock()
	lastCh1 := players.list[len(players.list)-1]
	players.mu.Unlock()
	lastCh1.triggerEnd()

	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil &&
			a.fq.tts.state.Playing && a.fq.tts.state.ItemID == ch2ID && a.fq.tts.state.ParaIdx == 0
	}, "chapter 2 auto-advance from para 0")
	tt.Frame()
	if !tt.HasText("第 1 / 2 段") {
		t.Fatalf("expected ch2 counter 第 1 / 2 段; texts=%q", tt.Texts())
	}

	// Stop button halts playback, hides bar, and clears NowPlaying.
	if err := tt.Click("停止听书"); err != nil {
		t.Fatalf("click stop: %v", err)
	}
	tt.Frame()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS inactive after clicking stop")
	}
	if tt.HasText("第 1 / 2 段") {
		t.Fatal("expected floating bar hidden after stop")
	}
	if _, showing := mygo.NowPlaying.Info(); showing {
		t.Fatal("expected NowPlaying cleared after stop")
	}
	if a.fq.tts.engine != nil {
		a.fq.tts.engine.Wait()
	}
}

func TestFQTTSStopsOnLeaveReaderAndModeSwitch(t *testing.T) {
	const bookID = "7300000000000000002"
	const ch1ID = "7300000000000000201"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "风起", "作者", "第一章", "", "", []string{"第一段正文"}, nil))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, nil)

	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch load")
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing }, "tts playing")

	a.fqPop()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS stopped when popping reader")
	}

	// Re-open, start TTS, then switch away from modeFanqie.
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch reload")
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing }, "tts playing again")

	a.fqSuspend()
	if a.fq.tts.state.Active {
		t.Fatal("expected TTS stopped on fqSuspend")
	}
}

func TestFQTTSSettingsPrivacyNoticeAndKeychainIsolation(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	sys := &stubTTSProvider{
		id: tts.ProviderSystem,
		voices: []tts.Voice{
			{ID: "Tingting", Name: "Tingting", Lang: "zh_CN"},
			{ID: "Samantha", Name: "Samantha", Lang: "en_US"},
		},
	}
	installStubTTS(a, sys, &stubTTSProvider{id: tts.ProviderOpenAI})

	tt.SetSize(1024, 780)
	a.openModeSettings(modeFanqie)
	a.settingsFQTTSOpen = true
	a.fqTTS.provider = tts.ProviderOpenAI
	a.fqTTS.openAIBaseURL = "http://127.0.0.1:8880/v1"
	tt.Frame()
	waitFQ(t, a, tt, func() bool { return a.fqTTS.voicesLoaded }, "system voices loaded")
	tt.Frame()

	const wantNotice = "将使用第三方或自建音色，章节正文将发送至你配置的接口"
	if !tt.HasText(wantNotice) {
		t.Fatalf("missing third-party voice notice %q in settings; texts=%q", wantNotice, tt.Texts())
	}
	if !tt.HasText("自定义音色失败时自动降级系统语音") {
		t.Fatalf("missing fallback checkbox in settings; texts=%q", tt.Texts())
	}

	// Save OpenAI API key into SecretStore; it must NEVER appear in settings JSON.
	a.fqTTS.keyDraft = "sk-super-secret-tts-key"
	a.fqTTSSaveAPIKey()
	if !a.fqTTS.hasKey || a.fqTTS.keyDraft != "" {
		t.Fatalf("expected key saved and draft cleared: hasKey=%v draft=%q", a.fqTTS.hasKey, a.fqTTS.keyDraft)
	}
	gotSecret, err := a.fqTTSSecretStore().Get(fqTTSOpenAIKeyName)
	if err != nil || gotSecret != "sk-super-secret-tts-key" {
		t.Fatalf("SecretStore get = (%q, %v), want sk-super-secret-tts-key", gotSecret, err)
	}
	rawSettings, err := json.Marshal(a.current())
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if strings.Contains(string(rawSettings), "sk-super-secret-tts-key") {
		t.Fatalf("TTS API key leaked into settings.json: %s", rawSettings)
	}

	// Clearing removes it from SecretStore.
	a.fqTTSClearAPIKey()
	if _, err := a.fqTTSSecretStore().Get(fqTTSOpenAIKeyName); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound after clear, got %v", err)
	}
}

func TestFQTTSEnglishModeHasNoLeftoverChinese(t *testing.T) {
	const bookID = "7300000000000000003"
	const ch1ID = "7300000000000000301"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reader/"+ch1ID {
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "Night Walk", "Ink", "Chapter 1", "", "", []string{
				"First paragraph of the novel.",
				"Second paragraph of the novel.",
			}, nil))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer a.fqTTSStop()
	// Force OpenAI failure -> system fallback so the fallback badge is also checked in English.
	a.fqTTS.provider = tts.ProviderOpenAI
	a.fqTTS.openAIBaseURL = "http://127.0.0.1:9999/v1"
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, &stubTTSProvider{id: tts.ProviderOpenAI, err: errors.New("boom")})

	setUILang(langEnglish)
	defer setUILang("")

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "ch load")
	tt.Frame()

	if !tt.HasText("Listen") {
		t.Fatalf("expected English toolbar button 'Listen'; texts=%q", tt.Texts())
	}
	if err := tt.Click("Listen"); err != nil {
		t.Fatalf("click Listen: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.Playing && a.fq.tts.state.UsingFallback }, "english tts fallback playing")
	tt.Frame()

	for _, want := range []string{"Para 1 / 2", "System fallback", "1.0x"} {
		if !tt.HasText(want) {
			t.Fatalf("missing English TTS bar text %q; texts=%q", want, tt.Texts())
		}
	}
	for _, txt := range tt.Texts() {
		if hasHan(txt) {
			t.Errorf("leftover Chinese text rendered under English UI: %q", txt)
		}
	}
	// Check accessible button labels on the floating bar too.
	for _, lbl := range []string{"Previous", "Previous paragraph", "Pause reading", "Next paragraph", "Next", "Switch voice", "Change speech speed", "Stop reading aloud"} {
		if _, ok := tt.Access(lbl); !ok {
			t.Errorf("missing English accessible label %q", lbl)
		}
	}
}

type stubChapterPlayer struct {
	mu      sync.Mutex
	audio   tts.ChapterAudio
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

func (p *stubChapterPlayer) Play()  { p.mu.Lock(); p.playing = true; p.mu.Unlock() }
func (p *stubChapterPlayer) Pause() { p.mu.Lock(); p.playing = false; p.mu.Unlock() }
func (p *stubChapterPlayer) Close() { p.mu.Lock(); p.playing = false; p.closed = true; p.mu.Unlock() }

func (p *stubChapterPlayer) Seek(at time.Duration) {
	p.mu.Lock()
	p.pos = at
	p.seeks = append(p.seeks, at)
	p.ended = false
	p.mu.Unlock()
}

func (p *stubChapterPlayer) SetSpeed(rate float64) { p.mu.Lock(); p.speed = rate; p.mu.Unlock() }
func (p *stubChapterPlayer) SetVolume(v float64)   { p.mu.Lock(); p.volume = v; p.mu.Unlock() }

func (p *stubChapterPlayer) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pos
}

func (p *stubChapterPlayer) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dur
}

func (p *stubChapterPlayer) Ended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

func (p *stubChapterPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *stubChapterPlayer) setPos(d time.Duration) {
	p.mu.Lock()
	p.pos = d
	p.mu.Unlock()
}

func (p *stubChapterPlayer) setEnded() {
	p.mu.Lock()
	p.playing = false
	p.ended = true
	p.mu.Unlock()
}

func TestFQTTSFanqieOfficialReadingEndToEnd(t *testing.T) {
	const (
		bookID       = "7143038691944959011"
		ch1ID        = "7173216089122439711"
		ch2ID        = "7173216089122439712"
		spadeAVector = "nLwSxG6JI85zhT//c7AK4HauO+lzrg7TdZwO0XWrP+J0pDypqQ=="
		wantKeyHex   = "1be760855c48a8c86000eeb8c5bb1010"
	)
	ch1Paras := []string{
		"第一章第一段：北风卷地白草折，胡天八月即飞雪。",
		"第一章第二段：忽如一夜春风来，千树万树梨花开。",
		"第一章第三段：散入珠帘湿罗幕，狐裘不暖锦衾薄。",
		"第一章第四段：将军角弓不得控，都护铁衣冷难着。",
	}
	ch2Paras := []string{
		"第二章第一段：瀚海阑干百丈冰，愁云惨淡万里凝。",
		"第二章第二段：中军置酒饮归客，胡琴琵琶与羌笛。",
	}

	var failPlayInfo atomic.Bool
	var reqMu sync.Mutex
	var requestedTones []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "雪夜听书", "岑参", "第一章 飞雪", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "雪夜听书", "岑参", "第二章 归客", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		case "/service/2/device_register/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
		case "/reading/bookapi/audio/toneinfo/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"relate_novel_bookid": 7143038691944959011,
					"tts_tones": [
						{"id": 80, "title": "升级版", "is_multi_tone": true, "parent_tone_id": 51, "description": "自然流畅", "badge": "多角色", "tone_gender": 0},
						{"id": 51, "title": "经典版", "is_multi_tone": true, "parent_tone_id": 51, "description": "很多人听", "badge": "多角色", "tone_gender": 0},
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1}
					]
				}
			}`)
		case "/reading/reader/audio/playinfo/":
			if failPlayInfo.Load() {
				http.Error(w, "upstream unavailable", http.StatusBadGateway)
				return
			}
			toneID := r.URL.Query().Get("tone_id")
			itemID := r.URL.Query().Get("item_ids")
			reqMu.Lock()
			requestedTones = append(requestedTones, itemID+":"+toneID)
			reqMu.Unlock()

			vm, _ := json.Marshal(map[string]any{
				"video_duration": 60.0,
				"url_expire":     1799999999,
				"video_list": map[string]any{
					"video_1": map[string]any{
						"bitrate":    50396,
						"codec_type": "opus",
						"encrypt":    true,
						"spade_a":    spadeAVector,
						"volume":     map[string]any{"loudness": -15.0, "peak": 0.88},
					},
				},
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": []map[string]any{{
					"main_url":       "https://cdn.example/" + itemID + "-" + toneID + ".mp4",
					"backup_url":     "https://cdn2.example/" + itemID + "-" + toneID + ".mp4",
					"is_encrypt":     true,
					"encryption_key": spadeAVector,
					"item_id":        itemID,
					"video_model":    string(vm),
				}},
			})
		case "/reading/reader/audio/timepoint/":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("item_id") == ch1ID {
				fmt.Fprintf(w, `{
					"code": 0,
					"message": "SUCCESS",
					"para_match_data": {
						"text_para_match_data": {
							%q: [
								{"para": 0, "container_index": 0, "start_time": 0, "item_id": %q},
								{"para": 1, "container_index": 1, "start_time": 15000, "item_id": %q},
								{"para": 2, "container_index": 2, "start_time": 30000, "item_id": %q},
								{"para": 3, "container_index": 3, "start_time": 45000, "item_id": %q}
							]
						}
					}
				}`, bookID, ch1ID, ch1ID, ch1ID, ch1ID)
				return
			}
			fmt.Fprint(w, `{"code": 101048, "message": "TTS_NO_AVAILABLE_TIMEPOINT_DATA"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer func() {
		a.fqTTSStop()
		if a.fq != nil && a.fq.tts.engine != nil {
			a.fq.tts.engine.Wait()
		}
	}()

	sys := &stubTTSProvider{id: tts.ProviderSystem}
	installStubTTS(a, sys, nil)

	var chPlayersMu sync.Mutex
	var chPlayers []*stubChapterPlayer
	a.fqTTS.newChapterPlayer = func(_ context.Context, audio tts.ChapterAudio) (tts.ChapterPlayer, error) {
		p := &stubChapterPlayer{audio: audio, dur: audio.Duration}
		chPlayersMu.Lock()
		chPlayers = append(chPlayers, p)
		chPlayersMu.Unlock()
		return p, nil
	}

	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = fq.DefaultAudioToneID

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()

	// Start official Fanqie AI reading from toolbar button 「听书」.
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click 听书: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.ChapterAudio && !st.Loading && st.ToneID == 80
	}, "fanqie chapter audio start")
	tt.Frame()

	chPlayersMu.Lock()
	if len(chPlayers) != 1 {
		chPlayersMu.Unlock()
		t.Fatalf("chapter players opened = %d, want 1", len(chPlayers))
	}
	p1 := chPlayers[0]
	chPlayersMu.Unlock()

	if gotHex := hex.EncodeToString(p1.audio.DecryptKey); gotHex != wantKeyHex {
		t.Fatalf("DecryptKey = %q, want %q", gotHex, wantKeyHex)
	}
	if p1.audio.StreamURL != "https://cdn.example/"+ch1ID+"-80.mp4" || p1.audio.BackupURL != "https://cdn2.example/"+ch1ID+"-80.mp4" {
		t.Fatalf("unexpected stream URLs: main=%q backup=%q", p1.audio.StreamURL, p1.audio.BackupURL)
	}
	if p1.audio.Loudness != -15.0 || p1.audio.Peak != 0.88 {
		t.Fatalf("loudness/peak = (%v, %v), want (-15.0, 0.88)", p1.audio.Loudness, p1.audio.Peak)
	}
	for _, want := range []string{"第 1 / 4 段", "00:00 / 01:00", "多角色 · 升级版"} {
		if !tt.HasText(want) {
			t.Fatalf("floating bar missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Advancing player position to 18s updates highlight to paragraph 1 and clock to 00:18 / 01:00.
	p1.setPos(18 * time.Second)
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.ParaIdx == 1 && a.fq.tts.state.Position == 18*time.Second
	}, "timeline follow para 1")
	tt.Frame()
	if hi, ok := a.fqTTSHighlightPara(a.fq, &a.fq.reader); !ok || hi != 1 {
		t.Fatalf("highlight para = (%d, %v), want (1, true)", hi, ok)
	}
	if !tt.HasText("00:18 / 01:00") || !tt.HasText("第 2 / 4 段") {
		t.Fatalf("expected clock 00:18 / 01:00 and 第 2 / 4 段; texts=%q", tt.Texts())
	}

	// Next / previous paragraph buttons seek the ChapterPlayer.
	if err := tt.Click("下一段"); err != nil {
		t.Fatalf("click 下一段: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.ParaIdx == 2 }, "step next para")
	if got := p1.Position(); got != 30*time.Second {
		t.Fatalf("player position after 下一段 = %v, want 30s", got)
	}
	if err := tt.Click("上一段"); err != nil {
		t.Fatalf("click 上一段: %v", err)
	}
	waitFQ(t, a, tt, func() bool { return a.fq.tts.state.ParaIdx == 1 }, "step prev para")
	if got := p1.Position(); got != 15*time.Second {
		t.Fatalf("player position after 上一段 = %v, want 15s", got)
	}

	// Click 「切换音色」 to open book tones popover and switch to 「多角色 · 经典版」 (51).
	if err := tt.Click("切换音色"); err != nil {
		t.Fatalf("click 切换音色: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.toneMenuOpen && len(a.fq.tts.tones) == 3 && !a.fq.tts.tonesLoading
	}, "book tones loaded in popover")
	tt.Frame()
	for _, want := range []string{"番茄官方智能朗读", "多角色 · 经典版", "成熟大叔音升级版", "系统离线语音"} {
		if !tt.HasText(want) {
			t.Fatalf("tone popover missing %q; texts=%q", want, tt.Texts())
		}
	}

	if err := tt.Click("多角色 · 经典版"); err != nil {
		t.Fatalf("click 多角色 · 经典版: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.ChapterAudio && st.ToneID == 51 && st.ParaIdx == 1
	}, "restarted with classic multi-role tone 51 at para 1")
	tt.Frame()

	if a.fq.tts.toneMenuOpen {
		t.Fatal("expected tone popover closed after selecting tone")
	}
	if a.fqTTSFanqieToneIDValue() != 51 {
		t.Fatalf("fanqieToneID = %d, want 51", a.fqTTSFanqieToneIDValue())
	}
	if !tt.HasText("多角色 · 经典版") {
		t.Fatalf("expected floating bar tone badge 多角色 · 经典版; texts=%q", tt.Texts())
	}

	chPlayersMu.Lock()
	p2 := chPlayers[len(chPlayers)-1]
	chPlayersMu.Unlock()
	if got := p2.Position(); got != 15*time.Second {
		t.Fatalf("tone-switch player seeked to %v, want 15s (para 1)", got)
	}

	// Ending chapter 1 auto-advances reader to chapter 2 and starts official AI reading at para 0.
	p2.setEnded()
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil &&
			st.Playing && st.ChapterAudio && st.ItemID == ch2ID && st.ParaIdx == 0 && st.ToneID == 51
	}, "auto-advance to chapter 2 in official fanqie AI reading")

	// Failing /playinfo/ triggers automatic fallback to system TTS with official-reading toast.
	a.fqTTSStop()
	failPlayInfo.Store(true)
	a.toast = ""
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.UsingFallback && !st.ChapterAudio
	}, "fallback to system TTS when official AI reading fails")
	tt.Frame()
	if !tt.HasText("官方智能朗读失败，已自动降级系统语音") {
		t.Fatalf("expected fallback toast 官方智能朗读失败，已自动降级系统语音; texts=%q", tt.Texts())
	}
	if !tt.HasText("系统降级") {
		t.Fatalf("expected 系统降级 badge after fallback; texts=%q", tt.Texts())
	}

	reqMu.Lock()
	if len(requestedTones) < 3 {
		t.Fatalf("expected at least 3 playinfo requests (ch1:80, ch1:51, ch2:51), got %v", requestedTones)
	}
	reqMu.Unlock()
}

func TestFQTTSFanqieSettingsRoundTripUIAndCompanionSync(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	a.settingsFile = settingsPath
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, nil)

	// 1) Settings JSON round-trip for ProviderFanqie + custom FanqieToneID + FanqieStreamTTS.
	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = fq.ClassicMultiAudioToneID
	a.fqTTS.fanqieStreamTTS = true
	a.saveSettings()
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if !strings.Contains(string(raw), `"provider": "fanqie"`) ||
		!strings.Contains(string(raw), `"fanqieToneID": 51`) ||
		!strings.Contains(string(raw), `"fanqieStreamTTS": true`) {
		t.Fatalf("settings.json missing fanqie provider/toneID/streamTTS:\n%s", raw)
	}

	var reloaded app
	reloaded.loadSettings(settingsPath)
	if reloaded.fqTTSProviderValue() != tts.ProviderFanqie ||
		reloaded.fqTTSFanqieToneIDValue() != 51 ||
		!reloaded.fqTTS.fanqieStreamTTS {
		t.Fatalf("reloaded provider=%q toneID=%d streamTTS=%v, want fanqie / 51 / true",
			reloaded.fqTTSProviderValue(), reloaded.fqTTSFanqieToneIDValue(), reloaded.fqTTS.fanqieStreamTTS)
	}

	// Default tone (80) is omitted on export and compares equal to 0; FanqieStreamTTS differs.
	if !eqFQTTSSettings(&fqTTSSettingsJSON{Provider: tts.ProviderFanqie, FanqieToneID: 0}, &fqTTSSettingsJSON{Provider: tts.ProviderFanqie, FanqieToneID: fq.DefaultAudioToneID}) {
		t.Fatal("expected eqFQTTSSettings to treat FanqieToneID 0 and DefaultAudioToneID as equal")
	}
	if eqFQTTSSettings(&fqTTSSettingsJSON{Provider: tts.ProviderFanqie, FanqieStreamTTS: true}, &fqTTSSettingsJSON{Provider: tts.ProviderFanqie, FanqieStreamTTS: false}) {
		t.Fatal("expected eqFQTTSSettings to detect FanqieStreamTTS change")
	}

	// 2) Settings UI renders official tone picker, streaming toggle, and fallback toggle cleanly in Chinese and English.
	tt.SetSize(1024, 780)
	a.switchMode(modeFanqie)
	a.openModeSettings(modeFanqie)
	a.settingsFQTTSOpen = true
	tt.Frame()
	for _, want := range []string{"番茄智能朗读", "官方默认音色", "逐句流式合成", "优先使用逐句流式合成（需登录）", "官方朗读失败时自动降级系统语音"} {
		if !tt.HasText(want) {
			t.Fatalf("settings UI missing %q; texts=%q", want, tt.Texts())
		}
	}

	var missed []string
	prevMissed := trMissed
	trMissed = func(zh, en string) {
		missed = append(missed, zh+" -> "+en)
	}
	defer func() {
		trMissed = prevMissed
		setUILang("")
	}()
	setUILang(langEnglish)
	tt.Frame()
	for _, want := range []string{"Fanqie AI reading", "Default official voice", "Streaming synthesis", "Prefer streaming synthesis (sign-in required)", "Fall back to system voice when official AI reading fails"} {
		if !tt.HasText(want) {
			t.Fatalf("English settings UI missing %q; texts=%q", want, tt.Texts())
		}
	}
	for _, txt := range tt.Texts() {
		if hasHan(txt) {
			t.Errorf("leftover Chinese in Fanqie TTS English settings: %q", txt)
		}
	}
	if len(missed) > 0 {
		t.Fatalf("untranslated strings in Fanqie TTS settings: %v", missed)
	}
	setUILang("")

	// 3) Companion remote settings sync preserves Fanqie provider/toneID/streamTTS and resets cleanly.
	a.fqTTS.provider = tts.ProviderSystem
	a.fqTTS.fanqieToneID = fq.DefaultAudioToneID
	a.fqTTS.fanqieStreamTTS = false
	_, setTTS, err := a.applyPCRemoteSettings(pcCompanionSettings{
		HasSettings: true,
		FQTTS: &fqTTSSettingsJSON{
			Provider:        tts.ProviderFanqie,
			FanqieToneID:    74,
			FanqieStreamTTS: true,
		},
	}, false, false)
	if err != nil || !setTTS {
		t.Fatalf("applyPCRemoteSettings setTTS=(%v, %v)", setTTS, err)
	}
	if a.fqTTSProviderValue() != tts.ProviderFanqie || a.fqTTSFanqieToneIDValue() != 74 || !a.fqTTS.fanqieStreamTTS {
		t.Fatalf("after companion sync: provider=%q toneID=%d streamTTS=%v, want fanqie / 74 / true",
			a.fqTTSProviderValue(), a.fqTTSFanqieToneIDValue(), a.fqTTS.fanqieStreamTTS)
	}

	_, _, err = a.applyPCRemoteSettings(pcCompanionSettings{}, false, true)
	if err != nil {
		t.Fatalf("applyPCRemoteSettings clearManagedTTS: %v", err)
	}
	if a.fqTTSProviderValue() != tts.ProviderSystem || a.fqTTSFanqieToneIDValue() != fq.DefaultAudioToneID || a.fqTTS.fanqieStreamTTS {
		t.Fatalf("after clearManagedTTS: provider=%q toneID=%d streamTTS=%v, want system / %d / false",
			a.fqTTSProviderValue(), a.fqTTSFanqieToneIDValue(), a.fqTTS.fanqieStreamTTS, fq.DefaultAudioToneID)
	}
}

func TestFQTTSFanqieStreamTTSPlaybackControlsHighlightAndAutoAdvance(t *testing.T) {
	const (
		bookID       = "7143038691944959021"
		ch1ID        = "7173216089122439811"
		ch2ID        = "7173216089122439812"
		spadeAVector = "nLwSxG6JI85zhT//c7AK4HauO+lzrg7TdZwO0XWrP+J0pDypqQ=="
		wantKeyHex   = "1be760855c48a8c86000eeb8c5bb1010"
	)
	ch1Paras := []string{
		"第一章第一段：山雨欲来风满楼，长街灯火微摇。",
		"第一章第二段：青衫客踏步过桥，袖中竹笛微鸣。",
		"第一章第三段：檐角铜铃作响，雨点渐次落下。",
	}
	ch2Paras := []string{
		"第二章第一段：晨雾散尽，远山如黛。",
		"第二章第二段：渡口船夫解缆离岸。",
	}

	var reqMu sync.Mutex
	var streamTaskIDs []string
	var playInfoCalls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "听雨记", "清风", "第一章 夜雨", "", ch2ID, ch1Paras, map[string]any{"order": 1}))
		case "/reader/" + ch2ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch2ID, "听雨记", "清风", "第二章 晨渡", ch1ID, "", ch2Paras, map[string]any{"order": 2}))
		case "/service/2/device_register/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
		case "/reading/bookapi/audio/toneinfo/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"relate_novel_bookid": 7143038691944959021,
					"tts_tones": [
						{"id": 80, "title": "升级版", "is_multi_tone": true, "parent_tone_id": 51, "description": "自然流畅", "badge": "多角色"}
					]
				}
			}`)
		case "/reading/media/streamtts/item/":
			var body struct {
				ItemID int64  `json:"item_id"`
				TaskID string `json:"task_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			reqMu.Lock()
			streamTaskIDs = append(streamTaskIDs, fmt.Sprintf("%d:%s", body.ItemID, body.TaskID))
			reqMu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			if fmt.Sprintf("%d", body.ItemID) == ch2ID {
				fmt.Fprint(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"stream_audio_info": {
							"task_id": "task-ch2",
							"domain": "https://stream.example",
							"is_end": true,
							"predict_audio_duration_ms": 6000,
							"audio_datas": [
								{"part_no": 1, "sentence_index": 1, "duration_ms": 6000, "uri": "/ch2-seg1.mp4", "reader_sentence_part": {"para_index": 0}}
							]
						}
					}
				}`)
				return
			}
			if body.TaskID == "" {
				fmt.Fprintf(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"stream_audio_info": {
							"task_id": "task-ch1",
							"domain": "https://stream.example",
							"is_end": false,
							"req_gap_ms": 15,
							"crypt_status": 1,
							"encryption_key": %q,
							"predict_audio_duration_ms": 15000,
							"audio_datas": [
								{"part_no": 1, "sentence_index": 1, "duration_ms": 4000, "uri": "/ch1-seg1.mp4", "reader_sentence_part": {"para_index": 0}}
							]
						}
					}
				}`, spadeAVector)
				return
			}
			fmt.Fprint(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"stream_audio_info": {
						"task_id": "task-ch1",
						"domain": "https://stream.example",
						"is_end": true,
						"predict_audio_duration_ms": 15000,
						"audio_datas": [
							{"part_no": 1, "sentence_index": 1, "duration_ms": 4000, "uri": "/ch1-seg1-dup.mp4", "reader_sentence_part": {"para_index": 0}},
							{"part_no": 2, "sentence_index": 2, "duration_ms": 5000, "uri": "/ch1-seg2.mp4", "reader_sentence_part": {"para_index": 1}},
							{"part_no": 3, "sentence_index": 3, "duration_ms": 6000, "uri": "/ch1-seg3.mp4", "reader_sentence_part": {"para_index": 2}}
						]
					}
				}
			}`)
		case "/reading/reader/audio/playinfo/":
			reqMu.Lock()
			playInfoCalls++
			reqMu.Unlock()
			itemID := r.URL.Query().Get("item_ids")
			vm, _ := json.Marshal(map[string]any{
				"video_duration": 30.0,
				"url_expire":     1799999999,
				"video_list":     map[string]any{"video_1": map[string]any{"codec_type": "opus"}},
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": []map[string]any{{
					"main_url":    "https://cdn.example/whole-" + itemID + ".mp4",
					"item_id":     itemID,
					"video_model": string(vm),
				}},
			})
		case "/reading/reader/audio/timepoint/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code": 101048, "message": "TTS_NO_AVAILABLE_TIMEPOINT_DATA"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer func() {
		a.fqTTSStop()
		if a.fq != nil && a.fq.tts.engine != nil {
			a.fq.tts.engine.Wait()
		}
	}()
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, nil)

	var playersMu sync.Mutex
	var byURL = map[string][]*stubChapterPlayer{}
	openedCh := make(chan struct{}, 16)
	a.fqTTS.newChapterPlayer = func(_ context.Context, audio tts.ChapterAudio) (tts.ChapterPlayer, error) {
		p := &stubChapterPlayer{audio: audio, dur: audio.Duration}
		playersMu.Lock()
		byURL[audio.StreamURL] = append(byURL[audio.StreamURL], p)
		playersMu.Unlock()
		select {
		case openedCh <- struct{}{}:
		default:
		}
		return p, nil
	}
	waitOpened := func(wantURL string, wantCount int) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			playersMu.Lock()
			got := len(byURL[wantURL])
			playersMu.Unlock()
			if got >= wantCount {
				return
			}
			select {
			case <-openedCh:
			case fn := <-a.posted:
				fn()
				tt.Frame()
			case <-deadline:
				t.Fatalf("timed out waiting for %s open count >= %d (got %d)", wantURL, wantCount, got)
			}
		}
	}

	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = fq.DefaultAudioToneID
	a.fqTTS.fanqieStreamTTS = true

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	if _, err := a.fq.svc.SetAuthCookieString("sessionid=sess-stream-ok; sid_tt=sid-stream-ok"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()

	// Start signed-in streaming TTS from toolbar.
	if err := tt.Click("听书"); err != nil {
		t.Fatalf("click 听书: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.StreamTTS && st.ChapterAudio && !st.Loading && st.ParaIdx == 0
	}, "stream tts playing seg1")
	waitOpened("https://stream.example/ch1-seg2.mp4", 1)
	tt.Frame()

	playersMu.Lock()
	pSeg1 := byURL["https://stream.example/ch1-seg1.mp4"][0]
	playersMu.Unlock()
	if gotHex := hex.EncodeToString(pSeg1.audio.DecryptKey); gotHex != wantKeyHex {
		t.Fatalf("segment DecryptKey = %q, want %q", gotHex, wantKeyHex)
	}
	for _, want := range []string{"第 1 / 3 段", "00:00 / 00:15", "流式", "多角色 · 升级版"} {
		if !tt.HasText(want) {
			t.Fatalf("streaming floating bar missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Ending seg1 moves highlight natively to paragraph 1 (seg2).
	pSeg1.setEnded()
	waitFQ(t, a, tt, func() bool {
		return a.fq.tts.state.Playing && a.fq.tts.state.StreamTTS && a.fq.tts.state.ParaIdx == 1
	}, "native highlight advances to para 1")
	tt.Frame()
	if hi, ok := a.fqTTSHighlightPara(a.fq, &a.fq.reader); !ok || hi != 1 {
		t.Fatalf("highlight para = (%d, %v), want (1, true)", hi, ok)
	}
	if !tt.HasText("第 2 / 3 段") {
		t.Fatalf("expected 第 2 / 3 段 on bar; texts=%q", tt.Texts())
	}

	// 下一段 / 上一段 jump cleanly between segments.
	if err := tt.Click("下一段"); err != nil {
		t.Fatalf("click 下一段: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		playersMu.Lock()
		list := byURL["https://stream.example/ch1-seg3.mp4"]
		var playing bool
		if len(list) > 0 {
			list[len(list)-1].mu.Lock()
			playing = list[len(list)-1].playing
			list[len(list)-1].mu.Unlock()
		}
		playersMu.Unlock()
		return a.fq.tts.state.ParaIdx == 2 && playing
	}, "下一段 jumps to seg3 (para 2)")

	if err := tt.Click("上一段"); err != nil {
		t.Fatalf("click 上一段: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		playersMu.Lock()
		list := byURL["https://stream.example/ch1-seg2.mp4"]
		var playing bool
		if len(list) >= 2 {
			list[len(list)-1].mu.Lock()
			playing = list[len(list)-1].playing
			list[len(list)-1].mu.Unlock()
		}
		playersMu.Unlock()
		return a.fq.tts.state.ParaIdx == 1 && playing
	}, "上一段 jumps back to seg2 (para 1)")

	// Step forward to final segment and finish -> chapter auto-advances to ch2 in streaming mode.
	if err := tt.Click("下一段"); err != nil {
		t.Fatalf("click 下一段 to final seg: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		playersMu.Lock()
		list := byURL["https://stream.example/ch1-seg3.mp4"]
		var playing bool
		if len(list) >= 2 {
			list[len(list)-1].mu.Lock()
			playing = list[len(list)-1].playing
			list[len(list)-1].mu.Unlock()
		}
		playersMu.Unlock()
		return a.fq.tts.state.ParaIdx == 2 && playing
	}, "jumped to final seg3")

	playersMu.Lock()
	finalSeg := byURL["https://stream.example/ch1-seg3.mp4"][len(byURL["https://stream.example/ch1-seg3.mp4"])-1]
	playersMu.Unlock()
	finalSeg.setEnded()

	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return a.fq.reader.itemID == ch2ID && a.fq.reader.chapter != nil &&
			st.Playing && st.StreamTTS && st.ItemID == ch2ID && st.ParaIdx == 0
	}, "auto-advance to chapter 2 streaming TTS")
	tt.Frame()

	reqMu.Lock()
	gotPlayInfoBeforeToggle := playInfoCalls
	gotTasks := append([]string(nil), streamTaskIDs...)
	reqMu.Unlock()
	if gotPlayInfoBeforeToggle != 0 {
		t.Fatalf("playinfo should not be called while streamtts succeeds, got %d", gotPlayInfoBeforeToggle)
	}
	if len(gotTasks) < 3 || gotTasks[0] != ch1ID+":" || gotTasks[1] != ch1ID+":task-ch1" || gotTasks[2] != ch2ID+":" {
		t.Fatalf("unexpected streamtts requests: %v", gotTasks)
	}

	// Open tone popover and toggle streaming OFF -> restarts in whole-chapter playinfo mode.
	if err := tt.Click("切换音色"); err != nil {
		t.Fatalf("click 切换音色: %v", err)
	}
	tt.Frame()
	if !tt.HasText("逐句流式合成（需登录）") {
		t.Fatalf("tone popover missing streaming checkbox; texts=%q", tt.Texts())
	}
	if err := tt.Click("逐句流式合成（需登录）"); err != nil {
		t.Fatalf("click streaming toggle in popover: %v", err)
	}
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.ChapterAudio && !st.StreamTTS && st.ItemID == ch2ID
	}, "switched to whole-chapter playinfo via popover toggle")
	tt.Frame()
	if a.fqTTS.fanqieStreamTTS {
		t.Fatal("expected fanqieStreamTTS=false after popover toggle")
	}
	if err := tt.Click("切换音色"); err != nil {
		t.Fatalf("close tone popover: %v", err)
	}
	tt.Frame()
	if tt.HasText("流式") {
		t.Fatalf("expected 流式 pill hidden after disabling streaming; texts=%q", tt.Texts())
	}
}

func TestFQTTSFanqieStreamTTSFallbackOnSignedOutAndAccountGate(t *testing.T) {
	const (
		bookID = "7143038691944959031"
		ch1ID  = "7173216089122439911"
	)
	ch1Paras := []string{
		"第一段：春江水暖鸭先知。",
		"第二段：竹外桃花三两枝。",
	}

	var streamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "春江录", "东坡", "第一章 春晓", "", "", ch1Paras, map[string]any{"order": 1}))
		case "/service/2/device_register/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
		case "/reading/bookapi/audio/toneinfo/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code":0,"message":"SUCCESS","data":{"tts_tones":[{"id":80,"title":"升级版","is_multi_tone":true,"badge":"多角色"}]}}`)
		case "/reading/media/streamtts/item/":
			streamCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code": 102049, "message": "STREAM_TTS_ACCOUNT_GATE"}`)
		case "/reading/reader/audio/playinfo/":
			vm, _ := json.Marshal(map[string]any{
				"video_duration": 20.0,
				"url_expire":     1799999999,
				"video_list":     map[string]any{"video_1": map[string]any{"codec_type": "opus"}},
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": []map[string]any{{
					"main_url":    "https://cdn.example/fallback-whole.mp4",
					"item_id":     ch1ID,
					"video_model": string(vm),
				}},
			})
		case "/reading/reader/audio/timepoint/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code": 101048, "message": "TTS_NO_AVAILABLE_TIMEPOINT_DATA"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer func() {
		a.fqTTSStop()
		if a.fq != nil && a.fq.tts.engine != nil {
			a.fq.tts.engine.Wait()
		}
	}()
	installStubTTS(a, &stubTTSProvider{id: tts.ProviderSystem}, nil)
	a.fqTTS.newChapterPlayer = func(_ context.Context, audio tts.ChapterAudio) (tts.ChapterPlayer, error) {
		return &stubChapterPlayer{audio: audio, dur: audio.Duration}, nil
	}
	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = fq.DefaultAudioToneID
	a.fqTTS.fanqieStreamTTS = true

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter 1 load")
	tt.Frame()

	// 1) Signed out -> asks /streamtts/ anonymously, is gated, and falls back to whole-chapter playinfo with the auth toast.
	a.toast = ""
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.ChapterAudio && !st.StreamTTS && !st.UsingFallback
	}, "signed-out streamtts fallback to playinfo")
	tt.Frame()
	if !tt.HasText("未登录番茄账号，已切换整章官方朗读") {
		t.Fatalf("expected signed-out fallback toast; texts=%q", tt.Texts())
	}
	if tt.HasText("流式") {
		t.Fatalf("expected 流式 pill hidden after signed-out fallback; texts=%q", tt.Texts())
	}
	if streamCalls.Load() != 1 {
		t.Fatalf("signed-out should ask /streamtts/ once anonymously, calls=%d", streamCalls.Load())
	}

	// 2) Signed in, upstream returns code=102049 -> falls back to whole-chapter playinfo with gate toast.
	a.fqTTSStop()
	if _, err := a.fq.svc.SetAuthCookieString("sessionid=sess-gate; sid_tt=sid-gate"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}
	a.toast = ""
	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.ChapterAudio && !st.StreamTTS && !st.UsingFallback
	}, "account-gate streamtts fallback to playinfo")
	tt.Frame()
	if !tt.HasText("当前账号暂未开放逐句流式合成，已切换整章官方朗读") {
		t.Fatalf("expected account-gate fallback toast; texts=%q", tt.Texts())
	}
	if streamCalls.Load() != 2 {
		t.Fatalf("expected 1 more streamtts request before 102049 fallback, got %d in all", streamCalls.Load())
	}
}

// Fanqie has no whole-chapter audio for 成熟大叔音升级版 in chapters nobody has
// listened to (playinfo answers an empty url) nor for 成熟大叔音 past a book's
// first chapters (code 101019); its app streams those, and so must we, with
// 逐句流式合成 off and signed out.
func TestFQTTSFanqieStreamsChaptersWithoutPrebuiltAudio(t *testing.T) {
	const (
		bookID = "7143038691944959041"
		ch1ID  = "7173216089122440011"
	)
	ch1Paras := []string{"第一段：大漠孤烟直。", "第二段：长河落日圆。"}

	var streamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "塞上曲", "摩诘", "第一章 使至塞上", "", "", ch1Paras, map[string]any{"order": 1}))
		case "/service/2/device_register/":
			fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
		case "/reading/bookapi/audio/toneinfo/":
			fmt.Fprint(w, `{"code":0,"message":"SUCCESS","data":{"tts_tones":[
				{"id":74,"title":"成熟大叔音升级版","parent_tone_id":4,"tone_gender":1},
				{"id":4,"title":"成熟大叔音","parent_tone_id":4,"tone_gender":1}]}}`)
		case "/reading/reader/audio/playinfo/":
			if r.URL.Query().Get("tone_id") == "4" {
				fmt.Fprint(w, `{"code":101019,"message":"NO_THIS_TONE"}`)
				return
			}
			fmt.Fprintf(w, `{"code":0,"message":"SUCCESS","data":[{"main_url":"","item_id":"%s","can_stream_tts":true,"indate":86400}]}`, ch1ID)
		case "/reading/reader/audio/timepoint/":
			fmt.Fprint(w, `{"code": 101048, "message": "TTS_NO_AVAILABLE_TIMEPOINT_DATA"}`)
		case "/reading/media/streamtts/item/":
			streamCalls.Add(1)
			fmt.Fprint(w, `{"code":0,"message":"SUCCESS","data":{"stream_audio_info":{
				"task_id":"task-1","domain":"https://stream.example","is_end":true,
				"audio_datas":[
					{"part_no":1,"sentence_index":0,"duration_ms":4000,"uri":"/s1.mp4","reader_sentence_part":{"para_index":0}},
					{"part_no":2,"sentence_index":1,"duration_ms":4000,"uri":"/s2.mp4","reader_sentence_part":{"para_index":1}}]}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	defer func() {
		a.fqTTSStop()
		if a.fq != nil && a.fq.tts.engine != nil {
			a.fq.tts.engine.Wait()
		}
	}()
	sys := &stubTTSProvider{id: tts.ProviderSystem}
	installStubTTS(a, sys, nil)
	a.fqTTS.newChapterPlayer = func(_ context.Context, audio tts.ChapterAudio) (tts.ChapterPlayer, error) {
		return &stubChapterPlayer{audio: audio, dur: audio.Duration}, nil
	}
	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = 74

	tt.SetSize(1024, 680)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool { return a.fq.reader.chapter != nil }, "chapter load")
	tt.Frame()

	a.fqTTSStartFromReader(0)
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.StreamTTS && !st.UsingFallback && st.ToneID == 74
	}, "升级版 streams the chapter")

	a.fqTTSSelectFanqieTone(a.fq, 4)
	waitFQ(t, a, tt, func() bool {
		st := a.fq.tts.state
		return st.Playing && st.StreamTTS && !st.UsingFallback && st.ToneID == 4
	}, "成熟大叔音 streams the chapter")
	tt.Frame()

	sys.mu.Lock()
	sysCalls := len(sys.calls)
	sys.mu.Unlock()
	if tt.HasText("官方智能朗读失败，已自动降级系统语音") || sysCalls != 0 {
		t.Fatalf("fell back to the system voice: calls=%d texts=%q", sysCalls, tt.Texts())
	}
	if streamCalls.Load() != 2 {
		t.Fatalf("streamtts calls = %d, want one per tone", streamCalls.Load())
	}
}
