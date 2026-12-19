package livehub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/live"
)

type desktopTestProvider struct {
	platform live.Platform
	checked  []string
}

func (p *desktopTestProvider) Platform() live.Platform { return p.platform }
func (p *desktopTestProvider) CheckStatus(_ context.Context, id string) (live.RoomStatus, error) {
	p.checked = append(p.checked, id)
	return live.RoomStatus{Platform: p.platform, RoomID: id, State: live.StateLive}, nil
}
func (p *desktopTestProvider) ResolveStream(_ context.Context, req live.StreamRequest) (live.StreamPlan, error) {
	return live.StreamPlan{Platform: p.platform, RoomID: req.RoomID, RealRoomID: req.VideoID, State: live.StateLive}, nil
}
func (p *desktopTestProvider) ConnectDanmaku(_ context.Context, id string, emit func(live.DanmakuMsg)) error {
	emit(live.DanmakuMsg{Platform: p.platform, Text: id})
	return nil
}

type desktopTestResolver struct {
	*desktopTestProvider
	resolve func(live.ParsedInput) (live.ParsedInput, error)
}

func (p *desktopTestResolver) ResolveInput(_ context.Context, in live.ParsedInput) (live.ParsedInput, error) {
	return p.resolve(in)
}

type desktopTestSearcher struct {
	*desktopTestProvider
	rooms   []live.SearchRoom
	keyword string
	limit   int
}

func (p *desktopTestSearcher) Search(_ context.Context, keyword string, limit int) ([]live.SearchRoom, error) {
	p.keyword, p.limit = keyword, limit
	return p.rooms, nil
}

func TestDesktopProvidersAreOptInAndCannotReplaceOriginalPlatforms(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	bare, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	yt := &desktopTestProvider{platform: live.PlatformYouTube}
	tw := &desktopTestProvider{platform: live.PlatformTwitch}
	rogue := &desktopTestProvider{platform: live.PlatformHuya}
	h, err := New(Config{DesktopProviders: []live.Provider{nil, yt, tw, rogue}})
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []live.Platform{live.PlatformHuya, live.PlatformDouyu, live.PlatformBili, live.PlatformDouyin, live.PlatformTwitch} {
		before, ok := bare.Provider(platform)
		after, configured := h.Provider(platform)
		if !ok || !configured || before.Platform() != platform || after.Platform() != platform || reflect.TypeOf(before) != reflect.TypeOf(after) || after == rogue || after == tw {
			t.Errorf("original provider %s changed: bare=%T injected=%T", platform, before, after)
		}
		parsed, err := h.ResolveInput(t.Context(), string(platform)+":123", "")
		if err != nil || !parsed.OK || parsed.Platform != platform || parsed.RoomID != "123" {
			t.Errorf("original input %s: %+v, %v", platform, parsed, err)
		}
	}
	if _, ok := bare.Provider(live.PlatformYouTube); ok {
		t.Error("default hub exposes YouTube")
	}
	if got, ok := h.Provider(live.PlatformYouTube); !ok || got != yt {
		t.Fatalf("injected YouTube provider = %v, %v", got, ok)
	}
	if _, err := bare.ResolveInput(t.Context(), "youtube:@Example", ""); !errors.Is(err, live.ErrInvalidInput) {
		t.Error("default hub accepted YouTube input")
	}
	if _, err := bare.CheckStatus(t.Context(), live.PlatformYouTube, "example"); err == nil {
		t.Error("default hub checked YouTube")
	}
	if rooms, err := h.Search(t.Context(), "example", live.PlatformYouTube); err != nil || len(rooms) != 0 {
		t.Errorf("provider without optional search: rooms=%+v err=%v", rooms, err)
	}
	if _, err := h.CheckStatus(t.Context(), live.PlatformYouTube, "example"); err != nil || len(yt.checked) != 1 {
		t.Errorf("injected status: calls=%v err=%v", yt.checked, err)
	}
	plan, err := h.ResolveStream(t.Context(), live.StreamRequest{Platform: live.PlatformYouTube, RoomID: "example", VideoID: "AbCdEfGhI_1"})
	if err != nil || plan.Platform != live.PlatformYouTube || plan.RealRoomID != "AbCdEfGhI_1" {
		t.Errorf("injected stream = %+v, %v", plan, err)
	}
	var msg live.DanmakuMsg
	if err := h.ConnectDanmaku(t.Context(), live.PlatformYouTube, "example", func(m live.DanmakuMsg) { msg = m }); err != nil || msg.Platform != live.PlatformYouTube || msg.Text != "example" {
		t.Errorf("injected chat = %+v, %v", msg, err)
	}
	if got := bare.CheckStatuses(t.Context(), []live.Channel{{Platform: live.PlatformYouTube, RoomID: "UCAbCdEfGhIjKlMnOpQrStUv"}}); len(got) != 0 {
		t.Errorf("default hub polled desktop follows: %+v", got)
	}
}

func TestDesktopResolveInputUsesOptionalResolver(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	const channel = "UCAbCdEfGhIjKlMnOpQrStUv"
	wantErr := errors.New("channel unavailable")
	resolver := &desktopTestResolver{desktopTestProvider: &desktopTestProvider{platform: live.PlatformYouTube}}
	resolver.resolve = func(in live.ParsedInput) (live.ParsedInput, error) {
		if in.Platform != live.PlatformYouTube || in.RoomID != "@Example" || !in.OK {
			t.Fatalf("resolver input = %+v", in)
		}
		in.RoomID, in.VideoID = channel, "AbCdEfGhI_1"
		return in, nil
	}
	h, err := New(Config{DesktopProviders: []live.Provider{resolver}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.ResolveInput(t.Context(), "youtube:@Example", "")
	if err != nil || got.RoomID != channel || got.VideoID != "AbCdEfGhI_1" {
		t.Fatalf("resolved input = %+v, %v", got, err)
	}
	got, err = h.ResolveInput(t.Context(), "https://www.twitch.tv/Example/videos", "")
	if err != nil || !got.OK || got.Platform != live.PlatformTwitch || got.RoomID != "example" {
		t.Fatalf("upstream Twitch input = %+v, %v", got, err)
	}
	resolver.resolve = func(live.ParsedInput) (live.ParsedInput, error) { return live.ParsedInput{}, wantErr }
	if _, err := h.ResolveInput(t.Context(), "youtube:@Example", ""); !errors.Is(err, wantErr) {
		t.Fatalf("resolver error = %v, want %v", err, wantErr)
	}
}

func TestDesktopYouTubeSearchPreservesChannelCaseAndDistinctBroadcasts(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	const upper, lower = "UCAbCdEfGhIjKlMnOpQrStUv", "UCabCdEfGhIjKlMnOpQrStUv"
	yt := &desktopTestSearcher{desktopTestProvider: &desktopTestProvider{platform: live.PlatformYouTube}, rooms: []live.SearchRoom{
		{Platform: live.PlatformYouTube, RoomID: upper, VideoID: "AbCdEfGhI_1", State: live.StateLive},
		{Platform: live.PlatformYouTube, RoomID: upper, VideoID: "AbCdEfGhI_2", State: live.StateLive},
		{Platform: live.PlatformYouTube, RoomID: lower, VideoID: "AbCdEfGhI_1", State: live.StateLive},
		{Platform: live.PlatformYouTube, RoomID: upper, VideoID: "AbCdEfGhI_1", State: live.StateLive},
	}}
	// Keep every original platform local, including the upstream Twitch client.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/huya":
			_, _ = w.Write([]byte(`{"response":{"1":{"docs":[{"room_id":11,"game_nick":"huya","gameLiveOn":true}]}}}`))
		case "/gql":
			_, _ = w.Write([]byte(`{"data":{"exact":{"login":"Example","stream":{"title":"Twitch"}},"searchFor":{"channels":{"items":[{"login":"example","stream":{"title":"Duplicate"}}]}}}}`))
		default:
			_, _ = w.Write([]byte(`{"error":0,"data":{"relateShow":[{"rid":22,"nickName":"douyu","isLive":1}]}}`))
		}
	}))
	defer srv.Close()
	h, err := New(Config{HTTPClient: srv.Client(), Bili: &stubBiliService{searchRooms: []bili.LiveRoom{{RoomID: 33, LiveStatus: 1}}}, DesktopProviders: []live.Provider{yt}})
	if err != nil {
		t.Fatal(err)
	}
	h.Huya().SetSearchAPIURL(srv.URL + "/huya")
	h.Douyu().WebBaseURL = srv.URL
	h.Twitch().GQLURL = srv.URL + "/gql"
	rooms, err := h.Search(t.Context(), "  example  ", live.PlatformYouTube)
	if err != nil || len(rooms) != 3 || yt.keyword != "example" || yt.limit != 20 {
		t.Fatalf("single-platform search = %+v, %v (keyword=%q limit=%d)", rooms, err, yt.keyword, yt.limit)
	}
	for i, want := range yt.rooms[:3] {
		if rooms[i] != want {
			t.Errorf("search result %d = %+v, want %+v", i, rooms[i], want)
		}
	}
	rooms, err = h.Search(t.Context(), "example", "")
	counts := map[live.Platform]int{}
	for _, room := range rooms {
		counts[room.Platform]++
	}
	wantCounts := map[live.Platform]int{live.PlatformHuya: 1, live.PlatformDouyu: 1, live.PlatformBili: 1, live.PlatformYouTube: 3, live.PlatformTwitch: 1}
	if err != nil || !reflect.DeepEqual(counts, wantCounts) || yt.limit != 10 {
		t.Fatalf("all-platform search counts=%v, want %v; err=%v limit=%d", counts, wantCounts, err, yt.limit)
	}
}

func TestDesktopYouTubeStatusesAlongsideOriginalProviders(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"user":{"login":"example","stream":{"title":"Twitch"}}}}`))
	}))
	defer srv.Close()
	yt := &desktopTestProvider{platform: live.PlatformYouTube}
	h, err := New(Config{HTTPClient: srv.Client(), Bili: &stubBiliService{batch: map[int64]bili.LiveRoomBaseInfo{6: {RoomID: 5566, LiveStatus: 1}}}, DesktopProviders: []live.Provider{yt}})
	if err != nil {
		t.Fatal(err)
	}
	h.Twitch().GQLURL = srv.URL
	statuses := h.CheckStatuses(t.Context(), []live.Channel{
		{ID: "twitch-follow", Platform: live.PlatformTwitch, RoomID: "Example"},
		{ID: "bili-follow", Platform: live.PlatformBili, RoomID: "6"},
		{ID: "yt-follow", Platform: live.PlatformYouTube, RoomID: "UCAbCdEfGhIjKlMnOpQrStUv"},
	})
	if len(statuses) != 3 || statuses["twitch-follow"].State != live.StateLive || statuses["twitch-follow"].RoomID != "example" || statuses["bili-follow"].RealRoomID != "5566" || statuses["yt-follow"].State != live.StateLive || len(yt.checked) != 1 {
		t.Fatalf("provider statuses = %+v, YouTube calls=%v", statuses, yt.checked)
	}
}
