package tvbox

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// NativeSpiderRPC carries the companion protocol on the app's private WebSocket.
type NativeSpiderRPC func(context.Context, string, any) (json.RawMessage, error)

const androidCallLimit = 15 * time.Second

type androidSpider struct {
	rpc    NativeSpiderRPC
	online func() bool
	mu     sync.Mutex
	closed bool
	sites  map[[4]string]androidResult
}

type androidResult struct {
	ok    bool
	until time.Time
}

// DexSpider reports whether a type-3 site names a Java spider class in a
// JAR, the only kind an Android DEX engine runs; a script path or URL api
// (drpy .js, .py) needs the desktop engine.
func DexSpider(api, jar string) bool {
	api = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(api), "csp_"), "com.github.catvod.spider.")
	return strings.TrimSpace(jar) != "" && api != "" && !strings.ContainsAny(api, "./:?#")
}

func androidKey(s Site) [4]string { return [4]string{s.Jar, s.API, s.Key, s.Ext} }

// SetAndroidSpider installs a fallback without changing the desktop endpoint.
// Removing it cancels active calls and drops the native class loader cache.
func (c *Client) SetAndroidSpider(rpc NativeSpiderRPC, online func() bool) {
	m := c.companion()
	m.mu.Lock()
	old := m.android
	m.android = nil
	if rpc != nil {
		m.android = &androidSpider{rpc: rpc, online: online, sites: make(map[[4]string]androidResult)}
	}
	m.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		old.closed = true
		old.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), companionCancelWait)
		defer cancel()
		_, _ = old.rpc(ctx, "/spider/reset", struct{}{})
	}
}

func (c *Client) androidSpider() *androidSpider {
	m := c.companion()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.android
}

// AndroidSite reports only observed results. Unknown sites are still candidates.
func (c *Client) AndroidSite(s Site) (works, needsDesktop bool) {
	if s.Type != SiteSpider {
		return false, false
	}
	m := c.companion()
	m.mu.Lock()
	a, healthy := m.android, m.extHealthy
	m.mu.Unlock()
	if a == nil || healthy && a.online() {
		return false, false
	}
	return a.result(s)
}

func (a *androidSpider) result(s Site) (bool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.sites[androidKey(s)]
	return r.ok, !r.ok && time.Now().Before(r.until)
}

func (a *androidSpider) call(ctx context.Context, site Site, method string, fields map[string]string) ([]byte, error) {
	if _, failed := a.result(site); failed {
		return nil, ErrUnsupportedType3
	}
	ctx, cancel := context.WithTimeout(ctx, androidCallLimit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	id := newRPCID()
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed || ctx.Err() != nil {
		return nil, ErrUnsupportedType3
	}
	data, err := a.rpc(ctx, "/spider/call", spiderParams(site, method, fields, id, time.Until(deadline)))
	if ctx.Err() != nil {
		go func() {
			stop, done := context.WithTimeout(context.Background(), companionCancelWait)
			defer done()
			_, _ = a.rpc(stop, "/spider/cancel", map[string]string{"rpcId": id})
		}()
		if ctx.Err() == context.Canceled {
			return nil, ctx.Err()
		}
	} else if err != nil {
		// A reconnecting bridge says nothing about the JAR.
		return nil, ErrUnsupportedType3
	}
	var rep spiderReply
	ok := err == nil && json.Unmarshal(data, &rep) == nil && rep.Code.v == 0 && len(rep.Data) != 0
	if rep.Stage != "busy" && rep.Stage != "cancel" {
		a.mu.Lock()
		if len(a.sites) >= 512 {
			clear(a.sites)
		}
		a.sites[androidKey(site)] = androidResult{ok, time.Now().Add(time.Minute)}
		a.mu.Unlock()
	}
	if !ok {
		return nil, ErrUnsupportedType3
	}
	return rep.payload(site)
}
