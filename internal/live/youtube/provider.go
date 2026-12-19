// Package youtube adapts the existing YouTube client to MyLive. A follow
// identifies a channel, while a single broadcast has its own video ID.
package youtube

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"douyin/internal/live"
	"douyin/internal/yt"
)

type Provider struct{ svc yt.Service }

var _ live.Provider = (*Provider)(nil)

func New(svc yt.Service) *Provider { return &Provider{svc: svc} }

func (*Provider) Platform() live.Platform { return live.PlatformYouTube }

type externalError string

func (e externalError) Error() string { return string(e) }
func (externalError) Unwrap() error   { return live.ErrExternalPlayback }

var (
	errData    = errors.New("无法读取 YouTube 直播信息")
	errChannel = errors.New("无法识别 YouTube 频道")
	errOwner   = errors.New("此视频不属于该 YouTube 频道")
	errNotLive = errors.New("这不是正在直播的 YouTube 视频")
)

const (
	errLogin          externalError = "YouTube 要求网页登录验证，请在浏览器中观看"
	errAuthorized     externalError = "YouTube 账号已授权，但此直播未通过播放验证，请在浏览器中观看"
	errAccountRequest externalError = "YouTube 播放验证请求失败，请重试或在浏览器中观看"
	errRestricted     externalError = "YouTube 限制了此视频的播放，请在浏览器中查看"
)

// HTTP errors may contain credentials or signed URLs. Keep cancellation
// distinguishable without forwarding the underlying request to the UI.
func (p *Provider) requestError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, yt.ErrLivePlayerRequest):
		return errAccountRequest
	case errors.Is(err, yt.ErrNeedLogin):
		return p.loginError()
	case err != nil:
		return errData
	}
	return nil
}

func (p *Provider) loginError() error {
	if p.svc != nil && p.svc.HasSession() {
		return errAuthorized
	}
	return errLogin
}

func (p *Provider) channel(ctx context.Context, id string) (yt.ChannelInfo, error) {
	if !live.IsYouTubeChannelID(id) && !live.IsYouTubeHandle(id) {
		return yt.ChannelInfo{}, errChannel
	}
	var info yt.ChannelInfo
	var err error
	if svc, ok := p.svc.(interface {
		LiveChannel(context.Context, string) (yt.ChannelInfo, error)
	}); ok {
		info, err = svc.LiveChannel(ctx, id)
	} else {
		info, err = p.svc.Channel(ctx, id, "")
	}
	if err := p.requestError(ctx, err); err != nil {
		return yt.ChannelInfo{}, err
	}
	info.ID = cmp.Or(info.ID, id)
	if !live.IsYouTubeChannelID(info.ID) || info.ID != id && !live.IsYouTubeHandle(id) {
		return yt.ChannelInfo{}, errChannel
	}
	return info, nil
}

func (p *Provider) watch(ctx context.Context, videoID, channelID string) (yt.Video, *yt.WatchSession, error) {
	video := yt.Video{ID: videoID}
	var sess *yt.WatchSession
	var err error
	if svc, ok := p.svc.(interface {
		LiveWatch(context.Context, string) (*yt.WatchSession, error)
	}); ok {
		sess, err = svc.LiveWatch(ctx, videoID)
	} else {
		sess, err = p.svc.Watch(ctx, videoID)
	}
	if err := p.requestError(ctx, err); err != nil {
		return video, nil, err
	}
	if sess == nil || (sess.VideoID != "" && sess.VideoID != videoID) {
		return video, nil, errData
	}
	if sess.NeedSignIn {
		return video, nil, p.loginError()
	}
	video = sess.Detail.Video
	video.ID, video.IsLive = videoID, sess.IsLive
	if channelID != "" && video.ChannelID != "" && video.ChannelID != channelID {
		return yt.Video{ID: videoID}, nil, errOwner
	}
	if sess.PlayabilityErr == "LIVE_STREAM_OFFLINE" {
		if channelID != "" && video.ChannelID == "" {
			return yt.Video{ID: videoID}, nil, errData
		}
		video.IsLive = false
		return video, nil, nil
	}
	if sess.PlayabilityErr != "" {
		return video, nil, errRestricted
	}
	if !live.IsYouTubeChannelID(video.ChannelID) || video.Title == "" {
		return yt.Video{ID: videoID}, nil, errData
	}
	return video, sess, nil
}

func (p *Provider) ResolveInput(ctx context.Context, parsed live.ParsedInput) (live.ParsedInput, error) {
	fail := func(err error) (live.ParsedInput, error) {
		parsed.OK, parsed.Reason = false, err.Error()
		return parsed, err
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	if p.svc == nil {
		return fail(errData)
	}
	id := strings.TrimSpace(parsed.RoomID)
	if live.IsYouTubeVideoID(id) {
		v, _, err := p.watch(ctx, id, "")
		if err != nil {
			return fail(err)
		}
		if !v.IsLive {
			return fail(errNotLive)
		}
		if !live.IsYouTubeChannelID(v.ChannelID) {
			return fail(errChannel)
		}
		parsed.RoomID, parsed.VideoID = v.ChannelID, id
		parsed.URL = live.CanonicalURL(p.Platform(), id)
		parsed.SuggestedName = cmp.Or(v.Author, parsed.SuggestedName)
	} else {
		ch, err := p.channel(ctx, id)
		if err != nil {
			return fail(err)
		}
		parsed.RoomID = ch.ID
		parsed.URL = live.CanonicalURL(p.Platform(), ch.ID)
		parsed.SuggestedName = cmp.Or(ch.Name, parsed.SuggestedName)
	}
	parsed.OK, parsed.Platform, parsed.Reason = true, p.Platform(), ""
	return parsed, nil
}

func (p *Provider) CheckStatus(ctx context.Context, roomID string) (live.RoomStatus, error) {
	st, _, err := p.current(ctx, strings.TrimSpace(roomID), "", false)
	return st, err
}

func (p *Provider) ResolveStream(ctx context.Context, req live.StreamRequest) (live.StreamPlan, error) {
	st, sess, err := p.current(ctx, strings.TrimSpace(req.RoomID), req.VideoID, true)
	plan := live.StreamPlan{
		Platform: st.Platform, RoomID: st.RoomID, RealRoomID: st.RealRoomID,
		Title: st.Title, Anchor: st.Anchor, State: st.State,
	}
	if err != nil || st.State != live.StateLive {
		return plan, err
	}
	plan.Headers = p.svc.MediaHeaders()
	plan.Referer = plan.Headers["Referer"]
	plan.Qualities = playbackQualities(sess, req.QualityID)
	manual := !plan.Qualities[0].Active
	if !manual && sess != nil && validManifest(sess.HLSManifestURL) {
		plan.HlsURL = sess.HLSManifestURL
		plan.Lines = []live.Line{{ID: "hls", Label: "YouTube", Protocol: "hls", URL: plan.HlsURL, Active: true}}
	}
	if len(AdaptiveFormats(sess)) > 0 {
		plan.DesktopSource = sess
	}
	return plan, nil
}

func playbackQualities(sess *yt.WatchSession, requested string) []live.Quality {
	qualities := []live.Quality{{ID: "auto", Label: "自动", Active: true}}
	formats := AdaptiveFormats(sess)
	if len(formats) == 0 {
		return qualities
	}
	sort.SliceStable(formats, func(i, j int) bool {
		a, b := formats[i], formats[j]
		if a.Res() != b.Res() {
			return a.Res() > b.Res()
		}
		if a.FPS != b.FPS {
			return a.FPS > b.FPS
		}
		if a.Bitrate != b.Bitrate {
			return a.Bitrate > b.Bitrate
		}
		return a.Itag < b.Itag
	})
	seen := map[string]bool{}
	for _, f := range formats {
		if !f.IsVideo || f.Res() <= 0 {
			continue
		}
		label := strconv.Itoa(f.Res()) + "p"
		if f.FPS > 30 {
			label += strconv.Itoa(f.FPS)
		}
		if seen[label] {
			continue
		}
		seen[label] = true
		id := "itag:" + strconv.Itoa(f.Itag)
		active := requested == id
		qualities = append(qualities, live.Quality{ID: id, Label: label, Bitrate: f.Bitrate, Active: active})
		if active {
			qualities[0].Active = false
		}
	}
	return qualities
}

// AdaptiveFormats returns native tracks only for a complete, playable live source.
func AdaptiveFormats(sess *yt.WatchSession) []yt.Format {
	if sess == nil || !sess.IsLive || sess.NeedSignIn || sess.PlayabilityErr != "" || !live.IsYouTubeVideoID(sess.VideoID) || !validManifest(sess.ServerABRURL) || len(sess.UstreamerConfig) == 0 {
		return nil
	}
	formats := yt.LiveNativeFormats(sess.Formats)
	video, audio := yt.PickFormatsWithAudio(formats, 1080, "", true, false)
	if video == nil || audio == nil {
		return nil
	}
	return formats
}

// current uses the channel's live cards for polling. Only playback and a
// direct video lookup need Watch. A pinned broadcast must never silently
// switch to another video on a channel running several streams at once.
func (p *Provider) current(ctx context.Context, id, pinned string, playback bool) (live.RoomStatus, *yt.WatchSession, error) {
	st := live.RoomStatus{Platform: p.Platform(), RoomID: id, State: live.StateUnknown, CheckedAt: time.Now()}
	if ctx.Err() != nil {
		return st, nil, ctx.Err()
	}
	if p.svc == nil {
		return st, nil, errData
	}
	var ch yt.ChannelInfo
	switch {
	case live.IsYouTubeVideoID(id):
		if pinned != "" && pinned != id {
			return st, nil, errOwner
		}
		pinned = id
	case live.IsYouTubeChannelID(id) && pinned != "":
		ch.ID = id
	default:
		var err error
		ch, err = p.channel(ctx, id)
		if err != nil {
			return st, nil, err
		}
		st.Anchor, st.Avatar = ch.Name, ch.Avatar
	}
	if pinned != "" {
		if !live.IsYouTubeVideoID(pinned) {
			return st, nil, errNotLive
		}
		ch.Videos = []yt.Video{{ID: pinned}}
	}
	var fallback live.RoomStatus
	var fallbackErr error
	for _, card := range ch.Videos {
		if pinned == "" && (!card.IsLive || !live.IsYouTubeVideoID(card.ID) || card.ChannelID != "" && card.ChannelID != ch.ID) {
			continue
		}
		candidate := st
		candidate.RealRoomID, candidate.Title, candidate.Cover = card.ID, card.Title, card.Cover
		candidate.Anchor = cmp.Or(st.Anchor, card.Author)
		candidate.Avatar = cmp.Or(st.Avatar, card.AuthorAvatar)
		if !playback && pinned == "" {
			candidate.State = live.StateLive
			return candidate, nil, nil
		}
		v, sess, err := p.watch(ctx, card.ID, ch.ID)
		if ctx.Err() != nil {
			return st, nil, ctx.Err()
		}
		if err != nil {
			if fallbackErr == nil {
				fallback, fallbackErr = candidate, err
			}
			continue
		}
		if !v.IsLive {
			continue
		}
		candidate.State = live.StateLive
		candidate.Title, candidate.Cover = cmp.Or(v.Title, candidate.Title), cmp.Or(v.Cover, candidate.Cover)
		candidate.Anchor, candidate.Avatar = cmp.Or(v.Author, candidate.Anchor), cmp.Or(v.AuthorAvatar, candidate.Avatar)
		if !playback || sess != nil && validManifest(sess.HLSManifestURL) || len(AdaptiveFormats(sess)) > 0 {
			return candidate, sess, nil
		}
		if fallback.State != live.StateLive {
			fallback, fallbackErr = candidate, live.ErrExternalPlayback
		}
	}
	if fallbackErr != nil {
		return fallback, nil, fallbackErr
	}
	st.State = live.StateOffline
	return st, nil, nil
}

func validManifest(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".googlevideo.com") || strings.HasSuffix(host, ".youtube.com")
}

func (p *Provider) Search(ctx context.Context, keyword string, limit int) ([]live.SearchRoom, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if p.svc == nil {
		return nil, errData
	}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	var items []yt.Video
	var err error
	if svc, ok := p.svc.(interface {
		SearchLive(context.Context, string) ([]yt.Video, error)
	}); ok {
		items, err = svc.SearchLive(ctx, keyword)
	} else {
		var page yt.FeedPage
		page, err = p.svc.Search(ctx, keyword, "")
		items = page.Items
	}
	if err := p.requestError(ctx, err); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var rooms []live.SearchRoom
	for _, item := range items {
		if !item.IsLive || !live.IsYouTubeChannelID(item.ChannelID) || !live.IsYouTubeVideoID(item.ID) || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		rooms = append(rooms, live.SearchRoom{
			Platform: p.Platform(), RoomID: item.ChannelID, VideoID: item.ID, State: live.StateLive,
			Title: item.Title, Anchor: item.Author, Avatar: item.AuthorAvatar, Cover: item.Cover, OnlineText: item.ViewText,
		})
		if limit > 0 && len(rooms) >= limit {
			break
		}
	}
	return rooms, nil
}
