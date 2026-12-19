package app

import (
	"errors"
	"log"
	"net/url"
	"strings"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
	"douyin/internal/tiktok"
)

type platformSnapshot struct {
	pages    []*page
	stacks   map[*page][]*page
	me       dy.User
	signedIn bool
	mine     map[string]*page
	mineTab  string
}

// isTikTok tells whether TikTok's state is the live one: only in MyTikTok.
// Elsewhere Douyin's is, which MyHongguo leaves untouched under it.
func (a *app) isTikTok() bool {
	return a.mode == modeTikTok
}

func (a *app) ensureTikTokClient() *tiktok.Client {
	if a.tt != nil {
		return a.tt
	}
	c, err := tiktok.New()
	if err != nil {
		log.Printf("tiktok: init: %v", err)
		a.toast = "TikTok 初始化失败：" + err.Error()
		if c == nil {
			return nil
		}
	}
	a.ttWeb.a = a
	c.SetWeb(&a.ttWeb)
	if a.proxyURL != "" {
		_ = c.SetProxy(a.proxyURL)
	}
	if a.ttRegion != "" {
		c.SetRegion(a.ttRegion, regionDefaultLang(a.ttRegion))
	}
	a.tt = c
	a.ttFeed = &page{title: "For You", next: c.Feed}
	a.ttFollow = &page{title: "关注", next: c.FollowFeed(), grid: true, restart: c.FollowFeed}
	a.ttLive = &page{title: "直播", next: c.LiveRooms(), grid: true, liveOnly: true, restart: c.LiveRooms, covers: liveCovers}
	return c
}

func regionDefaultLang(region string) string {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "JP":
		return "ja-JP"
	case "KR":
		return "ko-KR"
	case "TW", "HK":
		return "zh-Hant"
	case "SG":
		return "zh-Hans"
	default:
		return "en"
	}
}

// applyProxySetting sets the shared overseas proxy for TikTok, YouTube and
// MyLive's overseas platforms; "" auto-detects the system proxy
// (internal/netproxy).
func (a *app) applyProxySetting(raw string) error {
	trimmed := strings.TrimSpace(raw)
	upstream, err := tiktok.ParseProxy(trimmed)
	if err != nil {
		return err
	}
	if a.tt != nil {
		if err := a.tt.SetProxy(trimmed); err != nil {
			return err
		}
	}
	if a.yt != nil && a.yt.svc != nil {
		if err := a.yt.svc.SetProxy(trimmed); err != nil {
			return err
		}
	}
	if a.ml != nil {
		if err := a.ml.overseasProxy.Set(trimmed); err != nil {
			return err
		}
	}
	if a.tv != nil && a.tv.svc != nil {
		if sp, ok := a.tv.svc.(interface{ SetProxy(string) error }); ok {
			if err := sp.SetProxy(trimmed); err != nil {
				return err
			}
		}
	}
	if a.pluginReg != nil {
		if err := a.pluginReg.SetProxy(trimmed); err != nil {
			return err
		}
	}
	for _, p := range a.plugins {
		if p != nil {
			p.proxyURL = trimmed
			p.initImages(a)
		}
	}
	if a.proxyURL != trimmed {
		a.changeWebProxy(upstream)
	}
	a.proxyURL = trimmed
	a.proxyDraft = trimmed
	return nil
}

func (a *app) applyTikTokRegion(region string) {
	region = strings.ToUpper(strings.TrimSpace(region))
	if region == "" {
		region = "US"
	}
	changed := a.ttRegion != "" && a.ttRegion != region
	a.ttRegion = region
	if a.tt != nil {
		a.tt.SetRegion(region, regionDefaultLang(region))
	}
	if changed && a.ttWeb.v != nil && !a.ttWeb.layout {
		a.ttWeb.destroy()
	}
}

// videoOptions is how the player fetches v: TikTok's with its headers and
// through its proxy, Douyin's as before.
func (a *app) videoOptions(v dy.Video) media.StreamOptions {
	return a.videoOptionsFunc()(v)
}

// videoOptionsFunc is videoOptions for the platform playing now, to call
// later off the UI thread, where a mode switch writes a.mode and a.tt.
// TikTok's headers are read when it is called, after a refresh's cookies.
func (a *app) videoOptionsFunc() func(dy.Video) media.StreamOptions {
	if tt := a.tt; a.isTikTok() && tt != nil {
		return func(v dy.Video) media.StreamOptions {
			return media.StreamOptions{Headers: tt.MediaHeaders(v), Client: tt.MediaClient()}
		}
	}
	return func(dy.Video) media.StreamOptions { return media.StreamOptions{Headers: videoHeaders} }
}

// videoRefetch is how a video of the platform playing is fetched again once
// its signed address stopped working: Douyin's detail, or TikTok's with the
// WebView's cookies taken first, for a new tt_chain_token (#1063). Nil for a
// local file and a platform without one.
func (a *app) videoRefetch(v dy.Video) func(id string) (dy.Video, error) {
	switch {
	case isLocalVideo(v):
		return nil
	case a.mode == modeDouyin && a.c != nil:
		return a.c.Video
	case a.mode == modeTikTok && a.tt != nil:
		tt := a.tt
		return func(id string) (dy.Video, error) {
			tt.SyncCookies()
			return tt.Video(id)
		}
	}
	return nil
}

// liveOptions is videoOptions for a live room's stream.
func (a *app) liveOptions() media.StreamOptions {
	opts := media.StreamOptions{Headers: liveHeaders}
	if a.isTikTok() && a.tt != nil {
		opts.Client = a.tt.MediaClient()
	}
	return opts
}

// fetchImage routes cover/avatar downloads to the matching platform client so
// TikTok CDN images use the configured proxy, Referer, and cookies.
func (a *app) fetchImage(u string) ([]byte, error) {
	if strings.Contains(u, "tiktok") || (a.isTikTok() && a.tt != nil) {
		if c := a.tt; c != nil {
			return c.Image(u)
		}
	}
	if a.c != nil {
		return a.c.Image(u)
	}
	return nil, errors.New("image client unavailable")
}

// imageFailed tells, once a run, why a TikTok cover or avatar did not load:
// they come from abroad, and a grey grid alone says nothing of why.
func (a *app) imageFailed(err error) {
	if !a.isTikTok() || a.imgFailShown {
		return
	}
	a.imgFailShown = true
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		err = ue.Err // the address is long and says nothing
	}
	a.toast = "TikTok 图片没加载出来：" + err.Error()
}

// openActiveLogin launches the login flow for the currently active platform.
func (a *app) openActiveLogin() {
	if a.isTikTok() {
		a.openTikTokLogin()
		return
	}
	a.openLogin()
}

// buildTikTokMine constructs the "我的" tabs supported on TikTok (作品 / 喜欢 / 收藏).
func (a *app) buildTikTokMine(me dy.User) map[string]*page {
	if a.tt == nil || me.ID == "" {
		return nil
	}
	list := func(title string, from func() dy.Pager[dy.Video]) *page {
		return &page{title: title, next: from(), grid: true, restart: from, covers: portraitCovers}
	}
	posts := list("作品", func() dy.Pager[dy.Video] { return a.tt.Posts(me.ID) })
	posts.authorID = me.ID
	return map[string]*page{
		"作品": posts,
		"喜欢": list("喜欢", func() dy.Pager[dy.Video] { return a.tt.Liked(me.ID) }),
		"收藏": list("收藏", a.tt.Collected),
	}
}

// startTikTokLogin automatically restores a saved TikTok session from either
// persisted TikTok cookies or the shared WebView cookie store, then loads the account.
func (a *app) startTikTokLogin() {
	tt := a.tt
	if tt == nil {
		return
	}
	if tt.HasSession() {
		if a.isTikTok() {
			a.signedIn = true
		} else if a.ttSnap != nil {
			a.ttSnap.signedIn = true
		}
		a.loadTikTokAccount()
		return
	}
	// Check whether WebView2/WebKit already has a persisted TikTok session cookie.
	go func() {
		cs, err := a.ttWeb.Cookies()
		if err != nil || !tiktok.LoggedIn(cs) {
			return
		}
		if err := tt.SaveCookies(cs); err != nil {
			log.Printf("tiktok: save restored cookies: %v", err)
			a.post(func() {
				a.toast = "保存 Cookie 失败：" + err.Error()
			})
			return
		}
		a.post(func() {
			if a.isTikTok() {
				a.signedIn = true
			} else if a.ttSnap != nil {
				a.ttSnap.signedIn = true
			}
			a.loadTikTokAccount()
		})
	}()
}

// withTikTokProfile fills in me, as TikTok's passport has it, from its
// profile: name, picture, signature and counts. By handle, so a failed
// /api/user/detail/ can fall back to the profile page.
func withTikTokProfile(tt *tiktok.Client, me dy.User) (dy.User, error) {
	key := me.Handle
	if key == "" {
		key = me.ID
	}
	if key == "" {
		return me, nil
	}
	full, err := tt.Profile(key)
	if err != nil {
		return me, err
	}
	if full.Name != "" {
		me.Name = full.Name
	}
	if full.Avatar != "" {
		me.Avatar = full.Avatar
	}
	if full.Handle != "" {
		me.Handle = full.Handle
	}
	me.Signature = full.Signature
	me.Following = full.Following
	me.Followers = full.Followers
	me.Liked = full.Liked
	return me, nil
}

// allUsers reads every page of next, and what it got before an error.
func allUsers(next dy.Pager[dy.User]) ([]dy.User, error) {
	var us []dy.User
	for {
		batch, err := next()
		if err != nil || len(batch) == 0 {
			return us, err
		}
		us = append(us, batch...)
	}
}

// setFollows keeps us as the accounts a platform's account follows, atop its
// 关注. A failed load says why, unless it got some, or there are some from before.
func (a *app) setFollows(tiktok bool, us []dy.User, err error) {
	list, msg := &a.follows, &a.followMsg
	if tiktok {
		list, msg = &a.ttFollows, &a.ttFollowMsg
	}
	switch {
	case err == nil || len(us) > 0:
		*list, *msg = us, ""
	case len(*list) == 0:
		*msg = "关注列表没载入：" + err.Error()
	}
}

// accountCooldown is how long an account's counts, or the accounts it
// follows, once asked for, are taken as current: the card opened or 关注
// entered again within it asks for nothing.
const accountCooldown = 30 * time.Second

// syncGate lets one fetch of a thing run at a time, and none within
// accountCooldown of the last one's start. Only the UI goroutine touches it.
type syncGate struct {
	busy bool
	at   time.Time
}

func (g *syncGate) start() bool {
	if g.busy || time.Since(g.at) < accountCooldown {
		return false
	}
	g.busy, g.at = true, time.Now()
	return true
}

// accountSync is a platform's gates: for its account's counts, and for the
// accounts it follows.
type accountSync struct{ me, follows syncGate }

func (a *app) accountSync() *accountSync {
	if a.isTikTok() {
		return &a.ttSync
	}
	return &a.dySync
}

// refreshMe fetches the live platform's account anew, as its card opens or
// 关注 is entered, so a follow made on the phone or the web shows without a
// restart. 我的's tabs stay as they were.
func (a *app) refreshMe() {
	var fetch func() (dy.User, error)
	switch tt := a.tt; {
	case a.isTikTok() && tt != nil:
		fetch = func() (dy.User, error) {
			me, err := tt.Self()
			if err != nil {
				return me, err
			}
			return withTikTokProfile(tt, me)
		}
	case !a.isTikTok() && a.c != nil:
		fetch = a.c.Self
	}
	g := &a.accountSync().me
	if fetch == nil || a.me.ID == "" || !g.start() {
		return
	}
	tiktok := a.isTikTok()
	go func() {
		me, err := fetch()
		a.post(func() {
			g.busy = false
			if err != nil {
				return
			}
			// Wherever the platform's state is now: live, or put aside.
			cur := &a.me
			if a.isTikTok() != tiktok {
				snap := a.dySnap
				if tiktok {
					snap = a.ttSnap
				}
				if snap == nil {
					return
				}
				cur = &snap.me
			}
			if cur.ID == me.ID {
				*cur = me
			}
		})
	}()
}

// refreshFollows fetches the accounts the live platform's account follows
// anew, for the top of 关注.
func (a *app) refreshFollows() {
	var next dy.Pager[dy.User]
	switch {
	case a.isTikTok() && a.tt != nil:
		next = a.tt.Following()
	case !a.isTikTok() && a.c != nil && a.me.ID != "":
		next = a.c.Following(a.me.ID)
	}
	g := &a.accountSync().follows
	if next == nil || !a.signedIn || !g.start() {
		return
	}
	tiktok, gen := a.isTikTok(), a.acctGen
	go func() {
		us, err := allUsers(next)
		a.post(func() {
			g.busy = false
			if !tiktok && a.acctGen != gen { // another Douyin account's now
				return
			}
			a.setFollows(tiktok, us, err)
		})
	}()
}

// loadTikTokAccount fetches the signed-in TikTok account profile and populates
// the TikTok "我的" tabs (作品, 喜欢, 收藏).
func (a *app) loadTikTokAccount() {
	tt := a.tt
	if tt == nil {
		return
	}
	go func() {
		me, err := tt.Self()
		if err != nil && !errors.Is(err, tiktok.ErrNeedLogin) {
			// Retry once after a short pause on transient startup errors.
			time.Sleep(1200 * time.Millisecond)
			me, err = tt.Self()
		}
		if err != nil {
			a.post(func() {
				if errors.Is(err, tiktok.ErrNeedLogin) {
					if a.isTikTok() {
						a.signedIn = false
						a.me = dy.User{}
						a.mine = nil
					} else if a.ttSnap != nil {
						a.ttSnap.signedIn = false
						a.ttSnap.me = dy.User{}
						a.ttSnap.mine = nil
					}
				}
			})
			return
		}
		// The passport's name and zero counts stay where the profile fails.
		me, perr := withTikTokProfile(tt, me)
		a.post(func() {
			// 我的's tabs are built once per account: a reload keeps them as
			// they were scrolled.
			if a.isTikTok() {
				if perr != nil {
					a.toast = "TikTok 个人资料没取到，昵称和关注数可能不准：" + perr.Error()
				}
				if a.mine == nil || a.me.ID != me.ID {
					if mine := a.buildTikTokMine(me); mine != nil {
						a.mine, a.mineTab = mine, "作品"
					}
				}
				a.signedIn = true
				a.me = me
			} else if a.ttSnap != nil {
				if a.ttSnap.mine == nil || a.ttSnap.me.ID != me.ID {
					if mine := a.buildTikTokMine(me); mine != nil {
						a.ttSnap.mine, a.ttSnap.mineTab = mine, "作品"
					}
				}
				a.ttSnap.signedIn = true
				a.ttSnap.me = me
			}
		})

		// The accounts followed, atop 关注 as on Douyin (#19); after the
		// profile, so a long list does not hold it up.
		us, ferr := allUsers(tt.Following())
		a.post(func() { a.setFollows(true, us, ferr) })
	}()
}

// douyinSave is Douyin's 收藏 as setSaved takes it.
func douyinSave(c *dy.Client) func(dy.Video, bool) error {
	return func(v dy.Video, on bool) error { return c.SetSaved(v.ID, v.AwemeType, on) }
}

// swapVideoState trades the short-video surface's state (pages, account, and
// where writes go) between Douyin's and TikTok's, as switchMode enters or
// leaves MyTikTok, whose media it has released already. Leaving MyTikTok for
// MyHongguo brings Douyin's back too, so that Douyin's answers arriving there
// land in the live state, as isTikTok tells them.
func (a *app) swapVideoState(toTikTok bool) {
	snap := &platformSnapshot{
		pages:    a.pages,
		stacks:   a.stacks,
		me:       a.me,
		signedIn: a.signedIn,
		mine:     a.mine,
		mineTab:  a.mineTab,
	}
	if toTikTok {
		a.dySnap = snap
		tt := a.tt
		a.setLiked = tt.SetLiked
		a.setSaved = func(v dy.Video, on bool) error { return tt.SetSaved(v.ID, v.AuthorID, on) }
		a.setFollowed = tt.SetFollowed
		a.likeComment = tt.SetCommentLiked
		a.publishComment = tt.PublishComment
		a.uploadCommentImage = nil
		a.replies = tt.Replies
		a.fetchLiveRoom = tt.LiveRoom
		a.sendDanmaku = nil

		if a.ttSnap != nil && len(a.ttSnap.pages) > 0 {
			a.pages = a.ttSnap.pages
			a.stacks = a.ttSnap.stacks
			a.me = a.ttSnap.me
			a.signedIn = a.ttSnap.signedIn
			a.mine = a.ttSnap.mine
			a.mineTab = a.ttSnap.mineTab
		} else {
			a.pages = []*page{a.ttFeed}
			a.stacks = map[*page][]*page{}
			a.me = dy.User{}
			a.signedIn = false
			a.mine = nil
			a.mineTab = ""
		}
	} else {
		a.ttSnap = snap
		if a.c != nil {
			a.setLiked = a.c.SetLiked
			a.setSaved = douyinSave(a.c)
			a.setFollowed = a.c.SetFollowed
			a.likeComment = a.c.SetCommentLiked
			a.publishComment = a.c.PublishComment
			a.uploadCommentImage = a.c.UploadCommentImage
			a.replies = a.c.Replies
			a.fetchLiveRoom = nil
			a.sendDanmaku = func(id string, at time.Duration, text string) error {
				if a.me.UID == "" {
					return errors.New("账号还没载入")
				}
				return a.c.SendDanmaku(id, a.me.UID, at, text)
			}
		}
		if a.dySnap != nil && len(a.dySnap.pages) > 0 {
			a.pages = a.dySnap.pages
			a.stacks = a.dySnap.stacks
			a.me = a.dySnap.me
			a.signedIn = a.dySnap.signedIn
			a.mine = a.dySnap.mine
			a.mineTab = a.dySnap.mineTab
		} else if r := a.launchRoot(); r != nil {
			a.pages = []*page{r}
			a.stacks = map[*page][]*page{}
		}
	}
}
