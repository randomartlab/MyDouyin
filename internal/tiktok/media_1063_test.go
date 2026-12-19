package tiktok

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// redirectRT answers each request from routes, by its URL, and keeps the
// Cookie every request carried. A route of "" is 200 OK.
type redirectRT struct {
	routes  map[string]string
	cookies map[string]string
}

func (rt *redirectRT) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL.String()
	rt.cookies[u] = r.Header.Get("Cookie")
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok")), Request: r}
	if to := rt.routes[u]; to != "" {
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", to)
	}
	return resp, nil
}

// #1063: www.tiktok.com's play address sends the player to a CDN host that
// answers 403 without the session's cookie; Go drops it on a hop to another
// host. The media client carries it on among TikTok's hosts over HTTPS, and
// to no other.
func TestMediaClientKeepsCookieAcrossTikTokRedirects(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	const play = "https://www.tiktok.com/aweme/v1/play/?video_id=1"
	for _, tc := range []struct {
		name  string
		hops  []string // after play
		final string
		want  string
	}{
		{"TikTok CDN", []string{"https://v16-webapp-prime.us.tiktok.com/video/1.mp4"}, "https://v16-webapp-prime.us.tiktok.com/video/1.mp4", "tt_chain_token=t"},
		{"tiktokcdn-us", []string{"https://v19.tiktokcdn-us.com/a.mp4"}, "https://v19.tiktokcdn-us.com/a.mp4", "tt_chain_token=t"},
		{"another site", []string{"https://evil.example.com/a.mp4"}, "https://evil.example.com/a.mp4", ""},
		{"a look-alike", []string{"https://tiktok.com.evil.example/a.mp4"}, "https://tiktok.com.evil.example/a.mp4", ""},
		{"a suffix look-alike", []string{"https://eviltiktok.com/a.mp4"}, "https://eviltiktok.com/a.mp4", ""},
		{"plain HTTP", []string{"http://v16-webapp-prime.us.tiktok.com/a.mp4"}, "http://v16-webapp-prime.us.tiktok.com/a.mp4", ""},
		{"back from another site", []string{"https://evil.example.com/hop", "https://v16.tiktokcdn.com/a.mp4"}, "https://v16.tiktokcdn.com/a.mp4", ""},
	} {
		rt := &redirectRT{routes: map[string]string{}, cookies: map[string]string{}}
		from := play
		for _, hop := range tc.hops {
			rt.routes[from] = hop
			from = hop
		}
		c.media.Transport = rt
		req, _ := http.NewRequest(http.MethodGet, play, nil)
		req.Header.Set("Cookie", "tt_chain_token=t")
		resp, err := c.MediaClient().Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		resp.Body.Close()
		if got := rt.cookies[tc.final]; got != tc.want {
			t.Errorf("%s: %s got Cookie %q, want %q", tc.name, tc.final, got, tc.want)
		}
	}

	// Go's limit of 10 redirects stands.
	rt := &redirectRT{routes: map[string]string{}, cookies: map[string]string{}}
	from := play
	for i := range 11 {
		to := "https://v16.tiktokcdn.com/" + strings.Repeat("a", i+1)
		rt.routes[from] = to
		from = to
	}
	c.media.Transport = rt
	if resp, err := c.MediaClient().Get(play); err == nil {
		resp.Body.Close()
		t.Fatal("followed 11 redirects")
	}
}

// #1063: every address of a definition is kept, the CDN's own before
// www.tiktok.com's redirect, so the proxy has backups once the first answers
// 403.
func TestPlayAddressesKeepEveryURLAsBackups(t *testing.T) {
	const (
		redirect = "https://www.tiktok.com/aweme/v1/play/?video_id=1"
		cdn1     = "https://v16-webapp-prime.us.tiktok.com/video/1.mp4"
		cdn2     = "https://v19-webapp-prime.us.tiktok.com/video/1.mp4"
	)
	var items []ttItem
	raw := `[{"id":"1","video":{"width":1080,"height":1920,"bitrateInfo":[
		{"GearName":"normal_1080_0","CodecType":"h264","PlayAddr":{"DataSize":1800000,"Width":1080,"Height":1920,"UrlList":["` + redirect + `"," ` + cdn1 + `","` + cdn1 + `","ftp://x/1.mp4","","` + cdn2 + `"]}}]}}]`
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		t.Fatal(err)
	}
	vs := parseItems(items)
	if len(vs) != 1 {
		t.Fatalf("videos %+v", vs)
	}
	v := vs[0]
	wantBackups := []string{cdn2, redirect}
	if v.PlayURL != cdn1 || !slices.Equal(v.PlayBackupURLs, wantBackups) {
		t.Fatalf("play %q backups %q, want %q %q", v.PlayURL, v.PlayBackupURLs, cdn1, wantBackups)
	}
	if len(v.Qualities) != 1 || v.Qualities[0].URL != cdn1 || !slices.Equal(v.Qualities[0].BackupURLs, wantBackups) {
		t.Fatalf("qualities %+v", v.Qualities)
	}

	// Without bitrateInfo, playAddr and downloadAddr are the same pair.
	items = nil
	if err := json.Unmarshal([]byte(`[{"id":"2","video":{"playAddr":"`+redirect+`","downloadAddr":"`+cdn1+`"}}]`), &items); err != nil {
		t.Fatal(err)
	}
	if v := parseItems(items)[0]; v.PlayURL != cdn1 || !slices.Equal(v.PlayBackupURLs, []string{redirect}) {
		t.Fatalf("playAddr fallback: %q %q", v.PlayURL, v.PlayBackupURLs)
	}
}
