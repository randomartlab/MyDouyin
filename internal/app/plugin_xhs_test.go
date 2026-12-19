package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/media"
	"douyin/internal/plugin"
)

func TestPluginXHSPlaybackMirrorsAndNoteSteps(t *testing.T) {
	// Note IDs as the site writes them; the server answers with the short name.
	ids := map[string]string{"a": "6b240001000000000000000a", "b": "6b240001000000000000000b", "c": "6b240001000000000000000c"}
	names := map[string]string{}
	for n, id := range ids {
		names[id] = n
	}
	var mu sync.Mutex
	var feeds, opened []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/sns/web/v1/feed" {
			io.WriteString(w, `{"code":0,"success":true,"data":{}}`)
			return
		}
		var req struct {
			ID string `json:"source_note_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		req.ID = names[req.ID]
		mu.Lock()
		feeds = append(feeds, req.ID)
		mu.Unlock()
		fmt.Fprintf(w, `{"code":0,"success":true,"data":{"items":[{"note_card":{"type":"video","title":"%[1]s","video":{"media":{"stream":{"EF4":[
		{"height":720,"audio_codec":"aac","master_url":"https://bad/%[1]s/720","backup_urls":["https://ok/%[1]s/720"]},
		{"height":1080,"audio_codec":"aac","master_url":"https://bad/%[1]s/1080","backup_urls":["https://ok/%[1]s/1080"]}
		]}}}}}]}}`, req.ID)
	}))
	defer srv.Close()
	env := newPluginTestEnv(t)
	a := env.a
	reg := a.ensurePluginRegistry()
	bundle, ok := plugin.BuiltinBundle("xhs")
	if !ok {
		t.Fatal("missing XHS seed")
	}
	if _, err := reg.Install(bundle); err != nil {
		t.Fatal(err)
	}
	inst, err := reg.NewInstance("xhs", plugin.RuntimeConfig{BaseURL: srv.URL, ProfileDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	p := newPluginApp("xhs", inst.Manifest(), inst, inst.History(), "")
	a.plugins = map[string]*pluginApp{"xhs": p}
	a.mode = p.mode()
	a.volume, a.muted = 0.65, false
	a.openPluginStream = func(_ context.Context, url string, opts media.StreamOptions, _ bool) (players, error) {
		mu.Lock()
		opened = append(opened, url)
		mu.Unlock()
		if strings.HasPrefix(url, "https://bad/") && url != "https://bad/b/720" {
			return players{}, errors.New("primary unavailable")
		}
		if opts.Headers["Referer"] == "" {
			t.Error("missing playback referer")
		}
		vp := newFakePluginClockVideo(time.Minute)
		vp.SetMuted(true)
		return players{vp: vp}, nil
	}
	p.wf.seq = &pluginCardList{items: []plugin.CatalogCard{{ID: "xhs:" + ids["a"]}, {ID: "xhs:" + ids["b"]}, {ID: "xhs:" + ids["c"], ContentKind: plugin.ContentKindGallery}}}
	waitVideo := func(url string) {
		t.Helper()
		drainPostedUntil(t, a, 5*time.Second, func() bool {
			return p.player != nil && p.player.detailLoaded && !p.player.loading && (p.player.pl.vp != nil || p.player.errMsg != "")
		})
		pl := p.player
		if pl.stream.StreamURL != url || len(pl.lines) != 2 {
			t.Fatalf("got %q, lines=%d err=%s", pl.stream.StreamURL, len(pl.lines), pl.errMsg)
		}
		v := pl.pl.vp.(*fakePluginClockVideo)
		if !v.Playing() || v.muted || v.vol != a.volume {
			t.Fatalf("playing=%v muted=%v volume=%v", v.Playing(), v.muted, v.vol)
		}
	}
	a.pluginOpenCardFor(p, p.wf.seq.items[0])
	waitVideo("https://ok/a/1080")
	a.pluginSelectLine(p, p.player, p.player.lines[1])
	waitVideo("https://ok/a/720")
	for range 3 {
		a.pluginTick(p, p.player, 2*time.Second, time.Minute)
	}
	drainPostedUntil(t, a, 5*time.Second, func() bool { return !p.preloadingNote })
	mu.Lock()
	beforeStep := slices.Clone(feeds)
	mu.Unlock()
	if !slices.Equal(beforeStep, []string{"a", "b"}) {
		t.Fatalf("open and preload requests: %v", beforeStep)
	}
	a.pluginNoteStep(p, "xhs:"+ids["a"], 1)
	waitVideo("https://bad/b/720")
	vp := p.player.pl.vp.(*fakePluginClockVideo)
	vp.mu.Lock()
	vp.err = errors.New("CDN interrupted")
	vp.mu.Unlock()
	a.pluginTick(p, p.player, 2*time.Second, time.Minute)
	waitVideo("https://ok/b/720")
	a.pluginTick(p, p.player, 2*time.Second, time.Minute)
	if p.preloadingNote {
		t.Fatal("preloaded a gallery")
	}
	a.pluginNoteStep(p, "xhs:"+ids["b"], -1)
	waitVideo("https://ok/a/720")
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(feeds, beforeStep) {
		t.Fatalf("repeated feed: %v", feeds)
	}
	if !slices.Equal(opened, []string{"https://bad/a/1080", "https://ok/a/1080", "https://bad/a/720", "https://ok/a/720", "https://bad/b/720", "https://ok/b/720", "https://bad/a/720", "https://ok/a/720"}) {
		t.Fatalf("opened URLs: %v", opened)
	}
}
