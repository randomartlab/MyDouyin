package companiond

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"douyin/internal/live"
)

func TestDesktopLiveFollowsHiddenFromIPTVAndXtreamWithoutDeletingStore(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("MYDOUYIN_IPTV_BASE_URL", "")
	v, err := newIPTV(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v.ctx, v.cancel = context.WithCancel(t.Context())
	t.Cleanup(v.close)
	v.sources = nil
	file := filepath.Join(v.dir, "live-follows.json")
	store, err := live.NewFollowStore(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []live.Channel{
		{Platform: live.PlatformYouTube, RoomID: "UCAbCdEfGhIjKlMnOpQrStUv", Name: "Desktop YouTube"},
		{Platform: live.PlatformTwitch, RoomID: "example", Name: "TV Twitch"},
		{Platform: live.PlatformHuya, RoomID: "123", Name: "TV Huya"},
		{Platform: live.PlatformDouyu, RoomID: "456", Name: "TV Douyu"},
		{Platform: live.PlatformBili, RoomID: "789", Name: "TV Bili"},
		{Platform: live.PlatformDouyin, RoomID: "101", Name: "TV Douyin"},
	} {
		if _, added, err := store.Add(ch); err != nil || !added {
			t.Fatalf("seed follow: added=%v err=%v", added, err)
		}
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"all.m3u", "live.m3u", "follow.m3u", "huya.m3u", "douyu.m3u", "bilibili.m3u", "douyin.m3u"} {
		r := httptest.NewRequest(http.MethodGet, "http://nas/iptv/", nil)
		r.SetPathValue("list", list)
		r.SetPathValue("key", v.sign("playlist/"+list))
		w := httptest.NewRecorder()
		v.playlist(w, r)
		want := 1
		if list == "all.m3u" || list == "live.m3u" || list == "follow.m3u" {
			want = 5
		}
		body := w.Body.String()
		if w.Code != http.StatusOK || strings.Count(body, "#EXTINF:") != want || strings.Contains(body, "youtube") || strings.Contains(body, "Desktop") {
			t.Errorf("playlist %s HTTP %d: %s", list, w.Code, body)
		}
		if want == 5 && !strings.Contains(body, "twitch/example") {
			t.Errorf("playlist %s lost upstream Twitch follow: %s", list, body)
		}
	}
	x := &xtream{media: &xtMedia{source: v}, recent: map[int]xtEntry{}}
	channels := x.channels(httptest.NewRequest(http.MethodGet, "http://nas/player_api.php", nil))
	if len(channels) != 5 || len(x.recent) != 5 {
		t.Fatalf("Xtream channels=%+v recent=%+v", channels, x.recent)
	}
	for _, ch := range channels {
		if live.IsDesktopOnly(ch.room.Platform) || strings.Contains(ch.Name, "Desktop") {
			t.Errorf("Xtream exposed desktop follow: %+v", ch)
		}
	}
	if !validIPTVRoom(live.PlatformTwitch, "example") {
		t.Error("upstream Twitch follow rejected as IPTV room")
	}
	for _, platform := range []live.Platform{live.PlatformYouTube} {
		if validIPTVRoom(platform, "example") {
			t.Errorf("desktop platform %s accepted as IPTV room", platform)
		}
		r := httptest.NewRequest(http.MethodGet, "http://nas/iptv/", nil)
		r.SetPathValue("platform", string(platform))
		r.SetPathValue("room", "example")
		r.SetPathValue("key", v.sign(string(platform)+"/example"))
		w := httptest.NewRecorder()
		v.play(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("signed desktop playback %s HTTP %d", platform, w.Code)
		}
		w = httptest.NewRecorder()
		v.settings(w, httptest.NewRequest(http.MethodPut, "http://nas/admin/api/iptv", strings.NewReader(`{"rooms":"`+string(platform)+` example Desktop"}`)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("desktop IPTV settings %s HTTP %d", platform, w.Code)
		}
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("IPTV/Xtream changed persisted desktop follows: err=%v", err)
	}
	reloaded, err := live.NewFollowStore(file)
	if err != nil || len(reloaded.List()) != 6 {
		t.Fatalf("desktop follows did not survive reload: err=%v", err)
	}
}
