package app

import (
	"fmt"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func TestCommentFindMatchesEachOccurrence1049(t *testing.T) {
	for _, tc := range []struct {
		s, q string
		want [][2]int
	}{
		{"mixed MIXED", "MIXed", [][2]int{{0, 5}, {6, 11}}},
		{"aaaa", "aa", [][2]int{{0, 2}, {2, 4}}},
		{"小猫爱猫", "猫", [][2]int{{3, 6}, {9, 12}}},
		{"none", "x", nil},
		{"abc", "", nil},
	} {
		got := foldMatches(tc.s, tc.q)
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("foldMatches(%q, %q) = %v, want %v", tc.s, tc.q, got, tc.want)
		}
	}
}

// inkIn counts the pixels of rect r in the tester's last frame that are ink.
func inkIn(tt *ui.Tester, r ui.Rect, ink ui.Color) int {
	img := tt.Image()
	n := 0
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if p := img.RGBAAt(x, y); p.R == ink.R && p.G == ink.G && p.B == ink.B {
				n++
			}
		}
	}
	return n
}

func TestCommentFindInlineOccurrences1049(t *testing.T) {
	const many = "猫咪 猫 和 猫"
	const mention = "@猫王 你好"
	sh := &sheet{done: true, items: []dy.Comment{
		{ID: "many", Author: "甲", Text: many},
		{ID: "link", Author: "乙", Text: mention, Links: []dy.CommentLink{{Start: 0, End: len("@猫王"), Kind: dy.CommentMention, Target: "u1"}}},
	}}
	for i := range 30 {
		sh.items = append(sh.items, dy.Comment{ID: fmt.Sprint(i), Author: "路人", Text: "无关"})
	}
	sh.items = append(sh.items, dy.Comment{ID: "author", Author: "猫奴", AuthorID: "u2", Text: "末尾"})
	a, tt := findTestApp(t, sh)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyD)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Type("猫")
	tt.Frame()
	tt.Frame()
	counter := func(want string) {
		t.Helper()
		if _, ok := tt.Access(want); !ok {
			t.Fatalf("missing counter %s", want)
		}
	}
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q not shown: %q", label, tt.Texts())
		}
		return r
	}
	marked := func(label string, current, other bool) {
		t.Helper()
		r := find(label)
		if c, o := inkIn(tt, r, findCurrentBg) > 0, inkIn(tt, r, findOtherBg) > 0; c != current || o != other {
			t.Fatalf("%q marked current %v other %v, want %v %v", label, c, o, current, other)
		}
	}

	// Three in one comment, one in a mention, one in a name: five.
	counter("1/5")
	marked(many, true, true)
	marked(mention, false, true)

	// Enter goes on through the same comment, an occurrence at a time.
	starts := []int{sh.findBar.hits[sh.findBar.current].start}
	for _, want := range []string{"2/5", "3/5"} {
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		counter(want)
		h := sh.findBar.hits[sh.findBar.current]
		if sh.rows[h.row].kind != rowComment || sh.items[sh.rows[h.row].ci].ID != "many" || h.start <= starts[len(starts)-1] {
			t.Fatalf("%s: current %+v after starts %v", want, h, starts)
		}
		starts = append(starts, h.start)
		marked(many, true, true)
	}

	// Then into the mention, the comment before keeping only the soft marks.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	counter("4/5")
	marked(mention, true, false)
	marked(many, false, true)

	// Then the name far below, scrolled to.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	counter("5/5")
	marked("猫奴", true, false)
	if inkIn(tt, find("末尾"), findCurrentBg)+inkIn(tt, find("末尾"), findOtherBg) != 0 {
		t.Fatal("marked a text without the query")
	}

	// Shift+Enter goes back.
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	counter("4/5")
	marked(mention, true, false)

	// Closed, nothing is marked.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if sh.findBar != nil {
		t.Fatal("Escape left find open")
	}
	if r := find(mention); inkIn(tt, r, findCurrentBg)+inkIn(tt, r, findOtherBg) != 0 {
		t.Fatal("marks outlived the find")
	}
	_ = a
}

// A translation shown in a comment's place has none of the find's marks:
// they are bytes of the text searched.
func TestCommentFindMarksOnlySearchedText1049(t *testing.T) {
	sh := &sheet{findBar: &commentFind{query: "cat", pageStart: -1}, items: []dy.Comment{{ID: "1", Author: "Cathy", Text: "a cat"}}}
	sh.rows = []commentRow{{kind: rowComment, ci: 0}}
	sh.findBar.update(sh)
	if got := sh.findMarks("1", findText, "a cat"); len(got) != 1 || got[0] != (findMark{2, 5, false}) {
		t.Fatalf("text marks %v", got)
	}
	if got := sh.findMarks("1", findAuthor, "Cathy"); len(got) != 1 || got[0] != (findMark{0, 3, true}) {
		t.Fatalf("author marks %v", got)
	}
	if got := sh.findMarks("1", findText, "一只猫"); got != nil {
		t.Fatalf("marks on a translation %v", got)
	}
	spans := markSpans("a cat", 0, sh.findMarks("1", findText, "a cat"), plainSpans)
	if len(spans) != 2 || spans[1].Text != "cat" || spans[1].Background != findOtherBg || spans[0].Background != (ui.Color{}) {
		t.Fatalf("spans %+v", spans)
	}
}
