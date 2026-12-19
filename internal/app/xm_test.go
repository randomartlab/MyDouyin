package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/media"
	"douyin/internal/xm"
)

type fakeXMAudioPlayer struct {
	mu       sync.Mutex
	url      string
	playing  bool
	ended    bool
	closed   bool
	muted    bool
	norm     bool
	volume   float64
	speed    float64
	position time.Duration
	duration time.Duration
	err      error
}

func newFakeXMAudioPlayer(url string, dur time.Duration) *fakeXMAudioPlayer {
	if dur <= 0 {
		dur = 10 * time.Minute
	}
	return &fakeXMAudioPlayer{
		url:      url,
		volume:   1,
		speed:    1,
		duration: dur,
	}
}

func (p *fakeXMAudioPlayer) Play() {
	p.mu.Lock()
	if !p.closed {
		p.playing = true
	}
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) Pause() {
	p.mu.Lock()
	p.playing = false
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) Seek(at time.Duration) {
	p.mu.Lock()
	p.position = max(0, at)
	p.ended = false
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) SetSpeed(rate float64) {
	p.mu.Lock()
	p.speed = rate
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) Ended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

func (p *fakeXMAudioPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.playing
}

func (p *fakeXMAudioPlayer) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.position
}

func (p *fakeXMAudioPlayer) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.duration
}

func (p *fakeXMAudioPlayer) SetMuted(m bool) {
	p.mu.Lock()
	p.muted = m
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) SetVolume(v float64) {
	p.mu.Lock()
	p.volume = v
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) SetLoudnessNorm(on bool) {
	p.mu.Lock()
	p.norm = on
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakeXMAudioPlayer) Close() {
	p.mu.Lock()
	p.closed = true
	p.playing = false
	p.mu.Unlock()
}

func (p *fakeXMAudioPlayer) setEnded(v bool) {
	p.mu.Lock()
	p.ended = v
	if v {
		p.playing = false
	}
	p.mu.Unlock()
}

type fakeXMAudioTracker struct {
	mu      sync.Mutex
	players []*fakeXMAudioPlayer
}

func (tr *fakeXMAudioTracker) open(_ context.Context, rawURL string, _ media.StreamOptions) (xmAudioPlayer, error) {
	p := newFakeXMAudioPlayer(rawURL, 600*time.Second)
	tr.mu.Lock()
	tr.players = append(tr.players, p)
	tr.mu.Unlock()
	return p, nil
}

func (tr *fakeXMAudioTracker) last() *fakeXMAudioPlayer {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.players) == 0 {
		return nil
	}
	return tr.players[len(tr.players)-1]
}

func tinyTestQRPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			c := color.NRGBA{255, 255, 255, 255}
			if (x+y)%2 == 0 {
				c = color.NRGBA{20, 20, 20, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type fakeXMService struct {
	mu sync.Mutex

	channels []xm.HomeChannel
	feed     xm.HomeFeed
	cats     []xm.Category
	catSort  int
	boards   []xm.RankBoard
	hotWords []string

	albums      map[string]xm.Album
	tracksPage1 []xm.Track
	tracksPage2 []xm.Track
	trackCalls  []struct {
		albumID   string
		page      int
		ascending bool
	}

	playSources map[string]xm.PlaySource
	manuscripts map[string]string
	comments    map[string][]xm.Comment

	session       xm.Session
	qrPolls       []xm.QRPollResult
	qrStarts      int
	subs          []xm.Album
	history       []xm.HistoryEntry
	reported      []xm.HistoryEntry
	mediaClient   *http.Client
	listenReports []int
	listenErr     error
}

func newFakeXMService() *fakeXMService {
	al1 := xm.Album{
		ID:         "1001",
		Title:      "三体全集有声剧",
		Author:     "喜马演播团",
		CoverURL:   "https://imagev2.xmcdn.com/group1/santi.jpg",
		Intro:      "刘慈欣科幻巨著多人精品有声剧，跨越四百年的宇宙史诗。",
		Category:   "有声书",
		TrackCount: 202,
		PlayCount:  1280000,
		Score:      9.8,
		IsFinished: true,
	}
	al2 := xm.Album{
		ID:         "1002",
		Title:      "深夜播客电台",
		Author:     "晚风主播",
		CoverURL:   "https://imagev2.xmcdn.com/group1/podcast.jpg",
		Intro:      "每晚陪你聊科技与人文。",
		Category:   "播客",
		TrackCount: 48,
		PlayCount:  56000,
		Score:      9.4,
	}

	page1 := make([]xm.Track, 200)
	for i := range 200 {
		no := i + 1
		tid := fmt.Sprintf("9%04d", no)
		page1[i] = xm.Track{
			ID:           tid,
			AlbumID:      "1001",
			AlbumTitle:   al1.Title,
			Title:        fmt.Sprintf("第%d集 宇宙闪烁", no),
			Author:       al1.Author,
			CoverURL:     al1.CoverURL,
			OrderNo:      no,
			DurationSec:  600,
			IsPaid:       no > 1,
			IsAuthorized: no <= 1,
		}
	}
	page2 := []xm.Track{
		{
			ID:           "90201",
			AlbumID:      "1001",
			AlbumTitle:   al1.Title,
			Title:        "第201集 黑暗森林法则",
			Author:       al1.Author,
			CoverURL:     al1.CoverURL,
			OrderNo:      201,
			DurationSec:  620,
			IsPaid:       true,
			IsAuthorized: true,
		},
		{
			ID:           "90202",
			AlbumID:      "1001",
			AlbumTitle:   al1.Title,
			Title:        "第202集 岁月之外",
			Author:       al1.Author,
			CoverURL:     al1.CoverURL,
			OrderNo:      202,
			DurationSec:  640,
			IsPaid:       true,
			IsAuthorized: true,
		},
	}

	return &fakeXMService{
		channels: []xm.HomeChannel{
			{PageID: 1, Title: "推荐频道", CategoryID: 0},
			{PageID: 2, Title: "科幻有声", CategoryID: 3},
		},
		feed: xm.HomeFeed{
			Shelves: []xm.Shelf{
				{ID: "s1", Title: "精品必听", Items: []xm.Album{al1, al2}},
			},
		},
		cats: []xm.Category{
			{ID: 3, Name: "youshengshu", Title: "有声书"},
			{ID: 8, Name: "boke", Title: "商业财经"},
		},
		boards: []xm.RankBoard{
			{ID: "hot", TypeID: 2, ClusterID: 1, Title: "热播总榜"},
		},
		hotWords: []string{"三体", "郭德纲", "明朝那些事儿"},
		albums: map[string]xm.Album{
			"1001": al1,
			"1002": al2,
		},
		tracksPage1: page1,
		tracksPage2: page2,
		playSources: map[string]xm.PlaySource{
			"90001": {TrackID: "90001", URL: "https://aod.cos.tx.xmcdn.com/90001.m4a", Quality: "m4a_128", Format: "m4a", DurationSec: 600},
			"90200": {TrackID: "90200", URL: "https://aod.cos.tx.xmcdn.com/90200.m4a", Quality: "m4a_64", Format: "m4a", DurationSec: 600, IsTrial: true},
			"90201": {TrackID: "90201", URL: "https://aod.cos.tx.xmcdn.com/90201.m4a", Quality: "m4a_128", Format: "m4a", DurationSec: 620},
		},
		manuscripts: map[string]string{
			"90200": "这是第二百集的声音文稿正文：叶文洁望向红岸基地的天线。",
		},
		comments: map[string][]xm.Comment{
			"90200": {
				{ID: "c1", User: "星海听客", Content: "配音太震撼了！", Likes: 42, CreatedAt: time.Now().Add(-10 * time.Minute).Unix()},
			},
		},
		mediaClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func (f *fakeXMService) HomeChannels(context.Context) ([]xm.HomeChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.channels), nil
}

func (f *fakeXMService) HomeFeed(context.Context, int, int) (xm.HomeFeed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.feed, nil
}

func (f *fakeXMService) Categories(context.Context) ([]xm.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cats), nil
}

func (f *fakeXMService) CategoryAlbums(_ context.Context, _ int, sort, page, _ int) (xm.AlbumPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catSort = sort
	return xm.AlbumPage{
		Items:   []xm.Album{f.albums["1001"], f.albums["1002"]},
		Page:    page,
		Total:   2,
		HasMore: false,
	}, nil
}

func (f *fakeXMService) RankBoards(context.Context) ([]xm.RankBoard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.boards), nil
}

func (f *fakeXMService) RankAlbums(context.Context, int, int) ([]xm.Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []xm.Album{f.albums["1001"], f.albums["1002"]}, nil
}

func (f *fakeXMService) HotWords(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.hotWords), nil
}

func (f *fakeXMService) SearchAlbums(_ context.Context, keyword string, page, _ int) (xm.AlbumPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hits []xm.Album
	for _, id := range []string{"1001", "1002"} {
		al := f.albums[id]
		if strings.Contains(al.Title, keyword) || strings.Contains(al.Category, keyword) || keyword == "三体" {
			hits = append(hits, al)
		}
	}
	return xm.AlbumPage{Items: hits, Page: page, Total: len(hits)}, nil
}

func (f *fakeXMService) SearchTracks(_ context.Context, _ string, page, _ int) (xm.TrackPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return xm.TrackPage{Items: []xm.Track{f.tracksPage1[0]}, Page: page, PageSize: 30, TotalCount: 1, MaxPage: 1}, nil
}

func (f *fakeXMService) AlbumDetail(_ context.Context, albumID string) (xm.Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if al, ok := f.albums[albumID]; ok {
		return al, nil
	}
	return xm.Album{ID: albumID, Title: "专辑 " + albumID}, nil
}

func (f *fakeXMService) AlbumTracks(_ context.Context, albumID string, page, pageSize int, ascending bool) (xm.TrackPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trackCalls = append(f.trackCalls, struct {
		albumID   string
		page      int
		ascending bool
	}{albumID: albumID, page: page, ascending: ascending})

	var items []xm.Track
	if page <= 1 {
		items = slices.Clone(f.tracksPage1)
	} else {
		items = slices.Clone(f.tracksPage2)
	}
	if !ascending {
		slices.Reverse(items)
	}
	return xm.TrackPage{
		Items:      items,
		Page:       page,
		PageSize:   pageSize,
		TotalCount: len(f.tracksPage1) + len(f.tracksPage2),
		MaxPage:    2,
		Ascending:  ascending,
		HasMore:    page < 2,
	}, nil
}

func (f *fakeXMService) TrackInfo(_ context.Context, trackID string) (xm.Track, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, tr := range f.tracksPage1 {
		if tr.ID == trackID {
			return tr, nil
		}
	}
	for _, tr := range f.tracksPage2 {
		if tr.ID == trackID {
			return tr, nil
		}
	}
	return xm.Track{ID: trackID, AlbumID: "1001", Title: "单集 " + trackID, DurationSec: 600}, nil
}

func (f *fakeXMService) ResolvePlay(_ context.Context, trackID string) (xm.PlaySource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if src, ok := f.playSources[trackID]; ok {
		return src, nil
	}
	return xm.PlaySource{
		TrackID:     trackID,
		URL:         "https://aod.cos.tx.xmcdn.com/" + trackID + ".m4a",
		Quality:     "m4a_64",
		Format:      "m4a",
		DurationSec: 600,
	}, nil
}

func (f *fakeXMService) TrackComments(_ context.Context, trackID string, page int) (xm.CommentPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return xm.CommentPage{Items: slices.Clone(f.comments[trackID]), Page: page}, nil
}

func (f *fakeXMService) TrackManuscript(_ context.Context, trackID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.manuscripts[trackID], nil
}

func (f *fakeXMService) QRStart(context.Context) (xm.QRCode, error) {
	f.mu.Lock()
	f.qrStarts++
	id := fmt.Sprintf("qr-%d", f.qrStarts)
	f.mu.Unlock()
	return xm.QRCode{
		ID:        id,
		ImagePNG:  tinyTestQRPNG(),
		ExpiresIn: 120,
	}, nil
}

func (f *fakeXMService) QRPoll(context.Context, string) (xm.QRPollResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.qrPolls) == 0 {
		return xm.QRPollResult{Status: xm.QRWaiting}, nil
	}
	next := f.qrPolls[0]
	f.qrPolls = f.qrPolls[1:]
	if next.Status == xm.QROK {
		f.session = next.Session
	}
	return next, nil
}

func (f *fakeXMService) ImportCookie(_ context.Context, raw string) (xm.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid, tok, ok := xm.NormalizeToken(strings.TrimPrefix(strings.TrimSpace(raw), "1&_token="))
	if !ok {
		return xm.Session{}, xm.ErrNeedLogin
	}
	sess := xm.Session{
		UID:      uid,
		Token:    tok,
		DeviceID: "dev-test",
		Nickname: "Cookie听友",
		IsVIP:    true,
	}
	f.session = sess
	return sess, nil
}

func (f *fakeXMService) Logout(context.Context) error {
	f.mu.Lock()
	f.session = xm.Session{}
	f.mu.Unlock()
	return nil
}

func (f *fakeXMService) LoggedIn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.session.LoggedIn()
}

func (f *fakeXMService) CurrentSession() xm.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.session
}

func (f *fakeXMService) Subscriptions(context.Context) ([]xm.Album, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.subs), nil
}

func (f *fakeXMService) IsSubscribed(albumID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, al := range f.subs {
		if al.ID == albumID {
			return true
		}
	}
	return false
}

func (f *fakeXMService) SetSubscribed(_ context.Context, album xm.Album, subscribed bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = slices.DeleteFunc(f.subs, func(a xm.Album) bool { return a.ID == album.ID })
	if subscribed {
		f.subs = append([]xm.Album{album}, f.subs...)
	}
	return nil
}

func (f *fakeXMService) History(context.Context, int, int) ([]xm.HistoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.history), nil
}

func (f *fakeXMService) ReportHistory(_ context.Context, entry xm.HistoryEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reported = append(f.reported, entry)
	f.history = slices.DeleteFunc(f.history, func(h xm.HistoryEntry) bool { return h.AlbumID == entry.AlbumID })
	f.history = append([]xm.HistoryEntry{entry}, f.history...)
	return nil
}

func (f *fakeXMService) Quota(context.Context) (xm.Quota, error) { return xm.Quota{}, nil }

func (f *fakeXMService) Maintain(context.Context) (xm.MaintainReport, error) {
	return xm.MaintainReport{Skipped: true}, nil
}

func (f *fakeXMService) MaintainDue() bool { return false }

func (f *fakeXMService) HistoryEntryFor(_ context.Context, albumID string) (xm.HistoryEntry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.history {
		if h.AlbumID == albumID {
			return h, true, nil
		}
	}
	return xm.HistoryEntry{}, false, nil
}

func (f *fakeXMService) ReportListen(_ context.Context, seconds int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listenErr != nil {
		return f.listenErr
	}
	f.listenReports = append(f.listenReports, seconds)
	return nil
}

func (f *fakeXMService) listenCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.listenReports)
}

func (f *fakeXMService) MediaClient() *http.Client { return f.mediaClient }
func (f *fakeXMService) Trim()                     {}
func (f *fakeXMService) Close() error              { return nil }

func newXMTestApp(t *testing.T, svc *fakeXMService) (*app, *ui.Tester, *fakeXMService, *fakeXMAudioTracker) {
	t.Helper()
	if svc == nil {
		svc = newFakeXMService()
	}
	tracker := &fakeXMAudioTracker{}
	dir := t.TempDir()
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 256),
		settingsFile: filepath.Join(dir, "Douyin", "settings.json"),
		volume:       0.8,
		newXMService: func(xm.Config) xm.Service { return svc },
		openXMAudio:  tracker.open,
	})
	stubOfflineServices(a)
	a.openHubLog()
	tt := newTester(a)
	tt.Frame()
	t.Cleanup(func() {
		a.xmClose()
		a.biliClose()
		a.fqClose()
		a.settingsSave.cancel()
		if a.hub != nil {
			_ = a.hub.Flush()
		}
	})
	return a, tt, svc, tracker
}

func waitXM(t *testing.T, a *app, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainPost(t, a)
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; texts=%q", what, tt.Texts())
}

func TestMyXimalayaModeRegistrationAndTenthShortcut(t *testing.T) {
	for _, alias := range []string{"ximalaya", "xmly", "xm", "myximalaya", "XIMALAYA"} {
		if got := parseAppMode(alias); got != modeXimalaya {
			t.Fatalf("parseAppMode(%q) = %v, want modeXimalaya", alias, got)
		}
	}
	if modeXimalaya.String() != "ximalaya" || modeTitle(modeXimalaya) != "MyXimalaya" || modeLogo(modeXimalaya) != ximalayaLogo {
		t.Fatalf("modeXimalaya identity mismatch: str=%q title=%q logo=%v", modeXimalaya.String(), modeTitle(modeXimalaya), modeLogo(modeXimalaya))
	}
	if paletteFor(true, modeXimalaya).accent != ximalayaAccent || paletteFor(false, modeXimalaya).accent != ximalayaAccent {
		t.Fatal("paletteFor(modeXimalaya) did not apply ximalayaAccent")
	}

	wantKey := "Ctrl+6"
	if runtime.GOOS == "darwin" {
		wantKey = "⌘6"
	}
	if got := modeKeyName(modeXimalaya); got != wantKey {
		t.Fatalf("modeKeyName(modeXimalaya) = %q, want %q", got, wantKey)
	}
	if what, ok := reservedKey(keyCombo{ui.Cmd, ui.Key6}); !ok || what != "窗口快捷键" {
		t.Fatalf("Cmd+6 reserved = (%q, %v), want 窗口快捷键", what, ok)
	}
	if what, ok := reservedKey(keyCombo{ui.Cmd | ui.Shift, ui.Key0}); ok {
		t.Fatalf("Cmd+Shift+0 should no longer be reserved, got %q", what)
	}

	a, tt, _, _ := newXMTestApp(t, nil)
	if a.xm != nil {
		t.Fatal("xmApp must remain lazily nil before entering modeXimalaya")
	}

	a.uiScale = 1.25
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.mode != modeDouyin || a.uiScale != 1 {
		t.Fatalf("Cmd+0: mode=%v uiScale=%v, want modeDouyin and zoom reset to 1", a.mode, a.uiScale)
	}

	// Cmd+6 enters Read & Audio (MyFanqie), pressing Cmd+6 again flips to MyXimalaya.
	tt.Key(ui.Cmd, ui.Key6)
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key6)
	waitXM(t, a, tt, "home feed loaded", func() bool {
		return a.mode == modeXimalaya && a.xm != nil && a.xm.feedLoaded
	})
	if !a.mainVideo.off {
		t.Fatal("mainVideo.off must be true in pure-audio modeXimalaya")
	}
}

func TestMyXimalayaBrowseDetailPlaybackPageAdvanceAndDrawers(t *testing.T) {
	a, tt, svc, tracker := newXMTestApp(t, nil)

	var awakeCalls []struct {
		on      bool
		display bool
	}
	a.keepAwake = func(_ string, display bool) func() {
		awakeCalls = append(awakeCalls, struct {
			on      bool
			display bool
		}{on: true, display: display})
		return func() {
			awakeCalls = append(awakeCalls, struct {
				on      bool
				display bool
			}{on: false, display: false})
		}
	}

	a.switchMode(modeXimalaya)
	waitXM(t, a, tt, "recommend feed", func() bool { return a.xm != nil && a.xm.feedLoaded })
	if !tt.HasText("精品必听") || !tt.HasText("三体全集有声剧") {
		t.Fatalf("recommend shelves missing; texts=%q", tt.Texts())
	}

	if err := tt.Click("分类"); err != nil {
		t.Fatalf("click 分类: %v", err)
	}
	waitXM(t, a, tt, "categories loaded", func() bool { return a.xm.catAlbums.loaded })
	if err := tt.Click("最热"); err != nil {
		t.Fatalf("click 最热: %v", err)
	}
	waitXM(t, a, tt, "category sort=3", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.catSort == 3 && a.xm.catAlbums.loaded
	})

	if err := tt.Click("榜单"); err != nil {
		t.Fatalf("click 榜单: %v", err)
	}
	waitXM(t, a, tt, "rank loaded", func() bool { return a.xm.rankLoaded })
	if !tt.HasText("#1") {
		t.Fatalf("expected #1 rank badge in 榜单; texts=%q", tt.Texts())
	}

	if err := tt.Click("三体全集有声剧"); err != nil {
		t.Fatalf("click album card: %v", err)
	}
	waitXM(t, a, tt, "album detail & tracks", func() bool {
		top := a.xm.top()
		return top != nil && top.detail != nil && top.detail.detailLoaded && top.detail.tracksLoaded
	})
	if !tt.HasText("1-200") || !tt.HasText("201-202") {
		t.Fatalf("expected 1-200 and 201-202 range pills; texts=%q", tt.Texts())
	}

	if err := tt.Click("正序"); err != nil {
		t.Fatalf("click 正序: %v", err)
	}
	waitXM(t, a, tt, "descending tracks", func() bool {
		d := a.xm.top().detail
		return d.tracksLoaded && !d.ascending && len(d.tracks) > 0 && d.tracks[0].ID == "90200"
	})
	if err := tt.Click("倒序"); err != nil {
		t.Fatalf("click 倒序: %v", err)
	}
	waitXM(t, a, tt, "ascending tracks", func() bool {
		d := a.xm.top().detail
		return d.tracksLoaded && d.ascending && len(d.tracks) > 0 && d.tracks[0].ID == "90001"
	})

	d := a.xm.top().detail
	a.xmPlayFromDetail(d, 199, 0)
	waitXM(t, a, tt, "track 200 playing", func() bool {
		return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90200"
	})
	aud200 := tracker.last()
	if aud200 == nil || !aud200.Playing() {
		t.Fatal("expected track 90200 audio player to be playing")
	}
	if !tt.HasText("试听") {
		t.Fatalf("expected 试听 badge on trial source; texts=%q", tt.Texts())
	}
	if info, showing := mygo.NowPlaying.Info(); !showing || info.Title != "第200集 宇宙闪烁" || info.Album != "三体全集有声剧" {
		t.Fatalf("NowPlaying mismatch: showing=%v info=%+v", showing, info)
	}
	if len(awakeCalls) == 0 || !awakeCalls[len(awakeCalls)-1].on || awakeCalls[len(awakeCalls)-1].display {
		t.Fatalf("syncAwake calls = %+v, want active keepAwake with display=false", awakeCalls)
	}

	if err := tt.Click("文稿"); err != nil {
		t.Fatalf("click 文稿: %v", err)
	}
	waitXM(t, a, tt, "manuscript loaded", func() bool { return a.xm.manuscript.loaded })
	if !tt.HasText("这是第二百集的声音文稿正文：叶文洁望向红岸基地的天线。") {
		t.Fatalf("manuscript text missing; texts=%q", tt.Texts())
	}
	if err := tt.Click("评论"); err != nil {
		t.Fatalf("click 评论: %v", err)
	}
	waitXM(t, a, tt, "comments loaded", func() bool { return a.xm.comments.loaded })
	if !tt.HasText("配音太震撼了！") {
		t.Fatalf("comment text missing; texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.xm.commentsOpen {
		t.Fatal("Escape did not close comments drawer")
	}

	if err := tt.Click("推荐"); err != nil {
		t.Fatalf("click 推荐: %v", err)
	}
	tt.Frame()
	if len(a.xm.stack) != 0 || !tt.HasText("第200集 宇宙闪烁") {
		t.Fatalf("persistent player bar disappeared on 推荐 root; stack=%d texts=%q", len(a.xm.stack), tt.Texts())
	}
	if err := tt.Click("打开正在播放的专辑"); err != nil {
		t.Fatalf("click player bar album info: %v", err)
	}
	tt.Frame()
	if top := a.xm.top(); top == nil || top.kind != xmPageDetail || top.detail.albumID != "1001" {
		t.Fatalf("clicking player bar did not reopen album 1001 detail: top=%+v", top)
	}

	a.xmSetSpeed(1.5)
	if a.speeds[modeXimalaya] != 1.5 || aud200.speed != 1.5 {
		t.Fatalf("speed sync failed: app=%v audio=%v", a.speeds[modeXimalaya], aud200.speed)
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.xm.player.paused || aud200.Playing() {
		t.Fatal("Space did not pause Ximalaya audio")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.xm.player.paused || !aud200.Playing() {
		t.Fatal("Space did not resume Ximalaya audio")
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if aud200.Position() != 5*time.Second {
		t.Fatalf("→ seek position = %v, want 5s", aud200.Position())
	}

	aud200.setEnded(true)
	waitXM(t, a, tt, "auto-advance to page 2 track 90201", func() bool {
		return a.xm.player.track.ID == "90201" && a.xm.player.audio != nil && !a.xm.player.loading
	})
	if a.xm.player.queuePage != 2 || !tracker.last().Playing() {
		t.Fatalf("auto-advance across page boundary: page=%d playing=%v", a.xm.player.queuePage, tracker.last().Playing())
	}
}

func TestMyXimalayaRefreshEmptyRankBoards(t *testing.T) {
	svc := newFakeXMService()
	svc.boards = nil
	a, tt, _, _ := newXMTestApp(t, svc)
	a.switchMode(modeXimalaya)
	a.xmSelectRoot(xmRootRank)
	waitXM(t, a, tt, "empty rank response", func() bool { return a.xm.boardsLoaded })

	svc.mu.Lock()
	for i := 1; i <= 100; i++ {
		svc.boards = append(svc.boards, xm.RankBoard{TypeID: 14, ClusterID: i, Title: fmt.Sprintf("新品榜 · 分类%d", i)})
	}
	svc.mu.Unlock()
	if err := tt.Click("刷新榜单"); err != nil {
		t.Fatal(err)
	}
	waitXM(t, a, tt, "rank albums after refresh", func() bool { return len(a.xm.rankAlbums) > 0 })
	if !tt.HasText("#1") {
		t.Fatal("rank filters pushed the first album out of view")
	}
}

func TestMyXimalayaSubscriptionAuthAndHubResume(t *testing.T) {
	a, tt, svc, tracker := newXMTestApp(t, nil)
	a.switchMode(modeXimalaya)
	waitXM(t, a, tt, "recommend feed", func() bool { return a.xm != nil && a.xm.feedLoaded })

	a.xmOpenAlbum(svc.albums["1001"])
	waitXM(t, a, tt, "detail loaded", func() bool {
		return a.xm.top() != nil && a.xm.top().detail.detailLoaded
	})
	if err := tt.Click("订阅"); err != nil {
		t.Fatalf("click 订阅 button on detail: %v", err)
	}
	waitXM(t, a, tt, "subscribed", func() bool { return svc.IsSubscribed("1001") })
	if !tt.HasText("已订阅") {
		t.Fatalf("expected 已订阅 state; texts=%q", tt.Texts())
	}

	a.xmSelectRoot(xmRootSub)
	waitXM(t, a, tt, "subscriptions root loaded", func() bool { return a.xm.subsLoaded })
	if !tt.HasText("三体全集有声剧") {
		t.Fatalf("subscribed album missing in 订阅 view; texts=%q", tt.Texts())
	}

	svc.mu.Lock()
	svc.qrPolls = []xm.QRPollResult{
		{Status: xm.QRExpired, Message: "二维码已过期"},
		{Status: xm.QROK, Session: xm.Session{UID: "88001", Token: "88001&qr_secret", Nickname: "扫码会员", IsVIP: true}},
	}
	svc.mu.Unlock()

	if err := tt.Click("登录"); err != nil {
		t.Fatalf("click 登录: %v", err)
	}
	a.xm.auth.qrPollInterval = 15 * time.Millisecond
	a.xmStartQR()
	waitXM(t, a, tt, "QR expired state", func() bool { return a.xm.auth.qrStatus == xm.QRExpired })
	if !tt.HasText("二维码已过期") {
		t.Fatalf("expected expired QR overlay; texts=%q", tt.Texts())
	}
	if err := tt.Click("点击刷新"); err != nil {
		t.Fatalf("click 点击刷新: %v", err)
	}
	waitXM(t, a, tt, "QR login complete", func() bool { return a.xm.signedIn && !a.xm.auth.open })
	if a.xm.session.Nickname != "扫码会员" || !tt.HasText("扫码会员") {
		t.Fatalf("expected signed-in capsule 扫码会员; session=%+v texts=%q", a.xm.session, tt.Texts())
	}

	if err := tt.Click("扫码会员"); err != nil {
		t.Fatalf("click account capsule: %v", err)
	}
	tt.Frame()
	if err := tt.Click("退出登录"); err != nil {
		t.Fatalf("click 退出登录: %v", err)
	}
	waitXM(t, a, tt, "logged out", func() bool { return !a.xm.signedIn && !a.xm.accountOpen })
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if err := tt.Click("登录"); err != nil {
		t.Fatalf("click 登录 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Cookie 导入"); err != nil {
		t.Fatalf("click Cookie 导入 tab: %v", err)
	}
	tt.Frame()
	a.xm.auth.cookieInput = "1&_token=66002&cookie_secret_xyz"
	if err := tt.Click("导入并登录"); err != nil {
		t.Fatalf("click 导入并登录: %v", err)
	}
	waitXM(t, a, tt, "cookie login complete", func() bool { return a.xm.signedIn && !a.xm.auth.open })
	if a.xm.session.UID != "66002" || a.xm.session.Nickname != "Cookie听友" {
		t.Fatalf("cookie login session = %+v", a.xm.session)
	}

	if modeHubSource(modeXimalaya) != hub.Ximalaya || !hubPortrait(hub.Ximalaya) || hubSourceColor(hub.Ximalaya) != ximalayaAccent {
		t.Fatal("hub Ximalaya metadata wiring mismatch")
	}
	var xmProv hub.Provider
	for _, p := range a.hubProviders() {
		if p.Source() == hub.Ximalaya {
			xmProv = p
			break
		}
	}
	if xmProv == nil {
		t.Fatal("xmHubProvider not registered in hubProviders()")
	}
	hits, err := xmProv.Search(context.Background(), "三体")
	if err != nil || len(hits) == 0 || hits[0].ID != "1001" {
		t.Fatalf("xmHubProvider.Search = (%+v, %v), want album 1001", hits, err)
	}

	a.switchMode(modeDouyin)
	tt.Frame()
	a.hubOpenItem(hub.Item{
		Source:   hub.Ximalaya,
		ID:       "1001",
		Title:    "三体全集有声剧",
		Author:   "喜马演播团",
		Episode:  201,
		Ref:      90201,
		Duration: 620 * time.Second,
		Progress: 95 * time.Second,
	})
	waitXM(t, a, tt, "hub resume in modeXimalaya", func() bool {
		return a.mode == modeXimalaya && a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90201"
	})
	resumed := tracker.last()
	if resumed == nil || resumed.Position() != 95*time.Second || !resumed.Playing() {
		t.Fatalf("hubOpenItem resume: pos=%v playing=%v, want 95s playing", resumed.Position(), resumed.Playing())
	}

	a.switchMode(modeDouyin)
	a.applyLaunchCLI([]string{"xm", "三体"})
	waitXM(t, a, tt, "cli xm search loaded", func() bool {
		return a.mode == modeXimalaya && a.xm != nil && a.xm.top() != nil && a.xm.top().kind == xmPageSearch && a.xm.top().search.albums.loaded
	})
}

func startXMQuotaPlayback(t *testing.T, a *app, tt *ui.Tester, svc *fakeXMService, tracker *fakeXMAudioTracker, trackID string) *fakeXMAudioPlayer {
	t.Helper()
	a.switchMode(modeXimalaya)
	waitXM(t, a, tt, "recommend feed", func() bool { return a.xm != nil && a.xm.feedLoaded })
	a.xmOpenTrackStream(xm.Album{ID: "1001", Title: "三体全集有声剧"}, xm.Track{ID: trackID, AlbumID: "1001", Title: "第N集"}, 0, false)
	waitXM(t, a, tt, "quota track playing", func() bool {
		return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == trackID
	})
	svc.mu.Lock()
	wantQuota := svc.playSources[trackID].RequiresQuota
	svc.mu.Unlock()
	if a.xm.player.source.RequiresQuota != wantQuota {
		t.Fatalf("player.source.RequiresQuota = %v, want %v", a.xm.player.source.RequiresQuota, wantQuota)
	}
	return tracker.last()
}

// xmTickAged simulates one xmTick after the given wall-clock time passed,
// backdating the tick baseline instead of sleeping.
func xmTickAged(a *app, age time.Duration) {
	pl := &a.xm.player
	pl.listenLastTick = time.Now().Add(-age)
	a.xmTick()
}

func waitXMListenReports(t *testing.T, a *app, tt *ui.Tester, svc *fakeXMService, n int) {
	t.Helper()
	waitXM(t, a, tt, fmt.Sprintf("%d listen reports", n), func() bool {
		return len(svc.listenCalls()) >= n
	})
}

func TestMyXimalayaListenQuotaMetering(t *testing.T) {
	quotaTrack := func() xm.PlaySource {
		return xm.PlaySource{TrackID: "90001", URL: "https://aod.cos.tx.xmcdn.com/90001.m4a", Quality: "m4a_128", Format: "m4a", DurationSec: 600, RequiresQuota: true}
	}
	agedStep := xmListenMaxTickDt + time.Second

	t.Run("threshold flush weighs speed and paused time never accrues", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = quotaTrack()
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		aud := startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		if !aud.Playing() {
			t.Fatal("fake audio not playing")
		}
		pl := &a.xm.player

		// Seed the wall-clock baseline, then 12 ticks at the capped 5s step
		// accrue exactly 60s and flush once.
		a.xmTick()
		for i := 0; i < 12; i++ {
			xmTickAged(a, agedStep)
		}
		waitXMListenReports(t, a, tt, svc, 1)
		if got := svc.listenCalls(); len(got) != 1 || got[0] != 60 {
			t.Fatalf("listen reports = %v, want exactly one debit of 60s", got)
		}
		if int(pl.listenAcc)+pl.listenDebt != 0 {
			t.Fatalf("unreported seconds after clean flush: acc=%v debt=%d, want 0", pl.listenAcc, pl.listenDebt)
		}

		// Paused wall time must not accrue.
		a.xmSetPaused(true)
		a.xmTick()
		before := pl.listenAcc
		for i := 0; i < 3; i++ {
			xmTickAged(a, agedStep)
		}
		if pl.listenAcc != before {
			t.Fatalf("paused listenAcc %v -> %v, want unchanged", before, pl.listenAcc)
		}
		a.xmSetPaused(false)

		// 2x playback debits content seconds, not wall seconds.
		a.xmSetSpeed(2)
		a.xmTick()
		before = pl.listenAcc
		for i := 0; i < 5; i++ {
			xmTickAged(a, agedStep)
		}
		if gained := pl.listenAcc - before; math.Abs(gained-50) > 1e-6 {
			t.Fatalf("2x listenAcc gain = %v over 25 wall seconds, want 50 content seconds", gained)
		}
		xmTickAged(a, agedStep)
		waitXMListenReports(t, a, tt, svc, 2)
		got := svc.listenCalls()
		if len(got) != 2 || got[1] != 60 {
			t.Fatalf("second flush = %v, want [60 60] (60 content seconds at 2x)", got)
		}
		if sum := got[0] + got[1]; sum != 120 {
			t.Fatalf("total debited = %d, want 120", sum)
		}
	})

	t.Run("failed flush posts the seconds back as debt", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = quotaTrack()
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		pl := &a.xm.player

		svc.mu.Lock()
		svc.listenErr = errors.New("network down")
		svc.mu.Unlock()
		a.xmTick()
		for i := 0; i < 12; i++ {
			xmTickAged(a, agedStep)
		}
		waitXM(t, a, tt, "listen debt written back", func() bool { return pl.listenDebt == 60 })
		if got := svc.listenCalls(); len(got) != 0 {
			t.Fatalf("failed reports must not be recorded, got %v", got)
		}
		if int(pl.listenAcc) != 0 {
			t.Fatalf("listenAcc = %v after failed flush, want 0 (seconds live in debt)", pl.listenAcc)
		}

		svc.mu.Lock()
		svc.listenErr = nil
		svc.mu.Unlock()
		for i := 0; i < 12; i++ {
			xmTickAged(a, agedStep)
		}
		waitXMListenReports(t, a, tt, svc, 1)
		if got := svc.listenCalls(); len(got) != 1 || got[0] != 120 {
			t.Fatalf("retry flush = %v, want one debit of 120s (60 debt + 60 new)", got)
		}
		if pl.listenDebt != 0 {
			t.Fatalf("listenDebt = %d after successful retry, want 0", pl.listenDebt)
		}
	})

	t.Run("free playback never reports a second", func(t *testing.T) {
		svc := newFakeXMService()

		a, tt, _, tracker := newXMTestApp(t, svc)
		aud := startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		pl := &a.xm.player
		if pl.source.RequiresQuota {
			t.Fatal("default 90001 source must not require quota")
		}

		a.xmTick()
		for i := 0; i < 20; i++ {
			xmTickAged(a, agedStep)
		}
		if pl.listenAcc != 0 || pl.listenDebt != 0 {
			t.Fatalf("free playback ledger: acc=%v debt=%d, want both zero", pl.listenAcc, pl.listenDebt)
		}
		aud.setEnded(true)
		a.xmTick()
		drainXMPosts(a)
		if got := svc.listenCalls(); len(got) != 0 {
			t.Fatalf("free playback reported %v, want no ReportListen calls at all", got)
		}
	})

	t.Run("track switch flushes the outgoing track once", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = quotaTrack()
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		pl := &a.xm.player

		a.xmTick()
		for i := 0; i < 5; i++ {
			xmTickAged(a, agedStep)
		}
		if int(pl.listenAcc) != 25 {
			t.Fatalf("listenAcc = %v before switch, want 25 whole seconds", pl.listenAcc)
		}
		a.xmOpenTrackStream(xm.Album{ID: "1001"}, xm.Track{ID: "90002", AlbumID: "1001", Title: "下一集"}, 0, false)
		if pl.listenAcc != 0 || pl.listenDebt != 0 || !pl.listenLastTick.IsZero() {
			t.Fatalf("ledger not reset on switch: acc=%v debt=%d lastTick=%v", pl.listenAcc, pl.listenDebt, pl.listenLastTick)
		}
		waitXMListenReports(t, a, tt, svc, 1)
		if got := svc.listenCalls(); len(got) != 1 || got[0] != 25 {
			t.Fatalf("switch flush = %v, want one debit of the 25 accrued seconds", got)
		}
	})

	t.Run("track end flushes the remainder", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = quotaTrack()
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		aud := startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")

		a.xmTick()
		for i := 0; i < 5; i++ {
			xmTickAged(a, agedStep)
		}
		aud.setEnded(true)
		a.xmTick()
		waitXMListenReports(t, a, tt, svc, 1)
		if got := svc.listenCalls(); len(got) != 1 || got[0] != 25 {
			t.Fatalf("end-of-track flush = %v, want one debit of 25s", got)
		}
	})
}

func drainXMPosts(a *app) {
	for {
		select {
		case fn := <-a.posted:
			fn()
		default:
			return
		}
	}
}

func TestMyXimalayaCrossDeviceResume(t *testing.T) {
	t.Run("newer cloud position for same track overrides local resume", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = xm.PlaySource{TrackID: "90001", URL: "https://aod.cos.tx.xmcdn.com/90001.m4a", DurationSec: 600}
		svc.history = []xm.HistoryEntry{{
			AlbumID:     "1001",
			TrackID:     "90001",
			PositionSec: 320,
			UpdatedAt:   time.Now(), // phone played it just now
		}}
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		a.switchMode(modeXimalaya)
		// Local resume exists but is older than the cloud entry.
		a.xm.hist = []xm.HistoryEntry{{
			AlbumID:     "1001",
			TrackID:     "90001",
			PositionSec: 40,
			UpdatedAt:   time.Now().Add(-time.Hour),
		}}
		aud := startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		if got := aud.Position(); got != 320*time.Second {
			t.Fatalf("resume position = %v, want 320s from the newer cloud entry", got)
		}
	})

	t.Run("stale cloud entry keeps the local resume", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = xm.PlaySource{TrackID: "90001", URL: "https://aod.cos.tx.xmcdn.com/90001.m4a", DurationSec: 600}
		svc.history = []xm.HistoryEntry{{
			AlbumID:     "1001",
			TrackID:     "90001",
			PositionSec: 320,
			UpdatedAt:   time.Now().Add(-time.Hour), // cloud is older
		}}
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		a.switchMode(modeXimalaya)
		a.xm.hist = []xm.HistoryEntry{{
			AlbumID:     "1001",
			TrackID:     "90001",
			PositionSec: 40,
			UpdatedAt:   time.Now(), // local is newer
		}}
		a.xmOpenTrackStream(xm.Album{ID: "1001"}, xm.Track{ID: "90001", AlbumID: "1001", Title: "第N集"}, 40*time.Second, false)
		waitXM(t, a, tt, "track playing", func() bool {
			return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90001"
		})
		aud := tracker.last()
		if got := aud.Position(); got != 40*time.Second {
			t.Fatalf("resume position = %v, want local 40s to win over stale cloud", got)
		}
	})

	t.Run("cloud entry for a different track does not hijack the pick", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		svc.playSources["90001"] = xm.PlaySource{TrackID: "90001", URL: "https://aod.cos.tx.xmcdn.com/90001.m4a", DurationSec: 600}
		svc.history = []xm.HistoryEntry{{
			AlbumID:     "1001",
			TrackID:     "90999", // phone listened to ANOTHER episode
			PositionSec: 500,
			UpdatedAt:   time.Now(),
		}}
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		a.switchMode(modeXimalaya)
		// The user explicitly clicked episode 90001 at 30s; the phone's
		// episode 90999 must not override that.
		a.xmOpenTrackStream(xm.Album{ID: "1001"}, xm.Track{ID: "90001", AlbumID: "1001", Title: "第N集"}, 30*time.Second, false)
		waitXM(t, a, tt, "picked track playing", func() bool {
			return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90001"
		})
		aud := tracker.last()
		if got := aud.Position(); got != 30*time.Second {
			t.Fatalf("resume position = %v, want the explicit 30s pick, not cloud 500s", got)
		}
	})
}

func TestMyXimalayaMineAndHistoryDockNavigation(t *testing.T) {
	svc := newFakeXMService()
	svc.mu.Lock()
	svc.session = xm.Session{UID: "88001", Token: "88001&sec", Nickname: "听友"}
	svc.subs = []xm.Album{svc.albums["1002"]}
	svc.history = []xm.HistoryEntry{{
		AlbumID:     "1001",
		AlbumTitle:  "三体全集有声剧",
		CoverURL:    svc.albums["1001"].CoverURL,
		TrackID:     "90201",
		TrackTitle:  "第201集 黑暗森林法则",
		OrderNo:     201,
		PositionSec: 185,
		DurationSec: 620,
		UpdatedAt:   time.Now(),
	}}
	svc.mu.Unlock()

	a, tt, _, tracker := newXMTestApp(t, svc)
	a.switchMode(modeXimalaya)
	waitXM(t, a, tt, "recommend feed loaded", func() bool { return a.xm != nil && a.xm.feedLoaded })

	if _, ok := tt.Find("我的"); !ok {
		t.Fatalf("left rail missing 我的 entry; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("历史"); !ok {
		t.Fatalf("left rail missing 历史 entry; texts=%q", tt.Texts())
	}

	// Clicking 历史 on the left rail navigates straight to 收听历史 with cloud items.
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("click 历史: %v", err)
	}
	waitXM(t, a, tt, "history loaded via dock", func() bool {
		return a.xm.root == xmRootSub && a.xm.subTab == xmSubHistory && a.xm.histLoaded
	})
	if !tt.HasText("收听历史") || !tt.HasText("三体全集有声剧") || !tt.HasText("第201集 黑暗森林法则") {
		t.Fatalf("history view missing cloud history entry; texts=%q", tt.Texts())
	}
	if tt.HasText("深夜播客电台") {
		t.Fatalf("历史 tab should show only listening history, not subscriptions; texts=%q", tt.Texts())
	}

	// Clicking 我的 on the left rail switches to the combined 我的 view (subscriptions + history).
	if err := tt.Click("我的"); err != nil {
		t.Fatalf("click 我的: %v", err)
	}
	waitXM(t, a, tt, "mine view shows both subs and history", func() bool {
		return a.xm.root == xmRootSub && a.xm.subTab == xmSubAll && a.xm.subsLoaded && a.xm.histLoaded
	})
	if !tt.HasText("深夜播客电台") || !tt.HasText("三体全集有声剧") {
		t.Fatalf("我的 view should show both subscribed albums and history; texts=%q", tt.Texts())
	}

	// Clicking 历史 again and clicking the history row resumes playback at 185s.
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("click 历史 again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("三体全集有声剧"); err != nil {
		t.Fatalf("click history row: %v", err)
	}
	waitXM(t, a, tt, "history row resumed track 90201", func() bool {
		return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90201"
	})
	if got := tracker.last().Position(); got != 185*time.Second {
		t.Fatalf("resumed position = %v, want 185s", got)
	}
}

func TestMyXimalayaCrossModeBackgroundPlayback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("keeps playing, checkpoints, updates tray and auto-advances while reading in modeFanqie", func(t *testing.T) {
		svc := newFakeXMService()
		svc.mu.Lock()
		src200 := svc.playSources["90200"]
		src200.RequiresQuota = true
		svc.playSources["90200"] = src200
		svc.mu.Unlock()

		a, tt, _, tracker := newXMTestApp(t, svc)
		t.Cleanup(func() { a.fqClose() })

		a.switchMode(modeXimalaya)
		waitXM(t, a, tt, "recommend feed", func() bool { return a.xm != nil && a.xm.feedLoaded })
		a.xmOpenAlbum(svc.albums["1001"])
		waitXM(t, a, tt, "album detail & tracks", func() bool {
			top := a.xm.top()
			return top != nil && top.detail != nil && top.detail.detailLoaded && top.detail.tracksLoaded
		})

		a.xmPlayFromDetail(a.xm.top().detail, 199, 0)
		waitXM(t, a, tt, "track 90200 playing", func() bool {
			return a.xm.player.audio != nil && !a.xm.player.loading && a.xm.player.track.ID == "90200"
		})
		aud200 := tracker.last()
		if aud200 == nil || !aud200.Playing() {
			t.Fatal("track 90200 did not start playing")
		}

		// Switch to MyFanqie to read a novel while listening.
		a.switchMode(modeFanqie)
		if a.mode != modeFanqie {
			t.Fatalf("mode = %v, want modeFanqie", a.mode)
		}
		if !a.xmActivelyPlaying() || !aud200.Playing() {
			t.Fatal("switching to modeFanqie stopped background Ximalaya playback")
		}
		if a.xm.player.bgStop == nil {
			t.Fatal("background Ximalaya tick loop did not start after leaving modeXimalaya")
		}
		if info, showing := mygo.NowPlaying.Info(); !showing || info.State != mygo.PlaybackPlaying || info.Title != "第200集 宇宙闪烁" {
			t.Fatalf("NowPlaying lost after switching to modeFanqie: showing=%v info=%+v", showing, info)
		}
		if a.playToggle() == nil {
			t.Fatal("playToggle() returned nil while Ximalaya is actively playing in background")
		}
		var labels []string
		for _, item := range a.trayMenuItems() {
			if item.Label != "" {
				labels = append(labels, item.Label)
			}
		}
		for _, want := range []string{"第200集 宇宙闪烁", tl("暂停"), tl("上一集"), tl("下一集"), tl("停止")} {
			if !slices.Contains(labels, want) {
				t.Fatalf("trayMenuItems() = %v, missing %q", labels, want)
			}
		}

		// Checkpoint progress and accrue quota while still in modeFanqie.
		aud200.mu.Lock()
		aud200.position = 75 * time.Second
		aud200.mu.Unlock()
		a.xm.player.lastReportAt = time.Now().Add(-xmCheckpointEvery - time.Second)
		a.xm.player.listenLastTick = time.Now().Add(-xmListenMaxTickDt)
		a.xmBgTick()
		waitXM(t, a, tt, "background progress checkpoint", func() bool {
			svc.mu.Lock()
			defer svc.mu.Unlock()
			for _, r := range svc.reported {
				if r.TrackID == "90200" && r.PositionSec == 75 {
					return true
				}
			}
			return false
		})
		if a.xm.player.listenAcc <= 0 {
			t.Fatal("background listen quota did not accrue while in modeFanqie")
		}

		// Auto-advance across the 200-track page boundary while remaining in modeFanqie.
		aud200.setEnded(true)
		a.xmBgTick()
		waitXM(t, a, tt, "background auto-advance to track 90201", func() bool {
			return a.xm.player.track.ID == "90201" && a.xm.player.audio != nil && !a.xm.player.loading
		})
		if a.mode != modeFanqie {
			t.Fatalf("mode changed to %v during background auto-advance, want modeFanqie", a.mode)
		}
		if a.xm.player.queuePage != 2 || !tracker.last().Playing() {
			t.Fatalf("background auto-advance state: page=%d playing=%v", a.xm.player.queuePage, tracker.last().Playing())
		}
		if info, showing := mygo.NowPlaying.Info(); !showing || info.Title != "第201集 黑暗森林法则" {
			t.Fatalf("NowPlaying after background auto-advance: showing=%v info=%+v", showing, info)
		}

		// Returning to modeXimalaya stops the background loop without interrupting playback.
		a.switchMode(modeXimalaya)
		if a.xm.player.bgStop != nil {
			t.Fatal("background tick loop stayed running after returning to modeXimalaya")
		}
		if !tracker.last().Playing() {
			t.Fatal("returning to modeXimalaya interrupted active audio")
		}
	})

	t.Run("pauses cleanly on auto-playing modeDouyin, video conflict, stealth hide, and tray pause", func(t *testing.T) {
		a, tt, svc, tracker := newXMTestApp(t, nil)
		t.Cleanup(func() {
			a.fqClose()
			a.biliClose()
		})

		aud := startXMQuotaPlayback(t, a, tt, svc, tracker, "90001")
		if !aud.Playing() {
			t.Fatal("track 90001 did not start playing")
		}

		// Browse-first modeFanqie keeps audio playing; switching into auto-playing modeDouyin pauses it.
		a.switchMode(modeFanqie)
		if !a.xmActivelyPlaying() {
			t.Fatal("modeFanqie should keep Ximalaya playing")
		}
		a.switchMode(modeDouyin)
		if !a.xm.player.paused || aud.Playing() {
			t.Fatal("switching to auto-playing modeDouyin did not pause background Ximalaya")
		}
		if a.xm.player.bgStop != nil {
			t.Fatal("background tick loop stayed running after pausing for modeDouyin")
		}

		// Resume in browse-first modeBili, then start a Bili video player -> Ximalaya pauses automatically.
		a.switchMode(modeXimalaya)
		a.xmSetPaused(false)
		if !a.xmActivelyPlaying() {
			t.Fatal("failed to resume Ximalaya")
		}
		a.switchMode(modeBili)
		if !a.xmActivelyPlaying() {
			t.Fatal("browsing modeBili grid should keep Ximalaya playing until a video starts")
		}
		a.bili.stack = []*biliPage{{kind: biliPagePlayer}}
		a.bili.player = &biliPlayer{paused: false, finished: false}
		a.xmBgTick()
		if !a.xm.player.paused || aud.Playing() {
			t.Fatal("starting Bili video playback did not pause background Ximalaya")
		}
		a.bili.stack = nil
		a.bili.player = nil

		// Stealth mode pauses & restores background Ximalaya while reading in modeFanqie.
		a.switchMode(modeFanqie)
		a.xmSetPaused(false)
		if !a.xmActivelyPlaying() {
			t.Fatal("failed to resume background Ximalaya in modeFanqie")
		}
		a.stealthPausePlayback(nil)
		if !a.xm.player.paused || aud.Playing() || a.stealth.resume == nil {
			t.Fatalf("stealthPausePlayback did not pause background Ximalaya: paused=%v playing=%v resume=%v", a.xm.player.paused, aud.Playing(), a.stealth.resume != nil)
		}
		a.stealthRestorePlayback(false)
		if a.xm.player.paused || !aud.Playing() {
			t.Fatal("stealthRestorePlayback did not resume background Ximalaya")
		}

		// Tray hide respects trayKeepsPlaying while in modeFanqie.
		a.trayKeepsPlaying = true
		a.pauseForTray()
		if !a.xmActivelyPlaying() {
			t.Fatal("pauseForTray paused Ximalaya when trayKeepsPlaying=true")
		}
		a.trayKeepsPlaying = false
		a.pauseForTray()
		if !a.xm.player.paused || aud.Playing() {
			t.Fatal("pauseForTray did not pause background Ximalaya when trayKeepsPlaying=false")
		}
		var pausedLabels []string
		for _, item := range a.trayMenuItems() {
			if item.Label != "" {
				pausedLabels = append(pausedLabels, item.Label)
			}
		}
		if !slices.Contains(pausedLabels, tl("播放")) {
			t.Fatalf("trayMenuItems() after pause = %v, want %q", pausedLabels, tl("播放"))
		}
	})
}
