package bili

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// #749: a post's emotes come with their pictures; text between them, a lone
// line break included, stays, and an emote with no picture stays its text.
func TestBiliDynamicFeedEmoteSegments(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/all":
			w.Write([]byte(`{"code":0,"data":{"has_more":false,"offset":"","items":[
				{"id_str":"30","type":"DYNAMIC_TYPE_WORD","modules":{"module_author":{"mid":5,"name":"星瞳"},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_OPUS","opus":{"summary":{"text":"早安[大头]\n[哭哭][旧]","rich_text_nodes":[
						{"type":"RICH_TEXT_NODE_TYPE_TEXT","text":"早安"},
						{"type":"RICH_TEXT_NODE_TYPE_EMOJI","text":"[大头]","emoji":{"icon_url":"http://i0.hdslb.com/bfs/emote/a.png"}},
						{"type":"RICH_TEXT_NODE_TYPE_TEXT","text":"\n"},
						{"type":"RICH_TEXT_NODE_TYPE_EMOJI","text":"[哭哭]","emoji":{"icon_url":"//i0.hdslb.com/bfs/emote/b.png"}},
						{"type":"RICH_TEXT_NODE_TYPE_EMOJI","text":"[旧]","emoji":{"icon_url":""}}
					]}}}}}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})
	page, err := c.DynamicVideos(context.Background(), DynamicQuery{All: true, IncludeText: true})
	if err != nil || len(page.Items) != 1 || page.Items[0].Dynamic == nil {
		t.Fatalf("feed = %+v, %v", page, err)
	}
	want := []CommentSegment{
		{Kind: SegmentText, Text: "早安"},
		{Kind: SegmentEmote, Text: "[大头]", URL: "https://i0.hdslb.com/bfs/emote/a.png"},
		{Kind: SegmentText, Text: "\n"},
		{Kind: SegmentEmote, Text: "[哭哭]", URL: "https://i0.hdslb.com/bfs/emote/b.png"},
		{Kind: SegmentText, Text: "[旧]"},
	}
	got := page.Items[0].Dynamic.TextSegments
	if len(got) != len(want) {
		t.Fatalf("segments = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("segment %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
