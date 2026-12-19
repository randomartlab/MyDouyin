package app

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func findTestApp(t *testing.T, sh *sheet) (*app, *ui.Tester) {
	p := stub("推荐", 2)
	ready(t, p.list[0])
	p.list[0].comments = sh
	p.list[1].comments = &sheet{done: true}
	a := withRoots(&app{mode: modeDouyin, pages: []*page{p}, posted: make(chan func(), 8)})
	return a, newTester(a)
}

func TestCommentFindNavigation(t *testing.T) {
	sh := &sheet{done: true, items: []dy.Comment{{ID: "root", Author: "MiXeD", Replies: 1}}, threads: map[string]*thread{"root": {open: true, done: true, items: []dy.Comment{{ID: "reply", Text: "a mixed reply"}}}}}
	for i := range 40 {
		sh.items = append(sh.items, dy.Comment{ID: fmt.Sprint(i), Text: "other"})
	}
	sh.items = append(sh.items, dy.Comment{ID: "last", Text: "mixed MIXED"})
	a, tt := findTestApp(t, sh)
	a.setFullScreen(true)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Type("MIXed")
	tt.Frame()
	counter := func(want string) {
		t.Helper()
		if _, ok := tt.Access(want); !ok {
			t.Fatalf("missing counter %s, query=%q", want, sh.findBar.query)
		}
	}
	counter("1/4")
	if sh.commentRowColor(0, "root") == sh.commentRowColor(1, "reply") || sh.commentRowColor(1, "reply") == sh.commentRowColor(3, "0") {
		t.Fatal("missing distinct highlights")
	}
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	counter("4/4")
	if first, last := sh.list.Visible(); first == 0 || last < len(sh.rows)-2 {
		t.Fatalf("last match outside viewport %d..%d", first, last)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	counter("1/4")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	counter("2/4")
	sh.threads["root"].open = false
	tt.Frame()
	counter("1/3")
	tt.TypeKey(ui.Alt, ui.KeyD, "∂")
	tt.Frame()
	counter("1/3")
	tt.Type("other")
	tt.Frame()
	counter("1/40")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sh.findBar != nil || a.sheet != sh || !a.fullScreen() || sh.commentRowColor(2, "0") != (ui.Color{}) {
		t.Fatal("Escape must only clear find")
	}
	if err := tt.Click("评论区查找"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("mixed")
	tt.Frame()
	counter("1/3")
	for _, label := range []string{"下一个匹配", "上一个匹配", "关闭评论查找"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		switch label {
		case "下一个匹配":
			counter("2/3")
		case "上一个匹配":
			counter("1/3")
		default:
			if sh.findBar != nil {
				t.Fatal("close button left find open")
			}
		}
	}
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	a.escape()
	if sh.findBar != nil || a.sheet != sh || !a.fullScreen() {
		t.Fatal("window Escape must close find bar before theater or sheet")
	}
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	a.followSheet(a.cur().list[1], sh)
	if a.sheet.findBar != nil {
		t.Fatal("find leaked into next video")
	}
}

func TestCommentFindPagination(t *testing.T) {
	pages := [][]dy.Comment{{{ID: "1", Text: "first"}}, {{ID: "2", Text: "second"}}, {{ID: "3", Text: "SECOND again"}}}
	sh := &sheet{next: func() ([]dy.Comment, error) {
		if len(pages) == 0 {
			return nil, nil
		}
		page := pages[0]
		pages = pages[1:]
		return page, nil
	}}
	a, tt := findTestApp(t, sh)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	drainPosted(t, a.posted)
	tt.Frame()
	tt.Type("sec")
	tt.Frame()
	tt.Type("ond")
	tt.Advance(time.Second)
	tt.Frame()
	for i, want := range []string{"0/0", "1/1", "2/2"} {
		if _, ok := tt.Access(want); !ok || sh.fetching || len(sh.items) != i+1 {
			t.Fatalf("want %s after %d pages, fetching=%v items=%d", want, i+1, sh.fetching, len(sh.items))
		}
		if err := tt.Click("加载更多评论继续查找"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		drainPosted(t, a.posted)
		tt.Frame()
	}
	if _, ok := tt.Access("加载更多评论继续查找"); ok || !sh.done {
		t.Fatal("offered another page at end")
	}
}

func TestCommentFindShortcutSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a, _ := findTestApp(t, &sheet{done: true})
	a.loadSettings(file)
	if b := resolveKeys(map[string]string{"clear": (keyCombo{ui.Alt, ui.KeyD}).String()}); len(b[actCommentFind].combos) != 0 {
		t.Fatal("overrode an existing custom shortcut")
	}
	a.keyRec = &keyRecording{id: actCommentFind, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyU})
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	a, tt := findTestApp(t, &sheet{done: true})
	a.loadSettings(file)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	if a.sheet != nil {
		t.Fatal("old binding still active")
	}
	tt.Key(0, ui.KeyU)
	tt.Frame()
	if a.sheet == nil || a.sheet.findBar == nil {
		t.Fatal("custom binding did not open find")
	}
	a.resetKeys()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	if a.sheet == nil || a.sheet.findBar == nil {
		t.Fatal("default binding not restored")
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
}
