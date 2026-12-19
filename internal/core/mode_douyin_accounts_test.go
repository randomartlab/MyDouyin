package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"douyin/internal/companion"
	"douyin/internal/dy"
)

func dyLogin(session string) []dy.Cookie {
	return []dy.Cookie{{Name: "sessionid", Value: session, Domain: ".douyin.com", Path: "/"}, {Name: "ttwid", Value: "t-" + session, Domain: ".douyin.com", Path: "/"}}
}

// fakeDouyinSelf answers the profile of whichever session asks.
func fakeDouyinSelf() *http.Transport {
	session := regexp.MustCompile(`sessionid=([^;]+)`)
	tr := &http.Transport{}
	tr.RegisterProtocol("https", roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h, body := make(http.Header), ""
		switch r.URL.Path {
		case "/ttwid/union/register/":
			h.Set("Set-Cookie", "ttwid=guest; Path=/")
		case "/aweme/v1/web/user/profile/self/":
			if m := session.FindStringSubmatch(r.Header.Get("Cookie")); m != nil {
				body = fmt.Sprintf(`{"status_code":0,"user":{"sec_uid":"sec-%s","nickname":"用户%s","uid":"%s"}}`, m[1], m[1], m[1])
			} else {
				body = `{"status_code":8,"user":null}`
			}
		default:
			body = `{"status_code":0}`
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	return tr
}

func currentSession(t *testing.T, c *Core) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.env.profileDir, "cookies.json"))
	if err != nil {
		return ""
	}
	var cs []dy.Cookie
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	return dy.SessionOf(cs)
}

// A desktop's Douyin accounts come over with its sync and switch with one
// tap here, beside a login made on this device, which the sync keeps (#787).
func TestDouyinAccountsSyncAndSwitch(t *testing.T) {
	c := startCore(t, Config{ConfigDir: t.TempDir()})
	a, err := c.mode(ModeDouyin)
	if err != nil {
		t.Fatal(err)
	}
	m := a.(*dyMode)
	client, err := dy.NewAt(c.env.profileDir, fakeDouyinSelf())
	if err != nil {
		t.Fatal(err)
	}
	m.c = client

	// Signed in here first, as on a phone's own web login.
	local, _ := json.Marshal(dyLogin("phone"))
	if st := call(t, c, "POST", "/api/v1/auth/douyin/import", json.RawMessage(local), nil); st != http.StatusOK {
		t.Fatalf("import: HTTP %d", st)
	}

	// The desktop keeps two accounts; Alice is the one in use there.
	logins, _ := json.Marshal([]dy.SavedLogin{
		{SecUID: "sec-alice", Name: "Alice", Avatar: "https://p.example/a.jpg", Cookies: dyLogin("alice")},
		{SecUID: "sec-bob", Name: "Bob", Cookies: dyLogin("bob")},
	})
	cookies, _ := json.Marshal(dyLogin("alice"))
	if _, err := c.importFiles([]companion.File{{Path: "Douyin/cookies.json", Data: cookies}, {Path: "Douyin/" + dy.LoginsFile, Data: logins}}); err != nil {
		t.Fatal(err)
	}
	a, _ = c.mode(ModeDouyin) // the sync rebuilt the modes
	a.(*dyMode).c, _ = dy.NewAt(c.env.profileDir, fakeDouyinSelf())

	accounts := func() map[string]SavedAccount {
		t.Helper()
		var got accountsResponse
		if st := call(t, c, "GET", "/api/v1/auth/douyin/accounts", nil, &got); st != http.StatusOK {
			t.Fatalf("accounts: HTTP %d", st)
		}
		out := map[string]SavedAccount{}
		for _, acc := range got.Accounts {
			out[acc.ID] = acc
		}
		return out
	}
	got := accounts()
	if len(got) != 3 || !got["sec-alice"].Active || !strings.Contains(got["sec-alice"].Avatar, "a.jpg") || got["sec-bob"].Active || got["sec-phone"].Name != "用户phone" {
		t.Fatalf("after sync: %+v, want Alice in use beside Bob and the phone's own login", got)
	}
	var st struct{ Modes map[Mode]AuthState }
	if call(t, c, "GET", "/api/v1/auth/status", nil, &st) != http.StatusOK || !st.Modes[ModeDouyin].MultiAccount {
		t.Fatalf("auth status %+v, want douyin multiAccount", st.Modes[ModeDouyin])
	}

	if s := call(t, c, "POST", "/api/v1/auth/douyin/accounts/sec-bob/switch", nil, nil); s != http.StatusOK {
		t.Fatalf("switch: HTTP %d", s)
	}
	if currentSession(t, c) != "bob" || !accounts()["sec-bob"].Active {
		t.Fatalf("after switch: session %q, accounts %+v", currentSession(t, c), accounts())
	}
	if s := call(t, c, "POST", "/api/v1/auth/douyin/accounts/sec-phone/switch", nil, nil); s != http.StatusOK || currentSession(t, c) != "phone" {
		t.Fatalf("switch back to the phone's login: HTTP %d, session %q", s, currentSession(t, c))
	}

	if s := call(t, c, "DELETE", "/api/v1/auth/douyin/accounts/sec-alice", nil, nil); s != http.StatusOK {
		t.Fatalf("remove: HTTP %d", s)
	}
	if got := accounts(); len(got) != 2 || got["sec-alice"].ID != "" || currentSession(t, c) != "phone" {
		t.Fatalf("after removing Alice: %+v, session %q", got, currentSession(t, c))
	}
	// Logging out of the account in use hands over to the one left.
	if s := call(t, c, "POST", "/api/v1/auth/douyin/logout", nil, nil); s != http.StatusOK || currentSession(t, c) != "bob" {
		t.Fatalf("logout: HTTP %d, session %q, want Bob in use", s, currentSession(t, c))
	}
	if s := call(t, c, "POST", "/api/v1/auth/douyin/logout", nil, nil); s != http.StatusOK || currentSession(t, c) != "" || len(accounts()) != 0 {
		t.Fatalf("last logout: HTTP %d, session %q, accounts %+v", s, currentSession(t, c), accounts())
	}
}

func TestMergeDouyinLoginsKeepsThisDevicesAccounts(t *testing.T) {
	kept := []dy.SavedLogin{{SecUID: "sec-a", Name: "A", Avatar: "a.jpg", Cookies: dyLogin("a-old")}, {Cookies: dyLogin("local")}}
	in := []dy.SavedLogin{{SecUID: "sec-a", Cookies: dyLogin("a-new")}, {SecUID: "sec-b", Cookies: dyLogin("b")}, {SecUID: "sec-x"}}
	got := dy.MergeLogins(kept, in)
	if len(got) != 3 || dy.SessionOf(got[0].Cookies) != "a-new" || got[0].Name != "A" || got[0].Avatar != "a.jpg" ||
		got[1].SecUID != "sec-b" || dy.SessionOf(got[2].Cookies) != "local" {
		t.Fatalf("merged %+v", got)
	}
}
