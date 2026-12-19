package core

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"douyin/internal/bili"
)

// fakeBiliThread answers a reply thread whose second page is the last.
type fakeBiliThread struct {
	*fakeBili
	roots []int64
	pages []int
}

func (f *fakeBiliThread) Replies(_ context.Context, aid, root int64, page int) (bili.CommentPage, error) {
	f.roots, f.pages = append(f.roots, root), append(f.pages, page)
	return bili.CommentPage{
		Items: []bili.Comment{{
			RPID: 900 + int64(page), Author: "楼中楼", Content: "@UP 好[doge] 看BV1xx411c7mD", Liked: true, ReplyTo: "UP",
			Segments: []bili.CommentSegment{
				{Kind: bili.SegmentMention, Text: "@UP", MID: 9},
				{Kind: bili.SegmentText, Text: " 好"},
				{Kind: bili.SegmentEmote, Text: "[doge]", URL: "https://i0.hdslb.com/bfs/emote/doge.png"},
				{Kind: bili.SegmentURL, Text: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"},
			},
		}},
		HasMore: page < 2,
		Total:   21,
	}, nil
}

func TestBiliCommentThreadPagesAndKeepsSegments(t *testing.T) {
	fake := &fakeBiliThread{fakeBili: &fakeBili{}}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	var page1 CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id="+fakeBV+"&replyId=71", nil, &page1); code != http.StatusOK {
		t.Fatalf("replies page1 HTTP %d", code)
	}
	if !page1.HasMore || page1.NextCursor != "2" || page1.Total != 21 || len(page1.Items) != 1 {
		t.Fatalf("replies page1 = %+v", page1)
	}
	reply := page1.Items[0]
	if !reply.Liked || reply.ReplyTo != "UP" || len(reply.Segments) != 4 {
		t.Fatalf("reply = %+v", reply)
	}
	emote, link := reply.Segments[2], reply.Segments[3]
	if emote.Kind != "emote" || emote.Text != "[doge]" || !strings.Contains(emote.URL, "/api/v1/image?") {
		t.Fatalf("emote segment = %+v, want it drawn through the image proxy", emote)
	}
	if link.Kind != "url" || link.URL != "https://www.bilibili.com/video/BV1xx411c7mD" {
		t.Fatalf("link segment = %+v, want the site's own address", link)
	}

	var page2 CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id="+fakeBV+"&replyId=71&cursor="+page1.NextCursor, nil, &page2); code != http.StatusOK {
		t.Fatalf("replies page2 HTTP %d", code)
	}
	if page2.HasMore || page2.NextCursor != "" {
		t.Fatalf("replies page2 = %+v, want the last page", page2)
	}
	if len(fake.roots) != 2 || fake.roots[0] != 71 || fake.pages[0] != 1 || fake.pages[1] != 2 {
		t.Fatalf("Replies calls roots=%v pages=%v", fake.roots, fake.pages)
	}

	// Liking a comment signed out asks for a login instead of failing upstream.
	body := CommentLikeRequest{ID: fakeBV, CommentID: "901", Like: true}
	var errBody struct {
		Error struct{ Code string } `json:"error"`
	}
	if code := call(t, c, "POST", "/api/v1/modes/bili/comments/like", body, &errBody); code != http.StatusUnauthorized || errBody.Error.Code != "need_login" {
		t.Fatalf("signed-out like HTTP %d %+v, want need_login", code, errBody)
	}
}
