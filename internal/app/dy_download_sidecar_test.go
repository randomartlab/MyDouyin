package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/hg"
)

func TestFormatDanmakuASSTimestampsColorsEscapingAndOrientation(t *testing.T) {
	// Timestamp formatting including centisecond rounding and >= 1 hour.
	tsCases := []struct {
		in   time.Duration
		want string
	}{
		{-500 * time.Millisecond, "0:00:00.00"},
		{0, "0:00:00.00"},
		{1550 * time.Millisecond, "0:00:01.55"},
		{1996 * time.Millisecond, "0:00:02.00"},
		{time.Hour + 2*time.Minute + 3*time.Second + 40*time.Millisecond, "1:02:03.04"},
	}
	for _, tc := range tsCases {
		if got := formatASSTimestamp(tc.in); got != tc.want {
			t.Errorf("formatASSTimestamp(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// RGB -> ASS BGR conversion; white omits color override.
	colorCases := []struct {
		rgb  uint32
		want string
	}{
		{0, ""},
		{0xFFFFFF, ""},
		{0xFF6699, "&H9966FF&"},
		{0xFF0000, "&H0000FF&"},
		{0x00FF00, "&H00FF00&"},
		{0x0000FF, "&HFF0000&"},
	}
	for _, tc := range colorCases {
		if got := formatASSColor(tc.rgb); got != tc.want {
			t.Errorf("formatASSColor(0x%06X) = %q, want %q", tc.rgb, got, tc.want)
		}
	}

	entries := []danmakuXMLEntry{
		{At: 2 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "白色弹幕"},
		{At: 3 * time.Second, Mode: 1, Color: 0xFF6699, Text: "彩色{tag}\\N第一行\r\n第二行\x00\x07"},
		{At: 4 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "   \x01\t  "}, // empty after sanitize
	}

	// Landscape default: 1920x1080.
	land := string(formatDanmakuASS(entries))
	for _, want := range []string{
		"[Script Info]",
		"ScriptType: v4.00+",
		"PlayResX: 1920",
		"PlayResY: 1080",
		"[V4+ Styles]",
		"&H33FFFFFF",
		"[Events]",
		"Dialogue: 0,0:00:02.00,0:00:11.00,Default,,0,0,0,,{\\move(1920,",
		"}白色弹幕\n",
		"\\c&H9966FF&}彩色｛tag｝＼N第一行\\N第二行\n",
	} {
		if !strings.Contains(land, want) {
			t.Fatalf("landscape ASS missing %q:\n%s", want, land)
		}
	}
	// White entry must stay compact (no \c override).
	for _, line := range strings.Split(land, "\n") {
		if strings.HasSuffix(line, "}白色弹幕") && strings.Contains(line, `\c&H`) {
			t.Fatalf("white danmaku should not emit \\c override: %s", line)
		}
	}
	// Sanitized-empty entry must be dropped (only 2 Dialogue lines).
	if got := strings.Count(land, "\nDialogue:"); got != 2 {
		t.Fatalf("expected 2 Dialogue lines, got %d:\n%s", got, land)
	}

	// Vertical mode: 1080x1920.
	vert := string(formatDanmakuASS(entries, danmakuASSOpts{Vertical: true}))
	if !strings.Contains(vert, "PlayResX: 1080\nPlayResY: 1920\n") {
		t.Fatalf("vertical ASS missing 1080x1920 resolution:\n%s", vert)
	}
	if !strings.Contains(vert, "{\\move(1080,") {
		t.Fatalf("vertical ASS should start scrolling from x=1080:\n%s", vert)
	}
}

func TestFormatDanmakuASSCollisionFreeLanes(t *testing.T) {
	moveRE := regexp.MustCompile(`\\move\((\d+),(\d+),(-?\d+),(\d+)\)`)
	posRE := regexp.MustCompile(`\\an([28])\\pos\((\d+),(\d+)\)`)

	// 1. Concurrent scrolling bullets at t=0 get distinct lanes, stay in upper 80%,
	//    and a later bullet at t=12s reuses lane 0.
	scrollEntries := []danmakuXMLEntry{
		{At: 0, Mode: 1, Text: "第一条同时弹幕"},
		{At: 0, Mode: 1, Text: "第二条同时弹幕"},
		{At: 0, Mode: 1, Text: "第三条同时弹幕"},
		// Short bullet at t=12s reuses lane 0; long bullet at t=13s travels faster
		// and would catch up before the short bullet exits, so it must take another lane.
		{At: 12 * time.Second, Mode: 1, Text: "短"},
		{At: 13 * time.Second, Mode: 1, Text: "这是一条非常非常非常非常非常非常非常长的弹幕用来测试追尾碰撞检测"},
	}
	ass := string(formatDanmakuASS(scrollEntries))
	var scrollYs []int
	for _, line := range strings.Split(ass, "\n") {
		if !strings.HasPrefix(line, "Dialogue:") {
			continue
		}
		m := moveRE.FindStringSubmatch(line)
		if len(m) != 5 {
			t.Fatalf("expected \\move tag on line: %s", line)
		}
		y1, _ := strconv.Atoi(m[2])
		y2, _ := strconv.Atoi(m[4])
		if y1 != y2 {
			t.Fatalf("scrolling bullet y changed (%d -> %d): %s", y1, y2, line)
		}
		if y1 < 0 || y1 > int(1080*0.80) {
			t.Fatalf("scrolling bullet y=%d outside upper 80%% of 1080p", y1)
		}
		scrollYs = append(scrollYs, y1)
	}
	if len(scrollYs) != 5 {
		t.Fatalf("expected 5 scrolling bullets, got %d", len(scrollYs))
	}
	if scrollYs[0] == scrollYs[1] || scrollYs[1] == scrollYs[2] || scrollYs[0] == scrollYs[2] {
		t.Fatalf("concurrent scrolling bullets collided on same lane: ys=%v", scrollYs[:3])
	}
	if scrollYs[3] != scrollYs[0] {
		t.Fatalf("expected bullet after lane 0 cleared to reuse lane 0 (y=%d), got y=%d", scrollYs[0], scrollYs[3])
	}
	if scrollYs[4] == scrollYs[3] {
		t.Fatalf("faster long bullet collided with slower short bullet on lane y=%d", scrollYs[3])
	}

	// 2. Dense overflow wraps cleanly without out-of-bounds y.
	var burst []danmakuXMLEntry
	for i := range 30 {
		burst = append(burst, danmakuXMLEntry{
			At:   time.Duration(i*50) * time.Millisecond,
			Mode: 1,
			Text: "密集弹幕测试",
		})
	}
	burstASS := string(formatDanmakuASS(burst))
	if got := strings.Count(burstASS, "\nDialogue:"); got != 30 {
		t.Fatalf("expected 30 burst Dialogues, got %d", got)
	}
	for _, line := range strings.Split(burstASS, "\n") {
		if !strings.HasPrefix(line, "Dialogue:") {
			continue
		}
		m := moveRE.FindStringSubmatch(line)
		if len(m) != 5 {
			t.Fatalf("burst line missing \\move: %s", line)
		}
		y, _ := strconv.Atoi(m[2])
		if y < 0 || y > int(1080*0.80) {
			t.Fatalf("burst bullet y=%d out of scroll region", y)
		}
	}

	// 3. Top-pinned (mode 5) and bottom-pinned (mode 4) lanes stack cleanly and stay centered.
	pinEntries := []danmakuXMLEntry{
		{At: time.Second, Mode: 5, Text: "顶部第一条"},
		{At: 2 * time.Second, Mode: 5, Text: "顶部第二条"},
		{At: time.Second, Mode: 4, Text: "底部第一条"},
		{At: 2 * time.Second, Mode: 4, Text: "底部第二条"},
	}
	pinASS := string(formatDanmakuASS(pinEntries))
	var topYs, botYs []int
	for _, line := range strings.Split(pinASS, "\n") {
		if !strings.HasPrefix(line, "Dialogue:") {
			continue
		}
		m := posRE.FindStringSubmatch(line)
		if len(m) != 4 {
			t.Fatalf("pinned line missing \\an+\\pos: %s", line)
		}
		x, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		if x != 960 {
			t.Fatalf("pinned bullet x=%d, want centered 960", x)
		}
		if m[1] == "8" {
			topYs = append(topYs, y)
		} else {
			botYs = append(botYs, y)
		}
	}
	if len(topYs) != 2 || topYs[1] <= topYs[0] {
		t.Fatalf("top-pinned bullets did not stack downward: %v", topYs)
	}
	if len(botYs) != 2 || botYs[1] >= botYs[0] {
		t.Fatalf("bottom-pinned bullets did not stack upward: %v", botYs)
	}
}

func TestDanmakuSidecarFormatsOrientationAndASSFallbackPlayback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	sample := []danmakuXMLEntry{
		{At: 2500 * time.Millisecond, Mode: 1, Color: 0xFF6699, Text: "带逗号, 的滚动弹幕"},
		{At: 5 * time.Second, Mode: 5, Color: 0x00CCFF, Text: "顶部置顶"},
		{At: 7 * time.Second, Mode: 4, Color: 0xFFFFFF, Text: "底部第一行\n底部第二行"},
	}

	// Default ("") and "both" write both .xml and .ass.
	bothVideo := filepath.Join(dir, "both.mp4")
	writeDanmakuSidecars(bothVideo, 42, sample, "", false)
	if !onDiskFile(filepath.Join(dir, "both.xml")) || !onDiskFile(filepath.Join(dir, "both.ass")) {
		t.Fatalf("expected both .xml and .ass for default format")
	}

	// "xml" writes only .xml.
	xmlOnlyVideo := filepath.Join(dir, "xml_only.mp4")
	writeDanmakuSidecars(xmlOnlyVideo, 42, sample, danmakuFormatXML, false)
	if !onDiskFile(filepath.Join(dir, "xml_only.xml")) || onDiskFile(filepath.Join(dir, "xml_only.ass")) {
		t.Fatalf("expected only .xml for xml format")
	}

	// "ass" writes only .ass, and loadLocalDanmakuSidecar falls back to parsing .ass accurately.
	assOnlyVideo := filepath.Join(dir, "ass_only.mp4")
	if err := os.WriteFile(assOnlyVideo, []byte("fake-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDanmakuSidecars(assOnlyVideo, 42, sample, danmakuFormatASS, false)
	if onDiskFile(filepath.Join(dir, "ass_only.xml")) || !onDiskFile(filepath.Join(dir, "ass_only.ass")) {
		t.Fatalf("expected only .ass for ass format")
	}
	parsed := loadLocalDanmakuSidecar(assOnlyVideo)
	if len(parsed) != 3 {
		t.Fatalf("loadLocalDanmakuSidecar(.ass fallback) len = %d, want 3: %+v", len(parsed), parsed)
	}
	if parsed[0].At != 2500*time.Millisecond || parsed[0].Mode != 1 || parsed[0].Color != 0xFF6699 || parsed[0].Text != "带逗号, 的滚动弹幕" {
		t.Fatalf("parsed[0] mismatch: %+v", parsed[0])
	}
	if parsed[1].At != 5*time.Second || parsed[1].Mode != 5 || parsed[1].Color != 0x00CCFF || parsed[1].Text != "顶部置顶" {
		t.Fatalf("parsed[1] mismatch: %+v", parsed[1])
	}
	if parsed[2].At != 7*time.Second || parsed[2].Mode != 4 || parsed[2].Color != 0xFFFFFF || parsed[2].Text != "底部第一行\n底部第二行" {
		t.Fatalf("parsed[2] mismatch: %+v", parsed[2])
	}

	// A Douyin download with its danmaku saved as .ass alone opens in Douyin's
	// player, not the Bili one, the .ass its bullet comments.
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	a.playDownloadedFile(&dyDownloadJob{
		Platform:  platformDouyin,
		ID:        "dy-ass-only-1",
		Title:     "仅ASS离线测试",
		Dst:       assOnlyVideo,
		Completed: true,
	})
	if a.mode != modeDouyin || a.bili != nil && a.bili.player != nil || a.cur().list[0].v.ID != localIDPrefix+assOnlyVideo {
		t.Fatalf("opened in mode %v, bili player %v", a.mode, a.bili != nil && a.bili.player != nil)
	}
	s := a.cur().list[0]
	s.v.Duration = 10 * time.Second // the fake file has no stream to tell it
	waitUntil(t, a, tt, "ass-only sidecars read", func() bool { return a.localSidecars(s) != nil })
	a.loadDanmaku(s, 0)
	if len(s.danmaku) != 3 || s.danmaku[0].Text != "带逗号, 的滚动弹幕" {
		t.Fatalf("Douyin's player failed to load .ass fallback danmaku: %+v", s.danmaku)
	}

	// Douyin vertical vs landscape orientation + Hongguo vertical orientation.
	dyVertDst := filepath.Join(dir, "dy_vert.mp4")
	dyClientStub := dyClient{
		danmaku: func(_ string, _ time.Duration, _, _ time.Duration) ([]dy.Danmaku, error) {
			return []dy.Danmaku{{At: time.Second, Text: "竖屏抖音弹幕"}}, nil
		},
	}
	saveDySidecars(context.Background(), dyClientStub, dy.Video{ID: "v1", W: 1080, H: 1920, Duration: 10 * time.Second}, dyVertDst, downloadSidecarOpts{
		SaveDanmakuSub: true,
		DanmakuFormat:  danmakuFormatASS,
	})
	if raw, err := os.ReadFile(filepath.Join(dir, "dy_vert.ass")); err != nil || !strings.Contains(string(raw), "PlayResX: 1080\nPlayResY: 1920\n") {
		t.Fatalf("expected vertical 1080x1920 ASS for portrait Douyin video: err=%v raw=%q", err, raw)
	}

	hgDst := filepath.Join(dir, "hg_ep1.mp4")
	hgSvc := &hgRichDownloadService{
		danmaku: func(_, _ string, _ int64, _ string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{Items: []hg.Danmaku{{ID: "1", At: 1500 * time.Millisecond, Text: "红果短剧弹幕"}}}, nil
		},
	}
	hgSaveEpisodeSidecars(context.Background(), hgSvc, "s1", "e1", hgDst, "", "", "", "", downloadSidecarOpts{
		SaveDanmakuSub: true,
		DanmakuFormat:  danmakuFormatASS,
	})
	if raw, err := os.ReadFile(filepath.Join(dir, "hg_ep1.ass")); err != nil || !strings.Contains(string(raw), "PlayResX: 1080\nPlayResY: 1920\n") || !strings.Contains(string(raw), "红果短剧弹幕") {
		t.Fatalf("expected vertical 1080x1920 ASS for Hongguo episode: err=%v raw=%q", err, raw)
	}
}

func TestSettingsDownloadDanmakuFormatAndBatchConvertXMLToASS(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dlRoot := t.TempDir()
	origDownloadsDir := downloadsDir
	downloadsDir = func() (string, error) { return dlRoot, nil }
	t.Cleanup(func() { downloadsDir = origDownloadsDir })

	// Prepare directory fixtures:
	// 1) Nested danmaku XML without ASS -> should convert.
	nestedDir := filepath.Join(dlRoot, "番剧合集")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeDanmakuXMLSidecar(filepath.Join(nestedDir, "ep01.mp4"), 101, []danmakuXMLEntry{
		{At: time.Second, Mode: 1, Color: 0xFF0000, Text: "第一集弹幕"},
	})
	// 2) Danmaku XML with empty 0-byte ASS -> should overwrite with valid ASS.
	writeDanmakuXMLSidecar(filepath.Join(dlRoot, "empty_ass.mp4"), 102, []danmakuXMLEntry{
		{At: 2 * time.Second, Mode: 5, Color: 0xFFFFFF, Text: "空文件覆盖"},
	})
	if err := os.WriteFile(filepath.Join(dlRoot, "empty_ass.ass"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// 3) Danmaku XML with existing non-empty ASS -> must skip and preserve existing content.
	writeDanmakuXMLSidecar(filepath.Join(dlRoot, "existing.mp4"), 103, []danmakuXMLEntry{
		{At: 3 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "不应覆盖"},
	})
	existingASSPath := filepath.Join(dlRoot, "existing.ass")
	const sentinelASS = "[Script Info]\n; custom existing ass\n"
	if err := os.WriteFile(existingASSPath, []byte(sentinelASS), 0o644); err != nil {
		t.Fatal(err)
	}
	// 4) Unrelated metadata XML -> must be completely ignored.
	unrelatedXML := filepath.Join(dlRoot, "movie.xml")
	if err := os.WriteFile(unrelatedXML, []byte(`<?xml version="1.0"?><movie><title>Not Danmaku</title></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Direct helper check: first run converts 2, skips 1, ignores unrelated XML.
	converted, skipped, err := convertDirDanmakuXMLToASS(dlRoot)
	if err != nil {
		t.Fatalf("convertDirDanmakuXMLToASS error: %v", err)
	}
	if converted != 2 || skipped != 1 {
		t.Fatalf("convertDirDanmakuXMLToASS = (%d, %d), want (2, 1)", converted, skipped)
	}
	if got, err := os.ReadFile(filepath.Join(nestedDir, "ep01.ass")); err != nil || !strings.Contains(string(got), "第一集弹幕") || !strings.Contains(string(got), `\c&H0000FF&`) {
		t.Fatalf("nested ep01.ass invalid: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(filepath.Join(dlRoot, "empty_ass.ass")); err != nil || !strings.Contains(string(got), "空文件覆盖") {
		t.Fatalf("empty_ass.ass was not replaced: err=%v got=%q", err, got)
	}
	if got, err := os.ReadFile(existingASSPath); err != nil || string(got) != sentinelASS {
		t.Fatalf("existing.ass was unexpectedly overwritten: err=%v got=%q", err, got)
	}
	if onDiskFile(filepath.Join(dlRoot, "movie.ass")) {
		t.Fatalf("unrelated movie.xml should not produce movie.ass")
	}

	// Second run is idempotent: converts 0, skips 3.
	converted2, skipped2, err := convertDirDanmakuXMLToASS(dlRoot)
	if err != nil || converted2 != 0 || skipped2 != 3 {
		t.Fatalf("idempotent second run = (%d, %d, %v), want (0, 3, nil)", converted2, skipped2, err)
	}

	// Settings UI test: format persistence + batch convert button click.
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	tt.SetSize(1600, 960)
	a.openSettings(settingsWatch)
	a.settingsQuery = "ASS"
	tt.Frame()

	for _, want := range []string{"下载时保存字幕与弹幕", "弹幕保存格式", "ASS + XML", "仅 ASS", "仅 XML", "批量转换已有弹幕", "转换 XML 为 ASS"} {
		if !tt.HasText(want) {
			t.Fatalf("settings UI missing %q; texts=%q", want, tt.Texts())
		}
	}

	// Select "仅 ASS" and verify settings.json persistence.
	if err := tt.Click("仅 ASS"); err != nil {
		t.Fatalf("click 仅 ASS: %v", err)
	}
	tt.Frame()
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings(ass): %v", err)
	}
	reloaded := &app{}
	reloaded.loadSettings(a.settingsFile)
	if reloaded.dl.danmakuFormat != danmakuFormatASS {
		t.Fatalf("persisted danmakuFormat = %q, want %q", reloaded.dl.danmakuFormat, danmakuFormatASS)
	}

	// Switch to "仅 XML" and verify persistence.
	if err := tt.Click("仅 XML"); err != nil {
		t.Fatalf("click 仅 XML: %v", err)
	}
	tt.Frame()
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings(xml): %v", err)
	}
	reloaded = &app{}
	reloaded.loadSettings(a.settingsFile)
	if reloaded.dl.danmakuFormat != danmakuFormatXML {
		t.Fatalf("persisted danmakuFormat = %q, want %q", reloaded.dl.danmakuFormat, danmakuFormatXML)
	}

	// Switch back to "ASS + XML" and verify persistence.
	if err := tt.Click("ASS + XML"); err != nil {
		t.Fatalf("click ASS + XML: %v", err)
	}
	tt.Frame()
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings(both): %v", err)
	}
	reloaded = &app{}
	reloaded.loadSettings(a.settingsFile)
	if normalizeDanmakuFormat(reloaded.dl.danmakuFormat) != danmakuFormatBoth {
		t.Fatalf("persisted danmakuFormat = %q, want %q", reloaded.dl.danmakuFormat, danmakuFormatBoth)
	}

	// Add one fresh unconverted XML file and click the batch convert button in Settings.
	writeDanmakuXMLSidecar(filepath.Join(dlRoot, "ui_batch.mp4"), 104, []danmakuXMLEntry{
		{At: 4 * time.Second, Mode: 1, Color: 0x00FF00, Text: "界面批量转换"},
	})
	if err := tt.Click("转换 XML 为 ASS"); err != nil {
		t.Fatalf("click 转换 XML 为 ASS: %v", err)
	}
	waitUntil(t, a, tt, "batch convert toast shown", func() bool {
		return !a.dl.convertingASS && tt.HasText("已将 1 个 XML 弹幕转换为 ASS（跳过 3 个已存在）")
	})
	if raw, err := os.ReadFile(filepath.Join(dlRoot, "ui_batch.ass")); err != nil || !strings.Contains(string(raw), "界面批量转换") {
		t.Fatalf("ui_batch.ass missing after UI button click: err=%v raw=%q", err, raw)
	}

	// Click again when everything is already converted -> toast reports skipped count.
	if err := tt.Click("转换 XML 为 ASS"); err != nil {
		t.Fatalf("second click 转换 XML 为 ASS: %v", err)
	}
	waitUntil(t, a, tt, "second batch convert toast shown", func() bool {
		return !a.dl.convertingASS && tt.HasText("当前下载目录的 4 个 XML 弹幕均已有对应 ASS")
	})

	// Point download dir at an empty folder -> toast reports no pending XML danmaku.
	emptyDir := t.TempDir()
	downloadsDir = func() (string, error) { return emptyDir, nil }
	if err := tt.Click("转换 XML 为 ASS"); err != nil {
		t.Fatalf("empty dir click 转换 XML 为 ASS: %v", err)
	}
	waitUntil(t, a, tt, "empty dir toast shown", func() bool {
		return !a.dl.convertingASS && tt.HasText("当前下载目录没有待转换的 XML 弹幕")
	})
}

// A local video plays in Douyin's player with what was saved beside it: the
// .srt over the picture and the .xml's bullet comments, 32 seconds at a time
// as Douyin's own; 弹幕 toggles them, with no field to send one.
func TestLocalVideoSidecarsInDouyinPlayer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	video := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(video, []byte("fake-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDanmakuSidecars(video, 0, []danmakuXMLEntry{
		{At: time.Second, Mode: 1, Color: 0xFFFFFF, Text: "开头的弹幕"},
		{At: 40 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "后面的弹幕"},
	}, danmakuFormatXML, true)
	writeSRTSidecar(video, "zh", []subtitleSRTCue{{From: 0, To: 5 * time.Second, Text: "本地字幕第一句"}})

	p := stub("clip", 1)
	s := p.list[0]
	s.v = dy.Video{ID: localIDPrefix + video, Duration: time.Minute}
	ready(t, s)
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 64)})
	tt := newTester(a)
	tt.Frame()
	waitUntil(t, a, tt, "the subtitle over the picture", func() bool { return tt.HasText("本地字幕第一句") })
	if _, ok := tt.Find("弹幕"); !ok {
		t.Fatalf("no 弹幕 toggle: %q", tt.Texts())
	}
	if _, ok := tt.Find("弹幕内容"); ok {
		t.Fatal("a local video offers to send bullet comments")
	}
	a.loadDanmaku(s, 0)
	if len(s.danmaku) != 1 || s.danmaku[0].Text != "开头的弹幕" {
		t.Fatalf("first 32s: %+v", s.danmaku)
	}
	a.loadDanmaku(s, 30*time.Second)
	if n := len(s.danmaku); n == 0 || s.danmaku[n-1].Text != "后面的弹幕" {
		t.Fatalf("next 32s: %+v", s.danmaku)
	}
}
