package youtube

import (
	"cmp"
	"context"
	"errors"
	"time"

	"douyin/internal/live"
	"douyin/internal/yt"
)

var (
	errFollowsData    = errors.New("无法读取 YouTube 订阅直播列表，请刷新后重试")
	errFollowsRequest = errors.New("YouTube 订阅网络请求失败，请检查海外代理后刷新")
	errFollowsLimit   = yt.ErrLiveSubscriptionsLimit
	errFollowsLogin   = followsLoginError{}
)

type followsLoginError struct{}

func (followsLoginError) Error() string { return "YouTube 登录已过期，请重新登录后刷新" }
func (followsLoginError) Unwrap() error { return yt.ErrNeedLogin }

// AccountFollows lists only on-air cards from the account's subscription feed.
// A channel is a stable follow identity; its chosen broadcast remains clickable
// via RealRoomID. No channel polling or media URL resolution is needed.
func (p *Provider) AccountFollows(ctx context.Context) live.AccountFollows {
	result := live.AccountFollows{Platform: p.Platform(), Sync: live.FollowSignedOut}
	fail := func(err error) live.AccountFollows {
		result.Sync, result.Rooms, result.Err = live.FollowFailed, nil, err
		return result
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	if p.svc == nil || !p.svc.HasSession() {
		return result
	}
	batch := yt.NewLiveSubscriptionBatch(p.svc)
	limited := func() live.AccountFollows {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if !batch.Current() {
			return fail(errFollowsLogin)
		}
		if len(result.Rooms) == 0 {
			return fail(errFollowsLimit)
		}
		result.Partial, result.Sync = true, live.FollowSynced
		return result
	}
	now := time.Now()
	channels := make(map[string]yt.SubChannel)
	seenVideos, seenChannels, cursors := map[string]bool{}, map[string]bool{}, map[string]bool{}
	cursor := ""
	for {
		page, err := batch.Next(ctx, cursor)
		truncated := errors.Is(err, errFollowsLimit)
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if err != nil && !truncated {
			return fail(followsRequestError(err))
		}
		if !batch.Current() {
			return fail(errFollowsLogin)
		}
		for _, ch := range page.Channels {
			if live.IsYouTubeChannelID(ch.ID) {
				channels[ch.ID] = ch
			}
		}
		for _, card := range page.Items {
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			if !card.IsLive || card.PlaylistID != "" || seenVideos[card.ID] {
				continue
			}
			if !live.IsYouTubeVideoID(card.ID) {
				return fail(errFollowsData)
			}
			seenVideos[card.ID] = true
			if card.ChannelID == "" {
				// TV tiles sometimes omit the channel endpoint. Only those live
				// videos need a watch metadata lookup; never guess by author name.
				if err := batch.Reserve(ctx); err != nil {
					if errors.Is(err, errFollowsLimit) {
						truncated = true
						continue
					}
					return fail(followsRequestError(err))
				}
				v, lookupErr := p.subscriptionVideo(ctx, card.ID)
				if !batch.Current() {
					return fail(errFollowsLogin)
				}
				if lookupErr != nil {
					return fail(lookupErr)
				}
				if !v.IsLive {
					continue
				}
				card.ChannelID = v.ChannelID
				card.Title, card.Author = cmp.Or(card.Title, v.Title), cmp.Or(card.Author, v.Author)
				card.Cover, card.AuthorAvatar = cmp.Or(card.Cover, v.Cover), cmp.Or(card.AuthorAvatar, v.AuthorAvatar)
			}
			if !live.IsYouTubeChannelID(card.ChannelID) {
				return fail(errFollowsData)
			}
			if seenChannels[card.ChannelID] {
				continue
			}
			seenChannels[card.ChannelID] = true
			ch := channels[card.ChannelID]
			result.Rooms = append(result.Rooms, live.RoomStatus{
				Platform: p.Platform(), RoomID: card.ChannelID, RealRoomID: card.ID,
				Title: card.Title, Anchor: cmp.Or(card.Author, ch.Name, card.ChannelID),
				Avatar: cmp.Or(card.AuthorAvatar, ch.Avatar), Cover: card.Cover,
				State: live.StateLive, CheckedAt: now,
			})
		}
		if !batch.Current() {
			return fail(errFollowsLogin)
		}
		if truncated {
			return limited()
		}
		if page.Continuation == "" {
			if page.HasMore {
				return fail(errFollowsData)
			}
			result.Sync = live.FollowSynced
			return result
		}
		if cursors[page.Continuation] {
			return fail(errFollowsData)
		}
		cursors[page.Continuation] = true
		cursor = page.Continuation
	}
}

func followsRequestError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, yt.ErrNeedLogin):
		return errFollowsLogin
	case errors.Is(err, yt.ErrLiveSubscriptionsData):
		return errFollowsData
	default:
		return errFollowsRequest
	}
}

func (p *Provider) subscriptionVideo(ctx context.Context, id string) (yt.Video, error) {
	lookup := p.svc.Watch
	if svc, ok := p.svc.(interface {
		LiveWatch(context.Context, string) (*yt.WatchSession, error)
	}); ok {
		lookup = svc.LiveWatch
	}
	sess, err := lookup(ctx, id)
	if ctx.Err() != nil {
		return yt.Video{}, ctx.Err()
	}
	if err != nil {
		return yt.Video{}, followsRequestError(err)
	}
	if sess == nil || sess.VideoID != "" && sess.VideoID != id {
		return yt.Video{}, errFollowsData
	}
	if sess.NeedSignIn || sess.PlayabilityErr == "LOGIN_REQUIRED" {
		return yt.Video{}, errFollowsLogin
	}
	if sess.PlayabilityErr != "" && sess.PlayabilityErr != "LIVE_STREAM_OFFLINE" {
		return yt.Video{}, errFollowsData
	}
	v := sess.Detail.Video
	if v.ID != "" && v.ID != id {
		return yt.Video{}, errFollowsData
	}
	v.IsLive = sess.IsLive && sess.PlayabilityErr == ""
	if v.IsLive && !live.IsYouTubeChannelID(v.ChannelID) {
		return yt.Video{}, errFollowsData
	}
	return v, nil
}
