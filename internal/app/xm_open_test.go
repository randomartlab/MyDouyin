package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"douyin/internal/media"
)

// #940: a track whose stream fails to open has no player. A nil *media.Music
// in the interface passed xmOpenTrackStream's nil checks, and closing it
// after a track switch panicked.
func TestOpenXMAudioStreamFailureHasNoPlayer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	aud, err := openXMAudioStream(ctx, srv.URL+"/track.m4a", media.StreamOptions{})
	if err == nil {
		aud.Close()
		t.Fatal("opening a missing track succeeded")
	}
	if aud != nil {
		t.Fatalf("a failed open returned the player %#v, which xmOpenTrackStream would close", aud)
	}
}
