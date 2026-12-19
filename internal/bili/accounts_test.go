package bili

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestAccountsMigrationFromLegacySession(t *testing.T) {
	dir := t.TempDir()
	legacy := Session{
		SESSDATA:      "LEGACY_SESS",
		BiliJCT:       "LEGACY_CSRF",
		DedeUserID:    "10001",
		DedeUserIDMd5: "LEGACY_MD5",
		RefreshToken:  "LEGACY_REF",
		Account: Account{
			MID:      10001,
			Name:     "老单账号",
			Avatar:   "https://i0.hdslb.com/bfs/face/old.jpg",
			Level:    5,
			VIPType:  2,
			VIPLabel: "年度大会员",
			Coins:    42.5,
		},
	}
	raw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bilibili-session.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	c := New(Config{ProfileDir: dir})
	if !c.LoggedIn() {
		t.Fatal("expected LoggedIn() == true after migrating bilibili-session.json")
	}
	if got := c.CurrentAccount(); got.MID != 10001 || got.Name != "老单账号" || !got.IsVIP() {
		t.Fatalf("migrated CurrentAccount = %+v", got)
	}

	accs := c.Accounts()
	if len(accs) != 1 {
		t.Fatalf("Accounts len = %d, want 1", len(accs))
	}
	if accs[0].MID != "10001" || !accs[0].Active || !accs[0].IsVIP() || accs[0].Session.SESSDATA != "LEGACY_SESS" {
		t.Fatalf("unexpected migrated SavedAccount: %+v", accs[0])
	}

	accPath := filepath.Join(dir, "bilibili-accounts.json")
	info, err := os.Stat(accPath)
	if err != nil {
		t.Fatalf("bilibili-accounts.json not written on migration: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("bilibili-accounts.json perm = %o, want 0600", info.Mode().Perm())
	}
}

// A companion sync or an import writes only bilibili-session.json. The login
// in it must replace the one saved for that account, not be overwritten by it
// on the next start (#741).
func TestSessionWrittenOutsideReplacesTheSavedLogin(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, v any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saved := savedAccountsFile{ActiveMID: "10001", Accounts: []SavedAccount{
		{MID: "10001", Name: "电视", Session: Session{SESSDATA: "STALE", BiliJCT: "OLD_CSRF", DedeUserID: "10001"}},
		{MID: "20002", Name: "大会员", VIPType: 2, VIPStatus: 1, Session: Session{SESSDATA: "VIP", DedeUserID: "20002"}},
	}}
	write("bilibili-accounts.json", saved)
	write("bilibili-session.json", Session{SESSDATA: "SYNCED", BiliJCT: "NEW_CSRF", DedeUserID: "10001", RefreshToken: "PC_REF"})

	check := func(c *Client, mid, sessdata string, total int) {
		t.Helper()
		if cookie := c.cookieHeader(context.Background()); !strings.Contains(cookie, "SESSDATA="+sessdata) {
			t.Fatalf("cookie = %q, want SESSDATA=%s", cookie, sessdata)
		}
		accs := c.Accounts()
		if len(accs) != total {
			t.Fatalf("accounts = %+v, want %d", accs, total)
		}
		for _, acc := range accs {
			if acc.Active != (acc.MID == mid) || (acc.Active && acc.Session.SESSDATA != sessdata) {
				t.Fatalf("account %+v, want %s active with %s", acc, mid, sessdata)
			}
		}
	}
	check(New(Config{ProfileDir: dir}), "10001", "SYNCED", 2)
	// The adopted login is saved: the next start keeps it.
	check(New(Config{ProfileDir: dir}), "10001", "SYNCED", 2)

	write("bilibili-session.json", Session{SESSDATA: "OTHER", DedeUserID: "30003"})
	check(New(Config{ProfileDir: dir}), "30003", "OTHER", 3)
}

func TestAccountsQRAddSwitchRemoveAndRefreshSync(t *testing.T) {
	var (
		mu             sync.Mutex
		qrRound        int
		qrCookies      []string
		refreshConfirm bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3_MULTI","b_4":"B4_MULTI"}}`))
		case "/x/passport-login/web/qrcode/generate":
			mu.Lock()
			qrRound++
			round := qrRound
			qrCookies = append(qrCookies, r.Header.Get("Cookie"))
			mu.Unlock()
			if round == 1 {
				_, _ = w.Write([]byte(`{"code":0,"data":{"url":"https://passport.bilibili.com/scan?k=KEY_1","qrcode_key":"KEY_1"}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"url":"https://passport.bilibili.com/scan?k=KEY_2","qrcode_key":"KEY_2"}}`))
			}
		case "/x/passport-login/web/qrcode/poll":
			mu.Lock()
			qrCookies = append(qrCookies, r.Header.Get("Cookie"))
			mu.Unlock()
			switch r.URL.Query().Get("qrcode_key") {
			case "KEY_1":
				http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: "SESS_NORMAL_1"})
				http.SetCookie(w, &http.Cookie{Name: "bili_jct", Value: "CSRF_NORMAL_1"})
				http.SetCookie(w, &http.Cookie{Name: "DedeUserID", Value: "1001"})
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":0,"url":"https://www.bilibili.com/?DedeUserID=1001","refresh_token":"REF_1"}}`))
			case "KEY_2":
				http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: "SESS_VIP_2"})
				http.SetCookie(w, &http.Cookie{Name: "bili_jct", Value: "CSRF_VIP_2"})
				http.SetCookie(w, &http.Cookie{Name: "DedeUserID", Value: "2002"})
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":0,"url":"https://www.bilibili.com/?DedeUserID=2002","refresh_token":"REF_2"}}`))
			default:
				http.Error(w, "unknown key", http.StatusBadRequest)
			}
		case "/x/web-interface/nav":
			ck := r.Header.Get("Cookie")
			switch {
			case strings.Contains(ck, "SESSDATA=SESS_NORMAL_1") || strings.Contains(ck, "SESSDATA=SESS_NORMAL_1_NEW"):
				_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":true,"mid":1001,"uname":"普通小号","face":"https://i0.hdslb.com/bfs/face/u1.jpg","money":12.0,"vipType":0,"vipStatus":0,"level_info":{"current_level":4},"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			case strings.Contains(ck, "SESSDATA=SESS_VIP_2"):
				_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":true,"mid":2002,"uname":"大会员主号","face":"https://i0.hdslb.com/bfs/face/u2.jpg","money":88.0,"vipType":2,"vipStatus":1,"level_info":{"current_level":6},"vip_label":{"text":"年度大会员"},"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			default:
				_, _ = w.Write([]byte(`{"code":-101,"data":{"isLogin":false}}`))
			}
		case "/x/passport-login/web/cookie/info":
			_, _ = w.Write([]byte(`{"code":0,"data":{"refresh":true,"timestamp":1735000000000}}`))
		case "/x/passport-login/web/cookie/refresh":
			http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: "SESS_NORMAL_1_NEW"})
			http.SetCookie(w, &http.Cookie{Name: "bili_jct", Value: "CSRF_NORMAL_1_NEW"})
			_, _ = w.Write([]byte(`{"code":0,"data":{"refresh_token":"REF_1_NEW"}}`))
		case "/x/passport-login/web/confirm/refresh":
			mu.Lock()
			refreshConfirm = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/correspond/1/") {
				_, _ = w.Write([]byte(`<html><body><div id="1-name">R_CSRF_1</div></body></html>`))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := Config{
		ProfileDir:  dir,
		HTTPClient:  srv.Client(),
		BaseURL:     srv.URL,
		PassportURL: srv.URL,
		WebURL:      srv.URL,
	}
	c := New(cfg)
	ctx := context.Background()

	// 1. Scan login first account (normal user).
	qr1, err := c.QRGenerate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res1, err := c.QRPoll(ctx, qr1.Key)
	if err != nil || res1.Status != QRSuccess || res1.Account.MID != 1001 {
		t.Fatalf("first QRPoll = %+v, err=%v", res1, err)
	}

	// 2. Scan login second account (VIP) without evicting the first account.
	qr2, err := c.QRGenerate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := c.QRPoll(ctx, qr2.Key)
	if err != nil || res2.Status != QRSuccess || res2.Account.MID != 2002 || !res2.Account.IsVIP() {
		t.Fatalf("second QRPoll = %+v, err=%v", res2, err)
	}

	// Passport QR requests must not leak the previous account's SESSDATA.
	mu.Lock()
	for _, ck := range qrCookies {
		if strings.Contains(ck, "SESSDATA=") {
			mu.Unlock()
			t.Fatalf("QR passport request leaked SESSDATA cookie: %q", ck)
		}
	}
	mu.Unlock()

	accs := c.Accounts()
	if len(accs) != 2 {
		t.Fatalf("Accounts len = %d, want 2: %+v", len(accs), accs)
	}
	if accs[0].MID != "1001" || accs[0].Active || accs[0].IsVIP() {
		t.Fatalf("account[0] = %+v, want inactive non-VIP 1001", accs[0])
	}
	if accs[1].MID != "2002" || !accs[1].Active || !accs[1].IsVIP() {
		t.Fatalf("account[1] = %+v, want active VIP 2002", accs[1])
	}

	// 3. Verify 0600 file permissions and clean reload in a brand-new Client.
	accPath := filepath.Join(dir, "bilibili-accounts.json")
	info, err := os.Stat(accPath)
	if err != nil {
		t.Fatalf("bilibili-accounts.json missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("bilibili-accounts.json mode = %o, want 0600", info.Mode().Perm())
	}
	c2 := New(cfg)
	if len(c2.Accounts()) != 2 || c2.CurrentAccount().MID != 2002 {
		t.Fatalf("reloaded client accounts=%d active=%+v", len(c2.Accounts()), c2.CurrentAccount())
	}

	// 4. Switch active account to 1001 and verify CheckAndRefreshCookie updates bilibili-accounts.json.
	if err := c2.SwitchAccount("1001"); err != nil {
		t.Fatalf("SwitchAccount(1001): %v", err)
	}
	if c2.CurrentAccount().MID != 1001 || c2.CurrentAccount().IsVIP() {
		t.Fatalf("after SwitchAccount(1001): %+v", c2.CurrentAccount())
	}
	refreshed, err := c2.CheckAndRefreshCookie(ctx)
	if err != nil || !refreshed {
		t.Fatalf("CheckAndRefreshCookie = (%v, %v)", refreshed, err)
	}
	mu.Lock()
	confirmed := refreshConfirm
	mu.Unlock()
	if !confirmed {
		t.Fatal("expected cookie refresh confirm")
	}
	c3 := New(cfg)
	accs3 := c3.Accounts()
	if len(accs3) != 2 || accs3[0].Session.SESSDATA != "SESS_NORMAL_1_NEW" || accs3[1].Session.SESSDATA != "SESS_VIP_2" {
		t.Fatalf("after refresh reload, sessions mismatched: %+v", accs3)
	}

	// 5. Remove active account (1001) -> auto-switches to remaining account (2002).
	if err := c3.RemoveAccount("1001"); err != nil {
		t.Fatalf("RemoveAccount(1001): %v", err)
	}
	if !c3.LoggedIn() || c3.CurrentAccount().MID != 2002 {
		t.Fatalf("after removing active 1001, loggedIn=%v acc=%+v", c3.LoggedIn(), c3.CurrentAccount())
	}
	if len(c3.Accounts()) != 1 {
		t.Fatalf("expected 1 remaining account, got %d", len(c3.Accounts()))
	}

	// 6. Remove last remaining account (2002) -> returns to logged-out state and deletes bilibili-session.json.
	if err := c3.RemoveAccount("2002"); err != nil {
		t.Fatalf("RemoveAccount(2002): %v", err)
	}
	if c3.LoggedIn() || len(c3.Accounts()) != 0 {
		t.Fatalf("expected logged out with 0 accounts, loggedIn=%v len=%d", c3.LoggedIn(), len(c3.Accounts()))
	}
	if _, err := os.Stat(filepath.Join(dir, "bilibili-session.json")); !os.IsNotExist(err) {
		t.Fatalf("expected bilibili-session.json removed when 0 accounts remain, err=%v", err)
	}
}

func TestVIPStreamBorrowingAndInteractionIsolation(t *testing.T) {
	var (
		mu             sync.Mutex
		playCookie     string
		pgcPlayCookie  string
		likeCookie     string
		progressCookie string
		navCookie      string
		playFnval      string
		playFourk      string
	)
	const vipPlayPayload = `{
		"quality": 120,
		"timelength": 60000,
		"accept_quality": [120, 112, 80, 64],
		"accept_description": ["超清 4K", "高清 1080P+", "高清 1080P", "高清 720P"],
		"dash": {
			"duration": 60,
			"video": [
				{"id": 120, "baseUrl": "https://upos-sz.bilivideo.com/4k.m4s", "bandwidth": 8000000, "codecs": "avc1.640033", "codecid": 7, "width": 3840, "height": 2160, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}},
				{"id": 112, "baseUrl": "https://upos-sz.bilivideo.com/1080pplus.m4s", "bandwidth": 4000000, "codecs": "avc1.640028", "codecid": 7, "width": 1920, "height": 1080, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}},
				{"id": 80,  "baseUrl": "https://upos-sz.bilivideo.com/1080p.m4s", "bandwidth": 2000000, "codecs": "avc1.640028", "codecid": 7, "width": 1920, "height": 1080, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}}
			],
			"audio": [
				{"id": 30280, "baseUrl": "https://upos-sz.bilivideo.com/audio.m4s", "bandwidth": 192000, "codecs": "mp4a.40.2", "SegmentBase": {"Initialization": "0-500", "indexRange": "501-999"}}
			]
		}
	}`
	const normalPlayPayload = `{
		"quality": 80,
		"timelength": 60000,
		"accept_quality": [120, 112, 80, 64],
		"accept_description": ["超清 4K", "高清 1080P+", "高清 1080P", "高清 720P"],
		"dash": {
			"duration": 60,
			"video": [
				{"id": 80, "baseUrl": "https://upos-sz.bilivideo.com/1080p.m4s", "bandwidth": 2000000, "codecs": "avc1.640028", "codecid": 7, "width": 1920, "height": 1080, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}}
			],
			"audio": [
				{"id": 30280, "baseUrl": "https://upos-sz.bilivideo.com/audio.m4s", "bandwidth": 192000, "codecs": "mp4a.40.2", "SegmentBase": {"Initialization": "0-500", "indexRange": "501-999"}}
			]
		}
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ck := r.Header.Get("Cookie")
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3_VIP","b_4":"B4_VIP"}}`))
		case "/x/web-interface/nav":
			mu.Lock()
			navCookie = ck
			mu.Unlock()
			if strings.Contains(ck, "SESSDATA=SESS_NORM") {
				_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":true,"mid":1001,"uname":"日常小号","vipType":0,"vipStatus":0,"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":true,"mid":2002,"uname":"大会员大号","vipType":2,"vipStatus":1,"vip_label":{"text":"年度大会员"},"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			}
		case "/x/player/wbi/playurl":
			mu.Lock()
			playCookie = ck
			playFnval = r.URL.Query().Get("fnval")
			playFourk = r.URL.Query().Get("fourk")
			mu.Unlock()
			if strings.Contains(ck, "SESSDATA=SESS_VIP") {
				_, _ = w.Write([]byte(`{"code":0,"data":` + vipPlayPayload + `}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":` + normalPlayPayload + `}`))
			}
		case "/pgc/player/web/v2/playurl":
			mu.Lock()
			pgcPlayCookie = ck
			mu.Unlock()
			if strings.Contains(ck, "SESSDATA=SESS_VIP") {
				_, _ = w.Write([]byte(`{"code":0,"result":{"video_info":` + vipPlayPayload + `}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"result":{"video_info":` + normalPlayPayload + `}}`))
			}
		case "/x/web-interface/archive/like":
			mu.Lock()
			likeCookie = ck
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/x/v2/history/report":
			mu.Lock()
			progressCookie = ck
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{
		ProfileDir: t.TempDir(),
		HTTPClient: srv.Client(),
		BaseURL:    srv.URL,
	})
	// Save VIP account first, then normal account as active.
	c.SetSession(Session{
		SESSDATA:   "SESS_VIP",
		BiliJCT:    "CSRF_VIP",
		DedeUserID: "2002",
		Account:    Account{MID: 2002, Name: "大会员大号", VIPType: 2, VIPStatus: 1, VIPLabel: "年度大会员"},
	})
	c.SetSession(Session{
		SESSDATA:   "SESS_NORM",
		BiliJCT:    "CSRF_NORM",
		DedeUserID: "1001",
		Account:    Account{MID: 1001, Name: "日常小号", VIPType: 0, VIPStatus: 0},
	})

	ctx := context.Background()

	// Normal video PlayURL borrows VIP session and unlocks 4K (120) + 1080P+ (112).
	pb, err := c.PlayURL(ctx, "BV1test12345", 9001, 0)
	if err != nil {
		t.Fatalf("PlayURL: %v", err)
	}
	if pb.Quality != 120 || pb.VIPProviderName != "大会员大号" || pb.VIPProviderMID != 2002 {
		t.Fatalf("PlayURL got quality=%d provider=%q(%d), want 120 大会员大号(2002)", pb.Quality, pb.VIPProviderName, pb.VIPProviderMID)
	}
	for _, opt := range pb.AcceptQualities {
		if opt.NeedVIP {
			t.Fatalf("borrowed VIP stream should unlock VIP quality %+v without NeedVIP", opt)
		}
	}
	mu.Lock()
	if !strings.Contains(playCookie, "SESSDATA=SESS_VIP") || playFnval != "4048" || playFourk != "1" {
		mu.Unlock()
		t.Fatalf("PlayURL request cookie=%q fnval=%q fourk=%q", playCookie, playFnval, playFourk)
	}
	mu.Unlock()

	// PGCPlayURL also borrows VIP session for 4K / 1080P+.
	pgcPB, err := c.PGCPlayURL(ctx, 5001, 9002, 112)
	if err != nil {
		t.Fatalf("PGCPlayURL: %v", err)
	}
	if pgcPB.Quality != 112 || pgcPB.VIPProviderName != "大会员大号" || pgcPB.VIPProviderMID != 2002 {
		t.Fatalf("PGCPlayURL got quality=%d provider=%q(%d), want 112 大会员大号(2002)", pgcPB.Quality, pgcPB.VIPProviderName, pgcPB.VIPProviderMID)
	}
	mu.Lock()
	if !strings.Contains(pgcPlayCookie, "SESSDATA=SESS_VIP") {
		mu.Unlock()
		t.Fatalf("PGCPlayURL cookie = %q, want SESS_VIP", pgcPlayCookie)
	}
	mu.Unlock()

	// Interactions, watch history, and nav strictly use the active normal account (never VIP).
	if err := c.LikeVideo(ctx, "BV1test12345", true); err != nil {
		t.Fatalf("LikeVideo: %v", err)
	}
	if err := c.ReportProgress(ctx, WatchProgress{AID: 123, CID: 9001, Progress: 15}); err != nil {
		t.Fatalf("ReportProgress: %v", err)
	}
	acc, ok, err := c.NavAccount(ctx)
	if err != nil || !ok || acc.MID != 1001 {
		t.Fatalf("NavAccount = (%+v, %v, %v)", acc, ok, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for name, ck := range map[string]string{
		"LikeVideo":      likeCookie,
		"ReportProgress": progressCookie,
		"NavAccount":     navCookie,
	} {
		if !strings.Contains(ck, "SESSDATA=SESS_NORM") || strings.Contains(ck, "SESSDATA=SESS_VIP") {
			t.Fatalf("%s used wrong account cookie: %q", name, ck)
		}
	}
}

func TestVIPStreamFallbackOnExpiredSession(t *testing.T) {
	var (
		mu            sync.Mutex
		playAttempts  []string
		pgcAttempts   []string
		silentCapMode bool
	)
	const normal1080P = `{
		"quality": 80,
		"timelength": 60000,
		"accept_quality": [120, 80, 64],
		"accept_description": ["超清 4K", "高清 1080P", "高清 720P"],
		"dash": {
			"duration": 60,
			"video": [
				{"id": 80, "baseUrl": "https://upos-sz.bilivideo.com/1080p.m4s", "bandwidth": 2000000, "codecs": "avc1.640028", "codecid": 7, "width": 1920, "height": 1080, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}}
			],
			"audio": [
				{"id": 30280, "baseUrl": "https://upos-sz.bilivideo.com/audio.m4s", "bandwidth": 192000, "codecs": "mp4a.40.2", "SegmentBase": {"Initialization": "0-500", "indexRange": "501-999"}}
			]
		}
	}`
	const guestCapped480P = `{
		"quality": 32,
		"timelength": 60000,
		"accept_quality": [80, 64, 32],
		"accept_description": ["高清 1080P", "高清 720P", "清晰 480P"],
		"dash": {
			"duration": 60,
			"video": [
				{"id": 32, "baseUrl": "https://upos-sz.bilivideo.com/480p.m4s", "bandwidth": 500000, "codecs": "avc1.64001e", "codecid": 7, "width": 852, "height": 480, "SegmentBase": {"Initialization": "0-999", "indexRange": "1000-1999"}}
			],
			"audio": [
				{"id": 30216, "baseUrl": "https://upos-sz.bilivideo.com/audio.m4s", "bandwidth": 64000, "codecs": "mp4a.40.2", "SegmentBase": {"Initialization": "0-500", "indexRange": "501-999"}}
			]
		}
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ck := r.Header.Get("Cookie")
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3_FB","b_4":"B4_FB"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":0,"data":{"isLogin":true,"mid":1001,"uname":"日常小号","wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/player/wbi/playurl":
			mu.Lock()
			playAttempts = append(playAttempts, ck)
			silent := silentCapMode
			mu.Unlock()
			if strings.Contains(ck, "SESSDATA=SESS_VIP_EXPIRED") {
				if silent {
					_, _ = w.Write([]byte(`{"code":0,"data":` + guestCapped480P + `}`))
				} else {
					_, _ = w.Write([]byte(`{"code":-101,"message":"账号未登录"}`))
				}
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":` + normal1080P + `}`))
		case "/pgc/player/web/v2/playurl":
			mu.Lock()
			pgcAttempts = append(pgcAttempts, ck)
			mu.Unlock()
			if strings.Contains(ck, "SESSDATA=SESS_VIP_EXPIRED") {
				_, _ = w.Write([]byte(`{"code":-10403,"message":"vip expired"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"result":{"video_info":` + normal1080P + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{
		ProfileDir: t.TempDir(),
		HTTPClient: srv.Client(),
		BaseURL:    srv.URL,
	})
	c.SetSession(Session{
		SESSDATA:   "SESS_VIP_EXPIRED",
		BiliJCT:    "CSRF_VIP",
		DedeUserID: "2002",
		Account:    Account{MID: 2002, Name: "失效大会员", VIPType: 2, VIPStatus: 1},
	})
	c.SetSession(Session{
		SESSDATA:   "SESS_NORM",
		BiliJCT:    "CSRF_NORM",
		DedeUserID: "1001",
		Account:    Account{MID: 1001, Name: "日常小号", VIPType: 0, VIPStatus: 0},
	})

	ctx := context.Background()

	// Case 1: API error (-101) on VIP account falls back seamlessly to active normal account.
	pb, err := c.PlayURL(ctx, "BV1fallback01", 8001, 0)
	if err != nil {
		t.Fatalf("PlayURL fallback failed: %v", err)
	}
	if pb.Quality != 80 || pb.VIPProviderName != "" || pb.VIPProviderMID != 0 {
		t.Fatalf("fallback PlayURL = quality %d provider %q(%d), want 80 empty", pb.Quality, pb.VIPProviderName, pb.VIPProviderMID)
	}
	mu.Lock()
	if len(playAttempts) != 2 || !strings.Contains(playAttempts[0], "SESS_VIP_EXPIRED") || !strings.Contains(playAttempts[1], "SESS_NORM") {
		mu.Unlock()
		t.Fatalf("unexpected PlayURL attempt sequence: %+v", playAttempts)
	}
	// Case 2: Silent guest cap (480P when 1080P exists) also falls back to active normal account.
	playAttempts = nil
	silentCapMode = true
	mu.Unlock()

	pb2, err := c.PlayURL(ctx, "BV1fallback02", 8002, 0)
	if err != nil {
		t.Fatalf("PlayURL silent-cap fallback failed: %v", err)
	}
	if pb2.Quality != 80 || pb2.VIPProviderName != "" {
		t.Fatalf("silent-cap fallback PlayURL = quality %d provider %q, want 80 empty", pb2.Quality, pb2.VIPProviderName)
	}

	// Case 3: PGCPlayURL API error (-10403) falls back cleanly to active normal account.
	pgcPB, err := c.PGCPlayURL(ctx, 5002, 8003, 0)
	if err != nil {
		t.Fatalf("PGCPlayURL fallback failed: %v", err)
	}
	if pgcPB.Quality != 80 || pgcPB.VIPProviderName != "" {
		t.Fatalf("PGCPlayURL fallback = quality %d provider %q, want 80 empty", pgcPB.Quality, pgcPB.VIPProviderName)
	}
	mu.Lock()
	if len(pgcAttempts) != 2 || !strings.Contains(pgcAttempts[0], "SESS_VIP_EXPIRED") || !strings.Contains(pgcAttempts[1], "SESS_NORM") {
		mu.Unlock()
		t.Fatalf("unexpected PGCPlayURL attempt sequence: %+v", pgcAttempts)
	}
	mu.Unlock()
}
