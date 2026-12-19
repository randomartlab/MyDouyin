package core

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"douyin/internal/yt"
)

// fakeYTAccounts is a signed-in YouTube keeping several logins, as *yt.Client does.
type fakeYTAccounts struct {
	*fakeYT
	mu         sync.Mutex
	saved      []yt.SavedAccount
	watchLater []string
}

func (f *fakeYTAccounts) active() (yt.SavedAccount, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.saved, func(a yt.SavedAccount) bool { return a.Active })
	if i < 0 {
		return yt.SavedAccount{}, false
	}
	return f.saved[i], true
}

func (f *fakeYTAccounts) HasSession() bool { _, ok := f.active(); return ok }
func (f *fakeYTAccounts) CurrentAccount() yt.Account {
	a, _ := f.active()
	return a.Account
}

func (f *fakeYTAccounts) Accounts() []yt.SavedAccount {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.saved)
}

func (f *fakeYTAccounts) SwitchAccount(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.saved {
		f.saved[i].Active = f.saved[i].ID == id
	}
	return nil
}

func (f *fakeYTAccounts) RemoveAccount(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	wasActive := slices.ContainsFunc(f.saved, func(a yt.SavedAccount) bool { return a.ID == id && a.Active })
	f.saved = slices.DeleteFunc(f.saved, func(a yt.SavedAccount) bool { return a.ID == id })
	if wasActive && len(f.saved) > 0 {
		f.saved[0].Active = true
	}
	return nil
}

func (f *fakeYTAccounts) AddToWatchLater(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchLater = append(f.watchLater, "add:"+id)
	return nil
}

func (f *fakeYTAccounts) RemoveFromWatchLater(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watchLater = append(f.watchLater, "remove:"+id)
	return nil
}

func startYTAccountsCore(t *testing.T) (*Core, *fakeYTAccounts) {
	t.Helper()
	fake := &fakeYTAccounts{fakeYT: &fakeYT{ws: fakeWatch()}, saved: []yt.SavedAccount{
		{ID: "dev-a", Account: yt.Account{Name: "Alice", Handle: "@alice"}, Active: true},
		{ID: "dev-b", Account: yt.Account{Name: "Bob"}},
	}}
	old := newYTService
	newYTService = func(yt.Config) yt.Service { return fake }
	t.Cleanup(func() { newYTService = old })
	return startCore(t, Config{}), fake
}

func activeName(accs []SavedAccount) string {
	for _, a := range accs {
		if a.Active {
			return a.Name
		}
	}
	return ""
}

func TestYouTubeAccountsListSwitchAndRemove(t *testing.T) {
	c, _ := startYTAccountsCore(t)
	var list accountsResponse
	if code := call(t, c, "GET", "/api/v1/auth/youtube/accounts", nil, &list); code != http.StatusOK || len(list.Accounts) != 2 || activeName(list.Accounts) != "Alice" {
		t.Fatalf("list: HTTP %d %+v", code, list)
	}
	var status struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	call(t, c, "GET", "/api/v1/auth/status", nil, &status)
	if st := status.Modes[ModeYouTube]; !st.MultiAccount || st.Account != "Alice" {
		t.Fatalf("auth status before switch: %+v", st)
	}

	if code := call(t, c, "POST", "/api/v1/auth/youtube/accounts/dev-b/switch", nil, &list); code != http.StatusOK || activeName(list.Accounts) != "Bob" {
		t.Fatalf("switch: HTTP %d %+v", code, list)
	}
	call(t, c, "GET", "/api/v1/auth/status", nil, &status)
	if st := status.Modes[ModeYouTube]; !st.SignedIn || st.Account != "Bob" {
		t.Fatalf("auth status after switch: %+v", st)
	}

	if code := call(t, c, "DELETE", "/api/v1/auth/youtube/accounts/dev-b", nil, &list); code != http.StatusOK || len(list.Accounts) != 1 || activeName(list.Accounts) != "Alice" {
		t.Fatalf("remove the active one: HTTP %d %+v", code, list)
	}
	if code := call(t, c, "DELETE", "/api/v1/auth/youtube/accounts/dev-b", nil, nil); code != http.StatusNotFound {
		t.Fatalf("remove an unknown account: HTTP %d", code)
	}
	if code := call(t, c, "GET", "/api/v1/auth/bili/accounts", nil, nil); code != http.StatusNotImplemented {
		t.Fatalf("a mode without saved accounts: HTTP %d", code)
	}
}

func TestYouTubeWatchLaterAddAndRemove(t *testing.T) {
	c, fake := startYTAccountsCore(t)
	for _, on := range []bool{true, false} {
		var act PlayActions
		in := Interaction{Source: ModeYouTube, ID: "dQw4w9WgXcQ", Action: "collect", On: on}
		if code := call(t, c, "POST", "/api/v1/play/interact", in, &act); code != http.StatusOK || act.Collected != on {
			t.Fatalf("collect %t: HTTP %d %+v", on, code, act)
		}
	}
	if got := fake.watchLater; !slices.Equal(got, []string{"add:dQw4w9WgXcQ", "remove:dQw4w9WgXcQ"}) {
		t.Fatalf("watch later calls = %v", got)
	}
}

func ytVideo(h int) yt.Format {
	return yt.Format{Itag: h, IsVideo: true, MimeType: "video/mp4", Codecs: "avc1.640028", Width: h * 16 / 9, Height: h, Bitrate: h * 1000}
}

func ytAudio(id, name string, original, dubbed bool) yt.Format {
	return yt.Format{Itag: 140, IsAudio: true, MimeType: "audio/mp4", Codecs: "mp4a.40.2", Bitrate: 128000,
		AudioTrackID: id, AudioTrackName: name, AudioIsOriginal: original, AudioIsAutoDubbed: dubbed, AudioIsDefault: dubbed}
}

func TestYouTubeDefaultQualityPlaysHighestAtOrBelowIt(t *testing.T) {
	formats := []yt.Format{ytVideo(2160), ytVideo(1080), ytVideo(720), ytVideo(360), ytAudio("", "", false, false)}
	for _, tc := range []struct {
		picked    string
		preferred int
		want      int
	}{
		{"", 1440, 1080},    // no 2K: the highest below it
		{"", 720, 720},      // the default itself
		{"", 480, 360},      // no 480p: 360p
		{"2160", 720, 2160}, // picked in the player, over the default
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.picked, tc.preferred), func(t *testing.T) {
			want := ytWantHeight(tc.picked, tc.preferred)
			vf, _ := yt.PickFormatsWithAudio(formats, want, "", true, false)
			if vf == nil || vf.Res() != tc.want {
				t.Fatalf("played %+v, want %dp", vf, tc.want)
			}
		})
	}
}

func TestYouTubeAudioTracksPreferOriginalAndSwitch(t *testing.T) {
	formats := []yt.Format{
		ytVideo(1080),
		ytAudio("en.4", "English (United States)", false, true),
		ytAudio("ja.3", "日本語", true, false),
	}
	_, af := yt.PickFormatsWithAudio(formats, 0, "", true, false)
	tracks := ytAudioTracks(formats, af)
	want := []Quality{{ID: "ja.3", Label: "日本語（原声）", Active: true}, {ID: "en.4", Label: "English (United States)"}}
	if !slices.Equal(tracks, want) {
		t.Fatalf("default tracks = %+v, want %+v", tracks, want)
	}
	_, af = yt.PickFormatsWithAudio(formats, 0, "en.4", true, false)
	if tracks = ytAudioTracks(formats, af); !tracks[1].Active || tracks[0].Active {
		t.Fatalf("after switching to English: %+v", tracks)
	}
	if got := ytAudioTracks(formats[:2], af); got != nil {
		t.Fatalf("one track lists %+v, want none", got)
	}
}
