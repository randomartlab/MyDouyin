package core

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/tiktok"
	"douyin/internal/yt"
)

// signedBili is a signed-in B站 whose uploader 9 has a space and whose
// posts and follows are recorded.
type signedBili struct {
	fakeBili
	profErr  error
	posted   [][3]int64 // aid, root, parent
	texts    []string
	followed []int64
}

func (f *signedBili) LoggedIn() bool { return true }
func (f *signedBili) PostComment(_ context.Context, aid, root, parent int64, text string) (bili.Comment, error) {
	f.posted = append(f.posted, [3]int64{aid, root, parent})
	f.texts = append(f.texts, text)
	return bili.Comment{RPID: 99, Author: "我", Content: text}, nil
}
func (f *signedBili) SpaceProfile(context.Context, int64) (bili.SpaceProfile, error) {
	if f.profErr != nil {
		return bili.SpaceProfile{}, f.profErr
	}
	return bili.SpaceProfile{MID: 9, Name: "UP", Avatar: "//i0.hdslb.com/face.jpg", Sign: "签名", Fans: 1200, Likes: 3400, ArchiveCount: 21, IsFollowing: true}, nil
}
func (f *signedBili) SpaceVideos(_ context.Context, mid int64, page int, _, _ string) ([]bili.Video, bool, bool, error) {
	v := bili.Video{AID: int64(page), BVID: fakeBV, Title: "投稿", Owner: bili.Author{MID: mid, Name: "UP", Avatar: "//i0.hdslb.com/face.jpg"}}
	return []bili.Video{v}, page < 2, false, nil
}
func (f *signedBili) FollowAuthor(_ context.Context, mid int64, _ bool) error {
	f.followed = append(f.followed, mid)
	return nil
}

func TestPostCommentRoute(t *testing.T) {
	fake := &signedBili{}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	var page CommentPage
	call(t, c, "GET", "/api/v1/modes/bili/comments?id="+fakeBV, nil, &page)
	if !page.CanPost {
		t.Fatal("bili comments do not offer posting")
	}
	var got Comment
	req := CommentPostRequest{ID: fakeBV, Text: "  说得好 ", ReplyID: "71"}
	if code := call(t, c, "POST", "/api/v1/modes/bili/comments", req, &got); code != http.StatusOK {
		t.Fatalf("post HTTP %d", code)
	}
	if got.ID != "99" || got.Text != "说得好" || len(fake.posted) != 1 || fake.posted[0] != [3]int64{7, 71, 71} || fake.texts[0] != "说得好" {
		t.Fatalf("posted %+v as %+v (%q)", got, fake.posted, fake.texts)
	}
	call(t, c, "POST", "/api/v1/modes/bili/comments", CommentPostRequest{ID: fakeBV, Text: "回复", ReplyID: "71", ReplyToReplyID: "72"}, &got)
	if fake.posted[1] != [3]int64{7, 71, 72} {
		t.Fatalf("reply to reply posted as %+v", fake.posted[1])
	}

	var env errorEnvelope
	if code := call(t, c, "POST", "/api/v1/modes/bili/comments", CommentPostRequest{ID: fakeBV, Text: "  "}, &env); code != http.StatusBadRequest {
		t.Fatalf("blank text: HTTP %d %+v", code, env)
	}
	if code := call(t, c, "POST", "/api/v1/modes/renren/comments", CommentPostRequest{ID: "x", Text: "hi"}, &env); code != http.StatusNotImplemented || env.Error.Code != "unsupported" {
		t.Fatalf("renren post: HTTP %d %+v", code, env)
	}
}

func TestDouyinPostComment(t *testing.T) {
	api := &fakeDYAPI{}
	m := newTestDYMode(t, api, true)
	got, err := m.PostComment(t.Context(), CommentPostRequest{ID: "v1", Text: "好看", ReplyID: "c1", ReplyToReplyID: "r2"})
	if err != nil {
		t.Fatal(err)
	}
	want := dy.PublishCommentReq{VideoID: "v1", Text: "好看", ReplyID: "c1", ReplyToReplyID: "r2"}
	if got.ID != "c-new" || got.Text != "好看" || len(api.published) != 1 || api.published[0].VideoID != want.VideoID ||
		api.published[0].ReplyID != want.ReplyID || api.published[0].ReplyToReplyID != want.ReplyToReplyID {
		t.Fatalf("got %+v, published %+v", got, api.published)
	}
	if _, err := newTestDYMode(t, api, false).PostComment(t.Context(), CommentPostRequest{ID: "v1", Text: "x"}); asError(err).Action != ActionLogin {
		t.Fatalf("signed out: %v", err)
	}
}

func TestBiliAuthorFeed(t *testing.T) {
	fake := &signedBili{}
	swap(t, &newBiliService, func(bili.Config) tvBiliService { return fake })
	c := startCore(t, Config{})

	var p1 FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/feed?channel="+url.QueryEscape("author:9"), nil, &p1); code != http.StatusOK {
		t.Fatalf("HTTP %d", code)
	}
	h := p1.Hero
	if h == nil || h.ID != "author:9" || h.AuthorID != "9" || h.Title != "UP" || h.Aspect != Aspect1x1 || h.Source != ModeBili {
		t.Fatalf("hero = %+v", h)
	}
	x := h.Extra
	if x["followed"] != true || x["signature"] != "签名" || x["followers"] != float64(1200) || x["likes"] != float64(3400) || x["worksCount"] != float64(21) || x["works"] != float64(21) {
		t.Fatalf("hero extra = %+v", x)
	}
	if len(p1.Items) != 1 || !p1.HasMore || p1.NextCursor != "2" {
		t.Fatalf("page 1 = %+v", p1)
	}
	var p2 FeedPage
	call(t, c, "GET", "/api/v1/modes/bili/feed?channel="+url.QueryEscape("author:9")+"&cursor=2", nil, &p2)
	if p2.Hero != nil || len(p2.Items) != 1 || p2.HasMore {
		t.Fatalf("page 2 = %+v", p2)
	}

	// The space card failing leaves the uploader's videos and name.
	fake.profErr = errors.New("-352")
	var p3 FeedPage
	if code := call(t, c, "GET", "/api/v1/modes/bili/feed?channel="+url.QueryEscape("author:9"), nil, &p3); code != http.StatusOK || p3.Hero == nil || p3.Hero.Title != "UP" || len(p3.Items) != 1 {
		t.Fatalf("profile down: HTTP %d %+v", code, p3)
	}

	var act PlayActions
	if code := call(t, c, "POST", "/api/v1/play/interact", Interaction{Source: ModeBili, AuthorID: "9", Action: "follow", On: true}, &act); code != http.StatusOK || !act.Followed || len(fake.followed) != 1 || fake.followed[0] != 9 {
		t.Fatalf("follow from creator page: HTTP %d %+v %v", code, act, fake.followed)
	}
}

// channelYT is a signed-in YouTube with one channel of two pages.
type channelYT struct {
	yt.Service
	subscribed []string
}

func (f *channelYT) HasSession() bool { return true }
func (f *channelYT) Channel(_ context.Context, id, cont string) (yt.ChannelInfo, error) {
	if cont == "" {
		return yt.ChannelInfo{ID: id, Name: "频道", Handle: "@ch", Avatar: "https://yt3/a.jpg", SubCountText: "1.2万位订阅者",
			Description: "简介", Subscribed: true, Videos: []yt.Video{{ID: "v1", Title: "一"}}, Continuation: "c2"}, nil
	}
	return yt.ChannelInfo{ID: id, Videos: []yt.Video{{ID: "v2", Title: "二"}}}, nil
}
func (f *channelYT) SetSubscribed(_ context.Context, ch string, _ bool) error {
	f.subscribed = append(f.subscribed, ch)
	return nil
}

func TestYouTubeAuthorFeed(t *testing.T) {
	fake := &channelYT{}
	swap(t, &newYTService, func(yt.Config) yt.Service { return fake })
	c := startCore(t, Config{})

	var p1 FeedPage
	call(t, c, "GET", "/api/v1/modes/youtube/feed?channel="+url.QueryEscape("author:UC1"), nil, &p1)
	h := p1.Hero
	if h == nil || h.ID != "author:UC1" || h.AuthorID != "UC1" || h.Title != "频道" || h.Aspect != Aspect1x1 ||
		h.Extra["followed"] != true || h.Extra["followers"] != "1.2万位订阅者" || h.Extra["signature"] != "简介" || h.Extra["handle"] != "@ch" {
		t.Fatalf("hero = %+v", h)
	}
	if len(p1.Items) != 1 || p1.NextCursor != "c2" || !p1.HasMore {
		t.Fatalf("page 1 = %+v", p1)
	}
	var p2 FeedPage
	call(t, c, "GET", "/api/v1/modes/youtube/feed?channel="+url.QueryEscape("author:UC1")+"&cursor=c2", nil, &p2)
	if p2.Hero != nil || len(p2.Items) != 1 || p2.Items[0].ID != "v2" || p2.HasMore {
		t.Fatalf("page 2 = %+v", p2)
	}
	var act PlayActions
	if code := call(t, c, "POST", "/api/v1/play/interact", Interaction{Source: ModeYouTube, AuthorID: "UC1", Action: "follow", On: true}, &act); code != http.StatusOK || len(fake.subscribed) != 1 || fake.subscribed[0] != "UC1" {
		t.Fatalf("subscribe from creator page: HTTP %d %v", code, fake.subscribed)
	}
}

// fakeTTAPI is a TikTok creator with two pages of posts.
type fakeTTAPI struct {
	follows   [][2]string // uid, secUID
	published []dy.PublishCommentReq
}

func (f *fakeTTAPI) Profile(sec string) (dy.User, error) {
	return dy.User{ID: sec, UID: "77", Name: "达人", Handle: "star", Signature: "跳舞", Followers: 5000, Liked: 9000, Works: 2, FollowStatus: 0}, nil
}
func (f *fakeTTAPI) Posts(string) dy.Pager[dy.Video] {
	return slicePager([][]dy.Video{makeDYVideos("t", 1, 2), makeDYVideos("t", 3, 1)}, nil)
}
func (f *fakeTTAPI) SetFollowed(uid, sec string, on bool) (int, error) {
	f.follows = append(f.follows, [2]string{uid, sec})
	return 1, nil
}
func (f *fakeTTAPI) PublishComment(req dy.PublishCommentReq) (dy.Comment, error) {
	f.published = append(f.published, req)
	return dy.Comment{ID: "tc1", Author: "me", Text: req.Text}, nil
}

func newTestTTMode(t *testing.T, api ttAPI) *ttMode {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	c, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	cs, err := tiktok.ParseImportedCookies("sessionid=s1; tt_csrf_token=x")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SaveCookies(cs); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &ttMode{
		e: &env{apiBase: "http://127.0.0.1:43210", token: "tok", settings: openSettings(dir + "/settings.json")}, c: c, testAPI: api,
		pages: newCursorPages[dy.Video](), notes: newCursorPages[dy.Comment](), videos: newVideoCache(),
	}
}

func TestTikTokAuthorFeedFollowAndPost(t *testing.T) {
	api := &fakeTTAPI{}
	m := newTestTTMode(t, api)
	p1, err := m.Feed(t.Context(), FeedQuery{Channel: "author:sec1"})
	if err != nil {
		t.Fatal(err)
	}
	h := p1.Hero
	if h == nil || h.ID != "author:sec1" || h.Title != "达人" || h.Source != ModeTikTok || h.Aspect != Aspect1x1 ||
		h.Extra["signature"] != "跳舞" || h.Extra["followers"] != 5000 || h.Extra["likes"] != int64(9000) || h.Extra["worksCount"] != int64(2) || h.Extra["followed"] != false {
		t.Fatalf("hero = %+v", h)
	}
	if len(p1.Items) != 2 || !p1.HasMore {
		t.Fatalf("page 1 = %+v", p1)
	}
	p2, err := m.Feed(t.Context(), FeedQuery{Channel: "author:sec1", Cursor: p1.NextCursor})
	if err != nil || p2.Hero != nil || len(p2.Items) != 1 {
		t.Fatalf("page 2 = %+v, %v", p2, err)
	}

	if _, err := m.Interact(t.Context(), Interaction{Source: ModeTikTok, AuthorID: "sec1", Action: "follow", On: true}); err != nil {
		t.Fatal(err)
	}
	if len(api.follows) != 1 || api.follows[0] != [2]string{"77", "sec1"} {
		t.Fatalf("follow sent %+v, want the profile's uid", api.follows)
	}

	got, err := m.PostComment(t.Context(), CommentPostRequest{ID: "v9", Text: "nice", ReplyID: "c1"})
	if err != nil || got.ID != "tc1" || len(api.published) != 1 || api.published[0].VideoID != "v9" || api.published[0].ReplyID != "c1" {
		t.Fatalf("post = %+v %v, published %+v", got, err, api.published)
	}
}

// Douyin's creator hero carries the stat names the iOS app reads beside
// the ones Android reads.
func TestDouyinAuthorHeroStats(t *testing.T) {
	api := &fakeDYAPI{
		profiles:  map[string]dy.User{"sec-u1": {ID: "sec-u1", UID: "2001", Name: "猫奴", Followers: 5000, Liked: 800, Works: 12}},
		postPages: map[string][][]dy.Video{"sec-u1": {makeDYVideos("u", 1, 2)}},
	}
	m := newTestDYMode(t, api, true)
	p, err := m.Feed(t.Context(), FeedQuery{Channel: "author:sec-u1"})
	if err != nil {
		t.Fatal(err)
	}
	x := p.Hero.Extra
	if x["likes"] != int64(800) || x["liked"] != int64(800) || x["worksCount"] != int64(12) || x["works"] != int64(12) {
		t.Fatalf("hero extra = %+v", x)
	}
}
