package companiond

import (
	"context"
	"douyin/internal/live"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIPTV(t *testing.T) {
	v := iptv{key: "test", expires: time.Now().Add(time.Minute), rooms: []live.Channel{{Platform: live.PlatformDouyin, RoomID: "123", Name: "a\n#EXTINF:bad", Group: "抖音热门"}, {Platform: live.PlatformDouyin, RoomID: "123", Group: "抖音热门"}, {Platform: live.PlatformBili, RoomID: "88"}}}
	for list, want := range map[string]int{"all.m3u": 2, "follow.m3u": 1, "douyin.m3u": 1} {
		r := httptest.NewRequest("GET", "http://nas/iptv/", nil)
		r.SetPathValue("list", list)
		w := httptest.NewRecorder()
		v.playlist(w, r)
		if w.Code != 404 {
			t.Fatal("unsigned request accepted")
		}
		r.SetPathValue("key", v.sign("playlist/"+r.PathValue("list")))
		w = httptest.NewRecorder()
		v.playlist(w, r)
		if strings.Count(w.Body.String(), "\n#EXTINF:") != want || w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
}

func TestMultiPlatformIPTV(t *testing.T) {
	rooms := []live.Channel{{Platform: live.PlatformBili, RoomID: "8", Group: "哔哩哔哩关注"}, {Platform: live.PlatformBili, RoomID: "9", Group: "哔哩哔哩热门"}}
	rooms = append(rooms, decodeDirectory(live.PlatformHuya, strings.NewReader(`{"data":{"datas":[{"profileRoom":"8","nick":"主播"}]}}`))...)
	rooms = append(rooms, decodeDirectory(live.PlatformDouyu, strings.NewReader(`{"data":{"rl":[{"rid":8,"nn":"主播"},{"rid":0}]}}`))...)
	v := iptv{key: "test", expires: time.Now().Add(time.Minute), rooms: rooms}
	for list, want := range map[string]int{"all": 4, "follow": 1, "bilibili": 2, "huya": 1, "douyu": 1} {
		r := httptest.NewRequest("GET", "http://nas/", nil)
		r.SetPathValue("list", list+".m3u")
		r.SetPathValue("key", v.sign("playlist/"+r.PathValue("list")))
		w := httptest.NewRecorder()
		v.playlist(w, r)
		if w.Code != 200 || strings.Count(w.Body.String(), "#EXTINF:") != want || list == "follow" && strings.Contains(w.Body.String(), "热门") {
			t.Fatal(list, w.Body.String())
		}
	}
}

func TestIPTVMediaHosts(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://hw3.douyucdn2.cn/live":             true,
		"https://hw3.douyucdn2.cn.example.org/live": false,
		"http://127.0.0.1/":                         false,
		"https://a.bilivideo.com/":                  false,
		"https://user@a.douyucdn.cn/":               false,
		"https://a.douyucdn.cn:9090/":               false,
	} {
		u, err := url.Parse(raw)
		if err != nil || allowMedia(live.PlatformDouyu, u) != want {
			t.Error(raw)
		}
	}
}

func TestIPTVFirstSaveAndScope(t *testing.T) {
	t.Setenv("MYDOUYIN_IPTV_BASE_URL", "")
	dir := t.TempDir()
	v, err := newIPTV(dir)
	if err != nil {
		t.Fatal(err)
	}
	v.ctx, v.cancel = context.WithCancel(t.Context())
	defer v.close()
	v.sources = nil
	w := httptest.NewRecorder()
	v.settings(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"rooms":"douyin 12 example"}`)))
	var data struct{ Paths map[string]string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Paths) != 7 {
		t.Fatal(w.Code)
	}
	if _, err = os.Stat(filepath.Join(v.dir, "iptv-rooms.json")); err != nil {
		t.Fatal(err)
	}
	for list, path := range data.Paths {
		for other := range data.Paths {
			if other == list {
				continue
			}
			r := httptest.NewRequest("GET", path, nil)
			r.SetPathValue("key", strings.Split(path, "/")[2])
			r.SetPathValue("list", other)
			w = httptest.NewRecorder()
			v.playlist(w, r)
			if w.Code != 404 {
				t.Fatalf("%s allowed %s", list, other)
			}
		}
	}
	for _, base := range []string{"", "https://tv.example:443"} {
		t.Setenv("MYDOUYIN_IPTV_BASE_URL", base)
		next, err := newIPTV(dir)
		if err != nil || next.key != v.key {
			t.Fatal("unstable key", err)
		}
		next.ctx, next.cancel = context.WithCancel(t.Context())
		next.sources = nil
		r := httptest.NewRequest("GET", "https://nas"+data.Paths["douyin.m3u"], nil)
		expected := "https://nas"
		if base != "" {
			r.TLS = nil
			expected = base
		}
		r.Header.Set("X-Forwarded-Proto", "http")
		r.SetPathValue("list", "douyin.m3u")
		r.SetPathValue("key", strings.Split(r.URL.Path, "/")[2])
		w = httptest.NewRecorder()
		next.playlist(w, r)
		next.close()
		if w.Code != 200 || !strings.Contains(w.Body.String(), expected+"/iptv/") {
			t.Fatal(w.Body.String())
		}
	}
}

func TestIPTVRefreshLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	v := &iptv{dir: t.TempDir(), ctx: ctx, cancel: cancel}
	started := make(chan struct{})
	stopped := make(chan struct{})
	v.sources = []func(context.Context) []live.Channel{func(ctx context.Context) []live.Channel { close(started); <-ctx.Done(); close(stopped); return nil }}
	go v.channels(ctx)
	<-started
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		v.settings(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"rooms":"huya 1"}`)))
		done <- w.Code
	}()
	select {
	case code := <-done:
		if code != 200 {
			t.Fatal(code)
		}
	case <-time.After(time.Second):
		cancel()
		t.Fatal("PUT blocked")
	}
	v.close()
	select {
	case <-stopped:
	default:
		t.Fatal("refresh still running")
	}
}

func TestIPTVFailedRefresh(t *testing.T) {
	v := &iptv{dir: t.TempDir(), ctx: t.Context(), batches: [][]live.Channel{{{Group: "抖音热门"}, {Group: "抖音关注"}}}, sources: []func(context.Context) []live.Channel{func(context.Context) []live.Channel { return nil }}}
	if got := v.channels(t.Context()); len(got) != 1 || got[0].Group != "抖音热门" {
		t.Fatal(got)
	}
}
