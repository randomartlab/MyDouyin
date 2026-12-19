package app

import (
	"bytes"
	"errors"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

// useConfigHome points os.UserConfigDir, and with it logDir, at a fresh
// folder, so a test writes no log beside the real settings.
func useConfigHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AppData", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	return home
}

func TestDiagnosticsIncludesLoopbackProxy(t *testing.T) {
	useConfigHome(t)
	if err := os.MkdirAll(logDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &logFile{path: LogFile()}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer l.f.Close()
	defer log.SetOutput(log.Writer())
	log.SetOutput(l)
	p := &streamPlayer{stallDiagFn: func(reason string) (string, string) {
		return `reason="` + reason + `" url=http://127.0.0.1:54321/s/` + strings.Repeat("x", 32) +
			"/stream.m3u8 listen=127.0.0.1:54321 requests=1 media_requests=0 upstream_bytes=0 self_probe=(ok) system_proxy=(manual=off) locator_calls=0", ""
	}}
	p.failWithStall(errNoPicture, noPictureFor, false, true, 0, 0)
	d := (&app{}).diagnostics()
	for _, want := range []string{"\n本地代理：listen=", "player stall:", "media_requests=0", "locator_calls=0"} {
		if !strings.Contains(d, want) {
			t.Errorf("copied diagnostics missing %q", want)
		}
	}
}

// A panic on any goroutine leaves its stack in crash.log, and 复制诊断信息
// brings it, with the start the log wrote before it (#87 crashed with
// nothing to show).
func TestCrashReachesDiagnostics(t *testing.T) {
	if os.Getenv("DIAG_CRASH_CHILD") != "" {
		startLog(logDir())
		done := make(chan struct{})
		go func() {
			defer close(done)
			panic("boom from a goroutine")
		}()
		<-done
		return
	}
	useConfigHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashReachesDiagnostics$")
	cmd.Env = append(os.Environ(), "DIAG_CRASH_CHILD=1")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not crash: %s", out)
	}
	d := (&app{}).diagnostics()
	for _, want := range []string{"版本：", "系统：", "进程资源：", "播放器 活跃 ", "--- 最近日志", "douyin: start", "--- 上次闪退", "panic: boom from a goroutine", "TestCrashReachesDiagnostics.func"} {
		if !strings.Contains(d, want) {
			t.Fatalf("diagnostics lack %q:\n%s", want, d)
		}
	}
}

// A log line keeps no URL query (signatures, tokens) and no user name in
// a path; app.log becomes app.1.log once it is full.
func TestLogRedactsAndRotates(t *testing.T) {
	dir := t.TempDir()
	l := &logFile{path: filepath.Join(dir, "app.log")}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer func() { l.f.Close() }()
	line := `Get "https://www.douyin.com/aweme/v1/web/feed/?msToken=SECRET&a_bogus=SIG": EOF in ` + filepath.Join(homeDir(), "Library", "x") + "\n"
	l.Write([]byte(line))
	b, _ := os.ReadFile(l.path)
	if bytes.Contains(b, []byte("SECRET")) || bytes.Contains(b, []byte("SIG")) || !bytes.Contains(b, []byte("/web/feed/?…")) {
		t.Fatalf("query kept: %s", b)
	}
	if bytes.Contains(b, []byte(homeDir())) || !bytes.Contains(b, []byte(filepath.Join("~", "Library", "x"))) {
		t.Fatalf("home kept: %s", b)
	}
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for range logRotateAt / len(chunk) {
		l.Write(chunk)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.1.log")); err != nil {
		t.Fatalf("no app.1.log after %d bytes: %v", logRotateAt, err)
	}
	if fi, _ := os.Stat(l.path); fi.Size() >= logRotateAt {
		t.Fatalf("app.log kept growing: %d", fi.Size())
	}
}

// An error on screen frame after frame is logged once; after it clears,
// the same failure again is logged again.
func TestLogShownOnce(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	var pl players
	for range 3 {
		pl.logShown("hongguo", "7", "0xc00d36b4")
	}
	pl.logShown("", "", "")
	pl.logShown("hongguo", "7", "0xc00d36b4")
	if n := strings.Count(buf.String(), "hongguo: play 7: 0xc00d36b4"); n != 2 {
		t.Fatalf("logged %d times: %s", n, buf.String())
	}
}

// mygo.App.Run calls debug.SetCrashOutput for MyDouyin/logs/crash.log after
// startLog ran; calling setCrashLog again in WhenReady restores Douyin/logs/crash.log.
func TestCrashLogRestoredAfterOverwrite(t *testing.T) {
	if os.Getenv("DIAG_CRASH_RESTORE_CHILD") != "" {
		dir := logDir()
		startLog(dir)
		other := filepath.Join(filepath.Dir(dir), "other-crash.log")
		if f, err := os.OpenFile(other, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_ = debug.SetCrashOutput(f, debug.CrashOptions{})
			f.Close()
		}
		setCrashLog(dir)
		panic("boom after overwrite")
	}
	useConfigHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashLogRestoredAfterOverwrite$")
	cmd.Env = append(os.Environ(), "DIAG_CRASH_RESTORE_CHILD=1")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not crash: %s", out)
	}
	d := (&app{}).diagnostics()
	if !strings.Contains(d, "panic: boom after overwrite") {
		t.Fatalf("diagnostics missed restored crash log:\n%s", d)
	}
}

func TestDisplayDiagnosticsFormattingAndOverlayMatch(t *testing.T) {
	t.Parallel()
	if got := formatDXGIDisplay(true, 2560, 1440, 10, 12, 1000); got != "主屏 2560x1440 10bit HDR10 (PQ/BT.2020) Max 1000 nits" {
		t.Fatalf("HDR10 display = %q", got)
	}
	if got := formatDXGIDisplay(false, 1920, 1080, 8, 0, 270); got != "副屏 1920x1080 8bit SDR (sRGB)" {
		t.Fatalf("SDR display = %q", got)
	}
	if got := formatDXGIDisplay(true, 3840, 2160, 10, 1, 600); got != "主屏 3840x2160 10bit HDR (scRGB) Max 600 nits" {
		t.Fatalf("scRGB display = %q", got)
	}
	for _, wantMatch := range []string{"RTSSHooks64.dll", "GamePP64.dll", "nvspcap64.dll", "NvCamera64.dll", "ReShade64.dll", "NahimicOSD.dll"} {
		if !matchOverlayDLL(wantMatch) {
			t.Errorf("expected overlay DLL match for %q", wantMatch)
		}
	}
	for _, wantSkip := range []string{"d3d11.dll", "dxgi.dll", "gpprefcl.dll", "kernel32.dll", "MyDouyin.exe"} {
		if matchOverlayDLL(wantSkip) {
			t.Errorf("unexpected overlay DLL match for %q", wantSkip)
		}
	}
}

func TestSoftwareRenderSettingAndEnv(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := &app{settingsFile: file, softwareRender: true}
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}

	loaded := &app{}
	loaded.loadSettings(file)
	if !loaded.softwareRender {
		t.Fatal("softwareRender did not survive settings round-trip")
	}
	if !loaded.current().equal(a.current()) {
		t.Fatal("settings.equal mismatch after softwareRender round-trip")
	}

	// Non-Windows platforms ignore softwareRender env activation.
	t.Setenv("MYGO_GPU", "")
	os.Unsetenv("MYGO_GPU")
	if applySoftwareRenderEnv("darwin", true) {
		t.Fatal("applySoftwareRenderEnv should be no-op on darwin")
	}
	// Windows enables MYGO_GPU=0 when unset and softwareRender is on.
	if !applySoftwareRenderEnv("windows", true) {
		t.Fatal("applySoftwareRenderEnv should enable MYGO_GPU=0 on windows")
	}
	if got := os.Getenv("MYGO_GPU"); got != "0" {
		t.Fatalf("MYGO_GPU = %q, want 0", got)
	}
	if got := loaded.diagnostics(); !strings.Contains(got, "渲染模式：软件渲染（MYGO_GPU=0）") {
		t.Fatalf("diagnostics missing software render mode:\n%s", got)
	}

	// Explicit MYGO_GPU env var is never overwritten.
	t.Setenv("MYGO_GPU", "1")
	if applySoftwareRenderEnv("windows", true) {
		t.Fatal("applySoftwareRenderEnv overwrote explicit MYGO_GPU")
	}
	if got := os.Getenv("MYGO_GPU"); got != "1" {
		t.Fatalf("MYGO_GPU = %q, want 1", got)
	}
	if got := loaded.renderModeSummary(); !strings.Contains(got, "兼容渲染待重启生效") {
		t.Fatalf("renderModeSummary = %q, want pending-restart note", got)
	}
}

func TestFeedbackIssueURLMatchesBugTemplateAndBoundsLength(t *testing.T) {
	bugTplRaw, err := os.ReadFile(filepath.Join("..", "..", ".github", "ISSUE_TEMPLATE", "bug.yml"))
	if err != nil {
		t.Fatalf("read bug.yml: %v", err)
	}
	bugTpl := string(bugTplRaw)

	for _, plat := range [][2]string{
		{"windows", "amd64"},
		{"darwin", "arm64"},
		{"darwin", "amd64"},
		{"linux", "amd64"},
	} {
		lbl := feedbackPlatformLabel(plat[0], plat[1])
		if lbl == "" || !strings.Contains(bugTpl, "- "+lbl) {
			t.Errorf("feedbackPlatformLabel(%q, %q) = %q not found in bug.yml", plat[0], plat[1], lbl)
		}
	}
	for _, m := range append(append([]appMode(nil), builtinModes...), modePlugin) {
		lbl := feedbackModeLabel(m)
		if lbl == "" || !strings.Contains(bugTpl, "- "+lbl) {
			t.Errorf("feedbackModeLabel(%v) = %q not found in bug.yml", m, lbl)
		}
	}

	longDiag := "版本：0.3.12\n系统：Windows 11 24H2（windows/amd64）\n显卡：RTX 4060\n\n--- 最近日志\n" +
		strings.Repeat("2026/12/13 12:00:00 normal playback line\n", 120) +
		"2026/12/13 12:05:00 player stall: 0xc00d0035 media_requests=0\n"
	raw := buildFeedbackIssueURL("0.3.12", "windows", "amd64", "Windows 11 24H2，RTX 4060", modeBili, longDiag)
	if len(raw) > 5000 {
		t.Fatalf("prefilled issue URL too long: %d bytes", len(raw))
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	q := parsed.Query()
	if q.Get("template") != "bug.yml" || q.Get("version") != "0.3.12" || q.Get("platform") != "Windows 10 / 11" ||
		q.Get("mode") != "哔哩哔哩（MyBili）" || q.Get("os-detail") != "Windows 11 24H2，RTX 4060" {
		t.Fatalf("unexpected prefill query: %v", q)
	}
	diagParam := q.Get("diagnostics")
	for _, want := range []string{"版本：0.3.12", "完整诊断信息已复制到剪贴板", "0xc00d0035 media_requests=0"} {
		if !strings.Contains(diagParam, want) {
			t.Errorf("trimmed diagnostics param missing %q:\n%s", want, diagParam)
		}
	}
	if devURL := buildFeedbackIssueURL("开发版", "darwin", "arm64", "", modeDouyin, "short"); strings.Contains(devURL, "version=") {
		t.Errorf("dev build should omit version param: %s", devURL)
	}
}

func TestOpenFeedbackIssueButton(t *testing.T) {
	origOpen := openExternalURL
	origClip := writeClipboardText
	defer func() {
		openExternalURL = origOpen
		writeClipboardText = origClip
	}()

	var opened []string
	var copied []string
	var openErr error
	openExternalURL = func(raw string) error {
		opened = append(opened, raw)
		return openErr
	}
	writeClipboardText = func(s string) {
		copied = append(copied, s)
	}

	a := withRoots(&app{
		pages:           []*page{stub("推荐", 1)},
		mode:            modeHongguo,
		settingsOpen:    true,
		settingsWasOpen: true,
		settingsPage:    settingsAbout,
	})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click(tl("一键反馈")); err != nil {
		t.Fatalf("click 一键反馈: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText(tl("已打开问题反馈页，完整诊断信息也已复制到剪贴板")) {
		t.Fatalf("expected feedback toast on screen, got texts=%q", tt.Texts())
	}
	if len(copied) != 1 || !strings.Contains(copied[0], "版本：") {
		t.Fatalf("copied diagnostics = %q", copied)
	}
	if len(opened) != 1 || !strings.HasPrefix(opened[0], feedbackIssueBaseURL+"?") {
		t.Fatalf("opened URLs = %v", opened)
	}
	if !strings.Contains(opened[0], "template=bug.yml") || !strings.Contains(opened[0], url.QueryEscape("红果短剧（MyHongguo）")) {
		t.Fatalf("prefilled URL missing expected params: %s", opened[0])
	}

	openErr = errors.New("no browser")
	a.openFeedbackIssue()
	if !strings.Contains(a.toast, "打不开浏览器：no browser") {
		t.Fatalf("error toast = %q", a.toast)
	}
	if len(copied) != 2 {
		t.Fatalf("expected clipboard write even when browser open fails, got %d writes", len(copied))
	}
}
