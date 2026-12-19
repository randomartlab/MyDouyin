package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/dy"
	"douyin/internal/tiktok"
)

func TestFormatSubs(t *testing.T) {
	t.Parallel()
	cues := []subCue{
		{Start: 1200 * time.Millisecond, End: 3 * time.Second, Text: "Hello", Trans: "你好"},
		{Start: 9 * time.Second, End: 10 * time.Second, Text: "  "},
		{Start: time.Hour + 2*time.Minute + 3*time.Second + 5*time.Millisecond, End: time.Hour + 2*time.Minute + 5*time.Second, Text: "Bye"},
	}
	for _, tc := range []struct {
		ext    string
		lang   subLang
		stamps bool
		want   string
	}{
		{"srt", subLangOrig, false, "1\n00:00:01,200 --> 00:00:03,000\nHello\n\n2\n01:02:03,005 --> 01:02:05,000\nBye\n\n"},
		{"vtt", subLangBoth, false, "WEBVTT\n\n00:00:01.200 --> 00:00:03.000\nHello\n你好\n\n01:02:03.005 --> 01:02:05.000\nBye\n\n"},
		{"txt", subLangTrans, false, "你好\nBye\n"},
		{"txt", subLangOrig, true, "[00:01] Hello\n[1:02:03] Bye\n"},
	} {
		if got := string(formatSubs(cues, tc.ext, tc.lang, tc.stamps)); got != tc.want {
			t.Errorf("%s lang=%d stamps=%v:\n%q\nwant\n%q", tc.ext, tc.lang, tc.stamps, got, tc.want)
		}
	}
	if formatSubs([]subCue{{Text: " "}}, "srt", subLangOrig, false) != nil {
		t.Error("cues without text should export nothing")
	}
}

// 下载字幕 writes into the download folder only, under a safe name, and
// never over a file already there.
func TestWriteNewFileStaysAndNeverOverwrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first, err := writeNewFile(dir, "../evil/a:b", "srt", []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeNewFile(dir, "../evil/a:b", "srt", []byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(first) != dir || filepath.Dir(second) != dir || first == second || !strings.HasSuffix(second, " (2).srt") {
		t.Fatalf("paths %q, %q: want two files directly in %q", first, second, dir)
	}
	if raw, _ := os.ReadFile(first); string(raw) != "one" {
		t.Fatalf("first file overwritten: %q", raw)
	}
}

func TestAISubsDone(t *testing.T) {
	t.Parallel()
	dur := 5 * time.Minute
	even := []subCue{{Start: 10 * time.Second, End: 80 * time.Second}, {Start: 150 * time.Second, End: 240 * time.Second}, {Start: 260 * time.Second, End: 290 * time.Second}}
	skipped := []subCue{{Start: 10 * time.Second, End: 20 * time.Second}, {Start: 250 * time.Second, End: 290 * time.Second}}
	for _, tc := range []struct {
		name string
		cues []subCue
		at   time.Duration
		want bool
	}{
		{"played through", even, dur, true},
		{"not at the end", even, 2 * time.Minute, false},
		{"seeked past a stretch", skipped, dur, false},
		{"nothing heard", nil, dur, false},
	} {
		if got := aiSubsDone(tc.cues, tc.at, dur); got != tc.want {
			t.Errorf("%s: done=%v, want %v", tc.name, got, tc.want)
		}
	}
}

// With 启用侧栏字幕列表 on, 字幕 lists the video's lines beside it, marks the
// playing one, seeks to a line clicked, and finds lines by a word.
func TestSubtitlePanelSeeksAndFinds(t *testing.T) {
	a, tt, s := newPlayingShortVideo(t)
	if a.tabShows(sheetTabSubtitles, s.v) {
		t.Fatal("字幕 shows with 启用侧栏字幕列表 off")
	}
	a.subPanel.sidebar = true
	s.subRawCues = []tiktok.SubtitleCue{
		{Start: 0, End: 2 * time.Second, Text: "first line"},
		{Start: 20 * time.Second, End: 22 * time.Second, Text: "second line"},
		{Start: 40 * time.Second, End: 42 * time.Second, Text: "third words"},
	}
	a.toggleVideoSheet(s, sheetTabSubtitles)
	tt.Advance(time.Second) // the panel slides in
	for _, want := range []string{"字幕", "00:20", "second line", "自动跟随", "SRT", "复制全文"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("second line"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !s.seeking || s.seekTarget != 20*time.Second {
		t.Fatalf("clicked line seeking=%v to %v, want 20s", s.seeking, s.seekTarget)
	}
	if err := tt.Click("搜索字幕"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("third words")
	tt.Frame()
	if a.paused {
		t.Fatal("typing space in 搜索字幕 paused playback")
	}
	if !tt.HasText("1 条匹配") || !tt.HasText("third words") || tt.HasText("first line") {
		t.Fatalf("search: texts=%q", tt.Texts())
	}
	a.subPanel.sidebar = false
	tt.Frame()
	if a.sheet.tab == sheetTabSubtitles {
		t.Fatal("turning off 启用侧栏字幕列表 kept 字幕 tab active")
	}
}

// AI 字幕自动缓存 keeps finished AI subtitles as .srt and plays them back next
// time without transcribing again.
func TestAISubCacheReloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("LocalAppData", home)
	if aiSubCachePath("local:/tmp/第一集.mp4") == aiSubCachePath("local:/tmp/第二集.mp4") {
		t.Fatal("distinct non-ASCII cache keys collided")
	}
	src := aisub.StreamSource{Key: "yt:abc", Duration: 30 * time.Second}
	play := func(cache bool, at time.Duration, eng *fakeAISubEngine) *ui.Tester {
		a := &app{}
		a.aiSub.cfg = aisub.Config{BaseURL: "http://localhost:8080/v1", Model: "whisper-1"}
		a.aiSub.engine, a.aiSub.manualOn, a.subPanel.aiCache = eng, true, cache
		t.Cleanup(a.closeAISubSession)
		tt := ui.NewTester(func(c *ui.Context) {
			a.syncAndDrawAISubtitle(c, "cache", src, at, false, false, 0, 720)
		}, 960, 720)
		tt.Frame()
		return tt
	}
	heard := aisub.Cue{Start: 25 * time.Second, End: 28 * time.Second, Text: "Recognized words", Translated: "识别的话"}
	play(true, 29*time.Second, &fakeAISubEngine{status: aisub.Status{Kind: aisub.StatusRunning}, cue: heard, hasCue: true})
	deadline := time.Now().Add(5 * time.Second)
	for len(loadAISubCache(src.Key)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := loadAISubCache(src.Key); len(got) != 1 || got[0] != heard {
		t.Fatalf("cached %+v, want %+v", got, heard)
	}

	again := &fakeAISubEngine{}
	if tt := play(true, 26*time.Second, again); len(again.starts) != 0 || !tt.HasText("识别的话") {
		t.Fatalf("replay started %d transcriptions; texts=%q", len(again.starts), tt.Texts())
	}
	off := &fakeAISubEngine{}
	if play(false, 26*time.Second, off); len(off.starts) != 1 {
		t.Fatalf("with the cache off, transcriptions started %d, want 1", len(off.starts))
	}
}

// The three switches start off, and are kept.
func TestSubtitleSwitchesPersist(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.subPanel.sidebar || a.subPanel.dlSubs || a.subPanel.aiCache || a.downloadSidecarOpts().SaveSubs {
		t.Fatalf("defaults on: %+v", a.subPanel)
	}
	if a.tabShows(sheetTabSubtitles, dy.Video{ID: "v"}) {
		t.Fatal("字幕 tab shows by default")
	}
	a.subPanel.sidebar, a.subPanel.dlSubs, a.subPanel.aiCache = true, true, true
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	b.loadSettings(file)
	if !b.subPanel.sidebar || !b.subPanel.dlSubs || !b.subPanel.aiCache || !b.downloadSidecarOpts().SaveSubs {
		t.Fatalf("not kept: %+v", b.subPanel)
	}
}
