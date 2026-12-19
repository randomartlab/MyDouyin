package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/companion"
	"douyin/internal/fq"
	"douyin/internal/fq/tts"
	"douyin/internal/hub"
	livepkg "douyin/internal/live"
	"douyin/internal/tiktok"
	"douyin/internal/tvbox"
)

type spyCompanionTVService struct {
	fakeTVService
	lastDir  string
	lastJava string
	lastURL  string
	calls    int
}

func (s *spyCompanionTVService) ConfigureCompanion(dir, java, url string) tvbox.CompanionStatus {
	s.lastDir, s.lastJava, s.lastURL = dir, java, url
	s.calls++
	st := tvbox.CompanionStatus{EngineDir: dir, JavaPath: java, BaseURL: url, Installed: url != "" || dir != ""}
	s.setComp(st)
	return st
}

func newCompanionClientTestApp(t *testing.T, settingsJSON string) (*app, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(root, "Douyin")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(profileDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{
		pages:  []*page{stub("推荐", 1)},
		posted: make(chan func(), 64),
	})
	a.loadSettings(settingsPath)
	a.openHubLog()
	a.comp.cli.deviceID = "pc-test-client"
	a.comp.cli.deviceName = "Test PC"
	t.Cleanup(func() {
		a.stopCompanion()
		a.tvClose()
		a.fqClose()
		a.liveClose()
		a.xmClose()
		a.biliClose()
		a.ytClose()
		a.rrClose()
		a.hgClose()
		a.pluginsClose()
		_ = a.flushSettings()
	})
	return a, profileDir
}

func TestCompanionRoleModeBackwardCompatAndSwitching(t *testing.T) {
	t.Run("legacy companion=true maps to server mode", func(t *testing.T) {
		a, profileDir := newCompanionClientTestApp(t, `{"companion":true,"volume":0.6}`)
		if a.comp.effectiveMode() != companionModeServer || !a.comp.on {
			t.Fatalf("legacy companion=true loaded as mode=%q on=%v", a.comp.mode, a.comp.on)
		}
		cur := a.current()
		if !cur.Companion || cur.CompanionMode != companionModeServer {
			t.Fatalf("current() = Companion:%v CompanionMode:%q", cur.Companion, cur.CompanionMode)
		}

		// Pre-seed companion.json (like an already-paired server) so this test
		// proves client mode never touches companion.json even when default
		// port 43220 is busy elsewhere.
		serverStorePath := filepath.Join(profileDir, "companion.json")
		serverSeed := []byte(`{"id":"srv-local-1","port":0,"devices":[]}`)
		if err := os.WriteFile(serverStorePath, serverSeed, 0o600); err != nil {
			t.Fatal(err)
		}

		// Start server, then switch to client -> local server stops cleanly before client starts.
		a.setCompanionMode(companionModeServer, false)
		if a.comp.srv == nil {
			t.Fatalf("expected server to start: %q", a.comp.err)
		}
		serverBefore, err := os.ReadFile(serverStorePath)
		if err != nil {
			t.Fatalf("expected server companion.json: %v", err)
		}

		a.setCompanionMode(companionModeClient, true)
		if a.comp.srv != nil {
			t.Fatal("local companion.Server still running after switching to client mode")
		}
		if a.comp.cli.client == nil {
			t.Fatal("companion.Client did not start in client mode")
		}
		cur = a.current()
		if cur.Companion || cur.CompanionMode != companionModeClient {
			t.Fatalf("after switch to client: Companion=%v CompanionMode=%q", cur.Companion, cur.CompanionMode)
		}

		// Server companion.json must remain untouched.
		serverAfter, err := os.ReadFile(serverStorePath)
		if err != nil || string(serverAfter) != string(serverBefore) {
			t.Fatalf("server companion.json was modified by client mode")
		}

		// Switching to off stops client.
		a.setCompanionMode(companionModeOff, true)
		if a.comp.cli.client != nil || a.comp.srv != nil {
			t.Fatal("expected both server and client stopped in off mode")
		}
		cur = a.current()
		if cur.Companion || cur.CompanionMode != "" {
			t.Fatalf("off mode current(): Companion=%v CompanionMode=%q", cur.Companion, cur.CompanionMode)
		}
	})
}

func TestCompanionClientEndToEndSyncOfflineSwitchAndEngineRelay(t *testing.T) {
	restoreProt := tiktok.SetDefaultCookieProtectorForTest(appTestCookieProtector{key: 0x33})
	defer restoreProt()

	// Prepare encoded Fanqie session payload (matching desktop & companiond export).
	wantFQSession := `{"cookies":{"sessionid":"nas_fq_sess","uid_tt":"9001"},"user_id":"9001","nickname":"NAS番茄"}`
	encodedFQSession, err := fq.EncodeFileSecret(fq.AuthSecretKey, wantFQSession)
	if err != nil {
		t.Fatal(err)
	}

	// Companion Server A (e.g., NAS headless companion with full bundle + history).
	hubA, err := hub.OpenLog(filepath.Join(t.TempDir(), "hub-a.json"))
	if err != nil {
		t.Fatal(err)
	}
	hubA.Record(hub.Item{
		Source:    hub.Bili,
		ID:        "BV1NAS_A",
		Title:     "NAS 远端观看记录",
		WatchedAt: time.Now().Add(-5 * time.Minute),
	})

	srvA := companion.NewServer(companion.ServerConfig{StateDir: t.TempDir(), Name: "飞牛 NAS 伴侣"}, companion.Handlers{
		History: hubA,
		EngineURL: func(context.Context) (string, error) {
			return "http://127.0.0.1:18088", nil
		},
		Export: func(context.Context, []string) (companion.Export, error) {
			return companion.Export{Files: []companion.File{
				{
					Path: "Douyin/settings.json",
					Data: []byte(`{
						"theme": "dark",
						"volume": 0.15,
						"downloadDir": "/nas/downloads",
						"companionMode": "server",
						"keyBindings": {"speedUp": "F12"},
						"proxyUrl": "http://127.0.0.1:7891",
						"tiktokRegion": "JP",
						"danmakuBlock": ["剧透", "广告"],
						"tts": {"provider":"openai","apiUrl":"https://tts.nas.local/v1","apiKey":"sk-nas-tts-key","model":"tts-1","voice":"nova"},
						"fqTTS": {"provider":"openai","openAIBaseURL":"https://tts.nas.local/v1","openAIModel":"tts-1","openAIVoice":"nova","cacheDir":"/nas/tts-cache"}
					}`),
				},
				{Path: "Douyin/cookies.json", Data: []byte(`[{"name":"sessionid","value":"dy_nas_sess","domain":".douyin.com","path":"/"}]`)},
				{Path: "TikTok/cookies.json", Data: []byte(`[{"name":"sessionid","value":"tt_nas_sess","domain":".tiktok.com","path":"/"}]`)},
				{Path: "Douyin/fanqie/fanqie-session.json", Data: encodedFQSession},
				{Path: "Douyin/bilibili-session.json", Data: []byte(`{"SESSDATA":"bili-nas-a"}`)},
				{Path: "Douyin/youtube-session.json", Data: []byte(`{"yt":"yt-nas-a"}`)},
				{Path: "Douyin/renren-session.json", Data: []byte(`{"token":"rr-nas-a"}`)},
				{Path: "Douyin/hongguo-session.json", Data: []byte(`{"token":"hg-nas-a"}`)},
				{Path: "Douyin/ximalaya-session.json", Data: []byte(`{"cookie":"xm-nas-a"}`)},
				{Path: "Douyin/tvbox/tvbox-state.json", Data: []byte(`{"activeSubId":"sub-nas-a","subscriptions":[{"id":"sub-nas-a","name":"NAS影视源","url":"https://nas-a.example/sub.json"}],"companionDir":"/nas/linux-engine"}`)},
				{Path: "Douyin/plugins/demo/manifest.json", Data: []byte(`{"id":"demo","name":"DemoPlugin"}`)},
				{Path: "Douyin/live-follows.json", Data: []byte(`{"channels":[{"platform":"huya","roomId":"200","url":"https://www.huya.com/200","name":"NAS主播"}]}`)},
				{Path: "Douyin/fanqie/fanqie-shelf.json", Data: []byte(`{"version":1,"items":[{"book_id":"8001","source_id":"fanqie","title":"NAS书架书","in_shelf":true}]}`)},
				{Path: "Douyin/ximalaya-subs.json", Data: []byte(`[{"id":"xm-nas-1","title":"NAS喜马专辑"}]`)},
			}}, nil
		},
	})
	if err := srvA.Start(); err != nil {
		t.Fatal(err)
	}
	defer srvA.Close()

	// Companion Server B (different proxy="" / region="SG" / TVBox sub-b, no bilibili/fanqie/tts).
	srvB := companion.NewServer(companion.ServerConfig{StateDir: t.TempDir(), Name: "书房电脑"}, companion.Handlers{
		Export: func(context.Context, []string) (companion.Export, error) {
			return companion.Export{Files: []companion.File{
				{Path: "Douyin/settings.json", Data: []byte(`{"proxyUrl":"","tiktokRegion":"SG"}`)},
				{Path: "Douyin/youtube-session.json", Data: []byte(`{"yt":"yt-desk-b"}`)},
				{Path: "Douyin/tvbox/tvbox-state.json", Data: []byte(`{"activeSubId":"sub-desk-b","subscriptions":[{"id":"sub-desk-b","name":"书房影视源","url":"https://desk-b.example/sub.json"}]}`)},
			}}, nil
		},
	})
	if err := srvB.Start(); err != nil {
		t.Fatal(err)
	}
	defer srvB.Close()

	// Initialize PC app with distinct local settings, local additive data, local hub item, and local MyTV engine.
	pcLocalJSON := `{
		"theme": "light",
		"volume": 0.75,
		"downloadDir": "/pc/my-downloads",
		"companionMode": "client",
		"keyBindings": {"speedUp": "Shift+Period"},
		"fqTTS": {"cacheDir": "/pc/tts-cache"}
	}`
	a, profileDir := newCompanionClientTestApp(t, pcLocalJSON)

	// Seed PC local additive files + local TVBox engine paths + local hub item.
	localFollows, err := livepkg.NewFollowStore(filepath.Join(profileDir, "live-follows.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := localFollows.Add(livepkg.Channel{Platform: livepkg.PlatformHuya, RoomID: "100", URL: "https://www.huya.com/100", Name: "PC本地主播"}); err != nil {
		t.Fatal(err)
	}
	localShelf, err := fq.NewStore(a.fqDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localShelf.AddToShelf(fq.ShelfItem{BookID: "1001", Title: "PC本地书"}); err != nil {
		t.Fatal(err)
	}
	if err := writeCompanionFileAtomic(filepath.Join(profileDir, "ximalaya-subs.json"), []byte(`[{"id":"xm-local-1","title":"PC本地喜马"}]`)); err != nil {
		t.Fatal(err)
	}
	localTVStore := tvbox.NewStore(a.tvDir())
	if _, err := localTVStore.SetCompanionConfig("/pc/local-engine", "/pc/local-java", ""); err != nil {
		t.Fatal(err)
	}
	a.hub.Record(hub.Item{
		Source:    hub.Hongguo,
		ID:        "hg-pc-local",
		Title:     "PC 本地观看记录",
		WatchedAt: time.Now().Add(-2 * time.Minute),
	})

	spyTV := &spyCompanionTVService{}
	a.newTVService = func(tvbox.Config) tvbox.Service { return spyTV }
	a.ensureTV()
	a.setCompanionMode(companionModeClient, false)

	// 1. Pair with NAS-A and sync.
	ctx := context.Background()
	codeA, _ := srvA.NewCode()
	peerA, resA, err := a.companionClientPair(ctx, fmt.Sprintf("127.0.0.1:%d", srvA.Port()), codeA)
	if err != nil {
		t.Fatalf("pair NAS-A: %v", err)
	}
	if resA.Files < 10 || resA.History < 2 {
		t.Fatalf("unexpected sync result from NAS-A: %+v", resA)
	}

	// Verify companion-client.json was written, NOT companion.json.
	if _, err := os.Stat(filepath.Join(profileDir, companionClientStoreName)); err != nil {
		t.Fatalf("missing companion-client.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profileDir, "companion.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client mode must not create server companion.json, stat err=%v", err)
	}

	// Verify PC-local settings were NOT clobbered.
	cur := a.current()
	if cur.Theme != "light" || cur.Volume != 0.75 || cur.DownloadDir != "/pc/my-downloads" ||
		cur.CompanionMode != companionModeClient || cur.Companion || cur.KeyBindings["speedUp"] != "Shift+Period" {
		t.Fatalf("PC-local settings clobbered: %+v", cur)
	}
	if cur.FQTTS == nil || cur.FQTTS.CacheDir != "/pc/tts-cache" {
		t.Fatalf("PC-local fqTTS.cacheDir clobbered: %+v", cur.FQTTS)
	}

	// Verify shared settings (proxy, region, danmakuBlock, TTS + API key) landed accurately.
	if cur.ProxyURL != "http://127.0.0.1:7891" || cur.TikTokRegion != "JP" || !slices.Equal(cur.DanmakuBlock, []string{"剧透", "广告"}) {
		t.Fatalf("shared settings not synced: proxy=%q region=%q block=%v", cur.ProxyURL, cur.TikTokRegion, cur.DanmakuBlock)
	}
	if a.fqTTS.provider != tts.ProviderOpenAI || a.fqTTS.openAIBaseURL != "https://tts.nas.local/v1" || a.fqTTS.openAIModel != "tts-1" || a.fqTTS.openAIVoice != "nova" {
		t.Fatalf("TTS settings not synced: %+v", a.fqTTS)
	}
	if gotKey, err := a.fqTTSSecretStore().Get(fqTTSOpenAIKeyName); err != nil || gotKey != "sk-nas-tts-key" {
		t.Fatalf("TTS API key in secret store = %q, %v; want sk-nas-tts-key", gotKey, err)
	}

	// Verify Fanqie session in secret store.
	if gotFQ, err := a.fqTTSSecretStore().Get(fq.AuthSecretKey); err != nil || gotFQ != wantFQSession {
		t.Fatalf("Fanqie secret store = %q, %v; want %q", gotFQ, err, wantFQSession)
	}

	// Verify TikTok cookies imported into protected cookie store (no plaintext cookies.json).
	if exportedTT, err := tiktok.ExportPersistedCookiesJSON(); err != nil || !strings.Contains(string(exportedTT), "tt_nas_sess") {
		t.Fatalf("TikTok cookies not imported cleanly: %s, %v", exportedTT, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(profileDir), "TikTok", "cookies.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected protected TikTok cookie storage without plaintext cookies.json: %v", err)
	}

	// Verify platform sessions & plugins written under profileDir.
	for rel, wantSub := range map[string]string{
		"cookies.json":               "dy_nas_sess",
		"bilibili-session.json":      "bili-nas-a",
		"youtube-session.json":       "yt-nas-a",
		"renren-session.json":        "rr-nas-a",
		"hongguo-session.json":       "hg-nas-a",
		"ximalaya-session.json":      "xm-nas-a",
		"plugins/demo/manifest.json": "DemoPlugin",
	} {
		got, err := os.ReadFile(filepath.Join(profileDir, filepath.FromSlash(rel)))
		if err != nil || !strings.Contains(string(got), wantSub) {
			t.Fatalf("%s = %q, %v; want substring %q", rel, got, err, wantSub)
		}
	}

	// Verify TVBox subscriptions reloaded immediately, PC local engine paths preserved on disk,
	// AND live MyTV service pointed to remote companion EngineURL!
	if a.tv == nil || a.tv.state.ActiveSubID != "sub-nas-a" {
		t.Fatalf("live a.tv did not reload NAS-A subscriptions: %+v", a.tv)
	}
	if a.tv.state.CompanionDir != "/pc/local-engine" || a.tv.state.CompanionJavaPath != "/pc/local-java" {
		t.Fatalf("PC local TVBox engine paths overwritten by NAS Linux path: %+v", a.tv.state)
	}
	wantEngineURL := a.comp.cli.client.EngineURL()
	if wantEngineURL == "" || spyTV.lastURL != wantEngineURL || spyTV.lastDir != "" {
		t.Fatalf("MyTV remote engine relay mismatch: got (dir=%q url=%q), want url=%q", spyTV.lastDir, spyTV.lastURL, wantEngineURL)
	}

	// Verify additive stores merged both PC-local and NAS-A items.
	if raw, err := os.ReadFile(filepath.Join(profileDir, "live-follows.json")); err != nil ||
		!strings.Contains(string(raw), "PC本地主播") || !strings.Contains(string(raw), "NAS主播") {
		t.Fatalf("live-follows not merged additively: %s, %v", raw, err)
	}
	mergedShelf, err := fq.NewStore(a.fqDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := mergedShelf.GetShelfItem("", "1001"); !ok {
		t.Fatal("local Fanqie shelf book 1001 lost during sync")
	}
	if _, ok := mergedShelf.GetShelfItem("", "8001"); !ok {
		t.Fatal("remote Fanqie shelf book 8001 missing after sync")
	}
	if raw, err := os.ReadFile(filepath.Join(profileDir, "ximalaya-subs.json")); err != nil ||
		!strings.Contains(string(raw), "xm-local-1") || !strings.Contains(string(raw), "xm-nas-1") {
		t.Fatalf("ximalaya-subs not merged additively: %s, %v", raw, err)
	}

	// Verify bidirectional watch history sync.
	pcHist := a.hub.Recent(0)
	nasHist := hubA.Recent(0)
	hasID := func(items []hub.Item, id string) bool {
		return slices.ContainsFunc(items, func(it hub.Item) bool { return it.ID == id })
	}
	if !hasID(pcHist, "BV1NAS_A") || !hasID(pcHist, "hg-pc-local") {
		t.Fatalf("PC hub history missing synced item: %+v", pcHist)
	}
	if !hasID(nasHist, "BV1NAS_A") || !hasID(nasHist, "hg-pc-local") {
		t.Fatalf("NAS hub history missing PC item: %+v", nasHist)
	}

	// 2. Pair with Companion B (no proxy, no bilibili/fanqie/tts) -> verify stale cleanup!
	codeB, _ := srvB.NewCode()
	peerB, _, err := a.companionClientPair(ctx, fmt.Sprintf("127.0.0.1:%d", srvB.Port()), codeB)
	if err != nil {
		t.Fatalf("pair Desk-B: %v", err)
	}
	if a.proxyURL != "" || a.ttRegion != "SG" {
		t.Fatalf("settings after Desk-B: proxy=%q region=%q", a.proxyURL, a.ttRegion)
	}
	if _, err := os.Stat(filepath.Join(profileDir, "bilibili-session.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale bilibili-session.json not cleaned when switching to Desk-B: %v", err)
	}
	if _, err := a.fqTTSSecretStore().Get(fq.AuthSecretKey); !errors.Is(err, fq.ErrSecretNotFound) {
		t.Fatalf("stale Fanqie session not cleared when switching to Desk-B: err=%v", err)
	}
	if a.tv == nil || a.tv.state.ActiveSubID != "sub-desk-b" {
		t.Fatalf("TVBox did not switch to Desk-B: %+v", a.tv)
	}

	// 3. Shut down NAS-A completely (OFFLINE!) and switch back to NAS-A via cached snapshot.
	srvA.Close()
	actA, err := a.companionClientActivate(peerA.ID)
	if err != nil {
		t.Fatalf("offline activate NAS-A: %v", err)
	}
	if !actA.AppliedSnapshot || actA.LastSyncAt.IsZero() {
		t.Fatalf("expected offline snapshot applied: %+v", actA)
	}
	if a.proxyURL != "http://127.0.0.1:7891" || a.ttRegion != "JP" || a.fqTTS.openAIVoice != "nova" {
		t.Fatalf("NAS-A settings not restored offline: proxy=%q region=%q voice=%q", a.proxyURL, a.ttRegion, a.fqTTS.openAIVoice)
	}
	if got, err := os.ReadFile(filepath.Join(profileDir, "bilibili-session.json")); err != nil || !strings.Contains(string(got), "bili-nas-a") {
		t.Fatalf("NAS-A bilibili-session.json not restored offline: %q, %v", got, err)
	}
	if gotFQ, err := a.fqTTSSecretStore().Get(fq.AuthSecretKey); err != nil || gotFQ != wantFQSession {
		t.Fatalf("NAS-A Fanqie session not restored offline: %q, %v", gotFQ, err)
	}
	if a.tv == nil || a.tv.state.ActiveSubID != "sub-nas-a" {
		t.Fatalf("NAS-A TVBox state not restored offline: %+v", a.tv)
	}

	// 4. Disconnect keeps saved history intact and restores PC's local TVBox engine config.
	if err := a.companionClientDisconnect(); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if len(a.comp.cli.client.Saved()) != 2 {
		t.Fatalf("saved count after disconnect = %d, want 2", len(a.comp.cli.client.Saved()))
	}
	if spyTV.lastURL != "" || spyTV.lastDir != "/pc/local-engine" || spyTV.lastJava != "/pc/local-java" {
		t.Fatalf("local TVBox engine config not restored on disconnect: dir=%q java=%q url=%q", spyTV.lastDir, spyTV.lastJava, spyTV.lastURL)
	}

	// 5. RemoveSaved deletes record and snapshot file.
	snapAPath := a.pcCompanionSnapshotPath(peerA.ID)
	if _, err := os.Stat(snapAPath); err != nil {
		t.Fatalf("expected snapshot file for NAS-A: %v", err)
	}
	if err := a.companionClientRemoveSaved(peerA.ID); err != nil {
		t.Fatalf("remove saved NAS-A: %v", err)
	}
	if _, err := os.Stat(snapAPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot file still exists after RemoveSaved: %v", err)
	}
	saved := a.comp.cli.client.Saved()
	if len(saved) != 1 || saved[0].Peer.ID != peerB.ID {
		t.Fatalf("saved after remove A = %+v, want only %s", saved, peerB.ID)
	}
}

func TestCompanionClientResolveAddrAndLANDiscovery(t *testing.T) {
	a, _ := newCompanionClientTestApp(t, `{"companionMode":"client"}`)
	a.setCompanionMode(companionModeClient, false)

	// Explicit host:port skips probe.
	host, port, err := a.companionClientResolveAddr(context.Background(), "http://192.168.1.20：43225/")
	if err != nil || host != "192.168.1.20" || port != 43225 {
		t.Fatalf("explicit addr = (%q, %d, %v)", host, port, err)
	}

	// Omitted port uses ProbeHost when available.
	a.comp.cli.probeFn = func(_ context.Context, h string, _ time.Duration) (companion.Peer, error) {
		return companion.Peer{ID: "p1", Host: h, Port: 51234}, nil
	}
	host, port, err = a.companionClientResolveAddr(context.Background(), "192.168.1.20")
	if err != nil || host != "192.168.1.20" || port != 51234 {
		t.Fatalf("probed addr = (%q, %d, %v)", host, port, err)
	}

	// Omitted port falls back to companion.DefaultPort (43220) when ProbeHost fails.
	a.comp.cli.probeFn = func(context.Context, string, time.Duration) (companion.Peer, error) {
		return companion.Peer{}, companion.ErrProbeTimeout
	}
	host, port, err = a.companionClientResolveAddr(context.Background(), "192.168.1.20")
	if err != nil || host != "192.168.1.20" || port != companion.DefaultPort {
		t.Fatalf("fallback addr = (%q, %d, %v), want port %d", host, port, err, companion.DefaultPort)
	}

	// Invalid port rejected.
	if _, _, err := parsePCCompanionAddr("192.168.1.20:99999"); err == nil {
		t.Fatal("expected error for invalid port 99999")
	}

	// LAN discovery filters out self peer ID and stores discovered peers on UI thread.
	a.comp.cli.discoverFn = func(context.Context, time.Duration) ([]companion.Peer, error) {
		return []companion.Peer{
			{ID: "nas-peer-1", Name: "飞牛 NAS", Host: "192.168.1.50", Port: 43220},
		}, nil
	}
	a.companionClientStartDiscover()
	drain(t, a, func() bool { return !a.comp.cli.discovering })
	if len(a.comp.cli.discovered) != 1 || a.comp.cli.discovered[0].ID != "nas-peer-1" {
		t.Fatalf("discovered = %+v", a.comp.cli.discovered)
	}
}

func TestCompanionSettingsUIModeSelectorAndClientRows(t *testing.T) {
	a, _ := newCompanionClientTestApp(t, `{"companionMode":"client"}`)
	a.setCompanionMode(companionModeClient, false)
	a.openSettings(settingsNetwork)
	a.settingsCompOpen = true
	a.comp.cli.discovered = []companion.Peer{
		{ID: "nas-ui-1", Name: "NAS 客厅伴侣", Host: "192.168.1.88", Port: 43220},
	}

	tt := newTester(a)
	tt.SetSize(1100, 960)
	tt.Frame()
	if !tt.HasText("连接外部伴侣") || !tt.HasText("作为伴侣服务端") || !tt.HasText("伴侣地址") || !tt.HasText("6 位配对码") {
		t.Fatalf("companion client settings UI missing controls: %q", tt.Texts())
	}
	if !tt.HasText("NAS 客厅伴侣") {
		t.Fatalf("discovered LAN peer not rendered: %q", tt.Texts())
	}

	// Clicking "去配对" on an unsaved LAN peer fills addrDraft.
	clickScrolled(t, tt, "去配对")
	tt.Frame()
	if a.comp.cli.addrDraft != "192.168.1.88:43220" {
		t.Fatalf("clicking 去配对 set addrDraft = %q, want 192.168.1.88:43220", a.comp.cli.addrDraft)
	}

	// Verify English translation renders without leaving untranslated labels on key controls.
	setUILang(langEnglish)
	t.Cleanup(func() { setUILang("") })
	tt.Frame()
	if !tt.HasText("Connect external companion") || !tt.HasText("Companion address") {
		t.Fatalf("English companion client UI missing translated labels: %q", tt.Texts())
	}
}
