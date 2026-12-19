package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
)

// 空降助手 (#278) on a two-part video: sponsors next to each other skip as
// one and can be undone, a jumpscare mutes only while it plays, an intro is
// offered, a segment the user goes into stays, part 2's segments stay off
// part 1, and an outro skipped to the end plays the next part.
func TestBiliSponsorSkipsMutesOffersAndMovesOn(t *testing.T) {
	t.Parallel()
	const bvid = "BV1sp4y1o7Rk"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/skipSegments/"+bili.SponsorPrefix(bvid) {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `[{"videoID":"`+bvid+`","segments":[
			{"UUID":"s1","cid":"11","category":"sponsor","actionType":"skip","segment":[60,90]},
			{"UUID":"s2","cid":"11","category":"sponsor","actionType":"skip","segment":[90.5,120]},
			{"UUID":"j1","cid":"11","category":"jumpscare","actionType":"mute","segment":[200,205]},
			{"UUID":"i1","cid":"11","category":"intro","actionType":"skip","segment":[300,310]},
			{"UUID":"s3","cid":"11","category":"sponsor","actionType":"skip","segment":[500,520]},
			{"UUID":"o1","cid":"11","category":"outro","actionType":"skip","segment":[580,600]},
			{"UUID":"f1","cid":"11","category":"exclusive_access","actionType":"full","segment":[0,0]},
			{"UUID":"s4","cid":"12","category":"sponsor","actionType":"skip","segment":[30,40]}]}]`)
	}))
	defer srv.Close()
	dur := 10 * time.Minute
	detail := bili.VideoDetail{
		Video: bili.Video{AID: 1, BVID: bvid, CID: 11, Title: "两 P 视频", Duration: dur},
		Pages: []bili.Page{{CID: 11, Index: 1, Part: "P1", Duration: dur}, {CID: 12, Index: 2, Part: "P2", Duration: dur}},
	}
	svc := &stubBiliService{detailFn: func(context.Context, string) (bili.VideoDetail, error) { return detail, nil }}
	a, tt, _ := newBiliTestApp(t, svc)
	a.sponsor = sponsorSettings{on: true, server: srv.URL + "/api/"}
	a.switchMode(modeBili)
	a.biliOpenVideo(detail.Video)
	waitUntil(t, a, tt, "video and segments loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.detailLoaded && bp.pl.vp != nil && !bp.loading && len(bp.sponsor.segs) == 8
	})
	bp := a.bili.player
	if !tt.HasText("整片 · 品牌合作") {
		t.Fatalf("no 整片 badge in %q", tt.Texts())
	}
	vp := &fakeHGVideoPlayer{playing: true, dur: dur}
	bp.pl = players{vp: vp}
	tick := func(at time.Duration) {
		t.Helper()
		vp.setPos(at)
		a.biliTick(bp, at, dur)
		if bp.seeking { // the seek lands, as a frame later
			a.biliTick(bp, vp.Position(), dur)
		}
	}
	seeks := func() int {
		vp.mu.Lock()
		defer vp.mu.Unlock()
		return len(vp.seeks)
	}
	lastSeek := func() time.Duration {
		vp.mu.Lock()
		defer vp.mu.Unlock()
		return vp.seeks[len(vp.seeks)-1]
	}

	tick(35 * time.Second) // part 2's sponsor
	if seeks() != 0 {
		t.Fatalf("part 2's segment skipped on part 1: %v", vp.seeks)
	}
	tick(61 * time.Second)
	if seeks() != 1 || lastSeek() != 120*time.Second || bp.sponsor.undo.name != "赞助广告" {
		t.Fatalf("sponsors 60–90 and 90.5–120 skipped to %v, undo %+v", vp.seeks, bp.sponsor.undo)
	}
	a.biliSponsorUndo(bp)
	tick(61 * time.Second)
	tick(62 * time.Second)
	if seeks() != 2 || lastSeek() != 61*time.Second {
		t.Fatalf("撤销 then playing on skipped again: %v", vp.seeks)
	}

	tick(201 * time.Second)
	if !vp.muted || a.muted {
		t.Fatalf("in the jumpscare: player muted %v, the user's mute %v", vp.muted, a.muted)
	}
	tick(206 * time.Second)
	if vp.muted {
		t.Fatal("still muted after the jumpscare")
	}

	tick(305 * time.Second)
	if bp.sponsor.offer != "i1" || seeks() != 2 {
		t.Fatalf("the intro: offer %q, seeks %v", bp.sponsor.offer, vp.seeks)
	}

	a.biliSeek(bp, 505*time.Second) // the user goes back into a sponsor
	tick(505 * time.Second)
	tick(506 * time.Second)
	if seeks() != 3 {
		t.Fatalf("a sponsor the user went into was skipped: %v", vp.seeks)
	}

	a.autoNext = true
	a.biliAutoNext = true // B 站 has its own 连播 (#949)
	a.sponsor.setPolicy("outro", sponsorAuto)
	tick(585 * time.Second)
	waitUntil(t, a, tt, "part 2 plays", func() bool { return bp.partIdx == 1 })
}

// 空降助手's switch, server and policies survive a restart; a policy a
// category cannot take is dropped (#926).
func TestBiliSponsorSettingsPersist(t *testing.T) {
	t.Parallel()
	a, _, _ := newBiliTestApp(t, &stubBiliService{})
	a.sponsor.on, a.sponsor.server = true, " https://sb.example.com "
	a.sponsor.setPolicy("intro", sponsorAuto)
	a.sponsor.setPolicy("sponsor", sponsorManual)
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b, _, _ := newBiliTestApp(t, &stubBiliService{})
	b.loadSettings(a.settingsFile)
	if !b.sponsor.ready() || b.sponsor.server != "https://sb.example.com" ||
		b.sponsor.policyOf("intro") != sponsorAuto || b.sponsor.policyOf("sponsor") != sponsorManual || b.sponsor.policyOf("outro") != sponsorManual {
		t.Fatalf("reloaded %+v", b.sponsor)
	}
	if got := loadSponsorPolicy(map[string]string{"poi_highlight": sponsorAuto, "nope": sponsorAuto, "intro": "sometimes"}); len(got) != 0 {
		t.Fatalf("kept %v", got)
	}
}

// A server that does not answer leaves the video playing, unmarked.
func TestBiliSponsorServerDownStillPlays(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	svc := &stubBiliService{}
	a, tt, _ := newBiliTestApp(t, svc)
	a.sponsor = sponsorSettings{on: true, server: srv.URL}
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{BVID: "BV1sp4y1o7Rk", CID: 11, Title: "服务器不通", Duration: time.Minute})
	waitUntil(t, a, tt, "playing, segments failed", func() bool {
		bp := a.bili.player
		return bp != nil && bp.pl.vp != nil && !bp.loading && bp.sponsor.err != ""
	})
	if bp := a.bili.player; bp.errMsg != "" || strings.Contains(a.toast, "空降") {
		t.Fatalf("a down server showed: player %q, toast %q", bp.errMsg, a.toast)
	}
}
