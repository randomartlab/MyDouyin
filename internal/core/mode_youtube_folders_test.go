package core

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"douyin/internal/yt"
)

// fakeYTPlaylists is a signed-in account with playlists holding videos, as
// YouTube keeps them.
type fakeYTPlaylists struct {
	*fakeYTAccounts
	lists []yt.OwnPlaylist
	held  map[string][]string // playlist → videos
}

func (f *fakeYTPlaylists) Playlists(_ context.Context, videoID string) ([]yt.OwnPlaylist, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.lists)
	for i := range out {
		out[i].Contains = slices.Contains(f.held[out[i].ID], videoID)
	}
	return out, nil
}

func (f *fakeYTPlaylists) SetInPlaylist(_ context.Context, list, videoID string, in bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held[list] = slices.DeleteFunc(f.held[list], func(v string) bool { return v == videoID })
	if in {
		f.held[list] = append(f.held[list], videoID)
	}
	return nil
}

func (f *fakeYTPlaylists) CreatePlaylist(_ context.Context, title string, private bool, videoID string) (yt.OwnPlaylist, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := yt.OwnPlaylist{ID: "PLnew", Title: title, Private: private}
	f.lists = append(f.lists, p)
	if videoID != "" {
		f.held[p.ID] = []string{videoID}
		p.Contains = true
	}
	return p, nil
}

func (f *fakeYTPlaylists) AddToWatchLater(ctx context.Context, id string) error {
	_ = f.fakeYTAccounts.AddToWatchLater(ctx, id)
	return f.SetInPlaylist(ctx, yt.WatchLaterID, id, true)
}

func (f *fakeYTPlaylists) RemoveFromWatchLater(ctx context.Context, id string) error {
	_ = f.fakeYTAccounts.RemoveFromWatchLater(ctx, id)
	return f.SetInPlaylist(ctx, yt.WatchLaterID, id, false)
}

func startYTPlaylistsCore(t *testing.T) (*Core, *fakeYTPlaylists) {
	t.Helper()
	fake := &fakeYTPlaylists{
		fakeYTAccounts: &fakeYTAccounts{fakeYT: &fakeYT{ws: fakeWatch()}, saved: []yt.SavedAccount{
			{ID: "dev-a", Account: yt.Account{Name: "Alice"}, Active: true},
		}},
		lists: []yt.OwnPlaylist{{ID: yt.WatchLaterID, Title: "稍后观看", Private: true}, {ID: "PLtrade", Title: "交易"}},
		held:  map[string][]string{"PLtrade": {"LXb3EKWsInQ"}},
	}
	swap(t, &newYTService, func(yt.Config) yt.Service { return fake })
	return startCore(t, Config{}), fake
}

type foldersResponse struct {
	Folders []CollectFolder `json:"folders"`
}

const ytFolderVideo = "dQw4w9WgXcQ"

func ytFolders(t *testing.T, c *Core) []CollectFolder {
	t.Helper()
	var out foldersResponse
	if code := call(t, c, "GET", "/api/v1/modes/youtube/folders?id="+ytFolderVideo, nil, &out); code != http.StatusOK {
		t.Fatalf("folders: HTTP %d", code)
	}
	return out.Folders
}

func TestYouTubeCollectIntoPlaylists(t *testing.T) {
	c, fake := startYTPlaylistsCore(t)
	want := []CollectFolder{{ID: "WL", Title: "稍后观看", Private: true}, {ID: "PLtrade", Title: "交易"}}
	if got := ytFolders(t, c); !slices.Equal(got, want) {
		t.Fatalf("folders = %+v", got)
	}

	collect := func(folder string, on bool) {
		t.Helper()
		var act PlayActions
		in := Interaction{Source: ModeYouTube, ID: ytFolderVideo, Action: "collect", On: on, FolderID: folder}
		if code := call(t, c, "POST", "/api/v1/play/interact", in, &act); code != http.StatusOK || act.Collected != on {
			t.Fatalf("collect %q %t: HTTP %d %+v", folder, on, code, act)
		}
	}
	collect("PLtrade", true)
	collect("", true) // the default stays 稍后观看
	want[0].Contains, want[1].Contains = true, true
	if got := ytFolders(t, c); !slices.Equal(got, want) {
		t.Fatalf("after collecting: %+v", got)
	}
	if !slices.Equal(fake.held["PLtrade"], []string{"LXb3EKWsInQ", ytFolderVideo}) {
		t.Fatalf("PLtrade holds %v", fake.held["PLtrade"])
	}
	collect("PLtrade", false)
	collect("WL", false)
	want[0].Contains, want[1].Contains = false, false
	if got := ytFolders(t, c); !slices.Equal(got, want) {
		t.Fatalf("after removing: %+v", got)
	}
	if got := fake.watchLater; !slices.Equal(got, []string{"add:" + ytFolderVideo, "remove:" + ytFolderVideo}) {
		t.Fatalf("watch later calls = %v", got)
	}
}

func TestYouTubeCreatePlaylistFolder(t *testing.T) {
	c, _ := startYTPlaylistsCore(t)
	var made CollectFolder
	req := CollectFolderCreate{Title: " 复盘 ", Private: true, ID: ytFolderVideo}
	if code := call(t, c, "POST", "/api/v1/modes/youtube/folders", req, &made); code != http.StatusOK {
		t.Fatalf("create: HTTP %d", code)
	}
	if want := (CollectFolder{ID: "PLnew", Title: "复盘", Private: true, Contains: true}); made != want {
		t.Fatalf("created %+v, want %+v", made, want)
	}
	got := ytFolders(t, c)
	if len(got) != 3 || got[2] != made {
		t.Fatalf("folders after create = %+v", got)
	}
	if code := call(t, c, "POST", "/api/v1/modes/youtube/folders", CollectFolderCreate{Title: "  "}, nil); code != http.StatusBadRequest {
		t.Fatalf("blank title: HTTP %d", code)
	}
}

func TestCollectFoldersRejects(t *testing.T) {
	c, fake := startYTPlaylistsCore(t)
	if code := call(t, c, "GET", "/api/v1/modes/youtube/folders", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("no id: HTTP %d", code)
	}
	if code := call(t, c, "GET", "/api/v1/modes/bili/folders?id=BV1", nil, nil); code != http.StatusNotImplemented {
		t.Fatalf("a mode without folders: HTTP %d", code)
	}
	fake.SwitchAccount("none")
	if code := call(t, c, "GET", "/api/v1/modes/youtube/folders?id="+ytFolderVideo, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("signed out list: HTTP %d", code)
	}
	if code := call(t, c, "POST", "/api/v1/modes/youtube/folders", CollectFolderCreate{Title: "x"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("signed out create: HTTP %d", code)
	}
}

// A YouTube client without playlists still collects to 稍后观看 and says it
// cannot reach a playlist.
func TestYouTubePlaylistCollectUnsupported(t *testing.T) {
	c, _ := startYTAccountsCore(t)
	in := Interaction{Source: ModeYouTube, ID: ytFolderVideo, Action: "collect", On: true, FolderID: "PLtrade"}
	if code := call(t, c, "POST", "/api/v1/play/interact", in, nil); code != http.StatusNotImplemented {
		t.Fatalf("playlist collect: HTTP %d", code)
	}
	if code := call(t, c, "GET", "/api/v1/modes/youtube/folders?id="+ytFolderVideo, nil, nil); code != http.StatusNotImplemented {
		t.Fatalf("folders: HTTP %d", code)
	}
}
