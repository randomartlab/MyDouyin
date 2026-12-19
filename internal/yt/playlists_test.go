package yt

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

type playlistCall struct {
	path string
	auth string
	body map[string]any
}

// playlistServer answers each InnerTube path with its reply and records what
// was asked.
func playlistServer(t *testing.T, replies map[string]string) (*Client, *[]playlistCall) {
	t.Helper()
	var calls []playlistCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode %s: %v", r.URL.Path, err)
		}
		delete(body, "context")
		calls = append(calls, playlistCall{r.URL.Path, r.Header.Get("Authorization"), body})
		reply, ok := replies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.session.OAuth = &oauthToken{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}
	return c, &calls
}

func roundTrip(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// The reply is YouTube's get_add_to_playlist answer as the TV client gets it.
func TestPlaylistsListsOwnPlaylistsWithMembership(t *testing.T) {
	c, calls := playlistServer(t, map[string]string{"/youtubei/v1/playlist/get_add_to_playlist": `{"contents":[{"addToPlaylistRenderer":{"playlists":[
		{"playlistAddToOptionRenderer":{"playlistId":"WL","title":{"simpleText":"稍后观看"},"privacy":"PRIVATE","containsSelectedVideos":"NONE"}},
		{"playlistAddToOptionRenderer":{"playlistId":"PLmine","title":{"runs":[{"text":"交易"}]},"privacy":"PUBLIC","containsSelectedVideos":"ALL"}},
		{"playlistAddToOptionRenderer":{"playlistId":"PLquiet","title":{"simpleText":"不公开"},"privacy":"UNLISTED","containsSelectedVideos":"NONE"}},
		{"playlistAddToOptionRenderer":{"playlistId":"","title":{"simpleText":"broken"}}}
	]}}]}`})
	got, err := c.Playlists(t.Context(), "dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	want := []OwnPlaylist{
		{ID: "WL", Title: "稍后观看", Private: true},
		{ID: "PLmine", Title: "交易", Contains: true},
		{ID: "PLquiet", Title: "不公开"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("playlists = %+v", got)
	}
	if len(*calls) != 1 || (*calls)[0].auth != "Bearer tok" || !reflect.DeepEqual((*calls)[0].body, roundTrip(map[string]any{"videoIds": []string{"dQw4w9WgXcQ"}})) {
		t.Fatalf("request = %+v", *calls)
	}
}

func TestSetInPlaylistEditsTheNamedPlaylist(t *testing.T) {
	c, calls := playlistServer(t, map[string]string{"/youtubei/v1/browse/edit_playlist": `{"status":"STATUS_SUCCEEDED"}`})
	ctx := t.Context()
	steps := []struct {
		run  func() error
		list string
		act  map[string]any
	}{
		{func() error { return c.SetInPlaylist(ctx, "PLmine", "dQw4w9WgXcQ", true) }, "PLmine", map[string]any{"addedVideoId": "dQw4w9WgXcQ", "action": "ACTION_ADD_VIDEO"}},
		{func() error { return c.SetInPlaylist(ctx, "PLmine", "dQw4w9WgXcQ", false) }, "PLmine", map[string]any{"removedVideoId": "dQw4w9WgXcQ", "action": "ACTION_REMOVE_VIDEO_BY_VIDEO_ID"}},
		{func() error { return c.AddToWatchLater(ctx, "LXb3EKWsInQ") }, "WL", map[string]any{"addedVideoId": "LXb3EKWsInQ", "action": "ACTION_ADD_VIDEO"}},
		{func() error { return c.RemoveFromWatchLater(ctx, "LXb3EKWsInQ") }, "WL", map[string]any{"removedVideoId": "LXb3EKWsInQ", "action": "ACTION_REMOVE_VIDEO_BY_VIDEO_ID"}},
	}
	for i, s := range steps {
		if err := s.run(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		call := (*calls)[i]
		want := roundTrip(map[string]any{"playlistId": s.list, "actions": []any{s.act}})
		if call.path != "/youtubei/v1/browse/edit_playlist" || call.auth != "Bearer tok" || !reflect.DeepEqual(call.body, want) {
			t.Fatalf("step %d request = %+v", i, call)
		}
	}
}

func TestCreatePlaylist(t *testing.T) {
	c, calls := playlistServer(t, map[string]string{"/youtubei/v1/playlist/create": `{"playlistId":"PLnew"}`})
	got, err := c.CreatePlaylist(t.Context(), "  复盘 ", true, "dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	if got != (OwnPlaylist{ID: "PLnew", Title: "复盘", Private: true, Contains: true}) {
		t.Fatalf("created = %+v", got)
	}
	want := roundTrip(map[string]any{"title": "复盘", "privacyStatus": "PRIVATE", "videoIds": []string{"dQw4w9WgXcQ"}})
	if !reflect.DeepEqual((*calls)[0].body, want) {
		t.Fatalf("create request = %+v", (*calls)[0].body)
	}
	got, err = c.CreatePlaylist(t.Context(), "公开", false, "")
	if err != nil || got != (OwnPlaylist{ID: "PLnew", Title: "公开"}) {
		t.Fatalf("empty playlist = %+v, %v", got, err)
	}
	if want := roundTrip(map[string]any{"title": "公开", "privacyStatus": "PUBLIC"}); !reflect.DeepEqual((*calls)[1].body, want) {
		t.Fatalf("create request = %+v", (*calls)[1].body)
	}
	if _, err := c.CreatePlaylist(t.Context(), " ", true, ""); err == nil || len(*calls) != 2 {
		t.Fatalf("blank title: err = %v, calls = %d", err, len(*calls))
	}
}

func TestCreatePlaylistWithoutID(t *testing.T) {
	c, _ := playlistServer(t, map[string]string{"/youtubei/v1/playlist/create": `{}`})
	if _, err := c.CreatePlaylist(t.Context(), "x", true, ""); err == nil {
		t.Fatal("a reply without playlistId was taken as created")
	}
}

func TestPlaylistsNeedLogin(t *testing.T) {
	c := New(Config{ProfileDir: t.TempDir()})
	ctx := t.Context()
	_, lerr := c.Playlists(ctx, "dQw4w9WgXcQ")
	_, cerr := c.CreatePlaylist(ctx, "x", true, "")
	for i, err := range []error{lerr, c.SetInPlaylist(ctx, "PL1", "dQw4w9WgXcQ", true), cerr, c.AddToWatchLater(ctx, "dQw4w9WgXcQ"), c.RemoveFromWatchLater(ctx, "dQw4w9WgXcQ")} {
		if !errors.Is(err, ErrNeedLogin) {
			t.Errorf("call %d: err = %v", i, err)
		}
	}
}
