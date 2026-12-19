package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
	"douyin/internal/tiktok"
	"douyin/internal/yt"
)

func init() { constructors[ModeTikTok] = newTTMode }

// ttMode is MyTikTok: tiktok's client, every API call signed in the
// broker's page (companion, else the TV's WebView, else ErrNeedCompanion),
// through the overseas proxy.
type ttMode struct {
	base
	e       *env
	c       *tiktok.Client
	testAPI ttAPI
	pages   *cursorPages[dy.Video]
	notes   *cursorPages[dy.Comment]
	videos  *videoCache

	mu         sync.Mutex
	region     string
	account    string
	fetchVideo func(id string) (dy.Video, error) // optional override for tests; defaults to m.c.Video
}

// ttAPI is what a creator page and posting ask of tiktok.Client; tests swap
// in a fake.
type ttAPI interface {
	Profile(secUID string) (dy.User, error)
	Posts(secUID string) dy.Pager[dy.Video]
	SetFollowed(uid, secUID string, on bool) (int, error)
	PublishComment(req dy.PublishCommentReq) (dy.Comment, error)
}

func (m *ttMode) api() ttAPI {
	if m.testAPI != nil {
		return m.testAPI
	}
	return m.c
}

func newTTMode(e *env) (adapter, error) {
	c, err := tiktok.New() // cookies under os.UserConfigDir()/TikTok
	if err != nil {
		return nil, ErrUpstream(fmt.Errorf("TikTok 初始化失败：%w", err))
	}
	c.SetWeb(e.Web("tiktok"))
	if p := strings.TrimSpace(e.settings.Get().ProxyURL); p != "" {
		if err := c.SetProxy(p); err != nil {
			return nil, errBadRequest(err.Error())
		}
	}
	m := &ttMode{e: e, c: c, pages: newCursorPages[dy.Video](), notes: newCursorPages[dy.Comment](), videos: newVideoCache()}
	m.syncRegion()
	return m, nil
}

// syncRegion applies the settings' TikTok region, which may have changed
// since the last call (the settings tell the modes only of the proxy).
func (m *ttMode) syncRegion() {
	r := strings.ToUpper(strings.TrimSpace(m.e.settings.Get().TikTokRegion))
	if r == "" {
		r = "US"
	}
	m.mu.Lock()
	changed := r != m.region
	m.region = r
	m.mu.Unlock()
	if changed {
		m.c.SetRegion(r, ttRegionLang(r))
	}
}

// ttRegionLang is a region's language, as the desktop sets it.
func ttRegionLang(region string) string {
	switch region {
	case "JP":
		return "ja-JP"
	case "KR":
		return "ko-KR"
	case "TW", "HK":
		return "zh-Hant"
	case "SG":
		return "zh-Hans"
	}
	return "en"
}

func (m *ttMode) Info(context.Context) ModeInfo {
	return ModeInfo{Ready: true, SignedIn: m.c.HasSession(), NeedsProxy: noOverseasProxy(m.e)}
}

func (m *ttMode) err(err error) error {
	var ce *Error
	switch {
	case err == nil || errors.As(err, &ce):
		return err
	case errors.Is(err, tiktok.ErrNeedLogin):
		return ErrNeedLogin("TikTok 需要登录：请导入 Cookie，或用电脑端「客厅伴侣」同步登录")
	case errors.Is(err, tiktok.ErrVerify):
		return ErrNeedCompanion("TikTok 要求人机验证：请在配对的电脑上打开 MyDouyin 刷一下 TikTok，过了验证再试")
	}
	return overseasErr(m.e, "TikTok", err)
}

var ttChannels = []ChannelTab{
	{ID: "foryou", Title: "For You", Kind: "short_feed"},
	{ID: "following", Title: "关注", Kind: "grid"},
	{ID: "live", Title: "直播", Kind: "live"},
}

func (m *ttMode) Channels(context.Context) ([]ChannelTab, error) { return ttChannels, nil }

func (m *ttMode) Feed(ctx context.Context, q FeedQuery) (FeedPage, error) {
	m.syncRegion()
	if secUID, ok := strings.CutPrefix(q.Channel, "author:"); ok {
		return m.authorFeed(ctx, strings.TrimSpace(secUID), q.Cursor)
	}
	var start func() dy.Pager[dy.Video]
	switch q.Channel {
	case "", "foryou":
		start = func() dy.Pager[dy.Video] { return m.c.Feed }
	case "following":
		if !m.c.HasSession() {
			return FeedPage{}, ErrNeedLogin("登录 TikTok 后查看关注")
		}
		start = m.c.FollowFeed
	case "live":
		start = m.c.LiveRooms
	default:
		return FeedPage{}, errNotFound("TikTok 没有这个频道：" + q.Channel)
	}
	vs, next, err := m.pages.page(ctx, q.Channel, q.Cursor, start)
	if err != nil {
		return FeedPage{}, m.err(err)
	}
	skipLive := q.Channel != "live" && m.e.settings.Get().SkipLive
	return FeedPage{Items: shortCards(m.e, ModeTikTok, m.videos, vs, skipLive), NextCursor: next, HasMore: next != ""}, nil
}

// authorFeed is a creator's page: their posts, and on the first page their
// profile as the hero (kept when the profile fails but the posts come).
func (m *ttMode) authorFeed(ctx context.Context, secUID, cursor string) (FeedPage, error) {
	if secUID == "" {
		return FeedPage{}, errBadRequest("缺少作者 ID")
	}
	var (
		prof    dy.User
		profErr error
		got     = make(chan struct{})
	)
	if cursor == "" {
		m.pages.pending.Go(func() { // Profile takes no context
			prof, profErr = m.api().Profile(secUID)
			close(got)
		})
	}
	vs, next, err := m.pages.page(ctx, "author:"+secUID, cursor, func() dy.Pager[dy.Video] { return m.api().Posts(secUID) })
	out := FeedPage{Items: shortCards(m.e, ModeTikTok, m.videos, vs, false), NextCursor: next, HasMore: next != ""}
	if cursor != "" {
		return out, m.err(err)
	}
	select {
	case <-got:
	case <-ctx.Done():
		return FeedPage{}, ctx.Err()
	}
	signed := m.c.HasSession()
	switch {
	case profErr == nil && prof.ID != "":
		extra := creatorExtra(prof.FollowStatus > 0, signed, prof.Signature, prof.Followers, int64(prof.Liked), int64(prof.Works))
		extra["uid"], extra["handle"] = prof.UID, prof.Handle
		out.Hero = authorHero(m.e, ModeTikTok, secUID, prof.Name, prof.Avatar, dyUserSummary(prof), extra)
	case err == nil && len(vs) > 0:
		v := vs[0]
		out.Hero = authorHero(m.e, ModeTikTok, secUID, v.Author, v.Avatar, "", creatorExtra(v.AuthorFollow > 0, signed, "", 0, 0, 0))
	case err == nil:
		err = profErr
	}
	if err != nil && out.Hero == nil {
		return FeedPage{}, m.err(err)
	}
	return out, nil
}

func (m *ttMode) Search(ctx context.Context, q, cursor string) (SearchSection, error) {
	m.syncRegion()
	vs, next, err := m.pages.page(ctx, "search:"+q, cursor, func() dy.Pager[dy.Video] { return m.c.Search(q) })
	if err != nil {
		return SearchSection{}, m.err(err)
	}
	return SearchSection{Items: shortCards(m.e, ModeTikTok, m.videos, vs, false), NextCursor: next}, nil
}

func (m *ttMode) canFetchVideo() bool {
	return m.fetchVideo != nil || m.c != nil
}

func (m *ttMode) fetchVideoByID(id string) (dy.Video, error) {
	if m.fetchVideo != nil {
		return m.fetchVideo(id)
	}
	return m.c.Video(id)
}

func (m *ttMode) hasSession() bool {
	return m.c != nil && m.c.HasSession()
}

func (m *ttMode) mediaClient() *http.Client {
	if m.c == nil {
		return nil
	}
	return m.c.MediaClient()
}

func (m *ttMode) mediaHeaders(v dy.Video) map[string]string {
	if m.c == nil {
		return nil
	}
	return m.c.MediaHeaders(v)
}

func (m *ttMode) lookupVideo(ctx context.Context, id string) (dy.Video, time.Time, bool, error) {
	if v, cachedAt, ok := m.videos.getWithTime(id); ok {
		return v, cachedAt, false, nil
	}
	if rid, ok := strings.CutPrefix(id, "live:"); ok {
		v, err := m.c.LiveRoom(ctx, rid)
		return v, time.Time{}, true, err
	}
	v, err := m.fetchVideoByID(id)
	if err == nil {
		m.videos.put(cardID(v), v)
	}
	return v, time.Time{}, true, err
}

func (m *ttMode) video(ctx context.Context, id string) (dy.Video, error) {
	v, _, _, err := m.lookupVideo(ctx, id)
	return v, err
}

func (m *ttMode) Detail(ctx context.Context, q DetailQuery) (Detail, error) {
	v, err := m.video(ctx, q.ID)
	if err != nil {
		return Detail{}, m.err(err)
	}
	return shortDetail(m.e, ModeTikTok, v, m.c.HasSession()), nil
}

func (m *ttMode) Comments(ctx context.Context, id, cursor string) (CommentPage, error) {
	cs, next, err := m.notes.page(ctx, "comments:"+id, cursor, func() dy.Pager[dy.Comment] { return m.c.Comments(id) })
	if err != nil {
		return CommentPage{}, m.err(err)
	}
	out := shortComments(m.e, ModeTikTok, cs, next)
	out.CanPost = true
	return out, nil
}

func (m *ttMode) PostComment(_ context.Context, req CommentPostRequest) (Comment, error) {
	if !m.c.HasSession() {
		return Comment{}, ErrNeedLogin("登录 TikTok 后才能发表评论")
	}
	c, err := m.api().PublishComment(dy.PublishCommentReq{VideoID: req.ID, Text: req.Text, ReplyID: req.ReplyID, ReplyToReplyID: req.ReplyToReplyID})
	if err != nil {
		return Comment{}, m.err(err)
	}
	return shortComment(m.e, ModeTikTok, c), nil
}

func (m *ttMode) Image(_ context.Context, raw string) ([]byte, string, bool, error) {
	b, err := m.c.Image(raw)
	if err != nil {
		return nil, "", false, m.err(err)
	}
	return b, "", true, nil
}

// ttLiveHeaders are what the desktop plays a TikTok room with
// (internal/app/platform.go liveOptions), through TikTok's proxy.
var ttLiveHeaders = dyLiveHeaders

func (m *ttMode) Play(ctx context.Context, scope *PlayScope, req PlayRequest) (PlaySession, error) {
	v, cachedAt, refreshed, err := m.lookupVideo(ctx, req.ID)
	if err != nil {
		return PlaySession{}, m.err(err)
	}
	s := shortSession(m.e, ModeTikTok, v, m.hasSession())
	if v.Live != nil {
		err = playLive(ctx, scope, &s, v, req.Quality, media.StreamOptions{Headers: ttLiveHeaders, Client: m.mediaClient()})
	} else {
		pref := m.e.settings.Get().PreferredQuality
		err = playVOD(ctx, scope, &s, v, req.Quality, pref, media.StreamOptions{Headers: m.mediaHeaders(v), Client: m.mediaClient()})
		if err != nil && !refreshed && m.canFetchVideo() && ctx.Err() == nil {
			var cachedAge time.Duration
			if !cachedAt.IsZero() {
				cachedAge = time.Since(cachedAt)
			}
			if errors.Is(err, media.ErrSourceForbidden) || cachedAge > dyVODStaleTTL {
				if fresh, ferr := m.fetchVideoByID(req.ID); ferr == nil {
					m.videos.put(cardID(fresh), fresh)
					if req.ID != "" && req.ID != cardID(fresh) {
						m.videos.put(req.ID, fresh)
					}
					v = fresh
					s = shortSession(m.e, ModeTikTok, v, m.hasSession())
					err = playVOD(ctx, scope, &s, v, req.Quality, pref, media.StreamOptions{Headers: m.mediaHeaders(v), Client: m.mediaClient()})
				}
			}
		}
		if err == nil {
			s.Subtitles = m.subtitles(scope, v)
			resumeShort(m.e, ModeTikTok, &s)
		}
	}
	if err != nil {
		return PlaySession{}, m.err(err)
	}
	return s, nil
}

// subtitles registers v's caption tracks, and before them 中英双语 (the
// track the region prefers, translated) when that track is not Chinese.
func (m *ttMode) subtitles(scope *PlayScope, v dy.Video) []Subtitle {
	out := []Subtitle{}
	if len(v.Subtitles) == 0 {
		return out
	}
	target := "zh-CN"
	m.mu.Lock()
	if m.region == "TW" || m.region == "HK" {
		target = "zh-TW"
	}
	m.mu.Unlock()
	fetch := func(tr dy.SubtitleTrack) ([]tiktok.SubtitleCue, error) { return m.c.FetchSubtitle(tr.URL) }
	best := tiktok.PickSubtitleTrack(v.Subtitles, "zh-Hans")
	if tr := v.Subtitles[best]; !isChineseLang(tr.Lang) {
		out = append(out, Subtitle{
			ID: "zh-bilingual", Label: "中英双语", Lang: "zh-Hans", Format: "vtt", Bilingual: true,
			URL: scope.Subtitle("vtt", func(context.Context) (string, error) {
				cs, err := fetch(tr)
				if err != nil {
					return "", m.err(err)
				}
				ts, err := m.c.TranslateCues(cs, target)
				if err != nil || len(ts) != len(cs) {
					return ttVTT(cs, nil), nil
				}
				return ttVTT(cs, ts), nil
			}),
		})
	}
	for i, tr := range v.Subtitles {
		out = append(out, Subtitle{
			ID: fmt.Sprintf("tt-%d", i), Label: firstNonEmptyString(tr.Label, tr.Lang), Lang: tr.Lang, Format: "vtt",
			URL: scope.Subtitle("vtt", func(context.Context) (string, error) {
				cs, err := fetch(tr)
				if err != nil {
					return "", m.err(err)
				}
				return ttVTT(cs, nil), nil
			}),
		})
	}
	return out
}

// ttVTT is ytVTT for TikTok's cues: translated, aligned with cues, holds
// each translation in Text.
func ttVTT(cues, translated []tiktok.SubtitleCue) string {
	ys := make([]yt.SubtitleCue, len(cues))
	var ts []yt.SubtitleCue
	if translated != nil {
		ts = make([]yt.SubtitleCue, len(cues))
	}
	for i, c := range cues {
		ys[i] = yt.SubtitleCue{Start: c.Start, End: c.End, Text: c.Text}
		if ts != nil {
			ts[i].Translated = translated[i].Text
		}
	}
	return ytVTT(ys, ts)
}

func (m *ttMode) Interact(_ context.Context, in Interaction) (PlayActions, error) {
	if !m.c.HasSession() {
		return PlayActions{}, ErrNeedLogin("登录 TikTok 后才能点赞、收藏、关注")
	}
	v, _ := m.videos.get(in.ID)
	sec := firstNonEmptyString(in.AuthorID, v.AuthorID)
	var err error
	switch in.Action {
	case "like":
		if err = m.c.SetLiked(in.ID, in.On); err == nil {
			v.Liked = in.On
		}
	case "collect":
		if err = m.c.SetSaved(in.ID, sec, in.On); err == nil {
			v.Saved = in.On
		}
	case "follow":
		uid := v.AuthorUID
		if uid == "" && sec != "" { // a creator page sends only the secUid
			if u, perr := m.api().Profile(sec); perr == nil {
				uid = u.UID
			}
		}
		var st int
		if st, err = m.api().SetFollowed(uid, sec, in.On); err == nil {
			v.AuthorFollow = st
		}
	default:
		return PlayActions{}, ErrUnsupported("TikTok 没有这个操作：" + in.Action)
	}
	if err != nil {
		return PlayActions{}, m.err(err)
	}
	if v.ID != "" {
		m.videos.put(cardID(v), v)
	}
	return shortActions(v, true), nil
}

func (m *ttMode) Auth(context.Context) AuthState {
	m.mu.Lock()
	acc := m.account
	m.mu.Unlock()
	return AuthState{SignedIn: m.c.HasSession(), Account: acc, CanImport: true}
}

func (m *ttMode) QRStart(context.Context) (QRStart, error) {
	return QRStart{}, ErrUnsupported("TikTok 登录要在网页里完成，电视上做不到：请在电脑版 MyDouyin 登录后用「客厅伴侣」同步，或在手机遥控页导入 Cookie")
}

// ImportAuth takes TikTok's cookies as a browser exports them (JSON array,
// cookies.txt, a Cookie header or Copy as cURL).
func (m *ttMode) ImportAuth(_ context.Context, raw []byte) (AuthState, error) {
	cs, err := tiktok.ParseImportedCookies(string(raw))
	if err != nil {
		return AuthState{}, errBadRequest(err.Error())
	}
	if !tiktok.LoggedIn(cs) {
		return AuthState{}, errBadRequest("这份 Cookie 里没有 sessionid，不是登录后的 TikTok Cookie")
	}
	if err := m.c.SaveCookies(cs); err != nil {
		return AuthState{}, err
	}
	acc := ""
	if u, err := m.c.Self(); err == nil {
		acc = u.Name
	}
	m.mu.Lock()
	m.account = acc
	m.mu.Unlock()
	return AuthState{SignedIn: true, Account: acc, CanImport: true}, nil
}

func (m *ttMode) Logout(context.Context) error {
	m.mu.Lock()
	m.account = ""
	m.mu.Unlock()
	return m.c.Logout()
}

func (m *ttMode) SetProxy(raw string) error { return m.c.SetProxy(strings.TrimSpace(raw)) }

func (m *ttMode) Trim() {
	m.pages.clear()
	m.notes.clear()
	m.videos.clear()
}

func (m *ttMode) Close() {
	m.pages.pending.Wait()
	m.notes.pending.Wait()
}
