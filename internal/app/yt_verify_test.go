package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

// #956: Google's sign-in refuses Edge WebView2, so on Windows the verify
// page must not present WebView2's own user agent, and must keep the
// proxied session the sign-in cookies are read from.
func TestYTVerifyPageOptionsAvoidWebView2OnWindows(t *testing.T) {
	session := &mygo.Session{}
	in := mygo.PageOptions{Session: session}

	win := ytVerifyPageOptions(in, "windows")
	if win.UserAgent == "" || strings.Contains(win.UserAgent, "Edg") || !strings.Contains(win.UserAgent, "Firefox/") {
		t.Fatalf("windows verify UA = %q, want a Firefox user agent replacing WebView2's", win.UserAgent)
	}
	if win.Session != session {
		t.Fatal("windows verify page lost its session")
	}

	mac := ytVerifyPageOptions(mygo.PageOptions{Session: session, UserAgentSuffix: safariUA}, "darwin")
	if mac.UserAgent != "" || mac.UserAgentSuffix != safariUA || mac.Session != session {
		t.Fatalf("darwin verify options changed: %+v", mac)
	}
}
