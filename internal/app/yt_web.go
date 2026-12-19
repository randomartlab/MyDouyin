package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/atomicfile"
	"douyin/internal/yt"
)

const (
	// ytWebOriginURL is where the hidden page is, for BotGuard: a page of
	// another origin gets YouTube's GenerateIT answering an empty
	// integrityToken (#191). LoadHTML serves the page locally at this origin.
	ytWebOriginURL    = "https://www.youtube.com/robots.txt"
	ytWebPageHTML     = "<!doctype html><title>YouTube</title>"
	ytWebIdleInYT     = 15 * time.Minute
	ytWebIdleAway     = 15 * time.Second
	ytJSCacheMaxFiles = 4
	ytSigningCacheTTL = 24 * time.Hour
)

var ytWebReadyTimeout = 15 * time.Second

type ytSigningPage interface {
	EvalContext(context.Context, string) (any, error)
}

type ytSigningView struct {
	Page    func() ytSigningPage
	Destroy func()
}

// ytWeb is an on-demand lightweight hidden WebView (WKWebView / WebView2) that
// executes two official YouTube JS workloads without bundling Node/Deno/yt-dlp:
//  1. BotGuard WebPO minter (12h integrityToken cached in page -> <2ms offline poToken minting)
//  2. player_es6 base.js URL signer (cached per jsUrl -> <1ms n-parameter solving)
//
// All HTTP fetches (watch HTML, base.js, BotGuard interpreter, WAA Create &
// GenerateIT) run in pure Go through yt.Service's netproxy so manual in-app
// proxy settings always work, and outside opMu so network latency never stalls
// concurrent video clicks.
type ytWeb struct {
	// UI-thread-only lifecycle fields (never lock opMu on the UI thread).
	a       *app
	v       *ytSigningView
	idle    *time.Timer
	idleGen int
	busy    int
	closed  bool

	// Worker-thread fields guarded by opMu (never held across w.a.call or HTTP I/O).
	opMu        sync.Mutex
	lastPage    ytSigningPage
	pageReady   bool
	minterReady bool
	minterExp   time.Time
	attesting   chan struct{}
	loadedJSURL string

	// The latest watch/home page's BotGuard challenge and ytcfg, which every
	// attestation reuses: poTokens from a WaaCreate challenge are trusted for
	// about a minute of a video only.
	bgCh  *yt.BotGuardChallenge
	bgCfg string
}

type ytSigningSnapshot struct {
	PlayerJSURL string    `json:"playerJsUrl"`
	STS         int       `json:"sts"`
	SavedAt     time.Time `json:"savedAt"`
}

func (w *ytWeb) jsCacheDir() string {
	if w.a == nil || w.a.cacheDir == "" {
		return ""
	}
	return filepath.Join(w.a.cacheDir, "yt-js")
}

func isImmutableYTJSURL(rawURL string) bool {
	return strings.Contains(rawURL, "/s/player/") || strings.Contains(rawURL, "/js/th/")
}

func ytJSCachePath(dir, rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])+".js")
}

func (w *ytWeb) hasCachedText(rawURL string) bool {
	dir := w.jsCacheDir()
	if dir == "" || !isImmutableYTJSURL(rawURL) {
		return false
	}
	st, err := os.Stat(ytJSCachePath(dir, rawURL))
	return err == nil && st.Size() > 0
}

func (w *ytWeb) fetchCachedText(ctx context.Context, svc yt.Service, rawURL string) (string, error) {
	dir := w.jsCacheDir()
	cacheable := dir != "" && isImmutableYTJSURL(rawURL)
	if cacheable {
		if b, err := os.ReadFile(ytJSCachePath(dir, rawURL)); err == nil && len(b) > 0 {
			return string(b), nil
		}
	}
	text, err := svc.FetchText(ctx, rawURL)
	if err != nil {
		return "", err
	}
	if cacheable && len(text) > 0 {
		writeYTJSCache(dir, rawURL, text)
	}
	return text, nil
}

// writeFileAtomic replaces dst, in dir, with data only the user reads.
func writeFileAtomic(dir, dst string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(dst, data, 0o600)
}

func writeYTJSCache(dir, rawURL, text string) {
	if err := writeFileAtomic(dir, ytJSCachePath(dir, rawURL), []byte(text)); err != nil {
		return
	}
	pruneYTJSCache(dir, ytJSCacheMaxFiles)
}

func pruneYTJSCache(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		mod  time.Time
	}
	var jsFiles []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		if info, err := e.Info(); err == nil {
			jsFiles = append(jsFiles, item{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
		}
	}
	if len(jsFiles) <= keep {
		return
	}
	sort.Slice(jsFiles, func(i, j int) bool { return jsFiles[i].mod.After(jsFiles[j].mod) })
	for _, old := range jsFiles[keep:] {
		_ = os.Remove(old.path)
	}
}

func (w *ytWeb) loadSigningSnapshot() ytSigningSnapshot {
	dir := w.jsCacheDir()
	if dir == "" {
		return ytSigningSnapshot{}
	}
	b, err := os.ReadFile(filepath.Join(dir, "signing.json"))
	if err != nil {
		return ytSigningSnapshot{}
	}
	var snap ytSigningSnapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return ytSigningSnapshot{}
	}
	if snap.PlayerJSURL == "" || snap.STS <= 0 || snap.SavedAt.IsZero() || time.Since(snap.SavedAt) > ytSigningCacheTTL {
		return ytSigningSnapshot{}
	}
	return snap
}

func (w *ytWeb) saveSigningSnapshot(jsURL string, sts int) {
	dir := w.jsCacheDir()
	if dir == "" || jsURL == "" || sts <= 0 {
		return
	}
	b, err := json.Marshal(ytSigningSnapshot{PlayerJSURL: jsURL, STS: sts, SavedAt: time.Now()})
	if err != nil {
		return
	}
	_ = writeFileAtomic(dir, filepath.Join(dir, "signing.json"), b)
}

func (w *ytWeb) seedSigning(svc yt.Service) {
	if svc == nil {
		return
	}
	if snap := w.loadSigningSnapshot(); snap.STS > 0 {
		svc.SetSigning(snap.PlayerJSURL, snap.STS)
	}
}

func (w *ytWeb) open() error {
	if w.closed {
		return errors.New("窗口已关闭")
	}
	defer w.touch()
	if w.v != nil {
		return nil
	}
	if w.a == nil {
		return errors.New("窗口还没打开")
	}
	pageOpts, err := w.a.overseas.pageOptions()
	if err != nil {
		log.Printf("youtube: signing with default session: %v", err)
	}
	w.v, err = newYTSigningView(w.a.win, pageOpts)
	return err
}

var newYTSigningView = func(win *mygo.Window, pageOpts mygo.PageOptions) (*ytSigningView, error) {
	if win == nil {
		return nil, errors.New("窗口还没打开")
	}
	v, err := win.NewWebView(mygo.WebViewOptions{Page: pageOpts})
	if err != nil {
		return nil, err
	}
	v.Page().SetAudioMuted(true)
	v.Page().LoadHTML(ytWebPageHTML, ytWebOriginURL)
	return &ytSigningView{Page: func() ytSigningPage { return v.Page() }, Destroy: v.Destroy}, nil
}

func (w *ytWeb) inYouTube() bool {
	return w.a != nil && (w.a.mode == modeYouTube || (w.a.split.on && w.a.split.side == modeYouTube))
}

func (w *ytWeb) idleTimeout() time.Duration {
	if w.inYouTube() {
		return ytWebIdleInYT
	}
	return ytWebIdleAway
}

func (w *ytWeb) touch() {
	w.idleGen++
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if w.v == nil || w.closed {
		return
	}
	gen := w.idleGen
	w.idle = time.AfterFunc(w.idleTimeout(), func() {
		w.a.post(func() { w.expire(gen) })
	})
}

func (w *ytWeb) expire(gen int) {
	if gen != w.idleGen || w.v == nil {
		return
	}
	if w.busy > 0 || (w.inYouTube() && w.a.yt != nil && w.a.yt.player != nil) {
		w.touch()
		return
	}
	w.destroy()
}

func (w *ytWeb) destroy() {
	if w.v != nil {
		w.v.Destroy()
		w.v = nil
	}
	w.touch()
}

func (w *ytWeb) warmIdle() bool {
	return w.v != nil && !w.closed && w.busy == 0 && !(w.inYouTube() && w.a != nil && w.a.yt != nil && w.a.yt.player != nil)
}

func (w *ytWeb) use() func() {
	w.a.call(func() { w.busy++; w.touch() })
	return func() {
		w.a.call(func() {
			w.busy--
			w.touch()
		})
	}
}

func (w *ytWeb) ensurePage(ctx context.Context) (ytSigningPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var p ytSigningPage
	var err error
	w.a.call(func() {
		if w.v == nil {
			err = w.open()
		}
		if err == nil {
			w.touch()
			p = w.v.Page()
		}
	})
	if err != nil {
		return nil, err
	}

	w.opMu.Lock()
	if p != w.lastPage {
		w.lastPage = p
		w.pageReady = false
		w.minterReady = false
		w.minterExp = time.Time{}
		w.loadedJSURL = ""
	}
	ready := w.pageReady
	w.opMu.Unlock()
	if ready {
		return p, nil
	}

	readyCtx, cancel := context.WithTimeout(ctx, ytWebReadyTimeout)
	defer cancel()
	for {
		// A new WebView's about:blank is already complete: wait for
		// ytWebPageHTML to commit, or the signer and BotGuard land in a
		// window it replaces.
		st, evalErr := p.EvalContext(readyCtx, `return (location.origin === "https://www.youtube.com" && document.readyState === "complete") ? "ready" : "wait"`)
		w.opMu.Lock()
		if w.lastPage == p && evalErr == nil && st == "ready" {
			w.pageReady = true
		}
		ready = w.lastPage == p && w.pageReady
		w.opMu.Unlock()
		if ready {
			return p, nil
		}
		select {
		case <-readyCtx.Done():
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			w.a.call(func() {
				if w.v != nil && w.v.Page() == p {
					w.destroy()
				}
			})
			return nil, errors.New("YouTube 后台签名环境初始化超时")
		case <-time.After(40 * time.Millisecond):
		}
	}
}

// PrepareSABR solves the n-parameter on ws.ServerABRURL (if present) and mints
// a video-bound BotGuard WebPO token for ws.VideoID.
func (w *ytWeb) PrepareSABR(ctx context.Context, svc yt.Service, ws *yt.WatchSession) (solvedURL string, poToken []byte, err error) {
	if ws == nil || ws.ServerABRURL == "" {
		return "", nil, errors.New("缺少 SABR 流地址")
	}
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return "", nil, err
	}

	if ws.BgChallenge != nil {
		w.opMu.Lock()
		w.bgCh, w.bgCfg = ws.BgChallenge, ws.YTCfgRaw
		w.opMu.Unlock()
	}

	solvedURL = ws.ServerABRURL
	var uObj *url.URL
	var origN, jsURL string
	if parsed, uerr := url.Parse(ws.ServerABRURL); uerr == nil {
		uObj = parsed
		origN = parsed.Query().Get("n")
		jsURL = ws.PlayerJSURL
		if jsURL == "" {
			w.opMu.Lock()
			jsURL = w.loadedJSURL
			w.opMu.Unlock()
		}
	}
	needN := origN != "" && jsURL != ""

	var (
		wg      sync.WaitGroup
		signErr error
		attErr  error
	)
	if needN {
		wg.Add(1)
		go func() {
			defer wg.Done()
			signErr = w.loadSigner(ctx, p, svc, jsURL)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		attErr = w.attest(ctx, p, svc, false)
	}()
	wg.Wait()
	if signErr != nil {
		return "", nil, fmt.Errorf("解析播放参数失败：%w", signErr)
	}
	if attErr != nil {
		return "", nil, fmt.Errorf("生成播放凭据失败：%w", attErr)
	}

	newN, tok, err := w.solveAndMint(ctx, p, origN, needN, ws.VideoID)
	if err != nil {
		w.opMu.Lock()
		w.pageReady = false
		if needN {
			w.loadedJSURL = ""
		}
		w.minterReady = false
		w.opMu.Unlock()
		if p, err = w.ensurePage(ctx); err != nil {
			return "", nil, err
		}
		if needN {
			if serr := w.loadSigner(ctx, p, svc, jsURL); serr != nil {
				return "", nil, fmt.Errorf("解析播放参数失败：%w", serr)
			}
		}
		if aerr := w.attest(ctx, p, svc, false); aerr != nil {
			return "", nil, fmt.Errorf("生成播放凭据失败：%w", aerr)
		}
		newN, tok, err = w.solveAndMint(ctx, p, origN, needN, ws.VideoID)
		if err != nil {
			return "", nil, err
		}
	}

	if needN && (newN == "" || newN == origN) {
		// Retry once with a fresh base.js compilation if the cached solver returned n unchanged.
		w.opMu.Lock()
		w.loadedJSURL = ""
		w.opMu.Unlock()
		if serr := w.loadSigner(ctx, p, svc, jsURL); serr != nil {
			return "", nil, fmt.Errorf("解析播放参数失败：%w", serr)
		}
		var serr error
		newN, serr = w.evalSolveN(ctx, p, origN)
		if serr != nil {
			return "", nil, fmt.Errorf("解析播放参数失败：%w", serr)
		}
	}

	if needN && newN != "" && newN != origN && uObj != nil {
		q := uObj.Query()
		q.Set("n", newN)
		uObj.RawQuery = q.Encode()
		solvedURL = uObj.String()
	}
	return solvedURL, tok, nil
}

func (w *ytWeb) solveAndMint(ctx context.Context, p ytSigningPage, origN string, wantN bool, videoID string) (string, []byte, error) {
	argsJSON, _ := json.Marshal(struct {
		OrigN   string `json:"origN"`
		WantN   bool   `json:"wantN"`
		VideoID string `json:"videoID"`
	}{OrigN: origN, WantN: wantN, VideoID: videoID})

	js := fmt.Sprintf(`return JSON.stringify(await (async () => {
		const a = %s;
		let n = "";
		if (a.wantN) {
			if (typeof window.__ytSolveN !== "function") throw new Error("solver missing");
			n = String(window.__ytSolveN(a.origN) || "");
		}
		if (typeof window.__ytMintPo !== "function") throw new Error("minter not ready");
		const tok = await window.__ytMintPo(a.videoID);
		return { ok: true, n, tok };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(argsJSON))

	w.opMu.Lock()
	raw, err := p.EvalContext(ctx, js)
	w.opMu.Unlock()
	if err != nil {
		return "", nil, err
	}
	var out struct {
		OK  bool   `json:"ok"`
		N   string `json:"n"`
		Tok string `json:"tok"`
		Err string `json:"err"`
	}
	if s, ok := raw.(string); !ok || json.Unmarshal([]byte(s), &out) != nil || !out.OK || out.Tok == "" {
		return "", nil, fmt.Errorf("生成播放凭据失败：%s", out.Err)
	}
	tok, err := decodeWebSafeB64(out.Tok)
	if err != nil {
		return "", nil, fmt.Errorf("解码播放凭据失败：%w", err)
	}
	return out.N, tok, nil
}

// ytPrewarm, on entering MyYouTube, gets playback signing ready before the
// first video asks for it (1.3 to 2.6 s of its opening, measured 2026-11-30).
func (a *app) ytPrewarm() {
	if a.win == nil || a.yt == nil || a.prepareYTSABR != nil {
		return
	}
	svc := a.yt.svc
	a.ytWeb.open() // here on the UI thread, as a WebView must be
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.ytWeb.Prewarm(ctx, svc); err != nil {
			log.Printf("youtube: prewarm: %v", err)
		}
	}()
}

func (w *ytWeb) isWarm(jsURL string) bool {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	return w.pageReady && w.minterReady && time.Now().Before(w.minterExp) && (jsURL == "" || w.loadedJSURL == jsURL)
}

// Prewarm readies the n-parameter solver and the BotGuard minter from the home
// page before the first video click.
func (w *ytWeb) Prewarm(ctx context.Context, svc yt.Service) error {
	defer w.use()()

	type homeRes struct {
		signing yt.PageSigning
		err     error
	}
	homeCh := make(chan homeRes, 1)
	go func() {
		s, err := svc.HomeSigning(ctx)
		homeCh <- homeRes{signing: s, err: err}
	}()

	p, pErr := w.ensurePage(ctx)
	if pErr == nil {
		if snap := w.loadSigningSnapshot(); snap.PlayerJSURL != "" && w.hasCachedText(snap.PlayerJSURL) {
			_ = w.loadSigner(ctx, p, svc, snap.PlayerJSURL)
		}
	}

	hr := <-homeCh
	if hr.err != nil {
		return hr.err
	}
	if pErr != nil {
		var err error
		p, err = w.ensurePage(ctx)
		if err != nil {
			return err
		}
	}

	signing := hr.signing
	w.opMu.Lock()
	if w.bgCh == nil && signing.BgChallenge != nil {
		w.bgCh, w.bgCfg = signing.BgChallenge, signing.YTCfgRaw
	}
	hasBG := w.bgCh != nil
	needSigner := signing.PlayerJSURL != "" && w.loadedJSURL != signing.PlayerJSURL
	w.opMu.Unlock()

	var (
		wg      sync.WaitGroup
		signErr error
		attErr  error
	)
	if needSigner {
		wg.Add(1)
		go func() {
			defer wg.Done()
			signErr = w.loadSigner(ctx, p, svc, signing.PlayerJSURL)
		}()
	}
	if hasBG {
		wg.Add(1)
		go func() {
			defer wg.Done()
			attErr = w.attest(ctx, p, svc, false)
		}()
	} else {
		// WaaCreate's challenge would leave the first video a minute's tokens.
		attErr = errors.New("首页没有 BotGuard 验证题")
	}
	wg.Wait()
	if signErr != nil {
		return signErr
	}
	return attErr
}

// SolveN deciphers a SABR URL n-parameter using the cached player_es6 base.js
// signer (used if YouTube issues a SABR_REDIRECT with a fresh n challenge).
func (w *ytWeb) SolveN(ctx context.Context, svc yt.Service, jsURL, origN string) (string, error) {
	if origN == "" || jsURL == "" {
		return origN, nil
	}
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return "", err
	}
	if err := w.loadSigner(ctx, p, svc, jsURL); err != nil {
		return "", err
	}
	return w.evalSolveN(ctx, p, origN)
}

// MintPoToken renews the page challenge and minter after SABR rejects a proof.
func (w *ytWeb) MintPoToken(ctx context.Context, svc yt.Service, videoID string) ([]byte, error) {
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return nil, err
	}
	if err := w.attest(ctx, p, svc, true); err != nil {
		return nil, err
	}
	_, tok, err := w.solveAndMint(ctx, p, "", false, videoID)
	if err != nil {
		w.opMu.Lock()
		w.minterReady = false
		w.opMu.Unlock()
		return nil, err
	}
	return tok, nil
}

// attest runs BotGuard for a long-lived integrity token outside opMu,
// deduplicating concurrent callers via w.attesting.
func (w *ytWeb) attest(ctx context.Context, p ytSigningPage, svc yt.Service, force bool) error {
	for {
		w.opMu.Lock()
		if !force && w.minterReady && time.Now().Before(w.minterExp) {
			w.opMu.Unlock()
			return nil
		}
		if ch := w.attesting; ch != nil {
			w.opMu.Unlock()
			select {
			case <-ch:
				force = false
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if force {
			w.minterReady = false
		}
		done := make(chan struct{})
		w.attesting = done
		w.opMu.Unlock()

		err := w.runAttest(ctx, p, svc, force)
		w.opMu.Lock()
		if w.attesting == done {
			w.attesting = nil
		}
		close(done)
		w.opMu.Unlock()
		return err
	}
}

func (w *ytWeb) runAttest(ctx context.Context, p ytSigningPage, svc yt.Service, refresh bool) error {
	w.opMu.Lock()
	ch, cfgJSON := w.bgCh, w.bgCfg
	w.opMu.Unlock()
	if refresh || ch == nil {
		hs, err := svc.HomeSigning(ctx)
		w.opMu.Lock()
		if err == nil && hs.BgChallenge != nil && w.bgCh == ch {
			if cfg := strings.TrimSpace(cfgJSON); refresh || cfg == "" || cfg == "{}" {
				cfgJSON = hs.YTCfgRaw
			}
			w.bgCh, w.bgCfg = hs.BgChallenge, cfgJSON
		}
		ch, cfgJSON = w.bgCh, w.bgCfg
		w.opMu.Unlock()
	}
	pageChallenge := ch != nil
	if ch == nil {
		var err error
		ch, err = svc.WaaCreate(ctx)
		if err != nil {
			return err
		}
	}
	interpJS := ch.InterpreterJS
	if interpJS == "" && ch.InterpreterURL != "" {
		var err error
		interpJS, err = w.fetchCachedText(ctx, svc, ch.InterpreterURL)
		if err != nil {
			return fmt.Errorf("下载 BotGuard 脚本失败：%w", err)
		}
	}
	if interpJS == "" {
		return errors.New("BotGuard 脚本为空")
	}

	if strings.TrimSpace(cfgJSON) == "" {
		cfgJSON = "{}"
	}
	initArgs, _ := json.Marshal(struct {
		InterpJS   string `json:"interpJS"`
		Program    string `json:"program"`
		GlobalName string `json:"globalName"`
		YTCfg      string `json:"ytCfg"`
	}{
		InterpJS:   interpJS,
		Program:    ch.Program,
		GlobalName: ch.GlobalName,
		YTCfg:      cfgJSON,
	})

	jsSnap := fmt.Sprintf(`return JSON.stringify(await (async () => {
		const args = %s;
		try { window.yt = { config_: JSON.parse(args.ytCfg) }; } catch {}
		if (!window[args.globalName]) {
			(0, eval)(args.interpJS);
		}
		const vm = window[args.globalName];
		if (!vm || typeof vm.a !== "function") throw new Error("BotGuard VM unavailable");
		let asyncSnap;
		const ready = new Promise((resolve) => {
			vm.a(args.program, (aSnap) => { asyncSnap = aSnap; resolve(); }, true, undefined, () => {}, [[], []], undefined, false, undefined);
		});
		await Promise.race([ready, new Promise((_, rej) => setTimeout(() => rej(new Error("BotGuard init timeout")), 6000))]);
		if (!asyncSnap) throw new Error("asyncSnapshotFunction missing");
		const signalOut = [];
		const bgResp = await new Promise((resolve, reject) => {
			const tm = setTimeout(() => reject(new Error("BotGuard snapshot timeout")), 6000);
			asyncSnap((r) => { clearTimeout(tm); resolve(r); }, [undefined, undefined, signalOut, undefined]);
		});
		window.__ytBgSignalOut = signalOut;
		return { ok: true, bgResp, ua: navigator.userAgent };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(initArgs))

	w.opMu.Lock()
	rawRes, err := p.EvalContext(ctx, jsSnap)
	w.opMu.Unlock()
	if err != nil {
		return err
	}
	var snapRes struct {
		OK     bool   `json:"ok"`
		BGResp string `json:"bgResp"`
		UA     string `json:"ua"`
		Err    string `json:"err"`
	}
	if s, ok := rawRes.(string); !ok || json.Unmarshal([]byte(s), &snapRes) != nil || !snapRes.OK {
		return fmt.Errorf("BotGuard 快照失败：%s", snapRes.Err)
	}

	integrityTok, ttlSecs, err := svc.WaaGenerateIT(ctx, snapRes.BGResp, snapRes.UA)
	if err != nil {
		return err
	}
	itArg, _ := json.Marshal(integrityTok)
	jsMinter := fmt.Sprintf(`return JSON.stringify(await (async () => {
		const it = %s;
		const getMinter = window.__ytBgSignalOut && window.__ytBgSignalOut[0];
		if (typeof getMinter !== "function") throw new Error("WebPO getMinter missing");
		let b64 = it.replace(/-/g, "+").replace(/_/g, "/");
		while (b64.length %% 4) b64 += "=";
		const bin = atob(b64);
		const bytes = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
		const mintCb = await getMinter(bytes);
		if (typeof mintCb !== "function") throw new Error("mintCallback failed");
		window.__ytMintPo = async (binding) => {
			const out = await mintCb(new TextEncoder().encode(binding));
			let s = "";
			for (let i = 0; i < out.length; i++) s += String.fromCharCode(out[i]);
			return btoa(s).replace(/\+/g, "-").replace(/\//g, "_");
		};
		return { ok: true };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(itArg))

	w.opMu.Lock()
	rawM, err := p.EvalContext(ctx, jsMinter)
	if err == nil {
		var mRes struct {
			OK  bool   `json:"ok"`
			Err string `json:"err"`
		}
		if s, ok := rawM.(string); !ok || json.Unmarshal([]byte(s), &mRes) != nil || !mRes.OK {
			err = fmt.Errorf("WebPO Minter 初始化失败：%s", mRes.Err)
		} else {
			ttl := time.Duration(ttlSecs) * time.Second
			if ttl > 10*time.Minute {
				ttl -= 10 * time.Minute
			}
			w.minterReady = pageChallenge
			w.minterExp = time.Now().Add(ttl)
		}
	}
	w.opMu.Unlock()
	return err
}

func decodeWebSafeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}

// loadSigner compiles base.js at jsURL into the n-parameter solver unless loaded.
func (w *ytWeb) loadSigner(ctx context.Context, p ytSigningPage, svc yt.Service, jsURL string) error {
	w.opMu.Lock()
	already := w.loadedJSURL == jsURL
	w.opMu.Unlock()
	if already {
		return nil
	}
	code, err := w.fetchCachedText(ctx, svc, jsURL)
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
	sts := yt.ExtractSTS(code)
	loaderArgs, _ := json.Marshal(struct {
		Body   string `json:"body"`
		Signer string `json:"signer"`
		Setup  string `json:"setup"`
	}{Body: body, Signer: signer.Name, Setup: signer.Setup})

	jsLoad := fmt.Sprintf(`return JSON.stringify((() => {
		const args = %s;
		try {
			const sandboxFn = new Function(
				"var g = {}; var _yt_player = g;" +
				"var XMLHttpRequest = { prototype: {} };" +
				"var location = { hash:'', host:'www.youtube.com', hostname:'www.youtube.com', href:'https://www.youtube.com/watch?v=dQw4w9WgXcQ', origin:'https://www.youtube.com', pathname:'/watch', protocol:'https:', search:'?v=dQw4w9WgXcQ' };" +
				"var document = Object.create(null); var navigator = Object.create(null);" +
				"var window = globalThis; var self = globalThis;" +
				"try { " + args.body + " } catch (e) {}" +
				"var fn = " + args.signer + ";" +
				"return function(nVal) {" +
				"  " + args.setup + " var u = fn('https://youtube.com/watch?v=dQw4w9WgXcQ', 's', undefined);" +
				"  u.set('n', nVal);" +
				"  var proto = Object.getPrototypeOf(u);" +
				"  var keys = Object.keys(proto).concat(Object.getOwnPropertyNames(proto));" +
				"  for (var i = 0; i < keys.length; i++) {" +
				"    var k = keys[i];" +
				"    if (['constructor','set','get','clone'].indexOf(k) === -1) { u[k](); break; }" +
				"  }" +
				"  return u.get('n');" +
				"};"
			);
			window.__ytSolveN = sandboxFn();
			return { ok: typeof window.__ytSolveN === "function" };
		} catch (e) {
			return { ok: false, err: String(e && e.message || e) };
		}
	})())`, string(loaderArgs))

	w.opMu.Lock()
	if w.loadedJSURL == jsURL {
		w.opMu.Unlock()
		return nil
	}
	raw, err := p.EvalContext(ctx, jsLoad)
	if err == nil {
		var res struct {
			OK  bool   `json:"ok"`
			Err string `json:"err"`
		}
		if s, ok := raw.(string); !ok || json.Unmarshal([]byte(s), &res) != nil || !res.OK {
			err = fmt.Errorf("编译 base.js 签名器失败：%s", res.Err)
		} else {
			w.loadedJSURL = jsURL
		}
	}
	w.opMu.Unlock()
	if err != nil {
		return err
	}
	if sts > 0 {
		svc.SetSigning(jsURL, sts)
		w.saveSigningSnapshot(jsURL, sts)
	}
	return nil
}

func (w *ytWeb) evalSolveN(ctx context.Context, p ytSigningPage, origN string) (string, error) {
	nArg, _ := json.Marshal(origN)
	jsCall := fmt.Sprintf(`return JSON.stringify((() => {
		try {
			if (typeof window.__ytSolveN !== "function") return { ok: false, err: "solver missing" };
			return { ok: true, n: String(window.__ytSolveN(%s) || "") };
		} catch (e) {
			return { ok: false, err: String(e && e.message || e) };
		}
	})())`, string(nArg))
	w.opMu.Lock()
	raw, err := p.EvalContext(ctx, jsCall)
	if err != nil {
		w.loadedJSURL = ""
		w.opMu.Unlock()
		return "", err
	}
	var out struct {
		OK  bool   `json:"ok"`
		N   string `json:"n"`
		Err string `json:"err"`
	}
	if s, ok := raw.(string); !ok || json.Unmarshal([]byte(s), &out) != nil || !out.OK || out.N == "" {
		w.loadedJSURL = ""
		w.opMu.Unlock()
		return "", fmt.Errorf("求解 n 参数失败：%s", out.Err)
	}
	w.opMu.Unlock()
	return out.N, nil
}
