package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
)

func TestTVBoxLocalT3ToggleAndMixedSites(t *testing.T) {
	c := startCore(t, Config{ConfigDir: t.TempDir()})
	resp, err := http.Get(c.Info().APIBaseURL + "/api/v1/native/bridge")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal(resp.StatusCode)
	}
	conn := dialWS(t, c, "/api/v1/native/bridge")
	var bad, good, resets atomic.Int32
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/python" || r.URL.Path == "/scripts-first" {
			fmt.Fprint(w, `{"spider":"","sites":[`)
			for i := range 99 {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				if i == 0 && r.URL.Path == "/scripts-first" {
					fmt.Fprint(w, `{"key":"js","api":"index.js","jar":"./lib.jar","type":3}`)
					continue
				}
				fmt.Fprintf(w, `{"key":"py%d","api":"./py/%d.py","type":3}`, i, i)
			}
			if r.URL.Path == "/scripts-first" {
				fmt.Fprint(w, `,{"key":"dex","api":"csp_Good","jar":"lib.jar;md5;abcdef","type":3}`)
			}
			fmt.Fprint(w, `]}`)
			return
		}
		fmt.Fprint(w, `{"spider":"./lib.jar;md5;abcdef","sites":[{"key":"bad","name":"坏站","api":"csp_Bad","type":3}`)
		if r.URL.Path == "/slow" {
			fmt.Fprint(w, `,{"key":"slow","name":"慢站","api":"csp_Slow","type":3}`)
		}
		if r.URL.Path != "/only" {
			fmt.Fprint(w, `,{"key":"good","name":"好站","api":"csp_Good","type":3}`)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer sub.Close()
	base := strings.Replace(sub.URL, "127.0.0.1", "localhost.", 1)
	ctx := context.Background()
	go func() {
		for {
			var req bridgeRequest
			if wsjson.Read(ctx, conn, &req) != nil {
				return
			}
			result := map[string]any{"code": 0}
			switch req.Method {
			case "/spider/call":
				p := req.Params.(map[string]any)
				if p["jar"] != base+"/lib.jar;md5;abcdef" {
					t.Errorf("jar %s", p["jar"])
				}
				if p["siteKey"] == "slow" {
					continue // deadline must release the results from other sites
				}
				if p["siteKey"] == "bad" {
					bad.Add(1)
					result = map[string]any{"code": 1, "stage": "init", "error": "LinkageError"}
				} else {
					good.Add(1)
					result["data"] = `{"list":[{"vod_id":"1","vod_name":"电影"}]}`
				}
			case "/spider/cancel":
			case "/spider/reset":
				resets.Add(1)
			case "/health":
				result["status"] = "ok"
			default:
				t.Errorf("unexpected %s", req.Method)
			}
			if wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": result}) != nil {
				return
			}
		}
	}()
	a, err := c.mode(ModeTVBox)
	if err != nil {
		t.Fatal(err)
	}
	add := func(path string) {
		t.Helper()
		if st := call(t, c, "POST", "/api/v1/tvbox/sources", TVSourceInput{Kind: "sub", URL: base + path}, nil); st != 200 {
			t.Fatal(st)
		}
	}
	toggle := func(want bool) {
		t.Helper()
		var s Settings
		if call(t, c, "PUT", "/api/v1/settings", map[string]bool{"tvboxLocalT3": want}, &s) != 200 || s.TVBoxLocalT3 != want {
			t.Fatal("toggle")
		}
		if openSettings(filepath.Join(c.env.dataDir, "tv-settings.json")).Get().TVBoxLocalT3 != want {
			t.Fatal("not persisted")
		}
	}
	// need_local_t3 is need_companion plus: this device could run them (#747).
	requireEngine := func(code string) {
		t.Helper()
		_, libraryErr := a.Feed(ctx, FeedQuery{Channel: "library"})
		_, searchErr := a.Search(ctx, "电影", "")
		for _, err := range []error{libraryErr, searchErr} {
			var e *Error
			if !errors.As(err, &e) || e.Code != code || e.Action != ActionCompanion {
				t.Fatalf("expected %s: %v", code, err)
			}
		}
	}
	requireDesktop := func() { t.Helper(); requireEngine("need_companion") }
	add("/mixed")
	requireEngine("need_local_t3")
	if bad.Load()+good.Load()+resets.Load() != 0 {
		t.Fatal("native RPC while off")
	}
	toggle(true)
	page, err := a.Feed(ctx, FeedQuery{Channel: "library"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "good::1" {
		t.Fatalf("library %v %v", page, err)
	}
	var response struct{ Sections []SearchSection }
	if call(t, c, "GET", "/api/v1/search?mode=tvbox&q=电影", nil, &response) != 200 || len(response.Sections) != 1 {
		t.Fatalf("search response %+v", response)
	}
	section := response.Sections[0]
	if len(section.Items) != 1 || section.Items[0].ID != "good::1" || good.Load() != 2 || bad.Load() != 1 {
		t.Fatalf("search %v", section)
	}
	if strings.Join(section.LocalType3, ",") != "好站" || strings.Join(section.SkippedType3, ",") != "坏站" {
		t.Fatalf("mixed search diagnostics %+v", section)
	}
	var sources struct {
		SkippedType3, LocalType3 []string
		Sites                    []tvboxSiteView
	}
	if call(t, c, "GET", "/api/v1/tvbox/sources", nil, &sources) != 200 || strings.Join(sources.SkippedType3, ",") != "坏站" || strings.Join(sources.LocalType3, ",") != "好站" || len(sources.Sites) != 1 || !sources.Sites[0].Searchable {
		t.Fatalf("sources %+v", sources)
	}
	toggle(false)
	requireEngine("need_local_t3")
	if resets.Load() != 1 || good.Load() != 2 || bad.Load() != 1 {
		t.Fatal("off did not reset and disable native engine")
	}
	// Scripts only: turning the local engine on would not help.
	add("/python")
	requireDesktop()
	toggle(true)
	_, libraryErr := a.Feed(ctx, FeedQuery{Channel: "library"})
	_, searchErr := a.Search(ctx, "电影", "")
	_, titleErr := a.(*tvboxMode).find(ctx, "电影")
	for _, err := range []error{libraryErr, searchErr, titleErr} {
		if err == nil || asError(err).Code != "unsupported" || !strings.Contains(err.Error(), "Python") {
			t.Fatalf("script-only subscription: %v", err)
		}
	}
	add("/scripts-first")
	section, err = a.Search(ctx, "电影", "")
	if err != nil || len(section.Items) != 1 || section.Items[0].ID != "dex::1" || len(section.SkippedType3) != 99 || good.Load() != 3 {
		t.Fatalf("scripts crowded out relative JAR: %+v %v", section, err)
	}
	add("/only")
	for range 2 {
		_, err := a.Search(ctx, "电影", "")
		if err == nil || asError(err).Action != ActionRetry || !strings.Contains(err.Error(), "本机") {
			t.Fatalf("local failure: %v", err)
		}
	}
	if bad.Load() != 2 {
		t.Fatalf("failed site calls: %d", bad.Load())
	}

	add("/slow")
	limited, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	section = c.searchMode(limited, ModeTVBox, "电影", "", nil)
	if len(section.Items) != 1 || section.Items[0].ID != "good::1" || strings.Join(section.SkippedType3, ",") != "坏站,慢站" {
		t.Fatalf("slow site suppressed good hits: %+v", section)
	}
	add("/only")

	// The paired desktop may install its engine without reconnecting. Even if
	// every local site failed, the next search must be able to use it.
	var ready atomic.Bool
	desktop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			http.Error(w, "unavailable", http.StatusBadGateway)
		} else if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"status":"ok"}`)
		} else {
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"vod_id":"desktop","vod_name":"电影"}]}}`)
		}
	}))
	defer desktop.Close()
	c.env.setOffload(fakeCompanionOffloader{})
	defer c.env.setOffload(nil)
	if err := a.(*tvboxMode).SetExternalEngine(desktop.URL); err != nil {
		t.Fatal(err)
	}
	requireDesktop()
	ready.Store(true)
	section, err = a.Search(ctx, "电影", "")
	if err != nil || len(section.Items) != 1 || section.Items[0].ID != "bad::desktop" || bad.Load() != 2 {
		t.Fatalf("desktop recovery %v %v, local calls %d", section, err, bad.Load())
	}
}

// A paired desktop that is switched off leaves the TV on its own: with the
// local engine on, type-3 sites run on the device without waiting on the
// desktop; with it off, the error says the desktop is offline and still
// offers the local engine (#812).
func TestTVBoxPairedDesktopOfflineFallsBackToLocalT3(t *testing.T) {
	c := startCore(t, Config{ConfigDir: t.TempDir()})
	conn := dialWS(t, c, "/api/v1/native/bridge")
	ctx := context.Background()
	var local atomic.Int32
	go func() {
		for {
			var req bridgeRequest
			if wsjson.Read(ctx, conn, &req) != nil {
				return
			}
			result := map[string]any{"code": 0}
			if req.Method == "/spider/call" {
				local.Add(1)
				result["data"] = `{"list":[{"vod_id":"1","vod_name":"电影"}]}`
			}
			if wsjson.Write(ctx, conn, map[string]any{"id": req.ID, "result": result}) != nil {
				return
			}
		}
	}()
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"spider":"./lib.jar","sites":[{"key":"good","name":"好站","api":"csp_Good","type":3,"searchable":1}]}`)
	}))
	defer sub.Close()
	var desktopHits atomic.Int32
	desktop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desktopHits.Add(1)
		http.Error(w, "switched off", http.StatusBadGateway)
	}))
	defer desktop.Close()

	a, err := c.mode(ModeTVBox)
	if err != nil {
		t.Fatal(err)
	}
	// Paired earlier: the desktop's engine URL is still set, but its event
	// stream is down, so the companion is not online.
	c.env.paired = func() bool { return true }
	c.env.setOffload(nil)
	if err := a.(*tvboxMode).SetExternalEngine(desktop.URL); err != nil {
		t.Fatal(err)
	}
	if st := call(t, c, "POST", "/api/v1/tvbox/sources", TVSourceInput{Kind: "sub", URL: strings.Replace(sub.URL, "127.0.0.1", "localhost.", 1)}, nil); st != 200 {
		t.Fatal(st)
	}

	_, err = a.Feed(ctx, FeedQuery{Channel: "library"})
	if e := asError(err); e == nil || e.Code != codeNeedLocalT3 || !strings.Contains(e.Message, "不在线") {
		t.Fatalf("local engine off: %v, want need_local_t3 saying the desktop is offline", err)
	}

	if call(t, c, "PUT", "/api/v1/settings", map[string]bool{"tvboxLocalT3": true}, nil) != 200 {
		t.Fatal("toggle")
	}
	before := desktopHits.Load()
	page, err := a.Feed(ctx, FeedQuery{Channel: "library"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "good::1" {
		t.Fatalf("library with the desktop off: %+v %v", page, err)
	}
	section, err := a.Search(ctx, "电影", "")
	if err != nil || len(section.Items) != 1 {
		t.Fatalf("search with the desktop off: %+v %v", section, err)
	}
	if desktopHits.Load() != before || local.Load() < 2 {
		t.Fatalf("desktop calls %d, local calls %d; want every call on the device", desktopHits.Load()-before, local.Load())
	}
}

// A shelled spider the paired NAS's JVM engine cannot load (it needs
// Android's DexClassLoader) answers need_local_t3 on a TV with 本机解析 T3
// off, so the app offers it in one press; the message keeps the reason and
// the original exception (#1058).
func TestTVBoxPairedDexLoaderFailureOffersLocalT3(t *testing.T) {
	c := startCore(t, Config{ConfigDir: t.TempDir()})
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"spider":"./lib.jar","sites":[{"key":"db","name":"豆瓣","api":"csp_Douban","type":3}]}`)
	}))
	defer sub.Close()
	nas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"status":"ok"}`)
			return
		}
		fmt.Fprint(w, `{"code":-1,"stage":"call","error":"站点暂不可用","detail":"com.github.catvod.spider.Init: java.lang.NoClassDefFoundError: dalvik/system/DexClassLoader"}`)
	}))
	defer nas.Close()

	a, err := c.mode(ModeTVBox)
	if err != nil {
		t.Fatal(err)
	}
	paired := true
	c.env.paired = func() bool { return paired }
	if err := a.(*tvboxMode).SetExternalEngine(nas.URL); err != nil {
		t.Fatal(err)
	}
	if st := call(t, c, "POST", "/api/v1/tvbox/sources", TVSourceInput{Kind: "sub", URL: strings.Replace(sub.URL, "127.0.0.1", "localhost.", 1)}, nil); st != 200 {
		t.Fatal(st)
	}

	_, err = a.Feed(context.Background(), FeedQuery{Channel: "library"})
	e := asError(err)
	if e == nil || e.Code != codeNeedLocalT3 || e.Action != ActionCompanion ||
		!strings.Contains(e.Message, "dalvik.system.DexClassLoader") || !strings.Contains(e.Message, "NoClassDefFoundError: dalvik/system/DexClassLoader") {
		t.Fatalf("paired TV: %+v", e)
	}

	// Not a paired TV: the same reason, without the TV's switch.
	paired = false
	_, err = a.Feed(context.Background(), FeedQuery{Channel: "library"})
	if e := asError(err); e == nil || e.Code != "upstream" || !strings.Contains(e.Message, "dalvik.system.DexClassLoader") {
		t.Fatalf("unpaired: %+v", e)
	}
}
