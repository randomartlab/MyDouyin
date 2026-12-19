package plugin

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// openXHSAt compiles the xhs bundle against a fake edith/so server.
func openXHSAt(t *testing.T, h http.Handler) *scriptInstance {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	sub, err := fs.Sub(builtinFS, "builtin/xhs")
	if err != nil {
		t.Fatal(err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatal(err)
	}
	m.Network.BaseURL = srv.URL
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: srv.URL}, nil, cp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

// The 频道 tab sends its category as filters.category and pages by number;
// each page must request that category and continue from the previous
// page's cursor_score instead of refreshing the recommend feed. Feed cards
// carry display_title, not title.
func TestXHSExploreChannelFollowsCategoryAndCursor(t *testing.T) {
	type req struct{ Category, Cursor string }
	var (
		mu   sync.Mutex
		seen []req
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/sns/web/v1/homefeed" {
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
			return
		}
		var body struct {
			Category string `json:"category"`
			Cursor   string `json:"cursor_score"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		seen = append(seen, req{body.Category, body.Cursor})
		n := len(seen)
		mu.Unlock()
		next := "c" + string(rune('0'+n))
		_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor_score":"` + next + `","has_more":true,"items":[
			{"id":"66f000000000000000000001","xsec_token":"T=","note_card":{"type":"normal","display_title":"露营清单","user":{"nickname":"n"}}}]}}`))
	}))
	ctx := context.Background()
	for page := 1; page <= 2; page++ {
		pg, err := inst.BrowseCatalog(ctx, BrowseQuery{Kind: "explore", Page: page, Filters: map[string]string{"category": "food"}})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(pg.Cards) != 1 || !pg.HasMore || pg.Cards[0].Title != "露营清单" {
			t.Fatalf("page %d = %+v", page, pg)
		}
	}
	want := []req{{"homefeed.food_v3", ""}, {"homefeed.food_v3", "c1"}}
	if len(seen) != len(want) || seen[0] != want[0] || seen[1] != want[1] {
		t.Fatalf("homefeed requests = %+v, want %+v", seen, want)
	}
}

// qrPoll can land on a different pool worker than qrStart (any concurrent
// hook call takes the idle one); the session must still be found.
func TestXHSQRPollOnAnotherWorker(t *testing.T) {
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v1/login/qrcode/create":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"qr_id":"q1","code":"k1","url":"https://xhslink.com/q1"}}`))
		case "/api/qrcode/userinfo":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"codeStatus":1}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		}
	}))
	ctx := context.Background()
	start, err := inst.QRSessionStart(ctx)
	if err != nil {
		t.Fatalf("QRSessionStart: %v", err)
	}
	busy, err := inst.acquireWorker() // the worker qrStart ran on
	if err != nil {
		t.Fatal(err)
	}
	defer inst.releaseWorker(busy, false)
	poll, err := inst.QRSessionPoll(ctx, start.SessionID)
	if err != nil {
		t.Fatalf("QRSessionPoll: %v", err)
	}
	if poll.Status != "scanned" {
		t.Fatalf("poll on a second worker = %+v, want scanned", poll)
	}
}

// MyXHS mirrors the web's sidebar: 发现 (its channel row as a filter) and 视频,
// then 我 once signed in, whose 笔记/收藏/点赞 page through the profile
// APIs by cursor. Cards keep their cover's shape and the author's avatar.
func TestXHSChannelsAndMyNotes(t *testing.T) {
	var (
		mu   sync.Mutex
		gets []string
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v2/user/me":
			if strings.Contains(r.Header.Get("Cookie"), "web_session=visitor") {
				_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"guest":true,"user_id":"g1"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"user_id":"u42","nickname":"me"}}`))
		case "/api/sns/web/v2/note/collect/page":
			mu.Lock()
			gets = append(gets, r.URL.Query().Get("user_id")+"@"+r.URL.Query().Get("cursor"))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor":"k2","has_more":true,"notes":[
				{"note_id":"66f000000000000000000009","xsec_token":"T=","type":"video","display_title":"收藏的视频",
				 "cover":{"url_default":"https://sns-webpic-qc.xhscdn.com/c.jpg","width":1080,"height":1440},
				 "user":{"nickname":"作者","avatar":"https://sns-avatar-qc.xhscdn.com/a.jpg"},"interact_info":{"liked_count":"1.2万"}}]}}`))
		case "/api/sns/web/v1/homefeed":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"items":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		}
	}))
	ctx := context.Background()
	ids := func() []string {
		specs, err := inst.Channels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range specs {
			out = append(out, s.ID+"/"+s.Title)
		}
		return out
	}
	if got := ids(); len(got) != 2 || got[0] != "explore/发现" || got[1] != "video/视频" {
		t.Fatalf("signed-out channels = %q", got)
	}
	// A visitor's web_session (the site hands one to every guest) is not a sign-in.
	if err := inst.ImportCookie("a1=abc; web_session=visitor"); err != nil {
		t.Fatal(err)
	}
	if a, err := inst.AuthStatus(ctx); err != nil || a.SignedIn || !a.IsGuest {
		t.Fatalf("guest auth = %+v, %v", a, err)
	}
	if got := ids(); len(got) != 2 {
		t.Fatalf("guest channels = %q", got)
	}
	if err := inst.ImportCookie("a1=abc; web_session=s1"); err != nil {
		t.Fatal(err)
	}
	if got := ids(); len(got) != 3 || got[2] != "me/我" {
		t.Fatalf("signed-in channels = %q", got)
	}
	for page := 1; page <= 2; page++ {
		pg, err := inst.BrowseCatalog(ctx, BrowseQuery{Kind: "me", Page: page, Filters: map[string]string{"tab": "collect"}})
		if err != nil {
			t.Fatalf("我/收藏 page %d: %v", page, err)
		}
		c := pg.Cards[0]
		if c.Title != "收藏的视频" || c.PosterAspect != 0.75 || c.AvatarURL != "https://sns-avatar-qc.xhscdn.com/a.jpg" || c.HeatValue != 12000 || !pg.HasMore {
			t.Fatalf("page %d card = %+v", page, pg)
		}
	}
	if len(gets) != 2 || gets[0] != "u42@" || gets[1] != "u42@k2" {
		t.Fatalf("collect requests = %q, want u42 from the start, then cursor k2", gets)
	}
}

// 视频 reads the web's video channel; when that comes back empty, as it has
// for a guest, it takes the video notes of 推荐 and pages on through 推荐.
func TestXHSVideoChannelFallsBackToRecommendVideos(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []string
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/sns/web/v1/homefeed" {
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
			return
		}
		var body struct {
			Category string `json:"category"`
			Cursor   string `json:"cursor_score"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		seen = append(seen, body.Category+"@"+body.Cursor)
		mu.Unlock()
		if body.Category == "homefeed.video_v3" {
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"items":[],"has_more":false}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor_score":"r` + body.Cursor + `1","has_more":true,"items":[
			{"id":"66f000000000000000000001","xsec_token":"T=","note_card":{"type":"normal","display_title":"图文"}},
			{"id":"66f000000000000000000002","xsec_token":"T=","note_card":{"type":"video","display_title":"视频` + body.Cursor + `"}}]}}`))
	}))
	ctx := context.Background()
	for page, want := range []string{"视频", "视频r1"} {
		pg, err := inst.BrowseCatalog(ctx, BrowseQuery{Kind: "video", Page: page + 1})
		if err != nil || len(pg.Cards) != 1 || pg.Cards[0].Title != want || !pg.HasMore {
			t.Fatalf("视频 page %d = %+v, %v", page+1, pg, err)
		}
	}
	if got := strings.Join(seen, " "); got != "homefeed.video_v3@ homefeed_recommend@ homefeed_recommend@r1" {
		t.Fatalf("requests = %s", got)
	}
}

// A note's detail carries what the site's note page shows beside it: the
// author, date and place, topics, counts and the viewer's own like, collect
// and follow. Signed in, interact likes, collects and follows through the
// web's endpoints, and undoes each.
func TestXHSNoteSocialAndInteract(t *testing.T) {
	var (
		mu         sync.Mutex
		posts      []string
		emojiCalls int
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v2/user/me":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"user_id":"u42","nickname":"me"}}`))
		case "/api/sns/web/v1/feed":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"items":[{"id":"66f000000000000000000001","note_card":{
				"type":"normal","title":"不敢细想","desc":"正文 #旅行[话题]#","time":1797400000000,"ip_location":"黑龙江",
				"user":{"user_id":"a1","nickname":"作者","avatar":"https://sns-avatar-qc.xhscdn.com/a.jpg"},
				"tag_list":[{"name":"旅行"}],
				"interact_info":{"liked":true,"liked_count":"4801","collected_count":"332","comment_count":"328","relation":"follows"},
				"image_list":[{"url_default":"http://sns-webpic-qc.xhscdn.com/202612171556/b7fe/oss-sg/notes_pre_post/1040g3mo328m!nd_dft_wlteh_webp_3","width":1080,"height":1440}]}}]}}`))
		case "/api/im/redmoji/detail":
			mu.Lock()
			emojiCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"version":5,"emoji":{"tabs":[{"collection":[
				{"name":"小红薯表情","emoji":[{"image_name":"[微笑R]","image":"https://picasso-static.xiaohongshu.com/fe-platform/smile.png"}]},
				{"name":"Emoji 表情","emoji":[{"image_name":"[天幕R]","image":"https://fe-video-qc.xhscdn.com/fe-platform/tent.png"}]}]}]}}}`))
		case "/api/sns/web/v2/comment/page":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"comments":[{"id":"c1","content":"好看","user_info":{"nickname":"路人"},"sub_comment_count":"5",
				"sub_comments":[{"id":"r1","content":"同意","user_info":{"nickname":"甲"},"target_comment":{"user_info":{"nickname":"路人"}}}],
				"sub_comment_cursor":"r1","sub_comment_has_more":true}]}}`))
		default:
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(r.URL.Path, "/note/") && !strings.Contains(r.URL.Path, "/user/") {
				_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
				return // session bootstrap
			}
			mu.Lock()
			posts = append(posts, r.URL.Path+" "+string(b))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		}
	}))
	ctx := context.Background()
	id := "66f000000000000000000001"
	d, err := inst.Detail(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s := d.Social
	if s == nil || s.AuthorID != "a1" || s.AuthorName != "作者" || s.Location != "黑龙江" || s.TimeText == "" ||
		s.Likes != 4801 || s.Collects != 332 || s.Comments != 328 || !s.Liked || s.Collected || !s.Following ||
		len(s.Tags) != 1 || s.Tags[0] != "旅行" {
		t.Fatalf("social = %+v", s)
	}
	// A picture stored abroad keeps its region in the rebuilt link, or ci
	// answers 404; and it comes at most 2560 on its long edge, as an
	// original can be past what the desktop decodes (16M pixels).
	if len(d.Images) != 1 || d.Images[0].URL != "https://ci.xiaohongshu.com/oss-sg/notes_pre_post/1040g3mo328m?imageView2/2/w/2560/h/2560/format/jpeg" {
		t.Fatalf("images = %+v", d.Images)
	}
	// The emoji names map to their pictures, fetched once and then kept.
	for range 2 {
		em, err := inst.Emojis(ctx)
		if err != nil || len(em) != 2 || em["[微笑R]"] != "https://picasso-static.xiaohongshu.com/fe-platform/smile.png" || em["[天幕R]"] == "" {
			t.Fatalf("emojis = %v, %v", em, err)
		}
	}
	if emojiCalls != 1 {
		t.Fatalf("redmoji fetched %d times, want 1", emojiCalls)
	}
	// A comment comes with the replies the site lists under it.
	cp, err := inst.Comments(ctx, id, "", "", "")
	if err != nil || len(cp.Comments) != 1 {
		t.Fatalf("comments = %+v, %v", cp, err)
	}
	if c := cp.Comments[0]; len(c.Replies) != 1 || c.Replies[0].Text != "同意" || c.Replies[0].ReplyTo != "路人" || c.ReplyCursor != "r1" || !c.ReplyHasMore || c.ReplyCount != 5 {
		t.Fatalf("comment = %+v", c)
	}
	if err := inst.Interact(ctx, id, InteractLike, true); err == nil {
		t.Fatal("a guest's like went through")
	}
	if err := inst.ImportCookie("a1=abc; web_session=s1"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		action string
		on     bool
	}{{InteractLike, true}, {InteractLike, false}, {InteractCollect, true}, {InteractCollect, false}, {InteractFollow, true}, {InteractFollow, false}} {
		if err := inst.Interact(ctx, id, step.action, step.on); err != nil {
			t.Fatalf("%s %v: %v", step.action, step.on, err)
		}
	}
	want := []string{
		`/api/sns/web/v1/note/like {"note_oid":"` + id + `"}`,
		`/api/sns/web/v1/note/dislike {"note_oid":"` + id + `"}`,
		`/api/sns/web/v1/note/collect {"note_id":"` + id + `"}`,
		`/api/sns/web/v1/note/uncollect {"note_ids":"` + id + `"}`,
		`/api/sns/web/v1/user/follow {"target_user_id":"a1"}`,
		`/api/sns/web/v1/user/unfollow {"target_user_id":"a1"}`,
	}
	if strings.Join(posts, "\n") != strings.Join(want, "\n") {
		t.Fatalf("posts:\n%s\nwant:\n%s", strings.Join(posts, "\n"), strings.Join(want, "\n"))
	}
}

// People on the site open to their page: a note's author and @mentions, a
// comment's author and @mentions carry their id and token; a page's head
// is user/otherinfo, its notes user_posted with that token, paged by cursor;
// 关注 there follows that user.
func TestXHSPeoplePages(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/sns/web/v2/user/me":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"user_id":"u42","nickname":"me"}}`))
		case "/api/sns/web/v1/feed":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"items":[{"id":"66f000000000000000000001","note_card":{
				"type":"normal","title":"抽奖","desc":"@小威 送礼物","user":{"user_id":"a1","nickname":"作者","xsec_token":"TA="},
				"at_user_list":[{"user_id":"w1","nickname":"小威","xsec_token":"TW="}],"interact_info":{}}}]}}`))
		case "/api/sns/web/v2/comment/page":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"comments":[{"id":"c1","content":"@点点 蹲后续",
				"user_info":{"user_id":"c9","nickname":"路人","xsec_token":"TC="},"at_users":[{"user_id":"d1","nickname":"点点","xsec_token":"TD="}]}]}}`))
		case "/api/sns/web/v1/user/otherinfo":
			mu.Lock()
			calls = append(calls, "otherinfo "+q.Get("target_user_id"))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"basic_info":{"nickname":"作者","imageb":"https://sns-avatar-qc.xhscdn.com/b.jpg","red_id":"1410646272","ip_location":"广东","desc":"简介"},
				"interactions":[{"type":"follows","count":"1590"},{"type":"fans","count":"166"},{"type":"interaction","count":"1396"}],"extra_info":{"fstatus":"both"}}}`))
		case "/api/sns/web/v1/user_posted":
			mu.Lock()
			calls = append(calls, "posted "+q.Get("user_id")+" "+q.Get("xsec_token")+" "+q.Get("xsec_source")+" @"+q.Get("cursor"))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor":"k2","has_more":true,"notes":[{"note_id":"66f000000000000000000009","type":"normal","display_title":"作者的笔记","user":{"user_id":"a1","nickname":"作者"}}]}}`))
		case "/api/sns/web/v1/user/follow":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			calls = append(calls, "follow "+string(b))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		}
	}))
	ctx := context.Background()
	id := "66f000000000000000000001"
	d, err := inst.Detail(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if s := d.Social; s == nil || s.AuthorID != "a1" || s.AuthorToken != "TA=" || len(s.AtUsers) != 1 || s.AtUsers[0] != (NoteUser{ID: "w1", Name: "小威", Token: "TW="}) {
		t.Fatalf("social = %+v", d.Social)
	}
	cp, err := inst.Comments(ctx, id, "", "", "")
	if err != nil || len(cp.Comments) != 1 {
		t.Fatalf("comments = %+v, %v", cp, err)
	}
	if c := cp.Comments[0]; c.AuthorID != "c9" || c.AuthorToken != "TC=" || len(c.AtUsers) != 1 || c.AtUsers[0].Name != "点点" || c.AtUsers[0].Token != "TD=" {
		t.Fatalf("comment = %+v", c)
	}
	var pr Profiler = inst
	prof, err := pr.UserProfile(ctx, "a1")
	if err != nil || prof.Name != "作者" || prof.RedID != "1410646272" || prof.Location != "广东" || prof.Follows != 1590 || prof.Fans != 166 || prof.Liked != 1396 || !prof.Following {
		t.Fatalf("profile = %+v, %v", prof, err)
	}
	list := UserList(NoteUser{ID: "a1", Token: "TA="})
	for page := 1; page <= 2; page++ {
		pg, err := inst.BrowseCatalog(ctx, BrowseQuery{Page: page, Filters: map[string]string{"list": list}})
		if err != nil || len(pg.Cards) != 1 || pg.Cards[0].Title != "作者的笔记" || pg.Cards[0].AuthorID != "a1" || !pg.HasMore {
			t.Fatalf("page %d = %+v, %v", page, pg, err)
		}
	}
	if err := inst.ImportCookie("a1=abc; web_session=s1"); err != nil {
		t.Fatal(err)
	}
	if err := inst.Interact(ctx, "user:a1:TA=", InteractFollow, true); err != nil {
		t.Fatal(err)
	}
	want := "otherinfo a1|posted a1 TA= pc_note @|posted a1 TA= pc_note @k2|follow {\"target_user_id\":\"a1\"}"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
}

// The feed and search mix in entries that never open: a batch of notes whose
// ID reads 00000002 in the middle (/feed answers 461, the page 账号异常) and,
// in search, non-note entries with UUID or numeric IDs. Lists leave them out,
// and opening one does not reach the server.
func TestXHSListsLeaveOutEntriesThatNeverOpen(t *testing.T) {
	var mu sync.Mutex
	opened := 0
	item := func(id string) string {
		return `{"id":"` + id + `","model_type":"note","xsec_token":"T","note_card":{"type":"normal","display_title":"t` + id + `","cover":{}}}`
	}
	items := `[` + item("6b23c7c80000000009019698") + `,` + item("6b0ad7a1000000022a01b8b1") + `,` +
		item("02466176-6832-4db2-a4ef-6d8c626205c7#1797575853763") + `,` + item("570590231038658872") + `]`
	s := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v1/homefeed", "/api/sns/web/v2/search/notes":
			io.WriteString(w, `{"code":0,"success":true,"data":{"items":`+items+`}}`)
		case "/api/sns/web/v1/feed":
			mu.Lock()
			opened++
			mu.Unlock()
			w.WriteHeader(461)
		default:
			io.WriteString(w, `{"code":0,"success":true,"data":{}}`)
		}
	}))
	feed, err := s.HomeFeed(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	search, err := s.BrowseCatalog(t.Context(), BrowseQuery{Query: "你好", Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, cards := range map[string][]CatalogCard{"feed": feed.Sections[0].Cards, "search": search.Cards} {
		if len(cards) != 1 || !strings.HasPrefix(cards[0].ID, "xhs:6b23c7c80000000009019698") {
			t.Errorf("%s shows %+v", name, cards)
		}
	}
	if _, err := s.Detail(t.Context(), "xhs:6b0ad7a1000000022a01b8b1:T"); err == nil || !strings.Contains(err.Error(), "打不开") {
		t.Fatalf("poisoned note: %v", err)
	}
	if opened != 0 {
		t.Fatalf("poisoned note reached /feed %d times", opened)
	}
}

// Search asks for the site's page of 20 whatever the host's limit: with 24
// the server answers no notes and has_more=false.
func TestXHSSearchUsesTheSitesPageSize(t *testing.T) {
	var mu sync.Mutex
	var sizes []float64
	s := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/sns/web/v2/search/notes" {
			var body struct {
				PageSize float64 `json:"page_size"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sizes = append(sizes, body.PageSize)
			mu.Unlock()
		}
		io.WriteString(w, `{"code":0,"success":true,"data":{}}`)
	}))
	for _, limit := range []int{0, 24} {
		if _, err := s.BrowseCatalog(t.Context(), BrowseQuery{Query: "你好", Page: 1, Limit: limit}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sizes) != 2 || sizes[0] != 20 || sizes[1] != 20 {
		t.Fatalf("page_size sent: %v", sizes)
	}
}
