package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestBriefCaptionNoScrim(t *testing.T) {
	p := stub("推荐", 1)
	s := p.list[0]
	s.v.Desc = "标题\n完整简介"
	a := withRoots(&app{pages: []*page{p}})
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(400, 200).Background(white).Children(func() {
			a.caption(c, p, s, 200, onOff(a.paused, float32(1), 0), a.paused)
		})
	}, 400, 200)

	// Default off: idle hides everything; paused shows the normal full caption.
	tt.Frame()
	if tt.HasText("@作者  标题") || tt.HasText("标题") {
		t.Fatal("default off: idle should hide caption")
	}
	a.paused = true
	tt.Frame()
	if _, ok := tt.Find("@作者"); !ok || !tt.HasText("标题") || tt.HasText("@作者  标题") {
		t.Fatal("default off: paused should show normal caption, not brief caption")
	}

	// Enabled: idle keeps only unshaded author + first line; paused still keeps normal caption.
	a.keepIdleCaption = true
	a.paused = false
	tt.Frame()
	if !tt.HasText("@作者  标题") || tt.HasText("完整简介") {
		t.Fatal("enabled idle: expected only author and first line")
	}
	if px := tt.Image().RGBAAt(380, 190); px.R != 255 {
		t.Fatalf("enabled idle: caption darkened background: %v", px)
	}
	a.paused = true
	tt.Frame()
	if _, ok := tt.Find("@作者"); !ok || tt.HasText("@作者  标题") {
		t.Fatal("enabled paused: should match playing bar with normal caption")
	}

	// Setting persists cleanly across restarts.
	file := filepath.Join(t.TempDir(), "settings.json")
	saved := withRoots(&app{pages: []*page{p}})
	saved.loadSettings(file)
	saved.keepIdleCaption = true
	flushTestSettings(t, saved)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.keepIdleCaption {
		t.Fatal("空闲时保留标题 not persisted")
	}
}

func TestDouyinCaptionClearance(t *testing.T) {
	for _, tc := range []struct {
		name           string
		width, height  int
		comments, full bool
	}{
		{"wide", 1600, 900, false, false},
		{"narrow", 960, 620, false, false},
		{"comments", 960, 620, true, false},
		{"small", 520, 320, false, false},
		{"minimum", 400, 200, false, false},
		{"chapters", 400, 200, false, false},
		{"fullscreen", 1920, 1080, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			s := p.list[0]
			if tc.name == "chapters" {
				p.authorID = "author"
				s.v.Chapters = []dy.Chapter{{Title: "第一章"}, {At: 30 * time.Second, Title: "第二章"}}
			}
			s.v.Duration = time.Minute
			s.v.Created = time.Now().Add(-time.Minute)
			s.v.Desc = "城市夜景 #旅行 @朋友"
			a := withRoots(&app{pages: []*page{p}})
			if tc.comments {
				a.sheet = &sheet{done: true}
			}
			if tc.full {
				a.setFullScreen(true)
			}
			tt := newTesterSized(a, tc.width, tc.height)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok || r.H <= 0 || r.W <= 0 {
					t.Fatalf("missing %q", label)
				}
				return r
			}
			check := func(bar string, maxGap float32) {
				t.Helper()
				progress, author, date := find(bar), find("@作者"), find("· 1分钟前")
				tag, mention := find("#旅行"), find("@朋友")
				if author.Y < a.pictureBounds.Y || author.X+author.W > date.X || max(author.Y+author.H, date.Y+date.H) > tag.Y || tag.X+tag.W > mention.X {
					t.Fatalf("caption collision: author %+v date %+v tag %+v mention %+v", author, date, tag, mention)
				}
				gap := progress.Y - max(tag.Y+tag.H, mention.Y+mention.H)
				if gap < 0 || gap > maxGap {
					t.Errorf("gap to %s = %.1f, want 0..%.1f", bar, gap, maxGap)
				}
			}
			tt.Frame()
			tt.Advance(time.Second)
			tt.Frame()
			tt.Frame()
			check("进度", 3)
			shot(t, tt, "caption-"+tc.name+".png")
			tt.Advance(controlsHideAfter + time.Second)
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if _, ok := tt.Find("@作者"); ok || tt.HasText("@作者  城市夜景 #旅行 @朋友") {
				t.Fatal("default idle should hide caption")
			}
			a.keepIdleCaption = true
			tt.Frame()
			if _, ok := tt.Find("@作者"); ok || !tt.HasText("@作者  城市夜景 #旅行 @朋友") {
				t.Fatal("enabled idle should show only the brief caption")
			}
			a.keepIdleCaption = false
			shot(t, tt, "idle-"+tc.name+".png")
			if tc.name == "chapters" {
				s.v.Mix.ID, s.v.Mix.Name = "mix", "城市夜景"
			}
			s.v.Desc += strings.Repeat("\n沿途记录城市街景和夜色", 32)
			tt.Move(a.pictureBounds.X+120, a.pictureBounds.Y+60)
			tt.Advance(time.Second)
			tt.Frame()
			tt.Frame()
			if author := find("@作者"); author.H < 15 {
				t.Errorf("clipped author above collapsed caption: %+v", author)
			}
			if err := tt.Click("展开"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			tt.Frame()
			shot(t, tt, "expanded-"+tc.name+".png")
			author, collapse, bar := find("@作者"), find("收起"), find("进度")
			mention := find("@朋友")
			if tc.name == "chapters" {
				date, mix := find("· 1分钟前"), find("合集：城市夜景")
				if mix.Y < mention.Y+mention.H && (mix.X < date.X+date.W || mix.Y+mix.H > mention.Y) || mix.Y+mix.H > bar.Y {
					t.Errorf("collection overlaps caption: %+v", mix)
				}
			}
			if author.Y < a.pictureBounds.Y || author.H < 15 || author.Y+author.H > find("#旅行").Y ||
				max(collapse.Y+collapse.H, mention.Y+mention.H) > bar.Y || s.descScroll.MaxY <= 0 {
				t.Fatalf("expanded caption does not fit: author %+v collapse %+v progress %+v", author, collapse, bar)
			}
		})
	}
}

func TestNarrowControlsMoreMenu(t *testing.T) {
	for _, width := range []int{400, 640, 960} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			p := stub("推荐", 1)
			p.list[0].v.Duration = 22 * time.Minute
			p.list[0].v.Chapters = []dy.Chapter{{Title: "开头"}, {Title: "下一段", At: time.Minute}}
			p.list[0].v.Qualities = []dy.Quality{{Name: "1080P"}, {Name: "720P"}}
			a := withRoots(&app{pages: []*page{p}, theater: true})
			tt := newTesterSized(a, width, 900)
			settle := func() {
				for range 3 {
					tt.Frame()
					tt.Advance(300 * time.Millisecond)
				}
			}
			settle()
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %q", label)
				}
				return r
			}
			mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
			pause, full := find("暂停"), find("全屏")
			if d := mid(pause) - mid(full); d < -1 || d > 1 {
				t.Errorf("playback split across lines: 暂停 %+v 全屏 %+v", pause, full)
			}
			if err := tt.Click("更多播放选项"); err != nil {
				t.Fatal(err)
			}
			settle()
			find("弹幕内容")
			find("清屏")
			if err := tt.Click("连播"); err != nil || !a.autoNext {
				t.Fatalf("toggle: %v", err)
			}
			settle()
			if err := tt.Click("连播"); err != nil || a.autoNext {
				t.Fatalf("toggle back: %v", err)
			}
			tt.ClickAt(40, 100)
			settle()
			if _, ok := tt.Find("连播"); ok {
				t.Fatal("outside click left menu open")
			}
			tt.SetSize(1800, 900)
			settle()
			if pause, chip, full := find("暂停"), find("弹幕"), find("全屏"); mid(chip) != mid(pause) || mid(full) != mid(pause) {
				t.Errorf("widened controls stay wrapped: 暂停 %+v 弹幕 %+v 全屏 %+v", pause, chip, full)
			}
		})
	}
}
