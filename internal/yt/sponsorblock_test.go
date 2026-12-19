package yt

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSkipSegmentsAskByHashPrefix(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		if !strings.Contains(r.URL.Query().Get("categories"), `"intro"`) {
			t.Errorf("categories = %q", r.URL.Query().Get("categories"))
		}
		_, _ = io.WriteString(w, `[
			{"videoID":"otherother1","segments":[{"UUID":"x","category":"sponsor","segment":[1,2]}]},
			{"videoID":"dQw4w9WgXcQ","segments":[
				{"UUID":"b","category":"sponsor","actionType":"skip","segment":[30.5,61]},
				{"UUID":"a","category":"intro","actionType":"skip","segment":[0,6.5]},
				{"UUID":"bad","category":"outro","segment":[9,3]}]}]`)
	}))
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), SponsorBlockURL: srv.URL + "/"})
	segs, err := c.SkipSegments(t.Context(), "dQw4w9WgXcQ")
	if err != nil {
		t.Fatal(err)
	}
	// The ID itself never leaves: only its SHA-256's first four hex digits.
	if asked != "/api/skipSegments/5f6b" {
		t.Fatalf("asked %q", asked)
	}
	want := []Segment{
		{UUID: "a", Category: "intro", Action: "skip", End: 6500 * time.Millisecond},
		{UUID: "b", Category: "sponsor", Action: "skip", Start: 30500 * time.Millisecond, End: 61 * time.Second},
	}
	if !slices.Equal(segs, want) {
		t.Fatalf("segments = %+v, want %+v", segs, want)
	}
}

func TestSkipSegmentsNoneFor404(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), SponsorBlockURL: srv.URL})
	if segs, err := c.SkipSegments(t.Context(), "dQw4w9WgXcQ"); err != nil || segs != nil {
		t.Fatalf("404 = %v, %v", segs, err)
	}
}
