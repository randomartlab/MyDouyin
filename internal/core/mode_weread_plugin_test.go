package core

import (
	"net/http"
	"testing"

	"douyin/internal/plugin"
)

// MyWXRead's only channel is the shelf, served by the plugin's homeFeed.
// Declared as a grid it was routed to browseCatalog with an empty query and
// TV showed an empty page both when opening the mode and on the 书架 tab.
func TestWeReadShelfChannelServesHomeFeed(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	m, ok := c.Plugins().Manifest("weread")
	if !ok {
		t.Fatal("builtin weread manifest missing")
	}
	fake := &fakeDongpianInstance{}
	c.Plugins().RegisterCustom(m, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		fake.M = m
		return fake, nil
	})
	for _, path := range []string{"/api/v1/modes/weread/feed", "/api/v1/modes/weread/feed?channel=shelf"} {
		var page FeedPage
		if st := call(t, c, "GET", path, nil, &page); st != http.StatusOK {
			t.Fatalf("%s status = %d", path, st)
		}
		if len(page.Shelves) == 0 {
			t.Fatalf("%s returned no shelves: %+v", path, page)
		}
	}
}
