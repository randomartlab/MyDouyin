package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// #1055: a 共创 in 推荐 says so beside its author; the list it opens marks
// the author 主作者 with their part, then each co-creator with theirs. F
// opens the author's TA的作品, the author's name their page, and a
// co-creator pressed in the list theirs.
func TestCoCreatorBadgeChoosesWhose(t *testing.T) {
	rec := stub("推荐", 1)
	rec.list[0].v = dy.Video{ID: "x", AuthorID: "sec-main", Author: "主作者名", AuthorRole: "策划",
		CoCreators: []dy.CoCreator{
			{User: dy.User{ID: "sec-a", Name: "联合甲"}, Role: "出镜"},
			{User: dy.User{ID: "sec-b", Name: "联合乙"}},
		}}
	a := withRoots(&app{pages: []*page{rec}, posted: make(chan func(), 64)})
	var opened []string
	a.openAuthorFn = func(_ *page, name, id string) { opened = append(opened, name+" "+id) }
	tt := newTester(a)
	tt.Frame()

	tt.Key(0, ui.KeyF)
	settleSheet(tt)
	if sh := a.sheet; sh == nil || sh.tab != sheetTabAuthor || !tt.HasText("查看 主作者名 的主页") {
		t.Fatalf("F: panel %+v; want 主作者名's TA的作品: %q", sh, tt.Texts())
	}
	tt.Key(0, ui.KeyF)
	settleSheet(tt)

	if !tt.HasText("共创 · 3人") {
		t.Fatalf("badge: %q", tt.Texts())
	}
	if err := tt.Click("查看共创作者"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, s := range []string{"主作者", "策划", "联合甲", "出镜", "联合乙", "共创"} {
		if !tt.HasText(s) {
			t.Fatalf("list lacks %q: %q", s, tt.Texts())
		}
	}
	main, _ := tt.Find("主作者")
	jia, _ := tt.Find("联合甲")
	if main.Y+main.H < jia.Y || main.Y > jia.Y+jia.H || main.X >= jia.X {
		t.Fatalf("主作者 not first: %+v, 联合甲 %+v", main, jia)
	}
	if err := tt.Click("@联合乙"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != "联合乙 sec-b" {
		t.Fatalf("pressing 联合乙 opened %q", opened)
	}
}

// #1055: an account a search (or 关注) lists twice shows once, as the
// log's "two elements under one parent have the key u:MS4wLjAB…" had it
// twice under one key.
func TestCoCreatorUsersRowOncePerAccount(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	s := stub("搜索：共创", 1)
	s.grid, s.users = true, []dy.User{{ID: "MS4wLjABdup", Name: "重复的人"}, {ID: "MS4wLjABone", Name: "另一人"}, {ID: "MS4wLjABdup", Name: "重复的人"}}
	a.pages = append(a.pages, s)
	tt := newTester(a)
	tt.Frame()
	n := 0
	for _, info := range tt.AccessAll() {
		if info.Name == "重复的人" && info.Role == ui.RoleButton {
			n++
		}
	}
	if n != 1 || !tt.HasText("另一人") {
		t.Fatalf("重复的人 shows %d times: %q", n, tt.Texts())
	}
}
