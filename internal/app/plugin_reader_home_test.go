package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"douyin/internal/fq"
	"douyin/internal/hub"
	"douyin/internal/plugin"
)

// fakeShelfPlugin is a reader plugin that signs in by QR code: weread.qq.com's
// home sections, and a QR that is confirmed on its second poll.
type fakeShelfPlugin struct {
	emptyPluginInstance
	mu       sync.Mutex
	polls    int
	signedIn bool
	lists    []string             // the full lists asked for
	reading  []plugin.CatalogCard // the "reading" list: what was read on any device
}

func (f *fakeShelfPlugin) BrowseCatalog(_ context.Context, q plugin.BrowseQuery) (plugin.BrowsePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if q.Query != "" && q.Filters["list"] == "" {
		return plugin.BrowsePage{Cards: []plugin.CatalogCard{{ID: "71", Title: "搜到的书 " + q.Query}}, Page: 1}, nil
	}
	f.lists = append(f.lists, q.Filters["list"])
	if q.Filters["list"] == "reading" {
		return plugin.BrowsePage{Cards: f.reading, Page: 1}, nil
	}
	return plugin.BrowsePage{Cards: []plugin.CatalogCard{{ID: "70", Title: "书单里的书 " + q.Filters["list"]}}, Page: 1}, nil
}

func (f *fakeShelfPlugin) HomeFeed(context.Context, string) (plugin.HomeFeed, error) {
	book := func(id, title string) plugin.CatalogCard {
		return plugin.CatalogCard{ID: id, Title: title, Actors: []string{"作者"}, Remarks: "322 人在读"}
	}
	var promo, cats []plugin.CatalogCard
	for i := range 20 {
		promo = append(promo, book(fmt.Sprint(100+i), fmt.Sprintf("猜你喜欢第%d本", i)))
		cats = append(cats, plugin.CatalogCard{ID: fmt.Sprintf("cat:%d", i), Title: fmt.Sprintf("分类%d", i), ContentKind: plugin.ContentKindList, Remarks: "100 本书籍"})
	}
	return plugin.HomeFeed{Sections: []plugin.FeedSection{
		{ID: "hot", Type: "chips", Title: "最近热搜", Cards: []plugin.CatalogCard{
			book("9", "瘸腿的先进去"), book("8", "悲惨世界（插图珍藏版）（全5册）"), book("7", "我以为这辈子完蛋了"),
			book("6", "农民自杀研究"), book("5", "有钱人和你想的不一样"), book("4", "这就是人性：胜者成事的人性规矩"),
		}},
		{ID: "promo", Type: "batch", Title: "猜你喜欢", Cards: promo},
		{ID: "rank_rising", Type: "ranking", Title: "飙升榜", Subtitle: "微信读书用户近期热读的出版书", More: "rank:rising", Cards: []plugin.CatalogCard{book("2", "这就是人性")}},
		{ID: "rank_newbook", Type: "ranking", Title: "新书榜", More: "rank:newbook", Cards: []plugin.CatalogCard{book("3", "农民自杀研究")}},
		{ID: "categories", Type: "tiles", Title: "分类", Cards: cats},
	}}, nil
}

func (f *fakeShelfPlugin) AuthStatus(context.Context) (plugin.AuthInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return plugin.AuthInfo{SignedIn: f.signedIn, Nickname: "读者"}, nil
}

func (f *fakeShelfPlugin) QRSessionStart(context.Context) (plugin.QRSessionStart, error) {
	return plugin.QRSessionStart{SessionID: "u1", QRURL: "https://weread.qq.com/web/confirm?uid=u1", ExpiresInSec: 55, PollIntervalSec: 1, Hint: "用微信扫一扫"}, nil
}

func (f *fakeShelfPlugin) QRSessionPoll(context.Context, string) (plugin.QRSessionPoll, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.polls++; f.polls < 2 {
		return plugin.QRSessionPoll{Status: "waiting", Message: "等待微信扫码确认…"}, nil
	}
	f.signedIn = true
	return plugin.QRSessionPoll{Status: "confirmed", Account: "读者"}, nil
}

// MyWXRead's desktop home reads like weread.qq.com (a centered search, hot
// searches, 大家都在看, rankings), and signing in is a QR code, not a paste.
func TestReaderPluginHomeAndQRSignIn(t *testing.T) {
	t.Parallel()
	env := newPluginTestEnv(t)
	reg := env.a.ensurePluginRegistry()
	m, ok := reg.Manifest("weread")
	if !ok {
		t.Fatal("builtin weread manifest missing")
	}
	fake := &fakeShelfPlugin{}
	reg.RegisterCustom(m, func(man plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
		fake.BaseInstance = plugin.BaseInstance{M: man, Hist: hist}
		return fake, nil
	})
	internPluginManifest(m)

	env.a.switchMode(parseModeWith("myweread", reg)) // the former built-in's saved name
	env.wait(t, "home", func() bool {
		p := env.a.activePlugin()
		return p != nil && p.id == "weread" && p.homeLoaded && p.authChecked && !p.authLoading
	})
	for _, text := range []string{"瘸腿的先进去", "猜你喜欢", "猜你喜欢第0本", "榜单", "飙升榜", "新书榜", "1  这就是人性", "分类0", "查看全部 · 20 个"} {
		if !env.tt.HasText(text) {
			t.Fatalf("home misses %q: %q", text, env.tt.Texts())
		}
	}
	// The hot searches keep to one line under the search field.
	first, _ := env.tt.Find("瘸腿的先进去")
	for _, title := range []string{"悲惨世界（插图珍藏版）（全5册）", "我以为这辈子完蛋了", "农民自杀研究", "有钱人和你想的不一样", "这就是人性：胜者成事的人性规矩"} {
		if r, ok := env.tt.Find(title); ok && r.Y != first.Y {
			t.Fatalf("hot search %q wrapped to another line: %+v vs %+v", title, r, first)
		}
	}
	// Signing in is the top bar's 登录, not a prompt on the home.
	if env.tt.HasText("扫码登录") || env.tt.HasText("登录后同步你的书架和阅读进度") {
		t.Fatalf("home carries a sign-in prompt: %q", env.tt.Texts())
	}
	p := env.a.activePlugin()
	if err := env.tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "QR shown", func() bool { return p.qr.bmp != nil })
	if !env.tt.HasText("用微信扫一扫") || env.tt.HasText("保存会话") {
		t.Fatalf("QR dialog: %q", env.tt.Texts())
	}
	env.wait(t, "signed in by QR", func() bool { return !p.authOpen && p.authInfo.SignedIn })

	env.wait(t, "home reloaded signed in", func() bool { return p.homeLoaded && !p.homeLoading })
	env.tt.SetSize(1400, 2400) // the whole home in view
	env.tt.Frame()

	// One row of 猜你喜欢 at a time, as the page is short: 换一批 brings the next.
	cols := 0
	for env.tt.HasText(fmt.Sprintf("猜你喜欢第%d本", cols)) {
		cols++
	}
	if cols < 3 || cols > 7 {
		t.Fatalf("猜你喜欢 shows %d covers, want one row: %q", cols, env.tt.Texts())
	}
	if err := env.tt.Click("换一批"); err != nil {
		t.Fatal(err)
	}
	env.tt.Frame()
	if env.tt.HasText("猜你喜欢第0本") || !env.tt.HasText(fmt.Sprintf("猜你喜欢第%d本", cols)) {
		t.Fatalf("换一批: %q", env.tt.Texts())
	}
	// 分类 shows three rows, the rest on 查看全部.
	if env.tt.HasText("分类19") {
		t.Fatalf("分类 shows all 20 before 查看全部: %q", env.tt.Texts())
	}
	if err := env.tt.Click("查看全部 · 20 个"); err != nil {
		t.Fatal(err)
	}
	env.tt.Frame()
	if !env.tt.HasText("分类19") {
		t.Fatalf("查看全部 left 分类 short: %q", env.tt.Texts())
	}

	// A ranking's 查看全部 and a category open their full lists.
	if err := env.tt.Click("查看全部"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "ranking list", func() bool { return env.tt.HasText("书单里的书 rank:rising") })
	if !env.tt.HasText("飙升榜") {
		t.Fatalf("list page title: %q", env.tt.Texts())
	}
	env.a.pluginEscape()
	env.wait(t, "home again", func() bool { return p.top() == nil })
	if err := env.tt.Click("分类3"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "category list", func() bool { return env.tt.HasText("书单里的书 cat:3") })

	// A search typed on a category's page searches, and Back returns to the category.
	env.a.pluginSearchFor(p, "人间草木")
	env.wait(t, "search results", func() bool { return env.tt.HasText("搜到的书 人间草木") })
	env.a.pluginEscape()
	env.wait(t, "category list again", func() bool { return env.tt.HasText("书单里的书 cat:3") })
}

// A plugin's Cookie import takes DevTools "Copy as cURL" as well as a header.
func TestPluginCookieFromInput(t *testing.T) {
	for in, want := range map[string]string{
		"wr_vid=1; wr_skey=abc": "wr_vid=1; wr_skey=abc",
		"curl 'https://weread.qq.com/web/user?userVid=1' \\\n  -H 'accept: application/json' \\\n  -b 'wr_vid=1; wr_skey=abc' \\\n  -H 'user-agent: x'": "wr_vid=1; wr_skey=abc",
		"curl 'https://x.example/' -H 'Cookie: a=1; b=2'": "a=1; b=2",
		"curl 'https://x.example/' -H 'accept: */*'":      "",
	} {
		if got := pluginCookieFromInput(in); got != want {
			t.Errorf("pluginCookieFromInput(%.40q) = %q, want %q", in, got, want)
		}
	}
}

// fakeBookPlugin is a reader plugin with one two-chapter book, last read
// (on another device) in chapter 2 at paragraph 40.
type fakeBookPlugin struct {
	fakeShelfPlugin
	saved    []plugin.ChapterProgress
	locked   bool      // every chapter a short preview behind a paywall
	picture  bool      // chapter 2 opens with a tall picture, then one line of text
	readAt   time.Time // when the record (chapter 2, paragraph 40) was written; zero for no time
	glyph    bool      // chapter 2 is a sentence with a rare character set as a picture
	glyphURL string
	signIn   bool // chapters only read after signing in
}

func (f *fakeBookPlugin) Detail(_ context.Context, id string) (plugin.WorkDetail, error) {
	return plugin.WorkDetail{Card: plugin.CatalogCard{ID: id, Title: "书名 " + id, Actors: []string{"作者 " + id}, PosterURL: "https://img.example/" + id + ".jpg"}}, nil
}

func (f *fakeBookPlugin) AllEpisodes(context.Context, string) ([]plugin.EpisodeItem, error) {
	return []plugin.EpisodeItem{{ID: "c1", Number: 1, Title: "第一章"}, {ID: "c2", Number: 2, Title: "第二章"}}, nil
}

func (f *fakeBookPlugin) ReadChapter(_ context.Context, bookID, itemID string) (plugin.ChapterContent, error) {
	f.mu.Lock()
	signedOut, readAt := f.signIn && !f.signedIn, f.readAt
	f.mu.Unlock()
	if signedOut {
		return plugin.ChapterContent{}, fmt.Errorf("请先登录微信读书（导入 Cookie）后再看这本书；未登录只能搜索")
	}
	if itemID == "" {
		itemID = "c2"
	}
	idx := map[string]int{"c1": 0, "c2": 1}[itemID]
	paras := make([]string, 120)
	for i := range paras {
		paras[i] = fmt.Sprintf("%s 第%d段，读书的人读到这里。", itemID, i)
	}
	ch := plugin.ChapterContent{BookID: bookID, ItemID: itemID, Title: "第" + strconv.Itoa(idx+1) + "章", Paragraphs: paras, Index: idx, Total: 2}
	if f.locked {
		ch.Paragraphs, ch.Locked, ch.Notice, ch.Paragraph = paras[:3], true, "这一章需要在微信读书里购买或开通会员后才能读", 0
	}
	if itemID == "c2" {
		ch.PrevID = "c1"
		if !f.locked {
			ch.Paragraph = 40
		}
		if !readAt.IsZero() && itemID == "c2" {
			ch.ProgressAt = readAt.UnixMilli()
		}
		if f.glyph {
			ch.Paragraphs, ch.Paragraph = []string{"来自山乡圪\uFFFC，谁没在野山野地里吃过饭呢？", "下一段。"}, 0
			ch.Images = []plugin.ChapterImage{{Index: 0, URL: cmp.Or(f.glyphURL, "https://img.example/leng.png"), Ratio: 1.143, Inline: true}}
		}
		if f.picture {
			ch.Paragraphs, ch.Paragraph = []string{"", "图后的文字"}, 0
			ch.Images = []plugin.ChapterImage{{Index: 0, URL: "https://img.example/p.jpg", Ratio: 1.441}}
		}
	} else {
		ch.NextID = "c2"
	}
	return ch, nil
}

func (f *fakeBookPlugin) Comments(_ context.Context, workID, _, _, _ string) (plugin.CommentsPage, error) {
	return plugin.CommentsPage{Comments: []plugin.CommentItem{{ID: "r1", Author: "读者", Text: workID + " 写得真好", TimeText: "推荐 · 2026-12-05"}}}, nil
}

func (f *fakeBookPlugin) SaveChapterProgress(_ context.Context, p plugin.ChapterProgress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, p)
	return nil
}

// A book that fails to open signed out offers 登录, and once the QR is
// confirmed the book opens instead of the page keeping the old failure.
func TestReaderPluginBookOpensAfterSigningIn(t *testing.T) {
	t.Parallel()
	env, p := newBookPluginEnv(t, &fakeBookPlugin{signIn: true})
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
	env.wait(t, "the sign-in failure", func() bool { return env.tt.HasText("未登录只能搜索") })
	if err := env.tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "the book in the reader", func() bool {
		return p.authInfo.SignedIn && env.a.fqHosted() && env.a.fq.reader.chapter != nil && env.a.fq.reader.bookID == "b1"
	})
	env.tt.Frame()
	if env.tt.HasText("未登录只能搜索") || !env.tt.HasText("c2 第40段，读书的人读到这里。") {
		t.Fatalf("after signing in: %q", env.tt.Texts())
	}
}

// A reader plugin's book opens in MyFanqie's reader on the plugin's page, at
// the plugin's record; leaving uploads the position to the plugin and keeps
// it locally, without the book turning up on MyFanqie's own lists.
func newBookPluginEnv(t *testing.T, fake *fakeBookPlugin) (*pluginTestEnv, *pluginApp) {
	t.Helper()
	env := newPluginTestEnv(t)
	fqDir := t.TempDir()
	env.a.newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.Dir = fqDir
		cfg.DisableOHG = true
		cfg.HTTPClient = &http.Client{Transport: fqOfflineRoundTripper{}}
		return fq.NewService(cfg)
	}
	reg := env.a.ensurePluginRegistry()
	m, _ := reg.Manifest("weread")
	reg.RegisterCustom(m, func(man plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
		fake.BaseInstance = plugin.BaseInstance{M: man, Hist: hist}
		return fake, nil
	})
	internPluginManifest(m)
	env.a.switchMode(pluginMode("weread"))
	env.wait(t, "home", func() bool { p := env.a.activePlugin(); return p != nil && p.homeLoaded })
	return env, env.a.activePlugin()
}

func TestReaderPluginBookOpensInFanqieReader(t *testing.T) {
	t.Parallel()
	fake := &fakeBookPlugin{}
	env, p := newBookPluginEnv(t, fake)

	// Watch history from before (chapter 1) does not decide where a book opens.
	p.hist.Put(plugin.HistoryEntry{VariantID: "b1", Title: "一本书", EpisodeID: "c1", EpisodeNum: 1})
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
	env.wait(t, "the book in MyFanqie's reader", func() bool {
		return env.a.fqHosted() && env.a.fq.reader.chapter != nil && env.a.fq.reader.pendingPara < 0
	})
	rd := &env.a.fq.reader
	if rd.sourceID != "plugin-weread" || rd.itemID != "c2" || rd.order != 2 || rd.currentParagraphIndex() < 35 {
		t.Fatalf("reader at %s %s order %d paragraph %d; want plugin-weread c2 order 2 near paragraph 40",
			rd.sourceID, rd.itemID, rd.order, rd.currentParagraphIndex())
	}
	if !env.tt.HasText("c2 第40段，读书的人读到这里。") {
		t.Fatalf("chapter text not shown: %q", env.tt.Texts())
	}
	// The badge names the plugin; 评论 opens the plugin's reviews of the book,
	// not MyFanqie's comments.
	if !env.tt.HasText("微信读书") || env.tt.HasText("plugin-weread") {
		t.Fatalf("reader chrome: %q", env.tt.Texts())
	}
	if err := env.tt.Click("评论"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "the book's reviews", func() bool { return env.tt.HasText("b1 写得真好") })
	if env.tt.HasText("仅内置番茄小说书源支持同步 App 评论") || env.tt.HasText("段评") {
		t.Fatalf("MyFanqie's comments pane: %q", env.tt.Texts())
	}
	env.a.fqReaderToggleComments()

	env.a.pluginEscape()
	env.wait(t, "back on the plugin's home", func() bool { return p.top() == nil && !env.a.pluginHostsReader(p) })
	env.wait(t, "progress uploaded", func() bool { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.saved) > 0 })
	if got := fake.saved[len(fake.saved)-1]; got.BookID != "b1" || got.ItemID != "c2" || got.Paragraph < 35 {
		t.Fatalf("uploaded %+v", got)
	}
	if it, ok := env.a.fq.shelfLookup("plugin-weread", "b1"); !ok || it.LastItemID != "c2" {
		t.Fatalf("local record %+v %v", it, ok)
	}
	for _, it := range env.a.fq.recent {
		if fq.IsExternalSource(it.SourceID) {
			t.Fatalf("MyFanqie's recents list the plugin's book: %+v", it)
		}
	}
}

// Reading a plugin's book leaves a history entry of the plugin's own, named
// and with its cover, and opening that entry from the history panel goes back
// to the plugin's reader, not MyFanqie's.
func TestReaderPluginBookHistoryOpensInPlugin(t *testing.T) {
	t.Parallel()
	env, p := newBookPluginEnv(t, &fakeBookPlugin{})
	env.a.hub, _ = hub.OpenLog("")
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书", Actors: []string{"某作者"}, PosterURL: "https://img.example/b1.jpg"})
	env.wait(t, "the book in the reader", func() bool { return env.a.fqHosted() && env.a.fq.reader.chapter != nil })
	if !env.tt.HasText("一本书") {
		t.Fatalf("the book's name is not in the reader's header: %q", env.tt.Texts())
	}
	env.a.pluginEscape()
	env.wait(t, "back on the plugin's home", func() bool { return p.top() == nil })

	it, ok := env.a.hub.Get(hub.Weread, "b1")
	if !ok || it.Title != "一本书" || it.Author != "某作者" || it.Cover != "https://img.example/b1.jpg" || it.Episode != 2 {
		t.Fatalf("history entry %+v %v", it, ok)
	}
	if hubItemSub(it) != "某作者 · 第 2 章" {
		t.Fatalf("history line %q", hubItemSub(it))
	}
	if _, ok := env.a.hub.Get(hub.Fanqie, "src:plugin-weread:b1"); ok {
		t.Fatal("the book is also in MyFanqie's history")
	}
	// The plugin's home: 继续阅读 has the book and the chapter it was left at.
	env.tt.Frame()
	if !env.tt.HasText("继续阅读") || !env.tt.HasText("某作者 · 读到 第2章") {
		t.Fatalf("home without 继续阅读: %q", env.tt.Texts())
	}

	env.a.switchMode(modeFanqie)
	env.a.hubOpenItem(it)
	env.wait(t, "reopened in the plugin's reader", func() bool {
		return env.a.mode == pluginMode("weread") && env.a.fqHosted() && env.a.fq.reader.bookID == "b1"
	})
}

// A chapter's picture takes its place in the page, in the single page and
// the two-page spread: the text after it starts a picture's height lower.
func TestReaderPluginChapterPicture(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{fqPageModePaged, fqPageModeDouble} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			env, p := newBookPluginEnv(t, &fakeBookPlugin{picture: true})
			env.tt.SetSize(1400, 900)
			env.a.fqPageMode = mode
			env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
			env.wait(t, "the chapter", func() bool { return env.a.fqHosted() && env.tt.HasText("图后的文字") })
			env.tt.Frame()
			rd := &env.a.fq.reader
			if mode == fqPageModeDouble {
				var imgH float32
				for _, b := range rd.bookLayout.pages[0].blocks {
					if b.kind == fqBookBlockParaSlice && b.paraIdx == 0 {
						imgH = b.imageH
					}
				}
				if imgH < 300 {
					t.Fatalf("picture laid out %.0f tall on the first page", imgH)
				}
				return
			}
			if gap := rd.paraY[1] - rd.paraY[0]; gap < 300 {
				t.Fatalf("text after the picture is %.0f below it", gap)
			}
		})
	}
}

// A book opens at the later of the plugin's record (reading on the web or
// the phone) and the one kept here, also within one chapter; this app's own
// upload, which reaches the plugin just after the local save, is not later.
func TestReaderPluginOpensAtTheLaterReading(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		readAt time.Duration // the plugin's record, from now
		near   int
	}{
		{"read on the phone since", 10 * time.Minute, 40},
		{"this app's own upload", 20 * time.Second, 10},
		{"read here since", -time.Hour, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeBookPlugin{readAt: time.Now().Add(tc.readAt)}
			env, p := newBookPluginEnv(t, fake)
			f := env.a.ensureFQ()
			if _, err := f.svc.SetProgress(fq.ShelfItem{SourceID: "plugin-weread", BookID: "b1", LastItemID: "c2", LastOrder: 2, ParagraphIndex: 10}); err != nil {
				t.Fatal(err)
			}
			f.reloadLocal()
			env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
			env.wait(t, "the book", func() bool { return env.a.fqHosted() && f.reader.chapter != nil && f.reader.pendingPara < 0 })
			if got := f.reader.currentParagraphIndex(); f.reader.itemID != "c2" || got < tc.near-5 || got > tc.near+5 {
				t.Fatalf("opened %s at paragraph %d, want near %d", f.reader.itemID, got, tc.near)
			}
		})
	}
}

// Back in the window after reading on the phone, the book open moves on to
// where it was read there.
func TestReaderPluginOpenBookFollowsThePhone(t *testing.T) {
	t.Parallel()
	fake := &fakeBookPlugin{readAt: time.Now().Add(-time.Hour)}
	env, p := newBookPluginEnv(t, fake)
	f := env.a.ensureFQ()
	if _, err := f.svc.SetProgress(fq.ShelfItem{SourceID: "plugin-weread", BookID: "b1", LastItemID: "c2", LastOrder: 2, ParagraphIndex: 10}); err != nil {
		t.Fatal(err)
	}
	f.reloadLocal()
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
	env.wait(t, "the book", func() bool { return env.a.fqHosted() && f.reader.chapter != nil && f.reader.pendingPara < 0 })
	if got := f.reader.currentParagraphIndex(); got > 15 {
		t.Fatalf("opened at paragraph %d, not the one kept here", got)
	}
	fake.mu.Lock()
	fake.readAt = time.Now().Add(10 * time.Minute)
	fake.mu.Unlock()
	env.a.cameBack()
	env.wait(t, "the phone's place", func() bool {
		got := f.reader.currentParagraphIndex()
		return f.reader.pendingPara < 0 && got >= 35 && got <= 45 && env.tt.HasText("已跳到其他设备读到的位置：第2章")
	})
}

// 继续阅读 catches up, the window focused again, with books read on the
// phone: one never read here, and one read here before, which keeps its
// title.
func TestReaderPluginReadingFollowsThePhone(t *testing.T) {
	t.Parallel()
	fake := &fakeBookPlugin{}
	fake.signedIn = true
	env, p := newBookPluginEnv(t, fake)
	env.wait(t, "the first reading sync", func() bool { return !p.readSync.loading && !p.readSync.at.IsZero() })
	now := time.Now()
	p.hist.Put(plugin.HistoryEntry{VariantID: "b1", Title: "一本书", EpisodeTitle: "第一章", UpdatedAt: now.Add(-time.Hour)})
	fake.mu.Lock()
	fake.reading = []plugin.CatalogCard{
		{ID: "phone", Title: "手机读的", Remarks: "已读 30%", ReadAt: now.UnixMilli()},
		{ID: "b1", Remarks: "已读 50%", ReadAt: now.Add(-10 * time.Minute).UnixMilli()},
	}
	fake.mu.Unlock()
	env.a.now = func() time.Time { return time.Now().Add(time.Minute) }
	env.a.cameBack()
	env.wait(t, "the phone's books", func() bool {
		env.tt.Frame()
		return env.tt.HasText("手机读的") && env.tt.HasText("一本书") && env.tt.HasText("已读 50%")
	})
}

// Reading uploads the place to the plugin when the page rests, as MyFanqie's
// books go up to Fanqie, not only on leaving the chapter.
func TestReaderPluginUploadsWhileReading(t *testing.T) {
	t.Parallel()
	fake := &fakeBookPlugin{}
	env, p := newBookPluginEnv(t, fake)
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
	f := env.a.fq
	env.wait(t, "the book", func() bool { return env.a.fqHosted() && f.reader.chapter != nil && f.reader.pendingPara < 0 })
	f.progressSync.idleDirty = true
	f.progressSync.idleMoveAt = time.Time{} // the page has rested longer than fqCloudProgressIdleDebounce
	env.wait(t, "the upload", func() bool { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.saved) == 1 })
	if got := fake.saved[0]; got.BookID != "b1" || got.ItemID != "c2" || got.Paragraph < 35 {
		t.Fatalf("uploaded %+v", got)
	}
	env.tt.Frame()
	if fake.mu.Lock(); len(fake.saved) != 1 {
		t.Fatalf("uploaded again without reading on: %d", len(fake.saved))
	}
	fake.mu.Unlock()
}

// 继续阅读 puts the books read here and the home's cards read elsewhere
// (ReadAt) together, latest first, one card per book.
func TestReaderPluginReadingSection(t *testing.T) {
	now := time.Now()
	entries := []plugin.HistoryEntry{
		{VariantID: "here", Title: "这里读的", EpisodeTitle: "第三章", UpdatedAt: now.Add(-time.Hour)},
		{VariantID: "both", Title: "两边都读", EpisodeTitle: "第一章", UpdatedAt: now.Add(-3 * time.Hour)},
	}
	home := []plugin.FeedSection{{ID: "shelf", Cards: []plugin.CatalogCard{
		{ID: "both", Title: "两边都读", Remarks: "已读 40%", ReadAt: now.Add(-2 * time.Hour).UnixMilli()},
		{ID: "phone", Title: "手机读的", Remarks: "已读 10%", ReadAt: now.UnixMilli()},
		{ID: "unread", Title: "没读的"},
	}}}
	var got []string
	for _, c := range pluginReadingSection(entries, home, nil).Cards {
		got = append(got, c.Title+"|"+c.Remarks)
	}
	if want := []string{"手机读的|已读 10%", "这里读的|读到 第三章", "两边都读|已读 40%"}; !slices.Equal(got, want) {
		t.Fatalf("继续阅读 = %q, want %q", got, want)
	}
}

// 继续阅读 shows every book read here, each named and with its cover:
// books read before the app kept that list (only MyFanqie's store has
// them), records written without a cover, and a book opened from a card
// without one.
func TestReaderPluginReadingTilesComplete(t *testing.T) {
	t.Parallel()
	env, p := newBookPluginEnv(t, &fakeBookPlugin{})
	if _, err := env.a.ensureFQ().svc.SetProgress(fq.ShelfItem{SourceID: "plugin-weread", BookID: "old", LastItemID: "c1", LastTitle: "第一章"}); err != nil {
		t.Fatal(err)
	}
	p.hist.Put(plugin.HistoryEntry{VariantID: "bare", Title: "没封面的书", EpisodeTitle: "第二章"})
	p.readingFilled = false // the next session
	env.a.pluginLoadHomeFor(p, false)
	complete := func(id string) bool {
		e, ok := p.hist.Get(id)
		return ok && e.Title != "" && e.PosterURL == "https://img.example/"+id+".jpg"
	}
	env.wait(t, "records completed", func() bool { return complete("old") && complete("bare") })
	env.tt.Frame()
	for _, text := range []string{"书名 old", "作者 old · 读到 第一章", "没封面的书"} {
		if !env.tt.HasText(text) {
			t.Fatalf("继续阅读 misses %q: %q", text, env.tt.Texts())
		}
	}

	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "plain"})
	env.wait(t, "the book in the reader", func() bool { return env.a.fqHosted() && env.a.fq.reader.chapter != nil })
	env.a.pluginEscape()
	env.wait(t, "home", func() bool { return p.top() == nil })
	if !complete("plain") {
		e, _ := p.hist.Get("plain")
		t.Fatalf("record of a book opened without a cover: %+v", e)
	}
}

// A rare character the book sets as a picture stays in its sentence, a
// character wide, in the single page and the two-page spread; it is not a
// picture paragraph of its own.
func TestReaderPluginInlineGlyph(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{fqPageModePaged, fqPageModeDouble} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			env, p := newBookPluginEnv(t, &fakeBookPlugin{glyph: true})
			env.tt.SetSize(1400, 900)
			env.a.fqPageMode = mode
			env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
			env.wait(t, "the chapter", func() bool { return env.a.fqHosted() && env.tt.HasText("下一段。") })
			env.tt.Frame()
			rd := &env.a.fq.reader
			if !env.tt.HasText("来自山乡圪\u3000，谁没在野山野地里吃过饭呢？") {
				t.Fatalf("sentence not shown with the character's place: %q", env.tt.Texts())
			}
			if len(rd.chapter.Images) != 0 || len(rd.inlineAt[0]) != 1 || rd.inlineAt[0][0] != len("来自山乡圪") {
				t.Fatalf("pictures %v, inline at %v", rd.chapter.Images, rd.inlineAt)
			}
			if mode == fqPageModePaged {
				if gap := rd.paraY[1] - rd.paraY[0]; gap > 120 {
					t.Fatalf("the sentence is %.0f tall, a picture's height", gap)
				}
			}
		})
	}
}

// A locked chapter in the two-page spread: its card says the plugin's reason
// and signs in to the plugin, and 重新加载 on the left page, which replaces
// the chapter while the spread is drawn, does not take the window down.
func TestReaderPluginLockedChapterInDualSpread(t *testing.T) {
	t.Parallel()
	env, p := newBookPluginEnv(t, &fakeBookPlugin{locked: true})
	env.tt.SetSize(1400, 900)
	env.a.fqPageMode = fqPageModeDouble
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "b1", Title: "一本书"})
	env.wait(t, "the locked chapter", func() bool {
		return env.a.fqHosted() && env.a.fq.reader.chapter != nil && env.tt.HasText("重新加载")
	})
	env.tt.Frame()
	if !env.tt.HasText("这一章需要在微信读书里购买或开通会员后才能读") || env.tt.HasText("登录网页账号") || env.tt.HasText("配置外部解析 / 书源") {
		t.Fatalf("locked card: %q", env.tt.Texts())
	}
	if !env.tt.HasText("本章完") {
		t.Fatalf("want the spread's right page (本章完) drawn after the card: %q", env.tt.Texts())
	}
	if err := env.tt.Click("重新加载"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "reloaded", func() bool { return env.a.fq.reader.chapter != nil && env.tt.HasText("重新加载") })
}
