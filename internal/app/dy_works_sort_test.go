package app

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestAuthorWorksSort(t *testing.T) {
	client, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aweme/v1/web/user/profile/other/" {
			fmt.Fprint(w, `{"status_code":0,"user":{"sec_uid":"au","nickname":"作者"}}`)
			return
		}
		var start int
		fmt.Sscan(r.URL.Query().Get("max_cursor"), &start)
		var posts []string
		for i := start; i < min(start+18, 80); i++ {
			posts = append(posts, fmt.Sprintf(`{"aweme_id":"w%d","desc":"作品%d","is_top":%d,"statistics":{"digg_count":%d},"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?id=w%d"]}}}`, i, i, onOff(i < 2, 1, 0), i/2, i))
		}
		fmt.Fprintf(w, `{"status_code":0,"has_more":%d,"max_cursor":%d,"aweme_list":[%s]}`, onOff(start+18 < 80, 1, 0), start+18, strings.Join(posts, ","))
	})
	a := withRoots(&app{c: client, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	a.openAuthorHandle(a.cur(), "作者", "au", "")
	p := a.cur()
	drain(t, a, func() bool { return p.user != nil && !p.fetching })
	tt := newTester(a)
	check := func(want ...int) {
		t.Helper()
		for i, id := range want {
			if got := p.list[i].v.ID; got != fmt.Sprint("w", id) {
				t.Fatalf("work %d = %s, want w%d", i, got, id)
			}
		}
	}
	check(0, 1, 2, 3)
	if err := tt.Click("最热"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		tt.Advance(time.Second)
		drain(t, a, func() bool { return !p.fetching })
		tt.Frame()
	}
	if len(p.list) != 72 || !tt.HasText("已加载 72 个作品 · 按赞排序") {
		t.Fatalf("loaded %d, header %q", len(p.list), tt.Texts())
	}
	check(0, 1, 70, 71, 68, 69)
	shot(t, tt, "author-hot.png")
	for _, s := range p.list {
		s.loading = true
	}
	if err := tt.Click("作品71"); err != nil {
		t.Fatal(err)
	}
	if !p.playing || p.list[p.idx].v.ID != "w71" {
		t.Fatalf("clicked w71, playing index %d", p.idx)
	}
	a.step(1)
	if got := p.list[p.idx].v.ID; got != "w68" {
		t.Fatalf("next = %s", got)
	}
	a.back()
	for range 2 {
		p.gridList.ScrollToEnd()
		tt.Frame()
		drain(t, a, func() bool { return !p.fetching })
	}
	tt.Frame()
	if !p.done || !tt.HasText("全部 80 个作品 · 按赞排序") {
		t.Fatalf("after paging: %q", tt.Texts())
	}
	check(0, 1, 78, 79, 76, 77)
	if err := tt.Click("最新"); err != nil {
		t.Fatal(err)
	}
	for i, s := range p.list {
		if s.v.ID != fmt.Sprint("w", i) {
			t.Fatalf("restored work %d = %s", i, s.v.ID)
		}
	}
}

func TestWorksTabSort(t *testing.T) {
	rec := stub("推荐", 1)
	rec.list[0].v = dy.Video{ID: "current", AuthorID: "au", Author: "作者"}
	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 16)})
	sh := &sheet{v: rec.list[0].v, tab: sheetTabAuthor}
	a.sheet = sh
	f := sh.feed(sheetTabAuthor)
	f.profile = &dy.User{}
	work := func(id string, likes int) dy.Video {
		return dy.Video{ID: id, Desc: id, AuthorID: "au", Author: "作者", Likes: likes}
	}
	f.items = []dy.Video{work("pinned", 1), work("new", 2), work("popular", 50)}
	f.items[0].Pinned = true
	f.done = true
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, a.sheet, 300) }, 300, 660)
	if err := tt.Click("最热"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	pin, ok1 := tt.Find("pinned")
	hot, ok2 := tt.Find("popular")
	newest, ok3 := tt.Find("new")
	if !ok1 || !ok2 || !ok3 || !(pin.X < hot.X && hot.X < newest.X) {
		t.Fatalf("positions %v %v %v", pin, hot, newest)
	}
	if err := tt.Click("popular"); err != nil {
		t.Fatal(err)
	}
	if a.cur().idx != 1 || a.sheet.v.ID != "popular" {
		t.Fatalf("playing index %d, video %s", a.cur().idx, a.sheet.v.ID)
	}
	a.step(1)
	if a.sheet.v.ID != "new" {
		t.Fatalf("next = %s", a.sheet.v.ID)
	}
	if err := tt.Click("最新"); err != nil {
		t.Fatal(err)
	}
	if p := a.cur(); p.idx != 1 || p.list[p.idx].v.ID != "new" {
		t.Fatalf("lost current work after restoring latest, index %d", p.idx)
	}
	setUILang(langEnglish)
	defer setUILang("")
	tt.Frame()
	if err := tt.Click(tl("最热")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(tl("最新")) || !tt.HasText("All 3 · By likes") || hasHan(tl("最热")+tl("最新")+tl("作品排序")+tl("已加载 72 个作品 · 按赞排序")) {
		t.Fatalf("English sort: %q", tt.Texts())
	}
	shot(t, tt, "works-hot-en.png")
}

func TestWorksHotLocateAndReturnFromJump(t *testing.T) {
	posts := make([]timelinePost, 150)
	for i := range posts {
		posts[i] = timelinePost{id: fmt.Sprint("v", i), sec: 1790000000 - int64(i)*86400}
	}
	client, _ := fakeDouyin(t, serveAuthorTimeline([]timelinePost{{id: "pin", sec: 1700000000, pinned: true}}, posts))
	rec := stub("推荐", 1)
	rec.list[0].v = dy.Video{ID: "v130", AuthorID: "au", Created: time.Unix(posts[130].sec, 0)}
	a := withRoots(&app{c: client, pages: []*page{rec}, posted: make(chan func(), 64)})
	a.toggleVideoSheet(rec.list[0], sheetTabAuthor)
	sh := a.sheet
	sh.author.profile = &dy.User{}
	drain(t, a, func() bool { return !sh.author.busy })
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh, 340) }, 340, 490)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("最热")
	click("正在播放")
	drain(t, a, func() bool {
		tt.Frame()
		return !sh.author.busy && !sh.author.seeking && !sh.author.prevBusy
	})
	if !sh.author.canLoadNewer() || !tt.HasText("播放中") {
		t.Fatalf("expected a time window around v130: %q", tt.Texts())
	}
	sh.author.list.ScrollTo(0, ui.Start)
	tt.Frame()
	tt.Frame()
	click("最热")
	for range 5 {
		tt.Advance(time.Second)
		drain(t, a, func() bool { return !sh.author.busy })
		tt.Frame()
	}
	vs, _, _, _ := sh.author.videos()
	if len(vs) != 73 || vs[0].ID != "pin" || vs[72].ID != "v71" || !tt.HasText("已加载 73 个作品 · 按赞排序") {
		t.Fatalf("after jump: %d works, %q", len(vs), tt.Texts())
	}
	sh.v.ID = "v60"
	click("正在播放")
	tt.Frame()
	if !tt.HasText("播放中") || sh.author.busy || sh.author.seeking {
		t.Fatalf("loaded work was not located in place: %q", tt.Texts())
	}
}
