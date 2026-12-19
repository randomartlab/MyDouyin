package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
	"douyin/internal/media"
)

func pgcTestSeason() bili.PGCSeason {
	return bili.PGCSeason{
		SeasonID: 47836, Title: "测试番剧", Kind: 1,
		Episodes: []bili.PGCEpisode{
			{EPID: 1001, AID: 1, CID: 2001, BVID: "BV1ep1000001", Title: "1", Duration: 24 * time.Minute},
			{EPID: 1002, AID: 2, CID: 2002, BVID: "BV1ep2000002", Title: "2", Duration: 24 * time.Minute},
			{EPID: 1003, AID: 3, CID: 2003, BVID: "BV1ep3000003", Title: "3", Duration: 24 * time.Minute},
		},
	}
}

// A season picks up at the later episode either side saw, the further place
// within one, and past an episode watched to its last seconds.
func TestPGCResumeAt(t *testing.T) {
	t.Parallel()
	eps := pgcTestSeason().Episodes
	local := func(ref int64, pos time.Duration) *hub.Item {
		return &hub.Item{Source: hub.Bili, ID: "ss47836", Ref: ref, Progress: pos, Duration: 24 * time.Minute}
	}
	cloud := func(ep int64, at time.Duration) *bili.PGCUserStatus {
		return &bili.PGCUserStatus{LastEPID: ep, LastTime: at}
	}
	for _, tc := range []struct {
		name   string
		local  *hub.Item
		cloud  *bili.PGCUserStatus
		want   pgcSpot
		wantOK bool
	}{
		{"nothing known", nil, nil, pgcSpot{}, false},
		{"local only", local(1003, 10*time.Minute), nil, pgcSpot{2, 10 * time.Minute}, true},
		{"cloud only, signed in elsewhere", nil, cloud(1002, 5*time.Minute), pgcSpot{1, 5 * time.Minute}, true},
		{"later episode stands", local(1002, 20*time.Minute), cloud(1003, time.Minute), pgcSpot{2, time.Minute}, true},
		{"same episode, further place", local(1002, 3*time.Minute), cloud(1002, 9*time.Minute), pgcSpot{1, 9 * time.Minute}, true},
		{"within 5s of the end moves on", local(1001, 24*time.Minute-4*time.Second), nil, pgcSpot{1, 0}, true},
		{"cloud watched through moves on", nil, cloud(1001, -time.Second), pgcSpot{1, 0}, true},
		{"last episode watched through starts it over", local(1003, 24*time.Minute), nil, pgcSpot{2, 0}, true},
		{"first episode at its start is nothing to pick up", local(1001, 0), nil, pgcSpot{}, false},
		{"older record by number", &hub.Item{Episode: 2, Progress: time.Minute}, nil, pgcSpot{1, time.Minute}, true},
		{"episode no longer listed", local(9999, time.Minute), nil, pgcSpot{}, false},
	} {
		got, ok := pgcResumeAt(eps, tc.local, tc.cloud)
		if ok != tc.wantOK || (ok && got != tc.want) {
			t.Errorf("%s: pgcResumeAt = %+v, %v; want %+v, %v", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func newPGCResumeApp(t *testing.T, svc *stubBiliService) (*app, *ui.Tester, *biliOpenedPlayers) {
	t.Helper()
	svc.pgcDetailFn = func(context.Context, int64, int64) (bili.PGCSeason, error) { return pgcTestSeason(), nil }
	a, tt, opened := newBiliTestApp(t, svc)
	a.openBiliStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 24 * time.Minute, volume: 1, speed: 1}
		opened.add(fp)
		return players{vp: fp}, nil
	}
	a.hub, _ = hub.OpenLog("")
	a.switchMode(modeBili)
	a.bili.signedIn = svc.loggedIn
	return a, tt, opened
}

func TestBiliPGCDrawer(t *testing.T) {
	for _, tc := range []struct {
		name string
		page bili.CommentPage
		want int
	}{
		{"comments", bili.CommentPage{Total: 1, Items: []bili.Comment{{RPID: 1, Content: "首条评论"}}}, biliDrawerTabComments},
		{"empty", bili.CommentPage{}, biliDrawerTabParts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, _ := newPGCResumeApp(t, &stubBiliService{
				commentsFn: func(context.Context, int64, string, int) (bili.CommentPage, error) { return tc.page, nil },
			})
			a.biliOpenPGC(47836, 0, "测试番剧", "")
			bp := a.bili.player
			waitUntil(t, a, tt, "episode comments", func() bool { return bp.comments.loaded })
			tt.Frame()
			if bp.drawerTab != tc.want {
				t.Fatalf("selected tab %d, want %d", bp.drawerTab, tc.want)
			}
		})
	}
}

// Opened from a card, a season waits for B站's word, picks up where it was
// left, says so once the picture shows, and 从头播放 takes the episode back
// to its start (#302).
func TestBiliPGCOpensWhereLeft(t *testing.T) {
	t.Parallel()
	asked := make(chan int64, 1)
	svc := &stubBiliService{loggedIn: true}
	svc.pgcStatusFn = func(_ context.Context, sid int64) (bili.PGCUserStatus, error) {
		asked <- sid
		return bili.PGCUserStatus{Follow: true, LastEPID: 1003, LastTime: 10 * time.Minute}, nil
	}
	var mu sync.Mutex
	var reported []bili.WatchProgress
	svc.reportProgFn = func(_ context.Context, w bili.WatchProgress) error {
		mu.Lock()
		reported = append(reported, w)
		mu.Unlock()
		return nil
	}
	a, tt, opened := newPGCResumeApp(t, svc)
	// This machine saw an earlier episode; B站 saw the third.
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1001, Episode: 1, Progress: 20 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 0, "测试番剧", "")
	waitUntil(t, a, tt, "third episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if sid := <-asked; sid != 47836 {
		t.Fatalf("user/status asked for season %d", sid)
	}
	bp := a.bili.player
	if bp.pgcEpIdx != 2 {
		t.Fatalf("pgcEpIdx = %d, want 2 (第3话)", bp.pgcEpIdx)
	}
	fp := opened.at(opened.len() - 1)
	if seeks := fp.seekLog(); len(seeks) == 0 || seeks[len(seeks)-1] != 10*time.Minute {
		t.Fatalf("seeks = %v, want one to 10:00", seeks)
	}
	waitUntil(t, a, tt, "hint shown", func() bool { return tt.HasText("已为您定位到上次播放 第3话 10:00") })
	if got := english("已为您定位到上次播放 第3话 10:00"); got != "Picked up where you left off: Episode 3 10:00" {
		t.Fatalf("English hint = %q", got)
	}

	if err := tt.Click("从头播放"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if seeks := fp.seekLog(); seeks[len(seeks)-1] != 0 {
		t.Fatalf("从头播放 seeks = %v, want the last at 0", seeks)
	}
	if tt.HasText("从头播放") {
		t.Fatal("hint still shown after 从头播放")
	}

	// What it reports goes to B站 as the season's episode.
	a.biliReportProgress(bp, 30*time.Second, true)
	waitUntil(t, a, tt, "progress reported", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(reported) > 0 && reported[len(reported)-1].Progress == 30*time.Second
	})
	mu.Lock()
	w := reported[len(reported)-1]
	mu.Unlock()
	if w.SeasonID != 47836 || w.EPID != 1003 || w.Kind != 1 || w.AID != 3 || w.CID != 2003 || w.Progress != 30*time.Second {
		t.Fatalf("reported %+v", w)
	}
	if it, ok := a.hub.Get(hub.Bili, "ss47836"); !ok || it.Ref != 1003 || it.Episode != 3 || it.Progress != 30*time.Second {
		t.Fatalf("local record = %+v, %v", it, ok)
	}
}

func TestBiliDynamicOpensUpdatedEpisode(t *testing.T) {
	svc := &stubBiliService{loggedIn: true, dynamicFn: func(context.Context, bili.DynamicQuery) (bili.DynamicPage, error) {
		ep := bili.Video{EPID: 1002, Title: "测试番剧 第2话", TName: "番剧"}
		return bili.DynamicPage{Items: []bili.Video{ep, ep}}, nil
	}}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "episode visible", func() bool { return tt.HasText("测试番剧 第2话") })
	if len(a.bili.dynamic.items) != 1 {
		t.Fatal("duplicate episode in feed")
	}
	if err := tt.Click("测试番剧 第2话"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if ep, ok := a.bili.player.currentPGCEpisode(); !ok || ep.EPID != 1002 {
		t.Fatalf("opened episode %d, want 1002", ep.EPID)
	}
}

// An episode named, as from 选集, a history entry or 分屏, plays as asked,
// whatever was last watched, and says nothing.
func TestBiliPGCNamedEpisodeIsNotResumed(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{loggedIn: true}
	svc.pgcStatusFn = func(context.Context, int64) (bili.PGCUserStatus, error) {
		return bili.PGCUserStatus{LastEPID: 1003, LastTime: 10 * time.Minute}, nil
	}
	a, tt, opened := newPGCResumeApp(t, svc)
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1002, Progress: 5 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 1001, "测试番剧", "")
	waitUntil(t, a, tt, "first episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if bp := a.bili.player; bp.pgcEpIdx != 0 {
		t.Fatalf("pgcEpIdx = %d, want 0", bp.pgcEpIdx)
	}
	if seeks := opened.at(0).seekLog(); len(seeks) != 0 {
		t.Fatalf("seeks = %v, want none", seeks)
	}
	tt.Frame()
	if tt.HasText("从头播放") {
		t.Fatal("a named episode showed the resume hint")
	}
}

// Signed out, the season picks up from this machine alone, without asking B站.
func TestBiliPGCSignedOutResumesFromLocal(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.pgcStatusFn = func(context.Context, int64) (bili.PGCUserStatus, error) {
		t.Error("asked user/status while signed out")
		return bili.PGCUserStatus{}, nil
	}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1002, Progress: 7 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 0, "测试番剧", "")
	waitUntil(t, a, tt, "second episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if bp := a.bili.player; bp.pgcEpIdx != 1 || bp.resumeHint.at != 7*time.Minute {
		t.Fatalf("pgcEpIdx = %d hint = %+v, want 1 at 7:00", bp.pgcEpIdx, bp.resumeHint)
	}
}

// 我的追番 sits on the 番剧 page: 追番 and 追剧 a tap apart, each card saying
// where it was left (B站's word, else this machine's), and a click opens the
// season to pick up there (#301).
func TestBiliPGCFollowsTab(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	failNext := true
	svc := &stubBiliService{loggedIn: true}
	svc.pgcFollowsFn = func(_ context.Context, list, page int) ([]bili.PGCSeason, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if list == bili.PGCFollowShows {
			return []bili.PGCSeason{{SeasonID: 900, Title: "追的电视剧", Kind: 5, IndexShow: "全40集"}}, false, nil
		}
		if failNext {
			failNext = false
			return nil, false, errors.New("网络开小差了")
		}
		return []bili.PGCSeason{
			{SeasonID: 47836, Title: "测试番剧", Kind: 1, IndexShow: "更新至第3话", Badge: "会员专享", Progress: "看到第1话 5:44"},
			{SeasonID: 47837, Title: "本机看过的番", Kind: 1, IndexShow: "全12话"},
		}, false, nil
	}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47837", Ref: 5002, Episode: 2, Progress: 5 * time.Minute})

	a.biliSelectRoot(biliRootPGC)
	tt.Frame()
	if err := tt.Click("我的追番"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "failure shown with 重试", func() bool { return tt.HasText("网络开小差了") && tt.HasText("重试") })
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "追番 listed", func() bool { return tt.HasText("测试番剧") })
	for _, s := range []string{"看到第1话 5:44", "看到第2话 05:00", "更新至第3话", "会员专享"} {
		if !tt.HasText(s) {
			t.Errorf("card text %q missing", s)
		}
	}
	if got := english("看到第1话 5:44"); got != "At episode 1, 5:44" {
		t.Errorf("English progress = %q", got)
	}

	if err := tt.Click("追剧"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "追剧 listed", func() bool { return tt.HasText("追的电视剧") })
	if tt.HasText("测试番剧") {
		t.Fatal("追番 still shown under 追剧")
	}

	if err := tt.Click("追的电视剧"); err != nil {
		t.Fatal(err)
	}
	if bp := a.bili.player; bp == nil || bp.pgcSeasonID != 900 || !bp.pgcAuto {
		t.Fatalf("card opened %+v, want season 900 picking up where left", bp)
	}
}

// Signed out, 我的追番 asks to sign in instead of listing anything; 我的 has
// a way in.
func TestBiliPGCFollowsSignedOut(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.pgcFollowsFn = func(context.Context, int, int) ([]bili.PGCSeason, bool, error) {
		t.Error("asked for follows while signed out")
		return nil, false, nil
	}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.biliOpenPGCFollows()
	tt.Frame()
	if a.bili.root != biliRootPGC || a.bili.pgcType != biliPGCMine || !tt.HasText("登录后查看我的追番") {
		t.Fatalf("root=%v pgcType=%d, login card shown=%v", a.bili.root, a.bili.pgcType, tt.HasText("登录后查看我的追番"))
	}
}

// The season page's 追番 shows what B站 said, turns at once, goes back when
// B站 says no, and asks to sign in when signed out.
func TestBiliPGCFollowButton(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []bool
	var fail error
	svc := &stubBiliService{loggedIn: true}
	svc.pgcStatusFn = func(context.Context, int64) (bili.PGCUserStatus, error) { return bili.PGCUserStatus{}, nil }
	svc.followPGCFn = func(_ context.Context, sid int64, follow bool) error {
		mu.Lock()
		defer mu.Unlock()
		if sid != 47836 {
			t.Errorf("followed season %d", sid)
		}
		calls = append(calls, follow)
		return fail
	}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.biliOpenPGC(47836, 0, "测试番剧", "")
	waitUntil(t, a, tt, "season playing", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil })
	bp := a.bili.player
	bp.drawerOpen = true
	a.bili.pgcFollowsOf(bili.PGCFollowAnime).loaded = true // 我的追番 seen before
	waitUntil(t, a, tt, "+ 追番 shown", func() bool { return tt.HasText("+ 追番") })

	if err := tt.Click("+ 追番"); err != nil {
		t.Fatal(err)
	}
	if !bp.pgcStatus.Follow || !bp.pgcFollowBusy {
		t.Fatal("did not turn at once")
	}
	waitUntil(t, a, tt, "已追番", func() bool { return !bp.pgcFollowBusy && tt.HasText("已追番") })
	if a.bili.pgcFollowsOf(bili.PGCFollowAnime).loaded {
		t.Fatal("我的追番 not reloaded after following")
	}

	mu.Lock()
	fail = errors.New("csrf 校验失败")
	mu.Unlock()
	if err := tt.Click("已追番"); err != nil {
		t.Fatal(err)
	}
	sawFail := false
	waitUntil(t, a, tt, "rolled back with a failure toast", func() bool {
		sawFail = sawFail || strings.Contains(a.toast, "追番操作失败") || tt.HasText("追番操作失败：csrf 校验失败")
		return sawFail && !bp.pgcFollowBusy && tt.HasText("已追番")
	})
	if !bp.pgcStatus.Follow {
		t.Fatal("not back to followed after B站 said no")
	}
	mu.Lock()
	if len(calls) != 2 || !calls[0] || calls[1] {
		t.Fatalf("calls = %v, want follow then unfollow", calls)
	}
	mu.Unlock()

	if pgcFollowLabel(5, false) != "+ 追剧" || pgcFollowLabel(2, true) != "已追剧" || pgcFollowLabel(4, false) != "+ 追番" {
		t.Fatal("a film or show should say 追剧, 国创 追番")
	}

	a.bili.signedIn = false
	a.biliToggleFollowPGC(bp)
	if !a.bili.loginOpen || len(calls) != 2 {
		t.Fatalf("signed out: loginOpen=%v calls=%v", a.bili.loginOpen, calls)
	}
}

// A video opened from a card picks up at the part and the place this
// machine last left it (#360), says so over the picture, and records the
// part it plays; one watched through, or only glanced at, starts over.
func TestBiliVideoOpensWhereLeft(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 500, BVID: bvid, CID: 5001, Title: "三集长片", Duration: 72 * time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{
			{CID: 5001, Index: 1, Part: "上", Duration: 24 * time.Minute},
			{CID: 5002, Index: 2, Part: "中", Duration: 24 * time.Minute},
			{CID: 5003, Index: 3, Part: "下", Duration: 24 * time.Minute},
		}}, nil
	}
	a, tt, opened := newPGCResumeApp(t, svc)
	card := bili.Video{AID: 500, BVID: "BV1long00001", CID: 5001, Title: "三集长片"}
	open := func(what string) *fakeHGVideoPlayer {
		t.Helper()
		n := opened.len()
		a.biliOpenVideo(card)
		waitUntil(t, a, tt, what, func() bool {
			bp := a.bili.player
			return bp != nil && bp.detailLoaded && bp.pl.vp != nil && opened.len() > n
		})
		return opened.at(opened.len() - 1)
	}

	a.hub.Record(hub.Item{Source: hub.Bili, ID: card.BVID, Ref: 5002, Progress: 7 * time.Minute, Duration: 24 * time.Minute})
	fp := open("second part playing")
	if bp := a.bili.player; bp.currentCID() != 5002 || bp.partIdx != 1 {
		t.Fatalf("playing cid %d part %d, want 5002 (P2)", bp.currentCID(), bp.partIdx)
	}
	if seeks := fp.seekLog(); len(seeks) == 0 || seeks[len(seeks)-1] != 7*time.Minute {
		t.Fatalf("seeks = %v, want one to 7:00", seeks)
	}
	waitUntil(t, a, tt, "hint shown", func() bool { return tt.HasText("已为您定位到上次播放 P2 07:00") })
	if err := tt.Click("从头播放"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if seeks := fp.seekLog(); seeks[len(seeks)-1] != 0 {
		t.Fatalf("从头播放 seeks = %v, want the last at 0", seeks)
	}

	// Playing records the part with the place.
	a.biliReportProgress(a.bili.player, 9*time.Minute, true)
	if it, _ := a.hub.Get(hub.Bili, card.BVID); it.Ref != 5002 || it.Progress != 9*time.Minute {
		t.Fatalf("record = %+v, want P2 (5002) at 9:00", it)
	}
	a.biliStopPlayer()

	for _, tc := range []struct {
		what string
		at   time.Duration
	}{{"watched through", 24*time.Minute - 2*time.Second}, {"glanced at", 4 * time.Second}} {
		a.hub.Record(hub.Item{Source: hub.Bili, ID: card.BVID, Ref: 5002, Progress: tc.at, Duration: 24 * time.Minute})
		fp := open(tc.what)
		if len(fp.seekLog()) != 0 || a.bili.player.currentCID() != 5001 {
			t.Fatalf("%s: seeks %v on cid %d, want the first part from its start", tc.what, fp.seekLog(), a.bili.player.currentCID())
		}
		tt.Frame()
		if tt.HasText("从头播放") {
			t.Fatalf("%s: the resume hint shows", tc.what)
		}
		a.biliStopPlayer()
	}
}
