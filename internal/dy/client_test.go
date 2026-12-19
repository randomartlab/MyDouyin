package dy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"douyin/internal/media"
	"douyin/internal/sign"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/egoist/mygo/ui"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The signed feed request returns playable videos, and the first one downloads
// as an mp4. Live: skipped unless LIVE is set.
func TestLiveFeed(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	var vs []Video
	for range 2 { // the first page is short
		more, err := c.Feed()
		if err != nil {
			t.Fatal(err)
		}
		vs = append(vs, more...)
	}
	var clips []Video // live rooms come in the feed too, with no file to fetch
	for _, v := range vs {
		if v.Live == nil {
			clips = append(clips, v)
		}
	}
	vs = clips
	if len(vs) < 3 {
		t.Fatalf("only %d videos", len(vs))
	}
	// Each has a cover and an author's picture that load as images.
	for _, u := range []string{vs[0].Cover, vs[0].Avatar} {
		b, err := c.Image(u)
		if err != nil {
			t.Fatalf("image %.60s: %v", u, err)
		}
		if _, err := ui.DecodeBitmap(b); err != nil {
			t.Fatalf("image %.60s: %v", u, err)
		}
	}
	if vs[0].Created.Year() < 2016 {
		t.Fatalf("created %v", vs[0].Created)
	}
	for _, v := range vs {
		t.Logf("%s %q %dx%d %v %.1fMB", v.ID[len(v.ID)-5:], v.Author, v.W, v.H, v.Duration, float64(v.Size)/1e6)
	}
	// Pick the shortest so the test is quick.
	v := vs[0]
	for _, x := range vs {
		if x.Duration < v.Duration {
			v = x
		}
	}
	dst := t.TempDir() + "/v.mp4"
	if err := c.Download(v.PlayURL, dst, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if len(b) < 1000 || string(b[4:8]) != "ftyp" {
		t.Fatalf("not an mp4: %d bytes", len(b))
	}
}

// pager skips pages left empty by dropped entries and stops after the last.
func TestPager(t *testing.T) {
	pages := [][]int{{}, {1, 2}, {}, {3}}
	i := 0
	p := pager(func() ([]int, bool, error) {
		i++
		return pages[i-1], i < len(pages), nil
	})
	var got []int
	for range 4 {
		page, err := p()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, page...)
	}
	if fmt.Sprint(got) != "[1 2 3]" || i != len(pages) {
		t.Fatalf("got %v after %d fetches", got, i)
	}
}

// Search (two pages), a user's posts and the logged-in user's following list.
// Live: skipped unless LIVE is set.
func TestLiveLists(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	search := c.Search("猫", SearchFilter{})
	vs, err := search()
	if err != nil || len(vs) == 0 {
		t.Fatalf("search: %d videos, %v", len(vs), err)
	}
	more, err := search()
	if err != nil || len(more) == 0 || more[0].ID == vs[0].ID {
		t.Fatalf("search page 2: %d videos, %v", len(more), err)
	}
	t.Logf("search: %d + %d videos, first by %q", len(vs), len(more), vs[0].Author)

	posts, err := c.Posts(vs[0].AuthorID)()
	if err != nil || len(posts) == 0 || posts[0].Author != vs[0].Author {
		t.Fatalf("posts: %d videos, %v", len(posts), err)
	}
	t.Logf("posts: %d videos", len(posts))

	comments := c.Comments(vs[0].ID)
	cs, err := comments()
	if err != nil || len(cs) == 0 || cs[0].Text == "" || cs[0].Author == "" || cs[0].Avatar == "" || cs[0].Time.Year() < 2016 {
		t.Fatalf("comments: %d, %v", len(cs), err)
	}
	cs2, err := comments()
	if err != nil || len(cs2) == 0 || cs2[0].Text == cs[0].Text {
		t.Fatalf("comments page 2: %d, %v", len(cs2), err)
	}
	t.Logf("comments: %d + %d, first %q by %q (%s, %d likes)", len(cs), len(cs2), cs[0].Text, cs[0].Author, cs[0].Place, cs[0].Likes)

	me, err := c.Self()
	if err != nil || me.ID == "" {
		t.Fatalf("self: %v", err)
	}
	us, err := c.Following(me.ID)()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("following: %d accounts", len(us))
	if len(us) > 0 && (us[0].ID == "" || us[0].Name == "") {
		t.Fatalf("following entry incomplete: %+v", us[0])
	}
}

// 精选's tabs give pages of their own, the next page new videos; a video has
// bullet comments within its length; notifications page back in time, each
// with who did it, and the unread count reads. Live: skipped unless LIVE is set.
func TestLiveTabsDanmakuNotices(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, tab := range []int{0, 300205} { // 全部, 游戏
		next := c.Picks(tab)
		for page := range 2 {
			vs, err := next()
			if err != nil || len(vs) < 5 {
				t.Fatalf("tab %d page %d: %d videos, %v", tab, page, len(vs), err)
			}
			fresh := 0
			for _, v := range vs {
				if !seen[v.ID] {
					fresh++
				}
				seen[v.ID] = true
			}
			if fresh < len(vs)/2 {
				t.Fatalf("tab %d page %d: only %d of %d new", tab, page, fresh, len(vs))
			}
		}
	}

	v := pick(t, c)
	ds, err := c.Danmaku(v.ID, v.Duration, 0, 32*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.At < 0 || d.At >= 32*time.Second || d.Text == "" {
			t.Fatalf("danmaku %+v outside 0-32s or empty", d)
		}
	}
	t.Logf("%d danmaku in the first 32s of %s", len(ds), v.ID)

	next := c.Notices()
	var last time.Time
	for page := range 2 {
		ns, err := next()
		if err != nil {
			t.Fatal(err)
		}
		if page == 0 && len(ns) == 0 {
			t.Fatal("no notifications")
		}
		for _, n := range ns {
			if n.User.Name == "" || n.Action == "" || !last.IsZero() && n.Time.After(last) {
				t.Fatalf("page %d: %+v", page, n)
			}
			last = n.Time
		}
	}
	if _, err := c.Unread(); err != nil {
		t.Fatal(err)
	}
}

// pick is a video of 精选's 知识 with bullet comments likely: a long one with many comments.
func pick(t *testing.T, c *Client) Video {
	vs, err := c.Picks(300213)()
	if err != nil {
		t.Fatal(err)
	}
	best := vs[0]
	for _, v := range vs {
		if v.Comments > best.Comments {
			best = v
		}
	}
	return best
}

// The inbox reads without a browser: conversations, latest first, each with
// someone named on the other side and messages in time order, some of them
// the user's own. Live: skipped unless LIVE is set.
func TestLiveChats(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	chats, err := c.Chats()
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) == 0 {
		t.Fatal("no chats")
	}
	mine, named := 0, 0
	for i, ch := range chats {
		if ch.Peer.Name != "" {
			named++
		}
		for j, m := range ch.Msgs {
			if j > 0 && m.Time.Before(ch.Msgs[j-1].Time) {
				t.Fatalf("chat %d: messages out of order", i)
			}
			if m.Mine {
				mine++
			}
		}
		if i > 0 && last(ch).After(last(chats[i-1])) {
			t.Fatalf("chat %d is newer than the one before it", i)
		}
	}
	if named < len(chats)*3/4 || mine == 0 {
		t.Fatalf("%d chats, %d named, %d messages mine", len(chats), named, mine)
	}
	t.Logf("%d chats, %d named, %d of the messages mine; first with %s: %q", len(chats), named, mine, chats[0].Peer.Name, last1(chats[0]))
}

func last1(ch Chat) string {
	if len(ch.Msgs) == 0 {
		return ""
	}
	return ch.Msgs[len(ch.Msgs)-1].Text
}

// The hot search list, the user's likes, a video's related ones and a series'
// episodes all read, the series in episode order. Live: skipped unless LIVE is set.
func TestLiveHotLikedRelatedMix(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	hot, err := c.HotSearch()
	if err != nil || len(hot) < 10 || hot[1].Value <= 0 {
		t.Fatalf("hot: %d words, %v", len(hot), err)
	}
	me, err := c.Self()
	if err != nil {
		t.Fatal(err)
	}
	liked, err := c.Liked(me.ID)()
	if err != nil || len(liked) == 0 {
		t.Fatalf("liked: %d, %v", len(liked), err)
	}
	vs, err := c.Picks(0)()
	if err != nil {
		t.Fatal(err)
	}
	v := vs[0]
	for _, x := range vs {
		if x.Live == nil { // a room has no related videos
			v = x
			break
		}
	}
	rel, err := c.Related(v.ID)()
	if err != nil || len(rel) < 3 {
		t.Fatalf("related: %d, %v", len(rel), err)
	}
	var mix Mix
	for _, tab := range []int{0, 300214, 300215, 300213} {
		vs, _ := c.Picks(tab)()
		for _, v := range vs {
			if v.Mix.ID != "" && v.Mix.Updated >= 2 {
				mix = v.Mix
			}
		}
		if mix.ID != "" {
			break
		}
	}
	if mix.ID == "" {
		t.Skip("no series in 精选 now")
	}
	eps, err := c.MixVideos(mix.ID)()
	if err != nil || len(eps) < 2 || eps[0].Mix.Episode != 1 || eps[1].Mix.Episode != 2 || eps[0].Mix.Name != mix.Name {
		t.Fatalf("series %q: %d videos, first %+v, %v", mix.Name, len(eps), eps[0].Mix, err)
	}
	t.Logf("hot %q; %d liked; %d related; series %q has %d", hot[1].Word, len(liked), len(rel), mix.Name, len(eps))
}

// 精选 now and then carries a live room, which decodes to its owner, its
// title and an https HLS stream that answers as a playlist. Live: skipped
// unless LIVE is set, and when no room comes in ten pages.
func TestLiveRoom(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	next := c.Picks(0)
	for range 10 {
		vs, err := next()
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			if v.Live == nil {
				continue
			}
			l := v.Live
			if v.Author == "" || v.AuthorID == "" || l.WebRID == "" || v.Cover == "" || !strings.HasPrefix(l.HLS, "https://") {
				t.Fatalf("room %+v %+v", v, *l)
			}
			resp, err := http.Get(l.HLS)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 16))
			resp.Body.Close()
			if !strings.HasPrefix(string(b), "#EXTM3U") {
				t.Fatalf("stream answers %q", b)
			}
			t.Logf("%s: %q, %s watching", v.Author, v.Desc, l.Viewers)
			return
		}
	}
	t.Skip("no live room in ten pages")
}

// The pages of the sidebar read: 关注's feed of followed accounts, newest
// first, over more than a page; the user's saves and watch history; the live
// list's rooms, each on air with a stream; and the user's own counts.
// Live: skipped unless LIVE is set.
func TestLiveSidebarPages(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	me, err := c.Self()
	if err != nil || me.Following == 0 {
		t.Fatalf("self: %+v %v", me, err)
	}
	follows, _ := c.Following(me.ID)()
	followed := map[string]bool{}
	for _, u := range follows {
		followed[u.ID] = true
	}
	next := c.FollowFeed()
	var feed []Video
	for range 2 {
		vs, err := next()
		if err != nil {
			t.Fatal(err)
		}
		feed = append(feed, vs...)
	}
	if len(feed) < 10 {
		t.Fatalf("follow feed: %d videos", len(feed))
	}
	for _, v := range feed {
		if !followed[v.AuthorID] && v.Live == nil {
			t.Logf("follow feed has %q, not among the first %d followed", v.Author, len(follows))
		}
	}
	mine, err := c.MyPosts(me.ID)()
	if err != nil || len(mine) == 0 {
		t.Fatalf("my posts: %d %v", len(mine), err)
	}
	saved, err := c.Collected()()
	if err != nil || len(saved) == 0 {
		t.Fatalf("collected: %d %v", len(saved), err)
	}
	seen, err := c.History()()
	if err != nil || len(seen) == 0 {
		t.Fatalf("history: %d %v", len(seen), err)
	}
	rooms, err := c.LiveRooms()()
	if err != nil || len(rooms) < 5 {
		t.Fatalf("rooms: %d %v", len(rooms), err)
	}
	for _, r := range rooms {
		if r.Live == nil || r.Live.WebRID == "" || !strings.HasPrefix(r.Live.HLS, "https://") || r.Author == "" {
			t.Fatalf("room %+v", r)
		}
	}
	t.Logf("%s follows %d, %d followers, %d likes; feed %d (first %s), %d saved, %d watched, %d rooms (first %s, %s)",
		me.Name, me.Following, me.Followers, me.Liked, len(feed), feed[0].Author, len(saved), len(seen), len(rooms), rooms[0].Author, rooms[0].Live.Viewers)
}

// The user search finds accounts, whose profile reads with its counts, and
// the search box's suggestions come for what is typed.
func TestLiveSearchProfile(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	us, err := c.SearchUsers("美食")
	if err != nil || len(us) == 0 || us[0].ID == "" || us[0].Name == "" {
		t.Fatalf("users: %d, %v", len(us), err)
	}
	p, err := c.Profile(us[0].ID)
	if err != nil || p.Name != us[0].Name || p.Followers == 0 || p.Handle == "" {
		t.Fatalf("profile: %+v, %v", p, err)
	}
	ws, err := c.Suggest("美食")
	if err != nil || len(ws) == 0 || !strings.Contains(ws[0], "美食") {
		t.Fatalf("suggest: %q, %v", ws, err)
	}
}

// A comment's replies read, signed with the ticket guard's material the
// app's page saved (guard.json). Live: skipped unless LIVE is set.
func TestLiveReplies(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	rs, err := c.Replies("7694319481270619427", "7694583560485045041")()
	if err != nil || len(rs) == 0 || rs[0].Text == "" || rs[0].Author == "" || rs[0].Avatar == "" {
		t.Fatalf("replies: %d, %v", len(rs), err)
	}
	t.Logf("%d replies, first %q by %q", len(rs), rs[0].Text, rs[0].Author)
}

// A video keeps the covers Douyin gives it: the list's, 精选's 16:9 one, and
// the one at its own proportions, or the list's where it has none.
func TestCovers(t *testing.T) {
	var list []aweme
	err := json.Unmarshal([]byte(`[{"aweme_id":"1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]},
		"cover":{"url_list":["c"]},"origin_cover":{"url_list":["o"]},"universal_cover_horizontal169_big":{"url_list":["w"]}}},
		{"aweme_id":"2","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]},"cover":{"url_list":["c2"]}}}]`), &list)
	if err != nil {
		t.Fatal(err)
	}
	vs := videos(list)
	if len(vs) != 2 || vs[0].Cover != "c" || vs[0].Poster != "o" || vs[0].WideCover != "w" ||
		vs[1].Cover != "c2" || vs[1].Poster != "c2" || vs[1].WideCover != "" {
		t.Fatalf("covers: %+v", vs)
	}
}

// A comment's images and sticker, as the lists give them, are its pictures.
func TestCommentPics(t *testing.T) {
	var x comment
	err := json.Unmarshal([]byte(`{"cid":"1","text":"好[赞]","user":{"nickname":"甲","sec_uid":"sec-a"},"reply_to_username":"乙","reply_to_user_sec_id":"sec-b","image_list":[{"medium_url":{"url_list":["i1","i2"]},"origin_url":{"url_list":["o1"]}},{"medium_url":{"url_list":["i3"]}},{"medium_url":{"url_list":[]}}],
		"sticker":{"static_url":{"url_list":["s1"]},"animate_url":{"url_list":["a1"]}}}`), &x)
	if err != nil {
		t.Fatal(err)
	}
	want := []CommentPic{
		{Thumb: "i1", Origin: "o1"},
		{Thumb: "i3", Origin: "i3"},
		{Thumb: "s1", Origin: "a1", Sticker: true},
	}
	if cm := x.comment(); cm.Text != "好[赞]" || cm.AuthorID != "sec-a" || cm.ReplyToID != "sec-b" || !slices.Equal(cm.Pics, want) {
		t.Fatalf("comment: %+v", cm)
	}
	if err := json.Unmarshal([]byte(`{"cid":"2","text":"t","sticker":null,"image_list":null}`), &x); err != nil || x.comment().Pics != nil {
		t.Fatalf("plain comment: %v %v", err, x.comment().Pics)
	}
}

func TestLiveEmojis(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip("LIVE not set")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Emojis()
	if err != nil || len(m) < 100 || m["[赞]"] == "" || m["[捂脸]"] == "" {
		t.Fatalf("%d emoji, [赞] %q: %v", len(m), m["[赞]"], err)
	}
}

// verifyRT answers every request empty, as Douyin does one it holds back
// for its verification, and counts them.
type verifyRT struct{ n *int }

func (v verifyRT) RoundTrip(*http.Request) (*http.Response, error) {
	*v.n++
	h := http.Header{"X-Vc-Bdturing-Parameters": {"eyJ0eXBlIjoidmVyaWZ5In0="}}
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
}

// An answer held back for Douyin's verification is ErrVerify. Replies held
// back from the client are asked of the page, which may have passed the
// verification in a run before (#256): its answer comes without the
// verification shown, and the page is asked from then on, the client not.
// Held back in the page too, they are ErrVerify, for the app to show it.
func TestVerifyHeldBack(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir) // the guard material and cookies are the user's
	n := 0
	c := &Client{http: &http.Client{Transport: verifyRT{&n}}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "sessionid=s"})
	testGuard(t)
	if _, err := c.call("GET", "/aweme/v1/web/comment/list/", "", ""); !errors.Is(err, ErrVerify) {
		t.Fatalf("call: %v", err)
	}
	if _, err := c.Replies("1", "2")(); !errors.Is(err, ErrVerify) {
		t.Fatalf("held back, no page: %v", err)
	}
	w := &fakeWeb{replies: []string{reply(`{"status_code":0,"comments":[{"cid":"r1","text":"回复一"}],"cursor":1,"has_more":0}`)}}
	c.SetWeb(w)
	sent := n
	rs, err := c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "回复一" || n != sent+1 || !strings.Contains(w.scripts[0], "/comment/list/reply/") {
		t.Fatalf("passed in the page before: %v %v, the client asked %d times", rs, err, n-sent)
	}
	sent = n
	if _, err := c.Replies("1", "3")(); err != nil || n != sent || len(w.scripts) != 2 {
		t.Fatalf("next replies: %v, the client asked %d times, the page %d", err, n-sent, len(w.scripts))
	}

	c.ResetReplyPage()
	w.replies, w.scripts = []string{`{"http":200,"text":"","verify":true}`}, nil
	_, err = c.Replies("1", "2")()
	if !errors.Is(err, ErrVerify) || len(w.scripts) != 1 {
		t.Fatalf("held back in the page too: %v, the page asked %d times", err, len(w.scripts))
	}
	// The app passes the verification by asking that same read from a page
	// the user can see (#761).
	ve, ok := errors.AsType[*VerifyError](err)
	if !ok || !strings.HasPrefix(ve.URL, "https://www.douyin.com/aweme/v1/web/comment/list/reply/?device_platform=webapp&aid=6383&") ||
		!strings.Contains(ve.URL, "item_id=1&comment_id=2&") {
		t.Fatalf("held-back reply names %+v, want the reply read as the page asks it", ve)
	}
}

// searchHeld is search's answer after some ten searches in a row, as
// recorded 2026-11-29: status 0, nothing found, and the verification header.
const searchHeld = `{"status_code":0,"aweme_list":null,"has_more":0,"cursor":10,"search_nil_info":{"search_nil_type":"verify_check","is_load_more":"first_flush","search_nil_item":"verify_check","text_type":9},"data":[]}`

// A search held back for Douyin's verification is ErrVerify, not a search
// that found nothing: from the client, without asking the page before it
// passed (#34), and from the page while it is held back too. Once the page
// has passed, its results come.
func TestSearchHeldBack(t *testing.T) {
	c := &Client{http: &http.Client{Transport: funcRT(func(*http.Request) (*http.Response, error) {
		h := http.Header{"X-Vc-Bdturing-Parameters": {"eyJ0eXBlIjoidmVyaWZ5In0="}}
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: io.NopCloser(strings.NewReader(searchHeld))}, nil
	})}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "sessionid=s"})
	if _, err := c.Search("猫", SearchFilter{})(); !errors.Is(err, ErrVerify) {
		t.Fatalf("client held back: %v", err)
	}
	w := &fakeWeb{replies: []string{reply(searchHeld),
		reply(`{"status_code":0,"data":[{"aweme_info":{"aweme_id":"7","desc":"猫","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?7"]}}}}],"has_more":0,"cursor":10}`)}}
	c.SetWeb(w)
	if _, err := c.Search("猫", SearchFilter{})(); !errors.Is(err, ErrVerify) || len(w.scripts) != 0 {
		t.Fatalf("held back, not passed yet: %v, the page asked %d times", err, len(w.scripts))
	}
	c.KeepReplyPage() // what the app does once the page passed
	if _, err := c.Search("猫", SearchFilter{})(); !errors.Is(err, ErrVerify) {
		t.Fatalf("page held back: %v", err)
	}
	vs, err := c.Search("猫", SearchFilter{})()
	if err != nil || len(vs) != 1 || vs[0].ID != "7" {
		t.Fatalf("page passed: %v %v", vs, err)
	}
	if want, _ := json.Marshal(SearchVerifyPath("猫", SearchFilter{})); !strings.Contains(w.scripts[0], strings.Trim(string(want), `"`)) {
		t.Fatalf("page asked %q", w.scripts[0])
	}
}

// liveSearchReply is the live search's answer in the shape recorded
// 2026-12-03: each room is a JSON string in lives.rawdata; one has ended.
func liveSearchReply(rooms ...string) string {
	type entry struct {
		Type  int `json:"type"`
		Lives struct {
			Raw string `json:"rawdata"`
		} `json:"lives"`
	}
	r := struct {
		Code    int     `json:"status_code"`
		Data    []entry `json:"data"`
		HasMore int     `json:"has_more"`
		Cursor  int     `json:"cursor"`
	}{Cursor: 15}
	for _, raw := range rooms {
		e := entry{Type: 1}
		e.Lives.Raw = raw
		r.Data = append(r.Data, e)
	}
	b, _ := json.Marshal(r)
	return string(b)
}

// The live search lists the rooms on air found, which open as the live
// list's do; one that has ended is left out.
func TestSearchLive(t *testing.T) {
	var asked *http.Request
	body := liveSearchReply(
		`{"id_str":"9","status":2,"title":"巅峰赛","owner":{"nickname":"国一野猪","sec_uid":"s9","web_rid":"645585351083"},"stream_url":{"hls_pull_url":"http://pull-hls.test/9.m3u8"}}`,
		`{"id_str":"8","status":4,"title":"下播了","owner":{"nickname":"别人","web_rid":"1"},"stream_url":{"hls_pull_url":"http://pull-hls.test/8.m3u8"}}`)
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		asked = r
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "sessionid=s"})
	vs, err := c.SearchLive("王者荣耀")()
	if err != nil || len(vs) != 1 {
		t.Fatalf("rooms: %+v %v", vs, err)
	}
	if v := vs[0]; v.Live == nil || v.Live.WebRID != "645585351083" || v.Author != "国一野猪" || v.Desc != "巅峰赛" || !strings.HasPrefix(v.Live.HLS, "https://") {
		t.Fatalf("room %+v %+v", v, v.Live)
	}
	if q := asked.URL.Query(); asked.URL.Path != "/aweme/v1/web/live/search/" || q.Get("search_channel") != "aweme_live" || q.Get("keyword") != "王者荣耀" {
		t.Fatalf("asked %s", asked.URL)
	}
}

// generalReply is 综合's first page in the shape recorded 2026-12-08: a card
// of accounts, a video, a 合集 card of two, a 图文 post, related words.
const generalReply = `{"status_code":0,"has_more":1,"cursor":10,"extra":{"logid":"L1"},"data":[
	{"type":4,"user_list":[{"user_info":{"nickname":"庆余年官方"}}]},
	{"type":1,"aweme_info":{"aweme_id":"1","desc":"一","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}},
	{"type":16,"aweme_mix_info":{"mix_items":[
		{"aweme_id":"2","desc":"二","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]}}},
		{"aweme_id":"3","desc":"三","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?3"]}}}]}},
	{"type":1,"aweme_info":{"aweme_id":"4","aweme_type":68,"images":[{"url_list":["https://x/p.jpg"],"width":3,"height":4}]}},
	{"type":6,"related_word_list":[{"related_word":"庆余年第二季"}]}]}`

// 综合 lists its videos, those of its 合集 cards and its 图文 posts in order,
// leaving its accounts and related words out (#358); the next page carries
// the search_id the first gave.
func TestSearchGeneral(t *testing.T) {
	var asked []*http.Request
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r)
		body := generalReply
		if len(asked) > 1 {
			body = `{"status_code":0,"has_more":0,"cursor":20,"data":[{"type":1,"aweme_info":{"aweme_id":"5","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?5"]}}}}]}`
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "sessionid=s"})
	next := c.SearchGeneral("庆余年", SearchFilter{})
	var ids []string
	for range 3 {
		vs, err := next()
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			ids = append(ids, v.ID)
		}
	}
	if fmt.Sprint(ids) != "[1 2 3 4 5]" || len(asked) != 2 {
		t.Fatalf("got %v in %d requests", ids, len(asked))
	}
	q, q2 := asked[0].URL.Query(), asked[1].URL.Query()
	if asked[0].URL.Path != generalSearchPath || q.Get("search_channel") != "aweme_general" || q.Get("keyword") != "庆余年" || q2.Get("offset") != "10" || q2.Get("search_id") != "L1" {
		t.Fatalf("asked %s then %s", asked[0].URL, asked[1].URL)
	}
}

// Held back on 综合's first page, SearchGeneralElseVideos falls back to 视频
// and puts 综合 on cooldown so consecutive searches go straight to 视频 without
// poking the throttled endpoint again. Held back on a later page, it seamlessly
// continues on 视频 without duplicating already-returned videos (#459).
func TestSearchGeneralElseVideos(t *testing.T) {
	video := `{"status_code":0,"has_more":0,"cursor":10,"data":[
		{"aweme_info":{"aweme_id":"1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}},
		{"aweme_info":{"aweme_id":"7","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?7"]}}}}]}`
	generalHeld := true
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var paths []string
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			body := video
			if r.URL.Path == generalSearchPath {
				body = generalReply
				if generalHeld || r.URL.Query().Get("offset") != "0" {
					body = searchHeld
				}
			}
			return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
		signer:        sign.New(ua),
		replyCooldown: 5 * time.Minute,
		nowFunc:       func() time.Time { return now },
	}
	c.login.Store(&login{cookie: "sessionid=s"})

	// First search: general held back -> falls back to search/item.
	vs, err := c.SearchGeneralElseVideos("猫")()
	if err != nil || len(vs) != 2 || vs[1].ID != "7" || fmt.Sprint(paths) != fmt.Sprint([]string{generalSearchPath, searchPath}) {
		t.Fatalf("held back at first: %v %v, asked %v", vs, err, paths)
	}

	// Second search during cooldown: skips general/search/single completely and goes straight to search/item.
	paths = nil
	vs, err = c.SearchGeneralElseVideos("狗")()
	if err != nil || len(vs) != 2 || fmt.Sprint(paths) != fmt.Sprint([]string{searchPath}) {
		t.Fatalf("during cooldown: %v %v, asked %v", vs, err, paths)
	}

	// After cooldown expires, general succeeds on page 1 (4 items including ID "1")
	// and hits verify on page 2 -> seamlessly falls back to search/item, deduplicating ID "1".
	now = now.Add(6 * time.Minute)
	generalHeld, paths = false, nil
	next := c.SearchGeneralElseVideos("猫")
	if vs, err := next(); err != nil || len(vs) != 4 {
		t.Fatalf("综合 page 1: %v %v", vs, err)
	}
	vs, err = next()
	if err != nil || len(vs) != 1 || vs[0].ID != "7" || fmt.Sprint(paths) != fmt.Sprint([]string{generalSearchPath, generalSearchPath, searchPath}) {
		t.Fatalf("held back on page 2: vs=%v err=%v asked=%v", vs, err, paths)
	}
}

// The live list goes on past a page of rooms already shown, as one with no
// login gets often, and ends after three such pages in a row.
func TestLiveRoomsPastRepeats(t *testing.T) {
	roomJSON := func(id string) string {
		return `{"type":1,"data":{"id_str":"` + id + `","owner":{"nickname":"n` + id + `","web_rid":"` + id + `"},"stream_url":{"hls_pull_url":"http://pull-hls.test/` + id + `.m3u8"}}}`
	}
	pages := []string{"1,2", "1,2", "3", "3", "3", "3", "4"}
	asked := 0
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		var entries []string
		for _, id := range strings.Split(pages[min(asked, len(pages)-1)], ",") {
			entries = append(entries, roomJSON(id))
		}
		asked++
		body := `{"status_code":0,"data":[` + strings.Join(entries, ",") + `]}`
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "ttwid=t"})
	next := c.LiveRooms()
	var got []string
	for range 4 {
		vs, err := next()
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			got = append(got, v.Author)
		}
	}
	if fmt.Sprint(got) != "[n1 n2 n3]" || asked != 6 {
		t.Fatalf("got %v after %d pages", got, asked)
	}
}

// testGuard saves ticket guard material of a key and certificate made up.
func testGuard(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(guard{Ticket: "t", TsSign: "ts.2.x", PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		ServerCert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))})
	f, err := guardFile()
	if err == nil {
		err = writePrivate(f, b)
	}
	if err != nil {
		t.Fatal(err)
	}
}

type funcRT func(*http.Request) (*http.Response, error)

func (f funcRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const videoDetailReply = `{"aweme_detail":{"aweme_id":"42","video":{"play_addr":{"url_list":["https://cdn/aweme/v1/play/42"]}}}}`

func TestVideoUsesVerifiedPage(t *testing.T) {
	n := 0
	c := &Client{http: &http.Client{Transport: verifyRT{&n}}, signer: sign.New(ua), configDir: t.TempDir()}
	c.login.Store(&login{cookie: "sessionid=test"})
	web := &fakeWeb{replies: []string{reply(videoDetailReply), `{"http":403}`}}
	c.SetWeb(web)
	if _, err := c.Video("42"); !errors.Is(err, ErrVerify) || len(web.scripts) != 0 {
		t.Fatalf("unverified page: %v, calls=%d", err, len(web.scripts))
	}
	c.KeepReplyPage()
	if v, err := c.Video("42"); err != nil || v.ID != "42" || len(web.scripts) != 1 {
		t.Fatalf("verified page: %v, calls=%d", err, len(web.scripts))
	}
	_, err := c.Video("42")
	if denied, ok := errors.AsType[*VideoForbiddenError](err); !ok || !denied.SignedIn {
		t.Fatalf("page refused: %v", err)
	}
}

func TestVideoRefreshesOnlyGuestDeviceOnce(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		status                  int
		verify, signed, blocked bool
	}{
		{name: "403", status: 403},
		{name: "empty", status: 200},
		{name: "verify", status: 200, verify: true},
		{name: "still forbidden", status: 403, blocked: true},
		{name: "signed in", status: 403, signed: true, blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests, registrations := 0, 0
			c := &Client{configDir: t.TempDir(), signer: sign.New(ua)}
			initial := "ttwid=old"
			if tc.signed {
				initial += "; sessionid=test"
			}
			c.login.Store(&login{cookie: initial})
			c.http = &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
				h := make(http.Header)
				status, body := 200, ""
				switch r.URL.Path {
				case "/ttwid/union/register/":
					registrations++
					h.Set("Set-Cookie", "ttwid=new; Path=/")
				case "/aweme/v1/web/aweme/detail/":
					requests++
					if requests == 1 || tc.blocked {
						status = tc.status
						if tc.verify {
							h.Set("X-Vc-Bdturing-Parameters", "verify")
						}
					} else if r.Header.Get("Cookie") == "ttwid=new" {
						body = videoDetailReply
					}
				default:
					return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			v, err := c.Video("42")
			if tc.signed {
				if registrations != 0 || requests != 1 || c.cookies().cookie != initial || err == nil {
					t.Fatalf("account changed or retried: registrations=%d requests=%d err=%v", registrations, requests, err)
				}
				return
			}
			if registrations != 1 || requests != 2 || (err != nil) != tc.blocked || !tc.blocked && v.PlayURL != "https://cdn/aweme/v1/play/42" {
				t.Fatalf("registrations=%d requests=%d video=%s err=%v", registrations, requests, v.ID, err)
			}
		})
	}
}

func TestCheckLogin(t *testing.T) {
	var gotQuery, gotCookie, gotUIFID string
	var body string
	var status int
	var verifyHeader string
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			gotQuery = r.URL.RawQuery
			gotCookie = r.Header.Get("Cookie")
			gotUIFID = r.Header.Get("uifid")
			h := http.Header{}
			if verifyHeader != "" {
				h.Set("X-Vc-Bdturing-Parameters", verifyHeader)
			}
			return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d", status), Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
		signer: sign.New(ua),
	}
	cs := []Cookie{
		{Name: "sessionid", Value: "s1"},
		{Name: "UIFID", Value: "u1"},
		{Name: "msToken", Value: "real_ms_token_123"},
		{Name: "s_v_web_id", Value: "verify_real_fp"},
	}

	status, body, verifyHeader = 200, `{"status_code":0,"user":{"sec_uid":"MS4wLjAB"}}`, ""
	ok, err := c.CheckLogin(cs)
	if err != nil || !ok {
		t.Fatalf("valid login: ok=%v err=%v", ok, err)
	}
	if !strings.Contains(gotQuery, "msToken=real_ms_token_123") || !strings.Contains(gotQuery, "verifyFp=verify_real_fp") {
		t.Fatalf("expected cookie tokens in query, got %q", gotQuery)
	}
	if gotUIFID != "u1" || !strings.Contains(gotCookie, "sessionid=s1") {
		t.Fatalf("headers: uifid=%q cookie=%q", gotUIFID, gotCookie)
	}
	if c.cookies().cookie != "" {
		t.Fatalf("CheckLogin mutated client cookies: %q", c.cookies().cookie)
	}

	for _, loggedOut := range []string{`{"status_code":8}`, `{"status_code":0,"user":null}`, `{"status_code":0,"user":{"sec_uid":""}}`} {
		body = loggedOut
		ok, err = c.CheckLogin(cs)
		if err != nil || ok {
			t.Fatalf("logged out %s: ok=%v err=%v", loggedOut, ok, err)
		}
	}

	status, body, verifyHeader = 200, "", "eyJ0eXBlIjoidmVyaWZ5In0="
	if ok, err := c.CheckLogin(cs); err == nil || ok {
		t.Fatalf("verify challenge: ok=%v err=%v", ok, err)
	}
	status, body, verifyHeader = 500, "err", ""
	if ok, err := c.CheckLogin(cs); err == nil || ok {
		t.Fatalf("server error: ok=%v err=%v", ok, err)
	}
}

func TestRepliesRecoverAfterCooldownAndReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	now := time.Unix(1_700_000_000, 0)
	directCalls := 0
	holdBack := true
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			directCalls++
			if holdBack {
				h := http.Header{"X-Vc-Bdturing-Parameters": {"eyJ0eXBlIjoidmVyaWZ5In0="}}
				return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"status_code":0,"comments":[{"cid":"r2","text":"直连回复"}],"cursor":1,"has_more":0}`))}, nil
		})},
		signer:        sign.New(ua),
		replyCooldown: 5 * time.Minute,
		nowFunc:       func() time.Time { return now },
	}
	c.login.Store(&login{cookie: "sessionid=s"})
	testGuard(t)
	w := &fakeWeb{
		replies: []string{reply(`{"status_code":0,"comments":[{"cid":"r1","text":"网页回复"}],"cursor":1,"has_more":0}`)},
		cookies: []Cookie{{Name: "sessionid", Value: "s"}, {Name: "msToken", Value: "fresh_token"}},
	}
	c.SetWeb(w)
	c.KeepReplyPage() // the page passed Douyin's verification

	rs, err := c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "网页回复" || directCalls != 0 || len(w.scripts) != 1 {
		t.Fatalf("first fallback: rs=%+v err=%v direct=%d scripts=%d", rs, err, directCalls, len(w.scripts))
	}
	if c.cookies().msToken != "fresh_token" {
		t.Fatalf("pageGet did not sync renewed cookies: %+v", c.cookies())
	}

	rs, err = c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || directCalls != 0 || len(w.scripts) != 2 {
		t.Fatalf("during cooldown: rs=%+v err=%v direct=%d scripts=%d", rs, err, directCalls, len(w.scripts))
	}

	holdBack = false
	now = now.Add(6 * time.Minute)
	rs, err = c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "直连回复" || directCalls != 1 || len(w.scripts) != 2 {
		t.Fatalf("after cooldown: rs=%+v err=%v direct=%d scripts=%d", rs, err, directCalls, len(w.scripts))
	}

	// Held back again past the cooldown: the page, which passed, answers (#256).
	holdBack = true
	if rs, err := c.Replies("1", "2")(); err != nil || len(rs) != 1 || rs[0].Text != "网页回复" || len(w.scripts) != 3 {
		t.Fatalf("held back past the cooldown: %+v %v, scripts=%d", rs, err, len(w.scripts))
	}
	holdBack = false
	c.KeepReplyPage()
	c.ResetReplyPage()
	scriptsBefore := len(w.scripts)
	rs, err = c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "直连回复" || len(w.scripts) != scriptsBefore {
		t.Fatalf("after reset: rs=%+v err=%v scripts=%d->%d", rs, err, scriptsBefore, len(w.scripts))
	}
}

func TestPageGetCaptchaFlagReturnsVerify(t *testing.T) {
	c := &Client{signer: sign.New(ua)}
	w := &fakeWeb{replies: []string{`{"http":200,"text":"","verify":true}`}}
	c.SetWeb(w)
	if _, err := c.pageGet("/aweme/v1/web/comment/list/reply/", "item_id=1"); !errors.Is(err, ErrVerify) {
		t.Fatalf("pageGet with verify flag: got %v, want ErrVerify", err)
	}
	if len(w.scripts) != 1 || !strings.Contains(w.scripts[0], "captcha_container") {
		t.Fatalf("expected passive captcha observer in pageGet script, got %q", w.scripts)
	}
}

func TestRepliesEmptyDirectFallsBackToPage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	directCalls := 0
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			directCalls++
			// Silent empty 200 OK without X-Vc-Bdturing-Parameters.
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})},
		signer: sign.New(ua),
	}
	c.login.Store(&login{cookie: "sessionid=s"})
	testGuard(t)
	w := &fakeWeb{
		// First Eval is RefreshGuard returning null (no material), second Eval is pageGet succeeding.
		replies: []string{
			"null",
			reply(`{"status_code":0,"comments":[{"cid":"r1","text":"页面兜底回复"}],"cursor":1,"has_more":0}`),
		},
	}
	c.SetWeb(w)

	rs, err := c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "页面兜底回复" || directCalls != 1 || len(w.scripts) != 2 {
		t.Fatalf("fallback on refresh failure: rs=%+v err=%v direct=%d scripts=%d", rs, err, directCalls, len(w.scripts))
	}

	// Reset cooldown and test when RefreshGuard succeeds with valid guard, second direct call still returns empty.
	c.ResetReplyPage()
	guardRaw, err := os.ReadFile(func() string { f, _ := guardFile(); return f }())
	if err != nil {
		t.Fatal(err)
	}
	w2 := &fakeWeb{
		replies: []string{
			string(guardRaw),
			reply(`{"status_code":0,"comments":[{"cid":"r2","text":"二次空包兜底"}],"cursor":1,"has_more":0}`),
		},
	}
	c.SetWeb(w2)
	directCalls = 0
	rs, err = c.Replies("1", "2")()
	if err != nil || len(rs) != 1 || rs[0].Text != "二次空包兜底" || directCalls != 2 || len(w2.scripts) != 2 {
		t.Fatalf("fallback after double empty direct: rs=%+v err=%v direct=%d scripts=%d", rs, err, directCalls, len(w2.scripts))
	}
}

func TestCommentsFallsBackToPageOnVerifyOrEmpty(t *testing.T) {
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})},
		signer: sign.New(ua),
	}
	c.login.Store(&login{cookie: "sessionid=s"})
	w := &fakeWeb{
		replies: []string{reply(`{"status_code":0,"comments":[{"cid":"c1","text":"页面评论"}],"cursor":1,"has_more":0}`)},
	}
	c.SetWeb(w)

	cs, err := c.Comments("v1")()
	if err != nil || len(cs) != 1 || cs[0].Text != "页面评论" || len(w.scripts) != 1 {
		t.Fatalf("comments fallback: cs=%+v err=%v scripts=%d", cs, err, len(w.scripts))
	}
}

// fakeDouyin answers every request with reply(r) and records the requests.
func fakeDouyin(reply func(*http.Request) string) (*Client, *[]*http.Request) {
	var reqs []*http.Request
	c := &Client{
		http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
			reqs = append(reqs, r)
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply(r)))}, nil
		})},
		signer: sign.New(ua),
	}
	return c, &reqs
}

func TestVideosCommentSearchPrompt(t *testing.T) {
	const play = `"video":{"play_addr":{"url_list":["https://example.org/aweme/v1/play?id=a"]}}`
	for _, tc := range []struct {
		name, suggest string
		want          SearchPrompt
	}{
		{"absent", ``, SearchPrompt{}},
		{"comment_top_rec wins over an earlier feed_bottom_rec", `,"suggest_words":{"suggest_words":[
			{"hint_text":"相关搜索","scene":"feed_bottom_rec","words":[{"word":"底部词"}]},
			{"hint_text":" 大家都在搜： ","scene":"comment_top_rec","words":[{"word":"  "},{"word":" 荒野独居生存技巧 ","word_id":"1"}]}]}`,
			SearchPrompt{"大家都在搜", "荒野独居生存技巧"}},
		{"ascii colon and empty hint", `,"suggest_words":{"suggest_words":[{"hint_text":"","scene":"comment_top_rec","words":[{"word":"词"}]}]}`,
			SearchPrompt{"大家都在搜", "词"}},
		{"labelled 大家都在搜 in another scene", `,"suggest_words":{"suggest_words":[
			{"hint_text":"","scene":"detail_inbox_rex","words":[{"word":"收件箱词"}]},
			{"hint_text":"大家都在搜:","scene":"other","words":[{"word":"标注词"}]}]}`,
			SearchPrompt{"大家都在搜", "标注词"}},
		{"only 相关搜索", `,"suggest_words":{"suggest_words":[{"hint_text":"相关搜索","scene":"feed_bottom_rec","words":[{"word":"底部词"}]}]}`,
			SearchPrompt{}},
		{"comment_top_rec with no word", `,"suggest_words":{"suggest_words":[{"hint_text":"大家都在搜：","scene":"comment_top_rec","words":[]}]}`,
			SearchPrompt{}},
	} {
		var list awemeList
		if err := json.Unmarshal([]byte(`{"aweme_list":[{"aweme_id":"v",`+play+tc.suggest+`}]}`), &list); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if vs := videos(list.List); len(vs) != 1 || vs[0].CommentSearch != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, vs, tc.want)
		}
	}
}

func TestVideosPublicVisibility(t *testing.T) {
	for status, want := range map[string]bool{
		`{"private_status":0}`: true, `{"private_status":1}`: false,
		`{"private_status":2}`: false, `{"private_status":0,"part_see":1}`: false, `{}`: false,
	} {
		var list awemeList
		raw := fmt.Sprintf(`{"aweme_list":[{"aweme_id":"v","status":%s,"video":{"play_addr":{"url_list":["https://example.org/aweme/v1/play?id=v"]}}}]}`, status)
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatal(err)
		}
		if vs := videos(list.List); len(vs) != 1 || vs[0].Public != want {
			t.Errorf("visibility %s, want public=%v", status, want)
		}
	}
}

func TestVideosRecommendationStatus(t *testing.T) {
	const play = `"video":{"play_addr":{"url_list":["https://example.org/aweme/v1/play?id=a"]}}`
	for _, status := range []int{0, 1, 2} {
		var list awemeList
		raw := fmt.Sprintf(`{"aweme_list":[{"aweme_id":"v","user_recommend_status":%d,%s}]}`, status, play)
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatal(err)
		}
		if vs := videos(list.List); len(vs) != 1 || vs[0].Recommended != (status == 2) {
			t.Errorf("user_recommend_status %d decoded to %+v", status, vs)
		}
	}
}

func TestVideosLoudness(t *testing.T) {
	const play = `"play_addr":{"url_list":["https://example.org/aweme/v1/play?id=a"]}`
	for _, tc := range []struct {
		name, meta string // meta is the JSON in video.meta's string
		want       media.LoudnessMeta
	}{
		{"as the feed sends it: volume_info's Integrated wins", "", media.LoudnessMeta{Valid: true, LUFS: -23.152, Peak: 0.49545}},
		{"numbers in strings", `{"loudness":"-11.7","peak":"0.81283"}`, media.LoudnessMeta{Valid: true, LUFS: -11.7, Peak: 0.81283}},
		{"bare numbers", `{"loudness":-7.5,"peak":1}`, media.LoudnessMeta{Valid: true, LUFS: -7.5, Peak: 1}},
		{"volume_info as an object", `{"loudness":"-9","volume_info":{"Loudness":-9.9,"Peak":0.5}}`, media.LoudnessMeta{Valid: true, LUFS: -9.9, Peak: 0.5}},
		{"volume_info without Metrics", `{"loudness":"-9","peak":"1","volume_info":"{\"Loudness\":-9.9}"}`, media.LoudnessMeta{Valid: true, LUFS: -9.9, Peak: 1}},
		{"broken volume_info keeps the top level", `{"loudness":"-9","peak":"1","volume_info":"{\"Loudness\":"}`, media.LoudnessMeta{Valid: true, LUFS: -9, Peak: 1}},
		{"peak alone is no loudness", `{"peak":"1","format":"dash"}`, media.LoudnessMeta{}},
		{"loudness empty", `{"loudness":"","peak":"1"}`, media.LoudnessMeta{}},
		{"out of range", `{"loudness":"-75","peak":"1"}`, media.LoudnessMeta{}},
		{"malformed", `{"loudness":"-9",`, media.LoudnessMeta{}},
		{"no meta", "-", media.LoudnessMeta{}},
	} {
		meta := feedMeta
		switch tc.meta {
		case "":
		case "-":
			meta = `""`
		default:
			b, _ := json.Marshal(tc.meta)
			meta = string(b)
		}
		var list awemeList
		if err := json.Unmarshal([]byte(`{"aweme_list":[{"aweme_id":"v","video":{"meta":`+meta+`,`+play+`}}]}`), &list); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if vs := videos(list.List); len(vs) != 1 || vs[0].Loudness != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, vs, tc.want)
		}
	}
}

// The suggest_words endpoint answers with no status_code.
func TestCommentSearchPrompt(t *testing.T) {
	body := `{"StabilityStatistics":{"1":"1"},"data":[{"source":"inbox","type":"inbox","words":[{"word":" "},{"word":"《奇遇》全集解说","id":"1"}]}]}`
	c, reqs := fakeDouyin(func(*http.Request) string { return body })
	p, err := c.CommentSearchPrompt("7708362520989355299")
	if err != nil || p != (SearchPrompt{"大家都在搜", "《奇遇》全集解说"}) {
		t.Fatalf("prompt %+v, %v", p, err)
	}
	q := (*reqs)[0].URL.Query()
	if (*reqs)[0].URL.Path != "/aweme/v1/web/api/suggest_words/" || q.Get("from_group_id") != "7708362520989355299" || q.Get("business_id") != "30068" {
		t.Fatalf("request %s", (*reqs)[0].URL)
	}
	body = `{"StabilityStatistics":{"1":"1"},"data":[]}`
	if p, err := c.CommentSearchPrompt("v"); err != nil || p != (SearchPrompt{}) {
		t.Fatalf("empty: %+v, %v", p, err)
	}
}

// Self reads the signed-in account the way Profile reads another's, so the
// top bar's card has its 作品 and 收藏 counts, 抖音号 and IP属地.
func TestSelf(t *testing.T) {
	body := `{"status_code":0,"user":{"sec_uid":"MS4wLjAB","nickname":"我","signature":"签名","uid":"42","unique_id":"me_1","following_count":3,"follower_count":12,"total_favorited":45,"aweme_count":7,"favoriting_count":19,"ip_location":"IP属地：上海"}}`
	c, reqs := fakeDouyin(func(*http.Request) string { return body })
	u, err := c.Self()
	if err != nil {
		t.Fatal(err)
	}
	want := User{ID: "MS4wLjAB", Name: "我", Signature: "签名", UID: "42", Handle: "me_1", Place: "上海",
		Following: 3, Followers: 12, Liked: 45, Works: 7, Saves: 19}
	if u != want || (*reqs)[0].URL.Path != "/aweme/v1/web/user/profile/self/" {
		t.Fatalf("Self = %+v from %s", u, (*reqs)[0].URL)
	}
	body = `{"status_code":0,"user":{}}`
	if _, err := c.Self(); !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("no account: %v", err)
	}
}

func TestCollectedMixes(t *testing.T) {
	c, _ := fakeDouyin(func(r *http.Request) string {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/aweme/v1/web/mix/listcollection/" || q.Get("count") != "20" {
			t.Fatal("unexpected mix request")
		}
		switch q.Get("cursor") {
		case "0":
			return `{"cursor":76,"has_more":1,"mix_infos":[{}, {"mix_id":"42","mix_name":"短剧","cover_url":{"url_list":["cover"]},"author":{"nickname":"作者","sec_uid":"sec"},"statis":{"updated_to_episode":7,"total_episode":10}}]}`
		case "76":
			return `{"cursor":76,"has_more":true,"mix_infos":[{"mix_id":43,"total_episode":8}]}`
		default:
			t.Fatal("wrong cursor")
			return ""
		}
	})
	next := c.CollectedMixes()
	first, err := next()
	want := CollectedMix{Mix: Mix{ID: "42", Name: "短剧", Updated: 7}, Cover: "cover", Author: "作者", AuthorID: "sec", Total: 10}
	if err != nil || len(first) != 1 || first[0] != want {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := next()
	if err != nil || len(second) != 1 || second[0].ID != "43" || second[0].Total != 8 {
		t.Fatalf("second: %+v %v", second, err)
	}
	if more, err := next(); err != nil || len(more) > 0 {
		t.Fatalf("end: %+v %v", more, err)
	}
}

func TestMixVideosFrom(t *testing.T) {
	c, reqs := fakeDouyin(func(r *http.Request) string {
		cur := r.URL.Query().Get("cursor")
		return fmt.Sprintf(`{"status_code":0,"cursor":20,"has_more":0,"aweme_list":[{"aweme_id":"ep-at-%s","video":{"play_addr":{"url_list":["https://example.org/aweme/v1/play?id=a"]}}}]}`, cur)
	})
	for _, tc := range []struct {
		p    Pager[Video]
		want string
	}{
		{c.MixVideos("m"), "ep-at-0"},
		{c.MixVideosFrom("m", 2), "ep-at-2"},
		{c.MixVideosFrom("m", -3), "ep-at-0"},
	} {
		vs, err := tc.p()
		if err != nil || len(vs) != 1 || vs[0].ID != tc.want {
			t.Fatalf("want %s, got %+v, %v", tc.want, vs, err)
		}
	}
	if q := (*reqs)[1].URL.Query(); q.Get("mix_id") != "m" || q.Get("cursor") != "2" {
		t.Fatalf("request %s", (*reqs)[1].URL)
	}
}

// feedMeta is a video.meta as the feed sent it, JSON in a string.
const feedMeta = `"{\"bright_ratio_mean\":\"0.0139\",\"brightness_mean\":\"70.1773\",\"diff_overexposure_ratio\":\"0.0006\",\"enable_manual_ladder\":\"1\",\"format\":\"dash\",\"gear_vqm\":\"{\\\"1080p_720p\\\":0,\\\"720p_540p\\\":2}\",\"hrids\":\"260309002\",\"is_cdn_peak\":\"false\",\"is_spatial_video\":\"0\",\"isad\":\"0\",\"loudness\":\"-23.2\",\"net_info\":\"{\\\"dns_list\\\":{},\\\"c_isp\\\":3}\",\"overexposure_ratio_mean\":\"0.0018\",\"peak\":\"0.49545\",\"qprf\":\"1.000\",\"r_1\":\"8.477e+00\",\"r_10\":\"9.389e-03\",\"r_11\":\"8.790e-02\",\"r_2\":\"9.490e-02\",\"r_3\":\"2.362e-05\",\"r_4\":\"7.799e-02\",\"r_6\":\"4.200e-04\",\"r_7\":\"1.320e-02\",\"r_8\":\"5.504e-04\",\"r_9\":\"1.899e-03\",\"sdgs\":\"[\\\"1080_1_1\\\",\\\"720_1_1\\\",\\\"720_2_1\\\",\\\"720_3_1\\\",\\\"540_2_1\\\"]\",\"sr_potential\":\"{\\\"v1.0\\\":{\\\"score\\\":57.75}}\",\"sr_score\":\"1.000\",\"std_brightness\":\"4.8469\",\"strategy_tokens\":\"[\\\"online\\\",\\\"model01_0919\\\",\\\"model02_0919\\\",\\\"remove_vqe4lite\\\"]\",\"title_info\":\"{\\\"avg_br_pc\\\":62,\\\"bottom_res_add\\\":[0,0,0,0,0,0,0,0,0,0,0,0,0,0,0],\\\"bullet_zone\\\":0,\\\"mean_br_l\\\":[0,0,0,0,0,0],\\\"pc60_br_l\\\":[0,0,0,0,0,0],\\\"progress_bar\\\":[0,0,0],\\\"ratio_br_l\\\":[0,0,0,0,0,0],\\\"ratio_br_l_thre220\\\":[0,0,0,0,0,0],\\\"ratio_edge_l\\\":[0,0,0,0,0,0],\\\"std_br_l\\\":[0,0,0,0,0,0],\\\"top_res_add\\\":[0,0,0,0,0,0,0],\\\"version\\\":\\\"v1.0\\\"}\",\"video_meta\":\"{\\\"enable_ssl\\\":false,\\\"enable_adaptive\\\":true,\\\"volume\\\":{\\\"loudness\\\":-23.2,\\\"peak\\\":0.49545,\\\"maximum_momentary_loudness\\\":0,\\\"maximum_short_term_loudness\\\":0,\\\"loudness_range_start\\\":0,\\\"loudness_range_end\\\":0,\\\"loudness_range\\\":0,\\\"version\\\":0}}\",\"volume_info\":\"{\\\"Loudness\\\":-23.2,\\\"LoudnessRangeStart\\\":-27,\\\"Version\\\":2,\\\"LoudnessRange\\\":4.7,\\\"LoudnessRangeEnd\\\":-22.4,\\\"MaximumMomentaryLoudness\\\":-14.6,\\\"MaximumShortTermLoudness\\\":-20.2,\\\"Metrics\\\":{\\\"Version\\\":\\\"1.4.2\\\",\\\"Loudness\\\":{\\\"Integrated\\\":-23.152},\\\"Phase\\\":{\\\"RMSDownmixDiff\\\":-0.019},\\\"RMSStats\\\":{\\\"RTotal\\\":-26.637,\\\"LRDiff\\\":-0.017,\\\"LTotal\\\":-26.654,\\\"Peak\\\":-6.081}},\\\"Peak\\\":0.49545}\",\"vqs_origin\":\"65.58\"}"`

// feedJSON is a page of n videos shaped like /aweme/v1/web/tab/feed/'s,
// with suggest_words and video.meta as Douyin sends them when asked.
func feedJSON(n int, withSuggest, withMeta bool) []byte {
	const info = `"info":"{\"End\":0,\"Start\":0,\"ecpm_boost_tag\":false,\"log_pb\":\"{\\\"reason\\\":\\\"gq_impr_click_aweme_feedbar_rankv1:15\\\"}\",\"qrec_for_search\":\"{}\"}"`
	var items []string
	for i := range n {
		meta := ""
		if withMeta {
			meta = `"meta":` + feedMeta + `,`
		}
		suggest := ""
		if withSuggest {
			suggest = `,"suggest_words":{"suggest_words":[{"hint_text":"大家都在搜：","icon_url":"","scene":"comment_top_rec","words":[{` + info + `,"word":"小聖云南美猴王","word_id":"7663385276849362203"},{` + info + `,"word":"第二个词","word_id":"2"}]},{"hint_text":"","scene":"detail_inbox_rex","words":[{` + info + `,"word":"收件箱","word_id":"3"}]},{"hint_text":"相关搜索","scene":"feed_bottom_rec","words":[{` + info + `,"word":"底部","word_id":"4"}]}]}`
		}
		items = append(items, fmt.Sprintf(`{"aweme_id":"77026852015366996%02d","desc":"视频 %d","create_time":1764000000,"author":{"nickname":"作者","uid":"1","sec_uid":"MS4wLjAB","avatar_thumb":{"url_list":["https://p3.douyinpic.com/a.jpeg"]}},"video":{"duration":15000,%s"cover":{"url_list":["https://p3.douyinpic.com/c.jpeg"]},"play_addr":{"width":1080,"height":1920,"data_size":3000000,"url_list":["https://www.douyin.com/aweme/v1/play/?video_id=v0a&ratio=1080p"]},"bit_rate":[{"gear_name":"normal_1080_0","is_h265":0,"format":"mp4","play_addr":{"width":1080,"height":1920,"data_size":3000000,"url_list":["https://www.douyin.com/aweme/v1/play/?video_id=v0b&ratio=1080p"]}},{"gear_name":"normal_720_0","is_h265":0,"format":"mp4","play_addr":{"width":720,"height":1280,"data_size":2000000,"url_list":["https://www.douyin.com/aweme/v1/play/?video_id=v0c&ratio=720p"]}}]},"statistics":{"digg_count":10,"comment_count":2,"collect_count":1,"share_count":0}%s}`, i, i, meta, suggest))
	}
	return []byte(`{"status_code":0,"aweme_list":[` + strings.Join(items, ",") + `]}`)
}

// #760: a video's 共创 come from cooperation_info as the feed gave them on
// 2026-12-15, each once with their role, the author and accountless ones
// left out; a video without any has none.
func TestVideosCoCreators(t *testing.T) {
	const play = `"video":{"duration":15000,"play_addr":{"width":1080,"height":1920,"url_list":["https://www.douyin.com/aweme/v1/play/?video_id=v"]}}`
	body := `{"status_code":0,"aweme_list":[
		{"aweme_id":"1","author":{"nickname":"主作者","sec_uid":"sec-author"},` + play + `,"cooperation_info":{"co_creators":[
			{"avatar_thumb":{"url_list":["https://p3.douyinpic.com/a.jpeg"]},"follow_status":1,"index":0,"invite_status":1,"nickname":"出镜者","role_id":13,"role_title":"出镜","sec_uid":"sec-a","uid":"11"},
			{"nickname":"主作者","role_title":"策划","sec_uid":"sec-author","uid":"10"},
			{"nickname":"后期者","role_title":" 后期 ","sec_uid":"sec-b","uid":"12"},
			{"nickname":"出镜者","role_title":"出镜","sec_uid":"sec-a","uid":"11"},
			{"nickname":"无账号","role_title":"出镜"}
		],"extra":"{\"is_cooperation\":1}","tag":""}},
		{"aweme_id":"2","author":{"nickname":"独立作者","sec_uid":"sec-solo"},` + play + `}
	]}`
	var r awemeList
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	vs := videos(r.List)
	if len(vs) != 2 {
		t.Fatalf("videos: %+v", vs)
	}
	cs := vs[0].CoCreators
	if len(cs) != 2 || cs[0].ID != "sec-a" || cs[0].Name != "出镜者" || cs[0].Role != "出镜" || cs[0].UID != "11" ||
		cs[0].Avatar != "https://p3.douyinpic.com/a.jpeg" || cs[0].FollowStatus != 1 || cs[1].ID != "sec-b" || cs[1].Role != "后期" {
		t.Fatalf("co-creators: %+v", cs)
	}
	if vs[1].CoCreators != nil {
		t.Fatalf("a solo video has co-creators: %+v", vs[1].CoCreators)
	}
}

// Feed's work after the reply arrives: decoding a 20-video page and videos().
func BenchmarkParseFeed(b *testing.B) {
	for _, tc := range []struct{ suggest, meta bool }{{false, false}, {true, false}, {true, true}} {
		body := feedJSON(20, tc.suggest, tc.meta)
		b.Run(fmt.Sprintf("suggest_words=%v/meta=%v", tc.suggest, tc.meta), func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				var r awemeList
				if err := json.Unmarshal(body, &r); err != nil {
					b.Fatal(err)
				}
				if vs := videos(r.List); len(vs) != 20 || (tc.suggest && vs[19].CommentSearch.Word == "") || vs[19].Loudness.Valid != tc.meta {
					b.Fatalf("parsed %d videos", len(vs))
				}
			}
		})
	}
}

// Followers goes by the min_time each page answers, past a first page that
// comes back empty with more to come, as Douyin's did on 2026-12-02, and
// stops when there is no more or the cursor stops moving.
func TestFollowers(t *testing.T) {
	pages := []string{
		`{"status_code":0,"followers":[],"has_more":true,"min_time":1796202000,"max_time":1796202000}`,
		`{"status_code":0,"followers":[{"sec_uid":"MS4w_a","nickname":"甲","signature":"签名","unique_id":"a_1","follow_status":0,"avatar_thumb":{"url_list":["https://p3/a.jpg"]}},{"sec_uid":"MS4w_b","nickname":"乙","short_id":"9","follow_status":1}],"has_more":true,"min_time":1761052763}`,
		`{"status_code":0,"followers":[{"sec_uid":"MS4w_c","nickname":"丙"}],"has_more":true,"min_time":1761052763}`,
	}
	c, reqs := fakeDouyin(func(*http.Request) string { p := pages[0]; pages = pages[1:]; return p })
	next := c.Followers("MS4w_me")
	var got []User
	for {
		us, err := next()
		if err != nil {
			t.Fatal(err)
		}
		if len(us) == 0 {
			break
		}
		got = append(got, us...)
	}
	want := []User{
		{ID: "MS4w_a", Name: "甲", Signature: "签名", Handle: "a_1", Avatar: "https://p3/a.jpg"},
		{ID: "MS4w_b", Name: "乙", Handle: "9", FollowStatus: 1},
		{ID: "MS4w_c", Name: "丙"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Followers = %+v", got)
	}
	var cursors []string
	for _, r := range *reqs {
		q := r.URL.Query()
		if r.URL.Path != "/aweme/v1/web/user/follower/list/" || q.Get("sec_user_id") != "MS4w_me" {
			t.Fatalf("asked %s", r.URL)
		}
		cursors = append(cursors, q.Get("max_time")+"/"+q.Get("source_type"))
	}
	if fmt.Sprint(cursors) != "[0/2 1796202000/1 1761052763/1]" {
		t.Fatalf("cursors = %v", cursors)
	}
}

// #227: NewestFirst gives what comes out of order within its hold newest
// first, page by page, and all of it, each once.
func TestNewestFirst(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v := func(n int) Video { return Video{ID: fmt.Sprint(n), Created: day.AddDate(0, 0, n)} }
	pages := [][]Video{{v(9), v(7), v(8)}, {v(5), v(6), v(4)}, {v(2), v(3)}, {v(1)}}
	next := NewestFirst(func() ([]Video, error) {
		if len(pages) == 0 {
			return nil, nil
		}
		vs := pages[0]
		pages = pages[1:]
		return vs, nil
	}, 3)
	var got []string
	for {
		vs, err := next()
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) == 0 {
			break
		}
		for _, x := range vs {
			got = append(got, x.ID)
		}
	}
	if s := fmt.Sprint(got); s != "[9 8 7 6 5 4 3 2 1]" {
		t.Fatalf("gave %s", s)
	}
}

// #459: SearchGeneral extracts videos from aweme_list and sub_card_list cards
// and stops sending page-1-only flags on subsequent pages; SearchGeneralElseVideos
// tops up from search/item when general ends early with few videos; SearchLive
// bounds consecutive empty pages; SearchUsers maps verify_check and need_login.
func TestSearchRobustnessAndTopUp(t *testing.T) {
	t.Run("sub_card_list and aweme_list extracted and pagination flags updated", func(t *testing.T) {
		c, reqs := fakeDouyin(func(r *http.Request) string {
			if r.URL.Query().Get("offset") == "0" {
				return `{"status_code":0,"has_more":1,"cursor":10,"extra":{"logid":"L9"},"data":[
					{"aweme_info":{"aweme_id":"a1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}},
					{"aweme_list":[{"aweme_id":"a2","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]}}}]},
					{"sub_card_list":[{"card_info":{"aweme_info":{"aweme_id":"a3","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?3"]}}}}}]}
				]}`
			}
			return `{"status_code":0,"has_more":0,"cursor":20,"data":[{"aweme_info":{"aweme_id":"a4","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?4"]}}}}]}`
		})
		c.login.Store(&login{cookie: "sessionid=s"})
		next := c.SearchGeneral("测试", SearchFilter{})
		p1, err := next()
		if err != nil || len(p1) != 3 {
			t.Fatalf("p1 = %v, %v", p1, err)
		}
		p2, err := next()
		if err != nil || len(p2) != 1 || p2[0].ID != "a4" {
			t.Fatalf("p2 = %v, %v", p2, err)
		}
		q1, q2 := (*reqs)[0].URL.Query(), (*reqs)[1].URL.Query()
		if q1.Get("enable_history") != "1" || q1.Get("need_filter_settings") != "1" {
			t.Fatalf("page 1 flags: %s", (*reqs)[0].URL)
		}
		if q2.Get("enable_history") != "0" || q2.Get("need_filter_settings") != "0" {
			t.Fatalf("page 2 flags: %s", (*reqs)[1].URL)
		}
	})

	t.Run("thin general result tops up from search/item without duplicates", func(t *testing.T) {
		c, reqs := fakeDouyin(func(r *http.Request) string {
			if r.URL.Path == generalSearchPath {
				return `{"status_code":0,"has_more":0,"cursor":10,"data":[
					{"aweme_info":{"aweme_id":"v1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}},
					{"aweme_info":{"aweme_id":"v2","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]}}}}
				]}`
			}
			return `{"status_code":0,"has_more":0,"cursor":10,"data":[
				{"aweme_info":{"aweme_id":"v2","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]}}}},
				{"aweme_info":{"aweme_id":"v3","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?3"]}}}},
				{"aweme_info":{"aweme_id":"v4","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?4"]}}}}
			]}`
		})
		c.login.Store(&login{cookie: "sessionid=s"})
		next := c.SearchGeneralElseVideos("稀缺词")
		p1, err := next()
		if err != nil || len(p1) != 2 {
			t.Fatalf("p1 = %v, %v", p1, err)
		}
		p2, err := next()
		if err != nil || len(p2) != 2 || p2[0].ID != "v3" || p2[1].ID != "v4" {
			t.Fatalf("p2 top-up = %v, %v", p2, err)
		}
		if len(*reqs) != 2 || (*reqs)[0].URL.Path != generalSearchPath || (*reqs)[1].URL.Path != searchPath {
			t.Fatalf("unexpected request sequence: %d", len(*reqs))
		}
	})

	t.Run("duplicate general page followed by verify still falls back and starts cooldown", func(t *testing.T) {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		c, reqs := fakeDouyin(func(r *http.Request) string {
			if r.URL.Path == generalSearchPath {
				switch r.URL.Query().Get("offset") {
				case "0":
					return `{"status_code":0,"has_more":1,"cursor":10,"data":[
						{"aweme_info":{"aweme_id":"v1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}}
					]}`
				case "10":
					return `{"status_code":0,"has_more":1,"cursor":20,"data":[
						{"aweme_info":{"aweme_id":"v1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}}
					]}`
				default:
					return searchHeld
				}
			}
			return `{"status_code":0,"has_more":0,"cursor":10,"data":[
				{"aweme_info":{"aweme_id":"v1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}},
				{"aweme_info":{"aweme_id":"v2","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?2"]}}}}
			]}`
		})
		c.configDir = t.TempDir()
		c.replyCooldown = 5 * time.Minute
		c.nowFunc = func() time.Time { return now }
		c.login.Store(&login{cookie: "sessionid=s"})

		next := c.SearchGeneralElseVideos("猫")
		p1, err := next()
		if err != nil || len(p1) != 1 || p1[0].ID != "v1" {
			t.Fatalf("p1 = %v, %v", p1, err)
		}
		p2, err := next()
		if err != nil || len(p2) != 1 || p2[0].ID != "v2" {
			t.Fatalf("p2 fallback after duplicate page = %v, %v", p2, err)
		}
		if !c.generalBlocked() {
			t.Fatal("expected general endpoint to enter cooldown after verify_check")
		}
		// Saving new cookies clears cooldown so a newly logged-in account can use general search again.
		if err := c.SaveCookies([]Cookie{{Name: "sessionid", Value: "new-s"}}); err != nil {
			t.Fatal(err)
		}
		if c.generalBlocked() {
			t.Fatal("SaveCookies should clear general verify cooldown")
		}
		if len(*reqs) != 4 || (*reqs)[3].URL.Path != searchPath {
			t.Fatalf("unexpected request count/path: %d", len(*reqs))
		}
	})

	t.Run("SearchLive stops after bounded empty pages", func(t *testing.T) {
		calls := 0
		c, _ := fakeDouyin(func(r *http.Request) string {
			calls++
			// Ended room every page with has_more=1 would loop forever without an empty-page bound.
			return fmt.Sprintf(`{"status_code":0,"has_more":1,"cursor":%d,"data":[{"type":1,"lives":{"rawdata":"{\"id_str\":\"1\",\"status\":4}"}}]}`, calls*15)
		})
		c.login.Store(&login{cookie: "sessionid=s"})
		vs, err := c.SearchLive("无直播关键词")()
		if err != nil || len(vs) != 0 || calls != maxEmptySearchPages {
			t.Fatalf("empty live search: vs=%v err=%v calls=%d (want %d)", vs, err, calls, maxEmptySearchPages)
		}
	})

	t.Run("SearchUsers detects verify_check and need_login", func(t *testing.T) {
		c, _ := fakeDouyin(func(r *http.Request) string {
			return `{"status_code":0,"has_more":0,"user_list":[],"search_nil_info":{"search_nil_type":"verify_check"}}`
		})
		c.login.Store(&login{cookie: "sessionid=s"})
		if _, err := c.SearchUsers("猫"); !errors.Is(err, ErrVerify) {
			t.Fatalf("verify_check: got %v, want ErrVerify", err)
		}
		c2, _ := fakeDouyin(func(r *http.Request) string {
			return `{"status_code":2483,"user_list":[]}`
		})
		c2.login.Store(&login{cookie: "ttwid=t"})
		if _, err := c2.SearchUsers("猫"); !errors.Is(err, ErrNeedLogin) {
			t.Fatalf("status 2483: got %v, want ErrNeedLogin", err)
		}
	})
}

// #461: Notices keeps is_mark_read=0 while NoticesRead sends is_mark_read=1
// only on the first page and populates Notice.ID from nid_str / nid.
func TestNoticesReadMarksFirstPageOnlyAndDecodesID(t *testing.T) {
	c, reqs := fakeDouyin(func(r *http.Request) string {
		if r.URL.Query().Get("max_time") == "0" {
			return `{"status_code":0,"has_more":1,"max_time":1700000100,"notice_list_v2":[
				{"nid_str":"n-2","type":41,"create_time":1700000200,"aweme_id":"v2","digg":{"digg_type":1,"from_user":[{"sec_uid":"u1","nickname":"甲"}],"aweme":{"desc":"作品二"}}}
			]}`
		}
		return `{"status_code":0,"has_more":0,"max_time":1700000000,"notice_list_v2":[
			{"nid":101,"type":33,"create_time":1700000050,"follow":{"from_user":{"sec_uid":"u2","nickname":"乙"}}}
		]}`
	})
	c.login.Store(&login{cookie: "sessionid=s"})

	// Read-only Notices() always keeps is_mark_read=0.
	ns, err := c.Notices()()
	if err != nil || len(ns) != 1 || ns[0].ID != "n-2" {
		t.Fatalf("Notices: %+v, %v", ns, err)
	}
	if (*reqs)[0].URL.Query().Get("is_mark_read") != "0" {
		t.Fatalf("Notices sent is_mark_read=%q, want 0", (*reqs)[0].URL.Query().Get("is_mark_read"))
	}

	// NoticesRead() sends is_mark_read=1 on page 1 and is_mark_read=0 on page 2.
	*reqs = nil
	next := c.NoticesRead()
	p1, err := next()
	if err != nil || len(p1) != 1 || p1[0].ID != "n-2" {
		t.Fatalf("NoticesRead page 1: %+v, %v", p1, err)
	}
	p2, err := next()
	if err != nil || len(p2) != 1 || p2[0].ID != "101" {
		t.Fatalf("NoticesRead page 2: %+v, %v", p2, err)
	}
	if len(*reqs) != 2 || (*reqs)[0].URL.Query().Get("is_mark_read") != "1" || (*reqs)[1].URL.Query().Get("is_mark_read") != "0" {
		t.Fatalf("NoticesRead flags: p1=%q p2=%q", (*reqs)[0].URL.Query().Get("is_mark_read"), (*reqs)[1].URL.Query().Get("is_mark_read"))
	}
}

// #766: each notice carries its kind by Douyin's type, and a like folding
// several likers keeps them all.
func TestNoticesKindAndLikers(t *testing.T) {
	c, _ := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"has_more":0,"max_time":1,"notice_list_v2":[
			{"nid_str":"c","type":31,"create_time":5,"aweme_id":"v1","comment":{"comment_type":2,"comment":{"text":"回复内容","user":{"sec_uid":"u1","nickname":"甲"}}}},
			{"nid_str":"l","type":41,"create_time":4,"aweme_id":"v1","digg":{"digg_type":3,"from_user":[{"sec_uid":"u2","nickname":"乙"},{"sec_uid":"u3","nickname":"丙"},{"sec_uid":"u4","nickname":"丁"}],"comment":{"text":"我的评论"}}},
			{"nid_str":"f","type":33,"create_time":3,"follow":{"from_user":{"sec_uid":"u5","nickname":"戊"}}},
			{"nid_str":"x","type":45,"create_time":2}
		]}`
	})
	c.login.Store(&login{cookie: "sessionid=s"})
	ns, err := c.Notices()()
	if err != nil || len(ns) != 3 {
		t.Fatalf("Notices: %+v, %v", ns, err)
	}
	if ns[0].Kind != NoticeComment || ns[0].Action != "回复了你的评论" || ns[0].User.Name != "甲" {
		t.Fatalf("reply: %+v", ns[0])
	}
	if l := ns[1]; l.Kind != NoticeLike || l.Action != "赞了你的评论" || l.User.Name != "乙" || len(l.Others) != 2 || l.Others[0].ID != "u3" || l.Others[1].Name != "丁" {
		t.Fatalf("like: %+v", l)
	}
	if ns[2].Kind != NoticeFollow || ns[2].User.ID != "u5" {
		t.Fatalf("follow: %+v", ns[2])
	}
}

func TestPostsNewer(t *testing.T) {
	type mockPost struct {
		id     string
		sec    int64
		pinned bool
	}
	baseSec := int64(1790000000)
	// Build a realistic creator timeline: 2 pinned (old timestamps) +
	// 50 chronological posts spanning a 90-day empty gap, a 25-post dense burst
	// inside 1 day, and steady daily posts.
	pinned := []mockPost{
		{id: "pin1", sec: baseSec - 500*86400, pinned: true},
		{id: "pin2", sec: baseSec - 400*86400, pinned: true},
	}
	var chrono []mockPost // newest-first
	// Newest 10 steady daily posts
	for i := 0; i < 10; i++ {
		chrono = append(chrono, mockPost{id: fmt.Sprintf("n%02d", i), sec: baseSec - int64(i)*86400})
	}
	// Dense burst: 25 posts inside 1 day (30 minutes apart) after a 5-day gap
	burstTop := baseSec - 15*86400
	for i := 0; i < 25; i++ {
		chrono = append(chrono, mockPost{id: fmt.Sprintf("b%02d", i), sec: burstTop - int64(i)*1800})
	}
	// 90-day empty gap, then 15 older posts 2 days apart
	oldTop := burstTop - 90*86400
	for i := 0; i < 15; i++ {
		chrono = append(chrono, mockPost{id: fmt.Sprintf("o%02d", i), sec: oldTop - int64(i)*2*86400})
	}

	encodePost := func(p mockPost) string {
		top := 0
		if p.pinned {
			top = 1
		}
		return fmt.Sprintf(`{"aweme_id":%q,"desc":%q,"create_time":%d,"is_top":%d,"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?id=%s"]}}}`,
			p.id, p.id, p.sec, top, p.id)
	}

	servePosts := func(r *http.Request) string {
		q := r.URL.Query()
		var maxC, minC int64
		fmt.Sscan(q.Get("max_cursor"), &maxC)
		fmt.Sscan(q.Get("min_cursor"), &minC)
		var out []mockPost
		hasMore := 0
		if maxC == 0 {
			out = append(out, pinned...)
			lim := min(18, len(chrono))
			out = append(out, chrono[:lim]...)
			if len(chrono) > 18 {
				hasMore = 1
			}
		} else {
			maxSec := maxC / 1000
			minSec := minC / 1000
			var matched []mockPost
			for _, p := range chrono {
				if p.sec < maxSec && (minC == 0 || p.sec > minSec) {
					matched = append(matched, p)
				}
			}
			if len(matched) > 18 {
				out = matched[:18]
				hasMore = 1
			} else {
				out = matched
			}
		}
		var nextMax int64
		if len(out) > 0 {
			nextMax = out[len(out)-1].sec * 1000
		}
		var items []string
		for _, p := range out {
			items = append(items, encodePost(p))
		}
		return fmt.Sprintf(`{"status_code":0,"has_more":%d,"max_cursor":%d,"aweme_list":[%s]}`,
			hasMore, nextMax, strings.Join(items, ","))
	}

	t.Run("reconstructs full timeline across gap, burst, and pinned posts", func(t *testing.T) {
		c, _ := fakeDouyin(servePosts)
		c.login.Store(&login{cookie: "sessionid=s"})
		c.nowFunc = func() time.Time { return time.Unix(baseSec+3600, 0) }

		// Anchor at o05 (index 40 in chrono)
		anchor := chrono[40]
		olderPage, err := c.PostsFrom("au", anchor.sec*1000+1000)()
		if err != nil || len(olderPage) == 0 || olderPage[0].ID != anchor.id {
			t.Fatalf("PostsFrom: err=%v len=%d", err, len(olderPage))
		}
		hintSpan := olderPage[0].Created.UnixMilli() - olderPage[len(olderPage)-1].Created.UnixMilli()
		prev := c.PostsNewer("au", anchor.sec*1000, 0, hintSpan)

		got := olderPage
		steps := 0
		for {
			steps++
			if steps > 20 {
				t.Fatalf("too many upward pages (%d)", steps)
			}
			batch, more, err := prev()
			if err != nil {
				t.Fatalf("step %d: %v", steps, err)
			}
			got = append(batch, got...)
			if !more {
				break
			}
		}
		// Ground truth from pinned + chrono[0..end]
		var want []string
		for _, p := range pinned {
			want = append(want, p.id)
		}
		for _, p := range chrono {
			want = append(want, p.id)
		}
		var gotIDs []string
		for _, v := range got {
			gotIDs = append(gotIDs, v.ID)
		}
		if !slices.Equal(gotIDs, want) {
			t.Fatalf("reconstructed %d items, want %d:\n got=%v\nwant=%v", len(gotIDs), len(want), gotIDs, want)
		}
		// Subsequent call stays cleanly done.
		if vs, more, err := prev(); err != nil || more || len(vs) != 0 {
			t.Fatalf("after done: vs=%d more=%v err=%v", len(vs), more, err)
		}
	})

	t.Run("stops at ceilMs without fetching max_cursor=0 and MyPostsNewer drops strategy", func(t *testing.T) {
		c, reqs := fakeDouyin(servePosts)
		c.login.Store(&login{cookie: "sessionid=s"})
		c.nowFunc = func() time.Time { return time.Unix(baseSec+3600, 0) }

		anchor := chrono[40]
		ceil := chrono[17] // oldest item of page 1
		prev := c.MyPostsNewer("me", anchor.sec*1000, ceil.sec*1000, 10*86400*1000)

		var got []Video
		for {
			batch, more, err := prev()
			if err != nil {
				t.Fatal(err)
			}
			got = append(batch, got...)
			if !more {
				break
			}
		}
		for _, r := range *reqs {
			if r.URL.Query().Get("max_cursor") == "0" {
				t.Fatalf("unexpected max_cursor=0 request with ceilMs set: %s", r.URL.RawQuery)
			}
			if r.URL.Query().Has("publish_video_strategy_type") {
				t.Fatalf("MyPostsNewer sent publish_video_strategy_type: %s", r.URL.RawQuery)
			}
		}
		// Should cover chrono[17..39] inclusive of ceil (chrono[17]) and exclusive of anchor (chrono[40]).
		var want, gotIDs []string
		for _, p := range chrono[17:40] {
			want = append(want, p.id)
		}
		for _, v := range got {
			gotIDs = append(gotIDs, v.ID)
		}
		if !slices.Equal(gotIDs, want) {
			t.Fatalf("ceil range mismatch:\n got=%v\nwant=%v", gotIDs, want)
		}
	})
}

// TestSearchFilterQuery: 筛选 goes out as Douyin's own search page sent it
// (seen 2026-12-16): 综合 as one filter_selected, 视频 each row on its own
// key and without 内容形式; nothing picked asks for no filter (#858).
func TestSearchFilterQuery(t *testing.T) {
	general := func(f SearchFilter) url.Values {
		q, _ := url.ParseQuery(generalSearchQuery("猫", f, 0))
		return q
	}
	video := func(f SearchFilter) url.Values {
		q, _ := url.ParseQuery(searchQuery("猫", f, 0))
		return q
	}
	for _, q := range []url.Values{general(SearchFilter{}), video(SearchFilter{})} {
		if q.Get("is_filter_search") != "0" || q.Has("filter_selected") || q.Has("sort_type") {
			t.Fatalf("no filter: %v", q)
		}
	}
	f := SearchFilter{0, 3, 3, 2, 0} // 半年内, 5分钟以上, 最近看过
	if q := general(f); q.Get("is_filter_search") != "1" || q.Get("filter_selected") != `{"sort_type":"0","publish_time":"180","filter_duration":"5-10000","search_range":"1"}` {
		t.Fatalf("综合: %v", q)
	}
	f = SearchFilter{1, 2, 0, 1, 2} // 最新发布, 一周内, 关注的人, 图文
	if q := video(f); q.Get("is_filter_search") != "1" || q.Get("sort_type") != "2" || q.Get("publish_time") != "7" ||
		q.Get("filter_duration") != "" || q.Get("search_range") != "3" || q.Has("content_type") || q.Has("filter_selected") {
		t.Fatalf("视频: %v", q)
	}
	if q := video(SearchFilter{4: 2}); q.Get("is_filter_search") != "0" {
		t.Fatalf("视频 filtered by 内容形式 alone: %v", q)
	}
}

// The gateway's 403 on a login's own lists (an Android WebView sign-in without
// UIFID, #862) is asked of the page, which signs and sends its own cookies.
// Without a page the 403 stays an error.
func TestLikedGatewayForbiddenUsesPage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	n := 0
	forbidden := funcRT(func(*http.Request) (*http.Response, error) {
		n++
		return &http.Response{StatusCode: 403, Status: "403 Forbidden", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	c := &Client{http: &http.Client{Transport: forbidden}, signer: sign.New(ua), configDir: t.TempDir()}
	c.login.Store(&login{cookie: "sessionid=test", signedIn: true})
	if _, err := c.Liked("self")(); err == nil {
		t.Fatal("403 without a page: want an error")
	} else if _, ok := errors.AsType[*GatewayForbiddenError](err); !ok || !strings.Contains(err.Error(), "403 Forbidden") {
		t.Fatalf("403 without a page: %v", err)
	}
	w := &fakeWeb{replies: []string{reply(`{"status_code":0,"aweme_list":[{"aweme_id":"7","video":{"play_addr":{"url_list":["https://cdn/aweme/v1/play/7"]}}}],"max_cursor":1,"has_more":0}`)}}
	c.SetWeb(w)
	vs, err := c.Liked("self")()
	if err != nil || len(vs) != 1 || vs[0].ID != "7" || len(w.scripts) != 1 {
		t.Fatalf("403 with a page: %v %+v calls=%d", err, vs, len(w.scripts))
	}
	if !strings.Contains(w.scripts[0], "/aweme/v1/web/aweme/favorite/") {
		t.Fatalf("page asked for the wrong path: %q", w.scripts[0])
	}
}
