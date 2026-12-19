package app

import (
	"context"
	"os"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

func TestBiliListenRealMedia(t *testing.T) {
	if os.Getenv("BILI_LIVE_TEST") != "1" {
		t.Skip("set BILI_LIVE_TEST=1 to play muted audio from Bilibili")
	}
	c := bili.New(bili.Config{Direct: true, ProfileDir: t.TempDir()})
	check := func(t *testing.T, source string, live bool, opts media.StreamOptions) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		pl, err := (&app{}).biliAudioOpener(live)(ctx, source, opts, false)
		if err != nil {
			t.Fatalf("audio open failed: %T", err)
		}
		defer pl.close()
		p := pl.vp.(hgClockPlayer)
		p.SetMuted(true)
		if !live {
			p.Seek(5 * time.Second)
		}
		pl.vp.Play()
		start := p.Position()
		for ctx.Err() == nil && pl.vp.Err() == nil {
			if pos := p.Position(); pos > start+time.Second && (live || pos > 6*time.Second) {
				t.Logf("audio clock %v -> %v", start, pos)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("audio clock stopped at %v, error %v", p.Position(), pl.vp.Err())
	}
	t.Run("live", func(t *testing.T) {
		rooms, _, err := c.LiveRecommend(t.Context(), 1)
		if err != nil || len(rooms) == 0 {
			t.Fatalf("live rooms: %v", err)
		}
		pb, err := c.LiveAudioURL(t.Context(), rooms[0].RoomID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("room %d, %d lines", pb.RoomID, len(pb.URLs))
		check(t, pb.URLs[0], true, media.StreamOptions{Headers: pb.MediaHeaders, Client: c.MediaClient()})
	})
	t.Run("VOD", func(t *testing.T) {
		vs, err := c.Ranking(t.Context(), 1008)
		if err != nil || len(vs) == 0 {
			t.Fatalf("ranking: %v", err)
		}
		v := vs[0]
		pb, err := c.PlayURL(t.Context(), v.BVID, v.CID, 64)
		if err != nil || pb.DASH == nil || pb.DASH.Audio == nil {
			t.Fatalf("DASH audio: %v", err)
		}
		t.Logf("%s, %s", v.BVID, pb.DASH.Audio.Codecs)
		check(t, pb.DASH.Audio.URLs[0], false, media.StreamOptions{Headers: pb.MediaHeaders, Client: c.MediaClient()})
	})
}
