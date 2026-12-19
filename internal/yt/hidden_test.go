package yt

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHiddenLeavesRecommendationsAndLasts(t *testing.T) {
	tile := func(id, title, channel string) string {
		return `{"tileRenderer":{"contentType":"TILE_CONTENT_TYPE_VIDEO","contentId":"` + id + `","onSelectCommand":{"watchEndpoint":{"videoId":"` + id + `"}},
			"onLongPressCommand":{"showMenuCommand":{"menu":{"menuRenderer":{"items":[
				{"menuServiceItemRenderer":{"serviceEndpoint":{"feedbackEndpoint":{"feedbackToken":"tok-` + id + `"}}}}]}}}},
			"metadata":{"tileMetadataRenderer":{"title":{"simpleText":"` + title + `"},"lines":[{"lineRenderer":{"items":[{"lineItemRenderer":{"text":{"runs":[{"text":"` + channel + `","navigationEndpoint":{"browseEndpoint":{"browseId":"UC` + strings.Repeat(channel[:1], 22) + `"}}}]}}}]}}]}}}}`
	}
	home := `{"contents":[` + tile("aaaaaaaaaaa", "Keep", "Ann") + `,` + tile("bbbbbbbbbbb", "Dull", "Bob") + `,` + tile("ccccccccccc", "Loud", "Cat") + `]}`
	var feedback []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/feedback") {
			var b struct{ FeedbackTokens []string }
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &b)
			feedback = append(feedback, b.FeedbackTokens...)
			_, _ = io.WriteString(w, `{"feedbackResponses":[{"isProcessed":true}]}`)
			return
		}
		_, _ = io.WriteString(w, home)
	}))
	defer srv.Close()
	dir := t.TempDir()
	c := New(Config{ProfileDir: dir, HTTPClient: srv.Client(), BaseURL: srv.URL})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}

	p, err := c.Home(t.Context(), "")
	if err != nil || len(p.Items) != 3 || p.Items[1].FeedbackToken != "tok-bbbbbbbbbbb" {
		t.Fatalf("home = %+v, %v", p.Items, err)
	}
	if err := c.NotInterested(t.Context(), p.Items[1], true); err != nil {
		t.Fatal(err)
	}
	if err := c.BlockChannel(p.Items[2].ChannelID, "Cat", true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(feedback, []string{"tok-bbbbbbbbbbb"}) {
		t.Fatalf("feedback sent = %q", feedback)
	}

	again := New(Config{ProfileDir: dir, HTTPClient: srv.Client(), BaseURL: srv.URL})
	again.session.OAuth = c.session.OAuth
	p, err = again.Home(t.Context(), "")
	if err != nil || len(p.Items) != 1 || p.Items[0].Title != "Keep" {
		t.Fatalf("home after hiding, next run = %+v, %v", p.Items, err)
	}
	if h := again.Hidden(); len(h.Channels) != 1 || h.Channels[0].Name != "Cat" {
		t.Fatalf("hidden = %+v", h)
	}

	_ = again.NotInterested(t.Context(), Video{ID: "bbbbbbbbbbb"}, false)
	_ = again.BlockChannel(p.Items[0].ChannelID[:2]+strings.Repeat("C", 22), "Cat", false)
	if p, _ = again.Home(t.Context(), ""); len(p.Items) != 3 {
		t.Fatalf("home after showing them again = %+v", p.Items)
	}

	if err := again.RemoveFromHistory(t.Context(), "tok-history"); err != nil || feedback[len(feedback)-1] != "tok-history" {
		t.Fatalf("history removal: %v, sent %q", err, feedback)
	}
}
