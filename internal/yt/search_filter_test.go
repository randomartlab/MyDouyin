package yt

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchFilterParams(t *testing.T) {
	// The params YouTube's own 筛选 sends, each checked live on 2026-12-18.
	for _, tc := range []struct {
		f    SearchFilter
		want string
	}{
		{SearchFilter{}, ""},
		{SearchFilter{Upload: "today"}, "EgIIAg=="},
		{SearchFilter{Sort: "date"}, "CAI="},
		{SearchFilter{Sort: "views"}, "CAM="},
		{SearchFilter{Type: "video"}, "EgIQAQ=="},
		{SearchFilter{Type: "shorts"}, "EgIQCQ=="},
		{SearchFilter{Type: "live"}, "EgJAAQ=="},
		{SearchFilter{Upload: "today", Sort: "date", Type: "video"}, "CAISBAgCEAE="},
		{SearchFilter{Upload: "decade", Sort: "relevance"}, ""},
	} {
		if got := tc.f.Params(); got != tc.want {
			t.Errorf("%+v.Params() = %q, want %q", tc.f, got, tc.want)
		}
	}
}

func TestSearchFilteredSendsParamsOnTheFirstPageOnly(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		bodies = append(bodies, b)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
	f := SearchFilter{Type: "shorts"}
	if _, err := c.SearchFiltered(t.Context(), " lofi ", f, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SearchFiltered(t.Context(), "lofi", f, "next"); err != nil {
		t.Fatal(err)
	}
	if b := bodies[0]; b["query"] != "lofi" || b["params"] != "EgIQCQ==" {
		t.Fatalf("first page body = %v", b)
	}
	if b := bodies[1]; b["continuation"] != "next" || b["params"] != nil {
		t.Fatalf("next page body = %v", b)
	}
}
