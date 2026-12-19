package hg

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/beilunyang/openhongguo/sdk"
)

func TestDiscoverSessionAndFallback(t *testing.T) {
	ctx := t.Context()
	c, err := New(Config{ProfileDir: t.TempDir(), Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.profiles.Save(ctx, &sdk.DeviceProfile{DeviceID: "7100000000000001", InstallID: "7200000000000001", TTReq: "guest"}); err != nil {
		t.Fatal(err)
	}
	account := NewAccountService(c)
	const tab = "/reading/bookapi/bookmall/tab/v"
	const change = "/reading/bookapi/bookmall/cell/change/v"
	const guestResponse = `{"code":0,"data":{"tab_item":[{"tab_type":16,"cell_data":[{"cell_data":[{"video_data":{"series_id":"7100000000000100","video_detail":{"series_title":"游客"}}}]}]}]}}`
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tab || !guestCookieAllowed(r.Header.Get("Cookie")) || r.Header.Get("x-tt-token") != "" {
			t.Error("unexpected guest request or account credentials on guest transport")
		}
		fmt.Fprint(w, guestResponse)
	}))
	defer guest.Close()
	c.sdk, err = sdk.NewClient(sdk.Options{Transport: newSDKTransport(true), ProfileStore: c.profiles, APIOrigin: guest.URL})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "sessionid=limited" {
			// An empty 200 response is sdk.ErrAnonymousLimited.
			return
		}
		if r.Header.Get("Cookie") == "sessionid=late" {
			if err := account.Logout(); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, guestResponse)
			return
		}
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.Header.Get("x-gorgon") == "" || q.Get("need_personal_recommend") != "1" || r.Header.Get("Cookie") != "sessionid=fixture" || r.Header.Get("x-tt-token") != "fixture" {
			t.Error("missing signed account headers")
		}
		switch r.URL.Path {
		case tab:
			fmt.Fprint(w, `{"code":0,"data":{"tab_item":[{"tab_type":16,"session_id":"feed","client_template":7,"cell_data":[{"cell_id_str":"7100000000000301","show_type":407}]}]}}`)
		case change:
			if q.Get("session_id") != "feed" {
				t.Error("lost feed cursor")
			}
			switch q.Get("offset") {
			case "0":
				fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"next_offset":6,"cell_view":{"cell_data":[{"video_data":{"series_id":"7100000000000102","video_detail":{"series_title":"账号首页"}}}]}}}`)
			case "6":
				fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"next_offset":12,"cell_view":{"cell_data":[{"video_data":{"series_id":"7100000000000103","video_detail":{"series_title":"账号续页"}}}]}}}`)
			default:
				w.WriteHeader(http.StatusForbidden)
			}
		default:
			t.Error("unexpected account request")
		}
	}))
	defer server.Close()
	account.apiBase, account.transport = server.URL, server.Client().Transport
	check := func(cursor, title string) string {
		t.Helper()
		p, err := c.Discover(ctx, "推荐", cursor)
		if err != nil || len(p.Items) != 1 || p.Items[0].Title != title {
			t.Fatalf("want %s, got %+v, %v", title, p, err)
		}
		return p.Cursor
	}
	check("", "游客")
	account.session = &accountSession{Cookie: "sessionid=fixture", Token: "fixture"}
	first := check("", "账号首页")
	next := check(first, "账号续页")
	check(next, "游客")
	account.session = &accountSession{Cookie: "sessionid=limited"}
	check("", "游客")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Discover(cancelled, "推荐", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	account.session = &accountSession{Cookie: "sessionid=late"}
	if p, err := c.Discover(ctx, "推荐", ""); !errors.Is(err, context.Canceled) || len(p.Items) != 0 {
		t.Fatalf("accepted a late response after logout: %+v, %v", p, err)
	}
	check(first, "游客")
}
