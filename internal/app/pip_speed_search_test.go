package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPipBoost(t *testing.T) {
	for _, source := range []string{"小窗", "主窗口"} {
		t.Run(source, func(t *testing.T) {
			p := stub("推荐", 1)
			ready(t, p.list[0])
			a := withRoots(&app{pages: []*page{p}})
			a.setSpeed(modeDouyin, 1.25)
			a.setBoostRate(2.5)
			a.setPip(true)
			main, pip := newTester(a), newPipTester(a, 360, 200)
			main.Frame()
			pip.Move(-1, -1)
			pip.Frame()
			keys, other := pip, main
			if source == "主窗口" {
				keys, other = main, pip
			}
			keys.KeyDown(ui.KeyRight)
			keys.Frame()
			other.Frame()
			keys.Advance(350 * time.Millisecond)
			keys.Frame()
			other.Frame()
			pip.Frame()
			const badge = "2.5 倍速播放中 ▸▸"
			if !pip.HasText(badge) || pip.HasText("关闭小窗") || math.Float64frombits(a.speedBits.Load()) != 2.5 {
				t.Fatalf("held with controls hidden: rate=%g texts=%q", a.rate(), pip.Texts())
			}
			pip.Move(100, 100)
			pip.Frame()
			if !pip.HasText("倍速：2.5x") || !pip.HasText(badge) {
				t.Fatalf("held with controls visible: %q", pip.Texts())
			}
			keys.KeyUp(ui.KeyRight)
			keys.Frame()
			pip.Frame()
			if !pip.HasText("倍速：1.25x") || pip.HasText(badge) || math.Float64frombits(a.speedBits.Load()) != 1.25 {
				t.Fatalf("released: rate=%g texts=%q", a.rate(), pip.Texts())
			}
		})
	}
}

func TestSearchClear(t *testing.T) {
	for _, mode := range []appMode{modeDouyin, modeTikTok} {
		t.Run(mode.String(), func(t *testing.T) {
			a := withRoots(&app{mode: mode, pages: []*page{stub("推荐", 1)}})
			a.feed.grid = true // a narrow video player hides the top bar
			tt := newTesterSized(a, 720, 540)
			tt.Frame()
			if tt.HasText("清空搜索") {
				t.Fatal("clear button in empty search field")
			}
			click(t, tt, "搜索")
			tt.Compose("meishi", 6)
			tt.Key(0, ui.KeyEnter)
			tt.Type("美食")
			// A repeated suggestion must not make the rows share input state.
			a.sugs, a.sugFor = []string{"美食做法家常菜", "美食做法家常菜"}, "美食"
			tt.Frame()
			if caret, ok := tt.TextCaret(); !ok || caret.H <= 0 || a.query != "美食" || !tt.HasText("美食做法家常菜") {
				t.Fatalf("IME commit: query=%q caret=%+v active=%v", a.query, caret, ok)
			}
			input, hasInput := tt.Find("搜索")
			clear, hasClear := tt.Find("清空搜索")
			goBtn, hasGo := tt.Find("搜索按钮")
			if !hasInput || !hasClear || !hasGo || input.W <= 0 || input.X+input.W > clear.X || clear.X+clear.W > goBtn.X {
				t.Fatalf("search controls: input=%+v clear=%+v go=%+v", input, clear, goBtn)
			}
			click(t, tt, "清空搜索")
			if a.query != "" || a.sugFor != "" || len(a.sugs) != 0 || tt.HasText("清空搜索") || tt.HasText("美食做法家常菜") {
				t.Fatalf("search after clearing: %q %q", a.query, tt.Texts())
			}
			tt.Type("新词")
			tt.Frame()
			if a.query != "新词" {
				t.Fatalf("typing immediately after clearing: %q", a.query)
			}
		})
	}
}
