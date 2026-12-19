package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/hg"
	"douyin/internal/rr"
)

// fakeCDN serves a few bytes of "video" at /ok/*, with Range, and 404s the
// rest: what the loopback proxy passes through for a progressive stream.
func fakeCDN(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/ok/") {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "v.mp4", time.Time{}, strings.NewReader("FAKE-VIDEO:"+r.URL.Path))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// swap sets *p to v for the test.
func swap[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

// playAndFetch plays req and reads the stream the session names.
func playAndFetch(t *testing.T, c *Core, req PlayRequest) (PlaySession, string) {
	t.Helper()
	var s PlaySession
	if code := call(t, c, "POST", "/api/v1/play", req, &s); code != http.StatusOK {
		t.Fatalf("play %s: HTTP %d", req.Source, code)
	}
	if !strings.HasPrefix(s.StreamURL, "http://127.0.0.1:") {
		t.Fatalf("streamUrl %q is not loopback", s.StreamURL)
	}
	return s, httpGet(t, s.StreamURL)
}

func httpGet(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s %s", u, resp.Status, b)
	}
	return string(b)
}

type danmakuPage struct {
	Items []DanmakuItem `json:"items"`
}

type searchPage struct {
	Sections []SearchSection `json:"sections"`
}

// --- MyBili ---

type fakeBili struct {
	bili.CollectionService // what the test does not reach panics
	cdn                    string
	commentAIDs            []int64
	commentModes           []int
}

var fakeBV = "BV1xx411c7mD"

func (f *fakeBili) LoggedIn() bool               { return false }
func (f *fakeBili) CurrentAccount() bili.Account { return bili.Account{} }
func (f *fakeBili) MediaClient() *http.Client    { return nil }
func (f *fakeBili) Recommend(context.Context, int) ([]bili.Video, error) {
	return []bili.Video{{AID: 7, BVID: fakeBV, Title: "首页视频", Owner: bili.Author{MID: 9, Name: "UP"}, Duration: 700 * time.Second}}, nil
}
func (f *fakeBili) VideoDetail(_ context.Context, bvid string) (bili.VideoDetail, error) {
	return bili.VideoDetail{
		Video: bili.Video{AID: 7, BVID: bvid, Title: "首页视频", Desc: "简介第一行\nhttps://b23.tv/x", Owner: bili.Author{MID: 9, Name: "UP"}},
		Pages: []bili.Page{
			{CID: 11, Index: 1, Part: "上", Duration: 300 * time.Second, Width: 1920, Height: 1080},
			{CID: 12, Index: 2, Part: "下", Duration: 400 * time.Second, Width: 1920, Height: 1080},
		},
	}, nil
}
func (f *fakeBili) Related(context.Context, string) ([]bili.Video, error) { return nil, nil }
func (f *fakeBili) SpaceProfile(_ context.Context, mid int64) (bili.SpaceProfile, error) {
	return bili.SpaceProfile{MID: mid, Name: "UP", Fans: 341000, ArchiveCount: 24}, nil
}
func (f *fakeBili) PlayerInfo(_ context.Context, _ string, cid int64) (bili.PlayerInfo, error) {
	return bili.PlayerInfo{LastPlayTime: 30 * time.Second, Chapters: []bili.Chapter{
		{Title: "正文", From: 15 * time.Second, To: 90 * time.Second, Image: "//i0.hdslb.com/ch.jpg"},
	}, Subtitles: []bili.SubtitleTrack{
		{ID: 1, Lang: "ai-zh", Label: "中文（自动生成）", URL: "https://sub/zh"},
		{ID: 2, Lang: "ai-en", Label: "English", URL: "https://sub/en"},
	}}, nil
}
func (f *fakeBili) FetchSubtitle(_ context.Context, u string) ([]bili.SubtitleCue, error) {
	text := map[string]string{"https://sub/zh": "你好", "https://sub/en": "Hello"}[u]
	return []bili.SubtitleCue{{From: time.Second, To: 3 * time.Second, Text: text}}, nil
}
func (f *fakeBili) PlayURL(_ context.Context, _ string, cid int64, _ int) (bili.Playback, error) {
	return bili.Playback{
		CID: cid, Quality: 80, URL: fmt.Sprintf("%s/ok/bili-%d.mp4", f.cdn, cid), Duration: 400 * time.Second,
		AcceptQualities: []bili.QualityOption{{QN: 80, Label: "1080P 高清"}, {QN: 64, Label: "720P"}},
	}, nil
}
func (f *fakeBili) DanmakuSegment(_ context.Context, _ int64, segment int) ([]bili.Danmaku, error) {
	switch segment {
	case 1:
		return []bili.Danmaku{{At: 10 * time.Second, Mode: 1, Color: 0xFF0000, Text: "第一段"}}, nil
	case 2:
		return []bili.Danmaku{{At: 370 * time.Second, Mode: 5, Color: 0xFFFFFF, Text: "第二段"}}, nil
	default:
		return nil, nil
	}
}
func (f *fakeBili) Search(context.Context, string, int) ([]bili.Video, bool, error) {
	return []bili.Video{{BVID: fakeBV, Title: "搜到的"}}, false, nil
}
func (f *fakeBili) SearchPGC(context.Context, string, int) ([]bili.PGCSeason, bool, error) {
	return []bili.PGCSeason{{SeasonID: 33, Title: "番剧"}}, false, nil
}
func (f *fakeBili) PGCSeasonDetail(_ context.Context, _, _ int64) (bili.PGCSeason, error) {
	return bili.PGCSeason{
		SeasonID: 33,
		Title:    "番剧",
		Episodes: []bili.PGCEpisode{
			{EPID: 101, AID: 1001, CID: 5001, Title: "1"},
			{EPID: 102, AID: 1002, CID: 5002, Title: "2"},
			{EPID: 103, AID: 0, CID: 5003, Title: "3"},
		},
	}, nil
}
func (f *fakeBili) Comments(_ context.Context, aid int64, offset string, sortMode int) (bili.CommentPage, error) {
	f.commentAIDs = append(f.commentAIDs, aid)
	f.commentModes = append(f.commentModes, sortMode)
	if offset == "" {
		return bili.CommentPage{
			Items: []bili.Comment{
				{
					RPID: aid*10 + 1, Author: "热评用户", Content: fmt.Sprintf("热评-%d", aid), Likes: 42, ReplyCount: 3,
					Pictures: []bili.CommentPicture{{URL: "//i0.hdslb.com/photo.jpg"}},
					PreviewReplies: []bili.Comment{{
						Author: "观众", Content: "同意", Pictures: []bili.CommentPicture{{URL: "https://i1.hdslb.com/reply.jpg"}},
					}},
				},
			},
			NextOffset: fmt.Sprintf("cursor-%d-2", aid),
			HasMore:    true,
		}, nil
	}
	return bili.CommentPage{
		Items: []bili.Comment{
			{RPID: aid*10 + 2, Author: "翻页用户", Content: fmt.Sprintf("第二页-%d-%s", aid, offset), Likes: 7},
		},
		NextOffset: "",
		HasMore:    false,
	}, nil
}

func TestBiliFeedDetailPlayDanmakuSearch(t *testing.T) {
	cdn := fakeCDN(t)
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return &fakeBili{cdn: cdn.URL} })
	c := startCore(t, Config{})

	var feed FeedPage
	call(t, c, "GET", "/api/v1/modes/bili/feed?channel=home", nil, &feed)
	if len(feed.Items) != 1 || feed.Items[0].ID != fakeBV || feed.Items[0].Aspect != Aspect16x9 {
		t.Fatalf("feed = %+v", feed.Items)
	}
	var env struct{ Error Error }
	if code := call(t, c, "GET", "/api/v1/modes/bili/feed?channel=dynamic", nil, &env); code != http.StatusUnauthorized || env.Error.Action != ActionLogin {
		t.Fatalf("dynamic signed out: %d %+v", code, env)
	}

	var d Detail
	call(t, c, "GET", "/api/v1/modes/bili/detail?id="+fakeBV, nil, &d)
	if len(d.Routes) != 1 || len(d.Routes[0].Episodes) != 2 || d.Routes[0].Episodes[1].Ref != 12 {
		t.Fatalf("detail routes = %+v", d.Routes)
	}

	s, body := playAndFetch(t, c, PlayRequest{Source: ModeBili, ID: fakeBV, EpisodeIndex: 1})
	if body != "FAKE-VIDEO:/ok/bili-12.mp4" {
		t.Fatalf("stream body = %q", body)
	}
	if d.Description != "简介第一行\nhttps://b23.tv/x" || s.Description != d.Description {
		t.Fatalf("description detail=%q session=%q", d.Description, s.Description)
	}
	if s.StreamType != "progressive" || s.ResumePositionSec != 30 || s.CurrentEpisodeIndex != 1 || len(s.Qualities) != 2 || !s.Qualities[0].Active {
		t.Fatalf("session = %+v", s)
	}
	if len(s.Chapters) != 1 || s.Chapters[0].Title != "正文" || s.Chapters[0].StartSec != 15 || s.Chapters[0].EndSec != 90 || !strings.Contains(s.Chapters[0].Cover, "source=bili") {
		t.Fatal("missing chapter timing or proxied cover")
	}
	if !s.Danmaku.Supported || s.Danmaku.Mode != "vod" || len(s.Subtitles) != 3 || !s.Subtitles[0].Bilingual {
		t.Fatalf("danmaku/subtitles = %+v %+v", s.Danmaku, s.Subtitles)
	}
	if vtt := httpGet(t, s.Subtitles[0].URL); !strings.Contains(vtt, "你好\nHello") {
		t.Fatalf("bilingual vtt = %q", vtt)
	}

	var dm danmakuPage
	call(t, c, "GET", s.Danmaku.Endpoint+"&seg=1", nil, &dm)
	if len(dm.Items) != 1 || dm.Items[0].Text != "第二段" || dm.Items[0].Mode != 5 {
		t.Fatalf("danmaku seg 1 = %+v", dm.Items)
	}

	var sr searchPage
	call(t, c, "GET", "/api/v1/search?mode=bili&q="+url.QueryEscape("测试"), nil, &sr)
	if len(sr.Sections) != 1 || len(sr.Sections[0].Items) != 2 || sr.Sections[0].Items[0].ID != "ss33" {
		t.Fatalf("search = %+v", sr.Sections)
	}
}

func TestBiliCommentsResolutionAndPagination(t *testing.T) {
	fake := &fakeBili{}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	// 1. BVID hot comments + cursor pagination.
	var page1 CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id="+fakeBV, nil, &page1); code != http.StatusOK {
		t.Fatalf("bvid comments page1 HTTP %d", code)
	}
	if len(page1.Items) != 1 || page1.Items[0].Text != "热评-7" || !page1.HasMore || page1.NextCursor != "cursor-7-2" {
		t.Fatalf("bvid page1 = %+v", page1)
	}
	if replies := page1.Items[0].Replies; len(replies) != 1 || replies[0].Author != "观众" || replies[0].Text != "同意" {
		t.Fatalf("bvid preview replies = %+v", replies)
	}
	comment := page1.Items[0]
	if !slices.Equal(comment.Images, []string{c.env.ImageURL(ModeBili, "https://i0.hdslb.com/photo.jpg")}) ||
		!slices.Equal(comment.Replies[0].Images, []string{c.env.ImageURL(ModeBili, "https://i1.hdslb.com/reply.jpg")}) {
		t.Fatal("missing proxied comment or reply image")
	}
	var page2 CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id="+fakeBV+"&cursor="+url.QueryEscape(page1.NextCursor), nil, &page2); code != http.StatusOK {
		t.Fatalf("bvid comments page2 HTTP %d", code)
	}
	if len(page2.Items) != 1 || page2.Items[0].Text != "第二页-7-cursor-7-2" || page2.HasMore {
		t.Fatalf("bvid page2 = %+v", page2)
	}

	// 2. PGC ep id matches that episode's AID instead of always taking episode 0.
	var epPage CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id=ep102", nil, &epPage); code != http.StatusOK {
		t.Fatalf("ep102 comments HTTP %d", code)
	}
	if len(epPage.Items) != 1 || epPage.Items[0].Text != "热评-1002" {
		t.Fatalf("ep102 comments = %+v", epPage)
	}

	// 3. Unmatched ep id and ep with zero AID fall back to episode 0's AID (1001).
	var unmatchedPage CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id=ep999", nil, &unmatchedPage); code != http.StatusOK {
		t.Fatalf("ep999 comments HTTP %d", code)
	}
	if len(unmatchedPage.Items) != 1 || unmatchedPage.Items[0].Text != "热评-1001" {
		t.Fatalf("ep999 comments = %+v", unmatchedPage)
	}
	var zeroAidPage CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id=ep103", nil, &zeroAidPage); code != http.StatusOK {
		t.Fatalf("ep103 comments HTTP %d", code)
	}
	if len(zeroAidPage.Items) != 1 || zeroAidPage.Items[0].Text != "热评-1001" {
		t.Fatalf("ep103 comments = %+v", zeroAidPage)
	}

	// 4. Season id (ss33) uses episode 0's AID (1001).
	var ssPage CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/comments?id=ss33", nil, &ssPage); code != http.StatusOK {
		t.Fatalf("ss33 comments HTTP %d", code)
	}
	if len(ssPage.Items) != 1 || ssPage.Items[0].Text != "热评-1001" {
		t.Fatalf("ss33 comments = %+v", ssPage)
	}

	if want := []int64{7, 7, 1002, 1001, 1001, 1001}; !slices.Equal(fake.commentAIDs, want) {
		t.Fatalf("comment AIDs = %v, want %v", fake.commentAIDs, want)
	}
	if want := []int{3, 3, 3, 3, 3, 3}; !slices.Equal(fake.commentModes, want) {
		t.Fatalf("comment sort modes = %v, want %v", fake.commentModes, want)
	}
}

// --- MyRenren ---

type fakeRR struct {
	rr.Service
	cdn     string
	retried bool
}

func (f *fakeRR) LoggedIn() bool                                   { return false }
func (f *fakeRR) CurrentAccount() rr.Account                       { return rr.Account{} }
func (f *fakeRR) MediaHeaders() map[string]string                  { return nil }
func (f *fakeRR) MediaClient() *http.Client                        { return nil }
func (f *fakeRR) Categories(context.Context) ([]rr.Channel, error) { return nil, errors.New("offline") }
func (f *fakeRR) HomePage(context.Context, string, int) (rr.HomePage, error) {
	return rr.HomePage{Page: 1, Sections: []rr.Section{{ID: "hot", Name: "热播", Items: []rr.Drama{{ID: "d1", Title: "人人剧", DramaType: "TV"}}}}}, nil
}
func (f *fakeRR) DramaPage(_ context.Context, id, _ string, _ bool) (rr.DramaDetail, error) {
	return rr.DramaDetail{
		Drama:    rr.Drama{ID: id, Title: "人人剧", DramaType: "TV", Actors: "甲/乙"},
		Episodes: []rr.Episode{{SID: "101", EpisodeNo: 1}, {SID: "102", EpisodeNo: 2}},
	}, nil
}
func (f *fakeRR) DramaRecommend(context.Context, string) ([]rr.Drama, error) { return nil, nil }

// ResolvePlay hands out a dead CDN first and a live one on the Alibaba
// Cloud retry, as the desktop's failover expects.
func (f *fakeRR) ResolvePlay(_ context.Context, _, sid, _ string, retryAli bool) (rr.Playback, error) {
	u := f.cdn + "/dead/" + sid + ".mp4"
	if retryAli {
		f.retried = true
		u = f.cdn + "/ok/rr-" + sid + ".mp4"
	}
	return rr.Playback{EpisodeSID: sid, Quality: "HD", URL: u, Duration: 2400 * time.Second, OpeningLength: 90 * time.Second,
		Qualities: []rr.QualityOption{{Code: "HD", Label: "高清", CanPlay: true}}}, nil
}
func (f *fakeRR) Danmaku(context.Context, string, bool) ([]rr.Danmaku, error) {
	return []rr.Danmaku{{At: 5 * time.Second, Text: " 好看 ", Color: 0x00FF00}, {At: 900 * time.Second, Text: "后面"}}, nil
}
func (f *fakeRR) Search(context.Context, string, string, int) (rr.Page[rr.Drama], error) {
	return rr.Page[rr.Drama]{Items: []rr.Drama{{ID: "d1", Title: "人人剧"}}}, nil
}

func TestRenrenFeedDetailPlayDanmakuSearch(t *testing.T) {
	cdn := fakeCDN(t)
	fake := &fakeRR{cdn: cdn.URL}
	swap(t, &newRRService, func(rr.Config) rr.Service { return fake })
	c := startCore(t, Config{})

	var feed FeedPage
	call(t, c, "GET", "/api/v1/modes/renren/feed?channel=home", nil, &feed)
	if len(feed.Shelves) != 1 || feed.Shelves[0].Items[0].ID != "d1" || feed.Shelves[0].Aspect != Aspect2x3 {
		t.Fatalf("feed = %+v", feed)
	}
	var d Detail
	call(t, c, "GET", "/api/v1/modes/renren/detail?id=d1", nil, &d)
	if len(d.Routes[0].Episodes) != 2 || d.Routes[0].Episodes[1].ID != "102" || len(d.Actors) != 2 {
		t.Fatalf("detail = %+v", d)
	}

	// The preferred definition is Douyin's and TikTok's: 人人's own quality code still decides.
	var st Settings
	call(t, c, "PUT", "/api/v1/settings", map[string]any{"preferredQuality": "720P"}, &st)
	s, body := playAndFetch(t, c, PlayRequest{Source: ModeRenren, ID: "d1", EpisodeIndex: 1})
	if body != "FAKE-VIDEO:/ok/rr-102.mp4" || !fake.retried {
		t.Fatalf("stream body = %q (retried %v)", body, fake.retried)
	}
	if s.SkipIntroSec != 90 || s.CurrentEpisodeIndex != 1 || s.StreamType != "progressive" || len(s.Qualities) != 1 || s.Qualities[0].ID != "HD" || !s.Qualities[0].Active {
		t.Fatalf("session = %+v", s)
	}

	var dm danmakuPage
	call(t, c, "GET", s.Danmaku.Endpoint+"&seg=0", nil, &dm)
	if len(dm.Items) != 1 || dm.Items[0].Text != "好看" || dm.Items[0].Color != "#00FF00" {
		t.Fatalf("danmaku = %+v", dm.Items)
	}
	var sr searchPage
	call(t, c, "GET", "/api/v1/search?mode=renren&q=x", nil, &sr)
	if len(sr.Sections[0].Items) != 1 || sr.Sections[0].Error != "" {
		t.Fatalf("search = %+v", sr.Sections)
	}
}

// --- MyHongguo ---

type fakeHG struct {
	hg.Service
	cdn string
}

var fakeHEIC = []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic")

func (f *fakeHG) MediaClient() *http.Client { return nil }
func (f *fakeHG) Discover(_ context.Context, ch, _ string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{Items: []hg.Series{f.series()}}, nil
}
func (f *fakeHG) series() hg.Series {
	return hg.Series{ID: "s1", Title: "红果剧", CoverURL: "https://p3.example/cover.heic", EpisodeCount: 2}
}
func (f *fakeHG) GetSeries(context.Context, string) (hg.Series, error) { return f.series(), nil }
func (f *fakeHG) ListEpisodes(context.Context, string) ([]hg.Episode, error) {
	return []hg.Episode{{ID: "e1", Index: 1, Duration: 90 * time.Second}, {ID: "e2", Index: 2, Duration: 95 * time.Second}}, nil
}
func (f *fakeHG) SeriesRecommend(context.Context, string) ([]hg.Series, error) { return nil, nil }
func (f *fakeHG) ResolvePlayback(_ context.Context, ep string) (hg.Playback, error) {
	return hg.Playback{EpisodeID: ep, Duration: 95 * time.Second, Streams: []hg.Stream{
		{Definition: "720p", Codec: "h264", URL: f.cdn + "/ok/hg-" + ep + ".mp4", Width: 720, Height: 1280},
	}}, nil
}
func (f *fakeHG) ListDanmaku(_ context.Context, _, _ string, startMs int64, _ string) (hg.DanmakuPage, error) {
	return hg.DanmakuPage{Items: []hg.Danmaku{{ID: "a", At: time.Duration(startMs)*time.Millisecond + 2*time.Second, Text: "上头"}}}, nil
}
func (f *fakeHG) Search(context.Context, string, string, hg.SearchFilter) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{Items: []hg.Series{f.series()}}, nil
}
func (f *fakeHG) Image(context.Context, string) ([]byte, error) { return fakeHEIC, nil }

func TestHongguoFeedDetailPlayProgressDanmakuSearch(t *testing.T) {
	trustImageHosts(t)
	cdn := fakeCDN(t)
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return &fakeHG{cdn: cdn.URL}, nil })
	c := startCore(t, Config{})

	var feed FeedPage
	call(t, c, "GET", "/api/v1/modes/hongguo/feed?channel=recommend", nil, &feed)
	if len(feed.Items) != 1 {
		t.Fatalf("feed = %+v", feed)
	}
	card := feed.Items[0]
	if card.Aspect != Aspect3x4 || card.CoverFormat != "heic" {
		t.Fatalf("card = %+v", card)
	}
	resp, err := http.Get(card.Cover)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "image/heic" || string(img) != string(fakeHEIC) {
		t.Fatalf("cover: %s %q", resp.Header.Get("Content-Type"), img)
	}

	s, body := playAndFetch(t, c, PlayRequest{Source: ModeHongguo, ID: "s1", EpisodeIndex: 1})
	if body != "FAKE-VIDEO:/ok/hg-e2.mp4" || !s.IsVertical || s.Qualities[0].ID != "720p" || s.Episodes[1].ID != "e2" {
		t.Fatalf("session = %+v body %q", s, body)
	}

	// Progress lands in the local history the desktop shares, and the
	// detail resumes from it.
	call(t, c, "POST", "/api/v1/play/progress", ProgressReport{Source: ModeHongguo, ID: "s1", EpisodeIndex: 1, PositionSec: 42, DurationSec: 95}, nil)
	var d Detail
	deadline := time.Now().Add(3 * time.Second)
	for {
		call(t, c, "GET", "/api/v1/modes/hongguo/detail?id=s1", nil, &d)
		if d.ResumeEpisodeIndex == 1 && d.ResumePositionSec == 42 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.ResumeEpisodeIndex != 1 || d.ResumePositionSec != 42 || len(d.Routes[0].Episodes) != 2 {
		t.Fatalf("detail resume = ep %d at %d", d.ResumeEpisodeIndex, d.ResumePositionSec)
	}

	var dm danmakuPage
	call(t, c, "GET", s.Danmaku.Endpoint+"&seg=2", nil, &dm)
	if len(dm.Items) != 1 || dm.Items[0].TimeSec != 722 {
		t.Fatalf("danmaku = %+v", dm.Items)
	}
	var sr searchPage
	call(t, c, "GET", "/api/v1/search?mode=hongguo&q=x", nil, &sr)
	if len(sr.Sections[0].Items) != 1 {
		t.Fatalf("search = %+v", sr.Sections)
	}
}

type fakeHGTrackAccount struct {
	hgAccount
	signedIn atomic.Bool
}

func (a *fakeHGTrackAccount) LoggedIn() bool { return a.signedIn.Load() }

func (*fakeHGTrackAccount) CloudFavorites(context.Context) ([]hg.CloudFavorite, error) {
	return []hg.CloudFavorite{
		{Series: hg.Series{ID: "s1", Title: "同一部剧"}},
		{Series: hg.Series{ID: "s2", Title: "云端收藏"}, CollectedAt: time.Now().Add(time.Hour)},
	}, nil
}

func (*fakeHGTrackAccount) CloudHistory(_ context.Context, bookType, offset, _ int) (hg.CloudHistoryPage, error) {
	if bookType != hg.BookTypeSeries {
		return hg.CloudHistoryPage{}, nil
	}
	if offset == 0 {
		return hg.CloudHistoryPage{Items: []hg.CloudProgress{{Series: hg.Series{ID: "s1"}, EpisodeIndex: 2, Position: 42 * time.Second, UpdatedAt: time.Now().Add(time.Hour)}}, NextOffset: 1, HasMore: true}, nil
	}
	return hg.CloudHistoryPage{Items: []hg.CloudProgress{{Series: hg.Series{ID: "s3", Title: "云端观看"}, EpisodeIndex: 1}}}, nil
}

func (*fakeHGTrackAccount) CloudReservations(_ context.Context, online bool) ([]hg.CloudReservation, error) {
	if online {
		return []hg.CloudReservation{{ItemID: "s4", Series: hg.Series{ID: "s4", Title: "已上线的短剧"}, Playable: true, Online: true}}, nil
	}
	return []hg.CloudReservation{{ItemID: "5", Series: hg.Series{ID: "reservation:5", Title: "未上线的短剧"}, PublishText: "12月8日上线"}}, nil
}

func (*fakeHGTrackAccount) DeleteCloudReservations(_ context.Context, _ []string, _ bool) ([]hg.CloudReservation, error) {
	return nil, nil
}

func TestHongguoTrackShowsSignedInTabsAndAccountItems(t *testing.T) {
	service := &fakeHG{}
	account := &fakeHGTrackAccount{}
	account.signedIn.Store(true)
	swap(t, &newHGService, func(hg.Config) (hg.Service, error) { return service, nil })
	swap(t, &newHGAccount, func(hg.Service, string) hgAccount { return account })
	c := startCore(t, Config{})
	adapter, err := c.mode(ModeHongguo)
	if err != nil {
		t.Fatal(err)
	}
	hist := adapter.(*hongguoMode).hist
	if _, err := hist.ToggleFavorite(service.series()); err != nil {
		t.Fatal(err)
	}
	if err := hist.RecordProgress(service.series(), hg.Episode{ID: "e1", Index: 1}, 12*time.Second); err != nil {
		t.Fatal(err)
	}

	get := func(tab string) FeedPage {
		t.Helper()
		path := "/api/v1/modes/hongguo/feed?channel=track"
		if tab != "" {
			path += "&filter=" + url.QueryEscape("track="+tab)
		}
		var page FeedPage
		if status := call(t, c, "GET", path, nil, &page); status != http.StatusOK {
			t.Fatalf("track %s: HTTP %d", tab, status)
		}
		return page
	}
	favorites := get("")
	wantTabs := []FilterOption{{Value: "favorites", Label: "我的追剧"}, {Value: "recent", Label: "最近观看"}, {Value: "reservations", Label: "我的预约"}}
	if len(favorites.Filters) != 1 || !slices.Equal(favorites.Filters[0].Options, wantTabs) {
		t.Fatalf("track tabs = %+v", favorites.Filters)
	}
	// The shelf returns s1 before s2, even though only s2 has a collection time.
	if items := favorites.Items; len(items) != 2 || items[0].ID != "s1" || items[1].ID != "s2" || items[0].ProgressSec != 12 {
		t.Fatalf("favorites = %+v", items)
	}
	if items := get("recent").Items; len(items) != 2 || items[0].ID != "s1" || items[0].Episode != 2 || items[0].ProgressSec != 42 || items[1].ID != "s3" {
		t.Fatalf("recent = %+v", items)
	}
	if items := get("reservations").Items; len(items) != 2 || items[0].Badge != "已上线" || items[1].Subtitle != "12月8日上线" || items[1].Extra["reservationOnly"] != true {
		t.Fatalf("reservations = %+v", items)
	}

	account.signedIn.Store(false)
	local := get("")
	if !slices.Equal(local.Filters[0].Options, wantTabs[:2]) || len(local.Items) != 1 || local.Items[0].ID != "s1" {
		t.Fatalf("signed-out track = %+v", local)
	}
}
