package youtube

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"douyin/internal/live"
	"douyin/internal/yt"
)

type subscriptionsService struct {
	*testService
	pages   map[string]yt.FeedPage
	cursors []string
	fetch   func(context.Context, string) (yt.FeedPage, error)
}

func (s *subscriptionsService) Subscriptions(ctx context.Context, cursor string) (yt.FeedPage, error) {
	s.cursors = append(s.cursors, cursor)
	if s.fetch != nil {
		return s.fetch(ctx, cursor)
	}
	return s.pages[cursor], s.err
}

type liveSubscriptionsService struct {
	*subscriptionsService
	liveCalls []string
}

type subscriptionWatchService struct {
	*subscriptionsService
	watch func(context.Context, string) (*yt.WatchSession, error)
}

func (s *subscriptionWatchService) LiveWatch(ctx context.Context, id string) (*yt.WatchSession, error) {
	return s.watch(ctx, id)
}

func (s *liveSubscriptionsService) LiveSubscriptions(ctx context.Context, cursor string) (yt.FeedPage, error) {
	s.liveCalls = append(s.liveCalls, cursor)
	if s.fetch != nil {
		return s.fetch(ctx, cursor)
	}
	return s.pages[cursor], s.err
}

func TestAccountFollowsSubscriptionsAndStableChannelIdentity(t *testing.T) {
	const lower = "UCabCdEfGhIjKlMnOpQrStUv"
	const upper = "UCAbCdEfGhIjKlMnOpQrStUv"
	for _, optional := range []bool{false, true} {
		t.Run(fmt.Sprint(optional), func(t *testing.T) {
			s := &subscriptionsService{testService: &testService{session: true}, pages: map[string]yt.FeedPage{
				"": {Items: []yt.Video{
					{ID: "past0000001", ChannelID: channel},
					{ID: "live0000001", ChannelID: channel, Title: "First", Cover: "cover", IsLive: true},
					{ID: "live0000002", ChannelID: channel, Title: "Same channel", IsLive: true},
				}, Continuation: "next", HasMore: true, Channels: []yt.SubChannel{{ID: channel, Name: "Music", Avatar: "avatar"}}},
				"next": {Items: []yt.Video{
					{ID: "live0000001", ChannelID: channel, IsLive: true},
					{ID: "live0000003", ChannelID: other, Author: "Other", IsLive: true},
					{ID: "live0000004", ChannelID: upper, IsLive: true},
					{ID: "live0000005", ChannelID: lower, IsLive: true},
				}},
			}}
			var svc yt.Service = s
			opt := &liveSubscriptionsService{subscriptionsService: s}
			if optional {
				svc = opt
			}
			got := New(svc).AccountFollows(t.Context())
			if got.Sync != live.FollowSynced || got.Err != nil || got.Platform != live.PlatformYouTube || len(got.Rooms) != 4 || len(s.calls) != 0 {
				t.Fatalf("follows = %+v, watch=%v", got, s.calls)
			}
			if r := got.Rooms[0]; r.RoomID != channel || r.RealRoomID != "live0000001" || r.Anchor != "Music" || r.Avatar != "avatar" || r.Cover != "cover" || r.Title != "First" || r.State != live.StateLive || r.CheckedAt.IsZero() {
				t.Fatalf("clickable room = %+v", r)
			}
			if optional {
				if len(s.cursors) != 0 || !slices.Equal(opt.liveCalls, []string{"", "next"}) {
					t.Fatalf("optional calls=%v fallback=%v", opt.liveCalls, s.cursors)
				}
			} else if !slices.Equal(s.cursors, []string{"", "next"}) {
				t.Fatalf("fallback calls=%v", s.cursors)
			}
		})
	}
}

func TestAccountFollowsOnlyLooksUpMissingLiveChannel(t *testing.T) {
	s := &subscriptionsService{testService: &testService{session: true}, pages: map[string]yt.FeedPage{
		"": {Items: []yt.Video{
			{ID: "past0000001"},
			{ID: "live0000001", IsLive: true},
			{ID: "live0000001", IsLive: true},
			{ID: "live0000002", ChannelID: other, IsLive: true},
		}},
	}}
	got := New(s).AccountFollows(t.Context())
	if got.Sync != live.FollowSynced || got.Err != nil || len(got.Rooms) != 2 || got.Rooms[0].RoomID != channel || !slices.Equal(s.calls, []string{"live0000001"}) {
		t.Fatalf("missing channel follows = %+v watch=%v", got, s.calls)
	}
	// An ID from a malformed card must not be replaced by a guessed channel.
	s.pages[""] = yt.FeedPage{Items: []yt.Video{{ID: "live0000001", ChannelID: "@same-name", IsLive: true}}}
	s.calls = nil
	got = New(s).AccountFollows(t.Context())
	if got.Sync != live.FollowFailed || got.Err != errFollowsData || len(s.calls) != 0 {
		t.Fatalf("invalid channel = %+v watch=%v", got, s.calls)
	}
}

func TestAccountFollowsFailuresAreNotEmptySuccess(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fetch func(context.Context, string) (yt.FeedPage, error)
		want  error
	}{
		{"expired", func(context.Context, string) (yt.FeedPage, error) { return yt.FeedPage{}, yt.ErrNeedLogin }, yt.ErrNeedLogin},
		{"network", func(context.Context, string) (yt.FeedPage, error) {
			return yt.FeedPage{}, errors.New("GET https://private.test/?oauth_token=secret")
		}, errFollowsRequest},
		{"unsupported feed", func(context.Context, string) (yt.FeedPage, error) { return yt.FeedPage{}, yt.ErrLiveSubscriptionsData }, errFollowsData},
		{"missing cursor", func(context.Context, string) (yt.FeedPage, error) { return yt.FeedPage{HasMore: true}, nil }, errFollowsData},
		{"repeated cursor", func(context.Context, string) (yt.FeedPage, error) {
			return yt.FeedPage{Continuation: "loop", HasMore: true}, nil
		}, errFollowsData},
		{"page limit", func(_ context.Context, cursor string) (yt.FeedPage, error) {
			return yt.FeedPage{Continuation: cursor + "x", HasMore: true}, nil
		}, errFollowsLimit},
		{"cancel error", func(context.Context, string) (yt.FeedPage, error) { return yt.FeedPage{}, context.Canceled }, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &subscriptionsService{testService: &testService{session: true}, fetch: tc.fetch}
			got := New(s).AccountFollows(t.Context())
			if got.Sync != live.FollowFailed || !errors.Is(got.Err, tc.want) || len(got.Rooms) != 0 || len(s.cursors) > yt.LiveSubscriptionPages {
				t.Fatalf("failure=%+v calls=%v", got, s.cursors)
			}
			for _, secret := range []string{"https://", "oauth", "token", "secret"} {
				if strings.Contains(got.Err.Error(), secret) {
					t.Fatalf("leaked %s: %v", secret, got.Err)
				}
			}
		})
	}
	// A later failure discards partial results rather than presenting a complete
	// account snapshot that would silently remove unvisited subscriptions.
	s := &subscriptionsService{testService: &testService{session: true}}
	s.fetch = func(_ context.Context, cursor string) (yt.FeedPage, error) {
		if cursor != "" {
			return yt.FeedPage{}, errors.New("private URL")
		}
		return yt.FeedPage{Items: []yt.Video{{ID: "live0000001", ChannelID: channel, IsLive: true}}, Continuation: "next"}, nil
	}
	if got := New(s).AccountFollows(t.Context()); got.Sync != live.FollowFailed || len(got.Rooms) != 0 {
		t.Fatalf("partial result=%+v", got)
	}
}

func TestAccountFollowsSignedOutEmptyAndCanceled(t *testing.T) {
	s := &subscriptionsService{testService: &testService{}}
	if got := New(s).AccountFollows(t.Context()); got.Sync != live.FollowSignedOut || len(s.cursors) != 0 {
		t.Fatalf("signed out=%+v", got)
	}
	s.session = true
	if got := New(s).AccountFollows(t.Context()); got.Sync != live.FollowSynced || got.Err != nil || len(got.Rooms) != 0 {
		t.Fatalf("empty=%+v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.cursors = nil
	if got := New(s).AccountFollows(ctx); got.Sync != live.FollowFailed || !errors.Is(got.Err, context.Canceled) || len(s.cursors) != 0 {
		t.Fatalf("canceled=%+v", got)
	}
	s.fetch = func(context.Context, string) (yt.FeedPage, error) { s.session = false; return yt.FeedPage{}, nil }
	if got := New(s).AccountFollows(t.Context()); got.Sync != live.FollowFailed || !errors.Is(got.Err, yt.ErrNeedLogin) {
		t.Fatalf("logout=%+v", got)
	}
}

func TestAccountFollowsRetainsLiveRoomsAtHistoryPageLimit(t *testing.T) {
	s := &subscriptionsService{testService: &testService{session: true}}
	s.fetch = func(_ context.Context, cursor string) (yt.FeedPage, error) {
		return yt.FeedPage{
			Items:        []yt.Video{{ID: "live0000001", ChannelID: channel, IsLive: true}},
			Continuation: cursor + "x", HasMore: true,
		}, nil
	}
	got := New(s).AccountFollows(t.Context())
	if got.Sync != live.FollowSynced || !got.Partial || got.Err != nil || len(got.Rooms) != 1 || len(s.cursors) != yt.LiveSubscriptionPages {
		t.Fatalf("bounded feed = %+v calls=%v", got, s.cursors)
	}
}

func TestAccountFollowsMetadataUsesSharedBudget(t *testing.T) {
	s := &subscriptionsService{testService: &testService{session: true}}
	var cards []yt.Video
	for i := range yt.LiveSubscriptionPages + 1 {
		cards = append(cards, yt.Video{ID: fmt.Sprintf("live%07d", i), IsLive: true})
	}
	cards = append(cards, yt.Video{ID: "live1234567", ChannelID: other, IsLive: true})
	s.pages = map[string]yt.FeedPage{"": {Items: cards}}
	got := New(s).AccountFollows(t.Context())
	if !got.Partial || len(got.Rooms) != 2 || len(s.calls)+len(s.cursors) != yt.LiveSubscriptionPages {
		t.Fatalf("partial metadata: %+v, lookups=%d", got, len(s.calls))
	}
}

func TestAccountFollowsMissingChannelMetadataBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		sess *yt.WatchSession
		err  error
		want error
	}{
		{"nil session", nil, nil, errFollowsData},
		{"wrong video", &yt.WatchSession{VideoID: "other000001"}, nil, errFollowsData},
		{"wrong detail", &yt.WatchSession{Detail: yt.VideoDetail{Video: yt.Video{ID: "other000001"}}}, nil, errFollowsData},
		{"missing channel", &yt.WatchSession{IsLive: true}, nil, errFollowsData},
		{"login required", &yt.WatchSession{NeedSignIn: true}, nil, yt.ErrNeedLogin},
		{"request expired", nil, yt.ErrNeedLogin, yt.ErrNeedLogin},
		{"network", nil, errors.New("https://private.test/oauth_token=secret"), errFollowsRequest},
		{"ended", &yt.WatchSession{PlayabilityErr: "LIVE_STREAM_OFFLINE"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &subscriptionWatchService{subscriptionsService: &subscriptionsService{testService: &testService{session: true}, pages: map[string]yt.FeedPage{"": {Items: []yt.Video{{ID: "live0000001", IsLive: true}}}}}}
			s.watch = func(context.Context, string) (*yt.WatchSession, error) { return tc.sess, tc.err }
			got := New(s).AccountFollows(t.Context())
			if !errors.Is(got.Err, tc.want) || got.Sync != live.FollowSynced && tc.want == nil || got.Sync != live.FollowFailed && tc.want != nil || len(got.Rooms) != 0 {
				t.Fatalf("metadata boundary=%+v", got)
			}
		})
	}
}
