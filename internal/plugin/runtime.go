package plugin

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/media"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"
)

const (
	pluginMemoryLimit   = 32 << 20
	maxDecodeBytes      = 16 << 20
	maxDecodeNodes      = 600_000
	maxIdleWorkers      = 8
	allEpisodesPageSize = 100
	maxAllEpisodesTotal = 2000
)

var (
	pluginDecodeOpts = moejs.DecodeOptions{
		MaxBytes: maxDecodeBytes,
		MaxNodes: maxDecodeNodes,
	}
	rethrowScript, _ = moejs.CompileScript("plugin_rethrow", `(function(e) { throw e; })`)
)

type runtimeWorker struct {
	rt         *moejs.Runtime
	loop       *eventloop.Loop
	api        *webapi.API
	rethrowFn  moejs.Value
	callCtx    context.Context
	finishLoad func()
}

func (w *runtimeWorker) close() {
	if w == nil {
		return
	}
	if w.api != nil {
		w.api.Close()
	}
	if w.loop != nil {
		w.loop.Terminate()
	}
	if w.rt != nil {
		w.rt.ClearInterrupt()
		w.rt.ReleaseCallData()
	}
}

type scriptInstance struct {
	manifest Manifest
	hist     *HistoryStore
	compiled *compiledPlugin
	net      *pluginNetHost

	kvMu  sync.RWMutex
	kv    map[string]string
	cache []cacheEntry // least recently used first
	loads sync.Map     // cache key -> chan struct{}

	legacyHostConfig bool

	poolMu sync.Mutex
	idle   []*runtimeWorker
	closed bool
}

func newScriptInstance(m Manifest, cfg RuntimeConfig, hist *HistoryStore, compiled *compiledPlugin) (*scriptInstance, error) {
	if compiled == nil {
		return nil, errors.New("plugin: nil compiled module")
	}
	inst := &scriptInstance{
		manifest: m,
		hist:     hist,
		compiled: compiled,
		kv:       map[string]string{},
	}
	netHost, err := newPluginNetHost(m, cfg, func(isAuth bool) {
		if isAuth {
			inst.kvSet("__session_authenticated", "true")
		} else {
			inst.kvDelete("__session_authenticated")
		}
	})
	if err != nil {
		return nil, err
	}
	inst.net = netHost
	return inst, nil
}

func (s *scriptInstance) ID() string             { return s.manifest.ID }
func (s *scriptInstance) Manifest() Manifest     { return s.manifest }
func (s *scriptInstance) History() *HistoryStore { return s.hist }
func (s *scriptInstance) MediaClient() *http.Client {
	if s == nil || s.net == nil {
		return nil
	}
	return s.net.mediaClient
}

func (s *scriptInstance) Reconfigure(cfg RuntimeConfig) error {
	if cfg.BaseURL == "" {
		cfg.BaseURL = s.manifest.Network.BaseURL
	}
	return s.net.applyConfig(cfg)
}

func (s *scriptInstance) Close() error {
	s.poolMu.Lock()
	s.closed = true
	workers := s.idle
	s.idle = nil
	s.poolMu.Unlock()

	for _, w := range workers {
		w.close()
	}
	if s.net != nil {
		s.net.close()
	}
	if s.hist != nil {
		return s.hist.Flush()
	}
	return nil
}

type cacheEntry struct{ key, value string }

// Shared across workers, separate from session KV. Read promotes a hit,
// write replaces it, and an empty key clears the cache on account changes.
func (s *scriptInstance) cached(key string, write *string) string {
	const limit = 40
	s.kvMu.Lock()
	defer s.kvMu.Unlock()
	if key == "" {
		if write != nil {
			s.cache = nil
		}
		return ""
	}
	i := slices.IndexFunc(s.cache, func(e cacheEntry) bool { return e.key == key })
	if i < 0 && write == nil {
		return ""
	}
	var e cacheEntry
	if i >= 0 {
		e = s.cache[i]
		s.cache = slices.Delete(s.cache, i, i+1)
	} else if len(s.cache) == limit {
		s.cache = slices.Delete(s.cache, 0, 1)
	}
	if write != nil {
		e = cacheEntry{strings.Clone(key), strings.Clone(*write)}
	}
	s.cache = append(s.cache, e)
	return e.value
}

// On a miss, reserve one key until this hook settles (including errors and
// interrupts). Other workers wait for that key only and recheck the cache.
func (s *scriptInstance) beginLoad(w *runtimeWorker, key string) error {
	if w.callCtx == nil || w.finishLoad != nil || key == "" {
		return errors.New("plugin: expected one cache load per hook")
	}
	done := make(chan struct{})
	for {
		active, loaded := s.loads.LoadOrStore(key, done)
		if !loaded {
			w.finishLoad = func() {
				s.loads.Delete(key)
				close(done)
			}
			return nil
		}
		select {
		case <-active.(chan struct{}):
		case <-w.callCtx.Done():
			return context.Cause(w.callCtx)
		}
	}
}

func (s *scriptInstance) kvGet(key string) (string, bool) {
	s.kvMu.RLock()
	val, ok := s.kv[key]
	s.kvMu.RUnlock()
	return val, ok
}

func (s *scriptInstance) kvSet(key, val string) {
	s.kvMu.Lock()
	s.kv[key] = val
	s.kvMu.Unlock()
}

func (s *scriptInstance) kvDelete(key string) {
	s.kvMu.Lock()
	delete(s.kv, key)
	s.kvMu.Unlock()
}

func (s *scriptInstance) acquireWorker() (*runtimeWorker, error) {
	s.poolMu.Lock()
	if s.closed {
		s.poolMu.Unlock()
		return nil, errors.New("plugin: instance closed")
	}
	if n := len(s.idle); n > 0 {
		w := s.idle[n-1]
		s.idle[n-1] = nil
		s.idle = s.idle[:n-1]
		s.poolMu.Unlock()
		return w, nil
	}
	s.poolMu.Unlock()
	return s.newWorker()
}

func (s *scriptInstance) releaseWorker(w *runtimeWorker, poisoned bool) {
	if w == nil {
		return
	}
	w.rt.ClearInterrupt()
	w.rt.ReleaseCallData()
	if poisoned {
		w.close()
		return
	}
	s.poolMu.Lock()
	if s.closed || len(s.idle) >= maxIdleWorkers {
		s.poolMu.Unlock()
		w.close()
		return
	}
	s.idle = append(s.idle, w)
	s.poolMu.Unlock()
}

func (s *scriptInstance) newWorker() (*runtimeWorker, error) {
	rt := moejs.NewRuntime(moejs.Options{
		MemoryLimit: pluginMemoryLimit,
		Importer:    s.compiled.importer,
	})
	loop, err := eventloop.New(rt, eventloop.Options{})
	if err != nil {
		return nil, err
	}
	api, err := webapi.Install(loop, webapi.Options{
		Client: s.net.client,
		Allow:  s.net.allowRequest,
	})
	if err != nil {
		loop.Terminate()
		return nil, err
	}
	w := &runtimeWorker{
		rt:   rt,
		loop: loop,
		api:  api,
	}
	if err := rt.SetGlobal("host", s.hostGlobals(w)); err != nil {
		w.close()
		return nil, err
	}
	rethrow, err := rt.RunScript(rethrowScript)
	if err != nil {
		w.close()
		return nil, err
	}
	w.rethrowFn = rethrow

	loadErr := loop.Run(func(rt *moejs.Runtime) error {
		err := rt.Load(s.compiled.entry)
		if errors.Is(err, moejs.ErrModulePending) {
			return nil
		}
		return err
	})
	if loadErr != nil {
		cleanErr := sanitizeJSError(rt, rethrow, loadErr, nil)
		w.close()
		return nil, fmt.Errorf("plugin %s: load failed: %w", s.manifest.ID, cleanErr)
	}
	rt.ClearInterrupt()
	rt.ReleaseCallData()
	return w, nil
}

func jsArgToString(r *moejs.Realm, args []moejs.Value, idx int) (string, error) {
	v := moejs.Arg(args, idx)
	if v.IsNullish() {
		return "", nil
	}
	if v.IsString() {
		return v.String(), nil
	}
	str, err := r.ToString(v)
	if err != nil {
		return "", err
	}
	return str.GoString(), nil
}

func (s *scriptInstance) hostGlobals(w *runtimeWorker) map[string]any {
	return map[string]any{
		"config": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, _ []moejs.Value) (moejs.Value, error) {
			baseURL, proxyURL, _, direct := s.net.snapshotConfig()
			cfg := map[string]any{
				"baseUrl":  baseURL,
				"proxyUrl": proxyURL,
				"direct":   direct,
			}
			if !s.legacyHostConfig {
				cfg["hevcAudioProbe"] = true
				cfg["cctvH5E"] = media.H5EAvailable()
			}
			return r.FromGo(cfg)
		}),
		"hmacSHA256Hex": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			secret, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			msg, err := jsArgToString(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write([]byte(msg))
			return moejs.String(hex.EncodeToString(mac.Sum(nil))), nil
		}),
		"sha256Hex": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			msg, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			sum := sha256.Sum256([]byte(msg))
			return moejs.String(hex.EncodeToString(sum[:])), nil
		}),
		"md5Hex": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			msg, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			sum := md5.Sum([]byte(msg))
			return moejs.String(hex.EncodeToString(sum[:])), nil
		}),
		"randomHex": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			n := int32(16)
			if arg := moejs.Arg(args, 0); !arg.IsNullish() {
				var err error
				n, err = r.ToInt32(arg)
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			if n <= 0 {
				return moejs.String(""), nil
			}
			if n > 4096 {
				n = 4096
			}
			buf := make([]byte, int(n))
			if _, err := rand.Read(buf); err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(hex.EncodeToString(buf)), nil
		}),
		"nowMillis": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			return moejs.Int(time.Now().UnixMilli()), nil
		}),
		// sleepMillis waits up to 5 s, as a retry needs where a site answers
		// empty for a moment; the hook's cancellation ends it early.
		"sleepMillis": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			ms, err := r.ToInt32(moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			ctx := w.callCtx
			if ctx == nil {
				ctx = context.Background()
			}
			d := time.Duration(ms) * time.Millisecond
			if d < 0 {
				d = 0
			} else if d > 5*time.Second {
				d = 5 * time.Second
			}
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
				return moejs.Undefined(), nil
			case <-ctx.Done():
				return moejs.Undefined(), context.Cause(ctx)
			}
		}),
		"kvGet": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			if key == "__session_authenticated" && !s.net.webLogin {
				_, _, baseHost, _ := s.net.snapshotConfig()
				if s.net.sessions.isAuthenticated(baseHost) {
					return moejs.String("true"), nil
				}
			}
			if val, ok := s.kvGet(key); ok {
				return moejs.String(val), nil
			}
			return moejs.Undefined(), nil
		}),
		"cacheGet": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			if moejs.Arg(args, 1).IsTrue() {
				if err := s.beginLoad(w, key); err != nil {
					return moejs.Undefined(), err
				}
			}
			return moejs.String(s.cached(key, nil)), nil
		}),
		"cacheSet": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			val, err := jsArgToString(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			s.cached(key, &val)
			return moejs.Undefined(), nil
		}),
		"kvSet": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			if key == "" {
				return moejs.Undefined(), nil
			}
			valArg := moejs.Arg(args, 1)
			if valArg.IsNullish() {
				s.kvDelete(key)
				return moejs.Undefined(), nil
			}
			val, err := jsArgToString(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			s.kvSet(strings.Clone(key), strings.Clone(val))
			return moejs.Undefined(), nil
		}),
		"getCookieHeader": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if s.net.webLogin {
				return moejs.String(""), nil
			}
			rawURL, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			baseURL, _, baseHost, _ := s.net.snapshotConfig()
			u, err := resolveAgainstBase(baseURL, rawURL)
			if err != nil {
				return moejs.String(""), nil
			}
			return moejs.String(s.net.sessions.cookieHeader(u, baseHost)), nil
		}),
		"importCookie": moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if s.net.webLogin {
				return moejs.Undefined(), ErrUnsupported
			}
			rawCookie, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			targetRaw, err := jsArgToString(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			baseURL, _, baseHost, _ := s.net.snapshotConfig()
			targetHost := baseHost
			if strings.TrimSpace(targetRaw) != "" {
				if u, err := resolveAgainstBase(baseURL, targetRaw); err == nil && u.Hostname() != "" {
					targetHost = strings.ToLower(u.Hostname())
				}
			}
			if err := s.net.sessions.importCookie(rawCookie, targetHost, baseHost); err != nil {
				return moejs.Undefined(), err
			}
			return moejs.Undefined(), nil
		}),
		"clearCookies": moejs.NativeFunc(func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			if s.net.webLogin {
				return moejs.Undefined(), ErrUnsupported
			}
			if err := s.net.sessions.clear(); err != nil {
				return moejs.Undefined(), err
			}
			return moejs.Undefined(), nil
		}),
	}
}

func resolveAgainstBase(baseURL, rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		if baseURL == "" {
			return nil, errors.New("empty url")
		}
		return url.Parse(baseURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.IsAbs() || baseURL == "" {
		return u, nil
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	return base.ResolveReference(u), nil
}

func (s *scriptInstance) callHook(
	ctx context.Context,
	rh resolvedHook,
	buildArgs func(rt *moejs.Runtime) ([]moejs.Value, error),
	out any,
) error {
	if !rh.ok {
		return ErrUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}

	w, err := s.acquireWorker()
	if err != nil {
		return err
	}

	callCtx, cancelCall := context.WithCancelCause(ctx)
	if web := s.net.webSession(); web != nil {
		stop := context.AfterFunc(web.ctx, func() { cancelCall(context.Canceled) })
		defer stop()
	}
	w.api.SetContext(callCtx)
	w.callCtx = callCtx

	interruptDone := make(chan struct{})
	stopInterrupt := context.AfterFunc(callCtx, func() {
		defer close(interruptDone)
		cause := context.Cause(callCtx)
		if cause == nil {
			cause = callCtx.Err()
		}
		w.loop.Interrupt(cause)
	})

	var (
		retVal   moejs.Value
		hasRet   bool
		poisoned bool
	)
	removeRoots := w.rt.AddLiveRoots(func(add func(moejs.Value)) {
		if hasRet {
			add(retVal)
		}
	})

	runErr := w.loop.Run(func(rt *moejs.Runtime) error {
		var jsArgs []moejs.Value
		if buildArgs != nil {
			var aerr error
			jsArgs, aerr = buildArgs(rt)
			if aerr != nil {
				return aerr
			}
		}
		v, cerr := rt.Call(rh.hook, jsArgs...)
		if cerr != nil {
			return cerr
		}
		retVal = v
		hasRet = true
		return nil
	})

	if w.finishLoad != nil {
		w.finishLoad()
		w.finishLoad = nil
	}
	w.callCtx = nil
	removeRoots()
	if !stopInterrupt() {
		<-interruptDone
	}
	cancelCall(nil)
	w.api.SetContext(context.Background())

	var ie *moejs.InterruptedError
	var internalErr *moejs.InternalError
	if errors.As(runErr, &ie) || errors.As(runErr, &internalErr) {
		poisoned = true
	}

	if runErr != nil {
		cleanErr := sanitizeJSError(w.rt, w.rethrowFn, runErr, ctx)
		hasRet = false
		retVal = moejs.Undefined()
		s.releaseWorker(w, poisoned)
		return cleanErr
	}

	// Unwrap synchronous value or settled Promise.
	finalVal := retVal
	if state, pres, isPromise := moejs.PromiseResult(retVal); isPromise {
		switch state {
		case moejs.PromiseFulfilled:
			finalVal = pres
		case moejs.PromiseRejected:
			_, rerr := w.rt.CallFunction(w.rethrowFn, moejs.Undefined(), pres)
			if rerr == nil {
				rerr = errors.New("plugin: promise rejected")
			}
			cleanErr := sanitizeJSError(w.rt, w.rethrowFn, rerr, ctx)
			hasRet = false
			retVal = moejs.Undefined()
			s.releaseWorker(w, poisoned)
			return cleanErr
		default:
			hasRet = false
			retVal = moejs.Undefined()
			s.releaseWorker(w, true)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return errors.New("plugin: async hook returned unsettled promise")
		}
	}

	var decodeErr error
	if out != nil && !finalVal.IsNullish() {
		decodeErr = w.rt.UnmarshalWith(finalVal, out, pluginDecodeOpts)
		if decodeErr != nil {
			var de *moejs.InterruptedError
			if errors.As(decodeErr, &de) {
				poisoned = true
			}
			decodeErr = sanitizeJSError(w.rt, w.rethrowFn, decodeErr, ctx)
		}
	}

	hasRet = false
	retVal = moejs.Undefined()
	s.releaseWorker(w, poisoned)
	return decodeErr
}

func sanitizeJSError(rt *moejs.Runtime, _ moejs.Value, err error, ctx context.Context) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrUnsupported) {
		return ErrUnsupported
	}
	if errors.Is(err, moejs.ErrMemoryLimit) {
		return err
	}
	var ie *moejs.InterruptedError
	if errors.As(err, &ie) {
		if ctx != nil && ctx.Err() != nil {
			if cause := context.Cause(ctx); cause != nil && !errors.Is(err, cause) {
				return cause
			}
		}
		return err
	}

	var exc *moejs.Exception
	if errors.As(err, &exc) {
		unwrapped := exc.Unwrap()
		if errors.Is(unwrapped, ErrUnsupported) {
			return ErrUnsupported
		}
		msg := strings.Clone(strings.TrimSpace(exc.Message()))
		if msg == "ERR_UNSUPPORTED" || msg == ErrUnsupported.Error() {
			return ErrUnsupported
		}
		if ctx != nil && ctx.Err() != nil {
			return context.Cause(ctx)
		}
		full := strings.Clone(strings.TrimSpace(exc.Error()))
		if rt != nil && exc.Value.IsObject() {
			if causeVal, cerr := rt.Get(exc.Value, "cause"); cerr == nil && !causeVal.IsNullish() {
				causeText := ""
				if causeVal.IsObject() {
					if cm, merr := rt.Get(causeVal, "message"); merr == nil && !cm.IsNullish() {
						causeText = strings.Clone(strings.TrimSpace(cm.String()))
					}
				}
				if causeText == "" {
					causeText = strings.Clone(strings.TrimSpace(causeVal.String()))
				}
				if causeText != "" && !strings.Contains(full, causeText) {
					if msg != "" {
						full = msg + ": " + causeText
					} else {
						full = causeText
					}
				}
			}
		}
		if unwrapped != nil {
			if msg != "" {
				return fmt.Errorf("%s: %w", msg, unwrapped)
			}
			return unwrapped
		}
		if full == "" {
			full = "plugin: javascript exception"
		}
		return errors.New(full)
	}

	if ctx != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func (s *scriptInstance) Channels(ctx context.Context) ([]ChannelSpec, error) {
	if !s.compiled.hooks.channels.ok {
		return cloneChannelSpecs(s.manifest.Channels), nil
	}
	var out []ChannelSpec
	if err := s.callHook(ctx, s.compiled.hooks.channels, nil, &out); err != nil {
		return nil, err
	}
	return cloneChannelSpecs(out), nil
}

func (s *scriptInstance) HomeFeed(ctx context.Context, cursor string) (HomeFeed, error) {
	var out HomeFeed
	err := s.callHook(ctx, s.compiled.hooks.homeFeed, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(cursor)}, nil
	}, &out)
	if err != nil {
		return HomeFeed{}, err
	}
	return cloneHomeFeed(out), nil
}

func (s *scriptInstance) BrowseCatalog(ctx context.Context, q BrowseQuery) (BrowsePage, error) {
	var out BrowsePage
	err := s.callHook(ctx, s.compiled.hooks.browseCatalog, func(rt *moejs.Runtime) ([]moejs.Value, error) {
		arg, err := rt.FromGo(q)
		if err != nil {
			return nil, err
		}
		return []moejs.Value{arg}, nil
	}, &out)
	if err != nil {
		return BrowsePage{}, err
	}
	return cloneBrowsePage(out), nil
}

func (s *scriptInstance) Suggest(ctx context.Context, prefix string) ([]Suggestion, error) {
	if !s.compiled.hooks.suggest.ok {
		return []Suggestion{}, nil
	}
	var out []Suggestion
	err := s.callHook(ctx, s.compiled.hooks.suggest, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(prefix)}, nil
	}, &out)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return []Suggestion{}, nil
		}
		return nil, err
	}
	return cloneSuggestions(out), nil
}

func (s *scriptInstance) ShortDramaFeed(ctx context.Context, sort, cursor string, limit int) (ShortDramaFeed, error) {
	var out ShortDramaFeed
	err := s.callHook(ctx, s.compiled.hooks.shortDramaFeed, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(sort), moejs.String(cursor), moejs.Int(int64(limit))}, nil
	}, &out)
	if err != nil {
		return ShortDramaFeed{}, err
	}
	return cloneShortDramaFeed(out), nil
}

func (s *scriptInstance) WatchCalendar(ctx context.Context, kind string) ([]CalendarDay, error) {
	var out []CalendarDay
	err := s.callHook(ctx, s.compiled.hooks.watchCalendar, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(kind)}, nil
	}, &out)
	if err != nil {
		return nil, err
	}
	return cloneCalendarDays(out), nil
}

func (s *scriptInstance) Detail(ctx context.Context, variantID string) (WorkDetail, error) {
	var out WorkDetail
	err := s.callHook(ctx, s.compiled.hooks.detail, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(variantID)}, nil
	}, &out)
	if err != nil {
		return WorkDetail{}, err
	}
	return cloneWorkDetail(out), nil
}

func (s *scriptInstance) Episodes(ctx context.Context, variantID string, offset, limit int) (EpisodePage, error) {
	var out EpisodePage
	err := s.callHook(ctx, s.compiled.hooks.episodes, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(variantID), moejs.Int(int64(offset)), moejs.Int(int64(limit))}, nil
	}, &out)
	if err != nil {
		return EpisodePage{}, err
	}
	return cloneEpisodePage(out), nil
}

func (s *scriptInstance) AllEpisodes(ctx context.Context, variantID string) ([]EpisodeItem, error) {
	if s.compiled.hooks.allEpisodes.ok {
		var out []EpisodeItem
		err := s.callHook(ctx, s.compiled.hooks.allEpisodes, func(*moejs.Runtime) ([]moejs.Value, error) {
			return []moejs.Value{moejs.String(variantID)}, nil
		}, &out)
		if err != nil {
			return nil, err
		}
		return cloneEpisodeItems(out), nil
	}
	if !s.compiled.hooks.episodes.ok {
		return nil, ErrUnsupported
	}

	var all []EpisodeItem
	seen := map[string]bool{}
	offset := 0
	for len(all) < maxAllEpisodesTotal {
		page, err := s.Episodes(ctx, variantID, offset, allEpisodesPageSize)
		if err != nil {
			return nil, err
		}
		if len(page.Episodes) == 0 {
			break
		}
		added := 0
		for _, ep := range page.Episodes {
			key := ep.ID
			if key == "" {
				key = ep.Token
			}
			if key == "" {
				key = ep.Key
			}
			if key != "" && seen[key] {
				continue
			}
			if key != "" {
				seen[key] = true
			}
			all = append(all, ep)
			added++
			if len(all) >= maxAllEpisodesTotal {
				break
			}
		}
		offset += len(page.Episodes)
		if !page.HasMore || added == 0 || (page.TotalCount > 0 && offset >= page.TotalCount) {
			break
		}
	}
	return all, nil
}

func (s *scriptInstance) ResolveEpisode(ctx context.Context, episodeToken string) (EpisodeResolve, error) {
	var out EpisodeResolve
	err := s.callHook(ctx, s.compiled.hooks.resolveEpisode, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(episodeToken)}, nil
	}, &out)
	if err != nil {
		return EpisodeResolve{}, err
	}
	return cloneEpisodeResolve(out), nil
}

func (s *scriptInstance) ResolveLine(ctx context.Context, ticket string) (LineOption, error) {
	var out LineOption
	err := s.callHook(ctx, s.compiled.hooks.resolveLine, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(ticket)}, nil
	}, &out)
	if err != nil {
		return LineOption{}, err
	}
	return cloneLineOption(out), nil
}

func (s *scriptInstance) ResolvePlayable(ctx context.Context, episodeToken, preferredProviderID string) (ResolvedStream, error) {
	var out ResolvedStream
	err := s.callHook(ctx, s.compiled.hooks.resolvePlayable, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(episodeToken), moejs.String(preferredProviderID)}, nil
	}, &out)
	if err != nil {
		return ResolvedStream{}, err
	}
	return cloneResolvedStream(out), nil
}

func (s *scriptInstance) Danmaku(ctx context.Context, episodeID string) ([]DanmakuItem, error) {
	return s.DanmakuStream(ctx, episodeID, nil)
}

func (s *scriptInstance) DanmakuStream(ctx context.Context, episodeID string, onBatch func([]DanmakuItem)) ([]DanmakuItem, error) {
	if !s.compiled.hooks.danmaku.ok {
		return []DanmakuItem{}, nil
	}
	var (
		out      []DanmakuItem
		streamed []DanmakuItem
		gotBatch bool
	)
	err := s.callHook(ctx, s.compiled.hooks.danmaku, func(rt *moejs.Runtime) ([]moejs.Value, error) {
		emitFn := rt.Function("emitBatch", 1, moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			arg := moejs.Arg(args, 0)
			if arg.IsNullish() {
				return moejs.Undefined(), nil
			}
			var batch []DanmakuItem
			if derr := rt.UnmarshalWith(arg, &batch, pluginDecodeOpts); derr != nil {
				return moejs.Undefined(), derr
			}
			gotBatch = true
			if len(batch) > 0 {
				cloned := cloneDanmakuItems(batch)
				streamed = append(streamed, cloned...)
				if onBatch != nil {
					onBatch(cloneDanmakuItems(cloned))
				}
			}
			return moejs.Bool(true), nil
		}))
		return []moejs.Value{moejs.String(episodeID), emitFn}, nil
	}, &out)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return []DanmakuItem{}, nil
		}
		return nil, err
	}
	if gotBatch && len(out) == 0 {
		slices.SortStableFunc(streamed, func(a, b DanmakuItem) int {
			return cmp.Compare(a.TimeMs, b.TimeMs)
		})
		return streamed, nil
	}
	return cloneDanmakuItems(out), nil
}

func (s *scriptInstance) AISearch(ctx context.Context, prompt string, onDelta func(text string)) (AISearchResult, error) {
	var out AISearchResult
	err := s.callHook(ctx, s.compiled.hooks.aiSearch, func(rt *moejs.Runtime) ([]moejs.Value, error) {
		emitFn := rt.Function("emitDelta", 1, moejs.NativeFunc(func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if onDelta == nil {
				return moejs.Undefined(), nil
			}
			chunk, err := jsArgToString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			if chunk != "" {
				onDelta(strings.Clone(chunk))
			}
			return moejs.Undefined(), nil
		}))
		return []moejs.Value{moejs.String(prompt), emitFn}, nil
	}, &out)
	if err != nil {
		return AISearchResult{}, err
	}
	return cloneAISearchResult(out), nil
}

func (s *scriptInstance) AuthStatus(ctx context.Context) (AuthInfo, error) {
	if !s.compiled.hooks.authStatus.ok {
		return AuthInfo{}, nil
	}
	var out AuthInfo
	err := s.callHook(ctx, s.compiled.hooks.authStatus, nil, &out)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return AuthInfo{}, nil
		}
		return AuthInfo{}, err
	}
	return cloneAuthInfo(out), nil
}

func (s *scriptInstance) ImportCookie(raw string) error {
	return s.callHook(context.Background(), s.compiled.hooks.importCookie, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(raw)}, nil
	}, nil)
}

func (s *scriptInstance) Logout(ctx context.Context) error {
	return s.callHook(ctx, s.compiled.hooks.logout, nil, nil)
}

// Comments implements Commenter when the plugin exports a comments hook.
func (s *scriptInstance) Comments(ctx context.Context, workID, cursor, rootCommentID, replyCursor string) (CommentsPage, error) {
	if !s.compiled.hooks.comments.ok {
		return CommentsPage{}, ErrUnsupported
	}
	var out CommentsPage
	err := s.callHook(ctx, s.compiled.hooks.comments, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{
			moejs.String(workID), moejs.String(cursor),
			moejs.String(rootCommentID), moejs.String(replyCursor),
		}, nil
	}, &out)
	if err != nil {
		return CommentsPage{}, err
	}
	return out, nil
}

// PostComment implements CommentPoster when the plugin exports a postComment hook.
func (s *scriptInstance) PostComment(ctx context.Context, in CommentPostInput) (CommentItem, error) {
	if !s.compiled.hooks.postComment.ok {
		return CommentItem{}, ErrUnsupported
	}
	var out CommentItem
	err := s.callHook(ctx, s.compiled.hooks.postComment, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{
			moejs.String(in.WorkID), moejs.String(in.Text), moejs.String(in.TargetCommentID),
		}, nil
	}, &out)
	if err != nil {
		return CommentItem{}, err
	}
	return out, nil
}

// UserProfile implements Profiler when the plugin exports a userProfile hook.
func (s *scriptInstance) UserProfile(ctx context.Context, userID string) (UserProfile, error) {
	if !s.compiled.hooks.userProfile.ok {
		return UserProfile{}, ErrUnsupported
	}
	var out UserProfile
	err := s.callHook(ctx, s.compiled.hooks.userProfile, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(userID)}, nil
	}, &out)
	return out, err
}

// Emojis implements Emojier when the plugin exports an emojis hook.
func (s *scriptInstance) Emojis(ctx context.Context) (map[string]string, error) {
	if !s.compiled.hooks.emojis.ok {
		return nil, ErrUnsupported
	}
	var out map[string]string
	if err := s.callHook(ctx, s.compiled.hooks.emojis, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Interact implements Interactor when the plugin exports an interact hook.
func (s *scriptInstance) Interact(ctx context.Context, workID, action string, on bool) error {
	if !s.compiled.hooks.interact.ok {
		return ErrUnsupported
	}
	return s.callHook(ctx, s.compiled.hooks.interact, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(workID), moejs.String(action), moejs.Bool(on)}, nil
	}, nil)
}

// QRSessionStart implements QRAuthenticator when the plugin exports qrStart.
func (s *scriptInstance) QRSessionStart(ctx context.Context) (QRSessionStart, error) {
	if !s.compiled.hooks.qrStart.ok {
		return QRSessionStart{}, ErrUnsupported
	}
	var out QRSessionStart
	err := s.callHook(ctx, s.compiled.hooks.qrStart, nil, &out)
	if err != nil {
		return QRSessionStart{}, err
	}
	return out, nil
}

// ReadChapter implements ChapterReader when the plugin exports readChapter.
func (s *scriptInstance) ReadChapter(ctx context.Context, bookID, itemID string) (ChapterContent, error) {
	if !s.compiled.hooks.readChapter.ok {
		return ChapterContent{}, ErrUnsupported
	}
	var out ChapterContent
	err := s.callHook(ctx, s.compiled.hooks.readChapter, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(bookID), moejs.String(itemID)}, nil
	}, &out)
	if err != nil {
		return ChapterContent{}, err
	}
	return out, nil
}

// SaveChapterProgress implements ChapterReader when the plugin exports
// saveChapterProgress.
func (s *scriptInstance) SaveChapterProgress(ctx context.Context, p ChapterProgress) error {
	if !s.compiled.hooks.saveProgress.ok {
		return ErrUnsupported
	}
	return s.callHook(ctx, s.compiled.hooks.saveProgress, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(p.BookID), moejs.String(p.ItemID), moejs.Number(float64(p.Paragraph)), moejs.Number(float64(p.Offset))}, nil
	}, nil)
}

// QRSessionPoll implements QRAuthenticator when the plugin exports qrPoll.
func (s *scriptInstance) QRSessionPoll(ctx context.Context, sessionID string) (QRSessionPoll, error) {
	if !s.compiled.hooks.qrPoll.ok {
		return QRSessionPoll{}, ErrUnsupported
	}
	var out QRSessionPoll
	err := s.callHook(ctx, s.compiled.hooks.qrPoll, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(sessionID)}, nil
	}, &out)
	if err != nil {
		return QRSessionPoll{}, err
	}
	return out, nil
}
