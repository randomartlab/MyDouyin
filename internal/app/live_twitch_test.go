package app

import (
	"testing"

	livepkg "douyin/internal/live"
)

// #797: a Twitch room plays its HLS as the main stream, its chat reads
// without an account, and it stays out of the five-platform account count.
func TestMyLiveTwitchRoomPlaysHLSWithoutAccount(t *testing.T) {
	env := newMyLiveTestEnv(t)
	env.a.switchMode(modeLive)
	const hls = "https://edge.example/v1/playlist/720.m3u8"
	env.backend.mu.Lock()
	env.backend.plans["twitch:bigstream"] = livepkg.StreamPlan{
		Platform: livepkg.PlatformTwitch, RoomID: "bigstream", Anchor: "BigStream", Title: "Ranked grind",
		State: livepkg.StateLive, HlsURL: hls,
		Qualities: []livepkg.Quality{{ID: "chunked", Label: "1080p60 (source)"}, {ID: "720p60", Label: "720p60", Active: true}},
	}
	env.backend.mu.Unlock()

	// Pasting a channel link opens it.
	env.a.ml.rawInput = "https://www.twitch.tv/BigStream"
	env.a.liveSubmitInput()
	env.settle()
	cell := env.a.ml.cells[0]
	if cell.platform != livepkg.PlatformTwitch || cell.roomID != "bigstream" {
		t.Fatalf("pasted link opened %s:%s", cell.platform, cell.roomID)
	}
	if p := env.lastPlayer(); p == nil || p.url != hls || cell.fallbackStage != 0 || cell.activeProto != "HLS" {
		t.Fatalf("player %+v stage %d proto %q", p, cell.fallbackStage, cell.activeProto)
	}
	if ch, ok := env.a.ml.isChannelSubscribed(livepkg.PlatformTwitch, "bigstream"); !ok || ch.URL != "https://www.twitch.tv/bigstream" {
		t.Fatalf("subscription %+v %v", ch, ok)
	}

	env.a.ml.chatOpen = true
	env.tt.Frame()
	if !env.tt.HasText("Twitch 弹幕只能查看，暂不支持发送") || env.tt.HasText("去登录") {
		t.Fatalf("Twitch chat hint: %v", env.tt.Texts())
	}
	if !env.tt.HasText("账号 0/5") || !env.tt.HasText("Twitch") {
		t.Fatalf("account count or filter: %v", env.tt.Texts())
	}
	if got := env.a.liveAuthTarget(env.a.ml); got != "" {
		t.Fatalf("账号 opens on %q for a Twitch room", got)
	}
	// Quality switches ask the backend for that rendition.
	env.a.livePickQualityForCell(cell, livepkg.Quality{ID: "chunked"})
	env.settle()
	env.backend.mu.Lock()
	req := env.backend.lastRequest
	env.backend.mu.Unlock()
	if req.Platform != livepkg.PlatformTwitch || req.QualityID != "chunked" {
		t.Fatalf("quality request %+v", req)
	}
}

// An HLS-only plan's stream is its first choice; with FLV it backs FLV up.
func TestLiveStreamCandidatesHLSOnly(t *testing.T) {
	cands := buildLiveStreamCandidates(livepkg.StreamPlan{HlsURL: "https://x/a.m3u8"}, 0, false)
	if len(cands) != 1 || cands[0].stage != 0 || cands[0].proto != "HLS" {
		t.Fatalf("HLS only: %+v", cands)
	}
	cands = buildLiveStreamCandidates(livepkg.StreamPlan{FlvURL: "https://x/a.flv", HlsURL: "https://x/a.m3u8"}, 0, false)
	if len(cands) != 2 || cands[1].stage != 2 {
		t.Fatalf("FLV with HLS: %+v", cands)
	}
}
