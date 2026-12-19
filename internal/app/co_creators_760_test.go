package app

import (
	"testing"

	"douyin/internal/dy"
)

// A video with 共创 shows how many beside its author; the pill lists each
// with their part, and a click opens one's works as the author's name does.
// A video without them shows nothing more (#760).
func TestCaptionCoCreators(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	a := withRoots(&app{pages: []*page{p}})
	var opened []string
	a.openAuthorFn = func(_ *page, name, id string) { opened = append(opened, name+" "+id) }
	tt := newTester(a)
	tt.Frame()
	if _, ok := tt.Find("@作者"); !ok {
		t.Fatalf("caption: %q", tt.Texts())
	}
	if _, ok := tt.Find("查看共创作者"); ok {
		t.Fatal("a video without 共创 shows the pill")
	}

	p.list[0].v.CoCreators = []dy.CoCreator{
		{User: dy.User{ID: "sec-a", Name: "出镜者"}, Role: "出镜"},
		{User: dy.User{ID: "sec-b", Name: "后期者"}, Role: "后期"},
	}
	tt.Frame()
	if !tt.HasText("共创 · 3人") || tt.HasText("出镜者") {
		t.Fatalf("pill: %q", tt.Texts())
	}
	if err := tt.Click("查看共创作者"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("出镜者") || !tt.HasText("出镜") || !tt.HasText("后期者") || !tt.HasText("后期") {
		t.Fatalf("list: %q", tt.Texts())
	}
	if err := tt.Click("@后期者"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != "后期者 sec-b" {
		t.Fatalf("opened %q", opened)
	}
	if err := tt.Click("收起共创作者"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("出镜者") {
		t.Fatal("the list stayed after 收起")
	}
}
