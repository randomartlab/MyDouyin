package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// dyFilterSettingsTester opens 设置 on 推荐流过滤与屏蔽, unfolded, over a
// 推荐 of feed whose settings live in file.
func dyFilterSettingsTester(t *testing.T, feed *page, file string) (*app, *ui.Tester) {
	t.Helper()
	a := withRoots(&app{pages: []*page{feed}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	a.settingsQuery = "推荐流过滤与屏蔽"
	tt.Frame()
	if err := tt.Click("推荐流过滤与屏蔽"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	return a, tt
}

// typeNumber types text into the field named label and takes it with Enter.
func typeNumber(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	clickScrolled(t, tt, label)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Type(text)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
}

// clearToasts lets the toasts showing run out.
func clearToasts(tt *ui.Tester) {
	tt.Advance(10 * time.Second)
	tt.Frame()
}

const lengthsCrossed = "最短时长不能长于最长时长"

func fieldValue(t *testing.T, tt *ui.Tester, label string) string {
	t.Helper()
	info, ok := tt.Access(label)
	if !ok {
		t.Fatalf("no field %q: %q", label, tt.Texts())
	}
	return info.Value
}

// A minimum of likes typed in 设置 (500, between the presets) leaves out of
// 推荐 what has fewer at once; a preset picked after it shows in the field,
// and 0 lifts the bound.
func TestDyFilterCustomLikes1006(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	feed := stub("推荐", 3)
	feed.list[0].v = dyRuleVideo("many", func(v *dy.Video) { v.Likes = 800 })
	feed.list[1].v = dyRuleVideo("few", func(v *dy.Video) { v.Likes = 499 })
	feed.list[2].v = dyRuleVideo("just", func(v *dy.Video) { v.Likes = 500 })
	a, tt := dyFilterSettingsTester(t, feed, file)

	typeNumber(t, tt, "自定义点赞数下限", "500")
	if a.dyf.rules.MinLikes != 500 {
		t.Fatalf("MinLikes %d, want 500", a.dyf.rules.MinLikes)
	}
	if len(feed.list) != 2 || feed.list[0].v.ID != "many" || feed.list[1].v.ID != "just" {
		t.Fatalf("推荐 after 500: %d items", len(feed.list))
	}

	clickScrolled(t, tt, "1000")
	tt.Frame()
	if a.dyf.rules.MinLikes != 1000 || fieldValue(t, tt, "自定义点赞数下限") != "1000" {
		t.Fatalf("preset 1000: MinLikes %d, field %q", a.dyf.rules.MinLikes, fieldValue(t, tt, "自定义点赞数下限"))
	}

	typeNumber(t, tt, "自定义点赞数下限", "abc")
	if a.dyf.rules.MinLikes != 1000 || fieldValue(t, tt, "自定义点赞数下限") != "1000" {
		t.Fatalf("text that is no number: MinLikes %d, field %q", a.dyf.rules.MinLikes, fieldValue(t, tt, "自定义点赞数下限"))
	}
	typeNumber(t, tt, "自定义点赞数下限", "0")
	if a.dyf.rules.MinLikes != 0 || fieldValue(t, tt, "自定义点赞数下限") != "" {
		t.Fatalf("0: MinLikes %d, field %q", a.dyf.rules.MinLikes, fieldValue(t, tt, "自定义点赞数下限"))
	}
}

// Lengths typed in seconds (15 s to 120 s) bound 推荐 at both ends; a
// shortest length past the longest is refused with a toast, either way it is
// typed, so that no video is left that could pass.
func TestDyFilterCustomLengths1006(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	feed := stub("推荐", 4)
	for i, d := range []time.Duration{10, 15, 120, 121} {
		feed.list[i].v = dyRuleVideo(fmt.Sprintf("%ds", d), func(v *dy.Video) { v.Duration = d * time.Second })
	}
	a, tt := dyFilterSettingsTester(t, feed, file)

	typeNumber(t, tt, "自定义最短时长（秒）", "15")
	typeNumber(t, tt, "自定义最长时长（秒）", "120")
	if r := a.dyf.rules; r.MinSeconds != 15 || r.MaxSeconds != 120 {
		t.Fatalf("lengths %d–%d, want 15–120", r.MinSeconds, r.MaxSeconds)
	}
	if len(feed.list) != 2 || feed.list[0].v.ID != "15s" || feed.list[1].v.ID != "120s" {
		t.Fatalf("推荐 after 15–120 s: %d items", len(feed.list))
	}

	clearToasts(tt)
	typeNumber(t, tt, "自定义最短时长（秒）", "300")
	if r := a.dyf.rules; r.MinSeconds != 15 || !tt.HasText(lengthsCrossed) {
		t.Fatalf("min 300 over max 120: min %d, %q", r.MinSeconds, tt.Texts())
	}
	if got := fieldValue(t, tt, "自定义最短时长（秒）"); got != "15" {
		t.Fatalf("refused min shows %q, want 15", got)
	}
	clearToasts(tt)
	typeNumber(t, tt, "自定义最长时长（秒）", "10")
	if r := a.dyf.rules; r.MaxSeconds != 120 || !tt.HasText(lengthsCrossed) {
		t.Fatalf("max 10 under min 15: max %d, %q", r.MaxSeconds, tt.Texts())
	}
	// A preset within the other bound is taken, and the field follows it.
	clearToasts(tt)
	clickScrolled(t, tt, "1 分钟")
	tt.Frame()
	if r := a.dyf.rules; r.MaxSeconds != 60 || tt.HasText(lengthsCrossed) || fieldValue(t, tt, "自定义最长时长（秒）") != "60" {
		t.Fatalf("preset 1 分钟 over min 15: max %d, %q", r.MaxSeconds, tt.Texts())
	}
	typeNumber(t, tt, "自定义最短时长（秒）", "90")
	if r := a.dyf.rules; r.MinSeconds != 15 || !tt.HasText(lengthsCrossed) {
		t.Fatalf("min 90 over max 60: min %d, %q", r.MinSeconds, tt.Texts())
	}
}

// 连续过滤暂停上限 takes 10 and 100 as typed, the nearest bound for a number
// past them, and goes back to 30 left empty.
func TestDyFilterSkipCapInput1006(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := dyFilterSettingsTester(t, stub("推荐", 1), file)
	if got := fieldValue(t, tt, "连续过滤暂停上限条数"); got != "30" {
		t.Fatalf("default shows %q, want 30", got)
	}
	for _, c := range []struct {
		typed string
		want  int
		toast bool
	}{{"10", 10, false}, {"100", 100, false}, {"5", 10, true}, {"500", 100, true}, {"", 30, false}} {
		clearToasts(tt)
		typeNumber(t, tt, "连续过滤暂停上限条数", c.typed)
		if got := a.dyf.rules.skipCap(); got != c.want {
			t.Fatalf("typed %q: cap %d, want %d", c.typed, got, c.want)
		}
		if got := fieldValue(t, tt, "连续过滤暂停上限条数"); got != fmt.Sprint(c.want) {
			t.Fatalf("typed %q: field %q", c.typed, got)
		}
		if shown := tt.HasText(fmt.Sprintf("连续过滤暂停上限为 10–100 条，已设为 %d 条", c.want)); shown != c.toast {
			t.Fatalf("typed %q: toast shown %v: %q", c.typed, shown, tt.Texts())
		}
	}
}

// 推荐 pauses after as many filtered videos in a row as 连续过滤暂停上限 says:
// 10 within the first batch, and 100 only after the batches it takes,
// past the 4 empty batches that pause a feed of what it showed before.
func TestDyFilterSkipCapPauses1006(t *testing.T) {
	t.Parallel()
	const batch = 12
	for _, c := range []struct{ cap, batches int32 }{{10, 1}, {100, 9}} {
		var fetches atomic.Int32
		feed := &page{title: "推荐", next: func() ([]dy.Video, error) {
			n := fetches.Add(1)
			vs := make([]dy.Video, batch)
			for i := range vs {
				vs[i] = dyRuleVideo(fmt.Sprintf("v-%d-%d", n, i), func(v *dy.Video) { v.Desc = "全是 #屏蔽词" })
			}
			return vs, nil
		}}
		a := withRoots(&app{pages: []*page{feed}, posted: make(chan func(), 16)})
		a.dyf.rules = dyFilter{Keywords: []string{"#屏蔽词"}, SkipCap: int(c.cap)}
		a.more(feed)
		waitPosted(t, a, func() bool { return feed.msg != "" && !feed.fetching })
		if got := fetches.Load(); got != c.batches {
			t.Fatalf("cap %d: fetched %d batches, want %d", c.cap, got, c.batches)
		}
		if feed.msg != "连续过滤条数过多，已暂停自动跳过，请检查推荐流过滤规则" {
			t.Fatalf("cap %d: msg %q", c.cap, feed.msg)
		}
	}
}

// The numbers are kept in settings.json's douyinFilter and read back;
// 全部清空 puts every one back to its default, the pause to 30, and keeps
// the ad filter.
func TestDyFilterNumbersPersistAndClear1006(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a, tt := dyFilterSettingsTester(t, stub("推荐", 1), file)
	a.dyf.rules.Commerce = true
	typeNumber(t, tt, "自定义点赞数下限", "3000")
	typeNumber(t, tt, "自定义最短时长（秒）", "15")
	typeNumber(t, tt, "自定义最长时长（秒）", "300")
	typeNumber(t, tt, "连续过滤暂停上限条数", "50")
	flushTestSettings(t, a)

	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		DouyinFilter dyFilter `json:"douyinFilter"`
	}
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	want := dyFilter{Commerce: true, MinLikes: 3000, MinSeconds: 15, MaxSeconds: 300, SkipCap: 50}
	if !saved.DouyinFilter.equal(want) {
		t.Fatalf("settings.json douyinFilter %+v, want %+v", saved.DouyinFilter, want)
	}
	again := &app{}
	again.loadSettings(file)
	if !again.dyf.rules.equal(want) {
		t.Fatalf("read back %+v", again.dyf.rules)
	}

	clickScrolled(t, tt, "全部清空")
	tt.Frame()
	if r := a.dyf.rules; !r.equal(dyFilter{Commerce: true}) || r.skipCap() != 30 {
		t.Fatalf("after 全部清空: %+v, cap %d", r, r.skipCap())
	}
	if got := fieldValue(t, tt, "连续过滤暂停上限条数"); got != "30" {
		t.Fatalf("cap field after 全部清空: %q", got)
	}
}

// A settings.json edited by hand reads as rules that can let a video
// through: the shortest length past the longest drops the longest, and a
// pause past its bounds takes the nearest.
func TestDyFilterLoadNormalizes1006(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"douyinFilter":{"minSeconds":200,"maxSeconds":60,"skipCap":3,"minLikes":-5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &app{}
	a.loadSettings(file)
	if want := (dyFilter{MinSeconds: 200, SkipCap: 10}); !a.dyf.rules.equal(want) {
		t.Fatalf("loaded %+v, want %+v", a.dyf.rules, want)
	}
	if got := a.dyf.rules.reject(dyRuleVideo("long", func(v *dy.Video) { v.Duration = 300 * time.Second })); got != "" {
		t.Fatalf("a video past both lengths still left out: %q", got)
	}
}
