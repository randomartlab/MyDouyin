package yt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchAdvertisedSubtitlesKeepsSelectedTrack(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("fmt") != "json3" {
			http.Error(w, "unexpected format", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"events":[{"tStartMs":1250,"dDurationMs":1450,"segs":[{"utf8":"selected track"}]}]}`))
	}))
	defer srv.Close()

	client := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client()})
	track := SubtitleTrack{Lang: "ja", BaseURL: srv.URL + "/advertised?track=ja"}
	cues, err := client.FetchAdvertisedSubtitles(context.Background(), track)
	if err != nil {
		t.Fatalf("FetchAdvertisedSubtitles: %v", err)
	}
	if len(cues) != 1 || cues[0].Text != "selected track" || cues[0].Start.Milliseconds() != 1250 || cues[0].End.Milliseconds() != 2700 {
		t.Fatalf("unexpected cues: %#v", cues)
	}
	if len(requests) != 1 || requests[0] != "/advertised?track=ja&fmt=json3" {
		t.Fatalf("requested other subtitle endpoints: %#v", requests)
	}
}

func TestFetchAdvertisedSubtitlesRejectsEmptyAndHonorsCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"events":[]}`))
	}))
	defer srv.Close()
	client := New(Config{ProfileDir: t.TempDir(), HTTPClient: srv.Client()})
	track := SubtitleTrack{BaseURL: srv.URL + "/track"}
	if _, err := client.FetchAdvertisedSubtitles(context.Background(), track); err == nil {
		t.Fatal("empty subtitle response succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.FetchAdvertisedSubtitles(ctx, track); err == nil {
		t.Fatal("canceled subtitle request succeeded")
	}
}
