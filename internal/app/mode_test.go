package app

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	livepkg "douyin/internal/live"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"douyin/internal/xm"
	"douyin/internal/yt"
)

type fakeHGService struct {
	mu          sync.Mutex
	reconfigs   []hg.Config
	resetCalls  int
	reconfigErr error
	resetErr    error
}

func (f *fakeHGService) Discover(context.Context, string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) Search(context.Context, string, string, hg.SearchFilter) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) Suggest(context.Context, string) ([]string, error) { return nil, nil }
func (f *fakeHGService) HotSearch(context.Context) (hg.HotSearch, error)   { return hg.HotSearch{}, nil }
func (f *fakeHGService) ShortRank(context.Context, string, string, string) (hg.ShortRankPage, error) {
	return hg.ShortRankPage{}, nil
}
func (f *fakeHGService) ShortFilterPanel(context.Context, string) ([]hg.FilterRow, error) {
	return nil, nil
}
func (f *fakeHGService) ShortFilter(context.Context, string, map[string]string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) NewReleases(context.Context, string, string) (hg.NewReleasePage, error) {
	return hg.NewReleasePage{}, nil
}
func (f *fakeHGService) GetSeries(context.Context, string) (hg.Series, error) {
	return hg.Series{}, nil
}
func (f *fakeHGService) ListEpisodes(context.Context, string) ([]hg.Episode, error) {
	return nil, nil
}
func (f *fakeHGService) Seasons(context.Context, string) ([]hg.Season, error) { return nil, nil }
func (f *fakeHGService) GetSeriesBatch(context.Context, []string) ([]hg.Series, error) {
	return nil, nil
}
func (f *fakeHGService) SeriesRecommend(context.Context, string) ([]hg.Series, error) {
	return nil, nil
}
func (f *fakeHGService) Person(context.Context, string) (hg.Person, error) { return hg.Person{}, nil }
func (f *fakeHGService) PersonWorks(context.Context, string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) ResolvePlayback(context.Context, string) (hg.Playback, error) {
	return hg.Playback{}, nil
}
func (f *fakeHGService) ListDanmaku(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
	return hg.DanmakuPage{}, nil
}
func (f *fakeHGService) ListEpisodeComments(context.Context, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListEpisodeReplies(context.Context, string, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListSeriesComments(context.Context, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListSeriesReplies(context.Context, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) Image(context.Context, string) ([]byte, error) { return nil, nil }
func (f *fakeHGService) MediaClient() *http.Client                     { return nil }

func (f *fakeHGService) Reconfigure(cfg hg.Config) error {
	f.mu.Lock()
	f.reconfigs = append(f.reconfigs, cfg)
	err := f.reconfigErr
	f.mu.Unlock()
	return err
}

func (f *fakeHGService) ResetDevice(context.Context) error {
	f.mu.Lock()
	f.resetCalls++
	err := f.resetErr
	f.mu.Unlock()
	return err
}

func TestModeSwitchLazyHGAndDouyinRelease(t *testing.T) {
	t.Parallel()
	feed := stub("推荐", 2)
	ready(t, feed.list[0])
	heldSlot := &slot{v: dy.Video{ID: "held"}}
	ready(t, heldSlot)

	initCalls := 0
	var fake *fakeHGService
	a := withRoots(&app{
		pages:    []*page{feed},
		held:     heldSlot,
		hgDirect: true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			initCalls++
			fake = &fakeHGService{}
			return fake, nil
		},
	})
	a.sync()
	if !feed.list[0].vp.Playing() {
		t.Fatal("expected Douyin slot to be playing before switching mode")
	}

	tt := newTester(a)
	tt.Frame()
	if a.hg != nil || initCalls != 0 {
		t.Fatalf("expected lazy HG init to stay idle in Douyin mode: hg=%v calls=%d", a.hg, initCalls)
	}

	// Open popover via brand switcher and switch to MyHongguo.
	if err := tt.Click("切换模式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.brandMenuOpen || !tt.HasText("免费短剧 · 漫剧 · 榜单") {
		t.Fatalf("brand popover did not open: open=%v texts=%q", a.brandMenuOpen, tt.Texts())
	}
	if err := tt.Click("切换到 MyHongguo"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.mode != modeHongguo || a.brandMenuOpen {
		t.Fatalf("after switch to Hongguo: mode=%v menuOpen=%v", a.mode, a.brandMenuOpen)
	}
	if initCalls != 1 || a.hg == nil || a.hg.svc != fake {
		t.Fatalf("expected HG initialized once: calls=%d hg=%+v", initCalls, a.hg)
	}
	if feed.list[0].vp != nil || a.held != nil {
		t.Fatalf("expected Douyin playback released on leave: vp=%v held=%v", feed.list[0].vp, a.held)
	}

	// Guard: sync and fill in modeHongguo must never play Douyin slots.
	ready(t, feed.list[0])
	feed.list[0].vp.Pause()
	a.sync()
	a.fill()
	if feed.list[0].vp.Playing() {
		t.Fatal("Douyin slot started playing while in Hongguo mode")
	}

	// Switch back to Douyin via Cmd+1 / Ctrl+1 shortcut.
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.mode != modeDouyin {
		t.Fatalf("Cmd+1 did not switch back to Douyin: mode=%v", a.mode)
	}
	if !feed.list[0].vp.Playing() {
		t.Fatal("expected Douyin slot to resume playing on returning to Douyin mode")
	}

	// Switch to Hongguo again via Cmd+2 / Ctrl+2: must reuse existing hgApp.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if a.mode != modeHongguo || initCalls != 1 {
		t.Fatalf("second switch to Hongguo: mode=%v initCalls=%d", a.mode, initCalls)
	}
}

func TestBrandMenuEscapeAndOutsideClick(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1), stub("搜索：猫", 1)}})
	tt := newTester(a)
	tt.Frame()

	a.brandMenuOpen = true
	tt.Frame()
	if !tt.HasText("刷抖音 · 直播 · 精选") {
		t.Fatalf("expected brand menu visible: %q", tt.Texts())
	}

	// First Escape closes brandMenuOpen without popping the child page.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.brandMenuOpen || len(a.pages) != 2 {
		t.Fatalf("first Escape: menuOpen=%v pages=%d", a.brandMenuOpen, len(a.pages))
	}

	// Second Escape pops the child page as usual.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.pages) != 1 {
		t.Fatalf("second Escape did not pop page: pages=%d", len(a.pages))
	}

	// Clicking outside the popover closes it.
	a.brandMenuOpen = true
	tt.Frame()
	tt.ClickAt(900, 500)
	tt.Frame()
	if a.brandMenuOpen {
		t.Fatal("outside click did not dismiss brand popover")
	}
}

func TestSettingsModeAndHGRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")

	// Backward compatibility: legacy settings.json without mode or hgDirect.
	if err := os.WriteFile(file, []byte(`{"autoNext":true,"volume":0.6}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.mode != modeDouyin || !a.hgDirect || !a.autoNext || a.volume != 0.6 {
		t.Fatalf("legacy load mismatch: mode=%v hgDirect=%v autoNext=%v volume=%v", a.mode, a.hgDirect, a.autoNext, a.volume)
	}

	// Mutate mode and Hongguo settings, save, and reload into a fresh app.
	a.mode = modeHongguo
	a.hgDirect = false
	a.hgSignerURL = "https://signer.example/sign"
	a.hgSignerToken = "secret-token"
	flushTestSettings(t, a)

	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"mode": "hongguo"`, `"hgDirect": false`, `"hgSignerURL": "https://signer.example/sign"`, `"hgSignerToken": "secret-token"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("saved JSON missing %s:\n%s", want, text)
		}
	}

	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if next.mode != modeHongguo || next.hgDirect || next.hgSignerURL != "https://signer.example/sign" || next.hgSignerToken != "secret-token" {
		t.Fatalf("round-trip mismatch: mode=%v hgDirect=%v url=%q tok=%q", next.mode, next.hgDirect, next.hgSignerURL, next.hgSignerToken)
	}
}

func TestHongguoShellViewAndAccentIsolation(t *testing.T) {
	origLightAccent := lightPal.accent
	origDarkAccent := darkPal.accent

	a := &app{
		mode:     modeHongguo,
		c:        &dy.Client{},
		hgDirect: true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return &fakeHGService{}, nil
		},
	}
	tt := newTester(a)
	tt.Frame()

	for _, want := range []string{"MyHongguo", "双星", "真人剧", "漫剧", "追剧"} {
		if !tt.HasText(want) {
			t.Fatalf("Hongguo view missing %q: %q", want, tt.Texts())
		}
	}
	// Douyin-only top-right controls must be hidden in MyHongguo mode.
	texts := tt.Texts()
	for _, forbidden := range []string{"登录", "私信", "通知"} {
		if slices.Contains(texts, forbidden) {
			t.Fatalf("Hongguo view unexpectedly rendered Douyin button %q: %q", forbidden, texts)
		}
		if err := tt.Click(forbidden); err == nil {
			t.Fatalf("Hongguo view unexpectedly allowed clicking Douyin button %q", forbidden)
		}
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("expected shared settings button in Hongguo view: %v", err)
	}
	tt.Frame()
	if !a.settingsOpen {
		t.Fatal("settings dialog did not open from Hongguo view")
	}
	if pal.accent != hongguoAccent {
		t.Fatalf("expected Hongguo accent %v, got %v", hongguoAccent, pal.accent)
	}
	if lightPal.accent != origLightAccent || darkPal.accent != origDarkAccent {
		t.Fatal("mode palette mutated package-level lightPal or darkPal")
	}
}

func TestHGSettingsReconfigureAndReset(t *testing.T) {
	t.Parallel()
	fake := &fakeHGService{}
	a := withRoots(&app{
		pages:    []*page{stub("推荐", 1)},
		mode:     modeHongguo,
		hgDirect: true,
		posted:   make(chan func(), 16),
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return fake, nil
		},
	})
	tt := newTester(a)
	tt.Frame()

	// Open settings from Hongguo top-right controls (opens on 各模式专属 → 红果).
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsModes || a.settingsModeGroup != modeGroupHongguo {
		t.Fatalf("settings did not open on 各模式专属/红果: page=%v group=%v texts=%q", a.settingsPage, a.settingsModeGroup, tt.Texts())
	}
	if !tt.HasText("红果绕过系统代理") || !tt.HasText("留空使用内置签名") {
		t.Fatalf("Hongguo network & signer settings missing: %q", tt.Texts())
	}

	// Toggling direct switch immediately calls Reconfigure.
	tvClickScrolled(t, a, tt, "红果直连开关")
	tt.Frame()
	fake.mu.Lock()
	if len(fake.reconfigs) != 1 || fake.reconfigs[0].Direct {
		t.Fatalf("expected Reconfigure(Direct=false), got %+v", fake.reconfigs)
	}
	fake.mu.Unlock()

	// The signer URL/Token changed apply as the settings close.
	a.hgSignerURL = "https://sign.local/v1"
	a.hgSignerToken = "abc"
	if err := tt.Click("关闭设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	fake.mu.Lock()
	if len(fake.reconfigs) != 2 || fake.reconfigs[1].SignerURL != "https://sign.local/v1" || fake.reconfigs[1].SignerToken != "abc" {
		t.Fatalf("expected Reconfigure with signer settings, got %+v", fake.reconfigs)
	}
	fake.mu.Unlock()

	// 重置, the settings opened again, invokes ResetDevice asynchronously and posts toast.
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "重置")
	deadline := time.After(2 * time.Second)
	for a.hgResetBusy {
		select {
		case fn := <-a.posted:
			fn()
		case <-deadline:
			t.Fatal("resetHGDevice did not post completion")
		}
	}
	fake.mu.Lock()
	resets := fake.resetCalls
	fake.mu.Unlock()
	if resets != 1 {
		t.Fatalf("expected 1 ResetDevice call, got %d", resets)
	}
	if a.toast != "已重置红果匿名设备" {
		t.Fatalf("unexpected toast after reset: %q", a.toast)
	}
}

func TestBrandSwitcherPositionUnifiedAcrossModesAndPages(t *testing.T) {
	t.Parallel()
	if got := brandBarLeftFor("windows"); got != 20 {
		t.Fatalf("brandBarLeftFor(windows) = %v, want 20", got)
	}
	if got := brandBarLeftFor("darwin"); got != contentLeft+8 {
		t.Fatalf("brandBarLeftFor(darwin) = %v, want %v", got, contentLeft+8)
	}

	home := &page{title: "引力场", grid: true}
	picks := stub("精选", 2)
	picks.grid = true
	a := &app{
		home:       home,
		picks:      picks,
		orbitPicks: picks,
		feed:       stub("推荐", 1),
		pages:      []*page{home},
		hgDirect:   true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return &fakeHGService{}, nil
		},
	}
	tt := newTester(a)

	measure := func(label string) (float32, float32) {
		tt.Frame()
		box, ok := tt.Find("切换模式")
		if !ok {
			t.Fatalf("%s: brand switcher not found", label)
		}
		if box.X != a.brandMenuLeft() {
			t.Fatalf("%s: brand switcher X=%v != brandMenuLeft=%v", label, box.X, a.brandMenuLeft())
		}
		return box.X, box.Y
	}

	dyOrbitX, dyOrbitY := measure("Douyin 引力场")

	a.root(picks)
	dyPicksX, dyPicksY := measure("Douyin 精选")

	a.switchMode(modeHongguo)
	hgOrbitX, hgOrbitY := measure("Hongguo 引力场")

	a.hgSelectRoot(hgRootDiscover)
	hgDiscX, hgDiscY := measure("Hongguo 发现")

	for _, tc := range []struct {
		name string
		x, y float32
	}{
		{"Douyin 精选", dyPicksX, dyPicksY},
		{"Hongguo 引力场", hgOrbitX, hgOrbitY},
		{"Hongguo 发现", hgDiscX, hgDiscY},
	} {
		if tc.x != dyOrbitX || tc.y != dyOrbitY {
			t.Fatalf("brand switcher jumped on %s: got (%v, %v), want (%v, %v)", tc.name, tc.x, tc.y, dyOrbitX, dyOrbitY)
		}
	}
}

func TestBrandLogoPerMode(t *testing.T) {
	t.Parallel()
	a := &app{}
	cases := []struct {
		mode appMode
		want *ui.Bitmap
	}{
		{modeDouyin, logo},
		{modeHongguo, hongguoLogo},
		{modeTikTok, tiktokLogo},
		{modeBili, biliLogo},
		{modeYouTube, youtubeLogo},
		{modeRenren, renrenLogo},
		{modeTVBox, tvboxLogo},
		{modeFanqie, fanqieLogo},
		{modeLive, liveLogo},
		{modeXimalaya, ximalayaLogo},
		{pluginMode("dongpian"), modeLogo(pluginMode("dongpian"))},
		{pluginMode("weread"), modeLogo(pluginMode("weread"))},
	}
	seen := make(map[*ui.Bitmap]appMode, len(cases))
	for _, tc := range cases {
		a.mode = tc.mode
		got := a.brandLogo()
		if got == nil || got != tc.want {
			t.Fatalf("%s brandLogo = %v, want non-nil %v", tc.mode, got, tc.want)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("%s shares bitmap with %s", tc.mode, prev)
		}
		seen[got] = tc.mode
	}
}

func TestModeLogosTransparentCorners(t *testing.T) {
	t.Parallel()
	assets := []struct {
		name string
		raw  []byte
	}{
		{"logo.png", logoPNG},
		{"hongguo_logo.png", hongguoLogoPNG},
		{"tiktok_logo.png", tiktokLogoPNG},
		{"bili_logo.png", biliLogoPNG},
		{"youtube_logo.png", youtubeLogoPNG},
		{"renren_logo.png", renrenLogoPNG},
		{"tvbox_logo.png", tvboxLogoPNG},
		{"fanqie_logo.png", fanqieLogoPNG},
		{"live_logo.png", liveLogoPNG},
		{"ximalaya_logo.png", ximalayaLogoPNG},
	}
	for _, asset := range assets {
		img, err := png.Decode(bytes.NewReader(asset.raw))
		if err != nil {
			t.Fatalf("decode %s: %v", asset.name, err)
		}
		b := img.Bounds()
		if b.Dx() != 128 || b.Dy() != 128 {
			t.Fatalf("%s size = %dx%d, want 128x128", asset.name, b.Dx(), b.Dy())
		}
		corners := [][2]int{
			{b.Min.X, b.Min.Y},
			{b.Max.X - 1, b.Min.Y},
			{b.Min.X, b.Max.Y - 1},
			{b.Max.X - 1, b.Max.Y - 1},
		}
		for _, pt := range corners {
			_, _, _, alpha := img.At(pt[0], pt[1]).RGBA()
			if alpha != 0 {
				t.Fatalf("%s corner (%d,%d) alpha = %d, want 0 (transparent rounded corner)", asset.name, pt[0], pt[1], alpha)
			}
		}
		for _, pt := range [][2]int{{14, 14}, {114, 14}, {14, 114}, {114, 114}} {
			r, g, b, a := img.At(pt[0], pt[1]).RGBA()
			r8, g8, b8, a8 := r>>8, g>>8, b>>8, a>>8
			if a8 < 240 || r8 < 196 || g8 < 204 || b8 < 216 {
				t.Fatalf("%s cushion pixel (%d,%d) = rgba(%d,%d,%d,%d), want porcelain silver-white squircle base", asset.name, pt[0], pt[1], r8, g8, b8, a8)
			}
		}
	}
}

// allModesApp is an app on 抖音 whose other modes open on stubs.
func allModesApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // tiktok.New reads TikTok/cookies.json under it
	a := withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		posted:         make(chan func(), 256),
		hgDirect:       true,
		newHGService:   func(hg.Config) (hg.Service, error) { return &fakeHGService{}, nil },
		newBiliService: func(bili.Config) bili.Service { return &stubBiliService{} },
		newYTService:   func(yt.Config) yt.Service { return &stubYTService{} },
		newRRService:   func(rr.Config) rr.Service { return &stubRRService{} },
		newTVService:   func(tvbox.Config) tvbox.Service { return &fakeTVService{} },
		newFQService:   newOfflineFQService,
		newXMService:   func(xm.Config) xm.Service { return newFakeXMService() },
	})
	registerFakeDPPlugin(a)
	tt := newTester(a)
	tt.Frame()
	return a, tt
}

// 循环切换模式 (#194) goes round the modes in the brand menu's order, from
// any page, and past the one 分屏 plays beside the main pane.
func TestCycleModeKey(t *testing.T) {
	a, tt := allModesApp(t)
	var got []appMode
	for range len(modeLayout{}.ordered()) {
		tt.Key(0, ui.KeyM)
		tt.Frame()
		got = append(got, a.mode)
	}
	if want := append(modeLayout{}.ordered()[1:], modeDouyin); !slices.Equal(got, want) {
		t.Fatalf("M went %v, want %v", got, want)
	}

	a.split.on, a.split.side = true, modeHongguo
	a.cycleMode()
	if a.mode != modeTikTok {
		t.Fatalf("with 红果 beside, from 抖音 to %v; want TikTok", a.mode)
	}
}

// The modes' order and the ones hidden (#197) load from the settings, a
// damaged list as far as it reads, and go into a backup and out of it.
func TestModeLayoutSettings(t *testing.T) {
	t.Parallel()
	if s := settingsApp(t, `{}`).current(); s.ModeOrder != nil || s.HiddenModes != nil {
		t.Fatalf("a first launch saves order %q hidden %q", s.ModeOrder, s.HiddenModes)
	}
	a := settingsApp(t, `{"modeOrder":["youtube","douyin","bogus","youtube"],
		"hiddenModes":["douyin","hongguo","tiktok","bilibili","youtube","renren","tvbox","fanqie","live","ximalaya","myweread","dongpian"]}`)
	if got, want := a.modes.ordered(), []appMode{modeYouTube, modeDouyin, modeHongguo, modeTikTok, modeBili, modeRenren, modeTVBox, modeFanqie, modeLive, modeXimalaya, pluginMode("dongpian"), pluginMode("weread")}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if got := a.modes.shown(); !slices.Equal(got, []appMode{modeYouTube}) {
		t.Fatalf("with every mode hidden (MyWXRead under its former built-in name) the lists show %v, want the first", got)
	}
	s := a.current()
	if !slices.Equal(s.ModeOrder, []string{"youtube", "douyin", "hongguo", "tiktok", "bilibili", "renren", "tvbox", "fanqie", "live", "ximalaya", "dongpian", "weread"}) ||
		!slices.Equal(s.HiddenModes, []string{"douyin", "hongguo", "tiktok", "bilibili", "renren", "tvbox", "fanqie", "live", "ximalaya", "dongpian", "weread"}) {
		t.Fatalf("saved order %q hidden %q", s.ModeOrder, s.HiddenModes)
	}

	data, err := a.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	to := settingsApp(t, `{"edgeDockOff":true}`)
	if _, err := to.restoreSettings(data); err != nil {
		t.Fatal(err)
	}
	if !to.modes.equal(a.modes) || to.dockOff {
		t.Fatalf("restored order %v shown %v dock off %v", to.modes.ordered(), to.modes.shown(), to.dockOff)
	}

	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	if got := a.modes.ordered(); !slices.Equal(got, modeLayout{}.ordered()) {
		t.Fatalf("YouTube moved down four: %v", got)
	}
	if order, _ := a.modes.names(); order != nil {
		t.Fatalf("back in appMode's order the settings keep %q", order)
	}
}

// The brand menu and 循环切换模式 (#197) list the modes in the order set,
// without the hidden ones.
func TestModeListsFollowLayout(t *testing.T) {
	a, tt := allModesApp(t)
	a.modes.move(modeHongguo, -1)
	for _, m := range []appMode{modeTikTok, modeBili, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive, modeXimalaya, pluginMode("dongpian"), pluginMode("weread")} {
		a.modes.hide(m, true)
	}
	if err := tt.Click("切换模式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	hgItem, okHG := tt.Find("切换到 MyHongguo")
	dyItem, okDY := tt.Find("切换到 MyDouyin")
	if _, bili := tt.Find("切换到 MyBili"); !okHG || !okDY || bili || hgItem.Y >= dyItem.Y {
		t.Fatalf("menu: 红果 %v at %v, 抖音 %v at %v, B站 listed %v", okHG, hgItem.Y, okDY, dyItem.Y, bili)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	var got []appMode
	for range 3 {
		tt.Key(0, ui.KeyM)
		tt.Frame()
		got = append(got, a.mode)
	}
	if want := []appMode{modeHongguo, modeDouyin, modeHongguo}; !slices.Equal(got, want) {
		t.Fatalf("M went %v, want %v", got, want)
	}
}

// 设置 → 模式 (#197) moves a mode up, and keeps the last one shown.
func TestModeSettingsPage(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	for _, m := range []appMode{modeTikTok, modeBili, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive, modeXimalaya, pluginMode("dongpian"), pluginMode("weread")} {
		a.modes.hide(m, true)
	}
	a.openSettings(settingsChannels)
	tt.Frame()
	for _, label := range []string{"MyHongguo 上移", "显示 MyHongguo", "显示 MyDouyin"} {
		tvClickScrolled(t, a, tt, label)
		tt.Frame()
	}
	if got := a.modes.ordered()[0]; got != modeHongguo {
		t.Fatalf("上移 left %v first", got)
	}
	if got := a.modes.shown(); !slices.Equal(got, []appMode{modeDouyin}) {
		t.Fatalf("after hiding 红果 and then 抖音, the last shown, the lists show %v; want 抖音 kept", got)
	}
}

// The brand menu ends with 退出 MyDouyin (#261), under 分屏 or 退出分屏: the
// frameless window has no close button, and it quits as the tray's 退出 does.
func TestBrandMenuQuits(t *testing.T) {
	t.Parallel()
	for _, split := range []bool{false, true} {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
		a.split.on = split
		quits := 0
		a.quit = func() { quits++ }
		tt := newTester(a)
		if err := tt.Click("切换模式"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		above, _ := tt.Find(onOff(split, "退出分屏", "分屏"))
		quit, ok := tt.Find("退出 MyDouyin")
		if !ok || quit.Y <= above.Y {
			t.Fatalf("split %v: 退出 MyDouyin at %+v, under %+v? texts %q", split, quit, above, tt.Texts())
		}
		if err := tt.Click("退出 MyDouyin"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if quits != 1 || a.brandMenuOpen {
			t.Fatalf("split %v: quit %d times, menu open %v", split, quits, a.brandMenuOpen)
		}
	}
}

func TestSingleVisibleModeShowsBrandActionsDirectly(t *testing.T) {
	a, tt := allModesApp(t)
	for _, mode := range a.modes.shown() {
		if mode != modeDouyin {
			a.modes.hide(mode, true)
		}
	}
	a.upd.found = &release{Version: "9.9.9"}
	tt = newTesterSized(a, 960, 760)
	tt.Frame()
	tt.Frame()
	quits := 0
	a.quit = func() { quits++ }
	a.brandMenuOpen = true
	tt.Frame()
	if _, found := tt.Find("切换模式"); found || a.brandMenuOpen {
		t.Fatalf("single mode still shows the switcher: open=%v texts=%q", a.brandMenuOpen, tt.Texts())
	}
	split, hasSplit := tt.Find("分屏")
	window, hasWindow := tt.Find("副屏独立窗口")
	quit, hasQuit := tt.Find("退出 MyDouyin")
	if !hasSplit || !hasWindow || !hasQuit || split.Y != window.Y || window.Y != quit.Y || split.X >= window.X || window.X >= quit.X {
		t.Fatalf("expected three inline actions in order, got split=%+v window=%+v quit=%+v", split, window, quit)
	}
	assertSingleModeSearchFits(t, tt, quit)
	if err := tt.Click("退出 MyDouyin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if quits != 0 || !tt.HasText("确定退出 MyDouyin？") {
		t.Fatalf("expected confirmation before quitting, got %d quits and texts %q", quits, tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if quits != 0 || a.quitConfirmOpen {
		t.Fatalf("cancel: quit %d times, confirmation open %v", quits, a.quitConfirmOpen)
	}
	if err := tt.Click("退出 MyDouyin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("退出"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if quits != 1 || a.quitConfirmOpen {
		t.Fatalf("confirm: quit %d times, confirmation open %v", quits, a.quitConfirmOpen)
	}

	a.modes.hide(modeTikTok, false)
	tt.Frame()
	if _, found := tt.Find("切换模式"); !found {
		t.Fatalf("switcher missing with two visible modes in the same group: %q", tt.Texts())
	}
	if _, found := tt.Find("退出 MyDouyin"); found {
		t.Fatalf("quit action shown outside the multi-mode menu: %q", tt.Texts())
	}
}

func assertSingleModeSearchFits(t *testing.T, tt *ui.Tester, lastAction ui.Rect) {
	t.Helper()
	search, hasSearch := tt.Access("搜索")
	searchButton, hasSearchButton := tt.Find("搜索按钮")
	pill, hasPill := tt.Find("有新版本 v9.9.9")
	if !hasSearch || !hasSearchButton || !hasPill || search.Bounds.W < 120 ||
		lastAction.X+lastAction.W > search.Bounds.X || searchButton.X+searchButton.W > pill.X {
		t.Fatalf("single-mode top bar: action=%+v search=%+v search button=%+v update=%+v texts=%q", lastAction, search.Bounds, searchButton, pill, tt.Texts())
	}
}

func TestSingleVisibleModeKeepsSplitExitInFirstActionSlot(t *testing.T) {
	a, tt := allModesApp(t)
	for _, mode := range a.modes.shown() {
		if mode != modeDouyin {
			a.modes.hide(mode, true)
		}
	}
	tt = newTesterSized(a, 960, 760)
	tt.Frame()
	tt.Frame()
	split, ok := tt.Find("分屏")
	if !ok {
		t.Fatalf("split action missing: %q", tt.Texts())
	}

	a.split.on = true
	tt.Frame()
	exit, hasExit := tt.Find("退出分屏")
	window, hasWindow := tt.Find("弹出独立窗口")
	if !hasExit || !hasWindow || exit.X != split.X || exit.X >= window.X {
		t.Fatalf("split exit should take the original split slot, got exit=%+v window=%+v texts=%q", exit, window, tt.Texts())
	}

	a.split.detached = true
	a.upd.found = &release{Version: "9.9.9"}
	tt.Frame()
	tt.Frame()
	closeWindow, hasClose := tt.Find("关闭副窗")
	dock, hasDock := tt.Find("收回分屏")
	badge, hasBadge := tt.Find("副屏窗口")
	if !hasClose || !hasDock || !hasBadge || closeWindow.X != split.X || closeWindow.X >= dock.X || dock.X >= badge.X {
		t.Fatalf("detached actions: close=%+v dock=%+v badge=%+v texts=%q", closeWindow, dock, badge, tt.Texts())
	}
	assertSingleModeSearchFits(t, tt, badge)
}

func TestModeGroupsBrandMenuTabsAndMemory(t *testing.T) {
	a, tt := allModesApp(t)

	// Default layout produces 6 groups with ⌘1..⌘6 (Ctrl+1..Ctrl+6).
	groups := a.visibleModeGroups()
	if len(groups) != 6 {
		t.Fatalf("visibleModeGroups() len = %d, want 6: %+v", len(groups), groups)
	}
	wantSuffix := map[appMode]string{
		modeDouyin: "1", modeTikTok: "1",
		modeHongguo: "2",
		modeBili:    "3", modeYouTube: "3",
		modeRenren: "4", modeTVBox: "4", pluginMode("dongpian"): "4",
		modeLive:   "5",
		modeFanqie: "6", modeXimalaya: "6", pluginMode("weread"): "6",
	}
	for m, suf := range wantSuffix {
		if got := a.modeKeyName(m); !strings.HasSuffix(got, suf) {
			t.Fatalf("modeKeyName(%v) = %q, want suffix %q", m, got, suf)
		}
	}

	// Open brandMenu and verify 6 grouped entries + zero vertical jump on hover.
	if err := tt.Click("切换模式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"短视频", "MyHongguo", "视频社区", "影视剧集", "MyLive", "阅读听书"} {
		if !tt.HasText(want) {
			t.Fatalf("brandMenu missing group %q: %q", want, tt.Texts())
		}
	}
	hgBefore, ok := tt.Find("切换到 MyHongguo")
	if !ok {
		t.Fatalf("MyHongguo row missing: %q", tt.Texts())
	}
	dyRow, ok := tt.Find("切换到 MyDouyin")
	if !ok {
		t.Fatalf("MyDouyin row missing: %q", tt.Texts())
	}
	tt.Move(dyRow.X+dyRow.W/2, dyRow.Y+dyRow.H/2)
	tt.Frame()
	hgAfter, _ := tt.Find("切换到 MyHongguo")
	if hgAfter.Y != hgBefore.Y {
		t.Fatalf("hovering Short Video row shifted MyHongguo Y from %v to %v", hgBefore.Y, hgAfter.Y)
	}
	if !tt.HasText("抖音") || !tt.HasText("TikTok") {
		t.Fatalf("hovering Short Video row did not reveal inline segmented tabs: %q", tt.Texts())
	}
	if err := tt.Click("切换到 MyTikTok"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeTikTok || a.brandMenuOpen {
		t.Fatalf("clicking TikTok inline tab: mode=%v menuOpen=%v", a.mode, a.brandMenuOpen)
	}

	// Switch away to Hongguo; Cmd+1 and clicking the Short Video group must both remember TikTok.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if a.mode != modeHongguo {
		t.Fatalf("Cmd+2 mode=%v, want modeHongguo", a.mode)
	}
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.mode != modeTikTok {
		t.Fatalf("Cmd+1 did not remember TikTok: mode=%v", a.mode)
	}

	// Switch back to Hongguo, open brandMenu, and click primary of Short Video (now TikTok).
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	a.brandMenuOpen = true
	tt.Frame()
	if err := tt.Click("切换到 MyTikTok"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeTikTok {
		t.Fatalf("clicking remembered Short Video group: mode=%v, want modeTikTok", a.mode)
	}

	// Inline segmented tab switching for Bili <-> YouTube.
	a.brandMenuOpen = true
	tt.Frame()
	biliRow, ok := tt.Find("切换到 MyBili")
	if !ok {
		t.Fatalf("MyBili row missing: %q", tt.Texts())
	}
	tt.Move(biliRow.X+biliRow.W/2, biliRow.Y+biliRow.H/2)
	tt.Frame()
	if !tt.HasText("B站") || !tt.HasText("YouTube") {
		t.Fatalf("hovering Video row did not reveal B站/YouTube tabs: %q", tt.Texts())
	}
	if err := tt.Click("切换到 MyYouTube"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeYouTube {
		t.Fatalf("clicking YouTube inline tab: mode=%v", a.mode)
	}
	a.brandMenuOpen = true
	tt.Frame()
	ytRow, ok := tt.Find("切换到 MyYouTube")
	if !ok {
		t.Fatalf("MyYouTube row missing: %q", tt.Texts())
	}
	tt.Move(ytRow.X+ytRow.W/2, ytRow.Y+ytRow.H/2)
	tt.Frame()
	if err := tt.Click("切换到 MyBili"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeBili {
		t.Fatalf("clicking Bili inline tab: mode=%v", a.mode)
	}
}

func TestModeGroupShortcutRepeatTogglesSiblings(t *testing.T) {
	a, tt := allModesApp(t)

	steps := []struct {
		key  ui.Key
		want appMode
	}{
		{ui.Key1, modeTikTok},             // already in Douyin -> flip to TikTok
		{ui.Key1, modeDouyin},             // flip back to Douyin
		{ui.Key3, modeBili},               // enter Video group primary (Bili)
		{ui.Key3, modeYouTube},            // flip to YouTube
		{ui.Key3, modeBili},               // flip back to Bili
		{ui.Key4, modeRenren},             // enter VOD primary (Renren)
		{ui.Key4, modeTVBox},              // flip to MyTV
		{ui.Key4, pluginMode("dongpian")}, // flip to MyDongpian
		{ui.Key4, modeRenren},             // cycle back to Renren
		{ui.Key5, modeLive},               // enter Live (single-mode)
		{ui.Key5, modeLive},               // repeat stays on Live
		{ui.Key6, modeFanqie},             // enter Read primary (Fanqie)
		{ui.Key6, modeXimalaya},           // flip to Ximalaya
		{ui.Key6, pluginMode("weread")},   // flip to MyWXRead (the weread plugin)
	}
	for i, step := range steps {
		tt.Key(ui.Cmd, step.key)
		tt.Frame()
		if a.mode != step.want {
			t.Fatalf("step %d (Cmd+%v): mode=%v, want %v", i, step.key, a.mode, step.want)
		}
	}
}

func TestBrandSwitcherHoverSiblingQuickTabAndAlignment(t *testing.T) {
	a, tt := allModesApp(t)

	btn, ok := tt.Find("切换模式")
	if !ok {
		t.Fatalf("brand switcher missing: %q", tt.Texts())
	}
	if btn.X != a.brandMenuLeft() {
		t.Fatalf("unhovered brand switcher X=%v != brandMenuLeft=%v", btn.X, a.brandMenuLeft())
	}
	if _, found := tt.Find("切换到 MyTikTok"); found {
		t.Fatal("sibling quick-tab shown before hovering brand switcher")
	}

	// Hover brand switcher: sibling pill appears to its right without shifting X or Y.
	tt.Move(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Frame()
	btnHover, _ := tt.Find("切换模式")
	if btnHover.X != a.brandMenuLeft() || btnHover.Y != btn.Y {
		t.Fatalf("hovered brand switcher moved to (%v,%v), want (%v,%v)", btnHover.X, btnHover.Y, a.brandMenuLeft(), btn.Y)
	}
	sibBtn, ok := tt.Find("切换到 MyTikTok")
	if !ok || sibBtn.X < btnHover.X+btnHover.W {
		t.Fatalf("sibling quick-tab missing or misplaced: sib=%+v ok=%v brand=%+v", sibBtn, ok, btnHover)
	}

	// Moving right onto sibling pill keeps it open and clicking switches directly.
	tt.Move(sibBtn.X+sibBtn.W/2, sibBtn.Y+sibBtn.H/2)
	tt.Frame()
	if err := tt.Click("切换到 MyTikTok"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeTikTok {
		t.Fatalf("clicking brand sibling quick-tab: mode=%v, want modeTikTok", a.mode)
	}

	// Single-mode group (Hongguo) shows no sibling pill on hover.
	a.switchMode(modeHongguo)
	tt.Frame()
	hgBtn, _ := tt.Find("切换模式")
	tt.Move(hgBtn.X+hgBtn.W/2, hgBtn.Y+hgBtn.H/2)
	tt.Frame()
	if _, found := tt.Find("切换到 MyDouyin"); found {
		t.Fatal("single-mode Hongguo unexpectedly showed sibling quick-tab")
	}
}

func TestEdgeDockGroupedTilesAndHoverFlyoutTab(t *testing.T) {
	a, tt := allModesApp(t)
	ready(t, a.pages[0].list[0])
	tt.Frame()

	// Dwell at left edge to open the 6-tile grouped dock.
	tt.Move(2, 380)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	for _, want := range []string{"短视频", "红果", "长视频", "影视", "聚合直播", "读听"} {
		if !tt.HasText(want) {
			t.Fatalf("edgeDock missing grouped tile %q: %q", want, tt.Texts())
		}
	}
	if _, found := tt.Find("切换到 MyYouTube"); found {
		t.Fatal("MyYouTube flyout tab shown before hovering Video tile")
	}

	// Hover the Video tile to open its right flyout pill.
	biliTile, ok := tt.Find("切换到 MyBili")
	if !ok {
		t.Fatalf("Video dock tile missing: %q", tt.Texts())
	}
	tt.Move(biliTile.X+biliTile.W/2, biliTile.Y+biliTile.H/2)
	tt.Frame()
	ytTab, ok := tt.Find("切换到 MyYouTube")
	if !ok || ytTab.X <= biliTile.X+biliTile.W {
		t.Fatalf("flyout tab for MyYouTube missing or not right of tile: tab=%+v ok=%v tile=%+v", ytTab, ok, biliTile)
	}

	// Moving right onto the flyout pill (past base dockReach=96) keeps the dock open past dockLinger.
	tt.Move(ytTab.X+ytTab.W/2, ytTab.Y+ytTab.H/2)
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !a.edge.open {
		t.Fatal("edgeDock closed while pointer rested on sibling flyout pill")
	}
	if err := tt.Click("切换到 MyYouTube"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeYouTube || a.edge.open {
		t.Fatalf("clicking flyout tab: mode=%v dockOpen=%v", a.mode, a.edge.open)
	}

	// Switch back to Douyin with a playing slot and verify the 3-tab VOD flyout
	// (人人 · MyTV · 懂片帝) stays open when hovering all the way onto the 3rd tab.
	a.switchMode(modeDouyin)
	ready(t, a.pages[0].list[0])
	tt.Frame()
	tt.Move(2, 380)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	rrTile, ok := tt.Find("切换到 MyRenren")
	if !ok {
		t.Fatalf("VOD dock tile missing: %q", tt.Texts())
	}
	tt.Move(rrTile.X+rrTile.W/2, rrTile.Y+rrTile.H/2)
	tt.Frame()
	dpTab, ok := tt.Find("切换到 MyDongpian")
	if !ok || dpTab.X <= rrTile.X+rrTile.W {
		t.Fatalf("3rd VOD flyout tab for MyDongpian missing: tab=%+v ok=%v tile=%+v", dpTab, ok, rrTile)
	}
	tt.Move(dpTab.X+dpTab.W/2, dpTab.Y+dpTab.H/2)
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !a.edge.open {
		t.Fatalf("edgeDock closed while hovering 3rd VOD flyout tab at X=%v", dpTab.X+dpTab.W/2)
	}
	if err := tt.Click("切换到 MyDongpian"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != pluginMode("dongpian") || a.edge.open {
		t.Fatalf("clicking 3rd VOD flyout tab: mode=%v dockOpen=%v", a.mode, a.edge.open)
	}
}

func TestHideSiblingDegradesGroupToSingleMode(t *testing.T) {
	a, tt := allModesApp(t)
	ready(t, a.pages[0].list[0])
	a.modes.hide(modeTikTok, true)
	tt.Frame()

	groups := a.visibleModeGroups()
	if len(groups) != 6 || !slices.Equal(groups[0].modes, []appMode{modeDouyin}) {
		t.Fatalf("groups after hiding TikTok: %+v", groups)
	}

	// Repeating Cmd+1 stays on Douyin when TikTok is hidden.
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.mode != modeDouyin {
		t.Fatalf("Cmd+1 with TikTok hidden switched to %v, want modeDouyin", a.mode)
	}

	// Hovering brand switcher reveals no sibling pill.
	btn, _ := tt.Find("切换模式")
	tt.Move(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Frame()
	if _, found := tt.Find("切换到 MyTikTok"); found {
		t.Fatal("hidden TikTok appeared as brandSwitcher sibling pill")
	}

	// brandMenu renders Douyin as a single-mode row (no TikTok button, no multi-mode tag).
	a.brandMenuOpen = true
	tt.Frame()
	if _, found := tt.Find("切换到 MyTikTok"); found {
		t.Fatal("hidden TikTok appeared in brandMenu")
	}
	if tt.HasText("短视频") {
		t.Fatalf("degraded single-mode Douyin still showed multi-mode tag 短视频: %q", tt.Texts())
	}
	a.brandMenuOpen = false

	// edgeDock degrades Short Video tile to single-mode 抖音 with no flyout on hover.
	tt.Move(2, 380)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("抖音") || tt.HasText("短视频") {
		t.Fatalf("edgeDock did not degrade Short Video tile to 抖音: %q", tt.Texts())
	}
	dyTile, _ := tt.Find("切换到 MyDouyin")
	tt.Move(dyTile.X+dyTile.W/2, dyTile.Y+dyTile.H/2)
	tt.Frame()
	if _, found := tt.Find("切换到 MyTikTok"); found {
		t.Fatal("hidden TikTok appeared in edgeDock flyout")
	}
}

func TestSideModeSwitcherGroupsSideableModes(t *testing.T) {
	a, tt := allModesApp(t)
	a.splitOpen()
	a.split.menu = sideMenuMode
	tt.Frame()

	biliBox, okBili := tt.Find("副栏看 MyBili")
	ytBox, okYT := tt.Find("副栏看 MyYouTube")
	rrBox, okRR := tt.Find("副栏看 MyRenren")
	tvBox, okTV := tt.Find("副栏看 MyTV")
	dpBox, okDP := tt.Find("副栏看 MyDongpian")
	if !okBili || !okYT || !okRR || !okTV || !okDP {
		t.Fatalf("side mode menu missing grouped modes: bili=%v yt=%v rr=%v tv=%v dp=%v texts=%q", okBili, okYT, okRR, okTV, okDP, tt.Texts())
	}
	if biliBox.Y != ytBox.Y || ytBox.X <= biliBox.X {
		t.Fatalf("expected [B站 | YouTube] side-by-side on one row: bili=%+v yt=%+v", biliBox, ytBox)
	}
	if rrBox.Y != tvBox.Y || tvBox.Y != dpBox.Y || tvBox.X <= rrBox.X || dpBox.X <= tvBox.X {
		t.Fatalf("expected [人人 | MyTV | 懂片帝] side-by-side on one row: rr=%+v tv=%+v dp=%+v", rrBox, tvBox, dpBox)
	}
}

func TestMultiPluginVODGroupCyclingBrandMenuAndHideByStringID(t *testing.T) {
	a, tt := allModesApp(t)
	registerFakeNovaPlugin(a)
	dpMode := pluginMode("dongpian")
	novaMode := pluginMode("novavod")

	// Both dongpian and novavod appear in visibleModeGroups() under VOD.
	vodGroup, ok := a.visibleModeGroupOf(novaMode)
	if !ok || !slices.Equal(vodGroup.modes, []appMode{modeRenren, modeTVBox, dpMode, novaMode}) {
		t.Fatalf("VOD group modes = %+v, want [renren tvbox dongpian novavod]", vodGroup.modes)
	}

	// Cmd+4 cycles Renren -> MyTV -> MyDongpian -> MyNova -> Renren.
	for i, want := range []appMode{modeRenren, modeTVBox, dpMode, novaMode, modeRenren} {
		tt.Key(ui.Cmd, ui.Key4)
		tt.Frame()
		if a.mode != want {
			t.Fatalf("Cmd+4 step %d: mode=%v, want %v", i, a.mode, want)
		}
	}

	// Hiding "novavod" by string ID removes it from visibleModeGroups() while keeping dongpian.
	a.modes.hide(novaMode, true)
	_, hiddenNames := a.modes.names()
	if !slices.Contains(hiddenNames, "novavod") {
		t.Fatalf("hiddenNames = %v, want novavod", hiddenNames)
	}
	vodAfter, ok := a.visibleModeGroupOf(dpMode)
	if !ok || !slices.Equal(vodAfter.modes, []appMode{modeRenren, modeTVBox, dpMode}) {
		t.Fatalf("VOD group after hiding novavod = %+v", vodAfter.modes)
	}
}

// #538, #728: both root and search pages offer the edge dock.
func TestEdgeDockAcrossModes(t *testing.T) {
	a, tt := allModesApp(t)
	a.picks.grid = true

	dwell := func(x, y float32, d time.Duration) {
		tt.Move(x, y)
		tt.Frame()
		tt.Advance(d)
		tt.Frame()
	}
	resetPointer := func() {
		dwell(600, 380, 500*time.Millisecond)
	}

	cases := []struct {
		name       string
		mode       appMode
		enterRoot  func()
		openSearch func()
	}{
		{
			name:       "douyin",
			mode:       modeDouyin,
			enterRoot:  func() { a.root(a.picks) },
			openSearch: func() { a.open(&page{title: "搜索：猫", query: "猫", grid: true, done: true}) },
		},
		{
			name: "tiktok",
			mode: modeTikTok,
			enterRoot: func() {
				a.ttFollow = &page{title: "关注", grid: true, done: true}
				a.root(a.ttFollow)
			},
			openSearch: func() { a.open(&page{title: "搜索：cat", query: "cat", grid: true, done: true}) },
		},
		{
			name:       "hongguo",
			mode:       modeHongguo,
			enterRoot:  func() { a.hgSelectRoot(hgRootDiscover) },
			openSearch: func() { a.hgSearch("测试") },
		},
		{
			name:       "bili",
			mode:       modeBili,
			enterRoot:  func() { a.biliSelectRoot(biliRootHome) },
			openSearch: func() { a.biliSearch("测试") },
		},
		{
			name:       "youtube",
			mode:       modeYouTube,
			enterRoot:  func() { a.ytSelectRoot(ytRootHome) },
			openSearch: func() { a.ytSearch("test") },
		},
		{
			name:       "renren",
			mode:       modeRenren,
			enterRoot:  func() { a.rrSelectRoot(rrRootHome) },
			openSearch: func() { a.rrSearch("测试") },
		},
		{
			name:       "mytv",
			mode:       modeTVBox,
			enterRoot:  func() { a.tvSelectRoot(tvRootDiscover) },
			openSearch: func() { a.tvSearch("测试") },
		},
		{
			name:       "fanqie",
			mode:       modeFanqie,
			enterRoot:  func() { a.fqSelectRoot(fqRootShelf) },
			openSearch: func() { a.fqSearch("测试") },
		},
		{
			name:       "ximalaya",
			mode:       modeXimalaya,
			enterRoot:  func() { a.xmSelectRoot(xmRootRecommend) },
			openSearch: func() { a.xmSearch("测试") },
		},
		{
			name:       "plugin",
			mode:       pluginMode("dongpian"),
			enterRoot:  func() { a.pluginSelectRootFor(a.activePlugin(), pluginRootHome) },
			openSearch: func() { a.pluginSearchFor(a.activePlugin(), "测试") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.switchMode(tc.mode)
			tc.enterRoot()
			resetPointer()
			tt.Frame()

			if a.showsPlayer() {
				t.Fatalf("%s root unexpectedly reported showsPlayer=true", tc.name)
			}
			if _, ok := tt.Find("切换模式"); !ok {
				t.Fatalf("%s root missing brandSwitcher: %q", tc.name, tt.Texts())
			}
			dwell(32, 380, 200*time.Millisecond)
			if a.edge.open {
				t.Fatal("hovering the sidebar opened the mode dock")
			}
			dwell(2, 380, 200*time.Millisecond)
			if _, ok := tt.Find("切换到 MyHongguo"); !ok {
				t.Fatal("root page did not show the mode dock on left-edge dwell")
			}
			resetPointer()
			if err := tt.Click("切换模式"); err != nil {
				t.Fatal(err)
			}
			dwell(2, 380, 200*time.Millisecond)
			if !a.brandMenuOpen || a.edge.open {
				t.Fatal("the brand menu should keep exclusive control of the edge")
			}
			a.brandMenuOpen = false
			resetPointer()

			tc.openSearch()
			tt.Frame()
			if a.showsPlayer() {
				t.Fatalf("%s search unexpectedly reported showsPlayer=true", tc.name)
			}
			if _, ok := tt.Find("切换模式"); ok {
				t.Fatalf("%s search page still rendered brandSwitcher", tc.name)
			}
			dwell(2, 380, 200*time.Millisecond)
			if !a.edge.open {
				t.Fatalf("%s search page did not open edgeDock on left-edge dwell", tc.name)
			}
			if _, ok := tt.Find("切换到 MyHongguo"); !ok {
				t.Fatalf("%s search edgeDock missing mode tile: %q", tc.name, tt.Texts())
			}
			resetPointer()
			if a.edge.open {
				t.Fatalf("%s search edgeDock stayed open after pointer moved away", tc.name)
			}
		})
	}

	t.Run("live search keeps brandSwitcher and fullscreen offers edgeDock", func(t *testing.T) {
		a.switchMode(modeLive)
		resetPointer()
		l := a.ensureLive()
		l.discoverOpen = true
		l.discoverKeyword = "测试"
		tt.Frame()
		if _, ok := tt.Find("切换模式"); !ok {
			t.Fatalf("live sidebar search missing brandSwitcher: %q", tt.Texts())
		}
		dwell(2, 380, 200*time.Millisecond)
		if !a.edge.open {
			t.Fatal("idle live page did not open edgeDock")
		}
		resetPointer()

		l.cells[0].platform = livepkg.PlatformDouyu
		l.cells[0].roomID = "288016"
		a.setFullScreen(true)
		tt.Frame()
		if _, ok := tt.Find("切换模式"); ok {
			t.Fatal("live fullscreen unexpectedly showed brandSwitcher")
		}
		dwell(2, 380, 200*time.Millisecond)
		if !a.edge.open {
			t.Fatal("live fullscreen did not open edgeDock on left-edge dwell")
		}
		resetPointer()
		l.cells[0].platform = ""
		l.cells[0].roomID = ""
		a.setFullScreen(false)
	})

	t.Run("douyin mine sub-page without brandSwitcher offers edgeDock", func(t *testing.T) {
		a.switchMode(modeDouyin)
		a.mine = map[string]*page{"喜欢": {title: "喜欢", grid: true, done: true}}
		a.root(a.picks)
		a.showMine("喜欢")
		resetPointer()
		tt.Frame()
		if _, ok := tt.Find("切换模式"); ok {
			t.Fatal("douyin mine opened from another page unexpectedly showed brandSwitcher")
		}
		dwell(2, 380, 200*time.Millisecond)
		if !a.edge.open {
			t.Fatal("douyin mine without brandSwitcher did not open edgeDock")
		}
		resetPointer()
	})

	t.Run("search edgeDock switches modes and respects dockOff modals brandMenu", func(t *testing.T) {
		a.switchMode(modeFanqie)
		a.fqSearch("三体")
		resetPointer()
		tt.Frame()

		for name, toggle := range map[string]func(bool){
			"dockOff":       func(on bool) { a.dockOff = on },
			"settingsModal": func(on bool) { a.settingsOpen = on },
			"brandMenu":     func(on bool) { a.brandMenuOpen = on },
		} {
			toggle(true)
			dwell(2, 380, 250*time.Millisecond)
			open := a.edge.open
			toggle(false)
			resetPointer()
			if open {
				t.Fatalf("search edgeDock opened while %s was active", name)
			}
		}

		// Fanqie reader offers edgeDock unless the left TOC drawer is open over the edge.
		a.fq.stack = append(a.fq.stack, &fqPage{kind: fqPageReader, title: "阅读"})
		tt.Frame()
		dwell(2, 380, 200*time.Millisecond)
		if !a.edge.open {
			t.Fatal("fanqie reader did not open edgeDock")
		}
		a.fq.reader.tocOpen = true
		tt.Frame()
		if a.edge.open {
			t.Fatal("fanqie reader TOC drawer did not dismiss edgeDock")
		}
		a.fq.reader.tocOpen = false
		a.fqPop()
		resetPointer()

		// Clicking a tile in search-page edgeDock switches mode and closes the dock.
		dwell(2, 380, 200*time.Millisecond)
		if err := tt.Click("切换到 MyHongguo"); err != nil {
			t.Fatalf("click mode from search edgeDock: %v", err)
		}
		tt.Frame()
		if a.mode != modeHongguo || a.edge.open {
			t.Fatalf("after clicking mode from search edgeDock: mode=%v open=%v", a.mode, a.edge.open)
		}
	})
}
