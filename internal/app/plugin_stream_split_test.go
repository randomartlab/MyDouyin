package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// A plugin's on-demand video plays its sound apart, so a change of speed
// does not stall its picture: an MP4 by SplitMP4Audio, HLS by SplitAudio.
// A live stream or a sound keeps its sound with it.
func TestPluginStreamSplitOptions(t *testing.T) {
	t.Parallel()
	var got media.StreamOptions
	a := &app{openPluginStream: func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
		got = opts
		return players{}, nil
	}}
	for _, tc := range []struct {
		name, url, kind  string
		live, audioCard  bool
		splitMP4, splitA bool
	}{
		{"小红书 MP4", "https://sns-video-bd.xhscdn.com/stream/abc", "mp4", false, false, true, false},
		{"MP4 by address", "https://cdn.example.com/v.mp4?sign=1", "", false, false, true, false},
		{"HLS on demand", "https://cdn.example.com/hls/index", "m3u8", false, false, false, true},
		{"HLS by address", "https://cdn.example.com/hls/index.M3U8?t=1", "", false, false, false, true},
		{"live HLS", "https://live.example.com/a.m3u8", "live_hls", false, false, false, false},
		{"live MP4/FLV", "https://live.example.com/a.flv", "", true, false, false, false},
		{"sound", "https://radio.example.com/a.mp3", "mp3", false, false, false, false},
		{"podcast card", "https://pod.example.com/ep.mp4", "mp4", false, true, false, false},
	} {
		got = media.StreamOptions{SplitAudio: true, SplitMP4Audio: true, FilterAds: true}
		if _, err := a.openPluginResolvedStream(context.Background(), tc.url, tc.kind, tc.live, tc.audioCard, got, false); err != nil {
			t.Fatal(err)
		}
		if got.SplitMP4Audio != tc.splitMP4 || got.SplitAudio != tc.splitA || !got.FilterAds {
			t.Errorf("%s: SplitMP4Audio=%v SplitAudio=%v FilterAds=%v, want %v/%v/true", tc.name, got.SplitMP4Audio, got.SplitAudio, got.FilterAds, tc.splitMP4, tc.splitA)
		}
	}
}

// 抖音's and TikTok's on-demand videos, opened or preloaded, play their
// sound apart; a live room or a 图文 post's music does not.
func TestShortVideoVODSplitsMP4Audio(t *testing.T) {
	t.Parallel()
	album := testNormalVideo("p", "图文")
	album.Album = &dy.PhotoAlbum{Photos: []dy.Photo{{URL: "https://p/1.webp"}}}
	for _, mode := range []appMode{modeDouyin, modeTikTok} {
		a := &app{mode: mode}
		if !a.vodOptions(testNormalVideo("v", "视频")).SplitMP4Audio {
			t.Errorf("%s video: no SplitMP4Audio", mode)
		}
		if a.vodOptions(testLiveVideo("room", "主播")).SplitMP4Audio || a.vodOptions(album).SplitMP4Audio {
			t.Errorf("%s live room or 图文: SplitMP4Audio", mode)
		}
	}
}

// Holding → over a 小红书 video plays it at 长按前进倍速 at once, with its
// sound apart, and letting go goes back to the speed before: by SetSpeed
// alone, no seek, and the bullet comments fly on without starting over.
func TestPluginXHSHoldForwardBoost(t *testing.T) {
	h := newXHSCommentHarness(t)
	a, p, tt := h.a, h.p, h.env.tt
	pl := h.open(t, "a")
	h.env.wait(t, "bullet comments", func() bool { return pl.dmLoaded && len(pl.danmaku) > 1 })
	h.mu.Lock()
	opened := h.opened[len(h.opened)-1]
	h.mu.Unlock()
	if !opened.SplitMP4Audio || opened.SplitAudio {
		t.Fatalf("小红书 MP4 opened with SplitMP4Audio=%v SplitAudio=%v", opened.SplitMP4Audio, opened.SplitAudio)
	}

	vp := pl.pl.vp.(*fakePluginClockVideo)
	speed := func() float64 { vp.mu.Lock(); defer vp.mu.Unlock(); return vp.speed }
	b := pl.danmaku[1]
	at := b.At + 2*time.Second
	vp.setPos(at)
	// The paints below are the layer's alone: 清屏 keeps the stage from
	// painting it too, on the tester's clock.
	a.clear = true
	a.dmSprites.layerMoving = true
	a.dmSprites.layerNow = time.Now()
	paint := func(step time.Duration) float32 {
		t.Helper()
		at += step
		vp.setPos(at)
		a.dmSprites.layerNow = a.dmSprites.layerNow.Add(time.Second)
		out, _ := a.pluginFly(p, pl, 1280, 400, 0, dmPointer{})
		for _, f := range out {
			if f.d.Text == b.Text {
				return f.x
			}
		}
		t.Fatalf("%q not flying at %v: %q", b.Text, at, pluginFlyingTexts(out))
		return 0
	}
	x0 := paint(0)

	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	if !a.fwd.boosted || speed() != a.boostRateValue() || pl.seeking || vp.Position() != at || !tt.HasText("2 倍速播放中 ▸▸") {
		t.Fatalf("→ held: boosted %v, speed %g, seeking %v, at %v (want %v), texts %q", a.fwd.boosted, speed(), pl.seeking, vp.Position(), at, tt.Texts())
	}
	x1 := paint(2 * time.Second) // a second at 2x
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.fwd.boosted || speed() != 1 || pl.seeking || vp.Position() != at {
		t.Fatalf("→ let go of: boosted %v, speed %g, seeking %v, at %v (want %v)", a.fwd.boosted, speed(), pl.seeking, vp.Position(), at)
	}
	x2 := paint(time.Second)
	if !(x0 > x1 && x1 > x2) {
		t.Fatalf("%q at x %v, %v, %v: want it to fly on through the boost", b.Text, x0, x1, x2)
	}

	// The next note, opened with → still held, plays at the boost too.
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.Advance(boostHoldDelay)
	tt.Frame()
	pl = h.open(t, "b")
	next := pl.pl.vp.(*fakePluginClockVideo)
	nextSpeed := func() float64 { next.mu.Lock(); defer next.mu.Unlock(); return next.speed }
	if !a.fwd.boosted || nextSpeed() != a.boostRateValue() {
		t.Fatalf("note opened while held: boosted %v, speed %g", a.fwd.boosted, nextSpeed())
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if nextSpeed() != 1 {
		t.Fatalf("let go of over the next note: speed %g", nextSpeed())
	}
}
