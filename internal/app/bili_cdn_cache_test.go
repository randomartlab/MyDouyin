package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

func TestBiliCDNPlaybackCache(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, biliAccelFile)
	if err := os.WriteFile(file, []byte(`{"on":true,"mirrors":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &app{dir: dir}
	p := a.biliAccelPrefs()
	if !p.On || !p.Mirrors || p.CDN != nil {
		t.Fatalf("legacy prefs: %+v", p)
	}
	fast, slow := biliMirrorHosts[0], biliMirrorHosts[1]
	now := time.Now()
	a.recordBiliCDN([]media.DASHNodeStat{{Host: fast, Mbps: 5, Observed: now}, {Host: slow, Mbps: 1, Observed: now}, {Host: "edge.mcdn.bilivideo.com", Mbps: 50, Observed: now}})
	p = loadBiliAccelPrefs(dir)
	if !p.On || !p.Mirrors || len(p.CDN.Nodes) != 2 {
		t.Fatalf("round trip: %+v", p)
	}
	base := "https://source.bilivideo.com/upgcxcode/test.m4s?" + biliTestQuery
	open := func(want string) {
		t.Helper()
		restarted := &app{dir: dir}
		bp := &biliPlayer{}
		src := &media.DASHSource{Video: media.DASHTrack{URLs: []string{base}}, Audio: &media.DASHTrack{URLs: []string{base}}}
		restarted.biliAccelStart(bp)(src)
		defer bp.accel.stop()
		if src.Accel == nil || !slices.Equal(src.Video.URLs, src.Audio.URLs) || src.Video.URLs[0] != "https://"+want+"/upgcxcode/test.m4s?"+biliTestQuery {
			t.Fatalf("wrong first host, want %s, got %v", want, src.Video.URLs)
		}
	}
	open(fast)
	p.CDN.Pinned = slow
	a.saveBiliAccel(p)
	open(slow)
	a.recordBiliCDN([]media.DASHNodeStat{{Host: slow, Failed: true, Observed: time.Now()}})
	open(fast)
	if cfg := p.CDN.config(now.Add(2 * biliCDNTTL)); len(cfg.Nodes) != 0 || cfg.Preferred != "" {
		t.Fatal("expired samples still preferred")
	}
	if got := biliRankURLs([]string{base}, false, p.CDN.config(time.Now())); !slices.Equal(got, []string{base}) {
		t.Fatal("mirrors added while disabled")
	}
}

type biliCDNTestService struct {
	*stubBiliService
	client *http.Client
}

func (s *biliCDNTestService) MediaClient() *http.Client { return s.client }

func TestBiliCDNSettingsSequential(t *testing.T) {
	var active, peak, calls atomic.Int32
	var block atomic.Bool
	winner := biliMirrorHosts[2]
	svc := &biliCDNTestService{stubBiliService: &stubBiliService{
		detailFn: func(context.Context, string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{CID: 12}}, nil
		},
		playURLFn: func(context.Context, string, int64, int) (bili.Playback, error) {
			return bili.Playback{DASH: &bili.DASHStream{Video: bili.DASHMedia{URLs: []string{"https://recent.bilivideo.com/upgcxcode/test.m4s?sample=1"}}}, MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"}}, nil
		},
	}, client: &http.Client{Transport: startupTransport(func(r *http.Request) (*http.Response, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for prev := peak.Load(); n > prev && !peak.CompareAndSwap(prev, n); prev = peak.Load() {
		}
		calls.Add(1)
		if r.Header.Get("Range") != "bytes=0-32767" || r.Referer() == "" || r.URL.RawQuery != "sample=1" {
			t.Error("incorrect probe range or missing request metadata")
		}
		if block.Load() {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		if r.URL.Host != winner {
			time.Sleep(25 * time.Millisecond)
		}
		resp := &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {"bytes 0-32767/100000"}}, Body: io.NopCloser(bytes.NewReader(make([]byte, biliCDNBytes)))}
		if r.URL.Host == biliMirrorHosts[0] {
			resp.StatusCode = 403
		}
		return resp, nil
	})}}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.SetSize(1440, 960)
	a.dir = t.TempDir()
	a.switchMode(modeBili)
	tt.Frame()
	a.biliCDN.remember([]string{"https://upos-hz-mirrorakam.akamaized.net/upgcxcode/test.m4s", "https://example.org/test.m4s"})
	a.openModeSettings(modeBili)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
	}
	tt.Scroll(800, 480, 0, 340)
	tt.Frame()
	click("CDN 节点测速与优选")
	if !tt.HasText(winner) || !tt.HasText("upos-hz-mirrorakam.akamaized.net") || !tt.HasText("未测速") {
		t.Fatal("missing untested mirrors")
	}
	click("逐条测速并优选")
	waitUntil(t, a, tt, "test complete", func() bool { return tt.HasText("测速完成") })
	if peak.Load() != 1 || int(calls.Load()) != len(biliMirrorHosts)+2 {
		t.Fatalf("peak %d, calls %d", peak.Load(), calls.Load())
	}
	cache := loadBiliAccelPrefs(a.dir).CDN
	best := cache.Nodes[winner]
	if best.LatencyMS == 0 || !cache.Nodes[biliMirrorHosts[0]].Failed || !tt.HasText("首选节点") || !tt.HasText("节点不可用") {
		t.Fatalf("results: %+v", cache)
	}
	for host, n := range cache.Nodes {
		if host != winner && n.Mbps >= best.Mbps {
			t.Fatalf("expected fastest %s, got %+v", winner, cache)
		}
	}
	raw, err := os.ReadFile(filepath.Join(a.dir, biliAccelFile))
	if err != nil || bytes.Contains(raw, []byte("sample=1")) {
		t.Fatal("expected hostname-only records")
	}
	click("设为首选")
	if loadBiliAccelPrefs(a.dir).CDN.Pinned == "" || !tt.HasText("手动优选") {
		t.Fatal("pin not saved")
	}
	before := calls.Load()
	block.Store(true)
	click("逐条测速并优选")
	waitUntil(t, a, tt, "first probe", func() bool { return calls.Load() > before && tt.HasText("测速中") })
	click("取消测速")
	waitUntil(t, a, tt, "cancel", func() bool { return tt.HasText("已取消测速") })
	if calls.Load() != before+1 || active.Load() != 0 || loadBiliAccelPrefs(a.dir).CDN.Pinned == "" {
		t.Fatal("cancel lost preference or left probes running")
	}
	click("自动优选")
	if loadBiliAccelPrefs(a.dir).CDN.Pinned != "" {
		t.Fatal("pin survived auto select")
	}
	click("清除测速记录")
	if loadBiliAccelPrefs(a.dir).CDN != nil || !tt.HasText("未测速") {
		t.Fatal("results survived clear")
	}
}
