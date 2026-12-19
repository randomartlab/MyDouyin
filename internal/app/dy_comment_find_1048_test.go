package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// fakeCommentPages serves comment pages, page(n) the nth asked for, and
// counts what was asked and how many at once.
type fakeCommentPages struct {
	mu                    sync.Mutex
	calls, busy, mostBusy int
	page                  func(n int) ([]dy.Comment, error)
}

func (p *fakeCommentPages) next() ([]dy.Comment, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.busy++
	p.mostBusy = max(p.mostBusy, p.busy)
	p.mu.Unlock()
	cs, err := p.page(n)
	p.mu.Lock()
	p.busy--
	p.mu.Unlock()
	return cs, err
}

func (p *fakeCommentPages) asked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func otherComments(n int) ([]dy.Comment, error) {
	return []dy.Comment{{ID: fmt.Sprint("p", n), Text: fmt.Sprint("别的 ", n)}}, nil
}

// autoFindApp opens 评论区查找 on comments that page from page.
func autoFindApp(t *testing.T, page func(n int) ([]dy.Comment, error)) (*app, *ui.Tester, *sheet, *fakeCommentPages) {
	t.Helper()
	p := &fakeCommentPages{page: page}
	sh := &sheet{items: []dy.Comment{{ID: "0", Text: "起点"}}, next: p.next}
	for i := range 39 { // the footer out of view, which loads by itself with find closed
		sh.items = append(sh.items, dy.Comment{ID: fmt.Sprint("s", i), Text: fmt.Sprint("填充 ", i)})
	}
	a, tt := findTestApp(t, sh)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return a, tt, sh, p
}

func offered(tt *ui.Tester, label string) bool {
	_, ok := tt.Access(label)
	return ok
}

// landPage lets the page asked for come.
func landPage(t *testing.T, a *app, tt *ui.Tester) {
	t.Helper()
	drainPosted(t, a.posted)
	tt.Frame()
}

func TestCommentFindLoadButtonsShown1048(t *testing.T) {
	a, tt, sh, _ := autoFindApp(t, otherComments)
	if !offered(tt, "加载更多评论继续查找") || !offered(tt, "自动加载更多评论") {
		t.Fatalf("no query: load buttons missing: %q", tt.Texts())
	}
	tt.Type("起点")
	tt.Frame()
	if !offered(tt, "加载更多评论继续查找") || !offered(tt, "自动加载更多评论") {
		t.Fatal("a match before the end: load buttons missing")
	}

	// Off, they wait for the last match, as before.
	a.commentFindPrefs.ButtonsOff = true
	sh.findBar.query = ""
	tt.Frame()
	if offered(tt, "加载更多评论继续查找") || offered(tt, "自动加载更多评论") {
		t.Fatal("常驻显示 off: load buttons shown with no query")
	}
	tt.Type("无此词")
	tt.Frame()
	if !offered(tt, "加载更多评论继续查找") || !offered(tt, "自动加载更多评论") {
		t.Fatal("常驻显示 off: load buttons missing past the last match")
	}

	a.commentFindPrefs = commentFindPrefs{AutoOff: true}
	tt.Frame()
	if !offered(tt, "加载更多评论继续查找") || offered(tt, "自动加载更多评论") {
		t.Fatal("自动加载 off: wrong buttons")
	}

	a.commentFindPrefs = commentFindPrefs{}
	sh.done = true
	tt.Frame()
	if offered(tt, "加载更多评论继续查找") || offered(tt, "自动加载更多评论") {
		t.Fatal("every comment loaded: load buttons still shown")
	}
}

func TestCommentAutoLoadRestsAndStopsAtCap1048(t *testing.T) {
	a, tt, sh, p := autoFindApp(t, otherComments)
	tt.Type("无此词")
	tt.Frame()
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for page := 1; page <= 5; page++ {
		if p.asked() != page {
			t.Fatalf("page %d: asked %d", page, p.asked())
		}
		landPage(t, a, tt)
		if page == 1 && !offered(tt, "停止自动加载（已加载 1 页 · 1 条）") {
			t.Fatalf("running: no stop button with its count: %q", tt.Texts())
		}
		if page == 5 {
			break
		}
		// Not before the rest of 2 s; by its most, with the jitter.
		tt.Advance(1900 * time.Millisecond)
		tt.Frame()
		if p.asked() != page {
			t.Fatalf("page %d: asked the next %v early", page, p.asked())
		}
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
	}
	if !offered(tt, "已自动加载 5 页，已暂停") || sh.findBar.auto != nil || !offered(tt, "自动加载更多评论") {
		t.Fatalf("at the cap: %q", tt.Texts())
	}
	tt.Advance(10 * time.Second)
	tt.Frame()
	if p.asked() != 5 || p.mostBusy != 1 || len(sh.items) != 45 {
		t.Fatalf("after the cap: asked %d, most at once %d, items %d", p.asked(), p.mostBusy, len(sh.items))
	}

	// Its settings: a 1 s rest and a cap of 2.
	a.commentFindPrefs = commentFindPrefs{Interval: 1, Pages: 2}
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	landPage(t, a, tt)
	tt.Advance(1250 * time.Millisecond)
	tt.Frame()
	landPage(t, a, tt)
	tt.Advance(5 * time.Second)
	tt.Frame()
	if p.asked() != 7 || !offered(tt, "已自动加载 2 页，已暂停") {
		t.Fatalf("1 s, 2 pages: asked %d, %q", p.asked(), tt.Texts())
	}
}

func TestCommentAutoLoadPausesAtMatch1048(t *testing.T) {
	a, tt, sh, p := autoFindApp(t, func(n int) ([]dy.Comment, error) {
		if n == 2 {
			return []dy.Comment{{ID: "hit", Text: "终于找到关键词"}}, nil
		}
		return otherComments(n)
	})
	tt.Type("关键词")
	tt.Frame()
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	landPage(t, a, tt)
	tt.Advance(2500 * time.Millisecond)
	tt.Frame()
	landPage(t, a, tt)
	tt.Frame()
	if sh.findBar.auto != nil || !offered(tt, "找到匹配，已暂停自动加载") || !offered(tt, "1/1") {
		t.Fatalf("a match: %q", tt.Texts())
	}
	tt.Advance(10 * time.Second)
	tt.Frame()
	if p.asked() != 2 {
		t.Fatalf("asked %d after the match", p.asked())
	}

	// Told to go on past matches, it does.
	a.commentFindPrefs.KeepOnMatch = true
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	landPage(t, a, tt)
	tt.Advance(2500 * time.Millisecond)
	tt.Frame()
	if p.asked() != 4 {
		t.Fatalf("找到匹配后自动暂停 off: asked %d", p.asked())
	}
}

func TestCommentAutoLoadStopsAtOnce1048(t *testing.T) {
	failing := func(n int) ([]dy.Comment, error) {
		if n == 2 {
			return nil, errors.New("接口出错")
		}
		return otherComments(n)
	}
	start := func(t *testing.T) (*app, *ui.Tester, *sheet, *fakeCommentPages) {
		t.Helper()
		a, tt, sh, p := autoFindApp(t, failing)
		if err := tt.Click("自动加载更多评论"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		landPage(t, a, tt)
		if sh.findBar.auto == nil || p.asked() != 1 {
			t.Fatalf("not running: asked %d", p.asked())
		}
		return a, tt, sh, p
	}
	idle := func(t *testing.T, tt *ui.Tester, p *fakeCommentPages, want int) {
		t.Helper()
		for range 4 {
			tt.Advance(3 * time.Second)
			tt.Frame()
		}
		if p.asked() != want {
			t.Fatalf("asked %d, want %d", p.asked(), want)
		}
	}

	t.Run("error", func(t *testing.T) {
		a, tt, sh, p := start(t)
		tt.Advance(2500 * time.Millisecond)
		tt.Frame()
		landPage(t, a, tt)
		if sh.findBar.auto != nil || !offered(tt, "加载评论出错，已停止自动加载") {
			t.Fatalf("an error: %q", tt.Texts())
		}
		idle(t, tt, p, 2)
	})
	t.Run("verify", func(t *testing.T) {
		_, tt, sh, p := start(t)
		sh.verifying = true
		tt.Frame()
		if sh.findBar.auto != nil || !offered(tt, "抖音要求验证，已停止自动加载") {
			t.Fatalf("a check: %q", tt.Texts())
		}
		idle(t, tt, p, 1)
	})
	t.Run("stop", func(t *testing.T) {
		_, tt, _, p := start(t)
		if err := tt.Click("停止自动加载（已加载 1 页 · 1 条）"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		idle(t, tt, p, 1)
	})
	t.Run("close find", func(t *testing.T) {
		_, tt, sh, p := start(t)
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if sh.findBar != nil {
			t.Fatal("Escape left find open")
		}
		idle(t, tt, p, 1)
	})
	t.Run("next video", func(t *testing.T) {
		a, tt, sh, p := start(t)
		a.step(1)
		tt.Frame()
		if a.sheet == sh || a.sheet.findBar != nil {
			t.Fatal("the next video kept the run's comments")
		}
		idle(t, tt, p, 1)
		a.followSheet(a.cur().list[0], a.sheet)
		tt.Frame()
		if a.sheet == nil || a.sheet.findBar != nil {
			t.Fatal("back on the video, the run is still there")
		}
		idle(t, tt, p, 1)
	})
	t.Run("another tab", func(t *testing.T) {
		a, tt, sh, p := start(t)
		a.pickSheetTab(sh, sheetTabRelated)
		tt.Frame()
		idle(t, tt, p, 1)
		a.pickSheetTab(sh, sheetTabComments)
		tt.Frame()
		idle(t, tt, p, 1)
	})
	t.Run("close comments", func(t *testing.T) {
		a, tt, sh, p := start(t)
		if err := tt.Click("关闭评论"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.sheet != nil {
			t.Fatal("comments still open")
		}
		idle(t, tt, p, 1)
		a.comments(a.shownVideo())
		tt.Frame()
		if a.sheet != sh || sh.findBar != nil {
			t.Fatal("reopened comments kept the run")
		}
		idle(t, tt, p, 1)
	})
}

func TestCommentFindTabFocus1048(t *testing.T) {
	a, tt, sh, p := autoFindApp(t, otherComments)
	tt.Type("无此词")
	tt.Frame()

	// Tab, then Enter: 加载更多评论继续查找.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if p.asked() != 1 {
		t.Fatalf("Tab, Enter: asked %d", p.asked())
	}
	landPage(t, a, tt)

	// Tab twice, then Space: 自动加载更多评论, and Space again stops it.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if sh.findBar.auto == nil {
		t.Fatal("Tab, Tab, Space did not start 自动加载")
	}
	landPage(t, a, tt)
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if sh.findBar.auto != nil {
		t.Fatal("Space on 停止自动加载 did not stop it")
	}

	// Shift+Tab twice goes back to the query, which takes typing again.
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	tt.Type("呀")
	tt.Frame()
	if sh.findBar.query != "无此词呀" {
		t.Fatalf("Shift+Tab twice: query %q", sh.findBar.query)
	}
}

func TestCommentFindSettingsPersist1048(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a, _ := findTestApp(t, &sheet{done: true})
	a.loadSettings(file)
	if p := a.commentFindPrefs; p != (commentFindPrefs{}) || p.interval() != 2*time.Second || p.pages() != 5 {
		t.Fatalf("defaults %+v: %v, %d pages", p, p.interval(), p.pages())
	}
	want := commentFindPrefs{ButtonsOff: true, AutoOff: true, KeepOnMatch: true, Interval: 7, Pages: 20}
	a.commentFindPrefs = want
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		CommentFind commentFindPrefs `json:"commentFind"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil || saved.CommentFind != want {
		t.Fatalf("settings.json commentFind = %+v (%v)", saved.CommentFind, err)
	}
	b, _ := findTestApp(t, &sheet{done: true})
	b.loadSettings(file)
	if b.commentFindPrefs != want || b.commentFindPrefs.interval() != 7*time.Second || b.commentFindPrefs.pages() != 20 {
		t.Fatalf("loaded %+v", b.commentFindPrefs)
	}
	if (commentFindPrefs{Interval: 99, Pages: -1}).normal() != (commentFindPrefs{Interval: 2, Pages: 5}) {
		t.Fatal("out-of-range numbers do not fall back to the defaults")
	}
}

// 设置 → 抖音 offers the find bar's switches, and its numbers while
// 自动加载更多评论 is on.
func TestCommentFindSettingsRows1048(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"常驻显示评论搜索加载按钮开关", "找到匹配后自动暂停开关"} {
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	for _, label := range []string{"自动加载间隔选择", "单次最多自动加载页数选择"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing", label)
		}
	}
	clickScrolled(t, tt, "自动加载更多评论开关")
	tt.Frame()
	if _, ok := tt.Find("自动加载间隔选择"); ok {
		t.Fatal("自动加载 off still offers its interval")
	}
	if a.commentFindPrefs != (commentFindPrefs{ButtonsOff: true, AutoOff: true, KeepOnMatch: true}) {
		t.Fatalf("switched: %+v", a.commentFindPrefs)
	}
	flushTestSettings(t, a)
	b := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	b.loadSettings(file)
	if b.commentFindPrefs != a.commentFindPrefs {
		t.Fatalf("loaded %+v, saved %+v", b.commentFindPrefs, a.commentFindPrefs)
	}
}

// While a run goes, 加载更多评论继续查找 waits, disabled: Tab goes past it to
// 停止自动加载 and Shift+Tab from there back to the query.
func TestCommentFindTabPastBusyLoad1048(t *testing.T) {
	_, tt, sh, _ := autoFindApp(t, otherComments)
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	sh.findBar.box.Focus()
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("停止自动加载（已加载 1 页 · 0 条）") {
		t.Fatalf("Tab in a run: 停止自动加载 not focused: %q", tt.Texts())
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	tt.Type("呀")
	tt.Frame()
	if sh.findBar.query != "呀" {
		t.Fatalf("Shift+Tab in a run: query %q", sh.findBar.query)
	}
}

// 自动加载更多评论 turned off in 设置 stops a run going.
func TestCommentAutoLoadOffStopsRun1048(t *testing.T) {
	a, tt, sh, p := autoFindApp(t, otherComments)
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	landPage(t, a, tt)
	a.commentFindPrefs.AutoOff = true
	tt.Advance(3 * time.Second)
	tt.Frame()
	tt.Advance(3 * time.Second)
	tt.Frame()
	if sh.findBar.auto != nil || p.asked() != 1 {
		t.Fatalf("自动加载 off: running %v, asked %d", sh.findBar.auto != nil, p.asked())
	}
}

// A match pauses the run as the page it asked for brings it, however many
// occurrences there were before: the query narrowed while the page came.
func TestCommentAutoLoadPausesAtNewPageMatch1048(t *testing.T) {
	a, tt, sh, p := autoFindApp(t, otherComments)
	tt.Type("填充")
	tt.Frame()
	if err := tt.Click("自动加载更多评论"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	sh.findBar.query = "别的"
	landPage(t, a, tt)
	tt.Frame()
	if sh.findBar.auto != nil || !offered(tt, "找到匹配，已暂停自动加载") {
		t.Fatalf("the page's match: running %v, %q", sh.findBar.auto != nil, tt.Texts())
	}
	tt.Advance(5 * time.Second)
	tt.Frame()
	if p.asked() != 1 {
		t.Fatalf("asked %d after the match", p.asked())
	}
}
