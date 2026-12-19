package app

import (
	"strings"
	"testing"

	"douyin/internal/bili"
)

// #749 with #740: a picture post whose text has an emote keeps its own title
// on the card, and its post shows the emote as a picture alongside the long
// picture read at full width.
func TestBiliPostEmoteBesideLongPicture(t *testing.T) {
	t.Parallel()
	const (
		long  = "https://i0.hdslb.com/bfs/new_dyn/long.png"
		emote = "https://i0.hdslb.com/bfs/emote/cry.png"
	)
	post := bili.Video{Title: "长图礼包", Owner: bili.Author{MID: 23, Name: "异环"}, Cover: long, Dynamic: &bili.DynamicPost{
		ID: "43", Kind: "draw", CommentType: 11, CommentOID: 91, Title: "长图礼包", Text: "开服啦[哭哭]", Pictures: []string{long},
		TextSegments: []bili.CommentSegment{{Kind: bili.SegmentText, Text: "开服啦"}, {Kind: bili.SegmentEmote, Text: "[哭哭]", URL: emote}},
	}}
	a, tt, _ := showBiliPost(t, post, biliTestPicture(t, 300, 3000))
	for _, text := range tt.Texts() {
		if strings.Contains(text, "开服啦") {
			t.Fatalf("the card's title is its text: %q", tt.Texts())
		}
	}
	if err := tt.Click(post.Title); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "the long picture and the emote decoded", func() bool {
		read, cry := a.bili.img.m["@read:"+long], a.bili.img.m[emote]
		if read == nil || read.bmp == nil || cry == nil || cry.bmp == nil {
			return false
		}
		w, h := read.bmp.Size()
		return w == 300 && h == 3000
	})
	if !tt.HasText("开服啦[哭哭]") {
		t.Fatalf("post text missing: %q", tt.Texts())
	}
}
