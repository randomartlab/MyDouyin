package app

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// #1038: 精选's top keeps its categories alone, in 全部 as in another
// category: no 精选首卡布局 and none of 放大突出, 自动 or 统一等大.
func TestFeaturedTopBarHasNoHeroLayout1038(t *testing.T) {
	t.Parallel()
	for _, game := range []bool{false, true} {
		a := picksApp(9)
		if game {
			gameTab(a, 9)
		}
		tt := newTesterSized(a, 1100, 1400)
		tt.Frame()
		shot(t, tt, fmt.Sprintf("picks-top-1038-%v.png", game))
		for _, label := range append([]string{"精选首卡布局"}, pickLayoutLabels()...) {
			if _, ok := tt.Find(label); ok {
				t.Fatalf("game %v: 精选's top shows %s", game, label)
			}
		}
		all, ok := tt.Find("全部")
		first := fmt.Sprint(map[bool]string{false: "精选视频", true: "游戏视频"}[game], 0)
		card, cardOK := tt.Find(first)
		if !ok || !cardOK || !tt.HasText("游戏") || all.Y > card.Y || card.Y-all.Y > 80 {
			t.Fatalf("game %v: categories %+v over the first card %+v; texts %q", game, all, card, tt.Texts())
		}
	}
}

// #1038: 精选首卡布局 is set in 抖音's settings, and each of its three
// choices lays 精选 out at once and is kept for the next launch.
func TestPickLayoutSettings1038(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := fullDouyinDockApp(t, true)
	a.loadSettings(file)
	p := stub("精选", 9)
	p.grid = true
	for i, s := range p.list {
		s.v.ID, s.v.Desc, s.loading = fmt.Sprint(i), fmt.Sprint("精选视频", i), false
	}
	a.picks = p
	a.root(p)
	tt := newTesterSized(a, 1280, 900)
	grid := newTesterSized(a, 1100, 1400)
	for _, tc := range []struct {
		label  string
		layout pickLayout
		big    bool // at 1100 wide, where 自动 has no big card (#906)
	}{
		{"统一等大", pickUniform, false},
		{"放大突出", pickFeatured, true},
		{"自动", pickAuto, false},
		{"放大突出", pickFeatured, true},
	} {
		a.openModeSettings(modeDouyin)
		tt.Frame()
		clickScrolled(t, tt, tc.label)
		tt.Frame()
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if a.settingsOpen {
			t.Fatal("Escape left the settings open")
		}
		grid.Frame()
		w0, w1 := cardWidth(t, grid, "精选视频0"), cardWidth(t, grid, "精选视频1")
		if a.pickLayout != tc.layout || (w0 > 1.5*w1) != tc.big {
			t.Fatalf("%s: layout %q, widths %v / %v, want big %v", tc.label, a.pickLayout, w0, w1, tc.big)
		}
		flushTestSettings(t, a)
		next := fullDouyinDockApp(t, true)
		next.loadSettings(file)
		if next.pickLayout != tc.layout {
			t.Fatalf("%s reloaded: layout %q", tc.label, next.pickLayout)
		}
		flushTestSettings(t, next)
	}
}
