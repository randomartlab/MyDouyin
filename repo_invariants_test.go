package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type mygoConfig struct {
	Out              string   `json:"out"`
	ResourcesExclude []string `json:"resourcesExclude"`
	MacOS            struct {
		MinimumSystemVersion string `json:"minimumSystemVersion"`
	} `json:"macos"`
	Updates struct {
		URL    string `json:"url"`
		Deltas int    `json:"deltas"`
		S3     struct {
			Bucket string `json:"bucket"`
			Prefix string `json:"prefix"`
		} `json:"s3"`
	} `json:"updates"`
}

// TestReleaseConfigInvariants enforces release packaging, R2 mirror config,
// delta count, and release retention defaults in code instead of prose.
func TestReleaseConfigInvariants(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatalf("read mygo.json: %v", err)
	}
	var cfg mygoConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mygo.json: %v", err)
	}
	if cfg.Out != "build.noindex" {
		t.Errorf("mygo.json out = %q, want %q", cfg.Out, "build.noindex")
	}
	// Go 1.27 links darwin binaries with minos 13.0; mygo's Info.plist default
	// is 12.0, which let macOS 12 install an app that cannot launch (#248).
	if cfg.MacOS.MinimumSystemVersion != "13.0" {
		t.Errorf("mygo.json macos.minimumSystemVersion = %q, want %q to match the binary's minos", cfg.MacOS.MinimumSystemVersion, "13.0")
	}
	if cfg.Updates.URL == "" {
		// Fork release builds intentionally omit updates so the official feed
		// cannot replace them; the R2 invariants below apply to official builds.
		t.Log("mygo.json omits updates (fork build): skipping official R2 update invariants")
	} else {
		if cfg.Updates.Deltas != 1 {
			t.Errorf("mygo.json updates.deltas = %d, want 1 (avoid fetching many historical full archives)", cfg.Updates.Deltas)
		}
		if cfg.Updates.S3.Bucket == "" || cfg.Updates.S3.Prefix == "" {
			t.Fatalf("mygo.json missing R2 update settings: %+v", cfg.Updates)
		}

		pubRaw, err := os.ReadFile(filepath.Join("scripts", "publish-release.sh"))
		if err != nil {
			t.Fatalf("read scripts/publish-release.sh: %v", err)
		}
		pub := string(pubRaw)
		checks := map[string]string{
			"R2_BUCKET":     cfg.Updates.S3.Bucket,
			"R2_PREFIX":     cfg.Updates.S3.Prefix,
			"R2_PUBLIC_URL": cfg.Updates.URL,
		}
		for envKey, want := range checks {
			wantAssign := "${" + envKey + ":-" + want + "}"
			if !strings.Contains(pub, wantAssign) {
				t.Errorf("scripts/publish-release.sh default for %s drifted from mygo.json (want %q)", envKey, wantAssign)
			}
		}
	}

	buildSh, err := os.ReadFile(filepath.Join("scripts", "build-release.sh"))
	if err != nil {
		t.Fatalf("read scripts/build-release.sh: %v", err)
	}
	if !strings.Contains(string(buildSh), "keep_releases=${KEEP_RELEASES:-1}") {
		t.Errorf("scripts/build-release.sh must default KEEP_RELEASES to 1")
	}

	buildPS1, err := os.ReadFile(filepath.Join("scripts", "build-windows.ps1"))
	if err != nil {
		t.Fatalf("read scripts/build-windows.ps1: %v", err)
	}
	if !strings.Contains(string(buildPS1), "$KeepReleases = 1") {
		t.Errorf("scripts/build-windows.ps1 must default $KeepReleases to 1")
	}
}

// TestNoBundledFFmpegBinaries ensures Windows playback stays on native Media
// Foundation with no FFmpeg executables or DLLs checked into the repo.
func TestNoBundledFFmpegBinaries(t *testing.T) {
	forbidden := regexp.MustCompile(`^(ffmpeg|ffprobe)(\.exe)?$|^(avcodec|avformat|avutil|avfilter|swresample|swscale).*\.dll$`)
	skipDirs := map[string]bool{
		".git":          true,
		"build.noindex": true,
		".gradle":       true,
		".wrangler":     true,
		"build":         true,
	}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if forbidden.MatchString(strings.ToLower(d.Name())) {
			t.Errorf("forbidden bundled FFmpeg binary/DLL in repo: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
}

// TestTestsIsolateTempAndCacheDirs checks that Go tests and shell scripts do
// not leak files into ~/Library/Caches or leave uncleaned os.MkdirTemp dirs.
func TestTestsIsolateTempAndCacheDirs(t *testing.T) {
	fset := token.NewFileSet()
	skipDirs := map[string]bool{
		".git":          true,
		"build.noindex": true,
		"tv":            true,
		".wrangler":     true,
		".artideck":     true,
		".alma":         true,
	}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") || filepath.Clean(path) == "repo_invariants_test.go" {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		fileIsolatesHome := astHasEnvIsolation(file)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnName := fn.Name.Name
			isTestMain := fnName == "TestMain"
			hasRemoveAll := astCallsSelector(fn.Body, "os", "RemoveAll")
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind == token.STRING && strings.Contains(x.Value, "Library/Caches") {
						pos := fset.Position(x.Pos())
						t.Errorf("%s:%d: test must not write or reference ~/Library/Caches directly; use t.TempDir()", pos.Filename, pos.Line)
					}
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					pkg, ok := sel.X.(*ast.Ident)
					if !ok || pkg.Name != "os" {
						return true
					}
					pos := fset.Position(x.Pos())
					switch sel.Sel.Name {
					case "MkdirTemp":
						if !isTestMain || !hasRemoveAll {
							t.Errorf("%s:%d: use t.TempDir() instead of os.MkdirTemp in %s", pos.Filename, pos.Line, fnName)
						}
					case "UserCacheDir":
						if !fileIsolatesHome && !astHasEnvIsolation(fn.Body) {
							t.Errorf("%s:%d: os.UserCacheDir() in test without HOME/XDG_CACHE_HOME isolation", pos.Filename, pos.Line)
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk Go tests: %v", err)
	}

	scripts, err := filepath.Glob(filepath.Join("scripts", "*.sh"))
	if err != nil {
		t.Fatalf("glob scripts: %v", err)
	}
	for _, s := range scripts {
		b, err := os.ReadFile(s)
		if err != nil {
			t.Fatalf("read %s: %v", s, err)
		}
		if strings.Contains(string(b), "Library/Caches") {
			t.Errorf("%s references Library/Caches; use $TMPDIR instead", s)
		}
	}
}

func astCallsSelector(root ast.Node, pkg, fn string) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == pkg && sel.Sel.Name == fn {
			found = true
			return false
		}
		return true
	})
	return found
}

func astHasEnvIsolation(root ast.Node) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Setenv") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if ok && lit.Kind == token.STRING {
			v := strings.Trim(lit.Value, `"`)
			if v == "HOME" || v == "XDG_CACHE_HOME" || v == "LOCALAPPDATA" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// TestPRTemplateMatchesCI ensures every required section and checklist item
// enforced by .github/workflows/pr-check.yml exists in .github/pull_request_template.md.
func TestPRTemplateMatchesCI(t *testing.T) {
	ciRaw, err := os.ReadFile(filepath.Join(".github", "workflows", "pr-check.yml"))
	if err != nil {
		t.Fatalf("read pr-check.yml: %v", err)
	}
	tplRaw, err := os.ReadFile(filepath.Join(".github", "pull_request_template.md"))
	if err != nil {
		t.Fatalf("read pull_request_template.md: %v", err)
	}
	ci := string(ciRaw)
	tpl := string(tplRaw)
	tplLower := strings.ToLower(tpl)

	secBlock := regexp.MustCompile(`(?s)required\s*=\s*\[(.*?)\]`).FindStringSubmatch(ci)
	if len(secBlock) < 2 {
		t.Fatal("could not locate required sections list in .github/workflows/pr-check.yml")
	}
	secRe := regexp.MustCompile(`\(\s*"([^"]+)"\s*,\s*\d+\s*\)`)
	secMatches := secRe.FindAllStringSubmatch(secBlock[1], -1)
	if len(secMatches) == 0 {
		t.Fatal("no required section entries parsed from pr-check.yml")
	}
	for _, m := range secMatches {
		header := "## " + m[1]
		if !strings.Contains(tpl, header) {
			t.Errorf("pull_request_template.md missing section %q required by pr-check.yml", header)
		}
	}

	chkBlock := regexp.MustCompile(`(?s)mandatory_checks\s*=\s*\[(.*?)\]`).FindStringSubmatch(ci)
	if len(chkBlock) < 2 {
		t.Fatal("could not locate mandatory_checks list in .github/workflows/pr-check.yml")
	}
	chkRe := regexp.MustCompile(`\(\s*"([^"]+)"\s*,\s*"([^"]+)"\s*\)`)
	chkMatches := chkRe.FindAllStringSubmatch(chkBlock[1], -1)
	if len(chkMatches) == 0 {
		t.Fatal("no mandatory_checks entries parsed from pr-check.yml")
	}
	for _, m := range chkMatches {
		needle := strings.ToLower(m[1])
		if !strings.Contains(tplLower, needle) {
			t.Errorf("pull_request_template.md missing checklist item matching %q (%s) required by pr-check.yml", m[1], m[2])
		}
	}
}

// TestPRCheckMatchesAndroidSDK ensures pr-check.yml runs Android JVM unit
// tests and installs the exact compileSdk platform declared in build.gradle.kts.
func TestPRCheckMatchesAndroidSDK(t *testing.T) {
	ciRaw, err := os.ReadFile(filepath.Join(".github", "workflows", "pr-check.yml"))
	if err != nil {
		t.Fatalf("read pr-check.yml: %v", err)
	}
	gradleRaw, err := os.ReadFile(filepath.Join("tv", "android", "app", "build.gradle.kts"))
	if err != nil {
		t.Fatalf("read tv/android/app/build.gradle.kts: %v", err)
	}
	ci := string(ciRaw)
	if !strings.Contains(ci, "testDebugUnitTest") {
		t.Error("pr-check.yml missing Android JVM unit test command `testDebugUnitTest`")
	}
	m := regexp.MustCompile(`version\s*=\s*release\((\d+)\)\s*\{\s*minorApiLevel\s*=\s*(\d+)\s*\}`).FindStringSubmatch(string(gradleRaw))
	if len(m) != 3 {
		t.Fatal("could not parse compileSdk release/minorApiLevel from tv/android/app/build.gradle.kts")
	}
	wantPlatform := "platforms;android-" + m[1] + "." + m[2]
	if !strings.Contains(ci, wantPlatform) {
		t.Errorf("pr-check.yml missing Android SDK platform %q matching build.gradle.kts", wantPlatform)
	}
}

// TestNoCommittedAgentSkillTooling prevents local agent skill installations
// (e.g. `npx skills add` dumping .agents/skills and skills-lock.json) from
// polluting the repository.
func TestIssueTemplatesMatchTriageWorkflow(t *testing.T) {
	triageRaw, err := os.ReadFile(filepath.Join(".github", "workflows", "issue-triage.yml"))
	if err != nil {
		t.Fatalf("read issue-triage.yml: %v", err)
	}
	triage := string(triageRaw)

	parseSet := func(varName string) map[string]bool {
		t.Helper()
		re := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(varName) + `\s*=\s*new Set\(\[(.*?)\]\)`)
		m := re.FindStringSubmatch(triage)
		if len(m) < 2 {
			t.Fatalf("could not locate %s in issue-triage.yml", varName)
		}
		out := map[string]bool{}
		for _, sm := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(m[1], -1) {
			out[sm[1]] = true
		}
		return out
	}

	extractTemplateLabels := func(file string) []string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(".github", "ISSUE_TEMPLATE", file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var labels []string
		// Top-level form field labels sit at 6-space indentation under attributes.
		re := regexp.MustCompile(`(?m)^ {6}label:\s*(.+?)\s*$`)
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			labels = append(labels, strings.Trim(m[1], `"'`))
		}
		if len(labels) == 0 {
			t.Fatalf("no field labels parsed from %s", file)
		}
		return labels
	}

	bugSet := parseSet("BUG_SECTIONS")
	for _, lbl := range extractTemplateLabels("bug.yml") {
		if !bugSet[lbl] {
			t.Errorf("bug.yml field label %q missing from BUG_SECTIONS in issue-triage.yml", lbl)
		}
	}

	featSet := parseSet("FEATURE_SECTIONS")
	for _, lbl := range extractTemplateLabels("feature.yml") {
		if !featSet[lbl] {
			t.Errorf("feature.yml field label %q missing from FEATURE_SECTIONS in issue-triage.yml", lbl)
		}
	}

	for _, wantLabel := range []string{
		"stale-version",
		"platform:android",
		"platform:android-tv",
		"platform:ios",
		"mode:live",
		"mode:ximalaya",
		"mode:plugin",
		"area:window",
		"lane:isolated-mode",
		"lane:media-win",
		"lane:android-tv",
		"lane:feature",
	} {
		if !strings.Contains(triage, `"`+wantLabel+`"`) {
			t.Errorf("issue-triage.yml missing label definition %q", wantLabel)
		}
	}
}

// TestIssueTriageScriptBehavior executes the actual JS embedded in
// .github/workflows/issue-triage.yml against mock GitHub API calls to verify
// stale-version detection, diagnostics gating, and lane routing.
func TestIssueTriageScriptBehavior(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; skipping JS execution test for issue-triage.yml")
	}
	raw, err := os.ReadFile(filepath.Join(".github", "workflows", "issue-triage.yml"))
	if err != nil {
		t.Fatalf("read issue-triage.yml: %v", err)
	}
	scriptBlock := extractWorkflowScript(t, string(raw))

	runner := `
const fs = require("fs");
const scriptCode = fs.readFileSync(process.argv[2], "utf8");
const runScript = new Function("github", "context", "return (async () => {\n" + scriptCode + "\n})();");

const releases = [
  {
    tag_name: "v0.3.12",
    html_url: "https://github.com/margbug01/MyDouyin/releases/tag/v0.3.12",
    draft: false,
    prerelease: false,
    body: "- 修复 Windows 直播选流与回环卡死\n- 修复红果封面 HEIF 解码\n- 修复抖音关注入口",
  },
  {
    tag_name: "v0.3.11",
    html_url: "https://github.com/margbug01/MyDouyin/releases/tag/v0.3.11",
    draft: false,
    prerelease: false,
    body: "- 修复 Windows B站音画不同步问题",
  },
  {
    tag_name: "v0.3.13-rc.1",
    html_url: "https://github.com/margbug01/MyDouyin/releases/tag/v0.3.13-rc.1",
    draft: false,
    prerelease: true,
    body: "- prerelease ignored",
  },
];

async function execCase(tc) {
  const added = [];
  const removed = [];
  const createdComments = [];
  const updatedComments = [];
  const github = {
    paginate: async (fn, params) => fn(params),
    rest: {
      repos: {
        listReleases: async () => ({ data: releases }),
      },
      issues: {
        getLabel: async () => ({}),
        createLabel: async () => ({}),
        addLabels: async ({ labels }) => { added.push(...labels); },
        removeLabel: async ({ name }) => { removed.push(name); },
        listComments: async () => tc.comments || [],
        createComment: async ({ body }) => { createdComments.push(body); },
        updateComment: async ({ body }) => { updatedComments.push(body); },
      },
    },
  };
  const context = {
    repo: { owner: "margbug01", repo: "MyDouyin" },
    payload: {
      issue: {
        number: tc.number || 700,
        title: tc.title,
        body: tc.body,
        author_association: tc.assoc || "NONE",
        labels: (tc.labels || []).map(name => ({ name })),
      },
    },
  };
  await runScript(github, context);
  return { added, removed, createdComments, updatedComments };
}

(async () => {
  const cases = JSON.parse(fs.readFileSync(process.argv[3], "utf8"));
  const out = {};
  for (const tc of cases) {
    out[tc.name] = await execCase(tc);
  }
  process.stdout.write(JSON.stringify(out));
})().catch(err => {
  console.error(err);
  process.exit(1);
});
`
	type triageComment struct {
		ID   int    `json:"id"`
		Body string `json:"body"`
	}
	type triageCase struct {
		Name     string          `json:"name"`
		Title    string          `json:"title"`
		Body     string          `json:"body"`
		Labels   []string        `json:"labels,omitempty"`
		Assoc    string          `json:"assoc,omitempty"`
		Comments []triageComment `json:"comments,omitempty"`
	}

	validDiag := "```text\n版本：0.3.12\n系统：Windows 11 24H2 (windows/amd64)\n显卡：RTX 4060\n--- 最近日志\ndouyin: start 0.3.12\n```"
	cases := []triageCase{
		{
			Name:  "stale_win_media_with_diag",
			Title: "B站播放一分钟后音画不同步",
			Body: "### 应用版本\n0.3.10\n### 系统\nWindows 10 / 11\n### 出问题的模式\n哔哩哔哩（MyBili）\n" +
				"### 复现步骤\n1. 打开 B 站视频\n2. 连续播放 90 秒\n### 实际发生了什么\n声音落后画面 1 秒\n### 诊断信息\n" + validDiag,
		},
		{
			Name:   "edited_to_latest_clears_stale",
			Title:  "B站播放一分钟后音画不同步",
			Labels: []string{"bug", "stale-version", "platform:windows", "mode:bili", "lane:media-win"},
			Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n哔哩哔哩（MyBili）\n" +
				"### 复现步骤\n1. 打开 B 站视频\n2. 连续播放 90 秒\n### 实际发生了什么\n声音落后画面 1 秒\n### 诊断信息\n" + validDiag,
			Comments: []triageComment{{ID: 1, Body: "<!-- mydouyin-issue-triage -->\n旧版提醒"}},
		},
		{
			Name:  "missing_diag_empty_fence",
			Title: "Windows 播放红果短剧一直黑屏转圈",
			Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n红果短剧（MyHongguo）\n" +
				"### 复现步骤\n1. 切到红果\n2. 点任意剧集播放\n### 实际发生了什么\n一直黑屏转圈不加载，本地没找到 app.log\n### 诊断信息\n```text\n\n```",
		},
		{
			Name:  "launch_failure_exempt_from_inapp_diag",
			Title: "Windows 安装 0.3.12 后双击打不开软件",
			Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n不分模式（窗口、设置、更新、快捷键等）\n" +
				"### 复现步骤\n1. 安装 0.3.12\n2. 双击桌面图标\n### 实际发生了什么\n双击无反应，软件打不开\n### 诊断信息\n```text\n\n```",
		},
		{
			Name:  "isolated_mode_with_source_analysis",
			Title: "抖音评论区的楼中楼加载不出来了",
			Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n抖音（MyDouyin）\n" +
				"### 复现步骤\n1. 打开抖音任意视频评论区\n2. 点击展开楼中楼回复\n### 实际发生了什么\n楼中楼回复列表一直空白无法加载\n" +
				"### 源码分析（选填）\n定位到 internal/dy/client.go:1280 返回 cursor 未透传导致楼中楼分页请求失败。",
		},
		{
			Name:  "android_tv_screenshot_and_device_passes",
			Title: "当贝盒子播放红果短剧闪退",
			Body: "### 应用版本\n0.3.12\n### 系统\nAndroid TV\n### 系统版本和硬件\n当贝 B3，Android 9\n### 出问题的模式\n红果短剧（MyHongguo）\n" +
				"### 复现步骤\n1. 电视打开红果\n2. 点选剧集播放\n### 实际发生了什么\n直接闪退，拍照截图如下 ![crash](https://example.com/a.png)\n### 诊断信息\n```text\n\n```",
		},
		{
			Name:  "feature_lane_isolated",
			Title: "手机端能否添加复制评论功能",
			Body: "### 系统\nAndroid（手机 / 平板）\n### 涉及的模式\n不分模式（窗口、设置、更新、快捷键等）\n" +
				"### 什么场景下需要它\n手机端想复制热门评论\n### 希望它怎么工作\n长按评论弹出复制菜单",
		},
		{
			Name:   "manual_lane_preserved_on_edit",
			Title:  "抖音评论区的楼中楼加载不出来了",
			Labels: []string{"bug", "lane:media-win"},
			Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n抖音（MyDouyin）\n" +
				"### 复现步骤\n1. 打开抖音评论区\n2. 展开楼中楼\n### 实际发生了什么\n点击展开后无内容\n### 诊断信息\n" + validDiag,
		},
	}

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "triage.js")
	casesPath := filepath.Join(dir, "cases.json")
	runnerPath := filepath.Join(dir, "runner.js")
	if err := os.WriteFile(scriptPath, []byte(scriptBlock), 0o600); err != nil {
		t.Fatal(err)
	}
	casesJSON, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(casesPath, casesJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runnerPath, []byte(runner), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(nodeBin, runnerPath, scriptPath, casesPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node triage execution failed: %v\n%s", err, out)
	}
	type triageResult struct {
		Added           []string `json:"added"`
		Removed         []string `json:"removed"`
		CreatedComments []string `json:"createdComments"`
		UpdatedComments []string `json:"updatedComments"`
	}
	var got map[string]triageResult
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("parse triage output: %v\n%s", err, out)
	}

	r := got["stale_win_media_with_diag"]
	if !slices.Contains(r.Added, "stale-version") || !slices.Contains(r.Added, "lane:media-win") {
		t.Errorf("stale_win_media_with_diag added = %v, want stale-version and lane:media-win", r.Added)
	}
	if slices.Contains(r.Added, "needs-info") {
		t.Errorf("stale_win_media_with_diag unexpectedly added needs-info: %v", r.Added)
	}
	if len(r.CreatedComments) != 1 || !strings.Contains(r.CreatedComments[0], "v0.3.12") || !strings.Contains(r.CreatedComments[0], "B站音画不同步") {
		t.Errorf("stale_win_media_with_diag comment = %q, want latest tag v0.3.12 and filtered highlight", r.CreatedComments)
	}

	r = got["edited_to_latest_clears_stale"]
	if !slices.Contains(r.Removed, "stale-version") {
		t.Errorf("edited_to_latest_clears_stale removed = %v, want stale-version", r.Removed)
	}
	if len(r.UpdatedComments) != 1 || !strings.Contains(r.UpdatedComments[0], "已通过") {
		t.Errorf("edited_to_latest_clears_stale updatedComments = %q", r.UpdatedComments)
	}

	r = got["missing_diag_empty_fence"]
	if !slices.Contains(r.Added, "needs-info") || !slices.Contains(r.Added, "lane:media-win") {
		t.Errorf("missing_diag_empty_fence added = %v, want needs-info and lane:media-win", r.Added)
	}
	if len(r.CreatedComments) != 1 || !strings.Contains(r.CreatedComments[0], "诊断信息") {
		t.Errorf("missing_diag_empty_fence comment = %q, want diagnostics prompt", r.CreatedComments)
	}

	r = got["launch_failure_exempt_from_inapp_diag"]
	if slices.Contains(r.Added, "needs-info") {
		t.Errorf("launch_failure_exempt_from_inapp_diag should not demand in-app diagnostics: %v", r.Added)
	}

	r = got["isolated_mode_with_source_analysis"]
	if !slices.Contains(r.Added, "lane:isolated-mode") || slices.Contains(r.Added, "needs-info") {
		t.Errorf("isolated_mode_with_source_analysis added = %v, want lane:isolated-mode without needs-info", r.Added)
	}

	r = got["android_tv_screenshot_and_device_passes"]
	if !slices.Contains(r.Added, "lane:android-tv") || slices.Contains(r.Added, "needs-info") {
		t.Errorf("android_tv_screenshot_and_device_passes added = %v, want lane:android-tv without needs-info", r.Added)
	}

	r = got["feature_lane_isolated"]
	if !slices.Contains(r.Added, "lane:feature") || slices.Contains(r.Added, "needs-info") || slices.Contains(r.Added, "stale-version") {
		t.Errorf("feature_lane_isolated added = %v, want lane:feature only", r.Added)
	}

	r = got["manual_lane_preserved_on_edit"]
	for _, lbl := range r.Added {
		if strings.HasPrefix(lbl, "lane:") {
			t.Errorf("manual_lane_preserved_on_edit added extra lane %q when lane:media-win already existed", lbl)
		}
	}

	t.Run("ios_and_ops_labels", func(t *testing.T) {
		opsCases := []triageCase{
			{
				Name:  "ios_platform_field",
				Title: "抖音播放视频画面卡顿",
				Body: "### 应用版本\n0.3.12\n### 系统\niOS\n### 系统版本和硬件\niPhone 16 Pro, iOS 18.2\n### 出问题的模式\n抖音（MyDouyin）\n" +
					"### 复现步骤\n1. 打开抖音推荐页\n2. 连续滑 5 条视频\n### 实际发生了什么\n播放卡顿，截图如下 ![shot](https://example.com/ios.png)\n### 诊断信息\n```text\n\n```",
			},
			{
				Name:  "ios_iphone_title_no_android_false_positive",
				Title: "iPhone 手机端打开红果闪退",
				Body: "### 应用版本\n0.3.12\n### 系统\n其他\n### 系统版本和硬件\niPhone 15, iOS 18.1\n### 出问题的模式\n红果短剧（MyHongguo）\n" +
					"### 复现步骤\n1. 打开红果\n2. 点击播放\n### 实际发生了什么\n直接闪退 ![crash](https://example.com/iphone.png)\n### 诊断信息\n```text\n\n```",
			},
			{
				Name:  "ios_ipad_keyword",
				Title: "iPad 横屏切竖屏导航栏错位",
				Body: "### 应用版本\n0.3.12\n### 系统\n其他\n### 出问题的模式\n抖音（MyDouyin）\n" +
					"### 复现步骤\n1. 打开应用\n2. 旋转屏幕\n### 实际发生了什么\n导航栏重叠",
			},
			{
				Name:   "ops_labels_preserved_on_edit",
				Title:  "Windows 抖音评论加载失败",
				Labels: []string{"bug", "bot:working", "fixed-in-main", "needs-info", "stale-version", "platform:windows", "mode:douyin"},
				Body: "### 应用版本\n0.3.12\n### 系统\nWindows 10 / 11\n### 出问题的模式\n抖音（MyDouyin）\n" +
					"### 复现步骤\n1. 打开评论区\n2. 往下滑动\n### 实际发生了什么\n评论区加载失败\n### 诊断信息\n" + validDiag,
			},
		}
		opsCasesPath := filepath.Join(t.TempDir(), "ops_cases.json")
		opsCasesJSON, err := json.Marshal(opsCases)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(opsCasesPath, opsCasesJSON, 0o600); err != nil {
			t.Fatal(err)
		}
		opsOut, err := exec.Command(nodeBin, runnerPath, scriptPath, opsCasesPath).CombinedOutput()
		if err != nil {
			t.Fatalf("node ops triage execution failed: %v\n%s", err, opsOut)
		}
		var opsGot map[string]triageResult
		if err := json.Unmarshal(opsOut, &opsGot); err != nil {
			t.Fatalf("parse ops triage output: %v\n%s", err, opsOut)
		}

		res := opsGot["ios_platform_field"]
		if !slices.Contains(res.Added, "platform:ios") {
			t.Errorf("ios_platform_field added = %v, want platform:ios", res.Added)
		}
		if slices.Contains(res.Added, "platform:android") || slices.Contains(res.Added, "lane:android-tv") || slices.Contains(res.Added, "needs-info") {
			t.Errorf("ios_platform_field unexpected labels in %v", res.Added)
		}

		res = opsGot["ios_iphone_title_no_android_false_positive"]
		if !slices.Contains(res.Added, "platform:ios") {
			t.Errorf("ios_iphone_title_no_android_false_positive added = %v, want platform:ios", res.Added)
		}
		if slices.Contains(res.Added, "platform:android") || slices.Contains(res.Added, "needs-info") {
			t.Errorf("ios_iphone_title_no_android_false_positive unexpected labels in %v", res.Added)
		}

		res = opsGot["ios_ipad_keyword"]
		if !slices.Contains(res.Added, "platform:ios") || slices.Contains(res.Added, "platform:android") {
			t.Errorf("ios_ipad_keyword added = %v, want platform:ios without platform:android", res.Added)
		}

		res = opsGot["ops_labels_preserved_on_edit"]
		if slices.Contains(res.Removed, "bot:working") || slices.Contains(res.Removed, "fixed-in-main") {
			t.Errorf("ops_labels_preserved_on_edit stripped ops labels: removed=%v", res.Removed)
		}
		if slices.Contains(res.Added, "bot:working") || slices.Contains(res.Added, "fixed-in-main") {
			t.Errorf("ops_labels_preserved_on_edit re-added existing ops labels: added=%v", res.Added)
		}
		if !slices.Contains(res.Removed, "needs-info") || !slices.Contains(res.Removed, "stale-version") {
			t.Errorf("ops_labels_preserved_on_edit removed = %v, want needs-info and stale-version cleared", res.Removed)
		}
	})
}

func extractWorkflowScript(t *testing.T, yamlText string) string {
	t.Helper()
	lines := strings.Split(yamlText, "\n")
	start := -1
	scriptIndent := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "script: |" {
			start = i + 1
			scriptIndent = len(line) - len(strings.TrimLeft(line, " "))
			break
		}
	}
	if start < 0 {
		t.Fatal("could not locate `script: |` in issue-triage.yml")
	}
	var out []string
	bodyIndent := -1
	for _, line := range lines[start:] {
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent <= scriptIndent {
			break
		}
		if bodyIndent < 0 {
			bodyIndent = indent
		}
		if len(line) >= bodyIndent {
			out = append(out, line[bodyIndent:])
		} else {
			out = append(out, strings.TrimLeft(line, " "))
		}
	}
	return strings.Join(out, "\n")
}

func TestNoCommittedAgentSkillTooling(t *testing.T) {
	forbiddenPaths := []string{
		"skills-lock.json",
		filepath.Join(".agents", "skills"),
		filepath.Join(".claude", "skills"),
		filepath.Join(".cursor", "rules"),
	}
	for _, p := range forbiddenPaths {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("forbidden local agent tooling artifact in repo: %s", p)
		}
	}
}

// The app embeds its icons (internal/app/logo.go) and mygo reads the app
// icon straight from resources/icon.png, so none of resources/ ships: on
// Windows and Linux it would land next to the executable (#264).
func TestDesignIconsExcludedFromAppResources(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var cfg mygoConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir("resources")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || slices.ContainsFunc(cfg.ResourcesExclude, func(p string) bool {
			ok, _ := path.Match(p, e.Name())
			return ok
		}) {
			continue
		}
		t.Errorf("resources/%s would ship next to MyDouyin.exe: exclude it in mygo.json, or change this test if the app reads it at run time", e.Name())
	}
}
