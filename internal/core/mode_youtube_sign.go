package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"

	"douyin/internal/companion"
	"douyin/internal/yt"
)

// ytSigner prefers a paired desktop. On the TV, moejs runs the player and
// the WebView supplies only the browser environment BotGuard needs.
type ytSigner struct {
	e     *env
	local *ytLocalSigner
}

func newYTSigner(e *env, svc yt.Service) *ytSigner {
	return &ytSigner{e: e, local: &ytLocalSigner{e: e, svc: svc}}
}

func errNoYTSigner() *Error {
	return ErrNeedCompanion("YouTube 播放需要网页签名：请在电脑上打开 MyDouyin 的「客厅伴侣服务」并配对，或使用带 WebView 的电视系统后重试")
}

// prepare gives ws's SABR URL with its n solved and a poToken for its video.
func (s *ytSigner) prepare(ctx context.Context, ws *yt.WatchSession) (string, []byte, error) {
	if o := s.e.companion(); o != nil {
		req := YTPrepare{VideoID: ws.VideoID, ServerABRURL: ws.ServerABRURL, PlayerJSURL: ws.PlayerJSURL}
		if ws.BgChallenge != nil {
			req.BgChallenge, req.YTCfgRaw = (*companion.YTBgChallenge)(ws.BgChallenge), ws.YTCfgRaw
		}
		r, err := o.YTPrepare(ctx, req)
		if err == nil {
			if ws.BgChallenge != nil {
				s.local.mu.Lock()
				s.local.bgCh, s.local.bgCfg = ws.BgChallenge, ws.YTCfgRaw
				s.local.mu.Unlock()
			}
			u := r.SolvedURL
			if u == "" {
				u = ws.ServerABRURL
			}
			return u, r.PoToken, nil
		}
		if !s.e.bridge.Connected() {
			return "", nil, err
		}
	}
	if s.e.bridge.Connected() {
		return s.local.prepare(ctx, ws)
	}
	return "", nil, errNoYTSigner()
}

// mintPo renews the video's proof after SABR rejects it (status 3).
func (s *ytSigner) mintPo(ctx context.Context, videoID string) ([]byte, error) {
	if o := s.e.companion(); o != nil {
		r, err := o.YTPrepare(ctx, YTPrepare{VideoID: videoID})
		if err == nil && len(r.PoToken) > 0 {
			return r.PoToken, nil
		}
		if err == nil {
			err = errors.New("伴侣没有返回播放凭据")
		}
		if !s.e.bridge.Connected() {
			return nil, err
		}
	}
	if s.e.bridge.Connected() {
		return s.local.mintPo(ctx, videoID)
	}
	return nil, errNoYTSigner()
}

// solveN solves an n parameter a SABR redirect brings, by jsURL's player.
func (s *ytSigner) solveN(ctx context.Context, jsURL, origN string) (string, error) {
	if origN == "" || jsURL == "" {
		return origN, nil
	}
	if o := s.e.companion(); o != nil {
		r, err := o.YTPrepare(ctx, YTPrepare{PlayerJSURL: jsURL, OrigN: origN})
		if err == nil && r.SolvedN != "" {
			return r.SolvedN, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, ytSignTimeout)
	defer cancel()
	s.local.mu.Lock()
	defer s.local.mu.Unlock()
	return s.local.solveNLocked(ctx, jsURL, origN)
}

// ytSignPage is the origin the TV's WebView signs in, as a blank page: the
// scripts it runs come from the core, which fetches them through its proxy.
const ytSignPage = "https://www.youtube.com/robots.txt"

// A function belongs to the runtime that compiled it. Swap them together
// when YouTube changes the player, independent of WebView page reloads.
type ytNPlayer struct {
	url string
	rt  *moejs.Runtime
	fn  moejs.Value
}

type ytLocalSigner struct {
	e   *env
	svc yt.Service

	mu        sync.Mutex // serializes runtime calls and BotGuard page updates
	player    ytNPlayer
	minterExp time.Time // when __ytMintPo's integrity token runs out
	bgCh      *yt.BotGuardChallenge
	bgCfg     string
}

// errYTPageLost is a script finding the page's functions gone: reloaded.
var errYTPageLost = errors.New("签名页面已重新载入")

const ytSignTimeout = 45 * time.Second

func (w *ytLocalSigner) prepare(ctx context.Context, ws *yt.WatchSession) (string, []byte, error) {
	if ws.ServerABRURL == "" {
		return "", nil, errors.New("缺少 SABR 流地址")
	}
	ctx, cancel := context.WithTimeout(ctx, ytSignTimeout)
	defer cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	if ws.BgChallenge != nil {
		w.bgCh, w.bgCfg = ws.BgChallenge, ws.YTCfgRaw
	}
	u, err := url.Parse(ws.ServerABRURL)
	if err != nil {
		return "", nil, err
	}
	q := u.Query()
	jsURL := ws.PlayerJSURL
	if jsURL == "" {
		jsURL = w.player.url
	}
	if origN := q.Get("n"); origN != "" && jsURL != "" {
		n, err := w.solveNLocked(ctx, jsURL, origN)
		if err != nil {
			return "", nil, fmt.Errorf("解析播放参数失败：%w", err)
		}
		q.Set("n", n)
		u.RawQuery = q.Encode()
	}
	tok, err := w.mintPoLocked(ctx, ws.VideoID, false)
	if err != nil {
		return "", nil, fmt.Errorf("生成播放凭据失败：%w", err)
	}
	return u.String(), tok, nil
}

func (w *ytLocalSigner) mintPo(ctx context.Context, videoID string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ytSignTimeout)
	defer cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	// The server rejected this minter's proof before its advertised expiry.
	w.minterExp = time.Time{}
	return w.mintPoLocked(ctx, videoID, true)
}

func (w *ytLocalSigner) mintPoLocked(ctx context.Context, videoID string, refresh bool) ([]byte, error) {
	var err error
	for attempt := range 2 {
		if err = w.attestLocked(ctx, refresh && attempt == 0); err != nil {
			return nil, err
		}
		var tok []byte
		if tok, err = w.mintLocked(ctx, videoID); err == nil {
			return tok, nil
		}
		w.minterExp = time.Time{}
	}
	return nil, err
}

func (w *ytLocalSigner) solveNLocked(ctx context.Context, jsURL, origN string) (string, error) {
	if w.player.url != jsURL {
		if err := w.loadSignerLocked(ctx, jsURL); err != nil {
			return "", err
		}
	}
	var solved string
	err := w.player.rt.RunContext(ctx, func(rt *moejs.Runtime) error {
		n, err := rt.CallFunction(w.player.fn, moejs.Undefined(), moejs.String(origN))
		if err != nil {
			return err
		}
		if n.IsString() {
			solved = n.AsString().GoString()
		}
		return nil
	})
	if err != nil {
		w.player = ytNPlayer{} // an interrupted runtime cannot safely be reused
		return "", fmt.Errorf("求解 n 参数失败：%w", err)
	}
	if solved == "" || solved == origN {
		return "", errors.New("求解 n 参数失败")
	}
	return solved, nil
}

// eval reports synchronous errors and rejected BotGuard promises alike.
func (w *ytLocalSigner) eval(ctx context.Context, js string, out any) error {
	script := `return Promise.resolve().then(function() {
` + js + `
}).catch(function(e) {
	return { ok: false, err: String(e && e.message || e) };
});`
	r, err := bridgeEval(ctx, w.e.bridge, ytSignPage, script, true)
	if err != nil {
		return err
	}
	var st struct {
		OK      bool   `json:"ok"`
		Err     string `json:"err"`
		Missing bool   `json:"missing"`
	}
	if err := json.Unmarshal(r.Value, &st); err != nil {
		return fmt.Errorf("签名页面的回复看不懂：%w", err)
	}
	if st.Missing {
		return errYTPageLost
	}
	if !st.OK {
		return errors.New(st.Err)
	}
	if out != nil {
		return json.Unmarshal(r.Value, out)
	}
	return nil
}

func (w *ytLocalSigner) loadSignerLocked(ctx context.Context, jsURL string) error {
	code, err := w.fetchJS(ctx, jsURL)
	if err != nil {
		return fmt.Errorf("下载播放器脚本失败：%w", err)
	}
	signer, err := yt.FindPlayerSigner(code)
	if err != nil {
		return err
	}
	body, err := yt.UnwrapPlayerIIFE(code)
	if err != nil {
		return err
	}
	source := `(function(){
var loc = { hash:"", host:"www.youtube.com", hostname:"www.youtube.com", href:"https://www.youtube.com/watch?v=dQw4w9WgXcQ", origin:"https://www.youtube.com", pathname:"/watch", protocol:"https:", search:"?v=dQw4w9WgXcQ" };
globalThis.location = loc;
globalThis.window = globalThis.self = globalThis;
globalThis.document = { location: loc };
globalThis.navigator = { userAgent: "Mozilla/5.0" };
globalThis.XMLHttpRequest = function(){};
var g = {}, _yt_player = g;
try { ` + body + ` } catch (e) {}
var fn = ` + signer.Name + `;
if (typeof fn !== "function") throw new Error("签名函数没有生成");
return function(nVal) {
	` + signer.Setup + `
	var u = fn('https://youtube.com/watch?v=dQw4w9WgXcQ', 's', undefined);
	u.set('n', nVal);
	var proto = Object.getPrototypeOf(u);
	var keys = Object.keys(proto).concat(Object.getOwnPropertyNames(proto));
	for (var i = 0; i < keys.length; i++) {
		var k = keys[i];
		if (['constructor','set','get','clone'].indexOf(k) === -1) { u[k](); break; }
	}
	return u.get('n');
};
})()`
	script, err := moejs.CompileScriptWith("base.js", source, moejs.CompileOptions{Context: ctx})
	if err != nil {
		return fmt.Errorf("编译 base.js 签名器失败：%w", err)
	}
	// Closure Library installs Symbol.dispose on the player's own builtins.
	rt := moejs.NewRuntime(moejs.Options{MutableIntrinsics: true})
	var fn moejs.Value
	err = rt.RunContext(ctx, func(rt *moejs.Runtime) error {
		var err error
		fn, err = rt.RunScript(script)
		return err
	})
	if err != nil {
		return fmt.Errorf("初始化 base.js 签名器失败：%w", err)
	}
	w.player = ytNPlayer{url: jsURL, rt: rt, fn: fn}
	if sts := yt.ExtractSTS(code); sts > 0 {
		w.svc.SetSigning(jsURL, sts)
	}
	return nil
}

// attestLocked readies window.__ytMintPo unless its token is still good:
// BotGuard's snapshot in the page, its integrity token from YouTube in Go.
func (w *ytLocalSigner) attestLocked(ctx context.Context, refresh bool) error {
	if time.Now().Before(w.minterExp) {
		return nil
	}
	if refresh || w.bgCh == nil {
		if hs, err := w.svc.HomeSigning(ctx); err == nil && hs.BgChallenge != nil {
			w.bgCh, w.bgCfg = hs.BgChallenge, hs.YTCfgRaw
		}
	}
	ch := w.bgCh
	if ch == nil {
		var err error
		if ch, err = w.svc.WaaCreate(ctx); err != nil {
			return err
		}
	}
	interp := ch.InterpreterJS
	if interp == "" && ch.InterpreterURL != "" {
		var err error
		if interp, err = w.fetchJS(ctx, ch.InterpreterURL); err != nil {
			return fmt.Errorf("下载 BotGuard 脚本失败：%w", err)
		}
	}
	if interp == "" {
		return errors.New("BotGuard 脚本为空")
	}
	cfg := w.bgCfg
	if strings.TrimSpace(cfg) == "" {
		cfg = "{}"
	}
	args, _ := json.Marshal(map[string]string{"interpJS": interp, "program": ch.Program, "globalName": ch.GlobalName, "ytCfg": cfg})
	var snap struct {
		BGResp string `json:"bgResp"`
		UA     string `json:"ua"`
	}
	err := w.eval(ctx, `// yt-sign:snap
var args = `+string(args)+`;
try { window.yt = { config_: JSON.parse(args.ytCfg) }; } catch (e) {}
if (!window[args.globalName]) (0, eval)(args.interpJS);
var vm = window[args.globalName];
if (!vm || typeof vm.a !== "function") throw new Error("BotGuard VM unavailable");
var signalOut = [];
return new Promise(function(resolve, reject) {
	var tm = setTimeout(function() { reject(new Error("BotGuard init timeout")); }, 6000);
	vm.a(args.program, function(snap) { clearTimeout(tm); resolve(snap); }, true, undefined, function() {}, [[], []], undefined, false, undefined);
}).then(function(snap) {
	if (!snap) throw new Error("asyncSnapshotFunction missing");
	return new Promise(function(resolve, reject) {
		var tm = setTimeout(function() { reject(new Error("BotGuard snapshot timeout")); }, 6000);
		snap(function(r) { clearTimeout(tm); resolve(r); }, [undefined, undefined, signalOut, undefined]);
	});
}).then(function(bgResp) {
	window.__ytBgSignalOut = signalOut;
	return { ok: true, bgResp: bgResp, ua: navigator.userAgent };
});`, &snap)
	if err != nil {
		return fmt.Errorf("BotGuard 快照失败：%w", err)
	}
	it, ttlSecs, err := w.svc.WaaGenerateIT(ctx, snap.BGResp, snap.UA)
	if err != nil {
		return err
	}
	itArg, _ := json.Marshal(it)
	err = w.eval(ctx, `// yt-sign:minter
var getMinter = window.__ytBgSignalOut && window.__ytBgSignalOut[0];
if (typeof getMinter !== "function") return { ok: false, missing: true };
function bytesOf(bin) {
	var bytes = new Uint8Array(bin.length);
	for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
	return bytes;
}
var b64 = `+string(itArg)+`.replace(/-/g, "+").replace(/_/g, "/");
while (b64.length % 4) b64 += "=";
return Promise.resolve(getMinter(bytesOf(atob(b64)))).then(function(mintCb) {
	if (typeof mintCb !== "function") throw new Error("mintCallback failed");
	window.__ytMintPo = function(binding) {
		var encoded = typeof TextEncoder === "function" ? new TextEncoder().encode(binding) :
			bytesOf(unescape(encodeURIComponent(binding)));
		return Promise.resolve(mintCb(encoded)).then(function(out) {
			var s = "";
			for (var i = 0; i < out.length; i++) s += String.fromCharCode(out[i]);
			return btoa(s).replace(/\+/g, "-").replace(/\//g, "_");
		});
	};
	return { ok: true };
});`, nil)
	if err != nil {
		return fmt.Errorf("WebPO Minter 初始化失败：%w", err)
	}
	ttl := time.Duration(ttlSecs) * time.Second
	if ttl > 10*time.Minute {
		ttl -= 10 * time.Minute
	}
	if w.bgCh != nil {
		w.minterExp = time.Now().Add(ttl)
	}
	return nil
}

func (w *ytLocalSigner) mintLocked(ctx context.Context, videoID string) ([]byte, error) {
	id, _ := json.Marshal(videoID)
	var out struct {
		Tok string `json:"tok"`
	}
	err := w.eval(ctx, `// yt-sign:mint
if (typeof window.__ytMintPo !== "function") return { ok: false, missing: true };
return window.__ytMintPo(`+string(id)+`).then(function(tok) { return { ok: true, tok: tok }; });`, &out)
	if err != nil {
		return nil, err
	}
	if out.Tok == "" {
		return nil, errors.New("空的 poToken")
	}
	tok, err := ytDecodeWebSafeB64(out.Tok)
	if err != nil {
		return nil, fmt.Errorf("解码播放凭据失败：%w", err)
	}
	return tok, nil
}

// fetchJS reads a player or BotGuard script, from the cache when its URL is
// one YouTube never changes the content of.
func (w *ytLocalSigner) fetchJS(ctx context.Context, rawURL string) (string, error) {
	immutable := strings.Contains(rawURL, "/s/player/") || strings.Contains(rawURL, "/js/th/")
	dir := filepath.Join(w.e.cacheDir, "yt-js")
	sum := sha256.Sum256([]byte(rawURL))
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+".js")
	if immutable && w.e.cacheDir != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b), nil
		}
	}
	text, err := w.svc.FetchText(ctx, rawURL)
	if err != nil {
		return "", err
	}
	if immutable && w.e.cacheDir != "" && text != "" && writeFileAtomic(path, []byte(text)) == nil {
		ytPruneJSCache(dir, 3)
	}
	return text, nil
}

// ytPruneJSCache keeps the keep newest scripts of dir.
func ytPruneJSCache(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !e.IsDir() && strings.HasSuffix(e.Name(), ".js") {
			files = append(files, file{filepath.Join(dir, e.Name()), info.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for i := keep; i < len(files); i++ {
		_ = os.Remove(files[i].path)
	}
}

func ytDecodeWebSafeB64(s string) ([]byte, error) {
	s = strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimSpace(s))
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}
