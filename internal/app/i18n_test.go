package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/plugin"

	"github.com/egoist/mygo/ui"
)

// han lists what of texts still has Chinese, but for skip.
func han(texts []string, skip ...string) []string {
	var out []string
	for _, s := range texts {
		if hasHan(s) && !contains(skip, s) {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// chooseLang picks name in 设置 → 外观与窗口's Language segmented control.
func chooseLang(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(tl("外观与窗口")); err != nil {
		t.Fatalf("外观与窗口: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click(name); err != nil {
		t.Fatalf("%s: %v; %q", name, err, tt.Texts())
	}
	tt.Frame()
}

// #228: Language in 外观与窗口 turns the whole window English at once, every
// settings page with it, is kept in settings.json for the next launch, and
// turns it back to Chinese the same way.
func TestEnglishLanguageSetting(t *testing.T) {
	defer setUILang("")
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	chooseLang(t, tt, "English")
	if !tt.HasText("Settings") || !tt.HasText("Appearance") || tt.HasText("外观与窗口") {
		t.Fatalf("English did not take at once: %q", tt.Texts())
	}
	keep := []string{"Language · 界面语言", "Language / 界面语言", "简体中文", "@作者", "作"} // the picker, and the video behind
	for _, name := range settingsPageNames {
		if err := tt.Click(tl(name)); err != nil {
			t.Fatalf("page %s: %v; %q", tl(name), err, tt.Texts())
		}
		tt.Frame()
		body, _ := tt.Find(tl(name))
		var left []string
		for range 8 { // the whole page, scrolled through
			for _, s := range han(tt.Texts(), keep...) {
				if !contains(left, s) {
					left = append(left, s)
				}
			}
			tt.Scroll(body.X+300, body.Y+200, 0, 300)
			tt.Frame()
		}
		if len(left) > 0 {
			t.Errorf("settings → %s still shows Chinese: %q", tl(name), left)
		}
		if name == "各模式专属" {
			for i := range modeGroupCount {
				lbl := tl(settingsModeGroupLabels[i])
				if err := tt.Click(lbl); err != nil {
					t.Fatalf("mode group %s: %v; %q", lbl, err, tt.Texts())
				}
				tt.Frame()
				if left := han(tt.Texts(), keep...); len(left) > 0 {
					t.Errorf("settings → %s → %s still shows Chinese: %q", tl(name), lbl, left)
				}
			}
		}
	}

	flushTestSettings(t, a)
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), `"lang": "en"`) {
		t.Fatalf("English not saved: %s %v", b, err)
	}
	setUILang("")
	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if uiLang() != langEnglish {
		t.Fatal("the next launch did not read English back")
	}
	tt2 := newTester(next)
	tt2.Frame()
	if err := tt2.Click("Settings"); err != nil {
		t.Fatalf("the next launch's dock not English: %v; %q", err, tt2.Texts())
	}
	tt2.Frame()

	chooseLang(t, tt2, "简体中文")
	if !tt2.HasText("外观与窗口") || tt2.HasText("Appearance") {
		t.Fatalf("Chinese did not come back: %q", tt2.Texts())
	}
	flushTestSettings(t, next)
	if b, _ := os.ReadFile(file); strings.Contains(string(b), `"lang"`) {
		t.Fatalf("Chinese still saved as another language: %s", b)
	}
}

// In English the choices still do what they do in Chinese, and save the
// same values: 互动面板位置 and 切走窗口时.
func TestEnglishKeepsChoicesWorking(t *testing.T) {
	setUILang(langEnglish)
	defer setUILang("")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, settingsOpen: true, settingsWasOpen: true, settingsPage: settingsWatch})
	tt := newTester(a)
	tt.Frame()
	tvClickScrolled(t, a, tt, tl("下方"))
	tt.Frame()
	if !a.commentsBelow {
		t.Fatalf("评论区下方 %v", a.commentsBelow)
	}
	if err := tt.Click(tl("外观与窗口")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, tl("自动暂停"))
	tt.Frame()
	if a.blurAction != blurPause || a.current().BlurAction != blurPause {
		t.Fatalf("自动暂停 saved as %q", a.blurAction)
	}
}

// 关注's 排序 in English sorts the newest first, as 最新发布 does (#227).
func TestEnglishFollowOrder(t *testing.T) {
	setUILang(langEnglish)
	defer setUILang("")
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	vs := []dy.Video{{ID: "v1", Created: day}, {ID: "v3", Created: day.AddDate(0, 0, 2)}, {ID: "v2", Created: day.AddDate(0, 0, 1)}}
	for i := range vs {
		vs[i].Author = "x"
	}
	feed := func() dy.Pager[dy.Video] {
		done := false
		return func() ([]dy.Video, error) {
			if done {
				return nil, nil
			}
			done = true
			return vs, nil
		}
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.follow = a.followPage(feed)
	a.pages = []*page{a.follow}
	tt := newTester(a)
	loaded := func() string {
		t.Helper()
		for !a.follow.done {
			tt.Frame()
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(2 * time.Second):
				t.Fatal("关注 did not load")
			}
		}
		var ids []string
		for _, s := range a.follow.list {
			ids = append(ids, s.v.ID)
		}
		return fmt.Sprint(ids)
	}
	loaded()
	for _, label := range []string{tl("关注排序"), tl("最新发布")} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	if got := loaded(); !a.followLatest || got != "[v3 v2 v1]" {
		t.Fatalf("Latest in English: followLatest %v, %s", a.followLatest, got)
	}
}

// A string made of a template and its values comes out in English with
// each value translated, and what enText does not know stays as it is.
func TestTlTemplates(t *testing.T) {
	setUILang(langEnglish)
	defer setUILang("")
	for zh, want := range map[string]string{
		"已关注 阿三":          "Followed 阿三",
		"点赞没成功：timeout":   "Like failed: timeout",
		"取消点赞没成功：timeout": "Unlike failed: timeout",
		"赞评论没成功：x":        "Couldn't like the comment: x",
		"取消赞评论没成功：x":      "Couldn't unlike the comment: x",
		"一条视频的标题":         "一条视频的标题",
	} {
		if got := tl(zh); got != want {
			t.Errorf("tl(%q) = %q, want %q", zh, got, want)
		}
	}
	if got := tl(fmt.Sprintf("共 %d 集", 12)); got != "12 episodes" {
		t.Errorf("共 12 集 = %q", got)
	}
	if got := tl("SVP 插帧（mpv）"); got != "SVP frame interpolation (mpv)" {
		t.Errorf("SVP 插帧（mpv） = %q", got)
	}
	if got := tl("Anime4K（mpv）"); got != "Anime4K (mpv)" {
		t.Errorf("Anime4K（mpv） = %q", got)
	}
	if count(12345) != "12.3K" || biliCount(250_000_000) != "250M" {
		t.Errorf("counts: %s %s", count(12345), biliCount(250_000_000))
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.Local)
	if got := ago(now.Add(-3*time.Hour), now); got != "3 h ago" {
		t.Errorf("ago = %q", got)
	}
}

// In English each mode's window, its dock, tabs, bars and empty pages,
// shows no Chinese of its own: what is left is the fixtures' titles and
// names.
func TestEnglishModes(t *testing.T) {
	setUILang(langEnglish)
	defer setUILang("")
	fixtures := []string{"@作者", "作", "作者"}
	look := func(t *testing.T, a *app, tt *ui.Tester, frames int) {
		t.Helper()
		var left []string
		for range frames {
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(10 * time.Millisecond):
			}
			tt.Frame()
			for _, s := range han(tt.Texts(), fixtures...) {
				if !contains(left, s) {
					left = append(left, s)
				}
			}
		}
		if len(left) > 0 {
			t.Errorf("%s shows Chinese: %q", a.mode, left)
		}
	}
	t.Run("douyin", func(t *testing.T) {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
		tt := newTester(a)
		look(t, a, tt, 3)
		if err := tt.Click(tl("切换模式")); err != nil { // the brand menu: every mode
			t.Fatalf("%v; %q", err, tt.Texts())
		}
		look(t, a, tt, 2)
	})
	t.Run("bili", func(t *testing.T) {
		a, tt, _ := newBiliTestApp(t, &stubBiliService{})
		a.switchMode(modeBili)
		look(t, a, tt, 20)
	})
	t.Run("hongguo", func(t *testing.T) {
		a, tt := newHGTestApp(t, &stubHGService{})
		a.switchMode(modeHongguo)
		look(t, a, tt, 20)
	})
	t.Run("mytv", func(t *testing.T) {
		a, tt, _ := newTVTestApp(t, newFakeTVService())
		a.switchMode(modeTVBox)
		look(t, a, tt, 20)
	})
	t.Run("renren", func(t *testing.T) {
		a, tt, _ := newRRTestApp(t, &stubRRService{}, nil)
		a.switchMode(modeRenren)
		look(t, a, tt, 20)
	})
	t.Run("fanqie", func(t *testing.T) {
		a, tt := newFQTestApp(t, nil)
		a.switchMode(modeFanqie)
		look(t, a, tt, 5)
		a.fqSelectRoot(fqRootRecent)
		look(t, a, tt, 3)
	})
	t.Run("mylive", func(t *testing.T) {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
		tt := newTester(a)
		a.switchMode(modeLive)
		look(t, a, tt, 4)
	})
	t.Run("myximalaya", func(t *testing.T) {
		a, tt, _, _ := newXMTestApp(t, &fakeXMService{})
		a.switchMode(modeXimalaya)
		look(t, a, tt, 4)
		for _, r := range []xmRootKind{xmRootCategory, xmRootRank, xmRootSub} {
			a.xmSelectRoot(r)
			look(t, a, tt, 3)
		}
	})
	t.Run("mydongpian", func(t *testing.T) {
		a := withRoots(&app{
			pages:  []*page{stub("推荐", 1)},
			posted: make(chan func(), 64),
		})
		dm, _ := a.ensurePluginRegistry().Manifest("dongpian")
		registerEmptyPlugin(a, dm)
		tt := newTester(a)
		a.switchMode(pluginMode("dongpian"))
		look(t, a, tt, 4)
		for _, r := range []pluginRootKind{pluginRootCatalog, pluginRootShortDrama, pluginRootCalendar, pluginRootAISearch} {
			a.pluginSelectRoot(r)
			look(t, a, tt, 3)
		}
	})
	t.Run("novavod", func(t *testing.T) {
		a := withRoots(&app{
			pages:  []*page{stub("推荐", 1)},
			posted: make(chan func(), 64),
		})
		dm, _ := a.ensurePluginRegistry().Manifest("dongpian")
		registerEmptyPlugin(a, dm)
		registerEmptyPlugin(a, plugin.Manifest{
			ID:           "novavod",
			Name:         "MyNova",
			Label:        "新影视",
			Group:        plugin.GroupVODDrama,
			AccentColor:  "#14B8A6",
			Capabilities: []string{plugin.CapHome, plugin.CapCatalog, plugin.CapDetail, plugin.CapSearch},
		})
		tt := newTester(a)
		a.switchMode(pluginMode("novavod"))
		look(t, a, tt, 4)
		a.pluginSelectRoot(pluginRootCatalog)
		look(t, a, tt, 3)
	})
	t.Run("hub", func(t *testing.T) {
		a := newHubApp(t) // loads settings, Chinese in them
		setUILang(langEnglish)
		tt := newTester(a)
		tt.Frame()
		if err := tt.Click(tl("历史")); err != nil {
			t.Fatalf("%v; %q", err, tt.Texts())
		}
		drainPost(t, a)
		look(t, a, tt, 3)
	})
}

func TestMergeEnTextPanicsOnDuplicate(t *testing.T) {
	got := mergeEnText(map[string]string{"甲": "A"}, map[string]string{"乙": "B"})
	if got["甲"] != "A" || got["乙"] != "B" || len(got) != 2 {
		t.Fatalf("mergeEnText = %v, want {甲:A, 乙:B}", got)
	}
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("mergeEnText did not panic on duplicate key across domain tables")
		}
	}()
	mergeEnText(map[string]string{"重": "First"}, map[string]string{"重": "Second"})
}
