package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

type fakeDongpianInstance struct {
	plugin.BaseInstance
	mu            sync.Mutex
	cfg           plugin.RuntimeConfig
	reconfigs     []plugin.RuntimeConfig
	cookie        string
	detailCalls   int
	episodesCalls int
	resolveCalls  []string
	aiSearchCalls []string
	cdnBase       string
	built         bool
}

func (f *fakeDongpianInstance) Reconfigure(cfg plugin.RuntimeConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = cfg
	f.reconfigs = append(f.reconfigs, cfg)
	return nil
}

func (f *fakeDongpianInstance) HomeFeed(_ context.Context, cursor string) (plugin.HomeFeed, error) {
	if cursor == "c2" {
		return plugin.HomeFeed{
			Sections: []plugin.FeedSection{
				{
					ID:    "sec_more",
					Title: "高分神作",
					Cards: []plugin.CatalogCard{
						{ID: "av_movie_interstellar", Title: "星际穿越", ContentKind: "movie", Year: 2014, Area: "美国", PosterURL: "https://gimg0.baidu.com/interstellar.webp", Score: "9.4"},
					},
				},
			},
		}, nil
	}
	return plugin.HomeFeed{
		Sections: []plugin.FeedSection{
			{
				ID:    "feed_sec_everyone_watching",
				Title: "大家都在看",
				Cards: []plugin.CatalogCard{
					{
						ID:          "av_fanren_s1",
						WorkID:      "aw_fanren",
						Title:       "凡人修仙传",
						ContentKind: "anime",
						Year:        2020,
						Area:        "中国大陆",
						Genres:      []string{"动画", "奇幻"},
						Directors:   []string{"伍镇焯"},
						PosterURL:   "https://gimg0.baidu.com/fanren.webp",
						Remarks:     "更新至203集",
						Score:       "9.6",
						Playable:    true,
					},
				},
			},
		},
		NextCursor: "c2",
		HasMore:    true,
	}, nil
}

func (f *fakeDongpianInstance) BrowseCatalog(_ context.Context, q plugin.BrowseQuery) (plugin.BrowsePage, error) {
	if q.Query != "" {
		if strings.Contains(q.Query, "凡人") {
			return plugin.BrowsePage{
				Cards: []plugin.CatalogCard{
					{ID: "av_fanren_s1", Title: "凡人修仙传", ContentKind: "anime", Year: 2020, Area: "中国大陆", PosterURL: "https://gimg0.baidu.com/fanren.webp"},
					{ID: "av_fanren_s2", Title: "凡人修仙传 星海飞驰篇", ContentKind: "anime", Year: 2023, Area: "中国大陆"},
					{ID: "av_fanren_movie", Title: "凡人修仙传 特别篇", ContentKind: "anime", Year: 2022, Area: "中国大陆"},
				},
				Page:    q.Page,
				HasMore: q.Page == 1,
			}, nil
		}
		return plugin.BrowsePage{
			Cards: []plugin.CatalogCard{
				{ID: "av_fast_hit", Title: "星际探索", ContentKind: "movie", Year: 2019, Area: "美国"},
			},
			Page: q.Page,
		}, nil
	}
	return plugin.BrowsePage{
		Cards: []plugin.CatalogCard{
			{
				ID:          "av_cat_" + q.Kind,
				Title:       "分类片单:" + q.Kind + ":" + q.Sort + ":" + q.Area + ":" + q.Year,
				ContentKind: q.Kind,
				Year:        2025,
				Area:        q.Area,
				Remarks:     "HD",
			},
		},
		Page:    q.Page,
		HasMore: q.Page == 1,
	}, nil
}

func (f *fakeDongpianInstance) Suggest(_ context.Context, prefix string) ([]plugin.Suggestion, error) {
	if prefix == "" {
		return []plugin.Suggestion{
			{Label: "凡人修仙传", VariantID: "av_fanren_s1", Playable: true},
			{Label: "疾风劲草", VariantID: "av_jifeng", Playable: true},
		}, nil
	}
	return []plugin.Suggestion{
		{Label: prefix + " 第一季", VariantID: "av_fanren_s1", Playable: true},
		{Label: prefix + " 特别篇", VariantID: "av_fanren_sp", Playable: true},
	}, nil
}

func (f *fakeDongpianInstance) ShortDramaFeed(_ context.Context, sort, cursor string, limit int) (plugin.ShortDramaFeed, error) {
	return plugin.ShortDramaFeed{
		Items: []plugin.ShortDramaItem{
			{
				Card: plugin.CatalogCard{
					ID:          "av_short_work_1",
					Title:       "小苦瓜勇闯东北",
					ContentKind: "short_drama",
					PosterURL:   "https://gimg0.baidu.com/short1.webp",
					Remarks:     "全80集",
					Actors:      []string{"小苦瓜"},
				},
				Entry: plugin.PlaybackEntry{
					EpisodeID:     "av_short_ep_1",
					Token:         "av_short_tok_1",
					DisplayName:   "第1集",
					EpisodeNumber: 1,
					ProviderID:    "official-o",
				},
			},
		},
		NextCursor: "sc2",
		HasMore:    cursor == "",
	}, nil
}

func (f *fakeDongpianInstance) WatchCalendar(_ context.Context, kind string) ([]plugin.CalendarDay, error) {
	return []plugin.CalendarDay{
		{
			Day:   "mon",
			Label: "周一追剧",
			Cards: []plugin.CatalogCard{
				{ID: "av_fanren_s1", Title: "凡人修仙传", ContentKind: "anime", Remarks: "更新至203集"},
			},
		},
	}, nil
}

func (f *fakeDongpianInstance) Detail(_ context.Context, variantID string) (plugin.WorkDetail, error) {
	f.mu.Lock()
	f.detailCalls++
	f.mu.Unlock()
	return plugin.WorkDetail{
		Card: plugin.CatalogCard{
			ID:          variantID,
			WorkID:      "aw_fanren",
			Title:       "凡人修仙传",
			ContentKind: "anime",
			Year:        2020,
			Area:        "中国大陆",
			Genres:      []string{"动画", "奇幻"},
			Actors:      []string{"钱文青", "杨天翔"},
			Directors:   []string{"伍镇焯"},
			PosterURL:   "https://gimg0.baidu.com/fanren.webp",
			Remarks:     "更新至2集",
			Score:       "9.6",
		},
		Description:         "山村穷小子韩立踏入修仙之路",
		CurrentEpisodeCount: 2,
		TotalEpisodeCount:   2,
		EpisodeProgressText: "更新至第2集",
		Variants: []plugin.SeasonVariant{
			{ID: variantID, Title: "凡人修仙传 风起天南", Season: "第1季", Remarks: "已完结"},
			{ID: "av_fanren_s2", Title: "凡人修仙传 星海飞驰", Season: "第2季", Remarks: "热播中"},
		},
	}, nil
}

func (f *fakeDongpianInstance) Episodes(ctx context.Context, variantID string, offset, limit int) (plugin.EpisodePage, error) {
	eps, _ := f.AllEpisodes(ctx, variantID)
	return plugin.EpisodePage{Episodes: eps, Offset: offset, Limit: limit, TotalCount: len(eps)}, nil
}

func (f *fakeDongpianInstance) AllEpisodes(_ context.Context, variantID string) ([]plugin.EpisodeItem, error) {
	f.mu.Lock()
	f.episodesCalls++
	f.mu.Unlock()
	return []plugin.EpisodeItem{
		{ID: "av_ep_101", Number: 1, Title: "第1集 七玄门", Token: "av_tok_101"},
		{ID: "av_ep_102", Number: 2, Title: "第2集 墨大夫", Token: "av_tok_102"},
	}, nil
}

func (f *fakeDongpianInstance) ResolveEpisode(_ context.Context, episodeToken string) (plugin.EpisodeResolve, error) {
	return plugin.EpisodeResolve{
		EpisodeID:    "av_ep_101",
		EpisodeToken: episodeToken,
		DisplayName:  "第1集 七玄门",
		Lines: []plugin.LineOption{
			{ID: "l1", ProviderID: "official-v", Label: "1080P-官方V", URLKind: "resolve_ticket", ResolveRequired: true, PreferenceWeight: 1000},
			{ID: "l2", ProviderID: "mdzy", Label: "魔都直连", URL: f.cdnBase + "/ok/direct-" + episodeToken + ".m3u8", URLKind: "m3u8", ResolveRequired: false, PreferenceWeight: 500},
		},
	}, nil
}

func (f *fakeDongpianInstance) ResolvePlayable(_ context.Context, episodeToken, preferredProviderID string) (plugin.ResolvedStream, error) {
	f.mu.Lock()
	f.resolveCalls = append(f.resolveCalls, episodeToken+":"+preferredProviderID)
	f.mu.Unlock()

	lines := []plugin.LineOption{
		{ID: "l1", ProviderID: "official-v", Label: "1080P-官方V", URLKind: "mp4", ResolveRequired: true, PreferenceWeight: 1000},
		{ID: "l2", ProviderID: "bytevod-lv5", Label: "专享4K-Y", URLKind: "m3u8", ResolveRequired: true, PreferenceWeight: 980},
		{ID: "l3", ProviderID: "mdzy", Label: "魔都直连", URL: f.cdnBase + "/ok/direct-" + episodeToken + ".m3u8", URLKind: "m3u8", ResolveRequired: false, PreferenceWeight: 500},
	}

	if episodeToken == "av_short_tok_1" {
		return plugin.ResolvedStream{
			StreamURL:    f.cdnBase + "/ok/short-1.mp4",
			URLKind:      "mp4",
			ProviderID:   "official-o",
			Label:        "1080P-专享O",
			EpisodeID:    "av_short_ep_1",
			EpisodeToken: episodeToken,
			DisplayName:  "第1集",
			Lines:        lines,
		}, nil
	}

	if preferredProviderID == "bytevod-lv5" {
		return plugin.ResolvedStream{
			StreamURL:    f.cdnBase + "/ok/hls-" + episodeToken + ".m3u8",
			URLKind:      "m3u8",
			ProviderID:   "bytevod-lv5",
			Label:        "专享4K-Y",
			EpisodeID:    "av_ep_102",
			EpisodeToken: episodeToken,
			DisplayName:  "第2集 墨大夫",
			Lines:        lines,
		}, nil
	}

	return plugin.ResolvedStream{
		StreamURL:    f.cdnBase + "/ok/camouflaged-" + episodeToken + ".jpg",
		URLKind:      "mp4",
		ProviderID:   "official-v",
		Label:        "1080P-官方V",
		EpisodeID:    "av_ep_101",
		EpisodeToken: episodeToken,
		DisplayName:  "第1集 七玄门",
		Lines:        lines,
	}, nil
}

func (f *fakeDongpianInstance) Danmaku(_ context.Context, episodeID string) ([]plugin.DanmakuItem, error) {
	return []plugin.DanmakuItem{
		{TimeMs: 4500, Text: "韩天尊来了", Color: 0x00FF88, Mode: 1},
		{TimeMs: 12000, Text: "名场面打卡", Color: 0, Mode: 5},
		{TimeMs: 420000, Text: "第二段弹幕", Color: 0xFF0000, Mode: 1},
	}, nil
}

func (f *fakeDongpianInstance) AISearch(_ context.Context, prompt string, _ func(string)) (plugin.AISearchResult, error) {
	f.mu.Lock()
	f.aiSearchCalls = append(f.aiSearchCalls, prompt)
	f.mu.Unlock()
	return plugin.AISearchResult{
		Answer: "为你找到诺兰导演的硬核太空科幻电影《星际穿越》，讲述玉米地农场主穿越虫洞拯救人类的故事。",
		Cards: []plugin.CatalogCard{
			{ID: "av_fast_hit", Title: "星际探索", ContentKind: "movie", Year: 2019, Area: "美国"},
			{ID: "av_ai_interstellar", Title: "星际穿越", ContentKind: "movie", Year: 2014, Area: "美国", PosterURL: "https://gimg0.baidu.com/interstellar.webp", Score: "9.4"},
		},
	}, nil
}

func (f *fakeDongpianInstance) AuthStatus(context.Context) (plugin.AuthInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cookie != "" {
		return plugin.AuthInfo{SignedIn: true, UserID: "u_dp_1", Nickname: "懂片影迷", QuotaUsed: 30000, QuotaMax: 500000}, nil
	}
	return plugin.AuthInfo{SignedIn: false, IsGuest: true}, nil
}

func (f *fakeDongpianInstance) ImportCookie(raw string) error {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "ai_movie_session=") {
		return errors.New("缺少 ai_movie_session")
	}
	f.mu.Lock()
	f.cookie = raw
	dir := f.cfg.ProfileDir
	sessionFile := f.M.SessionFileName()
	f.mu.Unlock()
	if dir != "" {
		_ = os.MkdirAll(dir, 0o700)
		_ = os.WriteFile(filepath.Join(dir, sessionFile), []byte(raw), 0o600)
	}
	return nil
}

func (f *fakeDongpianInstance) Logout(context.Context) error {
	f.mu.Lock()
	f.cookie = ""
	dir := f.cfg.ProfileDir
	sessionFile := f.M.SessionFileName()
	f.mu.Unlock()
	if dir != "" {
		_ = os.Remove(filepath.Join(dir, sessionFile))
	}
	return nil
}

func registerFakeDongpian(t *testing.T, c *Core, cdnURL string) *fakeDongpianInstance {
	t.Helper()
	dm, ok := c.Plugins().Manifest("dongpian")
	if !ok {
		t.Fatal("builtin dongpian manifest missing from plugin.Registry")
	}
	fake := &fakeDongpianInstance{cdnBase: cdnURL}
	c.Plugins().RegisterCustom(dm, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		fake.mu.Lock()
		fake.M = m
		fake.Hist = h
		fake.cfg = cfg
		fake.built = true
		fake.mu.Unlock()
		return fake, nil
	})
	return fake
}

func TestModePluginDongpianVerticalSliceAndEndpoints(t *testing.T) {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/ok/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXTINF:5.0,\n/ok/seg0.ts\n#EXT-X-ENDLIST\n")
			return
		}
		http.ServeContent(w, r, "v.mp4", time.Time{}, strings.NewReader("FAKE-VIDEO:"+r.URL.Path))
	}))
	defer cdn.Close()

	c := startCore(t, Config{EnableRemoteWeb: true, DeviceName: "客厅电视"})
	fake := registerFakeDongpian(t, c, cdn.URL)

	// Lazy contract: cold start and GET /api/v1/modes do not instantiate the plugin until entered.
	var modesResp struct {
		Modes []ModeInfo `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &modesResp); st != http.StatusOK {
		t.Fatalf("GET /api/v1/modes status = %d", st)
	}
	if l := c.lazyModeOf(ModeDongpian); l == nil || l.loaded() != nil || fake.built {
		t.Fatal("ModeDongpian built before first mode request")
	}
	var dpInfo ModeInfo
	for _, mi := range modesResp.Modes {
		if mi.ID == ModeDongpian {
			dpInfo = mi
		}
	}
	if dpInfo.ID != ModeDongpian || !dpInfo.IsPlugin || dpInfo.Group != plugin.GroupVODDrama || dpInfo.IconURL != "/api/v1/modes/dongpian/icon" {
		t.Fatalf("unexpected dongpian ModeInfo: %+v", dpInfo)
	}

	// Mode icon endpoint serves embedded PNG bytes.
	iconResp, iconBytes := coverBytes(t, c, c.Info().APIBaseURL+"/api/v1/modes/dongpian/icon?token="+c.Info().Token, "image/png")
	if iconResp.StatusCode != http.StatusOK || iconResp.Header.Get("Content-Type") != "image/png" || len(iconBytes) == 0 {
		t.Fatalf("dongpian icon status=%d ct=%q len=%d", iconResp.StatusCode, iconResp.Header.Get("Content-Type"), len(iconBytes))
	}

	// 1. Channels
	var chResp struct {
		Channels []ChannelTab `json:"channels"`
	}
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/channels", nil, &chResp); st != http.StatusOK {
		t.Fatalf("channels status = %d", st)
	}
	wantChIDs := []string{"home", "short", "movie", "series", "anime", "variety", "calendar"}
	if len(chResp.Channels) != len(wantChIDs) {
		t.Fatalf("channels = %+v", chResp.Channels)
	}
	for i, wantID := range wantChIDs {
		if chResp.Channels[i].ID != wantID {
			t.Fatalf("channel[%d] = %+v, want ID %q", i, chResp.Channels[i], wantID)
		}
	}
	if chResp.Channels[1].Kind != "short_feed" || chResp.Channels[2].Kind != "grid" || chResp.Channels[6].Kind != "shelves" {
		t.Fatalf("unexpected channel kinds: %+v", chResp.Channels)
	}

	// 2. Home shelves, catalog grid with filters, and watch calendar
	var homeFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/feed?channel=home", nil, &homeFeed); st != http.StatusOK {
		t.Fatalf("home feed status = %d", st)
	}
	if len(homeFeed.Shelves) != 1 || homeFeed.Shelves[0].Aspect != Aspect2x3 || homeFeed.Shelves[0].Items[0].ID != "av_fanren_s1" || !homeFeed.HasMore || homeFeed.NextCursor != "c2" {
		t.Fatalf("home feed = %+v", homeFeed)
	}

	var movieFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/feed?channel=movie&filter="+url.QueryEscape("sort=heat_desc&area=美国&year=2025"), nil, &movieFeed); st != http.StatusOK {
		t.Fatalf("movie feed status = %d", st)
	}
	if len(movieFeed.Filters) != 3 || len(movieFeed.Items) != 1 || movieFeed.Items[0].Title != "分类片单:movie:heat_desc:美国:2025" || !movieFeed.HasMore {
		t.Fatalf("movie feed = %+v", movieFeed)
	}

	var calFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/feed?channel=calendar", nil, &calFeed); st != http.StatusOK || len(calFeed.Shelves) != 1 || calFeed.Shelves[0].Title != "周一追剧" {
		t.Fatalf("calendar feed: st=%d page=%+v", st, calFeed)
	}

	// 3. Short-drama feed + direct playback without Detail/AllEpisodes round-trip
	var shortFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/feed?channel=short", nil, &shortFeed); st != http.StatusOK || len(shortFeed.Items) != 1 {
		t.Fatalf("short feed: st=%d page=%+v", st, shortFeed)
	}
	shortCard := shortFeed.Items[0]
	if !shortCard.IsVertical || shortCard.Aspect != Aspect9x16 || shortCard.Extra["token"] != "av_short_tok_1" {
		t.Fatalf("short card = %+v", shortCard)
	}

	shortSess, shortBody := playAndFetch(t, c, PlayRequest{
		Source: ModeDongpian,
		ID:     shortCard.ID,
		Extra:  shortCard.Extra,
	})
	if shortBody != "FAKE-VIDEO:/ok/short-1.mp4" {
		t.Fatalf("short stream body = %q", shortBody)
	}
	if !shortSess.IsVertical || shortSess.StreamType != "mp4" || !shortSess.Danmaku.Supported {
		t.Fatalf("short session = %+v", shortSess)
	}
	fake.mu.Lock()
	if fake.detailCalls != 0 || fake.episodesCalls != 0 {
		t.Fatalf("short-drama direct play made unexpected detail=%d episodes=%d calls", fake.detailCalls, fake.episodesCalls)
	}
	fake.mu.Unlock()

	// 4. Detail with PlayFlag routes, encoded token|episodeID, and multi-season Related
	var det Detail
	if st := call(t, c, "GET", "/api/v1/modes/dongpian/detail?id=av_fanren_s1", nil, &det); st != http.StatusOK {
		t.Fatalf("detail status = %d", st)
	}
	if len(det.Routes) != 6 || det.Routes[0].ID != "auto" || det.Routes[0].Name != "智能优选" || det.Routes[3].ID != "bytevod-lv5" || det.Routes[5].ID != "direct" {
		t.Fatalf("detail routes = %+v", det.Routes)
	}
	if len(det.Routes[0].Episodes) != 2 || det.Routes[0].Episodes[0].ID != "av_tok_101|av_ep_101" {
		t.Fatalf("detail episodes = %+v", det.Routes[0].Episodes)
	}
	if len(det.Related) != 1 || det.Related[0].ID != "av_fanren_s2" || det.Related[0].Badge != "第2季" {
		t.Fatalf("detail related = %+v", det.Related)
	}

	// 5. VOD Play: camouflaged .jpg MP4, explicit 4K HLS line, and direct fallback line
	mp4Sess, mp4Body := playAndFetch(t, c, PlayRequest{
		Source:       ModeDongpian,
		ID:           "av_fanren_s1",
		RouteID:      "auto",
		EpisodeIndex: 0,
		EpisodeID:    det.Routes[0].Episodes[0].ID,
	})
	if mp4Body != "FAKE-VIDEO:/ok/camouflaged-av_tok_101.jpg" || mp4Sess.StreamType != "mp4" || len(mp4Sess.Qualities) != 3 {
		t.Fatalf("camouflaged mp4 session = %+v body=%q", mp4Sess, mp4Body)
	}

	var dm0, dm1 danmakuPage
	if st := call(t, c, "GET", mp4Sess.Danmaku.Endpoint+"&seg=0", nil, &dm0); st != http.StatusOK || len(dm0.Items) != 2 || dm0.Items[0].Text != "韩天尊来了" || dm0.Items[0].Color != "#00FF88" || dm0.Items[1].Color != "#FFFFFF" || dm0.Items[1].Mode != 5 {
		t.Fatalf("danmaku seg 0: st=%d items=%+v", st, dm0.Items)
	}
	if st := call(t, c, "GET", mp4Sess.Danmaku.Endpoint+"&seg=1", nil, &dm1); st != http.StatusOK || len(dm1.Items) != 1 || dm1.Items[0].Text != "第二段弹幕" {
		t.Fatalf("danmaku seg 1: st=%d items=%+v", st, dm1.Items)
	}

	directSess, directBody := playAndFetch(t, c, PlayRequest{
		Source:       ModeDongpian,
		ID:           "av_fanren_s1",
		RouteID:      "direct",
		EpisodeIndex: 0,
		EpisodeID:    det.Routes[5].Episodes[0].ID,
	})
	if directSess.StreamType != "hls" || !strings.Contains(directBody, "#EXTM3U") {
		t.Fatalf("direct fallback session = %+v body=%q", directSess, directBody)
	}

	hlsSess, hlsBody := playAndFetch(t, c, PlayRequest{
		Source:       ModeDongpian,
		ID:           "av_fanren_s1",
		RouteID:      "bytevod-lv5",
		EpisodeIndex: 1,
		EpisodeID:    det.Routes[3].Episodes[1].ID,
	})
	if hlsSess.StreamType != "hls" || !strings.Contains(hlsBody, "#EXTM3U") || hlsSess.CurrentEpisodeIndex != 1 {
		t.Fatalf("4K hls session = %+v body=%q", hlsSess, hlsBody)
	}

	// 6. Search (fast + natural-language AI search merge), explicit /ai_search, & Suggest / Hot
	var hotSug, prefixSug map[string][]string
	if st := call(t, c, "GET", "/api/v1/search/suggest?mode=dongpian", nil, &hotSug); st != http.StatusOK || len(hotSug["hot"]) != 2 {
		t.Fatalf("hot suggest: st=%d got=%+v", st, hotSug)
	}
	if st := call(t, c, "GET", "/api/v1/search/suggest?mode=dongpian&q="+url.QueryEscape("凡人"), nil, &prefixSug); st != http.StatusOK || len(prefixSug["suggestions"]) != 2 {
		t.Fatalf("prefix suggest: st=%d got=%+v", st, prefixSug)
	}

	var fastSearch searchPage
	if st := call(t, c, "GET", "/api/v1/search?mode=dongpian&q="+url.QueryEscape("凡人"), nil, &fastSearch); st != http.StatusOK || len(fastSearch.Sections[0].Items) != 3 {
		t.Fatalf("fast search: st=%d got=%+v", st, fastSearch)
	}
	fake.mu.Lock()
	if len(fake.aiSearchCalls) != 0 {
		t.Fatalf("unexpected AI search on 3-hit short query: %v", fake.aiSearchCalls)
	}
	fake.mu.Unlock()

	plotQuery := "一个农场主开飞船穿过虫洞去外星球找新家园的科幻电影"
	var aiSearch searchPage
	if st := call(t, c, "GET", "/api/v1/search?mode=dongpian&q="+url.QueryEscape(plotQuery), nil, &aiSearch); st != http.StatusOK {
		t.Fatalf("ai search status = %d", st)
	}
	gotCards := aiSearch.Sections[0].Items
	if len(gotCards) != 2 || gotCards[0].ID != "av_fast_hit" || gotCards[1].ID != "av_ai_interstellar" || gotCards[1].Badge != "AI找片" || !strings.Contains(gotCards[1].Subtitle, "星际穿越") {
		t.Fatalf("merged AI search cards = %+v", gotCards)
	}

	var directAI struct {
		Answer string      `json:"answer"`
		Items  []MediaCard `json:"items"`
	}
	if st := call(t, c, "POST", "/api/v1/modes/dongpian/ai_search", map[string]string{"prompt": plotQuery}, &directAI); st != http.StatusOK || !strings.Contains(directAI.Answer, "星际穿越") || len(directAI.Items) != 2 {
		t.Fatalf("POST /api/v1/modes/dongpian/ai_search: st=%d res=%+v", st, directAI)
	}

	// 7. Watch history persistence via dongpian-history.json + hub Aspect2x3 itemCard
	if st := call(t, c, "POST", "/api/v1/play/progress", ProgressReport{
		Source:       ModeDongpian,
		ID:           "av_fanren_s1",
		EpisodeIndex: 1,
		PositionSec:  315,
		DurationSec:  1440,
		Card:         det.Card,
	}, nil); st != http.StatusOK {
		t.Fatalf("progress status = %d", st)
	}

	histPath := filepath.Join(c.env.profileDir, "dongpian-history.json")
	deadline := time.Now().Add(3 * time.Second)
	var persisted plugin.HistoryEntry
	var foundHist bool
	for {
		if st, err := plugin.NewHistoryStore(histPath); err == nil {
			if e, ok := st.Get("av_fanren_s1"); ok && e.EpisodeNum == 2 && int(e.PositionSec) == 315 {
				persisted, foundHist = e, true
				break
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !foundHist || persisted.ProviderID != "bytevod-lv5" {
		t.Fatalf("persisted history entry = %+v (ok=%v)", persisted, foundHist)
	}

	var hubHist struct {
		Items []MediaCard `json:"items"`
	}
	if st := call(t, c, "GET", "/api/v1/hub/history?limit=5", nil, &hubHist); st != http.StatusOK || len(hubHist.Items) == 0 {
		t.Fatalf("hub history: st=%d items=%+v", st, hubHist.Items)
	}
	if hubHist.Items[0].Source != ModeDongpian || hubHist.Items[0].Aspect != Aspect2x3 || hubHist.Items[0].Subtitle != "看到第 2 集" {
		t.Fatalf("hub history card = %+v", hubHist.Items[0])
	}

	if st := call(t, c, "GET", "/api/v1/modes/dongpian/detail?id=av_fanren_s1", nil, &det); st != http.StatusOK || det.ResumeEpisodeIndex != 1 || det.ResumePositionSec != 315 || det.ResumeRouteID != "bytevod-lv5" {
		t.Fatalf("detail resume = route:%q ep:%d pos:%d", det.ResumeRouteID, det.ResumeEpisodeIndex, det.ResumePositionSec)
	}

	// 8. Proxy reconfiguration, Cookie ImportAuth, and Logout
	var patched Settings
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{"proxyUrl": "http://127.0.0.1:7890"}, &patched); st != http.StatusOK {
		t.Fatalf("patch proxy status = %d", st)
	}
	fake.mu.Lock()
	reconfigs := len(fake.reconfigs)
	lastProxy := ""
	if reconfigs > 0 {
		lastProxy = fake.reconfigs[reconfigs-1].ProxyURL
	}
	fake.mu.Unlock()
	if reconfigs == 0 || lastProxy != "http://127.0.0.1:7890" {
		t.Fatalf("SetProxy did not reconfigure plugin instance: count=%d proxy=%q", reconfigs, lastProxy)
	}

	var imported AuthState
	if st := call(t, c, "POST", "/api/v1/auth/dongpian/import", map[string]string{"cookie": "ai_movie_session=sess_tok_123"}, &imported); st != http.StatusOK || !imported.SignedIn || imported.Account != "懂片影迷" || !imported.CanImport || imported.CanQR {
		t.Fatalf("import auth: st=%d state=%+v", st, imported)
	}
	if st := call(t, c, "POST", "/api/v1/auth/dongpian/logout", nil, nil); st != http.StatusOK {
		t.Fatalf("logout status = %d", st)
	}
	var authMap struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/auth/status", nil, &authMap); st != http.StatusOK || authMap.Modes[ModeDongpian].SignedIn {
		t.Fatalf("auth status after logout: st=%d mode=%+v", st, authMap.Modes[ModeDongpian])
	}
}

func TestPluginCoverFetchHonorsManifestImageReferer(t *testing.T) {
	trustImageHosts(t)
	var gotReferer string
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, image.NewRGBA(image.Rect(0, 0, 4, 6)), nil); err != nil {
		t.Fatal(err)
	}
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBuf.Bytes())
	}))
	defer imgSrv.Close()

	c := startCore(t, Config{})
	coverURL := c.env.ImageURL(ModeDongpian, imgSrv.URL+"/gimg/poster.webp")
	resp, body := coverBytes(t, c, coverURL, "image/webp,image/jpeg")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, jpegBuf.Bytes()) {
		t.Fatalf("cover fetch status=%d len=%d", resp.StatusCode, len(body))
	}
	if gotReferer != "" {
		t.Fatalf("ModeDongpian cover sent Referer %q, want empty (no-referrer)", gotReferer)
	}
}

func TestParseOpenAndRemotePluginLinks(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	registerFakeDongpian(t, c, "")

	cases := map[string]openTarget{
		"https://www.dongpian.ai/player/av_Rc6xUdcbw0rx-EQBfp6FDpIgOdJrTqYt": {
			Source: ModeDongpian,
			ID:     "av_Rc6xUdcbw0rx-EQBfp6FDpIgOdJrTqYt",
			URL:    "https://www.dongpian.ai/player/av_Rc6xUdcbw0rx-EQBfp6FDpIgOdJrTqYt",
		},
		"分享好片 https://dongpian.ai/short-drama/av_TwPoHBin-TkAiZz60?from=share 快看": {
			Source: ModeDongpian,
			ID:     "av_TwPoHBin-TkAiZz60",
			URL:    "https://dongpian.ai/short-drama/av_TwPoHBin-TkAiZz60?from=share",
		},
		"https://www.dongpian.ai/player?id=av_QueryVariant12345": {
			Source: ModeDongpian,
			ID:     "av_QueryVariant12345",
			URL:    "https://www.dongpian.ai/player?id=av_QueryVariant12345",
		},
		"av_DirectTokenPaste1234": {
			Source: ModeDongpian,
			ID:     "av_DirectTokenPaste1234",
		},
	}
	for in, want := range cases {
		got, ok := c.parseOpen(in)
		if !ok || got != want {
			t.Errorf("c.parseOpen(%q) = %+v %v, want %+v", in, got, ok, want)
		}
	}

	events := dialWS(t, c, "/api/v1/events")
	base, key, _ := strings.Cut(c.Info().RemoteWebURL, "/remote?k=")

	postRemote := func(path string, payload any) int {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest("POST", base+"/remote/api/"+path, bytes.NewReader(b))
		req.Header.Set("X-Remote-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if st := postRemote("open", map[string]string{"text": "https://www.dongpian.ai/?q=凡人修仙传"}); st != http.StatusOK {
		t.Fatalf("remote open search link status = %d", st)
	}
	if ev := readEvent(t, events, EvRemoteSearch); ev["query"] != "凡人修仙传" || ev["mode"] != "dongpian" {
		t.Fatalf("remote search fallback event = %+v", ev)
	}

	if st := postRemote("cookie", map[string]any{
		"mode": "dongpian",
		"data": `[{"name":"ai_movie_session","value":"phone_cookie_tok"}]`,
	}); st != http.StatusOK {
		t.Fatalf("remote cookie import status = %d", st)
	}
	if ev := readEvent(t, events, EvAuthUpdated); ev["mode"] != "dongpian" || ev["signedIn"] != true {
		t.Fatalf("remote auth updated event = %+v", ev)
	}
}

func TestDynamicPluginHotInstallAndEndToEndFlow(t *testing.T) {
	t.Cleanup(func() { hub.UnregisterSource("novavod") })

	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "nova.mp4", time.Time{}, strings.NewReader("NOVA-STREAM:"+r.URL.Path))
	}))
	defer cdn.Close()

	c := startCore(t, Config{EnableRemoteWeb: true, DeviceName: "客厅电视"})

	novaManifest := plugin.Manifest{
		ID:          "novavod",
		Version:     "1.0.0",
		Name:        "NovaVOD",
		Label:       "新影视",
		Group:       plugin.GroupVODDrama,
		AccentColor: "#8B5CF6",
		Entry:       "plugin.ts",
		Icon:        "icon.svg",
		Network: plugin.NetworkPolicy{
			BaseURL:      cdn.URL,
			ProxyPolicy:  "direct",
			AllowedHosts: []string{"*"},
		},
		Capabilities: []string{
			plugin.CapHome, plugin.CapCatalog, plugin.CapDetail, plugin.CapSearch,
		},
		Channels: []plugin.ChannelSpec{
			{ID: "home", Title: "精选", Kind: "shelves"},
		},
		Open: plugin.OpenMatcher{
			URLHosts:  []string{"novavod.example"},
			IDPattern: `\b(nv_[0-9]+)\b`,
		},
	}
	mraw, err := json.Marshal(novaManifest)
	if err != nil {
		t.Fatal(err)
	}
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle cx="16" cy="16" r="14" fill="#8B5CF6"/></svg>`)
	novaTS := []byte(fmt.Sprintf(`
const CDN_BASE: string = %q;

export async function homeFeed(_cursor: string) {
  return {
    sections: [{
      id: "hot",
      title: "新影视热播",
      cards: [{ id: "nv_1001", title: "星河长明", content_kind: "series", year: 2026, area: "中国大陆", remarks: "全24集", score: "9.1" }],
    }],
  };
}

export async function browseCatalog(q: { query?: string; page?: number }) {
  const kw = q?.query ?? "";
  if (kw.includes("星河")) {
    return {
      cards: [{ id: "nv_1001", title: "星河长明", content_kind: "series", year: 2026, area: "中国大陆", remarks: "全24集" }],
      page: 1,
      has_more: false,
    };
  }
  return { cards: [], page: 1, has_more: false };
}

export async function detail(variantId: string) {
  return {
    card: {
      id: variantId,
      title: "星河长明",
      content_kind: "series",
      year: 2026,
      area: "中国大陆",
      genres: ["奇幻", "古装"],
      remarks: "全24集",
    },
    description: "动态热安装插件测试剧集",
  };
}

export async function allEpisodes(_variantId: string) {
  return [{ id: "nv_ep_1", number: 1, title: "第1集 初遇", token: "nv_tok_1" }];
}

export async function resolvePlayable(token: string, _preferredProviderId: string) {
  return {
    stream_url: CDN_BASE + "/nova/" + token + ".mp4",
    url_kind: "mp4",
    provider_id: "nova-hd",
    label: "蓝光1080P",
    episode_id: "nv_ep_1",
    episode_token: token,
    display_name: "第1集 初遇",
  };
}
`, cdn.URL))

	// 1. Hot-install real TypeScript plugin novavod via POST /api/v1/plugins (compiled & run on moejs).
	var installResp struct {
		OK     bool       `json:"ok"`
		Plugin PluginInfo `json:"plugin"`
	}
	st := call(t, c, "POST", "/api/v1/plugins", plugin.Bundle{
		ID:           "novavod",
		ManifestJSON: mraw,
		Files: map[string][]byte{
			"plugin.ts": novaTS,
			"icon.svg":  svgBytes,
		},
	}, &installResp)
	if st != http.StatusOK || !installResp.OK || installResp.Plugin.ID != "novavod" || installResp.Plugin.IconURL != "/api/v1/modes/novavod/icon" {
		t.Fatalf("POST /api/v1/plugins: st=%d resp=%+v", st, installResp)
	}

	// 2. GET /api/v1/modes immediately lists 12 modes including novavod.
	var ms struct {
		Modes []ModeInfo `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &ms); st != http.StatusOK || len(ms.Modes) != 13 {
		t.Fatalf("GET /api/v1/modes len=%d (want 13): %+v", len(ms.Modes), ms.Modes)
	}
	novaInfo := ms.Modes[12]
	if novaInfo.ID != "novavod" || novaInfo.Label != "新影视" || !novaInfo.IsPlugin || novaInfo.Group != "vod_drama" || novaInfo.IconURL != "/api/v1/modes/novavod/icon" {
		t.Fatalf("unexpected novavod ModeInfo: %+v", novaInfo)
	}
	if !slices.Contains(hub.Sources(), hub.Source("novavod")) || hub.Source("novavod").Label() != "新影视" {
		t.Fatalf("hub did not register novavod dynamically: %v", hub.Sources())
	}

	// Icon & Verify endpoints
	iconResp, gotSVG := coverBytes(t, c, c.Info().APIBaseURL+"/api/v1/modes/novavod/icon?token="+c.Info().Token, "image/svg+xml")
	if iconResp.StatusCode != http.StatusOK || iconResp.Header.Get("Content-Type") != "image/svg+xml" || !bytes.Equal(gotSVG, svgBytes) {
		t.Fatalf("novavod icon status=%d ct=%q", iconResp.StatusCode, iconResp.Header.Get("Content-Type"))
	}
	var verifyRep plugin.VerifyReport
	if st := call(t, c, "POST", "/api/v1/plugins/novavod/verify", map[string]bool{"probeNetwork": true}, &verifyRep); st != http.StatusOK || !verifyRep.OK || verifyRep.PluginID != "novavod" {
		t.Fatalf("verify novavod: st=%d rep=%+v", st, verifyRep)
	}

	// 3. Feed, Detail, and Play work end-to-end without any Go switch.
	var feed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/novavod/feed?channel=home", nil, &feed); st != http.StatusOK || len(feed.Shelves) != 1 || feed.Shelves[0].Items[0].ID != "nv_1001" {
		t.Fatalf("novavod feed: st=%d page=%+v", st, feed)
	}
	var det Detail
	if st := call(t, c, "GET", "/api/v1/modes/novavod/detail?id=nv_1001", nil, &det); st != http.StatusOK || len(det.Routes) != 1 || det.Routes[0].ID != "auto" || len(det.Routes[0].Episodes) != 1 {
		t.Fatalf("novavod detail: st=%d det=%+v", st, det)
	}
	sess, body := playAndFetch(t, c, PlayRequest{
		Source:       Mode("novavod"),
		ID:           "nv_1001",
		EpisodeIndex: 0,
		EpisodeID:    det.Routes[0].Episodes[0].ID,
	})
	if body != "NOVA-STREAM:/nova/nv_tok_1.mp4" || sess.Source != Mode("novavod") {
		t.Fatalf("novavod play: sess=%+v body=%q", sess, body)
	}

	// 4. Remote open and cross-source search include novavod dynamically.
	events := dialWS(t, c, "/api/v1/events")
	base, key, _ := strings.Cut(c.Info().RemoteWebURL, "/remote?k=")
	openReqBody, _ := json.Marshal(map[string]string{"text": "https://novavod.example/watch/nv_1001"})
	req, _ := http.NewRequest("POST", base+"/remote/api/open", bytes.NewReader(openReqBody))
	req.Header.Set("X-Remote-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote open novavod status = %d", resp.StatusCode)
	}
	if ev := readEvent(t, events, EvRemoteOpen); ev["source"] != "novavod" || ev["id"] != "nv_1001" {
		t.Fatalf("remote open event = %+v", ev)
	}

	var sp searchPage
	if st := call(t, c, "GET", "/api/v1/search?mode=novavod&q="+url.QueryEscape("星河"), nil, &sp); st != http.StatusOK || len(sp.Sections) != 1 || sp.Sections[0].Label != "新影视" || len(sp.Sections[0].Items) != 1 {
		t.Fatalf("novavod search: st=%d sp=%+v", st, sp)
	}

	// 5. Removing novavod unmounts the mode and unregisters the hub source.
	if st := call(t, c, "DELETE", "/api/v1/plugins/novavod", nil, nil); st != http.StatusOK {
		t.Fatalf("DELETE /api/v1/plugins/novavod status = %d", st)
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &ms); st != http.StatusOK || len(ms.Modes) != 12 {
		t.Fatalf("modes after uninstall len=%d, want 12", len(ms.Modes))
	}
	if slices.Contains(hub.Sources(), hub.Source("novavod")) {
		t.Fatalf("hub still contains novavod after uninstall: %v", hub.Sources())
	}
}

func TestPluginModeLiveRadioStreamSessionAndNonRangeRelay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// 1. Verify pluginStreamType classifies live audio, progressive codecs, and live HLS for ExoPlayer.
	cases := []struct {
		kind, rawURL, want string
	}{
		{"live_hls", "https://cdn.example/radio/stream.m3u8", "hls"},
		{"live_audio", "https://cdn.example/live/64k.mp3", "mp3"},
		{"live_audio", "https://cdn.example/live/hifi.aac", "aac"},
		{"live_audio", "https://cdn.example/aac-320", "progressive"},
		{"audio", "https://cdn.example/track.m4a", "m4a"},
		{"mp3", "https://cdn.example/stream", "mp3"},
		{"flv", "https://cdn.example/stream", "flv"},
		{"live", "https://cdn.example/live/ch.m3u8", "hls"},
		{"live", "https://cdn.example/stream", ""},
	}
	for _, tc := range cases {
		if got := pluginStreamType(tc.kind, tc.rawURL); got != tc.want {
			t.Errorf("pluginStreamType(%q, %q) = %q, want %q", tc.kind, tc.rawURL, got, tc.want)
		}
	}

	// 2. Icecast server that rejects Range probes with 400 and streams continuous live audio.
	var sawRange bool
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live/aac-320":
			if r.Header.Get("Range") != "" {
				sawRange = true
				http.Error(w, "range not supported on live icecast", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/aac")
			_, _ = w.Write([]byte("LIVE-ICECAST-AAC-STREAM"))
		case "/live/news.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXTINF:4.0,\nseg0.ts\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()

	t.Cleanup(func() { hub.UnregisterSource("radio_test") })
	c := startCore(t, Config{})
	mraw := []byte(`{
		"id": "radio_test",
		"version": "0.1.0",
		"name": "MyRadioTest",
		"label": "测试电台",
		"group": "read_listen",
		"accentColor": "#0EA5E9",
		"entry": "plugin.ts",
		"capabilities": ["home", "catalog", "detail", "search"],
		"channels": [{"id": "home", "title": "推荐", "kind": "shelves"}],
		"network": {"baseUrl": "https://radio.example", "proxyPolicy": "direct", "allowedHosts": ["*"]}
	}`)
	radioTS := []byte(fmt.Sprintf(`
export async function homeFeed() {
  return {
    sections: [{
      id: "cn_hot",
      title: "华语热门电台",
      cards: [{ id: "st_aac", title: "爵士直播台", content_kind: "radio", remarks: "AAC · 320k" }],
    }],
  };
}
export async function browseCatalog() { return { cards: [], page: 1, has_more: false }; }
export async function detail(id: string) {
  return {
    card: { id, title: id === "st_hls" ? "新闻广播 HLS" : "爵士直播台", content_kind: "radio", remarks: "AAC · 320k" },
    description: "今日节目单",
    episode_progress_text: "正在直播",
  };
}
export async function allEpisodes(id: string) {
  return [{ id, number: 1, title: "正在直播", token: id }];
}
export async function resolvePlayable(token: string) {
  if (token === "st_hls") {
    return {
      stream_url: %q + "/live/news.m3u8",
      url_kind: "live_hls",
      is_live: true,
      provider_id: "primary",
      label: "主线路 · HLS",
      episode_id: token,
      episode_token: token,
      display_name: "正在直播",
    };
  }
  return {
    stream_url: %q + "/live/aac-320",
    url_kind: "live_audio",
    is_live: true,
    provider_id: "primary",
    label: "主线路 · AAC 320kbps",
    episode_id: token,
    episode_token: token,
    display_name: "正在直播",
  };
}
`, cdn.URL, cdn.URL))

	if st := call(t, c, "POST", "/api/v1/plugins", plugin.Bundle{
		ID:           "radio_test",
		ManifestJSON: mraw,
		Files:        map[string][]byte{"plugin.ts": radioTS},
	}, nil); st != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins radio_test status = %d", st)
	}

	// Home feed shelves and cards for radio use square 1:1 aspect.
	var radioFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/radio_test/feed?channel=home", nil, &radioFeed); st != http.StatusOK {
		t.Fatalf("GET /api/v1/modes/radio_test/feed status = %d", st)
	}
	if len(radioFeed.Shelves) != 1 || radioFeed.Shelves[0].Aspect != Aspect1x1 || len(radioFeed.Shelves[0].Items) != 1 || radioFeed.Shelves[0].Items[0].Aspect != Aspect1x1 {
		t.Fatalf("unexpected radio home feed aspects: %+v", radioFeed.Shelves)
	}

	// Play extensionless Icecast live_audio: must NOT send Range probe, must mark IsLive=true, StreamType=progressive.
	sess, body := playAndFetch(t, c, PlayRequest{
		Source: Mode("radio_test"),
		ID:     "st_aac",
	})
	if !radioFeed.Shelves[0].Items[0].IsLive || sess.Description != "今日节目单" {
		t.Fatal("radio should open directly and keep its program guide")
	}
	if sawRange {
		t.Fatal("live radio stream unexpectedly sent a Range header to upstream Icecast server")
	}
	if !sess.IsLive || sess.ResumePositionSec != 0 || sess.StreamType != "progressive" {
		t.Fatalf("unexpected live_audio PlaySession: isLive=%v resume=%d type=%q", sess.IsLive, sess.ResumePositionSec, sess.StreamType)
	}
	if body != "LIVE-ICECAST-AAC-STREAM" {
		t.Fatalf("live_audio body = %q", body)
	}

	// Report progress on a live radio session: recorded in history with 0s offset (no fake VOD resume).
	if st := call(t, c, "POST", "/api/v1/play/progress", ProgressReport{
		Source:      Mode("radio_test"),
		ID:          "st_aac",
		PositionSec: 45,
		DurationSec: 3600,
		Card:        MediaCard{ID: "st_aac", Title: "爵士直播台"},
	}, nil); st != http.StatusOK {
		t.Fatalf("POST /api/v1/play/progress status = %d", st)
	}
	sess2, _ := playAndFetch(t, c, PlayRequest{
		Source: Mode("radio_test"),
		ID:     "st_aac",
	})
	if sess2.ResumePositionSec != 0 {
		t.Fatalf("expected live radio ResumePositionSec == 0 after progress report, got %d", sess2.ResumePositionSec)
	}

	// Play live_hls radio station: IsLive=true, StreamType=hls.
	hlsSess, hlsBody := playAndFetch(t, c, PlayRequest{
		Source: Mode("radio_test"),
		ID:     "st_hls",
	})
	if !hlsSess.IsLive || hlsSess.StreamType != "hls" || !strings.Contains(hlsBody, "#EXTM3U") {
		t.Fatalf("unexpected live_hls PlaySession: isLive=%v type=%q body=%q", hlsSess.IsLive, hlsSess.StreamType, hlsBody)
	}
}
