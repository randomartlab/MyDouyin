package app

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

type timelinePost struct {
	id     string
	sec    int64
	pinned bool
}

// serveAuthorTimeline serves /aweme/v1/web/aweme/post/ with Douyin's real
// max_cursor / min_cursor second-level range semantics (18 per page, pinned
// posts included only on max_cursor=0).
func serveAuthorTimeline(pinned, chrono []timelinePost) http.HandlerFunc {
	encode := func(p timelinePost) string {
		top := 0
		if p.pinned {
			top = 1
		}
		return fmt.Sprintf(`{"aweme_id":%q,"desc":%q,"create_time":%d,"is_top":%d,"author":{"sec_uid":"au","nickname":"作者"},"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?id=%s"]}}}`,
			p.id, "作品"+p.id, p.sec, top, p.id)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aweme/v1/web/user/profile/other/" {
			fmt.Fprint(w, `{"status_code":0,"user":{"sec_uid":"au","nickname":"作者"}}`)
			return
		}
		q := r.URL.Query()
		var maxC, minC int64
		fmt.Sscan(q.Get("max_cursor"), &maxC)
		fmt.Sscan(q.Get("min_cursor"), &minC)
		var out []timelinePost
		hasMore := 0
		if maxC == 0 {
			out = append(out, pinned...)
			lim := min(18, len(chrono))
			out = append(out, chrono[:lim]...)
			if len(chrono) > 18 {
				hasMore = 1
			}
		} else {
			maxSec, minSec := maxC/1000, minC/1000
			var matched []timelinePost
			for _, p := range chrono {
				if p.sec < maxSec && (minC == 0 || p.sec > minSec) {
					matched = append(matched, p)
				}
			}
			if len(matched) > 18 {
				out = matched[:18]
				hasMore = 1
			} else {
				out = matched
			}
		}
		var nextMax int64
		if len(out) > 0 {
			nextMax = out[len(out)-1].sec * 1000
		}
		items := make([]string, len(out))
		for i, p := range out {
			items[i] = encode(p)
		}
		fmt.Fprintf(w, `{"status_code":0,"has_more":%d,"max_cursor":%d,"aweme_list":[%s]}`,
			hasMore, nextMax, strings.Join(items, ","))
	}
}

// 正在播放 pressed with the video playing far down an author's videos jumps
// from its publish time, fetches a contiguous batch of newer works above it so
// the playing video lands in the middle with both directions open, and leaves
// the grid untouched (after a single request) when the video is not found.
func TestWorksPlayingJumpsToVideo(t *testing.T) {
	t.Parallel()
	created := time.Unix(1786357800, 0)
	from := fmt.Sprint(created.UnixMilli() + 1000)

	t.Run("found", func(t *testing.T) {
		baseSec := created.Unix()
		var chrono []timelinePost
		// 30 newer works (v294..v323), then v324..v330
		for i := 294; i <= 330; i++ {
			chrono = append(chrono, timelinePost{
				id:  fmt.Sprintf("v%d", i),
				sec: baseSec + int64(324-i)*86400,
			})
		}
		c, asked := fakeDouyin(t, serveAuthorTimeline(nil, chrono))
		a := withRoots(&app{c: c, me: dy.User{ID: "me"}, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
		sh := &sheet{v: dy.Video{ID: "v324", AuthorID: "au", Created: created}}
		f := sh.feed(sheetTabAuthor)
		f.items = []dy.Video{{ID: "v294", Created: time.Unix(chrono[0].sec, 0)}, {ID: "v295", Created: time.Unix(chrono[1].sec, 0)}}
		f.seeking = true

		a.locatePlaying(sh, f, f.items, false, false, "")
		drain(t, a, func() bool { return !f.busy })

		if len(asked()) < 2 {
			t.Fatalf("asked Douyin %d times, want older + newer fetch", len(asked()))
		}
		if q := asked()[0].Query(); q.Get("max_cursor") != from || q.Get("sec_user_id") != "au" {
			t.Fatalf("first ask %v, want max_cursor=%s for au", q, from)
		}
		if f.seeking || !f.located {
			t.Fatalf("seeking=%v located=%v", f.seeking, f.located)
		}
		at := workIndex(f.items, "v324")
		if at <= 0 || at >= len(f.items)-1 {
			t.Fatalf("v324 landed at %d of %d, want newer works above and older below", at, len(f.items))
		}
		if f.items[at-1].ID != "v323" || f.items[at+1].ID != "v325" {
			t.Fatalf("neighbors around v324: prev=%q next=%q, want v323/v325", f.items[at-1].ID, f.items[at+1].ID)
		}
		if !f.canLoadNewer() || f.next == nil || f.done {
			t.Fatalf("canLoadNewer=%v next=%v done=%v", f.canLoadNewer(), f.next != nil, f.done)
		}
	})

	t.Run("gone", func(t *testing.T) {
		c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("max_cursor") == from {
				fmt.Fprint(w, awemes("v900"))
				return
			}
			http.Error(w, "unexpected", http.StatusTeapot)
		})
		a := withRoots(&app{c: c, me: dy.User{ID: "me"}, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
		sh := &sheet{v: dy.Video{ID: "v324", AuthorID: "au", Created: created}}
		f := sh.feed(sheetTabAuthor)
		newest := []dy.Video{{ID: "v1"}, {ID: "v2"}, {ID: "v3"}}
		f.items = newest
		f.seeking = true

		a.locatePlaying(sh, f, f.items, false, false, "")
		drain(t, a, func() bool { return !f.busy })

		if n := len(asked()); n != 1 {
			t.Fatalf("asked Douyin %d times, want once", n)
		}
		if f.seeking || f.startCursor != 0 || len(f.items) != len(newest) || a.toast == "" {
			t.Fatalf("not found: seeking %v, begins at %d, items %d, toast %q", f.seeking, f.startCursor, len(f.items), a.toast)
		}
	})
}

// Binge-watching: TA的作品 jumped to episode 113, then 114 plays next and
// shares the author's grid (followSheet). When 114 is still outside the loaded
// window, 正在播放 jumps from 114's publish time rather than paging further
// down to older videos.
func TestWorksPlayingJumpsAgainForANewerVideo(t *testing.T) {
	t.Parallel()
	ep113, ep114 := time.Unix(1786357800, 0), time.Unix(1786444200, 0)
	from113, from114 := fmt.Sprint(ep113.UnixMilli()+1000), fmt.Sprint(ep114.UnixMilli()+1000)
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("max_cursor") {
		case from113:
			fmt.Fprint(w, awemes("ep113", "ep112"))
		case from114:
			fmt.Fprint(w, awemes("ep114", "ep113", "ep112"))
		default:
			// Simulate newer probe failing so ep114 is not yet in the first window.
			http.Error(w, "unavailable", http.StatusTeapot)
		}
	})
	a := withRoots(&app{c: c, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	prev := &sheet{v: dy.Video{ID: "ep113", AuthorID: "au", Created: ep113}}
	f := prev.feed(sheetTabAuthor)
	f.items, f.seeking = []dy.Video{{ID: "ep200"}}, true
	a.locatePlaying(prev, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })

	sh := &sheet{v: dy.Video{ID: "ep114", AuthorID: "au", Created: ep114}, author: f}
	f.seeking = true
	a.locatePlaying(sh, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })

	saw114 := false
	for _, u := range asked() {
		if u.Query().Get("max_cursor") == from114 {
			saw114 = true
			break
		}
	}
	if !saw114 {
		t.Fatalf("never asked Douyin from 114's %s: %v", from114, asked())
	}
	if f.seeking || workIndex(f.items, "ep114") < 0 || a.toast != "" {
		t.Fatalf("seeking %v, items %+v, toast %q", f.seeking, f.items, a.toast)
	}
}

// The video playing already among the loaded ones is scrolled to without
// asking Douyin anything.
func TestWorksPlayingLoadedAsksNothing(t *testing.T) {
	t.Parallel()
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unexpected", http.StatusTeapot) })
	a := withRoots(&app{c: c, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	sh := &sheet{v: dy.Video{ID: "v5", AuthorID: "au", Created: time.Unix(1786357800, 0)}}
	f := sh.feed(sheetTabAuthor)
	for i := 1; i <= 40; i++ {
		f.items = append(f.items, dy.Video{ID: fmt.Sprint("v", i)})
	}
	f.done, f.seeking = true, true
	a.locatePlaying(sh, f, f.items, false, true, "")
	if f.seeking || f.startCursor != 0 || f.busy || len(asked()) != 0 {
		t.Fatalf("seeking %v, begins at %d, busy %v, asked %d", f.seeking, f.startCursor, f.busy, len(asked()))
	}
}

// In the panel, 正在播放 floats over TA的作品 only while the video playing is
// out of sight, and a press brings the grid to it.
func TestWorksPlayingPill(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	a := withRoots(&app{pages: []*page{p}})
	tt := newTester(a)
	works := make([]dy.Video, 90)
	for i := range works {
		works[i] = dy.Video{ID: fmt.Sprint("w", i), AuthorID: "au", Author: "作者"}
	}
	show := func(playing int) {
		t.Helper()
		sh := &sheet{done: true, v: works[playing], tab: sheetTabAuthor}
		f := sh.feed(sheetTabAuthor)
		f.items, f.done, f.profile = works, true, &dy.User{}
		a.sheet = sh
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Frame()
	}
	show(0)
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 shows with the video playing in sight")
	}
	show(80)
	shot(t, tt, "works-pill.png")
	pill, ok := tt.Find("正在播放")
	if !ok {
		t.Fatalf("no 正在播放 with the video playing far down: %q", tt.Texts())
	}
	tt.ClickAt(pill.X+pill.W/2, pill.Y+pill.H/2)
	for i := 0; i < 4; i++ {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}
	if first, last := a.sheet.author.list.Visible(); 1+80/3 < first || 1+80/3 > last {
		t.Fatalf("pressed, rows %d-%d show; the video playing is on row %d", first, last, 1+80/3)
	}
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 still shows with the video playing in sight")
	}
}

// With 打开「TA的作品」时优先切换作者作品 off, sorting the grid leaves the wheel
// on 推荐; on, the works take it (TestWorksStep1003*).
func TestWorksSortKeepsWheelOnRecommendations(t *testing.T) {
	rec := stub("推荐", 2)
	rec.list[0].v = dy.Video{ID: "w1", AuthorID: "au", Author: "作者"}
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other"}
	a := withRoots(&app{pages: []*page{rec}, worksStepOff: true})
	a.comments(rec.list[0])
	sh := a.sheet
	f := sh.feed(sheetTabAuthor)
	f.items, f.done = []dy.Video{rec.list[0].v, {ID: "w2", AuthorID: "au", Likes: 42}}, true
	tt := newTester(a)
	tt.Advance(videoSheetMotion.Duration)
	a.pickSheetTab(sh, sheetTabAuthor)
	for range 5 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	if !tt.HasText("播放中") || a.cur() != rec || rec.idx != 0 {
		t.Fatalf("opening the grid changed playback or lost the highlight: %q", tt.Texts())
	}
	for _, label := range []string{"最热", "最新"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.cur() != rec || rec.idx != 1 {
		t.Fatalf("wheel played %q on %q, want rec1 on 推荐", a.cur().list[a.cur().idx].v.ID, a.cur().title)
	}
}

// #499: After 正在播放 locates the current video in TA的作品, wheel/Up/Down
// steps along TA的作品 (down = older, up = newer), auto-pages near the end,
// stops at bounds, and returning via Esc restores normal feed stepping.
func TestWorksPlayingLocateThenStepUpDownAndAutoPage(t *testing.T) {
	t.Parallel()
	work := func(id string) dy.Video {
		return dy.Video{ID: id, AuthorID: "au", Author: "作者", Desc: "作品" + id}
	}
	rec := stub("推荐", 3)
	rec.list[0].v = work("w10")
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
	rec.list[2].v = dy.Video{ID: "rec2", AuthorID: "other2", Author: "别人2"}

	pageCalls := 0
	nextWorks := func() ([]dy.Video, error) {
		pageCalls++
		if pageCalls == 1 {
			return []dy.Video{work("w12"), work("w13")}, nil
		}
		return nil, nil
	}

	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
	sh := &sheet{done: true, v: rec.list[0].v, tab: sheetTabAuthor}
	f := sh.feed(sheetTabAuthor)
	f.items = []dy.Video{work("w8"), work("w9"), work("w10"), work("w11")}
	f.next = nextWorks
	f.seeking = true
	a.sheet = sh

	a.locatePlaying(sh, f, f.items, false, false, "")
	if !f.located {
		t.Fatal("locatePlaying did not mark feed located")
	}

	stepNow := func(d int) {
		a.lastNav = time.Time{}
		a.step(d)
	}

	// Down (+1) steps to w11 (older in TA的作品), not rec1, and triggers auto-paging.
	stepNow(1)
	if got := a.cur(); got == rec || got.list[got.idx].v.ID != "w11" {
		t.Fatalf("after step(+1): page=%q id=%q, want w11", got.title, got.list[got.idx].v.ID)
	}
	if a.sheet == nil || a.sheet.tab != sheetTabAuthor || a.sheet.v.ID != "w11" || a.sheet.author != f {
		t.Fatalf("sheet after step(+1): %+v", a.sheet)
	}
	drain(t, a, func() bool { return len(a.cur().list) == 6 && !a.cur().fetching })

	// Step down through auto-paged items w12 -> w13, then stop at bottom bound.
	stepNow(1)
	if id := a.cur().list[a.cur().idx].v.ID; id != "w12" {
		t.Fatalf("after second step(+1): id=%q, want w12", id)
	}
	stepNow(1)
	if id := a.cur().list[a.cur().idx].v.ID; id != "w13" {
		t.Fatalf("after third step(+1): id=%q, want w13", id)
	}
	drain(t, a, func() bool { return a.cur().done })
	stepNow(1)
	if id := a.cur().list[a.cur().idx].v.ID; id != "w13" {
		t.Fatalf("past bottom bound: id=%q, want w13", id)
	}

	// Step up back to top bound w8, then stop at top bound.
	for _, want := range []string{"w12", "w11", "w10", "w9", "w8", "w8"} {
		stepNow(-1)
		if id := a.cur().list[a.cur().idx].v.ID; id != want {
			t.Fatalf("step(-1): id=%q, want %q", id, want)
		}
	}

	// Esc closes sheet, second Esc returns to 推荐, restoring normal feed stepping.
	a.escape()
	if a.sheet != nil {
		t.Fatal("first Esc did not close TA的作品 sheet")
	}
	a.escape()
	if a.cur() != rec || rec.idx != 0 {
		t.Fatalf("second Esc did not return to 推荐: page=%q idx=%d", a.cur().title, rec.idx)
	}
	stepNow(1)
	if a.cur() != rec || rec.idx != 1 || rec.list[rec.idx].v.ID != "rec1" {
		t.Fatalf("after returning to 推荐, step(+1) gave page=%q idx=%d", a.cur().title, rec.idx)
	}
}

// #499: After jumpWorks locates a distant video, up stops at the top bound and
// down steps to the older work; closing TA的作品 before stepping restores the
// underlying recommend feed immediately.
func TestWorksPlayingJumpThenStepAndCloseRestoresFeed(t *testing.T) {
	t.Parallel()
	created := time.Unix(1786357800, 0)
	from := fmt.Sprint(created.UnixMilli() + 1000)

	t.Run("jump_bounds_and_step", func(t *testing.T) {
		c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("max_cursor") == from {
				fmt.Fprint(w, awemes("v324", "v325", "v326"))
				return
			}
			fmt.Fprint(w, `{"status_code":0,"has_more":0,"aweme_list":[]}`)
		})
		rec := stub("推荐", 2)
		rec.list[0].v = dy.Video{ID: "v324", AuthorID: "au", Author: "作者", Created: created}
		rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
		a := withRoots(&app{c: c, pages: []*page{rec}, posted: make(chan func(), 64)})
		sh := &sheet{done: true, v: rec.list[0].v, tab: sheetTabAuthor}
		f := sh.feed(sheetTabAuthor)
		f.items = []dy.Video{{ID: "v1"}}
		f.seeking = true
		a.sheet = sh

		a.locatePlaying(sh, f, f.items, false, false, "")
		drain(t, a, func() bool { return !f.busy })
		if !f.located {
			t.Fatal("jumpWorks did not mark feed located")
		}

		// At top of jumped list: Up (-1) stays bounded and does not leave TA的作品.
		a.lastNav = time.Time{}
		a.step(-1)
		if a.cur() != rec || rec.idx != 0 {
			t.Fatalf("step(-1) at jump top changed feed: page=%q idx=%d", a.cur().title, rec.idx)
		}

		// Down (+1) advances to v325 in TA的作品.
		a.lastNav = time.Time{}
		a.step(1)
		if a.cur() == rec || a.cur().list[a.cur().idx].v.ID != "v325" {
			t.Fatalf("step(+1) after jump: page=%q id=%q, want v325", a.cur().title, a.cur().list[a.cur().idx].v.ID)
		}
	})

	t.Run("close_sheet_restores_feed", func(t *testing.T) {
		rec := stub("推荐", 2)
		rec.list[0].v = dy.Video{ID: "w1", AuthorID: "au", Author: "作者"}
		rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
		a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
		sh := &sheet{done: true, v: rec.list[0].v, tab: sheetTabAuthor}
		f := sh.feed(sheetTabAuthor)
		f.items = []dy.Video{{ID: "w0", AuthorID: "au"}, {ID: "w1", AuthorID: "au"}, {ID: "w2", AuthorID: "au"}}
		f.done, f.seeking = true, true
		a.sheet = sh

		a.locatePlaying(sh, f, f.items, false, true, "")
		if !f.located {
			t.Fatal("locatePlaying did not mark feed located")
		}
		a.escape() // closes TA的作品 sheet
		if a.sheet != nil {
			t.Fatal("sheet still open after Esc")
		}
		a.lastNav = time.Time{}
		a.step(1)
		if a.cur() != rec || rec.idx != 1 || rec.list[rec.idx].v.ID != "rec1" {
			t.Fatalf("closing sheet did not restore 推荐 stepping: page=%q idx=%d", a.cur().title, rec.idx)
		}
	})
}

// #499: Stepping along TA的作品 after 正在播放 locate keeps 播放中 and scroll
// synced so the active work stays visible without re-showing 正在播放.
func TestWorksPlayingStepKeepsScrollSynced(t *testing.T) {
	t.Parallel()
	works := make([]dy.Video, 90)
	for i := range works {
		works[i] = dy.Video{ID: fmt.Sprint("w", i), AuthorID: "au", Author: "作者"}
	}
	rec := stub("推荐", 2)
	rec.list[0].v = works[80]
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
	tt := newTester(a)

	sh := &sheet{done: true, v: works[80], tab: sheetTabAuthor}
	f := sh.feed(sheetTabAuthor)
	f.items, f.done, f.profile = works, true, &dy.User{}
	a.sheet = sh
	tt.Frame()
	tt.Advance(videoSheetMotion.Duration)
	tt.Frame()
	tt.Advance(videoSheetMotion.Duration)
	tt.Frame()

	pill, ok := tt.Find("正在播放")
	if !ok {
		t.Fatalf("missing 正在播放 pill: %q", tt.Texts())
	}
	tt.ClickAt(pill.X+pill.W/2, pill.Y+pill.H/2)
	for range 4 {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}

	// Step down 9 items (3 rows) via Down arrow key and verify 播放中 stays in view.
	for i := 81; i <= 89; i++ {
		a.lastNav = time.Time{}
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if got := a.cur().list[a.cur().idx].v.ID; got != fmt.Sprint("w", i) {
			t.Fatalf("after KeyDown to %d: got %q", i, got)
		}
	}
	for range 3 {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}
	if first, last := a.sheet.author.list.Visible(); 1+89/3 < first || 1+89/3 > last {
		t.Fatalf("after stepping to w89, rows %d-%d visible, want row %d", first, last, 1+89/3)
	}
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 reappeared while stepping along TA的作品")
	}
}

// #567: Clicking 正在播放 on a deep Douyin work centers it in TA的作品 with
// visible newer and older works around it, and scrolling UP / DOWN loads the
// creator's full timeline in both directions all the way to pinned/newest and
// oldest without jumping back to top.
func TestWorksPlayingJumpCentersAndScrollsUpAndDown(t *testing.T) {
	t.Parallel()
	baseSec := int64(1790000000)
	pinned := []timelinePost{
		{id: "pin0", sec: baseSec - 500*86400, pinned: true},
		{id: "pin1", sec: baseSec - 400*86400, pinned: true},
	}
	chrono := make([]timelinePost, 60)
	for i := range chrono {
		chrono[i] = timelinePost{id: fmt.Sprintf("v%02d", i), sec: baseSec - int64(i)*86400}
	}
	c, _ := fakeDouyin(t, serveAuthorTimeline(pinned, chrono))

	playing := dy.Video{ID: "v40", AuthorID: "au", Author: "作者", Created: time.Unix(chrono[40].sec, 0)}
	rec := stub("推荐", 2)
	rec.list[0].v = playing
	a := withRoots(&app{c: c, pages: []*page{rec}, posted: make(chan func(), 128)})
	tt := newTester(a)

	sh := &sheet{done: true, v: playing, tab: sheetTabAuthor}
	a.sheet = sh
	a.showSheetTab(sh, sheetTabAuthor)
	f := sh.feed(sheetTabAuthor)
	f.profile = &dy.User{ID: "au", Name: "作者"}
	drain(t, a, func() bool { return !f.busy && len(f.items) == 20 }) // 2 pinned + 18 newest

	for range 3 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	pill, ok := tt.Find("正在播放")
	if !ok {
		t.Fatalf("missing 正在播放 pill: %q", tt.Texts())
	}
	tt.ClickAt(pill.X+pill.W/2, pill.Y+pill.H/2)
	tt.Frame()
	drain(t, a, func() bool { return !f.busy && !f.seeking })
	for range 4 {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
		drain(t, a, func() bool { return !f.prevBusy })
	}

	at := workIndex(f.items, "v40")
	if at < 6 {
		t.Fatalf("v40 at index %d, want newer works loaded above it", at)
	}
	row := 1 + at/3
	first, last := f.list.Visible()
	if !(first < row && row < last) {
		t.Fatalf("v40 on row %d not centered between visible rows %d..%d", row, first, last)
	}
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 pill still visible after centering v40")
	}
	if tt.HasText("↑ 回到最新作品") {
		t.Fatal("legacy ↑ 回到最新作品 button should not be shown")
	}

	// Scroll UP repeatedly over the TA的作品 grid until we reach the true newest end.
	gridRect, ok := tt.Find("作品v40")
	if !ok {
		t.Fatalf("v40 cell not rendered in viewport: %q", tt.Texts())
	}
	gx, gy := gridRect.X+gridRect.W/2, gridRect.Y+gridRect.H/2
	for step := 0; step < 30 && !f.prevDone; step++ {
		prevFirst, _ := f.list.Visible()
		tt.Wheel(gx, gy, 0, -240)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		drain(t, a, func() bool { return !f.prevBusy })
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		curFirst, _ := f.list.Visible()
		// While more newer works remain, prepending must not snap straight to row 0.
		if !f.prevDone && prevFirst > 2 && curFirst == 0 {
			t.Fatalf("step %d: jumped unexpectedly from row %d to row 0 while newer works remain", step, prevFirst)
		}
	}
	if !f.prevDone {
		t.Fatalf("scrolling UP did not reach true newest work: first=%q len=%d", f.items[0].ID, len(f.items))
	}
	if f.items[0].ID != "pin0" || f.items[1].ID != "pin1" || f.items[2].ID != "v00" {
		t.Fatalf("top of timeline after scrolling up: %q %q %q", f.items[0].ID, f.items[1].ID, f.items[2].ID)
	}

	// Scroll DOWN to the true oldest work (v59).
	for step := 0; step < 40 && !f.done; step++ {
		tt.Wheel(gx, gy, 0, 320)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		drain(t, a, func() bool { return !f.busy })
		tt.Frame()
	}
	if !f.done {
		t.Fatalf("scrolling DOWN did not reach true oldest work: last=%q len=%d", f.items[len(f.items)-1].ID, len(f.items))
	}

	var want, got []string
	for _, p := range pinned {
		want = append(want, p.id)
	}
	for _, p := range chrono {
		want = append(want, p.id)
	}
	for _, v := range f.items {
		got = append(got, v.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("full bidirectional timeline mismatch (%d vs %d):\n got=%v\nwant=%v", len(got), len(want), got, want)
	}
}

// #567: After 正在播放 jumps to a deep work, stepping UP immediately moves to
// newer works (never swallowed), prefetches newer batches all the way to the
// true newest/pinned work (even after closing the sheet), and stepping DOWN
// continues all the way to the true oldest work.
func TestWorksPlayingJumpStepUpAndDownToTrueEnds(t *testing.T) {
	t.Parallel()
	baseSec := int64(1790000000)
	pinned := []timelinePost{{id: "pin0", sec: baseSec - 500*86400, pinned: true}}
	chrono := make([]timelinePost, 40)
	for i := range chrono {
		chrono[i] = timelinePost{id: fmt.Sprintf("v%02d", i), sec: baseSec - int64(i)*86400}
	}
	c, _ := fakeDouyin(t, serveAuthorTimeline(pinned, chrono))

	playing := dy.Video{ID: "v25", AuthorID: "au", Author: "作者", Created: time.Unix(chrono[25].sec, 0)}
	rec := stub("推荐", 2)
	rec.list[0].v = playing
	rec.list[1].v = dy.Video{ID: "rec1", AuthorID: "other", Author: "别人"}
	a := withRoots(&app{c: c, pages: []*page{rec}, posted: make(chan func(), 128)})

	sh := &sheet{done: true, v: playing, tab: sheetTabAuthor}
	a.sheet = sh
	a.showSheetTab(sh, sheetTabAuthor)
	f := sh.feed(sheetTabAuthor)
	drain(t, a, func() bool { return !f.busy && len(f.items) == 19 })

	f.seeking = true
	a.locatePlaying(sh, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })

	stepNow := func(d int) {
		a.lastNav = time.Time{}
		a.step(d)
		drain(t, a, func() bool { return !f.prevBusy && !f.busy && !a.cur().fetching })
	}

	// First Up (-1) from 推荐 immediately steps to v24 (newer work).
	stepNow(-1)
	if a.cur() == rec || a.cur().list[a.cur().idx].v.ID != "v24" {
		t.Fatalf("first step(-1): page=%q id=%q, want v24", a.cur().title, a.cur().list[a.cur().idx].v.ID)
	}

	// Close the sheet while staying on @作者, and verify stepping UP still
	// loads all remaining newer works all the way to pin0.
	a.escape()
	if a.sheet != nil {
		t.Fatal("Esc did not close sheet")
	}
	var wantUp []string
	for i := 23; i >= 0; i-- {
		wantUp = append(wantUp, fmt.Sprintf("v%02d", i))
	}
	wantUp = append(wantUp, "pin0")
	for _, want := range wantUp {
		stepNow(-1)
		if got := a.cur().list[a.cur().idx].v.ID; got != want {
			t.Fatalf("step(-1): got %q, want %q", got, want)
		}
	}
	// At true newest end (pin0): further Up stays at pin0 without jumping away.
	stepNow(-1)
	if got := a.cur().list[a.cur().idx].v.ID; got != "pin0" || !f.prevDone {
		t.Fatalf("past newest bound: got %q prevDone=%v, want pin0/true", got, f.prevDone)
	}

	// Now step DOWN all the way through v00..v39 and verify stopping at v39.
	for i := 0; i < 40; i++ {
		stepNow(1)
		want := fmt.Sprintf("v%02d", i)
		if got := a.cur().list[a.cur().idx].v.ID; got != want {
			t.Fatalf("step(+1) to %d: got %q, want %q", i, got, want)
		}
	}
	stepNow(1)
	if got := a.cur().list[a.cur().idx].v.ID; got != "v39" || !a.cur().done {
		t.Fatalf("past oldest bound: got %q done=%v, want v39/true", got, a.cur().done)
	}
}

// #567: Pressing Up when index 0 still has unloaded newer works fetches the
// next newer batch and steps into it on both the underlying feed and f.page;
// closing TA的作品 while the fetch is in flight cancels the pending step so
// the underlying feed never advances by mistake.
func TestWorksPlayingStepUpAtZeroWaitsForNewerBatch(t *testing.T) {
	t.Parallel()
	baseSec := int64(1790000000)
	chrono := make([]timelinePost, 30)
	for i := range chrono {
		chrono[i] = timelinePost{id: fmt.Sprintf("v%02d", i), sec: baseSec - int64(i)*86400}
	}
	var newerCalls atomic.Int32
	serve := serveAuthorTimeline(nil, chrono)
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("min_cursor") != "" {
			if newerCalls.Add(1) == 1 {
				// Fail the initial newer fetch inside jumpWorks so v25 starts at index 0 with canLoadNewer()==true.
				http.Error(w, "temporary", http.StatusBadGateway)
				return
			}
		}
		serve(w, r)
	})

	playing := dy.Video{ID: "v25", AuthorID: "au", Author: "作者", Created: time.Unix(chrono[25].sec, 0)}
	rec := stub("推荐", 2)
	rec.list[0].v = dy.Video{ID: "rec0", AuthorID: "other", Author: "别人"}
	rec.list[1].v = playing
	rec.idx = 1
	a := withRoots(&app{c: c, pages: []*page{rec}, posted: make(chan func(), 64)})

	sh := &sheet{done: true, v: playing, tab: sheetTabAuthor}
	a.sheet = sh
	f := sh.feed(sheetTabAuthor)
	f.items = []dy.Video{{ID: "v00"}}
	f.seeking = true
	a.locatePlaying(sh, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })
	if f.items[0].ID != "v25" || !f.canLoadNewer() {
		t.Fatalf("after failed initial newer fetch: items[0]=%q canLoadNewer=%v", f.items[0].ID, f.canLoadNewer())
	}

	// Pressing Up at index 0 from rec triggers newer fetch and advances to v24 once loaded.
	a.lastNav = time.Time{}
	a.step(-1)
	if a.cur() != rec || rec.idx != 1 {
		t.Fatalf("while waiting for newer batch, rec moved: page=%q idx=%d", a.cur().title, rec.idx)
	}
	drain(t, a, func() bool { return !f.prevBusy })
	if a.cur() == rec || a.cur().list[a.cur().idx].v.ID != "v24" {
		t.Fatalf("after newer batch arrived: page=%q id=%q, want v24", a.cur().title, a.cur().list[a.cur().idx].v.ID)
	}

	// Also test pressing Up at p.idx == 0 while already on f.page (wp) with unloaded newer works.
	wp := a.cur()
	wp.idx = 0
	wpTop := wp.list[0].v.ID
	if !f.canLoadNewer() {
		t.Fatalf("expected more newer works above %q", wpTop)
	}
	a.lastNav = time.Time{}
	a.step(-1)
	drain(t, a, func() bool { return !f.prevBusy })
	if a.cur() != wp || wp.list[wp.idx].v.ID == wpTop || workIndex(f.items, wpTop) != wp.idx+1 {
		t.Fatalf("after Up at wp.idx==0: page=%q idx=%d id=%q (was %q)", a.cur().title, wp.idx, wp.list[wp.idx].v.ID, wpTop)
	}

	// Closing sheet while a pending Up step from rec is in flight must never step rec.
	rec2 := stub("推荐", 2)
	rec2.list[0].v = dy.Video{ID: "rec0", AuthorID: "other", Author: "别人"}
	rec2.list[1].v = playing
	rec2.idx = 1
	a2 := withRoots(&app{pages: []*page{rec2}, posted: make(chan func(), 64)})
	release := make(chan struct{})
	sh2 := &sheet{done: true, v: playing, tab: sheetTabAuthor}
	f2 := sh2.feed(sheetTabAuthor)
	f2.items = []dy.Video{playing}
	f2.located = true
	f2.prev = func() ([]dy.Video, bool, error) {
		<-release
		return []dy.Video{{ID: "v24", AuthorID: "au", Author: "作者"}}, false, nil
	}
	a2.sheet = sh2
	a2.step(-1)
	a2.escape() // user closes TA的作品 before newer batch returns
	close(release)
	drain(t, a2, func() bool { return !f2.prevBusy })
	if a2.cur() != rec2 || rec2.idx != 1 {
		t.Fatalf("closing sheet during pending Up step moved rec2: page=%q idx=%d", a2.cur().title, rec2.idx)
	}
}

// #992: after 正在播放 jumps deep into TA的作品, newer works may come a few
// at a time (Douyin's upward windows top up to six, and fewer once its probes
// run out). A batch of less than a row leaves the top in view, and scrolling
// up there moves nothing, so the top keeps loading until the newest work shows.
func TestWorksPlayingScrollUpReachesNewestThroughSmallBatches(t *testing.T) {
	t.Parallel()
	baseSec := int64(1790000000)
	chrono := make([]timelinePost, 80)
	for i := range chrono {
		chrono[i] = timelinePost{id: fmt.Sprintf("v%02d", i), sec: baseSec - int64(i)*86400}
	}
	c, _ := fakeDouyin(t, serveAuthorTimeline(nil, chrono))
	playing := dy.Video{ID: "v60", AuthorID: "au", Author: "作者", Created: time.Unix(chrono[60].sec, 0)}
	rec := stub("推荐", 2)
	rec.list[0].v = playing
	a := withRoots(&app{c: c, pages: []*page{rec}, posted: make(chan func(), 128)})
	tt := newTester(a)

	sh := &sheet{done: true, v: playing, tab: sheetTabAuthor}
	a.sheet = sh
	a.showSheetTab(sh, sheetTabAuthor)
	f := sh.feed(sheetTabAuthor)
	f.profile = &dy.User{ID: "au", Name: "作者"}
	drain(t, a, func() bool { return !f.busy && len(f.items) == 18 })
	for range 3 {
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
	}
	pill, ok := tt.Find("正在播放")
	if !ok {
		t.Fatalf("missing 正在播放 pill: %q", tt.Texts())
	}
	tt.ClickAt(pill.X+pill.W/2, pill.Y+pill.H/2)
	tt.Frame()
	drain(t, a, func() bool { return !f.busy && !f.seeking })

	// From here newer works come one at a time.
	var next int
	fmt.Sscanf(f.items[0].ID, "v%d", &next)
	next--
	f.prevDone = false
	f.prev = func() ([]dy.Video, bool, error) {
		v := chrono[next]
		next--
		return []dy.Video{{ID: v.id, AuthorID: "au", Author: "作者", Created: time.Unix(v.sec, 0)}}, next >= 0, nil
	}
	tt.Frame()
	g, ok := tt.Find("作品v60")
	if !ok {
		t.Fatalf("v60 not shown after 正在播放: %q", tt.Texts())
	}
	for step := 0; step < 300 && !f.prevDone; step++ {
		tt.Wheel(g.X+g.W/2, g.Y+g.H/2, 0, -120)
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		drain(t, a, func() bool { return !f.prevBusy })
		tt.Frame()
	}
	if !f.prevDone || f.items[0].ID != "v00" {
		t.Fatalf("scrolling up stopped at %q (newer works left: %v), want the newest v00", f.items[0].ID, f.canLoadNewer())
	}
	for range 3 {
		tt.Wheel(g.X+g.W/2, g.Y+g.H/2, 0, -120)
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if first, _ := f.list.Visible(); first != 0 {
		t.Fatalf("top row %d after reaching the newest, want 0", first)
	}
}
