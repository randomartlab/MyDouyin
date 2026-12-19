package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/media"
	"douyin/internal/plugin"
)

// xhsCommentHarness is the 小红书 plugin as built in, its site a local
// server: three video notes, each with comments of its own, and a record of
// the comment pages and streams asked for.
type xhsCommentHarness struct {
	env    *pluginTestEnv
	a      *app
	p      *pluginApp
	ids    map[string]string // short name -> note ID
	mu     sync.Mutex
	asked  map[string]int // short name -> comment pages asked for
	opened []media.StreamOptions
	videos []*fakePluginClockVideo
}

var xhsHarnessComments = map[string]string{
	"a": `[
		{"id":"a1","content":"第一条热评[笑哭R]","like_count":"120","user_info":{"nickname":"甲"}},
		{"id":"a2","content":"置顶说明","sticky":true,"like_count":"3","user_info":{"nickname":"作者"}},
		{"id":"a3","content":"这一条评论写得实在是太长太长了，一句话里塞了远远超过四十个字，飞在画面上只会挡住视频，所以不上弹幕","like_count":"999"},
		{"id":"a4","content":"第一条热评","like_count":"7"},
		{"id":"a6","content":"[赞R][赞R]","like_count":"500"},
		{"id":"a7","content":"楼主","like_count":"1","sub_comments":[{"id":"a5","content":"楼中楼\n也上弹幕","like_count":"50"}]}
	]`,
	"b": `[{"id":"b1","content":"B 视频的评论","like_count":"9"}]`,
	"c": `[{"id":"c1","content":"C 视频的评论","like_count":"2"}]`,
}

func newXHSCommentHarness(t *testing.T) *xhsCommentHarness {
	t.Helper()
	h := &xhsCommentHarness{
		ids:   map[string]string{"a": "6b240001000000000000000a", "b": "6b240001000000000000000b", "c": "6b240001000000000000000c"},
		asked: map[string]int{},
	}
	names := map[string]string{}
	for n, id := range h.ids {
		names[id] = n
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v2/comment/page":
			n := names[r.URL.Query().Get("note_id")]
			h.mu.Lock()
			h.asked[n]++
			h.mu.Unlock()
			fmt.Fprintf(w, `{"code":0,"success":true,"data":{"comments":%s,"has_more":false}}`, cmp.Or(xhsHarnessComments[n], "[]"))
		case "/api/sns/web/v1/feed":
			body, _ := io.ReadAll(r.Body)
			n := ""
			for id, name := range names {
				if strings.Contains(string(body), id) {
					n = name
				}
			}
			fmt.Fprintf(w, `{"code":0,"success":true,"data":{"items":[{"note_card":{"type":"video","title":"%[1]s","video":{"media":{"stream":{"EF4":[
			{"height":720,"audio_codec":"aac","master_url":"https://cdn/%[1]s/720.mp4"},
			{"height":1080,"audio_codec":"aac","master_url":"https://cdn/%[1]s/1080.mp4"}
			]}}}}}]}}`, n)
		default:
			io.WriteString(w, `{"code":0,"success":true,"data":{}}`)
		}
	}))
	t.Cleanup(srv.Close)
	h.env = newPluginTestEnv(t)
	h.a = h.env.a
	reg := h.a.ensurePluginRegistry()
	bundle, ok := plugin.BuiltinBundle("xhs")
	if !ok {
		t.Fatal("missing XHS seed")
	}
	if _, err := reg.Install(bundle); err != nil {
		t.Fatal(err)
	}
	inst, err := reg.NewInstance("xhs", plugin.RuntimeConfig{BaseURL: srv.URL, ProfileDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inst.Close() })
	// The app opens its plugins from the registry as it draws them: this one.
	reg.RegisterCustom(inst.Manifest(), func(plugin.Manifest, plugin.RuntimeConfig, *plugin.HistoryStore) (plugin.Instance, error) {
		return inst, nil
	})
	h.p = newPluginApp("xhs", inst.Manifest(), inst, inst.History(), "")
	if !h.p.hasCap(plugin.CapComments) || h.p.hasCap(plugin.CapDanmaku) {
		t.Fatalf("小红书 caps %v: want comments without danmaku", inst.Manifest().Capabilities)
	}
	h.a.plugins = map[string]*pluginApp{"xhs": h.p}
	h.a.mode = h.p.mode()
	h.a.openPluginStream = func(_ context.Context, _ string, opts media.StreamOptions, _ bool) (players, error) {
		vp := newFakePluginClockVideo(time.Minute)
		h.mu.Lock()
		h.opened = append(h.opened, opts)
		h.videos = append(h.videos, vp)
		h.mu.Unlock()
		return players{vp: vp}, nil
	}
	h.p.wf.seq = &pluginCardList{items: []plugin.CatalogCard{{ID: "xhs:" + h.ids["a"]}, {ID: "xhs:" + h.ids["b"]}, {ID: "xhs:" + h.ids["c"]}}}
	return h
}

func (h *xhsCommentHarness) card(n string) plugin.CatalogCard {
	return plugin.CatalogCard{ID: "xhs:" + h.ids[n]}
}

func (h *xhsCommentHarness) comments(n string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked[n]
}

// open opens note n, or steps to it from the one playing, and waits for its
// video to play.
func (h *xhsCommentHarness) open(t *testing.T, n string) *pluginPlayer {
	t.Helper()
	before := h.p.player
	if before == nil {
		h.a.pluginOpenCardFor(h.p, h.card(n))
	} else {
		h.a.pluginNoteStep(h.p, before.card.ID, 1)
	}
	h.env.wait(t, "note "+n+" playing", func() bool {
		pl := h.p.player
		return pl != nil && pl != before && pl.card.ID == "xhs:"+h.ids[n] && pl.pl.vp != nil && !pl.loading
	})
	return h.p.player
}

func bulletTexts(bs []dmBullet) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.Text
	}
	return out
}

func pluginFlyingTexts(fl []dmFlying) []string {
	var out []string
	for _, f := range fl {
		out = append(out, f.d.Text)
	}
	return out
}

// A 小红书 video note, which has comments and no bullet comments of its
// own, flies its hot comments over the picture: the pinned and the most liked
// first, spread over the video, emoji names, repeats and long ones left out.
// The 弹 switch shows on its bar and B turns them off; the next note flies
// its own alone; with them off nothing flies and the comments are asked for
// once, for the pane beside the video, as with them on.
func TestPluginXHSCommentDanmaku(t *testing.T) {
	h := newXHSCommentHarness(t)
	a, p, env := h.a, h.p, h.env

	pl := h.open(t, "a")
	env.wait(t, "a's comments as bullet comments", func() bool { return pl.dmLoaded })
	want := []string{"置顶说明", "第一条热评", "楼中楼 也上弹幕", "楼主"}
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, want) {
		t.Fatalf("bullets %q, want %q", got, want)
	}
	for i, b := range pl.danmaku {
		if wantAt := commentDMLead + (time.Minute-commentDMLead-commentDMTail)*time.Duration(i)/3; b.At != wantAt {
			t.Fatalf("bullet %d at %v, want %v", i, b.At, wantAt)
		}
	}
	vp := pl.pl.vp.(*fakePluginClockVideo)
	vp.setPos(3 * time.Second)
	if got, _ := a.pluginFly(p, pl, 1280, 400, 0, dmPointer{}); !slices.Equal(pluginFlyingTexts(got), want[:1]) {
		t.Fatalf("flying at 3s: %q, want %q", pluginFlyingTexts(got), want[:1])
	}

	// The line switches, the same video and its comments go on.
	other := slices.IndexFunc(pl.lines, func(l plugin.LineOption) bool { return !pluginIsLineActive(pl, l) })
	if other < 0 {
		t.Fatalf("no other line in %v", pl.lines)
	}
	a.pluginSelectLine(p, pl, pl.lines[other])
	env.wait(t, "line switched", func() bool { return !pl.loading && pl.pl.vp != nil && pl.pl.vp != vp })
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, want) {
		t.Fatalf("after the line switch: %q, want %q", got, want)
	}
	if n := h.comments("a"); n != 1 {
		t.Fatalf("a's comments asked %d times, want once for the pane and the bullet comments", n)
	}

	// The bar shows 弹, on; B turns it off.
	a.pluginTogglePlayFor(p)
	env.wait(t, "controls", func() bool { _, ok := env.tt.Find("关闭弹幕"); return ok })
	env.tt.Key(0, ui.KeyB)
	env.tt.Frame()
	if !a.dmHidden(p.mode()) || !env.tt.HasText("已关闭弹幕") {
		t.Fatalf("B over the note: hidden %v, texts %q", a.dmHidden(p.mode()), env.tt.Texts())
	}
	if _, ok := env.tt.Find("开启弹幕"); !ok {
		t.Fatalf("弹 switch not off: %q", env.tt.Texts())
	}
	env.tt.Key(0, ui.KeyB)
	env.tt.Frame()
	if a.dmHidden(p.mode()) {
		t.Fatal("B again did not turn the bullet comments back on")
	}

	// The next note flies its own comments, none of a's.
	pl = h.open(t, "b")
	env.wait(t, "b's comments as bullet comments", func() bool { return pl.dmLoaded })
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, []string{"B 视频的评论"}) {
		t.Fatalf("b's bullets %q", got)
	}
	pl.pl.vp.(*fakePluginClockVideo).setPos(3 * time.Second)
	if got, _ := a.pluginFly(p, pl, 1280, 400, 0, dmPointer{}); !slices.Equal(pluginFlyingTexts(got), []string{"B 视频的评论"}) {
		t.Fatalf("flying over b: %q", pluginFlyingTexts(got))
	}
	if n := h.comments("b"); n != 1 {
		t.Fatalf("b's comments asked %d times", n)
	}

	// Off, the next note makes no bullet comments and asks no more.
	a.toggleDanmaku(p.mode())
	pl = h.open(t, "c")
	env.wait(t, "c's comment pane", func() bool { return pl.comments != nil && pl.comments.loaded })
	for range 10 {
		env.tt.Frame()
	}
	if pl.dmLoaded || len(pl.danmaku) != 0 {
		t.Fatalf("bullet comments made while off: %q", bulletTexts(pl.danmaku))
	}
	if n := h.comments("c"); n != 1 {
		t.Fatalf("c's comments asked %d times with bullet comments off, want once for the pane", n)
	}
	a.toggleDanmaku(p.mode())
	env.wait(t, "c's bullet comments once on", func() bool { return pl.dmLoaded })
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, []string{"C 视频的评论"}) || h.comments("c") != 1 {
		t.Fatalf("c on: bullets %q, asked %d", got, h.comments("c"))
	}

	// Back to the list: the player and its bullet comments go.
	a.pluginPopFor(p)
	env.tt.Frame()
	if p.player != nil {
		t.Fatal("player kept after going back")
	}
}

// A plugin with comments and episodes, its pane in the drawer, makes the
// bullet comments again for each episode; with them off it asks for no
// comments the drawer does not show.
func TestPluginCommentDanmakuEpisodesAndNoRequestWhenOff(t *testing.T) {
	env := newPluginTestEnv(t)
	a := env.a
	cm := &countingCommenter{fakeDPPlugin: env.dp}
	reg := a.ensurePluginRegistry()
	man, _ := reg.Manifest("dongpian")
	man.Capabilities = slices.DeleteFunc(slices.Clone(man.Capabilities), func(c string) bool { return c == plugin.CapDanmaku })
	man.Capabilities = append(man.Capabilities, plugin.CapComments)
	reg.RegisterCustom(man, func(m plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
		env.dp.BaseInstance = plugin.BaseInstance{M: m, Hist: hist}
		return cm, nil
	})
	internPluginManifest(man)

	a.dmOff = true
	a.switchMode(pluginMode("dongpian"))
	p := a.ensurePlugin("dongpian")
	a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "av_fanren_s1", Title: "凡人修仙传"})
	p.player.drawerOpen, p.player.drawerInit = false, true // the drawer's pane would ask for the comments
	env.wait(t, "episode playing", func() bool {
		return p.player != nil && p.player.pl.vp != nil && !p.player.loading && len(p.player.episodes) > 1
	})
	pl := p.player
	for range 10 {
		env.tt.Frame()
	}
	if cm.calls() != 0 || pl.dmLoaded {
		t.Fatalf("off: comments asked %d times, bullets made %v", cm.calls(), pl.dmLoaded)
	}
	if !env.tt.HasText("弹 关") {
		t.Fatalf("no 弹 switch for a plugin with comments: %q", env.tt.Texts())
	}

	a.dmOff = false
	env.wait(t, "bullet comments", func() bool { return pl.dmLoaded })
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, []string{"正片好评"}) || cm.calls() != 1 {
		t.Fatalf("bullets %q, asked %d", got, cm.calls())
	}
	a.pluginPlayEpisodeFor(p, 1)
	if pl.dmLoaded || len(pl.danmaku) != 0 {
		t.Fatalf("episode 2 kept episode 1's bullet comments: %q", bulletTexts(pl.danmaku))
	}
	env.wait(t, "episode 2's bullet comments", func() bool { return pl.pl.vp != nil && pl.dmLoaded })
	if got := bulletTexts(pl.danmaku); !slices.Equal(got, []string{"正片好评"}) || cm.calls() != 1 {
		t.Fatalf("episode 2: bullets %q, asked %d", got, cm.calls())
	}
}

type countingCommenter struct {
	*fakeDPPlugin
	mu sync.Mutex
	n  int
}

func (c *countingCommenter) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (c *countingCommenter) Comments(_ context.Context, _, _, _, _ string) (plugin.CommentsPage, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return plugin.CommentsPage{Comments: []plugin.CommentItem{{ID: "c1", Text: "正片好评", LikeCount: 3}}}, nil
}

func TestCommentBullets(t *testing.T) {
	t.Parallel()
	var items []plugin.CommentItem
	for i := range 50 {
		items = append(items, plugin.CommentItem{Text: fmt.Sprintf("评论%d", i), LikeCount: int64(i)})
	}
	bs := commentBullets(items, 20*time.Second)
	// 15.5 s of room, a bullet every 1.5 s at most: 11, 1.55 s apart.
	if len(bs) != 11 || bs[0].Text != "评论49" || bs[10].Text != "评论39" || bs[0].At != commentDMLead {
		t.Fatalf("20 s video: %d bullets %q", len(bs), bulletTexts(bs))
	}
	for i := 1; i < len(bs); i++ {
		if gap := bs[i].At - bs[i-1].At; gap < commentDMGap || bs[i].At > 20*time.Second-commentDMTail {
			t.Fatalf("bullet %d at %v, %v after the one before", i, bs[i].At, gap)
		}
	}
	if bs := commentBullets(items, 0); bs != nil {
		t.Fatalf("no length: %q", bulletTexts(bs))
	}
	if bs := commentBullets(items[:1], 2*time.Second); len(bs) != 1 || bs[0].At != time.Second {
		t.Fatalf("2 s video, its one bullet halfway: %v", bs)
	}
	for in, want := range map[string]string{
		"好看#旅行[话题]#[微笑R]": "好看#旅行",
		"  两行\n\t评论 ":     "两行 评论",
		"[哭惹R]":           "",
		"……":              "",
	} {
		if got := commentDanmakuText(in); got != want {
			t.Errorf("commentDanmakuText(%q) = %q, want %q", in, got, want)
		}
	}
}
