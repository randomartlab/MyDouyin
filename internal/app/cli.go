package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/hg"
	livepkg "douyin/internal/live"
	"douyin/internal/plugin"
)

// cliKind discriminates what a parsed command line asks MyDouyin to do.
type cliKind uint8

const (
	cliKindNone cliKind = iota
	cliKindHelp
	cliKindVersion
	cliKindMode
	cliKindSecondary
	cliKindHubSearch
	cliKindControl
	cliKindPluginList
	cliKindPluginMarket
	cliKindPluginVerify
	cliKindPluginInstall
	cliKindPluginRemove
)

// cliControl identifies a background playback control command.
type cliControl uint8

const (
	cliControlToggle cliControl = iota + 1
	cliControlPause
	cliControlNext
	cliControlPrev
	cliControlMute
)

// CLICommand is the validated domain command parsed from os.Args[1:].
type CLICommand struct {
	Kind         cliKind
	Mode         appMode
	Query        string
	SearchOnly   bool // hg: -s / --search opens results without auto-playing
	Episode      int  // hg: -e / --ep N (1-based); 0 uses history resume or episode 1
	Control      cliControl
	PluginTarget string // plugin verify [id-or-dir]
	PluginProbe  bool   // plugin verify --probe / --network
}

// cliState holds per-app runtime state for CLI dispatch.
type cliState struct {
	hgPlayGen    int
	bringToFront func() // test hook; nil uses the real window/tray restore
}

// cliInbox buffers OnSecondInstance deliveries that arrive before WhenReady
// creates the window, then forwards later ones onto the UI thread.
type cliInbox struct {
	mu      sync.Mutex
	app     *app
	pending [][]string
}

func (q *cliInbox) push(args []string) {
	cp := append([]string(nil), args...)
	q.mu.Lock()
	a := q.app
	if a == nil {
		q.pending = append(q.pending, cp)
		q.mu.Unlock()
		return
	}
	q.mu.Unlock()
	a.post(func() {
		a.handleSecondInstance(cp)
	})
}

func (q *cliInbox) attach(a *app) {
	q.mu.Lock()
	q.app = a
	queued := q.pending
	q.pending = nil
	q.mu.Unlock()
	for _, args := range queued {
		a.handleSecondInstance(args)
	}
}

// VersionString returns the terminal-friendly MyDouyin version line.
func VersionString() string {
	v := strings.TrimSpace(mygo.App.Version())
	if v == "" {
		return fmt.Sprintf("MyDouyin dev (%s/%s)", runtime.GOOS, runtime.GOARCH)
	}
	if !strings.HasPrefix(v, "v") && !strings.HasPrefix(v, "V") {
		v = "v" + v
	}
	return fmt.Sprintf("MyDouyin %s (%s/%s)", v, runtime.GOOS, runtime.GOARCH)
}

// CLIUsage returns the concise CLI help text printed by -h/--help/help.
func CLIUsage() string {
	return strings.TrimSpace(`MyDouyin 命令行用法

用法:
  mydouyin [命令] [选项] [关键词...]

模式与搜索（冷启动或唤起运行中的实例）:
  mydouyin hg [关键词...]            切到红果短剧；带关键词时自动搜索并直接开播（默认续播/第 1 集）
    -s, --search                     仅打开红果搜索结果页，不自动开播
    -e, --ep <N>                     指定播放第 N 集（1 起算）
  mydouyin dy [关键词...]            切到抖音并搜索（支持别名 douyin、/dy）
  mydouyin tt [关键词...]            切到 TikTok 并搜索（支持别名 tiktok、/tt）
  mydouyin bili [关键词|BV号|链接]    切到 B 站搜索或直开视频/链接（支持别名 bilibili、/bili）
  mydouyin yt [关键词|链接|视频ID]    切到 YouTube 搜索或直开视频（支持别名 youtube、/yt）
  mydouyin rr [关键词...]            切到人人视频并搜索（支持别名 renren、/rr）
  mydouyin tv [关键词...]            切到 MyTV 并搜索（支持别名 mytv、tvbox、/tv）
  mydouyin fq [关键词...]            切到番茄小说并搜索（支持别名 fanqie、/fq）
  mydouyin live [关键词|直播间链接]   切到直播搜索或直开直播间（支持别名 mylive、/live）
  mydouyin xm [关键词...]            切到喜马拉雅并搜索（支持别名 ximalaya、xmly、/xm）
  mydouyin dp [关键词...]            切到懂片帝并搜索（支持别名 dongpian、mydongpian、/dp）
  mydouyin --mode <模式|插件ID> [词]  按模式或插件 ID / 别名打开并搜索
  mydouyin --new-window [模式] [词]   在独立副屏窗口打开指定模式（别名 --secondary，支持双屏同看）
  mydouyin search <关键词...>        打开引力场跨平台全局搜索（别名 hub）

插件市场与管理:
  mydouyin plugin market             查看插件市场可用插件列表与安装状态
  mydouyin plugin list               列出当前已安装的插件
  mydouyin plugin install <ID|URL|目录> 从插件市场、远程直链/GitHub 或本地路径一键拉取安装
  mydouyin plugin remove <插件ID>     卸载已安装的插件
  mydouyin plugin verify [ID|目录]   校验插件清单、频道与生命周期（可选 --probe 探测首页）

后台播放控制（不抢窗口焦点）:
  mydouyin toggle                    播放 / 暂停切换
  mydouyin pause                     暂停当前播放
  mydouyin next                      下一条视频 / 下一集
  mydouyin prev                      上一条视频 / 上一集
  mydouyin mute                      静音 / 取消静音

其他:
  mydouyin -h, --help, help          显示此帮助信息
  mydouyin -v, --version, version    显示版本号

常用示例:
  mydouyin hg 龙王赘婿
  mydouyin hg --ep 5 龙王赘婿
  mydouyin hg -s 龙王赘婿
  mydouyin bili BV1xx411c7mD
  mydouyin --new-window live
  mydouyin search 凡人修仙传
  mydouyin pause

macOS 终端快捷方式（任选其一）:
  ln -sf /Applications/MyDouyin.app/Contents/MacOS/MyDouyin /usr/local/bin/mydouyin
  alias mydouyin='/Applications/MyDouyin.app/Contents/MacOS/MyDouyin'`) + "\n"
}

func defaultCLIRegistry() *plugin.Registry {
	if cfgDir, err := appUserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		reg, err := plugin.NewRegistry(plugin.RegistryOptions{
			PluginsDir:  plugin.DefaultPluginsDir(cfgDir),
			ProfileDir:  filepath.Join(cfgDir, "Douyin"),
			HostVersion: pluginHostVersion(),
		})
		if err == nil {
			for _, m := range reg.Manifests() {
				internPluginManifest(m)
			}
			return reg
		}
	}
	return defaultPluginReg
}

// RunCLI handles terminal-only subcommands (--help, --version, plugin list/verify)
// and rejects invalid CLI invocations before the GUI or single-instance lock starts.
// When handled is false, main should continue to app.Run().
// main calls InitRuntimePaths first, so a dev build's CLI works in Douyin-dev
// as its window does. RunCLI itself changes no process-wide paths.
func RunCLI(args []string, stdout, stderr io.Writer) (exitCode int, handled bool) {
	return RunCLIWithRegistry(args, defaultCLIRegistry(), stdout, stderr)
}

// RunCLIWithRegistry runs terminal-only CLI commands against reg.
func RunCLIWithRegistry(args []string, reg *plugin.Registry, stdout, stderr io.Writer) (exitCode int, handled bool) {
	if reg == nil {
		reg = defaultCLIRegistry()
	}
	cmd, err := ParseCLIWithRegistry(args, reg)
	if err != nil {
		fmt.Fprintf(stderr, "mydouyin: %v\n", err)
		fmt.Fprintln(stderr, "运行 \"mydouyin --help\" 查看可用命令")
		return 2, true
	}
	switch cmd.Kind {
	case cliKindHelp:
		fmt.Fprint(stdout, CLIUsage())
		return 0, true
	case cliKindVersion:
		fmt.Fprintln(stdout, VersionString())
		return 0, true
	case cliKindPluginList:
		return runCLIPluginList(reg, stdout), true
	case cliKindPluginMarket:
		return runCLIPluginMarket(reg, stdout), true
	case cliKindPluginVerify:
		return runCLIPluginVerify(reg, cmd.PluginTarget, cmd.PluginProbe, stdout, stderr), true
	case cliKindPluginInstall:
		return runCLIPluginInstall(reg, cmd.PluginTarget, stdout, stderr), true
	case cliKindPluginRemove:
		return runCLIPluginRemove(reg, cmd.PluginTarget, stdout, stderr), true
	default:
		return 0, false
	}
}

func runCLIPluginList(reg *plugin.Registry, stdout io.Writer) int {
	var manifests []plugin.Manifest
	if reg != nil {
		manifests = reg.Manifests()
	}
	if len(manifests) == 0 {
		fmt.Fprintln(stdout, "未发现已注册插件")
		return 0
	}
	for _, m := range manifests {
		origin := "external"
		if m.Builtin {
			origin = "builtin"
		}
		caps := strings.Join(m.Capabilities, ",")
		if caps == "" {
			caps = "home,catalog,detail,search"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\tgroup=%s\t%s\tcaps=%s\n",
			m.ID, pluginDisplayTitle(m), pluginDisplayLabel(m), m.EffectiveGroup(), origin, caps)
	}
	return 0
}

func runCLIPluginMarket(reg *plugin.Registry, stdout io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	items, _ := plugin.FetchMarket(ctx, plugin.NewMarketHTTPClient(""), nil)
	for _, it := range items {
		status := "available"
		if reg != nil {
			if _, ok := reg.Manifest(it.ID); ok {
				status = "installed"
			}
		}
		fmt.Fprintf(stdout, "%s\t%s\tv%s\t[%s]\t%s\n", it.ID, it.Label, it.Version, status, it.Description)
	}
	return 0
}

func runCLIPluginInstall(reg *plugin.Registry, target string, stdout, stderr io.Writer) int {
	if reg == nil {
		fmt.Fprintln(stderr, "mydouyin plugin install: 插件注册表未初始化")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hc := plugin.NewMarketHTTPClient("")
	trimmed := strings.TrimSpace(target)

	var (
		bundle plugin.Bundle
		err    error
	)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		bundle, err = plugin.PullBundleFromURL(ctx, hc, trimmed)
	} else if _, serr := os.Stat(trimmed); serr == nil {
		bundle, err = plugin.BundleFromPath(trimmed)
	} else {
		items, _ := plugin.FetchMarket(ctx, hc, nil)
		var matched *plugin.MarketItem
		for i := range items {
			if strings.EqualFold(items[i].ID, trimmed) || strings.EqualFold(items[i].Name, trimmed) || items[i].Label == trimmed {
				matched = &items[i]
				break
			}
		}
		if matched == nil {
			fmt.Fprintf(stderr, "mydouyin plugin install: 未在插件市场或本地路径找到 %q\n", trimmed)
			return 1
		}
		bundle, err = plugin.PullMarketItem(ctx, hc, *matched)
	}
	if err != nil {
		fmt.Fprintf(stderr, "mydouyin plugin install: 拉取插件 %q 失败: %v\n", target, err)
		return 1
	}
	m, err := reg.Install(bundle)
	if err != nil {
		fmt.Fprintf(stderr, "mydouyin plugin install: 安装失败: %v\n", err)
		return 1
	}
	internPluginManifest(m)
	fmt.Fprintf(stdout, "INSTALLED %s\t%s\t%s\n", m.ID, pluginDisplayTitle(m), pluginDisplayLabel(m))
	return 0
}

func runCLIPluginRemove(reg *plugin.Registry, target string, stdout, stderr io.Writer) int {
	if reg == nil {
		fmt.Fprintln(stderr, "mydouyin plugin remove: 插件注册表未初始化")
		return 1
	}
	id := strings.TrimSpace(target)
	if _, ok := reg.Manifest(id); !ok {
		fmt.Fprintf(stderr, "mydouyin plugin remove: 未找到已安装插件 %q\n", id)
		return 1
	}
	if err := reg.Uninstall(id); err != nil {
		fmt.Fprintf(stderr, "mydouyin plugin remove: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "REMOVED %s\n", id)
	return 0
}

func runCLIPluginVerify(reg *plugin.Registry, target string, probe bool, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var instances []plugin.Instance
	var closers []plugin.Instance
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		if reg == nil {
			fmt.Fprintln(stderr, "mydouyin plugin verify: 插件注册表未初始化")
			return 1
		}
		for _, m := range reg.Manifests() {
			inst, err := reg.Open(m.ID)
			if err != nil {
				fmt.Fprintf(stderr, "FAIL %s: %v\n", m.ID, err)
				return 1
			}
			instances = append(instances, inst)
		}
	} else if info, err := os.Stat(trimmed); err == nil && info.IsDir() {
		inst, lerr := plugin.LoadDir(trimmed, plugin.RuntimeConfig{})
		if lerr != nil {
			fmt.Fprintf(stderr, "mydouyin plugin verify: 加载插件目录 %q 失败: %v\n", trimmed, lerr)
			return 1
		}
		instances = append(instances, inst)
		closers = append(closers, inst)
	} else {
		if reg == nil {
			fmt.Fprintf(stderr, "mydouyin plugin verify: 未找到插件 %q\n", trimmed)
			return 1
		}
		m, ok := reg.Manifest(trimmed)
		if !ok {
			m, ok = reg.FindByAlias(trimmed)
		}
		if !ok {
			fmt.Fprintf(stderr, "mydouyin plugin verify: 未找到插件或目录 %q\n", trimmed)
			return 1
		}
		inst, oerr := reg.Open(m.ID)
		if oerr != nil {
			fmt.Fprintf(stderr, "mydouyin plugin verify: 启动插件 %q 失败: %v\n", m.ID, oerr)
			return 1
		}
		instances = append(instances, inst)
	}

	if len(instances) == 0 {
		fmt.Fprintln(stderr, "mydouyin plugin verify: 没有可校验的插件")
		return 1
	}

	exitCode := 0
	for _, inst := range instances {
		rep := plugin.Verify(ctx, inst, probe)
		status := "PASS"
		if !rep.OK {
			status = "FAIL"
			exitCode = 1
		}
		fmt.Fprintf(stdout, "%s %s\n", status, rep.PluginID)
		for _, st := range rep.Steps {
			stepStatus := "OK"
			if !st.OK {
				stepStatus = "FAIL"
			}
			detail := st.Detail
			if st.Error != "" {
				if detail != "" {
					detail += ": " + st.Error
				} else {
					detail = st.Error
				}
			}
			fmt.Fprintf(stdout, "  [%s] %s (%dms) %s\n", stepStatus, st.Name, st.DurationMs, detail)
		}
	}
	return exitCode
}

// ParseCLI parses os.Args[1:] into a validated CLICommand while quietly
// dropping OS launcher noise (macOS -psn_*, -NS*, -Apple*, Go -test.*) and
// internal update-relaunch flags (--resume=...).
func ParseCLI(args []string) (CLICommand, error) {
	return ParseCLIWithRegistry(args, defaultPluginReg)
}

// ParseCLIWithRegistry parses args resolving plugin IDs and aliases against reg.
func ParseCLIWithRegistry(args []string, reg *plugin.Registry) (CLICommand, error) {
	clean := filterSystemArgs(args)
	if len(clean) == 0 {
		return CLICommand{Kind: cliKindNone}, nil
	}
	sub := clean[0]
	rest := clean[1:]
	lower := strings.ToLower(sub)

	switch lower {
	case "-h", "--help", "help":
		return CLICommand{Kind: cliKindHelp}, nil
	case "-v", "--version", "version":
		return CLICommand{Kind: cliKindVersion}, nil
	case "plugin", "plugins":
		return parseCLIPluginArgs(rest)
	case "--new-window", "--secondary":
		return parseCLISecondaryArgs(rest, reg)
	case "-m", "--mode":
		if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
			return CLICommand{}, errors.New("--mode 需要指定模式或插件名称")
		}
		if rest[0] == "-h" || rest[0] == "--help" {
			return CLICommand{Kind: cliKindHelp}, nil
		}
		mode, ok := parseCLIModeWithRegistry(strings.ToLower(strings.TrimSpace(rest[0])), reg)
		if !ok {
			return CLICommand{}, fmt.Errorf("未知模式或插件: %s", rest[0])
		}
		return parseCLIModeArgs(mode, rest[1:])
	}
	if rawMode, ok := strings.CutPrefix(sub, "--mode="); ok {
		rawMode = strings.TrimSpace(rawMode)
		if rawMode == "" {
			return CLICommand{}, errors.New("--mode 需要指定模式或插件名称")
		}
		mode, ok := parseCLIModeWithRegistry(strings.ToLower(rawMode), reg)
		if !ok {
			return CLICommand{}, fmt.Errorf("未知模式或插件: %s", rawMode)
		}
		return parseCLIModeArgs(mode, rest)
	}
	if rawMode, ok := strings.CutPrefix(sub, "-m="); ok {
		rawMode = strings.TrimSpace(rawMode)
		if rawMode == "" {
			return CLICommand{}, errors.New("-m 需要指定模式或插件名称")
		}
		mode, ok := parseCLIModeWithRegistry(strings.ToLower(rawMode), reg)
		if !ok {
			return CLICommand{}, fmt.Errorf("未知模式或插件: %s", rawMode)
		}
		return parseCLIModeArgs(mode, rest)
	}
	for _, prefix := range []string{"--new-window=", "--secondary="} {
		if rawMode, ok := strings.CutPrefix(lower, prefix); ok {
			rawOriginal := strings.TrimSpace(sub[len(prefix):])
			if rawMode = strings.TrimSpace(rawMode); rawMode == "" {
				return CLICommand{}, fmt.Errorf("%s 需要指定模式或插件名称", strings.TrimSuffix(prefix, "="))
			}
			return parseCLISecondaryArgs(append([]string{rawOriginal}, rest...), reg)
		}
	}

	if ctrl, ok := parseCLIControl(lower); ok {
		return parseCLIControlArgs(ctrl, rest)
	}
	if lower == "search" || lower == "/search" || lower == "hub" || lower == "/hub" {
		return parseCLIHubSearchArgs(rest)
	}
	if mode, ok := parseCLIModeWithRegistry(lower, reg); ok {
		return parseCLIModeArgs(mode, rest)
	}

	if strings.HasPrefix(sub, "-") {
		return CLICommand{}, fmt.Errorf("未知选项: %s", sub)
	}
	return CLICommand{}, fmt.Errorf("未知命令: %s", sub)
}

func parseCLIPluginArgs(rest []string) (CLICommand, error) {
	if len(rest) == 0 {
		return CLICommand{Kind: cliKindPluginList}, nil
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
	switch sub {
	case "-h", "--help", "help":
		return CLICommand{Kind: cliKindHelp}, nil
	case "list", "ls":
		for _, tok := range rest[1:] {
			if tok == "-h" || tok == "--help" {
				return CLICommand{Kind: cliKindHelp}, nil
			}
			return CLICommand{}, fmt.Errorf("plugin list 不接受额外参数: %s", tok)
		}
		return CLICommand{Kind: cliKindPluginList}, nil
	case "verify", "check":
		cmd := CLICommand{Kind: cliKindPluginVerify}
		for _, tok := range rest[1:] {
			switch tok {
			case "-h", "--help":
				return CLICommand{Kind: cliKindHelp}, nil
			case "--probe", "--network":
				cmd.PluginProbe = true
			default:
				if strings.HasPrefix(tok, "-") {
					return CLICommand{}, fmt.Errorf("未知选项: %s", tok)
				}
				if cmd.PluginTarget != "" {
					return CLICommand{}, fmt.Errorf("plugin verify 只接受单个插件 ID 或目录: %s", tok)
				}
				cmd.PluginTarget = tok
			}
		}
		return cmd, nil
	case "market", "store":
		for _, tok := range rest[1:] {
			if tok == "-h" || tok == "--help" {
				return CLICommand{Kind: cliKindHelp}, nil
			}
			return CLICommand{}, fmt.Errorf("plugin market 不接受额外参数: %s", tok)
		}
		return CLICommand{Kind: cliKindPluginMarket}, nil
	case "install", "add", "pull":
		if len(rest[1:]) != 1 || strings.TrimSpace(rest[1]) == "" {
			return CLICommand{}, errors.New("plugin install 需要指定插件 ID、远程 URL 或本地路径")
		}
		if rest[1] == "-h" || rest[1] == "--help" {
			return CLICommand{Kind: cliKindHelp}, nil
		}
		return CLICommand{Kind: cliKindPluginInstall, PluginTarget: rest[1]}, nil
	case "remove", "rm", "uninstall":
		if len(rest[1:]) != 1 || strings.TrimSpace(rest[1]) == "" {
			return CLICommand{}, errors.New("plugin remove 需要指定要卸载的插件 ID")
		}
		if rest[1] == "-h" || rest[1] == "--help" {
			return CLICommand{Kind: cliKindHelp}, nil
		}
		return CLICommand{Kind: cliKindPluginRemove, PluginTarget: rest[1]}, nil
	default:
		return CLICommand{}, fmt.Errorf("未知 plugin 子命令: %s（支持 market、list、install、remove、verify）", rest[0])
	}
}

func filterSystemArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "" {
			continue
		}
		if strings.HasPrefix(arg, "-psn_") ||
			strings.HasPrefix(arg, "-test.") ||
			strings.HasPrefix(arg, resumeFlag) {
			continue
		}
		// macOS LaunchServices / AppKit injects paired defaults such as
		// -NSDocumentRevisionsDebugMode YES or -AppleLanguages (zh-Hans).
		if strings.HasPrefix(arg, "-NS") || strings.HasPrefix(arg, "-Apple") {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
			continue
		}
		out = append(out, arg)
	}
	return out
}

func parseCLIMode(token string) (appMode, bool) {
	return parseCLIModeWithRegistry(token, defaultPluginReg)
}

func parseCLIModeWithRegistry(token string, reg *plugin.Registry) (appMode, bool) {
	key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(token, "/")))
	if key == "" {
		return modeDouyin, false
	}
	switch key {
	case "hg", "hongguo", "红果":
		return modeHongguo, true
	case "dy", "douyin", "mydouyin", "抖音":
		return modeDouyin, true
	case "tt", "tiktok":
		return modeTikTok, true
	case "bili", "bilibili", "b站":
		return modeBili, true
	case "yt", "youtube":
		return modeYouTube, true
	case "rr", "renren", "rrtv", "rrsp", "人人":
		return modeRenren, true
	case "tv", "mytv", "tvbox":
		return modeTVBox, true
	case "fq", "fanqie", "novel", "myfanqie", "番茄":
		return modeFanqie, true
	case "live", "mylive", "livehub", "直播":
		return modeLive, true
	case "xm", "xmly", "ximalaya", "myximalaya", "喜马拉雅":
		return modeXimalaya, true
	}
	key = legacyModeName(key)
	if reg != nil {
		if m, ok := reg.FindByAlias(key); ok {
			internPluginManifest(m)
			return pluginMode(m.ID), true
		}
		return modeDouyin, false
	}
	if defaultPluginReg != nil {
		if m, ok := defaultPluginReg.FindByAlias(key); ok {
			internPluginManifest(m)
			return pluginMode(m.ID), true
		}
	}
	return modeDouyin, false
}

func parseCLIControl(token string) (cliControl, bool) {
	switch strings.TrimPrefix(token, "/") {
	case "toggle", "playpause", "play-pause":
		return cliControlToggle, true
	case "pause":
		return cliControlPause, true
	case "next":
		return cliControlNext, true
	case "prev", "previous":
		return cliControlPrev, true
	case "mute":
		return cliControlMute, true
	default:
		return 0, false
	}
}

func parseCLIControlArgs(ctrl cliControl, rest []string) (CLICommand, error) {
	for _, tok := range rest {
		if tok == "-h" || tok == "--help" {
			return CLICommand{Kind: cliKindHelp}, nil
		}
		return CLICommand{}, fmt.Errorf("播放控制命令不接受额外参数: %s", tok)
	}
	return CLICommand{Kind: cliKindControl, Control: ctrl}, nil
}

func parseCLIHubSearchArgs(rest []string) (CLICommand, error) {
	var words []string
	afterDash := false
	for _, tok := range rest {
		if !afterDash {
			if tok == "--" {
				afterDash = true
				continue
			}
			if tok == "-h" || tok == "--help" {
				return CLICommand{Kind: cliKindHelp}, nil
			}
			if strings.HasPrefix(tok, "-") {
				return CLICommand{}, fmt.Errorf("未知选项: %s（若关键词以 - 开头，请放在 -- 之后）", tok)
			}
		}
		words = append(words, tok)
	}
	q := strings.TrimSpace(strings.Join(words, " "))
	if q == "" {
		return CLICommand{}, errors.New("search 需要提供搜索关键词")
	}
	return CLICommand{Kind: cliKindHubSearch, Query: q}, nil
}

func parseCLIModeArgs(mode appMode, rest []string) (CLICommand, error) {
	cmd := CLICommand{Kind: cliKindMode, Mode: mode}
	var words []string
	afterDash := false
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !afterDash {
			if tok == "--" {
				afterDash = true
				continue
			}
			if tok == "-h" || tok == "--help" {
				return CLICommand{Kind: cliKindHelp}, nil
			}
			if tok == "--new-window" || tok == "--secondary" {
				cmd.Kind = cliKindSecondary
				continue
			}
			if mode == modeHongguo {
				if tok == "-s" || tok == "--search" {
					cmd.SearchOnly = true
					continue
				}
				if tok == "-e" || tok == "--ep" {
					if i+1 >= len(rest) {
						return CLICommand{}, fmt.Errorf("%s 需要指定集数（如 --ep 3）", tok)
					}
					i++
					ep, err := parsePositiveEp(rest[i])
					if err != nil {
						return CLICommand{}, err
					}
					cmd.Episode = ep
					continue
				}
				if raw, ok := strings.CutPrefix(tok, "--ep="); ok {
					ep, err := parsePositiveEp(raw)
					if err != nil {
						return CLICommand{}, err
					}
					cmd.Episode = ep
					continue
				}
				if raw, ok := strings.CutPrefix(tok, "-e="); ok {
					ep, err := parsePositiveEp(raw)
					if err != nil {
						return CLICommand{}, err
					}
					cmd.Episode = ep
					continue
				}
			}
			if strings.HasPrefix(tok, "-") {
				return CLICommand{}, fmt.Errorf("未知选项: %s（若关键词以 - 开头，请放在 -- 之后）", tok)
			}
		}
		words = append(words, tok)
	}
	cmd.Query = strings.TrimSpace(strings.Join(words, " "))
	if cmd.Episode > 0 && cmd.Query == "" {
		return CLICommand{}, errors.New("--ep 需要配合剧名关键词使用")
	}
	return cmd, nil
}

func parseCLISecondaryArgs(rest []string, reg *plugin.Registry) (CLICommand, error) {
	if len(rest) == 0 {
		return CLICommand{Kind: cliKindSecondary, Mode: modeNone}, nil
	}
	first := strings.TrimSpace(rest[0])
	lower := strings.ToLower(first)
	switch lower {
	case "-h", "--help", "help":
		return CLICommand{Kind: cliKindHelp}, nil
	case "-m", "--mode":
		if len(rest) < 2 || strings.TrimSpace(rest[1]) == "" {
			return CLICommand{}, errors.New("--mode 需要指定模式或插件名称")
		}
		if rest[1] == "-h" || rest[1] == "--help" {
			return CLICommand{Kind: cliKindHelp}, nil
		}
		mode, ok := parseCLIModeWithRegistry(strings.ToLower(strings.TrimSpace(rest[1])), reg)
		if !ok {
			return CLICommand{}, fmt.Errorf("未知模式或插件: %s", rest[1])
		}
		cmd, err := parseCLIModeArgs(mode, rest[2:])
		if err != nil {
			return CLICommand{}, err
		}
		if cmd.Kind == cliKindMode {
			cmd.Kind = cliKindSecondary
		}
		return cmd, nil
	}
	if strings.HasPrefix(first, "-") {
		return CLICommand{}, fmt.Errorf("未知选项: %s", first)
	}
	mode, ok := parseCLIModeWithRegistry(lower, reg)
	if !ok {
		return CLICommand{}, fmt.Errorf("未知模式或插件: %s", first)
	}
	cmd, err := parseCLIModeArgs(mode, rest[1:])
	if err != nil {
		return CLICommand{}, err
	}
	if cmd.Kind == cliKindMode {
		cmd.Kind = cliKindSecondary
	}
	return cmd, nil
}

func stripSecondInstanceProgramArg(args []string) []string {
	if len(args) == 0 {
		return args
	}
	first := strings.TrimSpace(args[0])
	if !strings.ContainsAny(first, `/\`) && !strings.HasSuffix(strings.ToLower(first), ".exe") {
		return args
	}
	name := first
	if idx := strings.LastIndexAny(first, `/\`); idx >= 0 {
		name = first[idx+1:]
	}
	base := strings.ToLower(strings.TrimSuffix(name, ".exe"))
	if base == "mydouyin" || base == "douyin" {
		return args[1:]
	}
	return args
}

func parsePositiveEp(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("集数必须为正整数: %q", raw)
	}
	return n, nil
}

// applyLaunchCLI runs any CLI command passed to a cold-started instance after
// WhenReady initializes the window and default mode.
func (a *app) applyLaunchCLI(args []string) {
	cmd, err := ParseCLIWithRegistry(args, a.ensurePluginRegistry())
	if err != nil {
		log.Printf("cli: ignore launch args %q: %v", args, err)
		return
	}
	if cmd.Kind == cliKindNone {
		return
	}
	a.executeCLI(cmd, false)
}

// handleSecondInstance runs arguments forwarded from a second process over
// mygo's single-instance socket.
func (a *app) handleSecondInstance(args []string) {
	args = stripSecondInstanceProgramArg(args)
	cmd, err := ParseCLIWithRegistry(args, a.ensurePluginRegistry())
	if err != nil {
		log.Printf("cli: ignore second-instance args %q: %v", args, err)
		return
	}
	if cmd.Kind == cliKindNone {
		a.resumeLaunch(args)
		a.cliBringToFront()
		return
	}
	a.executeCLI(cmd, true)
}

func (a *app) executeCLI(cmd CLICommand, fromSecondInstance bool) {
	switch cmd.Kind {
	case cliKindMode:
		if fromSecondInstance {
			a.cliBringToFront()
		}
		a.cliRunMode(cmd)
		a.redraw()
	case cliKindSecondary:
		if fromSecondInstance && (a.inTray || a.bossHidden) {
			a.cliBringToFront()
		}
		a.cliRunSecondary(cmd)
		a.redraw()
	case cliKindHubSearch:
		if fromSecondInstance {
			a.cliBringToFront()
		}
		a.openHubSearch(cmd.Query)
		a.redraw()
	case cliKindControl:
		// Control commands intentionally avoid bringing the window to front so
		// terminal coding stays uninterrupted.
		a.cliRunControl(cmd.Control)
		a.redraw()
	}
}

func (a *app) cliBringToFront() {
	if a.cli.bringToFront != nil {
		a.cli.bringToFront()
		return
	}
	if a.win == nil {
		return
	}
	if a.inTray || a.bossHidden {
		a.showFromTray()
		mygo.App.Focus()
		a.win.Invalidate()
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	mygo.App.Focus()
	a.win.Focus()
	a.win.Invalidate()
}

func (a *app) cliRunSecondary(cmd CLICommand) {
	a.hubUI.open = false
	a.openSplitWindow(cmd.Mode)
	if cmd.Query == "" || !a.split.on || a.split.side == modeNone {
		return
	}
	if a.split.side == modeFanqie {
		a.fqSearch(cmd.Query)
		return
	}
	a.split.picker.open = true
	a.split.picker.mode = a.split.side
	a.split.picker.query = cmd.Query
	a.splitPickerSearch()
}

func (a *app) cliRunMode(cmd CLICommand) {
	a.hubUI.open = false
	if cmd.Query != "" {
		a.switchMainMode(cmd.Mode)
	} else if a.mode != cmd.Mode {
		a.switchMode(cmd.Mode)
	}
	switch cmd.Mode {
	case modeHongguo:
		a.cliRunHongguo(cmd)
	case modeDouyin:
		if cmd.Query != "" {
			a.search(cmd.Query)
		}
	case modeTikTok:
		if a.mode == modeTikTok && cmd.Query != "" {
			a.search(cmd.Query)
		}
	case modeBili:
		if cmd.Query != "" {
			a.biliSearch(cmd.Query)
		}
	case modeYouTube:
		if cmd.Query != "" {
			a.ytSearch(cmd.Query)
		}
	case modeRenren:
		if cmd.Query != "" {
			a.rrSearch(cmd.Query)
		}
	case modeTVBox:
		if cmd.Query != "" {
			a.tvSearch(cmd.Query)
		}
	case modeFanqie:
		if cmd.Query != "" {
			a.fqSearch(cmd.Query)
		}
	case modeLive:
		if cmd.Query != "" {
			if parsed := livepkg.ParseInput(cmd.Query, ""); parsed.OK || parsed.NeedsShortResolve {
				a.liveHubSearchNative(cmd.Query)
			} else {
				a.liveRunSearch(cmd.Query)
			}
		}
	case modeXimalaya:
		if cmd.Query != "" {
			a.xmSearch(cmd.Query)
		}
	default:
		if cmd.Mode.isPlugin() && cmd.Query != "" {
			a.pluginSearch(a.resolvePluginID(cmd.Mode), cmd.Query)
		}
	}
}

func (a *app) cliRunHongguo(cmd CLICommand) {
	h := a.ensureHG()
	if cmd.Query == "" {
		return
	}
	a.cli.hgPlayGen++
	gen := a.cli.hgPlayGen
	if top := h.top(); top != nil && top.kind == hgPagePlayer {
		a.hgPop()
	}
	a.hgSearch(cmd.Query)
	if cmd.SearchOnly {
		return
	}
	searchPage := h.top()
	if searchPage == nil || searchPage.kind != hgPageSearch {
		return
	}
	a.cliHGAutoPlay(h, searchPage, cmd.Query, cmd.Episode, gen)
}

func (a *app) cliHGAutoPlay(h *hgApp, searchPage *hgPage, query string, ep int, gen int) {
	if h == nil || searchPage == nil {
		return
	}
	svc := h.svc
	// Reuse already loaded search results when the same query is on top.
	if searchPage.search != nil {
		if list := searchPage.search.active(); list != nil && list.loaded && len(list.items) > 0 {
			first := list.items[0]
			if ep <= 0 || svc == nil || first.ID == "" {
				a.hgOpenPlayer(first, nil, 0)
				return
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
				eps, err := svc.ListEpisodes(ctx, first.ID)
				cancel()
				a.post(func() {
					if a.cli.hgPlayGen != gen || a.mode != modeHongguo || a.hg != h || h.top() != searchPage {
						return
					}
					if err == nil && len(eps) > 0 {
						a.hgOpenPlayer(first, eps, ep-1)
					} else {
						a.hgOpenPlayer(first, nil, 0)
					}
					a.redraw()
				})
			}()
			return
		}
	}
	if svc == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
		defer cancel()
		page, err := svc.Search(ctx, query, "", hg.SearchAll)
		if err != nil || len(page.Items) == 0 {
			return
		}
		first := page.Items[0]
		var eps []hg.Episode
		if ep > 0 && first.ID != "" {
			if list, err := svc.ListEpisodes(ctx, first.ID); err == nil && len(list) > 0 {
				eps = list
			}
		}
		a.post(func() {
			if a.cli.hgPlayGen != gen || a.mode != modeHongguo || a.hg != h || h.top() != searchPage {
				return
			}
			if ep > 0 && len(eps) > 0 {
				a.hgOpenPlayer(first, eps, ep-1)
			} else {
				a.hgOpenPlayer(first, nil, 0)
			}
			a.redraw()
		})
	}()
}

func (a *app) cliRunControl(ctrl cliControl) {
	switch ctrl {
	case cliControlToggle:
		if toggle := a.playPause(false, false); toggle != nil {
			toggle()
		}
	case cliControlPause:
		a.cliPause()
	case cliControlNext:
		a.cliStep(1)
	case cliControlPrev:
		a.cliStep(-1)
	case cliControlMute:
		a.cliMute()
	}
}

func (a *app) cliPause() {
	if a.pausePlayback() != nil {
		return
	}
	if a.mode == modeLive && a.livePlaying() && a.ml != nil {
		slotIdx := a.ml.focusedPlaySlot()
		if slotIdx >= 0 && slotIdx < len(a.ml.cells) && !a.ml.cells[slotIdx].paused {
			a.liveToggleCellPlay(slotIdx)
		}
	}
}

func (a *app) cliStep(delta int) {
	switch {
	case a.isShortVideo():
		if p := a.cur(); p != nil && p.plays() {
			a.stepVideo(p, delta, a.clockNow())
		}
	case a.hgPlaying():
		a.hg.player.lastNav = time.Time{}
		a.hgStepEpisode(delta)
	case a.biliPlaying():
		a.biliStepPart(delta)
	case a.rrPlaying():
		a.rrStepEpisode(delta)
	case a.tvPlaying():
		a.tvStepEpisode(delta)
	case a.pluginPlaying():
		a.pluginStepEpisode(delta)
	case a.mode == modeLive && a.livePlaying():
		a.liveStepPip(delta)
	case a.mode == modeXimalaya && a.xmPlaying():
		a.xmStepTrack(delta)
	}
}

func (a *app) cliMute() {
	if a.mode == modeLive && a.livePlaying() {
		a.liveToggleFocusedMute()
		return
	}
	a.setVolume(a.volume, !a.muted)
}
