package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/bili"
)

type fakeBiliDynamic struct {
	bili.CollectionService
	mu      sync.Mutex
	queries []bili.DynamicQuery
	bodies  int
}

func (f *fakeBiliDynamic) PostBody(_ context.Context, ref bili.PostRef) (bili.PostBody, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies++
	if ref.OpusID != "1278163794697125911" || ref.CVID != "42" {
		return bili.PostBody{}, fmt.Errorf("wrong original %+v", ref)
	}
	return bili.PostBody{Title: "原作标题", Images: []string{"//i0.hdslb.com/inline.jpg"}, Blocks: []bili.PostBlock{
		{Kind: "image", Ratio: 2}, {Kind: "paragraph", Runs: []bili.PostRun{{Text: "正文末段"}}},
	}}, nil
}

func (f *fakeBiliDynamic) LoggedIn() bool { return true }
func (f *fakeBiliDynamic) CurrentAccount() bili.Account {
	return bili.Account{MID: 77, Name: "测试号"}
}
func (f *fakeBiliDynamic) MediaClient() *http.Client { return nil }
func (f *fakeBiliDynamic) DanmakuSegment(context.Context, int64, int) ([]bili.Danmaku, error) {
	return nil, nil
}

func (f *fakeBiliDynamic) DynamicVideos(_ context.Context, q bili.DynamicQuery) (bili.DynamicPage, error) {
	f.mu.Lock()
	f.queries = append(f.queries, q)
	f.mu.Unlock()

	video := bili.Video{
		AID:      500,
		BVID:     "BV1dyn000001",
		Title:    "动态新片",
		Cover:    "https://i0.hdslb.com/v1.jpg",
		Duration: 120 * time.Second,
		PubDate:  time.Unix(1735000000, 0),
		Owner:    bili.Author{MID: 99, Name: "影视飓风", Avatar: "https://i0.hdslb.com/up.jpg"},
		Stat:     bili.Stat{View: 152000},
	}
	fwdVideo := bili.Video{
		AID:      600,
		BVID:     "BV1orig00001",
		Title:    "被转发的视频",
		Cover:    "https://i0.hdslb.com/v2.jpg",
		Duration: 60 * time.Second,
		PubText:  "1小时前",
		TName:    "转发",
		Owner:    bili.Author{MID: 7, Name: "转发君"},
	}
	if !q.All {
		return bili.DynamicPage{
			Items:      []bili.Video{video, fwdVideo, {EPID: 1002, Title: "第2话", TName: "国创"}},
			NextOffset: "off_video_2",
			HasMore:    true,
		}, nil
	}

	draw := bili.Video{
		Title:   "开箱报告",
		Cover:   "https://i0.hdslb.com/p1.jpg",
		Desc:    "第一行\n第二行",
		PubText: "2小时前",
		TName:   "图文",
		Link:    "https://t.bilibili.com/200",
		Owner:   bili.Author{MID: 99, Name: "影视飓风", Avatar: "https://i0.hdslb.com/up.jpg"},
		Dynamic: &bili.DynamicPost{
			ID:       "200",
			Kind:     "draw",
			Title:    "开箱报告",
			Text:     "第一行\n第二行",
			Topic:    "摄影",
			Pictures: []string{"https://i0.hdslb.com/p1.jpg", "https://i0.hdslb.com/p2.jpg"},
		},
	}
	word := bili.Video{
		Title:   "纯文字动态测试",
		Desc:    "纯文字第一行\n纯文字第二行",
		PubDate: time.Unix(1735000200, 0),
		TName:   "动态",
		Link:    "https://t.bilibili.com/201",
		Owner:   bili.Author{MID: 100, Name: "文字君"},
		Dynamic: &bili.DynamicPost{
			ID:   "201",
			Kind: "word",
			Text: "纯文字第一行\n纯文字第二行",
		},
	}
	fwdDraw := bili.Video{
		Title:   "推荐大家看看",
		Cover:   "https://i0.hdslb.com/orig1.jpg",
		Desc:    "推荐大家看看",
		PubText: "10分钟前",
		TName:   "转发",
		Link:    "https://t.bilibili.com/202",
		Owner:   bili.Author{MID: 7, Name: "转发君", Avatar: "https://i0.hdslb.com/fwd.jpg"},
		Dynamic: &bili.DynamicPost{
			ID:           "202",
			BodyRef:      bili.PostRef{OpusID: "1278163794697125911", CVID: "42"},
			Kind:         "forward",
			ForwardText:  "推荐大家看看",
			OrigAuthor:   bili.Author{MID: 88, Name: "原作者", Avatar: "https://i0.hdslb.com/orig_up.jpg"},
			OrigTitle:    "原作标题",
			OrigText:     "原动态完整正文",
			OrigPictures: []string{"https://i0.hdslb.com/orig1.jpg"},
		},
	}
	return bili.DynamicPage{
		Items:      []bili.Video{video, fwdVideo, draw, word, fwdDraw},
		NextOffset: "off_all_2",
		HasMore:    true,
	}, nil
}

func TestBiliDynamicFilterAndRichCardMapping(t *testing.T) {
	fake := &fakeBiliDynamic{}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	// Default dynamic feed loads "综合" (All + IncludeText) and advertises the "综合 / 视频" filter.
	var allPage FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/feed?channel=dynamic&cursor=off_1", nil, &allPage); code != http.StatusOK {
		t.Fatalf("GET dynamic default: HTTP %d", code)
	}
	wantOptions := []FilterOption{{Value: "all", Label: "综合"}, {Value: "video", Label: "视频"}}
	if len(allPage.Filters) != 1 || allPage.Filters[0].Key != "type" || !slices.Equal(allPage.Filters[0].Options, wantOptions) {
		t.Fatalf("filters = %+v", allPage.Filters)
	}
	if !allPage.HasMore || allPage.NextCursor != "off_all_2" {
		t.Fatalf("pagination = cursor=%q hasMore=%v", allPage.NextCursor, allPage.HasMore)
	}
	if len(allPage.Items) != 5 {
		t.Fatalf("want 5 items in 综合 dynamic, got %d: %+v", len(allPage.Items), allPage.Items)
	}

	videoCard, fwdVideoCard, drawCard, wordCard, fwdDrawCard :=
		allPage.Items[0], allPage.Items[1], allPage.Items[2], allPage.Items[3], allPage.Items[4]

	if videoCard.ID != "BV1dyn000001" || videoCard.Extra["kind"] != nil {
		t.Fatalf("videoCard = %+v", videoCard)
	}
	if fwdVideoCard.ID != "BV1orig00001" || fwdVideoCard.Badge != "转发" {
		t.Fatalf("fwdVideoCard = %+v", fwdVideoCard)
	}

	// Picture post card carries full text, all proxied HD image URLs, avatar, and multi-image badge.
	if drawCard.ID != "dyn:200" || drawCard.Badge != "图文 · 2图" || drawCard.Subtitle != "影视飓风 · 2小时前" || drawCard.Cover == "" {
		t.Fatalf("drawCard = %+v", drawCard)
	}
	if drawCard.Extra["kind"] != "dynamic" || drawCard.Extra["dynamicType"] != "draw" || drawCard.Extra["text"] != "第一行\n第二行" || drawCard.Extra["topic"] != "摄影" {
		t.Fatalf("drawCard.Extra = %+v", drawCard.Extra)
	}
	imgs, _ := drawCard.Extra["images"].([]any)
	if len(imgs) != 2 || !strings.Contains(imgs[0].(string), "/api/v1/image?") || !strings.Contains(imgs[1].(string), "p2.jpg") {
		t.Fatalf("drawCard images = %+v", drawCard.Extra["images"])
	}
	if avatar, _ := drawCard.Extra["authorAvatar"].(string); !strings.Contains(avatar, "/api/v1/image?") {
		t.Fatalf("drawCard authorAvatar = %q", avatar)
	}

	// Pure-text post has empty cover, "动态" badge, and preserves full multi-line body.
	if wordCard.ID != "dyn:201" || wordCard.Cover != "" || wordCard.Badge != "动态" {
		t.Fatalf("wordCard = %+v", wordCard)
	}
	if wordCard.Extra["kind"] != "dynamic" || wordCard.Extra["dynamicType"] != "word" || wordCard.Extra["text"] != "纯文字第一行\n纯文字第二行" {
		t.Fatalf("wordCard.Extra = %+v", wordCard.Extra)
	}

	// Forwarded picture post carries forwarder comment and original author/text/images.
	if fwdDrawCard.ID != "dyn:202" || fwdDrawCard.Badge != "转发图文" || fwdDrawCard.Title != "推荐大家看看" {
		t.Fatalf("fwdDrawCard = %+v", fwdDrawCard)
	}
	if fwdDrawCard.Extra["dynamicType"] != "forward" || fwdDrawCard.Extra["forwardText"] != "推荐大家看看" || fwdDrawCard.Extra["origAuthor"] != "原作者" || fwdDrawCard.Extra["origText"] != "原动态完整正文" {
		t.Fatalf("fwdDrawCard.Extra = %+v", fwdDrawCard.Extra)
	}
	origImgs, _ := fwdDrawCard.Extra["origImages"].([]any)
	if len(origImgs) != 1 || !strings.Contains(origImgs[0].(string), "orig1.jpg") {
		t.Fatalf("fwdDrawCard origImages = %+v", fwdDrawCard.Extra["origImages"])
	}

	fake.mu.Lock()
	before := fake.bodies
	fake.mu.Unlock()
	if before != 0 || fwdDrawCard.Extra["opusId"] != "1278163794697125911" || drawCard.Extra["opusId"] != nil {
		t.Fatal("feed should only carry the original article reference")
	}
	extra, err := json.Marshal(fwdDrawCard.Extra)
	if err != nil {
		t.Fatal(err)
	}
	var d Detail
	if code := call(t, c, "GET", "/api/v1/modes/bili/detail?id=dyn:202&extra="+url.QueryEscape(string(extra)), nil, &d); code != http.StatusOK {
		t.Fatalf("GET dynamic detail: HTTP %d", code)
	}
	body := d.PostBody
	if d.Card.ID != "dyn:202" || body == nil || len(body.Blocks) != 2 || body.Blocks[0].Ratio != 2 || body.Blocks[1].Runs[0].Text != "正文末段" || len(body.Images) != 1 {
		t.Fatal("missing ordered dynamic detail")
	}
	img, err := url.Parse(body.Images[body.Blocks[0].ImageIndex])
	if err != nil || img.Path != "/api/v1/image" || img.Query().Get("source") != "bili" || img.Query().Get("url") != "https://i0.hdslb.com/inline.jpg" {
		t.Fatal("inline image must use the Bili proxy")
	}

	// Switching filter to "视频" asks for video-only dynamics and keeps the filter bar.
	var videoPage FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/feed?channel=dynamic&filter="+url.QueryEscape("type=video"), nil, &videoPage); code != http.StatusOK {
		t.Fatalf("GET dynamic video filter: HTTP %d", code)
	}
	if len(videoPage.Filters) != 1 || !slices.Equal(videoPage.Filters[0].Options, wantOptions) {
		t.Fatalf("videoPage filters = %+v", videoPage.Filters)
	}
	if len(videoPage.Items) != 3 || videoPage.Items[0].ID != "BV1dyn000001" || videoPage.Items[1].ID != "BV1orig00001" {
		t.Fatalf("videoPage items = %+v", videoPage.Items)
	}

	if ep := videoPage.Items[2]; ep.ID != "ep1002" || ep.Ref != 1002 || ep.Badge != "国创" {
		t.Fatalf("episode target = %+v", ep)
	}

	fake.mu.Lock()
	qs := append([]bili.DynamicQuery(nil), fake.queries...)
	fake.mu.Unlock()
	if len(qs) != 2 {
		t.Fatalf("recorded queries = %+v", qs)
	}
	if !qs[0].All || !qs[0].IncludeText || qs[0].Offset != "off_1" {
		t.Fatalf("query[0] = %+v", qs[0])
	}
	if qs[1].All || qs[1].IncludeText || qs[1].Offset != "" {
		t.Fatalf("query[1] = %+v", qs[1])
	}
}
