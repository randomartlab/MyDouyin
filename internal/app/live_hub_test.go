package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/companion"
	"douyin/internal/dy"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/live/livehub"
	"douyin/internal/media"
)

type fakeLiveVideoPlayer struct {
	mu      sync.Mutex
	url     string
	playing bool
	closed  bool
	muted   bool
	volume  float64
	err     error
}

func (p *fakeLiveVideoPlayer) Play() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.playing = true
	}
}

func (p *fakeLiveVideoPlayer) Pause() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playing = false
}

func (p *fakeLiveVideoPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing && !p.closed && p.err == nil
}

func (p *fakeLiveVideoPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.playing = false
}

func (p *fakeLiveVideoPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakeLiveVideoPlayer) Size() (int, int)        { return 1920, 1080 }
func (p *fakeLiveVideoPlayer) Position() time.Duration { return 12 * time.Second }
func (p *fakeLiveVideoPlayer) Duration() time.Duration { return 0 }
func (p *fakeLiveVideoPlayer) Seeking() bool           { return false }
func (p *fakeLiveVideoPlayer) Seek(time.Duration)      {}
func (p *fakeLiveVideoPlayer) SetSpeed(float64)        {}

func (p *fakeLiveVideoPlayer) SetVolume(v float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.volume = v
}

func (p *fakeLiveVideoPlayer) SetMuted(m bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.muted = m
}

func (p *fakeLiveVideoPlayer) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *fakeLiveVideoPlayer) isMuted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.muted || p.volume == 0
}

func (p *fakeLiveVideoPlayer) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

type stubLiveBackend struct {
	mu            sync.Mutex
	statuses      map[string]livepkg.RoomStatus
	plans         map[string]livepkg.StreamPlan
	resolveCalls  map[string]int
	lastRequest   livepkg.StreamRequest
	dmFeeds       map[string][]livepkg.DanmakuMsg
	dmActive      map[string]int
	canSend       map[livepkg.Platform]bool
	sendErr       error // what the platform answers a send with
	sentDanmaku   []string
	searchResults []livepkg.SearchRoom
	searchErr     error
	follows       []livepkg.AccountFollows
	followsFn     func(context.Context) []livepkg.AccountFollows
}

func (s *stubLiveBackend) AccountFollows(ctx context.Context) []livepkg.AccountFollows {
	s.mu.Lock()
	fn, follows := s.followsFn, slices.Clone(s.follows)
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return follows
}

func newStubLiveBackend() *stubLiveBackend {
	return &stubLiveBackend{
		statuses:     map[string]livepkg.RoomStatus{},
		plans:        map[string]livepkg.StreamPlan{},
		resolveCalls: map[string]int{},
		dmFeeds:      map[string][]livepkg.DanmakuMsg{},
		dmActive:     map[string]int{},
		canSend:      map[livepkg.Platform]bool{},
	}
}

func (s *stubLiveBackend) key(p livepkg.Platform, roomID string) string {
	return string(p) + ":" + strings.TrimSpace(roomID)
}

func (s *stubLiveBackend) ResolveInput(_ context.Context, raw string, fallback livepkg.Platform) (livepkg.ParsedInput, error) {
	parsed := livepkg.ParseInput(raw, fallback)
	if parsed.OK {
		return parsed, nil
	}
	return parsed, errors.New(firstNonEmptyStr(parsed.Reason, "invalid input"))
}

func (s *stubLiveBackend) CheckStatus(_ context.Context, platform livepkg.Platform, roomID string) (livepkg.RoomStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.statuses[s.key(platform, roomID)]; ok {
		return st, nil
	}
	return livepkg.RoomStatus{
		Platform:  platform,
		RoomID:    roomID,
		Anchor:    livePlatformLabel(platform) + "主播" + roomID,
		Title:     "精彩直播 " + roomID,
		State:     livepkg.StateLive,
		CheckedAt: time.Now(),
	}, nil
}

func (s *stubLiveBackend) CheckStatuses(ctx context.Context, channels []livepkg.Channel) map[string]livepkg.RoomStatus {
	out := make(map[string]livepkg.RoomStatus, len(channels))
	for _, ch := range channels {
		st, _ := s.CheckStatus(ctx, ch.Platform, ch.RoomID)
		k := ch.ID
		if k == "" {
			k = s.key(ch.Platform, ch.RoomID)
		}
		out[k] = st
	}
	return out
}

func (s *stubLiveBackend) ResolveStream(_ context.Context, req livepkg.StreamRequest) (livepkg.StreamPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(req.Platform, req.RoomID)
	s.resolveCalls[k]++
	s.lastRequest = req
	seq := s.resolveCalls[k]
	if plan, ok := s.plans[k]; ok {
		return plan, nil
	}
	return livepkg.StreamPlan{
		Platform:       req.Platform,
		RoomID:         req.RoomID,
		RealRoomID:     req.RoomID,
		Title:          fmt.Sprintf("%s 房间 %s", livePlatformLabel(req.Platform), req.RoomID),
		Anchor:         fmt.Sprintf("%s主播%s", livePlatformLabel(req.Platform), req.RoomID),
		Category:       "英雄联盟",
		State:          livepkg.StateLive,
		FlvURL:         fmt.Sprintf("https://cdn.example.com/%s/%s/main-%d.flv", req.Platform, req.RoomID, seq),
		FlvFallbackURL: fmt.Sprintf("https://cdn.example.com/%s/%s/h264-%d.flv", req.Platform, req.RoomID, seq),
		HlsURL:         fmt.Sprintf("https://cdn.example.com/%s/%s/index-%d.m3u8", req.Platform, req.RoomID, seq),
		Qualities: []livepkg.Quality{
			{ID: "0", Label: "蓝光 10M", Active: req.QualityID == "" || req.QualityID == "0"},
			{ID: "2000", Label: "超清", Active: req.QualityID == "2000"},
		},
		Lines: []livepkg.Line{
			{ID: "tx", Label: "主线路 TX", Active: req.LineID == "" || req.LineID == "tx"},
			{ID: "ali", Label: "备用线路 ALI", Active: req.LineID == "ali"},
		},
	}, nil
}

func (s *stubLiveBackend) Search(_ context.Context, keyword string, platform livepkg.Platform) ([]livepkg.SearchRoom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kw := strings.ToLower(strings.TrimSpace(keyword))
	var out []livepkg.SearchRoom
	for _, rm := range s.searchResults {
		if platform != "" && rm.Platform != platform {
			continue
		}
		if kw == "" || strings.Contains(strings.ToLower(rm.Anchor), kw) || strings.Contains(strings.ToLower(rm.Title), kw) || strings.Contains(strings.ToLower(rm.Category), kw) {
			out = append(out, rm)
		}
	}
	return out, s.searchErr
}

func (s *stubLiveBackend) ConnectDanmaku(ctx context.Context, platform livepkg.Platform, roomID string, onMsg func(livepkg.DanmakuMsg)) error {
	k := s.key(platform, roomID)
	s.mu.Lock()
	s.dmActive[k]++
	feed := append([]livepkg.DanmakuMsg(nil), s.dmFeeds[k]...)
	s.mu.Unlock()

	livepkg.NotifyDanmakuStatus(ctx, true, nil)
	for _, m := range feed {
		onMsg(m)
	}
	<-ctx.Done()

	s.mu.Lock()
	s.dmActive[k]--
	s.mu.Unlock()
	return ctx.Err()
}

func (s *stubLiveBackend) activeDanmakuCount(p livepkg.Platform, roomID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dmActive[s.key(p, roomID)]
}

func (s *stubLiveBackend) resolveCount(p livepkg.Platform, roomID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveCalls[s.key(p, roomID)]
}

func (s *stubLiveBackend) CanSendDanmaku(platform livepkg.Platform) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canSend[platform]
}

// SendDanmaku answers as livehub does: Douyin's receipt names the sender and
// carries the ID its room push repeats.
func (s *stubLiveBackend) SendDanmaku(_ context.Context, platform livepkg.Platform, roomID, text string) (livepkg.DanmakuMsg, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.canSend[platform] {
		return livepkg.DanmakuMsg{}, errors.New("not logged in")
	}
	if s.sendErr != nil {
		return livepkg.DanmakuMsg{}, s.sendErr
	}
	s.sentDanmaku = append(s.sentDanmaku, roomID+":"+text)
	msg := livepkg.DanmakuMsg{Platform: platform, Text: text}
	if platform == livepkg.PlatformDouyin {
		msg.ID, msg.User = fmt.Sprintf("70%d", len(s.sentDanmaku)), "我的抖音"
	}
	return msg, nil
}

type myLiveTestEnv struct {
	a       *app
	tt      *ui.Tester
	backend *stubLiveBackend
	clock   time.Time
	mu      sync.Mutex
	opened  []*fakeLiveVideoPlayer
	failURL map[string]error
}

func newMyLiveTestEnv(t *testing.T) *myLiveTestEnv {
	t.Helper()
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	backend := newStubLiveBackend()

	env := &myLiveTestEnv{
		backend: backend,
		clock:   time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		failURL: map[string]error{},
	}

	a := withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		posted:         make(chan func(), 256),
		volume:         1.0,
		newBiliService: func(bili.Config) bili.Service { return &stubBiliService{} },
		newFQService:   newOfflineFQService,
		newLiveService: func(_ livehub.Config, _ *livehub.Hub) liveService {
			return backend
		},
	})
	a.now = func() time.Time {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.clock
	}
	a.openLiveStream = func(_ context.Context, rawURL string, _ media.StreamOptions, _ bool) (players, error) {
		env.mu.Lock()
		ferr := env.failURL[rawURL]
		env.mu.Unlock()
		if ferr != nil {
			return players{}, ferr
		}
		fp := &fakeLiveVideoPlayer{url: rawURL, playing: true, volume: 1.0}
		env.mu.Lock()
		env.opened = append(env.opened, fp)
		env.mu.Unlock()
		return players{vp: fp}, nil
	}
	a.settingsFile = settingsPath
	a.openHubLog()
	tt := newTester(a)
	tt.SetSize(1360, 860)
	tt.Frame()

	env.a = a
	env.tt = tt
	t.Cleanup(func() {
		a.liveClose()
	})
	return env
}

func (e *myLiveTestEnv) advance(d time.Duration) {
	e.mu.Lock()
	e.clock = e.clock.Add(d)
	e.mu.Unlock()
	e.tt.Advance(d)
	e.settle()
}

func (e *myLiveTestEnv) settle() {
	for range 12 {
		e.tt.Frame()
		drained := false
		deadline := time.After(15 * time.Millisecond)
	loop:
		for {
			select {
			case fn := <-e.a.posted:
				fn()
				drained = true
			case <-deadline:
				break loop
			}
		}
		if !drained {
			break
		}
	}
	e.tt.Frame()
}

func (e *myLiveTestEnv) lastPlayer() *fakeLiveVideoPlayer {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.opened) == 0 {
		return nil
	}
	return e.opened[len(e.opened)-1]
}

func TestMyLiveEightModeSettingsMigrationAndShortcut(t *testing.T) {
	// 1. Backward-compatible upgrade from an 8-mode settings.json (without "live").
	legacyJSON := `{
		"modeOrder": ["bilibili", "douyin", "hongguo", "tiktok", "youtube", "renren", "tvbox", "fanqie"],
		"hiddenModes": ["tiktok"]
	}`
	a := settingsApp(t, legacyJSON)
	ordered := a.modes.ordered()
	if ordered[0] != modeBili || ordered[8] != modeLive || ordered[9] != modeXimalaya {
		t.Fatalf("8-mode migration ordered = %v, want modeLive at 8 and modeXimalaya at 9", ordered)
	}
	shown := a.modes.shown()
	if !slices.Contains(shown, modeLive) || slices.Contains(shown, modeTikTok) {
		t.Fatalf("8-mode migration shown = %v, want modeLive visible and modeTikTok hidden", shown)
	}

	// 2. Identity, accent, shortcut reservation, and Cmd+9 lazy initialization.
	for _, raw := range []string{"live", "mylive", "livehub", "LIVE"} {
		if got := parseAppMode(raw); got != modeLive {
			t.Fatalf("parseAppMode(%q) = %v, want modeLive", raw, got)
		}
	}
	if modeLive.String() != "live" || modeTitle(modeLive) != "MyLive" || modeLogo(modeLive) != liveLogo {
		t.Fatalf("modeLive identity mismatch: str=%q title=%q", modeLive.String(), modeTitle(modeLive))
	}
	if !strings.HasSuffix(modeKeyName(modeLive), "5") {
		t.Fatalf("modeKeyName(modeLive) = %q, want Cmd/Ctrl+5", modeKeyName(modeLive))
	}
	if what, ok := reservedKey(keyCombo{ui.Cmd, ui.Key5}); !ok || what != "窗口快捷键" {
		t.Fatalf("Cmd+5 reserved = (%q, %v), want window shortcut", what, ok)
	}
	if paletteFor(true, modeLive).accent != liveAccent || paletteFor(false, modeLive).accent != liveAccent {
		t.Fatal("paletteFor(modeLive) did not apply liveAccent")
	}

	env := newMyLiveTestEnv(t)
	if env.a.ml != nil {
		t.Fatal("MyLive must stay lazily nil before entering modeLive")
	}
	env.tt.Key(ui.Cmd, ui.Key5)
	env.settle()
	if env.a.mode != modeLive || env.a.ml == nil || env.a.ml.hub == nil {
		t.Fatalf("Cmd+5 did not switch to modeLive and initialize liveApp: mode=%v ml=%v", env.a.mode, env.a.ml)
	}
}

func TestMyLivePasteToWatchAutoGroupAndShelfActions(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.statuses["huya:660000"] = livepkg.RoomStatus{
		Platform:  livepkg.PlatformHuya,
		RoomID:    "660000",
		Title:     "LPL 夏季赛总决赛",
		Anchor:    "英雄联盟官方",
		Category:  "英雄联盟",
		State:     livepkg.StateLive,
		CheckedAt: env.clock,
	}
	env.backend.plans["huya:660000"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformHuya,
		RoomID:   "660000",
		Title:    "LPL 夏季赛总决赛",
		Anchor:   "英雄联盟官方",
		Category: "英雄联盟",
		State:    livepkg.StateLive,
		FlvURL:   "https://al.flv.huya.com/src/660000-hevc.flv",
	}

	env.a.switchMode(modeLive)
	env.settle()

	// Paste prefixed command hy:660000 into the smart input bar and click Add & Watch.
	env.a.ml.rawInput = "hy:660000"
	env.tt.Frame()
	if err := env.tt.Click("添加并观看"); err != nil {
		t.Fatalf("click 添加并观看: %v", err)
	}
	env.settle()

	cell0 := env.a.ml.cells[0]
	if cell0.platform != livepkg.PlatformHuya || cell0.roomID != "660000" || cell0.pl.vp == nil || !cell0.pl.vp.Playing() {
		t.Fatalf("hy:660000 did not immediately play in slot 0: platform=%q room=%q vp=%v", cell0.platform, cell0.roomID, cell0.pl.vp)
	}

	// Verify channel was added to FollowStore and auto-enriched to Anchor + "LOL" group via MatchGroup.
	channels := env.a.ml.follows.List()
	if len(channels) != 1 {
		t.Fatalf("follows count = %d, want 1", len(channels))
	}
	if channels[0].Name != "英雄联盟官方" || channels[0].Group != "LOL" {
		t.Fatalf("auto-enriched channel = %+v, want Name=英雄联盟官方 Group=LOL", channels[0])
	}

	// Verify cross-mode hub watch history & hub provider Search (both direct input and followed streamer keyword).
	recent := env.a.hub.Recent(0)
	if len(recent) == 0 || recent[0].Source != hub.Live || recent[0].ID != "huya:660000" || !recent[0].Live {
		t.Fatalf("hub watch log = %+v, want hub.Live huya:660000", recent)
	}
	var liveProv hub.Provider
	for _, p := range env.a.hubProviders() {
		if p.Source() == hub.Live {
			liveProv = p
		}
	}
	if liveProv == nil {
		t.Fatal("hubProviders() missing hub.Live provider")
	}
	hits, err := liveProv.Search(context.Background(), "斗鱼9999")
	if err != nil || len(hits) == 0 || hits[0].ID != "douyu:9999" {
		t.Fatalf("hub.Live direct command search = %+v, err=%v", hits, err)
	}
	subHits, err := liveProv.Search(context.Background(), "英雄联盟")
	if err != nil || len(subHits) == 0 || subHits[0].ID != "huya:660000" {
		t.Fatalf("hub.Live followed search = %+v, err=%v", subHits, err)
	}

	// Custom group add/rename/delete and JSON ExportBackup/ImportBackup round-trip.
	env.a.liveAddCustomGroup("FPS")
	if !slices.Contains(env.a.ml.follows.CustomGroups(), "FPS") {
		t.Fatalf("custom groups missing FPS: %v", env.a.ml.follows.CustomGroups())
	}
	env.a.liveRenameGroup("FPS", "CS2")
	if !slices.Contains(env.a.ml.follows.CustomGroups(), "CS2") || slices.Contains(env.a.ml.follows.CustomGroups(), "FPS") {
		t.Fatalf("renamed custom groups = %v", env.a.ml.follows.CustomGroups())
	}

	exported, err := env.a.ml.follows.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	otherStore, err := livepkg.NewFollowStore(filepath.Join(t.TempDir(), "imported.json"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := otherStore.ImportBackup(exported)
	if err != nil || res.Added != 1 || !slices.Contains(otherStore.CustomGroups(), "CS2") {
		t.Fatalf("ImportBackup res=%+v groups=%v err=%v", res, otherStore.CustomGroups(), err)
	}
	env.a.liveDeleteGroup("CS2")
	if slices.Contains(env.a.ml.follows.CustomGroups(), "CS2") {
		t.Fatalf("deleted group CS2 still present: %v", env.a.ml.follows.CustomGroups())
	}
}

func TestLiveHubDanmakuIgnoresVideoClear(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.now = nil
	a.clear, a.dmOff = true, true
	a.switchMode(modeLive)
	env.settle()
	cell := a.ml.cells[0]
	cell.platform, cell.roomID, cell.state = livepkg.PlatformBili, "6", livepkg.StateLive
	a.liveHandleCellDanmaku(0, livepkg.DanmakuMsg{Text: "直播弹幕", Color: 0xff00ff, Mode: dmModeScroll})
	env.tt.Advance(time.Second)
	countMagenta := func(img *image.RGBA) int {
		pixels := 0
		for i := 0; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 180 && img.Pix[i+1] < 90 && img.Pix[i+2] > 180 {
				pixels++
			}
		}
		return pixels
	}
	for _, on := range []bool{true, false} {
		if !on {
			env.tt.Key(0, ui.KeyB)
		}
		env.tt.Frame()
		pixels := countMagenta(env.tt.Image())
		if !a.clear || !a.dmOff || (pixels > 20) != on {
			t.Fatalf("clear=%v dmOff=%v danmaku=%v stage=%d", a.clear, a.dmOff, on, pixels)
		}
	}

	env.tt.Key(0, ui.KeyB)
	a.liveTogglePip(0)
	pt := newPipTester(a, 480, 270)
	a.liveHandleCellDanmaku(0, livepkg.DanmakuMsg{Text: "小窗弹幕", Color: 0xff00ff, Mode: dmModeScroll})
	pt.Advance(time.Second)
	for _, on := range []bool{true, false} {
		if !on {
			a.liveToggleCellDanmaku(0)
		}
		pt.Frame()
		pipPixels := countMagenta(pt.Image())
		if !a.clear || !a.dmOff || (pipPixels > 20) != on {
			t.Fatalf("clear=%v dmOff=%v danmaku=%v pip=%d", a.clear, a.dmOff, on, pipPixels)
		}
	}
}

func TestMyLiveDanmakuSwitchesKeepChat(t *testing.T) {
	for _, toggle := range []string{"本窗弹幕", "全部弹幕"} {
		t.Run(toggle, func(t *testing.T) {
			env := newMyLiveTestEnv(t)
			a, tt := env.a, env.tt
			env.backend.dmFeeds["douyu:550"] = []livepkg.DanmakuMsg{{Text: "开场"}}
			a.switchMode(modeLive)
			a.liveOpenRoomInSlot(0, livepkg.PlatformDouyu, "550", "", "", "", "")
			a.liveChatFor(0)
			env.settle()
			cell := a.ml.cells[0]
			sp, ok := a.liveSidePlayback()
			if !ok || sp.dmFly == nil || !tt.HasText("开场") {
				t.Fatal("missing initial feed or side playback")
			}
			switchDM := func() {
				t.Helper()
				if toggle == "本窗弹幕" {
					tt.Key(0, ui.KeyB)
				} else if err := tt.Click(toggle); err != nil {
					t.Fatal(err)
				}
				env.settle()
			}
			switchDM()
			if !tt.HasText("弹幕已连接") || env.backend.activeDanmakuCount(cell.platform, cell.roomID) != 1 {
				t.Fatalf("chat disconnected with overlay off, status=%q", cell.wsStatusTxt)
			}
			a.liveHandleCellDanmaku(0, livepkg.DanmakuMsg{User: "水友", Text: "精彩团战"})
			a.liveHandleCellDanmaku(0, livepkg.DanmakuMsg{User: "舰长", Text: "[SC] 加油", SuperChat: true})
			env.advance(time.Second)
			for _, text := range []string{"精彩团战", "[SC]", "加油"} {
				if !tt.HasText(text) {
					t.Fatalf("chat missing %q in %q", text, tt.Texts())
				}
			}
			if flying, _ := sp.dmFly(640, 360, 0, dmPointer{}); len(flying) != 0 || len(cell.bullets) != 0 {
				t.Fatalf("overlay off, flying=%v queued=%v", flying, cell.bullets)
			}
			switchDM()
			a.liveHandleCellDanmaku(0, livepkg.DanmakuMsg{Text: "新消息"})
			env.advance(time.Second)
			flying, _ := sp.dmFly(640, 360, 0, dmPointer{})
			if len(flying) != 1 || flying[0].bullet.Text != "新消息" || len(cell.messages) != 4 {
				t.Fatalf("after reopening, flying=%v chat=%v", flying, cell.messages)
			}
		})
	}
}

func TestMyLiveSuperChatOverlay(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.now = nil
	a.switchMode(modeLive)
	a.liveOpenRoomInSlot(0, livepkg.PlatformBili, "6", "", "", "", "")
	a.liveChatFor(0)
	env.settle()
	cell := a.ml.cells[0]
	for i, tc := range []struct {
		msg   livepkg.DanmakuMsg
		want  string
		color uint32
	}{
		{livepkg.DanmakuMsg{SuperChat: true, User: "舰长", Price: 50, Text: "[SC ¥50] 干杯", Color: 0xffffff}, "[SC ¥50] 舰长：干杯", 0xffd43b},
		{livepkg.DanmakuMsg{SuperChat: true, User: "水友", Text: "[SC] 漂亮", Color: 0xfbbf24}, "[SC] 水友：漂亮", 0xfbbf24},
		{livepkg.DanmakuMsg{SuperChat: true, Text: "精彩"}, "[SC] 精彩", 0xffd43b},
	} {
		a.liveHandleCellDanmaku(0, tc.msg)
		if len(cell.bullets) != i+1 || cell.bullets[i].Text != tc.want || cell.bullets[i].Color != tc.color {
			t.Fatalf("want %q in #%06x, got %+v", tc.want, tc.color, cell.bullets)
		}
	}
	env.tt.Advance(2500 * time.Millisecond)
	env.settle()
	if !env.tt.HasText("SC ¥50") || !env.tt.HasText("干杯") {
		t.Fatalf("SC card missing amount or body in %q", env.tt.Texts())
	}
	shot(t, env.tt, "live-sc.png")
}

func TestMyLiveTopDanmakuSettings(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.tt.SetSize(minWinW, minWinH)
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout1x2)
	env.a.ml.setSplitRatios(0.6, 0.5)
	env.a.ml.soloSlot = 1
	env.settle()
	defer setUILang(langChinese)
	for _, lang := range []string{langEnglish, langChinese} {
		setUILang(lang)
		env.settle()
		shot(t, env.tt, "live-narrow-"+lang+".png")
		pop, ok := env.tt.Find(tl("弹出副窗"))
		sidebar, found := env.tt.Find(tl("收起订阅栏"))
		if !ok || !found || pop.X+pop.W > sidebar.X {
			t.Fatalf("%s toolbar overlap: popout=%v sidebar=%v", lang, pop, sidebar)
		}
		if err := env.tt.Click(tl("全部弹幕")); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.tt.Click("弹幕设置"); err != nil {
		t.Fatal(err)
	}
	env.advance(300 * time.Millisecond)
	shot(t, env.tt, "live-settings.png")
	for _, label := range []string{"弹幕字号", "弹幕不透明度", "弹幕显示区域", "弹幕速度"} {
		if r, ok := env.tt.Find(label); !ok || r.Y < 0 || r.Y+r.H > minWinH {
			t.Fatalf("missing or clipped %q at %v", label, r)
		}
	}
}

func TestLiveHubCloseCellCompactsPlayingGrid(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.dmFeeds["huya:104"] = []livepkg.DanmakuMsg{{Text: "第四路"}}
	a := env.a
	a.switchMode(modeLive)
	l := a.ml
	var streams [4]*fakeLiveVideoPlayer
	for i, id := range []string{"101", "102", "103", "104"} {
		a.liveOpenRoomInSlot(i, livepkg.PlatformHuya, id, "", "", "", "")
		env.settle()
		streams[i] = env.lastPlayer()
	}
	a.liveSetCellVolume(l, 3, 0.45)
	a.liveToggleSolo(3)
	for _, step := range []struct {
		close  int
		layout liveGridLayout
		keep   []int
	}{
		{1, liveLayout1Plus2, []int{0, 2, 3}},
		{1, liveLayout1x2, []int{0, 3}},
		{0, liveLayout1x1, []int{3}},
	} {
		closed := l.cells[step.close].pl.vp.(*fakeLiveVideoPlayer)
		if step.layout == liveLayout1x1 {
			if err := env.tt.Click("关闭画面"); err != nil {
				t.Fatal(err)
			}
		} else {
			a.liveCloseCell(step.close)
		}
		env.settle()
		last := len(step.keep) - 1
		if !closed.isClosed() || l.layout != step.layout || l.focusedSlot != last || l.soloSlot != last {
			t.Fatalf("want %s, got %s closed=%v focus=%d solo=%d", step.layout, l.layout, closed.isClosed(), l.focusedSlot, l.soloSlot)
		}
		for i, orig := range step.keep {
			if l.cells[i].pl.vp != streams[orig] || !streams[orig].Playing() || streams[orig].isMuted() != (i != last) {
				t.Fatalf("%s slot %d lost stream %d or solo audio", l.layout, i, orig)
			}
		}
		if calls := env.backend.resolveCount(livepkg.PlatformHuya, "104"); l.cells[last].volume != 0.45 || calls != 1 {
			t.Fatalf("last room volume=%v resolves=%d", l.cells[last].volume, calls)
		}
		if !l.cells[last].wsOnline || len(l.cells[last].bullets) != 1 {
			t.Fatal("danmaku connection dropped or replayed the initial message")
		}
		shot(t, env.tt, string(l.layout)+".png")
	}
	if err := env.tt.Click("1x2"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[1].hasRoom() || l.targetPlaySlot() != 1 {
		t.Fatal("manual expansion did not leave an empty slot for the next room")
	}
	a.liveOpenRoomInSlot(1, livepkg.PlatformHuya, "105", "", "", "", "")
	env.settle()
	a.liveToggleMaximize(1)
	a.liveCloseCell(1)
	if l.layout != liveLayout1x1 || l.maximizedSlot != -1 || l.focusedSlot != 0 || l.cells[0].pl.vp != streams[3] {
		t.Fatal("closing the maximized second room did not restore the first room")
	}
}

func TestLiveHubCloseWhileNextRoomConnects(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.dmFeeds["huya:102"] = []livepkg.DanmakuMsg{{Text: "第二路"}}
	a := env.a
	a.switchMode(modeLive)
	a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "101", "", "", "", "")
	env.settle()
	a.liveOpenRoomInSlot(1, livepkg.PlatformHuya, "102", "", "", "", "")
	a.liveCloseCell(0)
	env.settle()
	cell := a.ml.cells[0]
	if a.ml.layout != liveLayout1x1 || cell.roomID != "102" || cell.pl.vp == nil || !cell.pl.vp.Playing() || !cell.muted {
		t.Fatal("pending stream did not follow the remaining room to slot 0")
	}
	if len(cell.bullets) != 1 || cell.bullets[0].Text != "第二路" || env.backend.resolveCount(livepkg.PlatformHuya, "102") != 1 {
		t.Fatal("pending danmaku was lost or the room reconnected")
	}
}

func TestMyLiveQuadGridSoloAudioFocusMaximizeAndChat(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.canSend[livepkg.PlatformBili] = true
	env.backend.dmFeeds["bilibili:6"] = []livepkg.DanmakuMsg{
		{Platform: livepkg.PlatformBili, User: "观众A", Text: "高能预警", Color: 0x00ff88, Mode: 1},
		{Platform: livepkg.PlatformBili, User: "观众B", Text: "高能预警", Color: 0xffb020, Mode: 5},
	}

	env.a.switchMode(modeLive)
	env.settle()

	// Switch 1x1 -> 2x2 via UI button.
	if err := env.tt.Click("2x2"); err != nil {
		t.Fatalf("click 2x2 layout: %v", err)
	}
	env.settle()
	if env.a.ml.layout != liveLayout2x2 {
		t.Fatalf("layout = %q, want 2x2", env.a.ml.layout)
	}

	// Open 4 streams across Huya, Douyu, Bilibili, and Douyin.
	rooms := []struct {
		p  livepkg.Platform
		id string
	}{
		{livepkg.PlatformHuya, "660000"},
		{livepkg.PlatformDouyu, "9999"},
		{livepkg.PlatformBili, "6"},
		{livepkg.PlatformDouyin, "88888"},
	}
	for i, rm := range rooms {
		env.a.liveOpenRoomInSlot(i, rm.p, rm.id, "", "", "", "")
	}
	env.settle()

	var players4 [4]*fakeLiveVideoPlayer
	for i := range 4 {
		vp, ok := env.a.ml.cells[i].pl.vp.(*fakeLiveVideoPlayer)
		if !ok || vp == nil || !vp.Playing() {
			t.Fatalf("slot %d player not playing: %v", i, env.a.ml.cells[i].pl.vp)
		}
		players4[i] = vp
	}

	// Default audio: slot 0 audible, slots 1..3 muted.
	if players4[0].isMuted() || !players4[1].isMuted() || !players4[2].isMuted() || !players4[3].isMuted() {
		t.Fatalf("initial mutes = [%v %v %v %v], want [false true true true]",
			players4[0].isMuted(), players4[1].isMuted(), players4[2].isMuted(), players4[3].isMuted())
	}

	// Press '2' -> Solo Audio on slot 2 (index 1): slot 2 audible, slots 1/3/4 muted!
	env.tt.Key(0, ui.Key2)
	env.settle()
	if env.a.ml.soloSlot != 1 {
		t.Fatalf("soloSlot = %d, want 1", env.a.ml.soloSlot)
	}
	if !players4[0].isMuted() || players4[1].isMuted() || !players4[2].isMuted() || !players4[3].isMuted() {
		t.Fatalf("solo #2 mutes = [%v %v %v %v], want [true false true true]",
			players4[0].isMuted(), players4[1].isMuted(), players4[2].isMuted(), players4[3].isMuted())
	}

	// Press '2' again -> exits Solo Audio.
	env.tt.Key(0, ui.Key2)
	env.settle()
	if env.a.ml.soloSlot != -1 {
		t.Fatalf("soloSlot after toggle off = %d, want -1", env.a.ml.soloSlot)
	}

	// Tab cycles focused slot without pausing any player.
	env.a.ml.focusedSlot = 0
	env.tt.Key(0, ui.KeyTab)
	env.tt.Frame()
	if env.a.ml.focusedSlot != 1 || !players4[0].Playing() || !players4[1].Playing() {
		t.Fatalf("Tab focus = %d, playing=[%v,%v]", env.a.ml.focusedSlot, players4[0].Playing(), players4[1].Playing())
	}

	// 'M' toggles mute on focused slot (slot 1) without switching away from modeLive.
	env.tt.Key(0, ui.KeyM)
	env.tt.Frame()
	if env.a.mode != modeLive || players4[1].isMuted() {
		t.Fatalf("M in modeLive: mode=%v slot1.muted=%v, want modeLive & unmuted", env.a.mode, players4[1].isMuted())
	}

	// Split ratios clamp 0.2..0.8 and reset to 0.5 via "均分比例".
	env.a.ml.setSplitRatios(0.10, 0.92)
	if env.a.ml.colRatio() != 0.2 || env.a.ml.rowRatio() != 0.8 {
		t.Fatalf("clamped ratios = (%v, %v), want (0.2, 0.8)", env.a.ml.colRatio(), env.a.ml.rowRatio())
	}
	env.tt.Frame()
	if err := env.tt.Click("均分比例"); err != nil {
		t.Fatalf("click 均分比例: %v", err)
	}
	env.tt.Frame()
	if env.a.ml.colRatio() != 0.5 || env.a.ml.rowRatio() != 0.5 {
		t.Fatalf("reset ratios = (%v, %v), want (0.5, 0.5)", env.a.ml.colRatio(), env.a.ml.rowRatio())
	}

	// Temporary maximize and Esc restore.
	env.a.liveToggleMaximize(2)
	env.tt.Frame()
	if env.a.ml.maximizedSlot != 2 {
		t.Fatalf("maximizedSlot = %d, want 2", env.a.ml.maximizedSlot)
	}
	env.tt.Key(0, ui.KeyEscape)
	env.tt.Frame()
	if env.a.ml.maximizedSlot != -1 {
		t.Fatalf("Esc did not restore grid: maximizedSlot=%d", env.a.ml.maximizedSlot)
	}

	// Verify colored danmaku bullets with distinct monotonic Seq and direct danmaku sending on Bilibili (slot 2).
	biliCell := env.a.ml.cells[2]
	if len(biliCell.bullets) != 2 || biliCell.bullets[0].Seq == biliCell.bullets[1].Seq ||
		biliCell.bullets[0].Color != 0x00ff88 || biliCell.bullets[1].Mode != 5 {
		t.Fatalf("unexpected danmaku bullets: %+v", biliCell.bullets)
	}
	env.a.ml.focusedSlot = 2
	env.a.ml.chatOpen = true
	biliCell.wsOnline = true
	beforeSend := len(biliCell.messages)
	biliCell.chatDraft = "干杯 MyLive!"
	env.tt.Frame()
	if err := env.tt.Click("发送"); err != nil {
		t.Fatalf("click 发送 in live chat drawer: %v", err)
	}
	env.settle()
	for _, user := range []string{"我", "观众"} {
		env.a.liveHandleDanmakuForCell(biliCell, livepkg.DanmakuMsg{Platform: livepkg.PlatformBili, User: user, Text: "干杯 MyLive!"})
	}
	if len(biliCell.messages) != beforeSend+2 || biliCell.chatDraft != "" {
		t.Fatalf("push after receipt: %v", biliCell.messages[beforeSend:])
	}
	if len(env.backend.sentDanmaku) != 1 || env.backend.sentDanmaku[0] != "6:干杯 MyLive!" {
		t.Fatalf("sentDanmaku = %v, want [6:干杯 MyLive!]", env.backend.sentDanmaku)
	}
}

func TestMyLiveDouyinChatSendsAndDropsItsPushEcho(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformDouyin, "656", "", "", "", "")
	env.settle()
	cell := env.a.ml.cells[0]
	env.a.ml.chatOpen = true
	env.tt.Frame()
	if !env.tt.HasText("登录抖音账号后可直接发送弹幕") || !env.tt.HasText("去登录") {
		t.Fatalf("signed-out Douyin chat hint missing: %v", env.tt.Texts())
	}

	env.backend.mu.Lock()
	env.backend.canSend[livepkg.PlatformDouyin] = true
	env.backend.mu.Unlock()
	cell.chatDraft = "主播晚上好"
	env.tt.Frame()
	if err := env.tt.Click("发送"); err != nil {
		t.Fatalf("click 发送: %v", err)
	}
	env.settle()
	if len(env.backend.sentDanmaku) != 1 || env.backend.sentDanmaku[0] != "656:主播晚上好" || cell.chatDraft != "" {
		t.Fatalf("sent=%v draft=%q", env.backend.sentDanmaku, cell.chatDraft)
	}
	n := len(cell.messages)
	if n == 0 || cell.messages[n-1].User != "我的抖音" || cell.messages[n-1].Text != "主播晚上好" {
		t.Fatalf("sent message not shown: %+v", cell.messages)
	}

	// The room's push repeats the sent message under the receipt's ID.
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{ID: "701", Platform: livepkg.PlatformDouyin, User: "我的抖音", Text: "主播晚上好"})
	env.a.liveHandleDanmakuForCell(cell, livepkg.DanmakuMsg{ID: "88", Platform: livepkg.PlatformDouyin, User: "观众", Text: "主播晚上好"})
	if len(cell.messages) != n+1 || cell.messages[n].User != "观众" {
		t.Fatalf("push echo handling: %+v", cell.messages[n-1:])
	}

	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "102", "", "", "", "")
	env.settle()
	env.tt.Frame()
	if !env.tt.HasText("登录虎牙账号后可直接发送弹幕") || !env.tt.HasText("去登录") {
		t.Fatalf("Huya chat hint: %v", env.tt.Texts())
	}
}

func TestMyLiveReconnectAfterHealthyPlayback(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	const platform, room = livepkg.PlatformDouyin, "656"
	env.a.liveOpenRoomInSlot(0, platform, room, "", "", "", "")
	env.settle()
	cell := env.a.ml.cells[0]
	env.advance(21 * time.Second)
	old := env.lastPlayer()
	old.setErr(io.ErrUnexpectedEOF)
	env.settle()
	if !old.isClosed() || !strings.HasSuffix(cell.activeURL, "main-2.flv") || cell.errMsg != "" {
		t.Fatalf("expired URL: playing %q, error %q", cell.activeURL, cell.errMsg)
	}

	// Stable playback restores all three attempts. Each new plan fails to open.
	env.advance(15 * time.Second)
	env.a.openLiveStream = func(context.Context, string, media.StreamOptions, bool) (players, error) {
		return players{}, errors.New("CDN unavailable")
	}
	env.lastPlayer().setErr(errLivePictureStalled)
	env.settle()
	for attempt := 1; attempt <= 3; attempt++ {
		env.advance(2 * time.Second)
		if got := env.backend.resolveCount(platform, room); got != 2+attempt {
			t.Fatalf("attempt %d: got %d resolutions, want %d", attempt, got, 2+attempt)
		}
		env.advance(time.Second)
	}
	env.advance(time.Minute)
	if got := env.backend.resolveCount(platform, room); got != 5 || cell.errMsg != "CDN unavailable" {
		t.Fatalf("after retry limit: %d resolutions, error %q", got, cell.errMsg)
	}
}

func TestMyLiveBiliSelectedLineAndFailover(t *testing.T) {
	env := newMyLiveTestEnv(t)
	const hls, flv, backup = "https://a/live.m3u8", "https://b/live.flv", "https://c/live.m3u8"
	env.backend.plans["bilibili:6"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformBili, RoomID: "6", State: livepkg.StateLive, HlsURL: hls, FlvURL: flv,
		Lines: []livepkg.Line{{URL: flv, Protocol: "flv"}, {URL: hls, Protocol: "hls", Active: true}, {URL: backup, Protocol: "hls", Label: "线路 3"}},
	}
	env.a.switchMode(modeLive)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformBili, "6", "", "", "", "")
	env.settle()
	cell := env.a.ml.cells[0]
	if cell.activeURL != hls {
		t.Fatalf("selected line ignored, playing %q", cell.activeURL)
	}
	env.advance(10 * time.Second)
	env.failURL[flv] = errors.New("CDN unavailable")
	cell.pl.vp.(*fakeLiveVideoPlayer).setErr(errors.New("decoder failed"))
	env.advance(100 * time.Millisecond)
	if cell.activeURL != backup || cell.errMsg != "" || cell.lineShown() != "线路 3" {
		t.Fatalf("backup line = %q (%s), error = %q", cell.activeURL, cell.lineShown(), cell.errMsg)
	}
}

func TestMyLiveCodecRequest(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "666", "", "", "", "")
	env.settle()
	check := func(want bool) {
		t.Helper()
		env.backend.mu.Lock()
		defer env.backend.mu.Unlock()
		req := env.backend.lastRequest
		if req.RoomID != "666" || req.SupportsHEVC != want {
			t.Fatalf("room %q HEVC=%v, want %v", req.RoomID, req.SupportsHEVC, want)
		}
	}
	check(liveSupportsHEVC())
	a.ml.cells[0].forceFlvFallback = true
	a.liveLoadCellStream(0, false)
	env.settle()
	check(false)
}

func TestMyLiveWaitingPictureKeepsCover(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a := env.a
	a.switchMode(modeLive)
	l := a.ml
	cell := l.cells[0]
	cell.platform, cell.roomID, cell.state = livepkg.PlatformHuya, "666", livepkg.StateLive
	// Suppress native placement in the headless renderer but keep the real readiness check.
	cell.surface = nativeSurface{window: &mygo.Window{}, off: true}
	cell.pl.vp = &streamPlayer{native: true, layer: &media.Layer{}}
	cell.coverURL = "poster"
	poster := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := 0; i < len(poster.Pix); i += 4 {
		poster.Pix[i+1], poster.Pix[i+3] = 255, 255
	}
	l.img.m[cell.coverURL] = &picture{bmp: ui.NewBitmap(poster)}
	tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { a.liveCellStage(c, l, cell, "stage") }) }, 640, 360)
	tt.Frame()
	tt.Frame()
	if px := tt.Image().RGBAAt(240, 100); px.G < 200 || px.R > 30 || px.B > 30 {
		t.Fatalf("waiting for first frame lost cover: %v", px)
	}
	if !tt.HasText("正在缓冲直播画面…") {
		t.Fatal("connected stream without a first frame lost its buffering hint")
	}
	cell.paused = true
	tt.Frame()
	if tt.HasText("正在缓冲直播画面…") {
		t.Fatal("paused stream still shows buffering")
	}
	cell.paused = false
	cell.pl.vp = &fakeLiveVideoPlayer{playing: true}
	tt.Frame()
	if tt.HasText("正在缓冲直播画面…") || tt.Image().RGBAAt(240, 100).G > 200 {
		t.Fatal("first frame did not clear cover and buffering hint")
	}
}

func TestMyLiveHEVCToH264AndHLSStreamFallback(t *testing.T) {
	t.Run("open_failure_fallback", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		hevcURL := "https://tx.flv.huya.com/src/660000-codec265.flv"
		h264URL := "https://tx.flv.huya.com/src/660000-codec264.flv"
		hlsURL := "https://tx.hls.huya.com/src/660000.m3u8"
		env.backend.plans["huya:660000"] = livepkg.StreamPlan{
			Platform:       livepkg.PlatformHuya,
			RoomID:         "660000",
			Title:          "虎牙 HEVC 降级测试",
			Anchor:         "测试主播",
			State:          livepkg.StateLive,
			FlvURL:         hevcURL,
			FlvFallbackURL: h264URL,
			HlsURL:         hlsURL,
		}
		env.failURL[hevcURL] = errors.New("media: unsupported HEVC Annex-B parameter set")

		env.a.switchMode(modeLive)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "", "", "")
		env.settle()

		cell := env.a.ml.cells[0]
		if cell.activeURL != h264URL || cell.fallbackStage != 1 || !cell.forceFlvFallback {
			t.Fatalf("expected H.264 FLV fallback: url=%q stage=%d force=%v", cell.activeURL, cell.fallbackStage, cell.forceFlvFallback)
		}
		if cell.title != "虎牙 HEVC 降级测试" || cell.errMsg != "" {
			t.Fatalf("room state blanked or errored: title=%q err=%q", cell.title, cell.errMsg)
		}

		// When H.264 FLV also fails, falls back to HLS cleanly.
		env.failURL[h264URL] = errors.New("flv cdn reset")
		env.a.liveReloadCell(0)
		env.settle()
		if cell.activeURL != hlsURL || cell.fallbackStage != 2 || cell.activeProto != "HLS" {
			t.Fatalf("expected HLS fallback: url=%q stage=%d proto=%q", cell.activeURL, cell.fallbackStage, cell.activeProto)
		}
	})

	t.Run("runtime_decoder_error_fallback", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		hevcURL := "https://al.flv.huya.com/src/770000-hevc.flv"
		h264URL := "https://al.flv.huya.com/src/770000-h264.flv"
		env.backend.plans["huya:770000"] = livepkg.StreamPlan{
			Platform:       livepkg.PlatformHuya,
			RoomID:         "770000",
			Title:          "运行时解码降级房间",
			Anchor:         "虎牙主播",
			State:          livepkg.StateLive,
			FlvURL:         hevcURL,
			FlvFallbackURL: h264URL,
		}

		env.a.switchMode(modeLive)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "770000", "", "", "", "")
		env.settle()

		cell := env.a.ml.cells[0]
		firstVP, _ := cell.pl.vp.(*fakeLiveVideoPlayer)
		if firstVP == nil || cell.activeURL != hevcURL {
			t.Fatalf("initial stream = %q, want %q", cell.activeURL, hevcURL)
		}

		// Simulate decoder failing right after stream starts.
		firstVP.setErr(errors.New("MF_E_INVALIDMEDIATYPE hevc"))
		env.advance(100 * time.Millisecond)

		if !firstVP.isClosed() || cell.activeURL != h264URL || cell.fallbackStage != 1 || cell.title != "运行时解码降级房间" {
			t.Fatalf("runtime fallback failed: closed=%v url=%q stage=%d title=%q",
				firstVP.isClosed(), cell.activeURL, cell.fallbackStage, cell.title)
		}
	})
}

func TestMyLiveChatWhileOtherRoomMaximized(t *testing.T) {
	env := newMyLiveTestEnv(t)
	a, tt := env.a, env.tt
	a.switchMode(modeLive)
	a.liveSetAllDanmaku(false)
	env.backend.dmFeeds["douyu:2"] = []livepkg.DanmakuMsg{{Text: "第二路互动"}}
	a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "1", "", "", "", "")
	a.liveOpenRoomInSlot(1, livepkg.PlatformDouyu, "2", "", "", "", "")
	env.settle()
	a.liveToggleMaximize(0)
	a.liveChatFor(0)
	env.settle()
	cell := a.ml.cells[1]
	if !cell.wsOnline || len(cell.messages) != 1 || len(cell.bullets) != 0 {
		t.Fatal("opening a room with screen danmaku off should still receive chat")
	}
	env.advance(liveOccludeGrace + time.Second)
	if cell.wsOnline || cell.pl.vp != nil {
		t.Fatal("hidden, muted room did not suspend")
	}
	if err := tt.Click("互动切到画面 2"); err != nil {
		t.Fatal(err)
	}
	env.settle()
	if !cell.wsOnline || cell.pl.vp != nil || !tt.HasText("第二路互动") || len(cell.messages) != 2 {
		t.Fatal("selecting a suspended room should resume only chat")
	}
	a.liveToggleMaximize(0)
	env.settle()
	if cell.pl.vp == nil || !cell.wsOnline || len(cell.messages) != 2 || len(cell.bullets) != 0 {
		t.Fatal("restoring the grid should keep chat connected without replaying messages")
	}
}

func TestMyLivePauseAndOcclusionBandwidthSuspend(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout1x2)
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "1001", "", "", "", "")
	env.a.liveOpenRoomInSlot(1, livepkg.PlatformDouyu, "2002", "", "", "", "")
	env.settle()

	cell0 := env.a.ml.cells[0]
	vp0 := cell0.pl.vp.(*fakeLiveVideoPlayer)
	resolvesBefore := env.backend.resolveCount(livepkg.PlatformHuya, "1001")

	// 1. Pause slot 0: alive at 5s, stream released after >10s (11s).
	env.a.liveToggleCellPlay(0)
	env.advance(5 * time.Second)
	if vp0.isClosed() || cell0.pauseSuspended {
		t.Fatal("stream closed before 10s pause threshold")
	}
	env.advance(6 * time.Second) // 11s total paused
	if !vp0.isClosed() || !cell0.pauseSuspended || cell0.pl.vp != nil {
		t.Fatalf("stream not released after 11s pause: closed=%v pauseSuspended=%v vp=%v",
			vp0.isClosed(), cell0.pauseSuspended, cell0.pl.vp)
	}

	// Resume at <60s paused: reopens cached plan URL without re-extracting via ResolveStream.
	env.a.liveToggleCellPlay(0)
	env.settle()
	if cell0.paused || cell0.pauseSuspended || cell0.pl.vp == nil || !cell0.pl.vp.Playing() {
		t.Fatalf("resume <60s failed: paused=%v suspended=%v vp=%v", cell0.paused, cell0.pauseSuspended, cell0.pl.vp)
	}
	if got := env.backend.resolveCount(livepkg.PlatformHuya, "1001"); got != resolvesBefore {
		t.Fatalf("resume <60s called ResolveStream (%d -> %d), want cached plan reuse", resolvesBefore, got)
	}

	// Pause >60s (65s), then resume -> re-extracts fresh signed URL via ResolveStream!
	env.a.liveToggleCellPlay(0)
	env.advance(65 * time.Second)
	if !cell0.pauseSuspended {
		t.Fatal("expected pauseSuspended after 65s")
	}
	env.a.liveToggleCellPlay(0)
	env.settle()
	if got := env.backend.resolveCount(livepkg.PlatformHuya, "1001"); got != resolvesBefore+1 {
		t.Fatalf("resume >60s resolveCount = %d, want %d (fresh URL extraction)", got, resolvesBefore+1)
	}

	// 2. Occluded + muted cell >8s suspends stream AND danmaku WebSocket; unmuting via Solo wakes it immediately!
	cell1 := env.a.ml.cells[1]
	vp1 := cell1.pl.vp.(*fakeLiveVideoPlayer)
	if !env.a.liveEffectiveCellMuted(env.a.ml, 1) || env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002") != 1 {
		t.Fatalf("pre-occlusion cell1 muted=%v dm=%d", env.a.liveEffectiveCellMuted(env.a.ml, 1), env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002"))
	}
	env.a.liveToggleMaximize(0) // occludes slot 1
	env.settle()                // render frame so liveTick observes occlusion start timestamp
	env.advance(4 * time.Second)
	if vp1.isClosed() || cell1.occludedSuspended {
		t.Fatal("occluded cell suspended before 8s grace period")
	}
	env.advance(5 * time.Second) // 9s occluded + muted
	if !vp1.isClosed() || !cell1.occludedSuspended || env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002") != 0 {
		t.Fatalf("occluded+muted cell did not suspend stream & danmaku at 9s: closed=%v occSusp=%v dm=%d",
			vp1.isClosed(), cell1.occludedSuspended, env.backend.activeDanmakuCount(livepkg.PlatformDouyu, "2002"))
	}

	// Pressing '2' activates Solo Audio on occluded slot 1 -> wakes stream immediately for background listening!
	env.tt.Key(0, ui.Key2)
	env.settle()
	if cell1.occludedSuspended || cell1.pl.vp == nil || !cell1.pl.vp.Playing() {
		t.Fatalf("unmuting occluded cell via solo audio did not resume stream: occSusp=%v vp=%v", cell1.occludedSuspended, cell1.pl.vp)
	}
}

func TestMyLiveCrossModeSplitCookieAuthAndCompanion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	cfgRoot, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(cfgRoot, "Douyin")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}

	env := newMyLiveTestEnv(t)
	env.a.settingsFile = filepath.Join(profileDir, "settings.json")
	env.a.switchMode(modeLive)
	env.settle()

	// 1. Cookie import & logout persistence for Huya and Douyu.
	env.a.liveImportCookieText(livepkg.PlatformHuya, "yyuid=123456; udb_biztoken=tok_hy")
	env.a.liveImportCookieText(livepkg.PlatformDouyu, "acf_uid=98765; acf_auth=tok_dy")
	if !env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformHuya) || !env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformDouyu) {
		t.Fatal("expected Huya and Douyu logged in after cookie import")
	}
	if !strings.Contains(env.a.ml.huyaCookies(), "yyuid=123456") || !strings.Contains(env.a.ml.douyuCookies(), "acf_auth=tok_dy") {
		t.Fatalf("cookie getters mismatch: hy=%q dy=%q", env.a.ml.huyaCookies(), env.a.ml.douyuCookies())
	}

	// Add a followed channel so live-follows.json exists on disk alongside huya-cookies.json and douyu-cookies.json.
	_, _, err = env.a.ml.follows.Add(livepkg.Channel{
		Platform: livepkg.PlatformHuya,
		RoomID:   "660000",
		Name:     "LPL官方",
		Group:    "LOL",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Companion export includes Douyin/live-follows.json (PartConfig) and huya/douyu cookies (PartSessions).
	exp, err := companionExport(context.Background(), []string{companion.PartConfig, companion.PartSessions})
	if err != nil {
		t.Fatal(err)
	}
	gotPaths := make([]string, 0, len(exp.Files))
	for _, f := range exp.Files {
		gotPaths = append(gotPaths, f.Path)
	}
	for _, want := range []string{"Douyin/live-follows.json", "Douyin/huya-cookies.json", "Douyin/douyu-cookies.json"} {
		if !slices.Contains(gotPaths, want) {
			t.Fatalf("companionExport missing %q; got %v", want, gotPaths)
		}
	}

	// Logout Huya removes huya-cookies.json.
	env.a.liveLogoutPlatform(livepkg.PlatformHuya)
	if env.a.livePlatformLoggedIn(env.a.ml, livepkg.PlatformHuya) || localFileExists(env.a.liveCookiePath(livepkg.PlatformHuya)) {
		t.Fatal("Huya cookie logout did not clear state and file")
	}

	// 3. Cross-mode split.go: pin playing MyLive to side pane while MyFanqie runs in main pane!
	env.backend.plans["douyu:9999"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformDouyu,
		RoomID:   "9999",
		Title:    "CS2 Major 决赛",
		Anchor:   "玩机器",
		State:    livepkg.StateLive,
		FlvURL:   "https://cdn.example.com/douyu/9999.flv",
	}
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformDouyu, "9999", "CS2 Major 决赛", "玩机器", "", "")
	env.settle()
	env.a.splitOpen() // pins playing modeLive to side pane and returns main pane to previous mode
	env.a.switchMode(modeFanqie)
	env.settle()

	if !env.a.split.on || env.a.split.side != modeLive || env.a.mode != modeFanqie {
		t.Fatalf("cross-mode split mismatch: on=%v side=%v main=%v", env.a.split.on, env.a.split.side, env.a.mode)
	}
	sp, ok := env.a.sidePlayback()
	if !ok || !sp.live || sp.vp == nil || !strings.Contains(sp.title, "玩机器") {
		t.Fatalf("sidePlayback for modeLive = (ok=%v live=%v vp=%v title=%q)", ok, sp.live, sp.vp, sp.title)
	}
}

func TestMyLiveWebDAVFollowsRoundTrip(t *testing.T) {
	t.Parallel()
	dav := &fakeDAV{dirs: map[string]bool{"/dav/": true}, files: map[string][]byte{}}
	srv := httptest.NewServer(dav)
	defer srv.Close()
	ctx := context.Background()

	// Source machine writes live-follows.json and uploads WebDAV bundle.
	src := settingsApp(t, `{"autoNext":true}`)
	src.backup.dav = webdavConfig{URL: srv.URL + "/dav/MyDouyin", User: "me", Password: "dav-pass"}
	srcStore, err := livepkg.NewFollowStore(src.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := srcStore.SetCustomGroups([]string{"赛事"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srcStore.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "660000", Name: "LPL赛事", Group: "赛事"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srcStore.Add(livepkg.Channel{Platform: livepkg.PlatformBili, RoomID: "6", Name: "哔哩直播", Group: "综合"}); err != nil {
		t.Fatal(err)
	}

	bundle, err := src.webdavBackupBundle(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.liveFollows) == 0 || src.ml != nil {
		t.Fatalf("expected liveFollows payload without passive ensureLive: len=%d ml=%v", len(bundle.liveFollows), src.ml)
	}
	client := davClient{cfg: src.backup.dav, http: srv.Client()}
	if err := client.uploadBundle(ctx, bundle); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	_, uploaded := dav.files["/dav/MyDouyin/"+webdavLiveFollowsName]
	dav.mu.Unlock()
	if !uploaded {
		t.Fatalf("WebDAV server missing %s", webdavLiveFollowsName)
	}

	// Destination machine already has a local Douyu subscription + duplicate Huya subscription; restore merges additively!
	dst := settingsApp(t, `{"autoNext":false}`)
	dstStore, err := livepkg.NewFollowStore(dst.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dstStore.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "9999", Name: "本地斗鱼", Group: "娱乐"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dstStore.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "660000", Name: "本地LPL备注", Group: "LOL", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}

	downloaded, err := client.downloadBundle(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasSiblings, err := dst.restoreWebDAVBundle(downloaded); err != nil || !hasSiblings || dst.ml != nil {
		t.Fatalf("restoreWebDAVBundle: hasSiblings=%v ml=%v err=%v", hasSiblings, dst.ml, err)
	}

	mergedStore, err := livepkg.NewFollowStore(dst.liveFollowsPath())
	if err != nil {
		t.Fatal(err)
	}
	got := mergedStore.List()
	if len(got) != 3 {
		t.Fatalf("merged follows count = %d, want 3 (local douyu + deduped huya + cloud bili): %+v", len(got), got)
	}
	if !slices.Contains(mergedStore.CustomGroups(), "赛事") {
		t.Fatalf("merged custom groups missing 赛事: %v", mergedStore.CustomGroups())
	}
}

func TestMyLivePorcelainLogoAndMediaClientNoBodyTimeout(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(liveLogoPNG))
	if err != nil {
		t.Fatalf("decode liveLogoPNG: %v", err)
	}
	for _, pt := range [][2]int{{14, 14}, {114, 114}, {64, 10}, {64, 118}} {
		r, g, b, a := img.At(pt[0], pt[1]).RGBA()
		r8, g8, b8, a8 := r>>8, g>>8, b>>8, a>>8
		if a8 < 240 || r8 < 200 || g8 < 208 || b8 < 220 {
			t.Fatalf("liveLogoPNG cushion pixel (%d,%d) = rgba(%d,%d,%d,%d), want porcelain-white squircle base", pt[0], pt[1], r8, g8, b8, a8)
		}
	}

	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml
	if l.mediaClient == nil || l.mediaClient.Timeout != 0 {
		t.Fatalf("mediaClient.Timeout = %v, want 0 (unbounded streaming body)", l.mediaClient)
	}
	if l.httpClient == nil || l.httpClient.Timeout != 12*time.Second {
		t.Fatalf("httpClient.Timeout = %v, want 12s", l.httpClient)
	}

	env.a.livePlayChannelInSlot(0, livepkg.Channel{
		Platform: livepkg.PlatformDouyu,
		RoomID:   "6135669",
		Name:     "甜星kitty",
	})
	env.settle()
	if !l.cells[0].wsOnline || l.cells[0].wsStatusTxt != "弹幕已连接" {
		t.Fatalf("slot 0 danmaku status = (online=%v, txt=%q), want (true, 弹幕已连接)", l.cells[0].wsOnline, l.cells[0].wsStatusTxt)
	}
}

func TestMyLiveCrossPlatformSearchAndSubscribe(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.searchResults = []livepkg.SearchRoom{
		{Platform: livepkg.PlatformHuya, RoomID: "660000", Anchor: "英雄联盟赛事", Title: "LPL 总决赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "180万"},
		{Platform: livepkg.PlatformDouyu, RoomID: "288016", Anchor: "英雄联盟官方赛事", Title: "LPL 二路解说", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "96万"},
		{Platform: livepkg.PlatformBili, RoomID: "7734200", Anchor: "哔哩哔哩英雄联盟赛事", Title: "4K 原画直播", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "64万"},
		{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Anchor: "抖音英雄联盟", Title: "峡谷之巅冲分", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "25万"},
	}

	env.a.switchMode(modeLive)
	env.settle()

	l := env.a.ml
	l.rawInput = "英雄联盟"
	env.a.liveSubmitInput()
	env.settle()

	if !l.discoverOpen || l.discoverBusy || len(l.discoverResults) != 4 {
		t.Fatalf("cross-platform search state: open=%v busy=%v results=%d", l.discoverOpen, l.discoverBusy, len(l.discoverResults))
	}

	// Subscribe to the Bilibili result and play the Douyu result.
	env.a.liveSubscribeSearchRoom(l.discoverResults[2])
	env.settle()
	if len(l.follows.List()) != 1 || l.follows.List()[0].Platform != livepkg.PlatformBili {
		t.Fatalf("follows after subscribe = %+v, want bilibili:7734200", l.follows.List())
	}

	env.a.livePlayChannelInSlot(0, livepkg.Channel{
		Platform: l.discoverResults[1].Platform,
		RoomID:   l.discoverResults[1].RoomID,
		Name:     l.discoverResults[1].Anchor,
	})
	env.settle()
	if l.cells[0].platform != livepkg.PlatformDouyu || l.cells[0].roomID != "288016" {
		t.Fatalf("slot 0 after clicking search result = %s:%s, want douyu:288016", l.cells[0].platform, l.cells[0].roomID)
	}

	if err := env.tt.Click("返回订阅"); err != nil {
		t.Fatalf("click 返回订阅: %v", err)
	}
	env.settle()
	if l.discoverOpen {
		t.Fatal("discoverOpen remained true after clicking 返回订阅")
	}
}

func TestMyLiveDragToZoneAutoPartitioning(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()

	chHuya := livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "441195", Name: "胖炸"}
	dDouyu := liveChanDrag{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty"}
	dBili := liveChanDrag{Platform: livepkg.PlatformBili, RoomID: "34348", Name: "棉花大哥哥"}
	dDouyin := liveChanDrag{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Name: "妖怪金手指"}

	l := env.a.ml
	env.a.livePlayChannelInSlot(0, chHuya)
	env.settle()

	// 1x1 -> drag right half -> auto-splits into 1x2 with Huya left, Douyu right.
	env.a.liveApplyDrop(liveDropSplitRight, dDouyu)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "441195" || l.cells[1].roomID != "6135669" {
		t.Fatalf("after right split drop: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}

	// 1x2 -> drag 1+2 zone -> auto-expands into 1+2 with Bili in slot 2.
	env.a.liveApplyDrop(liveDropSub1Plus2, dBili)
	env.settle()
	if l.layout != liveLayout1Plus2 || l.cells[2].roomID != "34348" {
		t.Fatalf("after 1+2 drop: layout=%s c2=%s", l.layout, l.cells[2].roomID)
	}

	// 1+2 -> drag 4th quadrant -> auto-expands into 2x2 with Douyin in slot 3.
	env.a.liveApplyDrop(liveDropSlot3, dDouyin)
	env.settle()
	if l.layout != liveLayout2x2 || l.cells[3].roomID != "208346497254" {
		t.Fatalf("after 2x2 drop: layout=%s c3=%s", l.layout, l.cells[3].roomID)
	}

	// Reset to 1x1 with Huya, add Douyu to sidebar follows, and verify a REAL pointer drag from sidebar into the right split zone!
	env.a.liveSetLayout(liveLayout1x1)
	env.a.livePlayChannelInSlot(0, chHuya)
	if _, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty", RemarkLocked: true}); err != nil {
		t.Fatal(err)
	}
	env.settle()

	dragOver(t, env.tt, "甜星kitty", 920, 260)
	if !l.drag.on {
		t.Fatal("expected l.drag.on == true while dragging channel over stage")
	}
	rZone, ok := env.tt.Find("右半屏分屏")
	if !ok {
		t.Fatalf("expected 右半屏分屏 drop zone during drag; texts=%q", env.tt.Texts())
	}
	zx, zy := rZone.X+rZone.W/2, rZone.Y+rZone.H/2
	env.tt.Move(zx, zy)
	env.tt.Frame()
	dropAt(env.tt, zx, zy)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "441195" || l.cells[1].roomID != "6135669" {
		t.Fatalf("after real pointer drag onto 右半屏分屏: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}

	// Also verify left-split shifts slot 0 to slot 1.
	env.a.liveSetLayout(liveLayout1x1)
	env.a.livePlayChannelInSlot(0, chHuya)
	env.settle()
	env.a.liveApplyDrop(liveDropSplitLeft, dDouyu)
	env.settle()
	if l.layout != liveLayout1x2 || l.cells[0].roomID != "6135669" || l.cells[1].roomID != "441195" {
		t.Fatalf("after left split drop: layout=%s c0=%s c1=%s", l.layout, l.cells[0].roomID, l.cells[1].roomID)
	}
}

func TestMyLiveTwoColumnQRFirstAuthDialog(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()

	env.a.liveOpenAuthDialog(livepkg.PlatformHuya)
	env.settle()
	l := env.a.ml
	if !l.auth.open || l.auth.platform != livepkg.PlatformHuya {
		t.Fatalf("auth dialog state = (open=%v, plat=%s), want (true, huya)", l.auth.open, l.auth.platform)
	}

	// Switch across platforms in the left rail.
	for _, label := range []string{"斗鱼", "B站", "抖音", "虎牙"} {
		if err := env.tt.Click(label); err != nil {
			t.Fatalf("click left rail %s: %v", label, err)
		}
		env.settle()
	}
	if l.auth.platform != livepkg.PlatformHuya {
		t.Fatalf("auth platform = %s, want huya", l.auth.platform)
	}

	if err := env.tt.Click("粘贴 Cookie"); err != nil {
		t.Fatalf("click 粘贴 Cookie: %v", err)
	}
	env.settle()
	if !l.auth.pasteOpen {
		t.Fatal("pasteOpen should be true after clicking 粘贴 Cookie")
	}
	if err := env.tt.Click("返回扫码"); err != nil {
		t.Fatalf("click 返回扫码: %v", err)
	}
	env.settle()
	if l.auth.pasteOpen {
		t.Fatal("pasteOpen should be false after clicking 返回扫码")
	}
}

func TestMyLiveInlineEditBoundsUnifiedFilterAndBrandMenuKeepsVideo(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	ch1, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Name: "甜星kitty", Group: "娱乐", RemarkLocked: true, GroupLocked: true})
	if err != nil {
		t.Fatal(err)
	}
	ch2, _, err := l.follows.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "441195", Name: "胖炸", Group: "LOL", RemarkLocked: true, GroupLocked: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unified single search bar filters subscribed channels live without a second input box.
	l.rawInput = "胖炸"
	env.tt.Frame()
	filtered := l.filteredChannels()
	if len(filtered) != 1 || filtered[0].ID != ch2.ID {
		t.Fatalf("unified rawInput live filter = %+v, want only 胖炸", filtered)
	}
	l.rawInput = ""
	env.tt.Frame()

	// 2. Inline channel edit card stays strictly inside the 288px left sidebar without right-edge overflow.
	l.editingChanID = ch1.ID
	l.editingChanName = ch1.Name
	l.editingChanGroup = ch1.Group
	env.tt.Frame()
	for _, btnLabel := range []string{"取消", "保存"} {
		r, ok := env.tt.Find(btnLabel)
		if !ok {
			t.Fatalf("missing %s button in inline channel edit card", btnLabel)
		}
		if r.X < 0 || r.X+r.W > 280 {
			t.Fatalf("inline edit button %s overflowed sidebar bounds: rect=%+v (sidebar width=288)", btnLabel, r)
		}
	}
	if err := env.tt.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	env.tt.Frame()
	if l.editingChanID != "" {
		t.Fatal("editingChanID should clear on 取消")
	}

	// 3. Opening top-left mode dropdown (brandMenuOpen) MUST NOT blank active video surfaces!
	env.a.liveSetLayout(liveLayout1x2)
	env.a.livePlayChannelInSlot(0, ch1)
	env.a.livePlayChannelInSlot(1, ch2)
	env.settle()

	env.a.brandMenuOpen = true
	env.tt.Frame()
	if l.cells[0].surface.off || l.cells[1].surface.off {
		t.Fatalf("brandMenuOpen blanked live video surfaces: c0.off=%v c1.off=%v", l.cells[0].surface.off, l.cells[1].surface.off)
	}
}

func TestMyLiveEnglishKeywordSearchesDouyinAndSurfacesVerifyNotice(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.backend.searchResults = []livepkg.SearchRoom{
		{Platform: livepkg.PlatformHuya, RoomID: "31203728", Anchor: "IShowSpeed", Title: "IShowSpeed", State: livepkg.StateOffline},
	}
	env.backend.searchErr = dy.ErrVerify

	env.a.switchMode(modeLive)
	env.settle()
	l := env.a.ml

	// Even with PlatformDouyin filter selected, typing "ishowspeed" must run Search (not open a bogus douyin:ishowspeed room!).
	l.platformFilter = livepkg.PlatformDouyin
	l.rawInput = "ishowspeed"
	env.a.liveSubmitInput()
	env.settle()
	if l.cells[0].hasRoom() || l.pendingRoomID != "" {
		t.Fatalf("ishowspeed was misclassified as a room ID: cell0=%s:%s pending=%q", l.cells[0].platform, l.cells[0].roomID, l.pendingRoomID)
	}
	if !l.discoverOpen || !l.discoverNeedVerify || !env.tt.HasText("抖音搜索需完成安全验证") {
		t.Fatalf("expected Douyin verify notice in discover shelf: open=%v needVerify=%v texts=%q", l.discoverOpen, l.discoverNeedVerify, env.tt.Texts())
	}

	// Once Douyin verification passes, re-running search displays IShowSpeed's live Douyin room first!
	l.platformFilter = ""
	env.backend.searchErr = nil
	env.backend.searchResults = append(env.backend.searchResults, livepkg.SearchRoom{
		Platform: livepkg.PlatformDouyin,
		RoomID:   "882910334411",
		Anchor:   "IShowSpeed甲亢哥",
		Title:    "IShowSpeed China Tour Live",
		State:    livepkg.StateLive,
	})
	env.a.liveRunSearch("ishowspeed")
	env.settle()
	if l.discoverNeedVerify || len(l.discoverResults) != 2 {
		t.Fatalf("after verification: needVerify=%v results=%+v", l.discoverNeedVerify, l.discoverResults)
	}
}

func makeLiveStagePoster(hexBg1, hexBg2 string) ([]byte, error) {
	parseHex := func(h string) (uint8, uint8, uint8) {
		var r, g, b uint8
		fmt.Sscanf(strings.TrimPrefix(h, "#"), "%02x%02x%02x", &r, &g, &b)
		return r, g, b
	}
	r1, g1, b1 := parseHex(hexBg1)
	r2, g2, b2 := parseHex(hexBg2)
	const w, h = 640, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		fy := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			fx := float64(x) / float64(w)
			t := fx*0.55 + fy*0.45
			// Subtle broadcast stage spotlight & grid accent
			dx, dy := fx-0.48, fy-0.42
			spot := max(0.0, 1.0-(dx*dx+dy*dy)*2.8) * 0.28
			grid := 1.0
			if x%64 == 0 || y%64 == 0 {
				grid = 1.12
			}
			cr := min(255.0, (float64(r1)*(1-t)+float64(r2)*t+spot*90)*grid)
			cg := min(255.0, (float64(g1)*(1-t)+float64(g2)*t+spot*90)*grid)
			cb := min(255.0, (float64(b1)*(1-t)+float64(b2)*t+spot*110)*grid)
			img.SetRGBA(x, y, color.RGBA{R: uint8(cr), G: uint8(cg), B: uint8(cb), A: 255})
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

func TestMyLiveQuadScreenshot(t *testing.T) {
	outPath := os.Getenv("MYLIVE_SHOT")
	if outPath == "" {
		t.Skip("MYLIVE_SHOT not set")
	}

	env := newMyLiveTestEnv(t)
	env.a.now = nil // use real ui.Tester clock so danmakuLayer's frame-late compensation aligns seamlessly
	env.a.orbit.theme = "dark"
	env.a.switchMode(modeLive)
	env.a.liveSetLayout(liveLayout2x2)

	pics := make(chan func(), 64)
	env.a.ml.img = newImages(func(u string) ([]byte, error) {
		c1, c2, ok := strings.Cut(strings.TrimPrefix(u, "stage:"), ":")
		if !ok {
			c1, c2 = "#1e293b", "#0f172a"
		}
		return makeLiveStagePoster(c1, c2)
	}, func(fn func()) { pics <- fn })

	seed := []struct {
		plat     livepkg.Platform
		roomID   string
		name     string
		title    string
		category string
		group    string
		cover    string
		state    livepkg.LiveState
		pinned   bool
	}{
		{livepkg.PlatformHuya, "660000", "LPL英雄联盟赛事", "2026 LPL 夏季总决赛 BLG vs TES", "英雄联盟", "LOL", "stage:#2b1c10:#0f172a", livepkg.StateLive, true},
		{livepkg.PlatformDouyu, "6657", "玩机器Machine", "CS2 Major 决赛二路解说 纯净原画", "CS2", "综合", "stage:#2a1520:#111827", livepkg.StateLive, true},
		{livepkg.PlatformBili, "22637261", "A-SOUL官方直播", "周末3D演唱会 蓝光杜比直连", "虚拟主播", "娱乐", "stage:#261733:#0f172a", livepkg.StateLive, false},
		{livepkg.PlatformDouyin, "800188", "环球自驾探险", "冰岛极光环岛自驾 Day 14", "户外旅行", "户外", "stage:#0f292e:#0b1320", livepkg.StateLive, false},
		{livepkg.PlatformHuya, "991111", "王者荣耀KPL", "KPL 春季赛重播精选", "王者荣耀", "王者", "stage:#1e293b:#0f172a", livepkg.StateReplay, false},
		{livepkg.PlatformBili, "7734200", "独立游戏茶话会", "今晚八点黑神话连播", "单机游戏", "综合", "stage:#1e293b:#0f172a", livepkg.StateOffline, false},
	}

	var added []livepkg.Channel
	for _, s := range seed {
		k := string(s.plat) + ":" + s.roomID
		env.backend.statuses[k] = livepkg.RoomStatus{
			Platform:  s.plat,
			RoomID:    s.roomID,
			Title:     s.title,
			Anchor:    s.name,
			Category:  s.category,
			Cover:     s.cover,
			State:     s.state,
			CheckedAt: env.clock,
		}
		env.backend.plans[k] = livepkg.StreamPlan{
			Platform: s.plat,
			RoomID:   s.roomID,
			Title:    s.title,
			Anchor:   s.name,
			Category: s.category,
			State:    s.state,
			FlvURL:   fmt.Sprintf("https://cdn.example.com/%s/%s.flv", s.plat, s.roomID),
			Qualities: []livepkg.Quality{
				{ID: "0", Label: "原画 10M", Active: true},
				{ID: "4000", Label: "蓝光 4M"},
			},
			Lines: []livepkg.Line{
				{ID: "tx", Label: "主线 TX", Active: true},
				{ID: "hw", Label: "备线 HW"},
			},
		}
		ch, _, err := env.a.ml.follows.Add(livepkg.Channel{
			Platform:     s.plat,
			RoomID:       s.roomID,
			Name:         s.name,
			Group:        s.group,
			Pinned:       s.pinned,
			RemarkLocked: true,
			GroupLocked:  true,
		})
		if err != nil {
			t.Fatal(err)
		}
		added = append(added, ch)
	}

	env.a.liveRefreshStatuses()
	env.settle()

	for i := range 4 {
		env.a.livePlayChannelInSlot(i, added[i])
	}
	env.a.ml.soloSlot = 0
	env.a.ml.focusedSlot = 2
	env.a.ml.chatOpen = true
	env.backend.canSend[livepkg.PlatformBili] = true
	env.settle()

	// Feed vivid colored flying danmaku bullets across all 4 live cells.
	sampleDMs := [4][]livepkg.DanmakuMsg{
		{
			{User: "召唤师1号", Text: "这波团战拉满了！！", Color: 0xffffff, Mode: 1},
			{User: "峡谷先锋", Text: "BLG 冲冲冲！纯净流零延迟", Color: 0xffb020, Mode: 1},
		},
		{
			{User: "茄子", Text: "Nice shot! 666666", Color: 0x38bdf8, Mode: 1},
			{User: "Major观众", Text: "四开看比赛太爽了", Color: 0xffffff, Mode: 1},
		},
		{
			{User: "嘉心糖", Text: "舞台灯光效果绝美 ✨", Color: 0xfb7299, Mode: 1},
			{User: "高能舰长", Text: "[SC ¥50] 全场欢呼！", Color: 0xfbbf24, Mode: 5, SuperChat: true, Price: 50},
		},
		{
			{User: "旅行家", Text: "极光太震撼了！！", Color: 0x34d399, Mode: 1},
		},
	}
	for slotIdx, list := range sampleDMs {
		for _, m := range list {
			env.a.liveHandleCellDanmaku(slotIdx, m)
		}
	}

	// Drain cover image decodes and advance Tester clock 1.8s so scrolling colored danmaku fly across all 4 cells.
	for range 12 {
		env.tt.Advance(150 * time.Millisecond)
		env.tt.Frame()
	drainPics:
		for {
			select {
			case fn := <-pics:
				fn()
			default:
				break drainPics
			}
		}
	}
	env.tt.Frame()

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, env.tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if editPath := os.Getenv("MYLIVE_EDIT_SHOT"); editPath != "" {
		env.a.ml.editingChanID = added[0].ID
		env.a.ml.editingChanName = added[0].Name
		env.a.ml.editingChanGroup = added[0].Group
		env.tt.Frame()
		var ebuf bytes.Buffer
		if err := png.Encode(&ebuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(editPath, ebuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.ml.editingChanID = ""
		env.tt.Frame()
	}

	if menuPath := os.Getenv("MYLIVE_MENU_SHOT"); menuPath != "" {
		env.a.brandMenuOpen = true
		env.tt.Frame()
		var mbuf bytes.Buffer
		if err := png.Encode(&mbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(menuPath, mbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.brandMenuOpen = false
		env.tt.Frame()
	}

	if loginPath := os.Getenv("MYLIVE_LOGIN_SHOT"); loginPath != "" {
		env.a.ml.douyuLoggedIn = true
		env.a.liveOpenAuthDialog(livepkg.PlatformHuya)
		// Generate a crisp deterministic 21x21 QR-like bitmap so the QR card renders faithfully in headless mode.
		const qrN = 180
		qrImg := image.NewRGBA(image.Rect(0, 0, qrN, qrN))
		for y := range qrN {
			for x := range qrN {
				qrImg.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
		const mod = 6 // 25x25 modules * 6px = 150px centered in 180x180
		const off = 15
		isFinder := func(mx, my, ox, oy int) (bool, bool) {
			dx, dy := mx-ox, my-oy
			if dx < 0 || dx >= 7 || dy < 0 || dy >= 7 {
				return false, false
			}
			on := dx == 0 || dx == 6 || dy == 0 || dy == 6 || (dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4)
			return true, on
		}
		for my := range 25 {
			for mx := range 25 {
				in1, on1 := isFinder(mx, my, 0, 0)
				in2, on2 := isFinder(mx, my, 18, 0)
				in3, on3 := isFinder(mx, my, 0, 18)
				dark := false
				switch {
				case in1:
					dark = on1
				case in2:
					dark = on2
				case in3:
					dark = on3
				case (mx < 8 && my < 8) || (mx >= 17 && my < 8) || (mx < 8 && my >= 17):
					dark = false
				default:
					dark = ((mx*17 + my*31 + (mx^my)*7) % 11) < 5
				}
				if dark {
					for py := range mod {
						for px := range mod {
							qrImg.SetRGBA(off+mx*mod+px, off+my*mod+py, color.RGBA{17, 24, 39, 255})
						}
					}
				}
			}
		}
		var qrBuf bytes.Buffer
		if err := png.Encode(&qrBuf, qrImg); err != nil {
			t.Fatal(err)
		}
		bmp, err := ui.DecodeBitmap(qrBuf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		env.a.ml.auth.qrBmp = bmp
		env.a.ml.auth.errMsg = ""
		env.tt.Frame()
		env.tt.Frame()

		var lbuf bytes.Buffer
		if err := png.Encode(&lbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loginPath, lbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		env.a.liveCloseAuthDialog()
	}

	if searchPath := os.Getenv("MYLIVE_SEARCH_SHOT"); searchPath != "" {
		env.backend.searchResults = []livepkg.SearchRoom{
			{Platform: livepkg.PlatformHuya, RoomID: "660000", Anchor: "LPL英雄联盟赛事", Title: "2026 LPL 夏季总决赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "182.4万"},
			{Platform: livepkg.PlatformDouyu, RoomID: "6135669", Anchor: "甜星kitty", Title: "新人主播第7天 英雄联盟水友赛", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "14.8万"},
			{Platform: livepkg.PlatformBili, RoomID: "34348", Anchor: "棉花大哥哥", Title: "英雄联盟深夜高分局教学 蓝光60帧", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "32.1万"},
			{Platform: livepkg.PlatformDouyin, RoomID: "208346497254", Anchor: "妖怪金手指-小平", Title: "英雄联盟冲刺国服第一 纯净流", Category: "英雄联盟", State: livepkg.StateLive, OnlineText: "8.6万"},
		}
		env.a.ml.rawInput = "英雄联盟"
		env.a.liveSubmitInput()
		env.settle()
		env.a.ml.chatOpen = false
		env.a.liveSetLayout(liveLayout1x1)
		env.tt.Frame()
		// Real pointer drag from "甜星kitty" search result onto the right-split spatial drop zone!
		dragOver(t, env.tt, "甜星kitty", 1120, 260)
		if rZone, ok := env.tt.Find("右半屏分屏"); ok {
			env.tt.Move(rZone.X+rZone.W/2, rZone.Y+rZone.H/2)
			env.tt.Frame()
		}

		var sbuf bytes.Buffer
		if err := png.Encode(&sbuf, env.tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(searchPath, sbuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMyLiveVolumeBoost300AndNoHeadroomCut(t *testing.T) {
	env := newMyLiveTestEnv(t)
	// Ensure global loudness norm is ON (the default) to prove MyLive streams
	// are never attenuated by ScalarLeveler's -6 dB metadata-less headroom cut.
	prevNorm := loudnessNormNow.Swap(true)
	t.Cleanup(func() { loudnessNormNow.Store(prevNorm) })

	var capturedOpts []media.StreamOptions
	origOpen := env.a.openLiveStream
	env.a.openLiveStream = func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
		capturedOpts = append(capturedOpts, opts)
		return origOpen(ctx, rawURL, opts, native)
	}

	env.a.switchMode(modeLive)
	env.settle()
	env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "测试音量放大", "主播甲", "")
	env.settle()

	if len(capturedOpts) == 0 {
		t.Fatal("expected stream open call")
	}
	if capturedOpts[0].LoudnessNorm {
		t.Fatalf("MyLive stream opened with LoudnessNorm=true; want false to avoid -6 dB cut")
	}

	fp := env.opened[len(env.opened)-1]
	getVol := func() float64 {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return fp.volume
	}

	// Default 100% passes full 1.0 gain without attenuation.
	if got := getVol(); got != 1.0 {
		t.Fatalf("default player volume = %v, want 1.0", got)
	}

	// Nudge up past 100% up to 300% ceiling.
	for range 25 {
		env.a.liveNudgeCellVolume(0, 0.1)
	}
	if env.a.ml.cells[0].volume != 3.0 {
		t.Fatalf("cell volume after +250%% nudge = %v, want 3.0", env.a.ml.cells[0].volume)
	}
	if got := getVol(); got != 3.0 {
		t.Fatalf("player volume at 300%% = %v, want 3.0", got)
	}
	env.tt.Move(650, 700)
	env.settle()
	mute, found := env.tt.Find("静音")
	fit, ok := env.tt.Find("铺满去黑边")
	if !ok {
		fit, ok = env.tt.Find("适应画面")
	}
	pause, playing := env.tt.Find("暂停播放")
	if !found || !ok || !playing || mute.X < (pause.X+fit.X)/2 || mute.X+mute.W > fit.X || fit.X-mute.X-mute.W > 8 || mute.Y+mute.H/2 != pause.Y+pause.H/2 {
		t.Fatalf("volume must be just before fit on the right: mute=%v fit=%v play=%v", mute, fit, pause)
	}
	shot(t, env.tt, "live-bar.png")
	env.tt.Move(mute.X+mute.W/2, mute.Y+mute.H/2)
	env.tt.Frame()
	if _, ok := env.tt.Find("300%"); !ok {
		t.Fatal("expected 300% on hover")
	}

	// Lower global pane gain to 40% (0.4): at 250% cell boost, effective gain
	// reaches full 1.0 (0.4 * 2.5 = 1.0), proving >100% slider directly boosts
	// live streams even when global/system app volume is kept low.
	env.a.setVolume(0.4, false)
	env.a.ml.cells[0].volume = 2.5
	env.a.liveApplyVolume()
	if got := getVol(); got < 0.99 || got > 1.01 {
		t.Fatalf("effective gain at 40%% app * 250%% cell = %v, want 1.0", got)
	}

	// Mute and unmute preserves boosted volume (250%), not clobbered back to 100%.
	env.a.setVolume(1.0, false)
	env.tt.Frame()
	if err := env.tt.Click("静音"); err != nil {
		t.Fatal(err)
	}
	env.tt.Frame()
	if !fp.Playing() || env.a.ml.cells[0].paused || fp.muted {
		t.Fatal("mute must silence audio without triggering the engine's reduced-motion pause")
	}
	if !fp.isMuted() || getVol() != 0 {
		t.Fatalf("muted state mismatch: muted=%v vol=%v", fp.isMuted(), getVol())
	}
	if err := env.tt.Click("取消静音"); err != nil {
		t.Fatal(err)
	}
	env.tt.Frame()
	if fp.isMuted() || env.a.ml.cells[0].volume != 2.5 || getVol() != 2.5 {
		t.Fatalf("unmute did not restore 250%%: muted=%v cellVol=%v playerVol=%v", fp.isMuted(), env.a.ml.cells[0].volume, getVol())
	}

	env.tt.Advance(time.Second)
	env.tt.Frame()
	slider, ok := env.tt.Find("画面音量")
	if !ok || slider.H <= slider.W || slider.Y+slider.H > mute.Y {
		t.Fatalf("expected a vertical slider above the speaker, got %v", slider)
	}
	shot(t, env.tt, "live-volume.png")
	x := slider.X + slider.W/2
	env.tt.Move(x, slider.Y+slider.H/2)
	env.tt.ClickAt(x, slider.Y+slider.H/2)
	env.tt.Frame()
	if got := getVol(); got != 1.5 {
		t.Fatalf("halfway up the slider: got %v, want 150%%", got)
	}
	if err := env.tt.Click("重置为 100%"); err != nil {
		t.Fatalf("click 100%% reset: %v", err)
	}
	if env.a.ml.cells[0].volume != 1.0 || getVol() != 1.0 {
		t.Fatalf("after reset: cellVol=%v playerVol=%v, want 1.0", env.a.ml.cells[0].volume, getVol())
	}

	// Nudge down to 0% clamps cleanly and never goes negative.
	for range 15 {
		env.a.liveNudgeCellVolume(0, -0.1)
	}
	if env.a.ml.cells[0].volume != 0 || getVol() != 0 {
		t.Fatalf("floor clamp failed: cellVol=%v playerVol=%v", env.a.ml.cells[0].volume, getVol())
	}
}

func TestMyLiveFullscreenSingleAndMultiRoom(t *testing.T) {
	t.Run("single_huya_room_1x1", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		env.a.switchMode(modeLive)
		env.a.liveSetLayout(liveLayout1x1)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "虎牙单屏全屏测试", "虎牙主播", "")
		env.settle()

		// Outer chrome is visible before entering fullscreen.
		if _, ok := env.tt.Find("收起订阅栏"); !ok {
			t.Fatal("expected sidebar toggle in normal mode")
		}

		// 1. Click cell header 全屏 button -> enters OS fullscreen and hides outer chrome.
		if err := env.tt.Click("全屏"); err != nil {
			t.Fatalf("click 全屏 button in 1x1: %v", err)
		}
		env.tt.Frame()
		if !env.a.fullScreen() || !env.a.theater {
			t.Fatalf("after clicking 全屏: fullScreen=%v theater=%v, want true/true", env.a.fullScreen(), env.a.theater)
		}
		if _, ok := env.tt.Find("收起订阅栏"); ok {
			t.Fatal("sidebar toggle should be hidden in fullscreen")
		}
		if _, ok := env.tt.Find("全局静音"); ok {
			t.Fatal("topbar should be hidden in fullscreen")
		}
		exitBtn, ok := env.tt.Find("退出全屏")
		if !ok {
			t.Fatal("expected floating 退出全屏 button on entering fullscreen")
		}
		if exitBtn.Y > 44 {
			t.Fatalf("expected floating header 退出全屏 near top edge, got rect=%+v", exitBtn)
		}

		// Move pointer to middle of video and wait >2.5s so floating header auto-hides.
		env.tt.Move(640, 360)
		env.tt.Frame()
		env.advance(3 * time.Second)
		if _, ok := env.tt.Find("退出全屏"); ok {
			t.Fatal("expected floating header to auto-hide after idle timeout in fullscreen")
		}

		// Hover near top edge -> floating header reappears with 退出全屏 and clicking it exits.
		env.tt.Move(640, 12)
		env.tt.Frame()
		env.advance(250 * time.Millisecond)
		if err := env.tt.Click("退出全屏"); err != nil {
			t.Fatalf("click floating 退出全屏: %v", err)
		}
		env.tt.Frame()
		if env.a.fullScreen() || env.a.theater {
			t.Fatalf("after clicking 退出全屏: fullScreen=%v theater=%v, want false/false", env.a.fullScreen(), env.a.theater)
		}
		if _, ok := env.tt.Find("收起订阅栏"); !ok {
			t.Fatal("expected outer chrome restored after exiting fullscreen")
		}

		// 2. Double-click video stage in 1x1 toggles OS fullscreen on and off.
		env.tt.ClickAt(760, 360)
		env.tt.ClickAt(760, 360)
		env.tt.Frame()
		if !env.a.fullScreen() || !env.a.theater {
			t.Fatalf("double-click stage enter: fullScreen=%v theater=%v, want true/true", env.a.fullScreen(), env.a.theater)
		}
		env.tt.ClickAt(640, 360)
		env.tt.ClickAt(640, 360)
		env.tt.Frame()
		if env.a.fullScreen() || env.a.theater {
			t.Fatalf("double-click stage exit: fullScreen=%v theater=%v, want false/false", env.a.fullScreen(), env.a.theater)
		}

		// 3. F shortcut enters fullscreen, Esc exits cleanly.
		env.tt.Key(0, ui.KeyF)
		env.tt.Frame()
		if !env.a.fullScreen() || !env.a.theater {
			t.Fatalf("KeyF enter: fullScreen=%v theater=%v, want true/true", env.a.fullScreen(), env.a.theater)
		}
		env.tt.Key(0, ui.KeyEscape)
		env.tt.Frame()
		if env.a.fullScreen() || env.a.theater {
			t.Fatalf("Esc exit: fullScreen=%v theater=%v, want false/false", env.a.fullScreen(), env.a.theater)
		}

		// 4. Right-click context menu toggles 全屏播放 / 退出全屏.
		env.tt.RightClickAt(760, 360)
		env.tt.Frame()
		if err := env.tt.ChooseMenuItem("全屏播放"); err != nil {
			t.Fatalf("context menu 全屏播放: %v", err)
		}
		env.tt.Frame()
		if !env.a.fullScreen() || !env.a.theater {
			t.Fatalf("menu 全屏播放: fullScreen=%v theater=%v, want true/true", env.a.fullScreen(), env.a.theater)
		}
		env.tt.RightClickAt(640, 360)
		env.tt.Frame()
		if err := env.tt.ChooseMenuItem("退出全屏"); err != nil {
			t.Fatalf("context menu 退出全屏: %v", err)
		}
		env.tt.Frame()
		if env.a.fullScreen() || env.a.theater {
			t.Fatalf("menu 退出全屏: fullScreen=%v theater=%v, want false/false", env.a.fullScreen(), env.a.theater)
		}
	})

	t.Run("multi_room_2x2_grid_and_pip", func(t *testing.T) {
		env := newMyLiveTestEnv(t)
		env.a.switchMode(modeLive)
		env.a.liveSetLayout(liveLayout2x2)
		env.a.liveOpenRoomInSlot(0, livepkg.PlatformHuya, "660000", "", "虎牙主屏", "虎牙主播", "")
		env.a.liveOpenRoomInSlot(1, livepkg.PlatformDouyu, "9999", "", "斗鱼副屏", "斗鱼主播", "")
		env.a.liveOpenRoomInSlot(2, livepkg.PlatformBili, "6", "", "B站三屏", "B站主播", "")
		env.settle()

		// Find all cell header 全屏 buttons and pick slot 1 (top-right cell: largest X on top row).
		var fsNodes []ui.AccessInfo
		for _, n := range env.tt.AccessAll() {
			if n.Name == "全屏" {
				fsNodes = append(fsNodes, n)
			}
		}
		if len(fsNodes) < 2 {
			t.Fatalf("expected at least 2 全屏 header buttons in 2x2, got %d", len(fsNodes))
		}
		slot1Btn := fsNodes[0]
		for _, n := range fsNodes[1:] {
			if n.Bounds.Y < 160 && n.Bounds.X > slot1Btn.Bounds.X {
				slot1Btn = n
			}
		}
		env.tt.ClickAt(slot1Btn.Bounds.X+slot1Btn.Bounds.W/2, slot1Btn.Bounds.Y+slot1Btn.Bounds.H/2)
		env.tt.Frame()

		l := env.a.ml
		if !env.a.fullScreen() || !env.a.theater || l.focusedSlot != 1 || l.maximizedSlot != 1 {
			t.Fatalf("after slot 1 全屏: fs=%v theater=%v focused=%d max=%d",
				env.a.fullScreen(), env.a.theater, l.focusedSlot, l.maximizedSlot)
		}

		// Esc exits fullscreen AND restores 2x2 grid (maximizedSlot == -1).
		env.tt.Key(0, ui.KeyEscape)
		env.tt.Frame()
		if env.a.fullScreen() || env.a.theater || l.maximizedSlot != -1 {
			t.Fatalf("after Esc from 2x2 fullscreen: fs=%v theater=%v max=%d, want false/false/-1",
				env.a.fullScreen(), env.a.theater, l.maximizedSlot)
		}

		// Manually maximize slot 2 first, enter fullscreen via F, then Esc keeps slot 2 maximized;
		// a second Esc restores the 2x2 grid.
		env.a.liveToggleMaximize(2)
		env.tt.Frame()
		env.tt.Key(0, ui.KeyF)
		env.tt.Frame()
		if !env.a.fullScreen() || l.maximizedSlot != 2 {
			t.Fatalf("fullscreen from manually maximized slot 2: fs=%v max=%d", env.a.fullScreen(), l.maximizedSlot)
		}
		env.tt.Key(0, ui.KeyEscape)
		env.tt.Frame()
		if env.a.fullScreen() || l.maximizedSlot != 2 {
			t.Fatalf("Esc from fullscreen after manual maximize: fs=%v max=%d, want false/2", env.a.fullScreen(), l.maximizedSlot)
		}
		env.tt.Key(0, ui.KeyEscape)
		env.tt.Frame()
		if l.maximizedSlot != -1 {
			t.Fatalf("second Esc should restore grid: max=%d, want -1", l.maximizedSlot)
		}

		// Entering fullscreen on a cell currently playing in PiP closes PiP and plays fullscreen.
		env.a.liveTogglePip(0)
		env.tt.Frame()
		if !env.a.pipOn || l.pipSlot != 0 {
			t.Fatalf("expected PiP on slot 0: pipOn=%v pipSlot=%d", env.a.pipOn, l.pipSlot)
		}
		env.a.liveToggleFullScreen(0)
		env.tt.Frame()
		if env.a.pipOn || l.pipSlot != -1 || !env.a.fullScreen() || l.maximizedSlot != 0 {
			t.Fatalf("fullscreen from PiP: pipOn=%v pipSlot=%d fs=%v max=%d",
				env.a.pipOn, l.pipSlot, env.a.fullScreen(), l.maximizedSlot)
		}
		env.tt.Key(0, ui.KeyEscape)
		env.tt.Frame()
		if env.a.fullScreen() || l.maximizedSlot != -1 {
			t.Fatalf("Esc after PiP fullscreen: fs=%v max=%d", env.a.fullScreen(), l.maximizedSlot)
		}
	})
}
