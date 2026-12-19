package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

// fakeSocialInstance is a note-community plugin (as MyXHS) answering the
// optional social hooks, recording what each received.
type fakeSocialInstance struct {
	fakeDongpianInstance
	noEmoji bool

	commentCalls [][4]string
	posted       []plugin.CommentPostInput
}

func (f *fakeSocialInstance) Comments(_ context.Context, workID, cursor, rootID, replyCursor string) (plugin.CommentsPage, error) {
	f.mu.Lock()
	f.commentCalls = append(f.commentCalls, [4]string{workID, cursor, rootID, replyCursor})
	f.mu.Unlock()
	if rootID != "" {
		return plugin.CommentsPage{
			RootID: rootID,
			Replies: []plugin.CommentReplyItem{{
				CommentItem: plugin.CommentItem{ID: "r2", Author: "乙", Avatar: "https://cdn.example/r2.jpg", Text: "同感", Images: []string{"https://cdn.example/r2-pic.jpg"}},
				ReplyTo:     "甲",
			}},
			ReplyCursor:  "rc2",
			ReplyHasMore: true,
		}, nil
	}
	return plugin.CommentsPage{
		Comments: []plugin.CommentItem{{
			ID: "c1", Author: "甲", Avatar: "https://cdn.example/c1.jpg", Text: "好看[微笑R]", TimeText: "3天前",
			Location: "上海", LikeCount: 12, Liked: true, ReplyCount: 5, Pinned: true, IsAuthor: true,
			Images: []string{"https://cdn.example/c1-pic.jpg"},
			Replies: []plugin.CommentReplyItem{{
				CommentItem: plugin.CommentItem{ID: "r1", Author: "乙", Avatar: "https://cdn.example/r1.jpg", Text: "是的", LikeCount: 2},
				ReplyTo:     "甲",
			}},
		}},
		Cursor:  "next1",
		HasMore: true,
	}, nil
}

func (f *fakeSocialInstance) PostComment(_ context.Context, in plugin.CommentPostInput) (plugin.CommentItem, error) {
	f.mu.Lock()
	f.posted = append(f.posted, in)
	f.mu.Unlock()
	return plugin.CommentItem{ID: "new1", Author: "我", Avatar: "https://cdn.example/me.jpg", Text: in.Text}, nil
}

func (f *fakeSocialInstance) Emojis(context.Context) (map[string]string, error) {
	if f.noEmoji {
		return nil, plugin.ErrUnsupported // a script plugin without the emojis hook
	}
	return map[string]string{"[哭惹R]": "https://cdn.example/cry.png", "[微笑R]": "https://cdn.example/smile.png"}, nil
}

// notesManifest is a note-community plugin declaring every social capability.
func notesManifest() plugin.Manifest {
	return plugin.Manifest{
		ID: "notes_test", Name: "MyNotesTest", Label: "测试笔记", Group: plugin.GroupVideoCommunity, Layout: plugin.LayoutWaterfall,
		Capabilities: []string{"home", "catalog", "detail", "comments", "comment_post", "interact"},
		Channels:     []plugin.ChannelSpec{{ID: "explore", Title: "发现", Kind: "grid"}},
	}
}

func registerFakeSocial(t *testing.T, c *Core, m plugin.Manifest, fake *fakeSocialInstance) {
	t.Helper()
	if !m.Builtin {
		t.Cleanup(func() { hub.UnregisterSource(hub.Source(m.ID)) })
	}
	c.Plugins().RegisterCustom(m, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		fake.M, fake.Hist, fake.cfg = m, h, cfg
		return fake, nil
	})
}

// wantProxied fails unless got is raw behind the core's image proxy for mode.
func wantProxied(t *testing.T, what, got, raw string, mode Mode) {
	t.Helper()
	u, err := url.Parse(got)
	if err != nil || u.Path != "/api/v1/image" || u.Query().Get("url") != raw || u.Query().Get("source") != string(mode) {
		t.Fatalf("%s = %q, want %q behind /api/v1/image for %s", what, got, raw, mode)
	}
}

func wantUnsupported(t *testing.T, c *Core, method, path string, body any) {
	t.Helper()
	var resp struct {
		Error Error `json:"error"`
	}
	if st := call(t, c, method, path, body, &resp); st != http.StatusNotImplemented || resp.Error.Code != "unsupported" {
		t.Fatalf("%s %s = %d %+v, want 501 unsupported", method, path, st, resp.Error)
	}
}

func TestPluginCommentsRepliesPostAndEmotes(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	fake := &fakeSocialInstance{}
	registerFakeSocial(t, c, notesManifest(), fake)
	const notes = Mode("notes_test")

	var page CommentPage
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/comments?id=n1&cursor=cur0", nil, &page); st != http.StatusOK {
		t.Fatalf("comments status = %d", st)
	}
	if got := fake.commentCalls[0]; got != [4]string{"n1", "cur0", "", ""} {
		t.Fatalf("plugin comments args = %q", got)
	}
	if page.NextCursor != "next1" || !page.HasMore || !page.CanPost || len(page.Items) != 1 {
		t.Fatalf("comment page = %+v", page)
	}
	cm := page.Items[0]
	if cm.ID != "c1" || cm.Author != "甲" || cm.Text != "好看[微笑R]" || cm.TimeText != "3天前" || cm.Location != "上海" ||
		cm.LikeCount != 12 || !cm.Liked || cm.ReplyCount != 5 || !cm.Pinned || !cm.IsAuthor {
		t.Fatalf("comment = %+v", cm)
	}
	wantProxied(t, "comment avatar", cm.Avatar, "https://cdn.example/c1.jpg", notes)
	if len(cm.Images) != 1 {
		t.Fatalf("comment images = %q", cm.Images)
	}
	wantProxied(t, "comment image", cm.Images[0], "https://cdn.example/c1-pic.jpg", notes)
	if len(cm.Replies) != 1 || cm.Replies[0].ID != "r1" || cm.Replies[0].ReplyTo != "甲" || cm.Replies[0].LikeCount != 2 {
		t.Fatalf("preview replies = %+v", cm.Replies)
	}
	wantProxied(t, "reply avatar", cm.Replies[0].Avatar, "https://cdn.example/r1.jpg", notes)

	var replies CommentPage
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/comments?id=n1&replyId=c1&cursor=rc1", nil, &replies); st != http.StatusOK {
		t.Fatalf("replies status = %d", st)
	}
	if got := fake.commentCalls[1]; got != [4]string{"n1", "", "c1", "rc1"} {
		t.Fatalf("plugin reply args = %q", got)
	}
	if replies.NextCursor != "rc2" || !replies.HasMore || len(replies.Items) != 1 {
		t.Fatalf("reply page = %+v", replies)
	}
	if r := replies.Items[0]; r.ID != "r2" || r.ReplyTo != "甲" || r.Text != "同感" || len(r.Images) != 1 {
		t.Fatalf("reply = %+v", r)
	}
	wantProxied(t, "reply image", replies.Items[0].Images[0], "https://cdn.example/r2-pic.jpg", notes)

	for _, tc := range []struct {
		req        CommentPostRequest
		wantTarget string
	}{
		{CommentPostRequest{ID: "n1", Text: "顶"}, ""},
		{CommentPostRequest{ID: "n1", Text: "回复楼主", ReplyID: "c1"}, "c1"},
		{CommentPostRequest{ID: "n1", Text: "回复乙", ReplyID: "c1", ReplyToReplyID: "r2"}, "r2"},
	} {
		var posted Comment
		if st := call(t, c, "POST", "/api/v1/modes/notes_test/comments", tc.req, &posted); st != http.StatusOK {
			t.Fatalf("post %+v status = %d", tc.req, st)
		}
		got := fake.posted[len(fake.posted)-1]
		if got != (plugin.CommentPostInput{WorkID: "n1", Text: tc.req.Text, TargetCommentID: tc.wantTarget}) {
			t.Fatalf("post %+v reached plugin as %+v", tc.req, got)
		}
		if posted.ID != "new1" || posted.Text != tc.req.Text {
			t.Fatalf("posted comment = %+v", posted)
		}
		wantProxied(t, "posted avatar", posted.Avatar, "https://cdn.example/me.jpg", notes)
	}

	var emotes struct {
		Packages []EmotePackage `json:"packages"`
	}
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/emotes", nil, &emotes); st != http.StatusOK {
		t.Fatalf("emotes status = %d", st)
	}
	if len(emotes.Packages) != 1 || emotes.Packages[0].ID != "notes_test" || emotes.Packages[0].Title != "测试笔记" {
		t.Fatalf("emote packages = %+v", emotes.Packages)
	}
	names := []string{}
	for _, e := range emotes.Packages[0].Emotes {
		names = append(names, e.Text)
	}
	if !slices.Equal(names, []string{"[哭惹R]", "[微笑R]"}) {
		t.Fatalf("emote order = %q", names)
	}
	wantProxied(t, "emote", emotes.Packages[0].Emotes[1].URL, "https://cdn.example/smile.png", notes)
}

func TestPluginSocialEndpointsUnsupportedWithoutCapability(t *testing.T) {
	// dongpian declares none of comments / comment_post / interact: even a
	// runtime that has the hooks is not asked.
	c := startCore(t, Config{EnableRemoteWeb: true})
	dm, ok := c.Plugins().Manifest("dongpian")
	if !ok {
		t.Fatal("builtin dongpian manifest missing")
	}
	fake := &fakeSocialInstance{noEmoji: true}
	registerFakeSocial(t, c, dm, fake)

	wantUnsupported(t, c, "GET", "/api/v1/modes/dongpian/comments?id=av1", nil)
	wantUnsupported(t, c, "GET", "/api/v1/modes/dongpian/comments?id=av1&replyId=c1", nil)
	wantUnsupported(t, c, "POST", "/api/v1/modes/dongpian/comments", CommentPostRequest{ID: "av1", Text: "hi"})
	wantUnsupported(t, c, "GET", "/api/v1/modes/dongpian/emotes", nil)
	wantUnsupported(t, c, "POST", "/api/v1/play/interact", Interaction{Source: "dongpian", ID: "av1", Action: "like", On: true})
	if len(fake.commentCalls) != 0 || len(fake.posted) != 0 {
		t.Fatalf("plugin hooks called without capability: comments=%v posted=%v", fake.commentCalls, fake.posted)
	}
}

type fakeInteraction struct {
	workID, action string
	on             bool
}

// socialNotes answers a photo note n1 and a video note v1, an author's list,
// their profile and interactions, as MyXHS does.
type socialNotes struct {
	fakeSocialInstance
	social        plugin.NoteSocial
	profileErr    error
	interactions  []fakeInteraction
	browseQueries []plugin.BrowseQuery
	profileCalls  []string
}

func (f *socialNotes) Detail(_ context.Context, id string) (plugin.WorkDetail, error) {
	f.mu.Lock()
	s := f.social
	f.mu.Unlock()
	det := plugin.WorkDetail{
		Card:        plugin.CatalogCard{ID: id, Title: "春日穿搭", ContentKind: "video", Genres: []string{"穿搭"}, Actors: []string{"小红"}, PosterURL: "https://cdn.example/cover.jpg"},
		Description: "第一行\n\n第二行",
		Social:      &s,
	}
	if id == "n1" {
		det.Card.ContentKind = plugin.ContentKindGallery
		det.Images = []plugin.GalleryImage{{URL: "https://cdn.example/a.jpg", Width: 1080, Height: 1440}, {URL: "https://cdn.example/b.jpg"}}
	}
	return det, nil
}

func (f *socialNotes) AllEpisodes(_ context.Context, id string) ([]plugin.EpisodeItem, error) {
	if id == "v1" {
		return []plugin.EpisodeItem{{ID: "v1", Number: 1, Title: "视频", Token: "tok_v1"}}, nil
	}
	return nil, nil
}

func (f *socialNotes) ResolvePlayable(context.Context, string, string) (plugin.ResolvedStream, error) {
	return plugin.ResolvedStream{StreamURL: f.cdnBase + "/ok/v1.mp4", URLKind: "mp4"}, nil
}

func (f *socialNotes) BrowseCatalog(_ context.Context, q plugin.BrowseQuery) (plugin.BrowsePage, error) {
	f.mu.Lock()
	f.browseQueries = append(f.browseQueries, q)
	f.mu.Unlock()
	return plugin.BrowsePage{
		Cards: []plugin.CatalogCard{{
			ID: "n1", Title: "春日穿搭", ContentKind: plugin.ContentKindGallery, Actors: []string{"小红"},
			PosterURL: "https://cdn.example/cover.jpg", AvatarURL: "https://cdn.example/u1-card.jpg", AuthorID: "u1", AuthorToken: "tk_u1",
			PosterAspect: 0.75, HeatValue: 1234,
		}},
		Page: q.Page, HasMore: q.Page == 1,
	}, nil
}

func (f *socialNotes) UserProfile(_ context.Context, uid string) (plugin.UserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.profileCalls = append(f.profileCalls, uid)
	if f.profileErr != nil {
		return plugin.UserProfile{}, f.profileErr
	}
	return plugin.UserProfile{ID: uid, Name: "小红", Avatar: "https://cdn.example/u1.jpg", Desc: "爱穿搭", Fans: 1200, Liked: 3400, Following: true, Location: "上海"}, nil
}

func (f *socialNotes) Interact(_ context.Context, workID, action string, on bool) error {
	f.mu.Lock()
	f.interactions = append(f.interactions, fakeInteraction{workID, action, on})
	f.mu.Unlock()
	return nil
}

func (f *socialNotes) setSocial(s plugin.NoteSocial) {
	f.mu.Lock()
	f.social = s
	f.mu.Unlock()
}

func registerSocialNotes(t *testing.T, c *Core, fake *socialNotes) {
	t.Helper()
	m := notesManifest()
	t.Cleanup(func() { hub.UnregisterSource(hub.Source(m.ID)) })
	c.Plugins().RegisterCustom(m, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		fake.M, fake.Hist, fake.cfg = m, h, cfg
		return fake, nil
	})
}

func TestPluginInteractLikesCollectsAndFollows(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	fake := &socialNotes{}
	registerSocialNotes(t, c, fake)

	interact := func(in Interaction) PlayActions {
		t.Helper()
		in.Source = "notes_test"
		var out PlayActions
		if st := call(t, c, "POST", "/api/v1/play/interact", in, &out); st != http.StatusOK {
			t.Fatalf("interact %+v status = %d", in, st)
		}
		return out
	}
	lastSent := func() fakeInteraction {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.interactions[len(fake.interactions)-1]
	}

	// The site has not caught up with the like yet: the answer still shows it, counted once.
	fake.setSocial(plugin.NoteSocial{AuthorID: "u1", Likes: 10, Collects: 3, Comments: 7, Shares: 2})
	got := interact(Interaction{ID: "n1", Action: "like", On: true})
	if sent := lastSent(); sent != (fakeInteraction{"n1", "like", true}) {
		t.Fatalf("like reached plugin as %+v", sent)
	}
	if want := (PlayActions{CanLike: true, Liked: true, LikeCount: 11, CanCollect: true, FavoriteCount: 3, CanFollow: true, CommentCount: 7, ShareCount: 2}); got != want {
		t.Fatalf("like actions = %+v, want %+v", got, want)
	}

	// A fresh detail that already shows the change is not counted twice.
	fake.setSocial(plugin.NoteSocial{AuthorID: "u1", Likes: 10, Collects: 2, Collected: false})
	if got := interact(Interaction{ID: "n1", Action: "collect", On: false}); got.Collected || got.FavoriteCount != 2 {
		t.Fatalf("uncollect actions = %+v", got)
	}

	for _, tc := range []struct {
		in       Interaction
		wantWork string
	}{
		{Interaction{ID: "user:u1", AuthorID: "u1", Action: "follow", On: true}, "user:u1:"},
		{Interaction{ID: "author:u9", Action: "follow", On: true}, "user:u9:"},
		{Interaction{AuthorID: "u7", Action: "follow", On: false}, "user:u7:"},
		{Interaction{ID: "n1", AuthorID: "u1", Action: "follow", On: true}, "n1"},
	} {
		got := interact(tc.in)
		if sent := lastSent(); sent != (fakeInteraction{tc.wantWork, "follow", tc.in.On}) {
			t.Fatalf("follow %+v reached plugin as %+v", tc.in, sent)
		}
		if !got.CanFollow || got.Followed != tc.in.On {
			t.Fatalf("follow %+v actions = %+v", tc.in, got)
		}
	}

	n := len(fake.interactions)
	wantUnsupported(t, c, "POST", "/api/v1/play/interact", Interaction{Source: "notes_test", ID: "n1", Action: "coin", On: true})
	if len(fake.interactions) != n {
		t.Fatal("unsupported action reached the plugin")
	}
}

func TestPluginNoteDetailAndPlayCarrySocialState(t *testing.T) {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "v.mp4", time.Time{}, strings.NewReader("FAKE-VIDEO"))
	}))
	defer cdn.Close()
	c := startCore(t, Config{EnableRemoteWeb: true})
	fake := &socialNotes{}
	fake.cdnBase = cdn.URL
	fake.setSocial(plugin.NoteSocial{
		AuthorID: "u1", AuthorName: "小红", AuthorAvatar: "https://cdn.example/u1.jpg", Tags: []string{"穿搭", "春天"},
		Likes: 10, Liked: true, Collects: 3, Collected: true, Comments: 7, Shares: 2, Following: true,
		TimeText: "2026-12-01", Location: "上海", AuthorToken: "tk_u1",
	})
	registerSocialNotes(t, c, fake)
	const notes = Mode("notes_test")

	var d Detail
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/detail?id=n1", nil, &d); st != http.StatusOK {
		t.Fatalf("detail status = %d", st)
	}
	x := d.Card.Extra
	if x["likeCount"] != float64(10) || x["collectCount"] != float64(3) || x["commentCount"] != float64(7) || x["liked"] != true ||
		x["pubTime"] != "2026-12-01" || x["location"] != "上海" || x["authorToken"] != "tk_u1" {
		t.Fatalf("detail card extra = %+v", x)
	}
	avatar, _ := x["authorAvatar"].(string)
	wantProxied(t, "detail author avatar", avatar, "https://cdn.example/u1.jpg", notes)
	if d.Card.Author != "小红" || d.Card.AuthorID != "u1" || !slices.Equal(d.Tags, []string{"穿搭", "春天"}) {
		t.Fatalf("detail card=%+v tags=%q", d.Card, d.Tags)
	}
	if !d.CanCollect || !d.Collected || !d.CanFollow || !d.Followed {
		t.Fatalf("detail social = collect %v/%v follow %v/%v", d.CanCollect, d.Collected, d.CanFollow, d.Followed)
	}
	body := d.PostBody
	if body == nil || body.Title != "春日穿搭" || len(body.Images) != 2 {
		t.Fatalf("postBody = %+v", body)
	}
	wantProxied(t, "post image 0", body.Images[0], "https://cdn.example/a.jpg", notes)
	wantProxied(t, "post image 1", body.Images[1], "https://cdn.example/b.jpg", notes)
	var kinds []string
	for _, b := range body.Blocks {
		kinds = append(kinds, b.Kind)
	}
	if !slices.Equal(kinds, []string{"image", "image", "paragraph", "paragraph"}) ||
		body.Blocks[0].ImageIndex != 0 || body.Blocks[0].Ratio != 0.75 || body.Blocks[1].ImageIndex != 1 ||
		body.Blocks[2].Runs[0].Text != "第一行" || body.Blocks[3].Runs[0].Text != "第二行" {
		t.Fatalf("postBody blocks = %+v", body.Blocks)
	}

	var video Detail
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/detail?id=v1", nil, &video); st != http.StatusOK || video.PostBody != nil {
		t.Fatalf("video note detail status=%d postBody=%+v", st, video.PostBody)
	}

	var sess PlaySession
	if st := call(t, c, "POST", "/api/v1/play", PlayRequest{Source: notes, ID: "v1"}, &sess); st != http.StatusOK {
		t.Fatalf("play status = %d", st)
	}
	if sess.Author != "小红" || sess.AuthorID != "u1" {
		t.Fatalf("session author = %q / %q", sess.Author, sess.AuthorID)
	}
	wantProxied(t, "session avatar", sess.AuthorAvatar, "https://cdn.example/u1.jpg", notes)
	if want := (PlayActions{CanLike: true, Liked: true, LikeCount: 10, CanCollect: true, Collected: true, FavoriteCount: 3, CanFollow: true, Followed: true, ShareCount: 2, CommentCount: 7}); sess.Actions != want {
		t.Fatalf("session actions = %+v, want %+v", sess.Actions, want)
	}
}

func TestPluginAuthorFeed(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	fake := &socialNotes{}
	registerSocialNotes(t, c, fake)
	const notes = Mode("notes_test")
	feed := func(query string) FeedPage {
		t.Helper()
		var page FeedPage
		if st := call(t, c, "GET", "/api/v1/modes/notes_test/feed?"+query, nil, &page); st != http.StatusOK {
			t.Fatalf("feed %s status = %d", query, st)
		}
		return page
	}
	lastList := func() plugin.BrowseQuery {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.browseQueries[len(fake.browseQueries)-1]
	}

	page := feed("channel=author:u1&filter=" + url.QueryEscape("token=tk"))
	if q := lastList(); q.Page != 1 || q.Filters["list"] != "user:u1:tk" {
		t.Fatalf("author list query = %+v", q)
	}
	if !slices.Equal(fake.profileCalls, []string{"u1"}) {
		t.Fatalf("profile calls = %q", fake.profileCalls)
	}
	h := page.Hero
	if h == nil || h.ID != "author:u1" || h.AuthorID != "u1" || h.Title != "小红" || h.Subtitle != "爱穿搭" {
		t.Fatalf("hero = %+v", h)
	}
	wantProxied(t, "hero avatar", h.Cover, "https://cdn.example/u1.jpg", notes)
	if h.Extra["followed"] != true || h.Extra["canFollow"] != true || h.Extra["followers"] != float64(1200) || h.Extra["liked"] != float64(3400) {
		t.Fatalf("hero extra = %+v", h.Extra)
	}
	if page.NextCursor != "2" || !page.HasMore || len(page.Items) != 1 {
		t.Fatalf("author page = %+v", page)
	}
	it := page.Items[0]
	if it.AuthorID != "u1" || it.Extra["authorToken"] != "tk_u1" {
		t.Fatalf("author work card = %+v", it)
	}
	// A waterfall lays the note out at its cover's shape and shows its likes.
	if it.Extra["posterAspect"] != 0.75 || it.Extra["likeCount"] != float64(1234) {
		t.Fatalf("waterfall card extra = %+v", it.Extra)
	}
	wantProxied(t, "card author avatar", it.Extra["authorAvatar"].(string), "https://cdn.example/u1-card.jpg", notes)

	if feed("channel=author:u1:tk2"); lastList().Filters["list"] != "user:u1:tk2" {
		t.Fatalf("token in channel: list = %q", lastList().Filters["list"])
	}

	if more := feed("channel=author:u1&cursor=2"); more.Hero != nil || lastList().Page != 2 || len(fake.profileCalls) != 2 {
		t.Fatalf("page 2 hero=%+v query=%+v profileCalls=%q", more.Hero, lastList(), fake.profileCalls)
	}

	fake.mu.Lock()
	fake.profileErr = errors.New("profile down")
	fake.mu.Unlock()
	fallback := feed("channel=author:u1")
	if fallback.Hero == nil || fallback.Hero.Title != "小红" || len(fallback.Items) != 1 {
		t.Fatalf("profile failure page = %+v", fallback)
	}
	wantProxied(t, "fallback hero avatar", fallback.Hero.Cover, "https://cdn.example/u1-card.jpg", notes)

	if st := call(t, c, "GET", "/api/v1/modes/notes_test/feed?channel=author:", nil, nil); st != http.StatusBadRequest {
		t.Fatalf("empty author id status = %d, want 400", st)
	}
}

// A reading plugin of the 阅读听书 group shows book covers; a listening one
// keeps square station cards.
func TestPluginReadListenCardShape(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	wm, ok := c.Plugins().Manifest("weread")
	if !ok {
		t.Fatal("builtin weread manifest missing")
	}
	listen := plugin.Manifest{ID: "listen_test", Label: "测试听书", Group: plugin.GroupReadListen, Capabilities: []string{"home"}}
	t.Cleanup(func() { hub.UnregisterSource("listen_test") })
	for _, tc := range []struct {
		m    plugin.Manifest
		want string
	}{{wm, Aspect2x3}, {listen, Aspect1x1}} {
		fake := &fakeDongpianInstance{}
		c.Plugins().RegisterCustom(tc.m, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
			fake.M = m
			return fake, nil
		})
		var page FeedPage
		if st := call(t, c, "GET", "/api/v1/modes/"+tc.m.ID+"/feed", nil, &page); st != http.StatusOK || len(page.Shelves) == 0 {
			t.Fatalf("%s feed status=%d shelves=%d", tc.m.ID, st, len(page.Shelves))
		}
		if got := page.Shelves[0].Aspect; got != tc.want || page.Shelves[0].Items[0].Aspect != tc.want {
			t.Fatalf("%s shelf aspect = %q, card %q, want %q", tc.m.ID, got, page.Shelves[0].Items[0].Aspect, tc.want)
		}
	}
}

type tvChannels struct{ fakeDongpianInstance }

func (*tvChannels) HomeFeed(context.Context, string) (plugin.HomeFeed, error) {
	return plugin.HomeFeed{Sections: []plugin.FeedSection{{ID: "live", Title: "央视", Cards: []plugin.CatalogCard{
		{ID: "cctv1", Title: "CCTV-1", ContentKind: "tv_live", PosterURL: "https://cdn.example/cctv1.png"},
	}}}}, nil
}

// Phones lay cards out at the shape the core names: a TV channel's logo frame is
// wide, and a note community's covers are portrait.
func TestPluginCardShapeForTVChannelsAndNotes(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	tv := plugin.Manifest{ID: "tv_test", Label: "测试电视", Group: plugin.GroupLiveHub, Capabilities: []string{"home"}}
	t.Cleanup(func() { hub.UnregisterSource("tv_test") })
	c.Plugins().RegisterCustom(tv, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		f := &tvChannels{}
		f.M = m
		return f, nil
	})
	var page FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/tv_test/feed", nil, &page); st != http.StatusOK || len(page.Shelves) == 0 {
		t.Fatalf("tv feed status=%d shelves=%d", st, len(page.Shelves))
	}
	if got := page.Shelves[0].Items[0]; got.Aspect != Aspect16x9 || !got.IsLive {
		t.Fatalf("tv channel card aspect=%q live=%v, want 16:9 live", got.Aspect, got.IsLive)
	}

	registerSocialNotes(t, c, &socialNotes{})
	var notes FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/notes_test/feed?channel=explore", nil, &notes); st != http.StatusOK || len(notes.Items) == 0 {
		t.Fatalf("notes feed status=%d items=%d", st, len(notes.Items))
	}
	if got := notes.Items[0].Aspect; got != Aspect3x4 {
		t.Fatalf("note card aspect = %q, want 3:4", got)
	}
}

// A waterfall plugin's layout reaches clients on both the mode list and the
// plugin list, so phones and the Web can lay its notes out as the desktop does.
func TestPluginLayoutOnModeAndPluginLists(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	registerSocialNotes(t, c, &socialNotes{})

	var modesResp struct {
		Modes []ModeInfo `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &modesResp); st != http.StatusOK {
		t.Fatalf("modes status = %d", st)
	}
	layouts := map[Mode]string{}
	for _, m := range modesResp.Modes {
		layouts[m.ID] = m.Layout
	}
	if got, ok := layouts["notes_test"]; !ok || got != plugin.LayoutWaterfall {
		t.Fatalf("notes_test mode layout = %q (listed %v), want waterfall", got, ok)
	}
	if layouts[ModeDongpian] != "" {
		t.Fatalf("dongpian layout = %q, want none", layouts[ModeDongpian])
	}

	var pluginsResp struct {
		Plugins []PluginInfo `json:"plugins"`
	}
	if st := call(t, c, "GET", "/api/v1/plugins", nil, &pluginsResp); st != http.StatusOK {
		t.Fatalf("plugins status = %d", st)
	}
	i := slices.IndexFunc(pluginsResp.Plugins, func(p PluginInfo) bool { return p.ID == "notes_test" })
	if i < 0 || pluginsResp.Plugins[i].Layout != plugin.LayoutWaterfall {
		t.Fatalf("plugins = %+v, want notes_test with waterfall layout", pluginsResp.Plugins)
	}
}

// Apps route a station to the audio player by the "audio" capability, so a
// listen-group plugin that predates it must still be listed with it.
func TestModesListLegacyListenPluginAsAudio(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	registerSocialNotes(t, c, &socialNotes{})
	legacy := plugin.Manifest{
		ID: "fm_legacy", Label: "老电台", Group: plugin.GroupReadListen,
		Capabilities: []string{"home", "catalog", "detail"},
		Channels:     []plugin.ChannelSpec{{ID: "home", Title: "推荐", Kind: "shelves"}},
	}
	registerFakeSocial(t, c, legacy, &fakeSocialInstance{})

	var resp struct {
		Modes []ModeInfo `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &resp); st != http.StatusOK {
		t.Fatalf("modes status = %d", st)
	}
	caps := map[Mode][]string{}
	for _, m := range resp.Modes {
		caps[m.ID] = m.Capabilities
	}
	if !slices.Contains(caps["fm_legacy"], plugin.CapAudio) {
		t.Fatalf("fm_legacy capabilities = %v, want audio", caps["fm_legacy"])
	}
	if slices.Contains(caps["notes_test"], plugin.CapAudio) {
		t.Fatalf("notes_test capabilities = %v, want no audio", caps["notes_test"])
	}
}
