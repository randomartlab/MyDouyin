package yt

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// googleSorry answers /youtubei/v1/next as YouTube does from a flagged proxy
// exit (2026-12-18, through 127.0.0.1:10808): a POST with no Cookie header
// gets the 403 "Sorry..." page, for WEB and for TV with a Bearer token alike,
// and any cookie at all lets it through (#1027).
func googleSorry(t *testing.T, ok string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/youtubei/v1/") && r.Header.Get("Cookie") == "" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<html><head><title>Sorry...</title></head></html>`)
			return
		}
		_, _ = io.WriteString(w, ok)
	}))
}

func TestCommentsPassGoogleSorryWall(t *testing.T) {
	const comments = `{"onResponseReceivedEndpoints":[{"reloadContinuationItemsCommand":{"continuationItems":[
		{"commentThreadRenderer":{"comment":{"commentRenderer":{"commentId":"c1","contentText":{"simpleText":"hi"},"authorText":{"simpleText":"Ann"}}},
		"replies":{"commentRepliesRenderer":{"contents":[{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"replies-tok"}}}}]}}}}]}}]}`
	for _, signedIn := range []bool{false, true} {
		srv := googleSorry(t, comments)
		c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
		if signedIn {
			c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
		}
		p, err := c.Comments(t.Context(), "comments-tok")
		if err != nil || len(p.Items) != 1 || p.Items[0].ReplyToken != "replies-tok" {
			t.Fatalf("signedIn=%v comments = %+v, %v", signedIn, p, err)
		}
		if r, err := c.Comments(t.Context(), p.Items[0].ReplyToken); err != nil || len(r.Items) != 1 {
			t.Fatalf("signedIn=%v replies = %+v, %v", signedIn, r, err)
		}
		srv.Close()
	}
}

func TestWatchDetailPassesGoogleSorryWall(t *testing.T) {
	const next = `{"contents":{"twoColumnWatchNextResults":{"results":{"results":{"contents":[
		{"itemSectionRenderer":{"contents":[{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"comments-tok"}}}}],"sectionIdentifier":"comment-item-section"}}]}}}},
		"frameworkUpdates":{}}`
	srv := googleSorry(t, next)
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
	d, err := c.WatchDetail(t.Context(), "dQw4w9WgXcQ", "", true)
	if err != nil || d.CommentsToken != "comments-tok" {
		t.Fatalf("detail = %q, %v", d.CommentsToken, err)
	}
}
