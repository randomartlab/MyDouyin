package media

import (
	"net/http"
	"net/url"
	"testing"
)

func TestIsTikTokMediaHost(t *testing.T) {
	for host, want := range map[string]bool{
		"tiktok.com":                          true,
		"www.tiktok.com":                      true,
		"v16-webapp-prime.us.tiktok.com":      true,
		"V16-WEBAPP-PRIME.US.TIKTOK.COM":      true,
		"www.tiktok.com.":                     true,
		"v16m.tiktokcdn.com":                  true,
		"v19.tiktokcdn-us.com":                true,
		"v19.tiktokcdn-eu.com":                true,
		"api16-normal-c-useast1a.tiktokv.com": true,
		"x.tiktokv.us":                        true,
		"x.tiktokw.us":                        true,
		"":                                    false,
		"eviltiktok.com":                      false,
		"tiktok.com.evil.example":             false,
		"tiktok.com.":                         true,
		"..tiktok.com":                        false,
		".tiktok.com":                         false,
		"evil.example/x.tiktok.com":           false,
		"evil example.tiktok.com":             false,
		"tiktok.co":                           false,
		"douyinvod.com":                       false,
		"127.0.0.1":                           false,
	} {
		if got := IsTikTokMediaHost(host); got != want {
			t.Errorf("IsTikTokMediaHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// #1063: a TikTok route's Cookie goes on to TikTok's other hosts over HTTPS,
// where its play address redirects; it goes nowhere else, and other routes
// keep their credentials to their own host.
func TestApplyHeadersCarriesTikTokCookieToItsHosts(t *testing.T) {
	route := func(source string) *proxyRoute {
		u, _ := url.Parse(source)
		return &proxyRoute{sourceHost: u.Hostname(), headers: map[string]string{
			"Cookie":        "tt_chain_token=t",
			"Authorization": "Bearer x",
			"Referer":       "https://www.tiktok.com/",
		}}
	}
	for _, tc := range []struct {
		name, source, target string
		cookie, auth         bool
	}{
		{"same host", "https://www.tiktok.com/aweme/v1/play/?id=1", "https://www.tiktok.com/x", true, true},
		{"TikTok CDN", "https://www.tiktok.com/aweme/v1/play/?id=1", "https://v16-webapp-prime.us.tiktok.com/v.mp4", true, false},
		{"tiktokcdn", "https://v16-webapp-prime.us.tiktok.com/v.mp4", "https://v16m.tiktokcdn.com/v.mp4", true, false},
		{"plain HTTP", "https://www.tiktok.com/aweme/v1/play/?id=1", "http://v16-webapp-prime.us.tiktok.com/v.mp4", false, false},
		{"another site", "https://www.tiktok.com/aweme/v1/play/?id=1", "https://evil.example.com/v.mp4", false, false},
		{"a look-alike", "https://www.tiktok.com/aweme/v1/play/?id=1", "https://tiktok.com.evil.example/v.mp4", false, false},
		{"Douyin to TikTok", "https://v26-web.douyinvod.com/v.mp4", "https://www.tiktok.com/v.mp4", false, false},
		{"Douyin's other CDN", "https://v26-web.douyinvod.com/v.mp4", "https://v3-web.douyinvod.com/v.mp4", false, false},
	} {
		target, _ := url.Parse(tc.target)
		h := http.Header{}
		route(tc.source).applyHeaders(h, target)
		if got := h.Get("Cookie") != ""; got != tc.cookie {
			t.Errorf("%s: Cookie sent = %v, want %v", tc.name, got, tc.cookie)
		}
		if got := h.Get("Authorization") != ""; got != tc.auth {
			t.Errorf("%s: Authorization sent = %v, want %v", tc.name, got, tc.auth)
		}
		if h.Get("Referer") == "" {
			t.Errorf("%s: Referer dropped", tc.name)
		}
	}
}
