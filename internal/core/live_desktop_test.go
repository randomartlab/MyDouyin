package core

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/live"
)

func TestDesktopLiveFollowsStayPersistedButHiddenOnTV(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return &fakeLiveBili{} })
	c := startCore(t, Config{})
	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	m := a.(*liveMode)
	// This test exercises local follows and TV filtering without upstream calls.
	m.dy = nil
	store := m.hub.Follows()
	twitchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read the query, or the server may close the connection the next
		// POST reuses, which fails it with EOF and leaves Twitch offline.
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"data":{"user":{"login":"example","stream":{"title":"Twitch"}}}}`))
	}))
	defer twitchServer.Close()
	m.hub.Twitch().GQLURL = twitchServer.URL
	for _, ch := range []live.Channel{
		{Platform: live.PlatformYouTube, RoomID: "UCAbCdEfGhIjKlMnOpQrStUv", Name: "Desktop match", Group: "Desktop only", Pinned: true, RemarkLocked: true},
		{Platform: live.PlatformTwitch, RoomID: "example", Name: "TV match", Group: "TV Twitch"},
		{Platform: live.PlatformBili, RoomID: "6", Name: "TV match", Group: "TV group"},
	} {
		if _, added, err := store.Add(ch); err != nil || !added {
			t.Fatalf("seed follow: added=%v err=%v", added, err)
		}
	}
	file := filepath.Join(c.env.profileDir, "live-follows.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []live.Platform{live.PlatformYouTube} {
		if _, ok := m.hub.Provider(p); ok {
			t.Errorf("TV configured desktop provider %s", p)
		}
	}
	if _, ok := m.hub.Provider(live.PlatformTwitch); !ok {
		t.Fatal("upstream Twitch provider missing on TV")
	}
	var tabs struct{ Channels []ChannelTab }
	if code := call(t, c, http.MethodGet, "/api/v1/modes/live/channels", nil, &tabs); code != http.StatusOK {
		t.Fatalf("channels HTTP %d", code)
	}
	groupFound := false
	for _, tab := range tabs.Channels {
		if tab.ID == "youtube" || tab.ID == "group:Desktop only" {
			t.Errorf("desktop tab exposed: %+v", tab)
		}
		groupFound = groupFound || tab.ID == "group:TV group"
	}
	if !groupFound {
		t.Fatal("TV follow group missing")
	}
	for _, channel := range []string{"all", "live", "group:TV group", "group:Desktop only", "Desktop only"} {
		var page FeedPage
		if code := call(t, c, http.MethodGet, "/api/v1/modes/live/feed?channel="+url.QueryEscape(channel), nil, &page); code != http.StatusOK {
			t.Fatalf("feed %q HTTP %d", channel, code)
		}
		want := 1
		if channel == "all" || channel == "live" {
			want = 2
		}
		if channel == "group:Desktop only" || channel == "Desktop only" {
			want = 0
		}
		if len(page.Items) != want || want == 1 && page.Items[0].ID != "bilibili:6" {
			t.Errorf("feed %q = %+v", channel, page.Items)
		}
		for _, item := range page.Items {
			if item.ID != "bilibili:6" && item.ID != "twitch:example" {
				t.Errorf("unexpected TV feed item %q", item.ID)
			}
		}
	}
	for _, query := range []string{"match", "youtube:UCAbCdEfGhIjKlMnOpQrStUv", "yt:@Example", "https://www.youtube.com/@Example/live", "https://youtu.be/AbCdEfGhI_1"} {
		section, err := m.Search(t.Context(), query, "")
		if err != nil {
			t.Fatalf("search %q: %v", query, err)
		}
		want := 0
		if query == "match" {
			want = 2
		}
		if len(section.Items) != want || want == 1 && section.Items[0].ID != "bilibili:6" {
			t.Errorf("search %q = %+v", query, section.Items)
		}
	}
	for _, query := range []string{"twitch:example", "https://www.twitch.tv/example/videos"} {
		section, err := m.Search(t.Context(), query, "")
		if err != nil || len(section.Items) != 1 || section.Items[0].ID != "twitch:example" {
			t.Errorf("Twitch TV search %q = %+v, %v", query, section.Items, err)
		}
	}
	for _, id := range []string{"youtube:UCAbCdEfGhIjKlMnOpQrStUv"} {
		if code := call(t, c, http.MethodGet, "/api/v1/modes/live/detail?id="+url.QueryEscape(id), nil, nil); code != http.StatusBadRequest {
			t.Errorf("desktop detail %q HTTP %d", id, code)
		}
		if code := call(t, c, http.MethodPost, "/api/v1/play", PlayRequest{Source: ModeLive, ID: id}, nil); code != http.StatusBadRequest {
			t.Errorf("desktop play %q HTTP %d", id, code)
		}
		for _, on := range []bool{true, false} {
			if code := call(t, c, http.MethodPost, "/api/v1/play/interact", Interaction{Source: ModeLive, ID: id, Action: "follow", On: on}, nil); code != http.StatusBadRequest {
				t.Errorf("desktop follow %q on=%v HTTP %d", id, on, code)
			}
		}
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("TV reads or rejected mutations changed persisted follows: err=%v", err)
	}
	reloaded, err := live.NewFollowStore(file)
	if err != nil || len(reloaded.List()) != 3 {
		t.Fatalf("desktop follows did not survive reload: err=%v", err)
	}
}

func TestDesktopLiveCompanionImportPreservesHiddenFollows(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return &fakeLiveBili{} })
	c := startCore(t, Config{})
	file := filepath.Join(c.env.profileDir, "live-follows.json")
	backup, err := live.ExportBackup([]live.Channel{
		{Platform: live.PlatformYouTube, RoomID: "UCAbCdEfGhIjKlMnOpQrStUv", Name: "Upper channel", Group: "Desktop only"},
		{Platform: live.PlatformYouTube, RoomID: "UCabCdEfGhIjKlMnOpQrStUv", Name: "Lower channel", Group: "Desktop only"},
		{Platform: live.PlatformTwitch, RoomID: "example", Name: "Twitch channel", Group: "TV group"},
		{Platform: live.PlatformBili, RoomID: "6", Group: "TV group"},
	}, []string{"Desktop only", "TV group"})
	if err != nil {
		t.Fatal(err)
	}
	// Cover the import before ModeLive loads, and then the loaded-store merge.
	for _, loaded := range []bool{false, true} {
		if loaded {
			if _, err := c.mode(ModeLive); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.importLiveFollows(file, backup); err != nil {
			t.Fatal(err)
		}
		store, err := live.NewFollowStore(file)
		if err != nil || len(store.List()) != 4 {
			t.Fatalf("import loaded=%v lost desktop follows or channel case: err=%v", loaded, err)
		}
	}
	a, err := c.mode(ModeLive)
	if err != nil {
		t.Fatal(err)
	}
	twitchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"user":{"login":"example","stream":{"title":"Twitch"}}}}`))
	}))
	defer twitchServer.Close()
	a.(*liveMode).hub.Twitch().GQLURL = twitchServer.URL
	page, err := a.Feed(t.Context(), FeedQuery{Channel: "all"})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("imported TV feed = %+v, %v", page.Items, err)
	}
	for _, item := range page.Items {
		if item.ID != "bilibili:6" && item.ID != "twitch:example" {
			t.Errorf("unexpected imported TV follow %q", item.ID)
		}
	}
}

func TestTwitchInputsRemainAvailableOnTV(t *testing.T) {
	if !isTVLivePlatform(live.PlatformTwitch) || isTVLivePlatform(live.PlatformYouTube) {
		t.Fatal("desktop platform filtering changed upstream Twitch support")
	}
	for _, input := range []string{"twitch:example", "https://www.twitch.tv/example/videos", "https://player.twitch.tv/?channel=example"} {
		if isDesktopLiveInput(input) || !isPlayableParsedLive(live.ParseInput(input, "")) {
			t.Errorf("TV rejected Twitch input %q", input)
		}
	}
	if p, room, err := parseLiveRoomID("twitch:example"); err != nil || p != live.PlatformTwitch || room != "example" {
		t.Fatalf("Twitch room ID = %s:%s, %v", p, room, err)
	}
}
