package core

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
)

func TestCoreSuspendAndResumeRecoversClosedAPIListener(t *testing.T) {
	c := startCore(t, Config{})
	info1 := c.Info()
	if info1.APIBaseURL == "" || info1.MediaBaseURL == "" {
		t.Fatalf("initial Info missing URLs: %+v", info1)
	}

	// Simulate iOS backgrounding followed by OS listener reclamation.
	c.Suspend()
	c.mu.Lock()
	ln := c.apiLn
	c.mu.Unlock()
	if ln == nil {
		t.Fatal("expected Core.apiLn to be tracked")
	}
	_ = ln.Close()

	if probeCoreAPIHealth(info1.APIBaseURL, info1.Token, 250*time.Millisecond) {
		t.Fatalf("expected health probe to fail after closing apiLn on %s", info1.APIBaseURL)
	}

	// Occupy the previous API port so Resume exercises fallback to a fresh port.
	u, err := url.Parse(info1.APIBaseURL)
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := net.Listen("tcp", u.Host)
	if err != nil {
		t.Fatalf("occupy previous api port %s: %v", u.Host, err)
	}
	defer blocker.Close()

	info2 := c.Resume()
	if info2.APIBaseURL == "" || info2.APIBaseURL == info1.APIBaseURL {
		t.Fatalf("Resume did not rebind onto a new port: before=%q after=%q", info1.APIBaseURL, info2.APIBaseURL)
	}
	if !probeCoreAPIHealth(info2.APIBaseURL, info2.Token, time.Second) {
		t.Fatalf("recovered API endpoint %s failed /api/v1/health", info2.APIBaseURL)
	}

	var health map[string]any
	if st := call(t, c, http.MethodGet, "/api/v1/health", nil, &health); st != http.StatusOK || health["ok"] != true {
		t.Fatalf("GET /api/v1/health after Resume: status=%d body=%+v", st, health)
	}
}

func TestDouyinVODPlayRefreshesOn403AndStaleCache(t *testing.T) {
	freshMP4 := append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'}, bytes.Repeat([]byte{'v'}, 4096)...)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/expired-403.mp4":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/stale-410.mp4":
			http.Error(w, "gone", http.StatusGone)
		case "/fresh.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "fresh.mp4", time.Unix(1700000000, 0), bytes.NewReader(freshMP4))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	dir := t.TempDir()
	e := &env{
		dataDir:    dir,
		cacheDir:   dir,
		profileDir: dir,
		apiBase:    "http://127.0.0.1:43210",
		token:      "tok",
		settings:   openSettings(dir + "/settings.json"),
	}

	t.Run("403 refreshes expired CDN URL once and succeeds", func(t *testing.T) {
		var refreshes atomic.Int32
		m := &dyMode{
			e:      e,
			videos: newVideoCache(),
			fetchVideo: func(id string) (dy.Video, error) {
				refreshes.Add(1)
				return dy.Video{ID: id, Desc: "refreshed", PlayURL: cdn.URL + "/fresh.mp4"}, nil
			},
		}
		m.videos.put("v403", dy.Video{ID: "v403", Desc: "stale", PlayURL: cdn.URL + "/expired-403.mp4"})

		scope := newScope(e)
		defer scope.release()
		sess, err := m.Play(context.Background(), scope, PlayRequest{ID: "v403"})
		if err != nil {
			t.Fatalf("dyMode.Play after 403 refresh: %v", err)
		}
		if refreshes.Load() != 1 {
			t.Fatalf("fetchVideo calls = %d, want 1", refreshes.Load())
		}
		if sess.StreamURL == "" {
			t.Fatal("expected non-empty StreamURL")
		}
		got, ok := m.videos.get("v403")
		if !ok || got.PlayURL != cdn.URL+"/fresh.mp4" {
			t.Fatalf("videoCache not updated with refreshed PlayURL: %+v", got)
		}
	})

	t.Run("cached entry older than 10m refreshes on upstream error", func(t *testing.T) {
		var refreshes atomic.Int32
		m := &dyMode{
			e:      e,
			videos: newVideoCache(),
			fetchVideo: func(id string) (dy.Video, error) {
				refreshes.Add(1)
				return dy.Video{ID: id, Desc: "refreshed-stale", PlayURL: cdn.URL + "/fresh.mp4"}, nil
			},
		}
		m.videos.putAt("vstale", dy.Video{ID: "vstale", Desc: "old", PlayURL: cdn.URL + "/stale-410.mp4"}, time.Now().Add(-15*time.Minute))

		scope := newScope(e)
		defer scope.release()
		sess, err := m.Play(context.Background(), scope, PlayRequest{ID: "vstale"})
		if err != nil {
			t.Fatalf("dyMode.Play after stale refresh: %v", err)
		}
		if refreshes.Load() != 1 {
			t.Fatalf("fetchVideo calls = %d, want 1", refreshes.Load())
		}
		if sess.StreamURL == "" {
			t.Fatal("expected non-empty StreamURL")
		}
	})

	t.Run("TikTok 403 refreshes expired CDN URL once and succeeds", func(t *testing.T) {
		var refreshes atomic.Int32
		m := &ttMode{
			e:      e,
			videos: newVideoCache(),
			fetchVideo: func(id string) (dy.Video, error) {
				refreshes.Add(1)
				return dy.Video{ID: id, Desc: "tt-fresh", PlayURL: cdn.URL + "/fresh.mp4"}, nil
			},
		}
		m.videos.put("tt403", dy.Video{ID: "tt403", Desc: "tt-stale", PlayURL: cdn.URL + "/expired-403.mp4"})

		scope := newScope(e)
		defer scope.release()
		sess, err := m.Play(context.Background(), scope, PlayRequest{ID: "tt403"})
		if err != nil {
			t.Fatalf("ttMode.Play after 403 refresh: %v", err)
		}
		if refreshes.Load() != 1 {
			t.Fatalf("TikTok fetchVideo calls = %d, want 1", refreshes.Load())
		}
		if sess.StreamURL == "" {
			t.Fatal("expected non-empty StreamURL")
		}
	})
}

func TestParseDouyinEmojiSegmentsSplitsKnownBracketsOnly(t *testing.T) {
	emojiMap := map[string]string{
		"[捂脸]": "https://p3-pc-sign.douyinpic.com/face/wulian.png",
		"[赞]":  "https://p3-pc-sign.douyinpic.com/face/zan.png",
	}
	segs := parseDouyinEmojiSegments(nil, ModeDouyin, "太好笑了[捂脸][未知][赞]!", emojiMap)
	if len(segs) != 5 {
		t.Fatalf("len(segs) = %d, want 5: %+v", len(segs), segs)
	}
	if segs[0].Kind != "text" || segs[0].Text != "太好笑了" {
		t.Fatalf("segs[0] = %+v", segs[0])
	}
	if segs[1].Kind != "emote" || segs[1].Text != "[捂脸]" || segs[1].URL != emojiMap["[捂脸]"] {
		t.Fatalf("segs[1] = %+v", segs[1])
	}
	if segs[2].Kind != "text" || segs[2].Text != "[未知]" {
		t.Fatalf("segs[2] = %+v", segs[2])
	}
	if segs[3].Kind != "emote" || segs[3].Text != "[赞]" || segs[3].URL != emojiMap["[赞]"] {
		t.Fatalf("segs[3] = %+v", segs[3])
	}
	if segs[4].Kind != "text" || segs[4].Text != "!" {
		t.Fatalf("segs[4] = %+v", segs[4])
	}
}
