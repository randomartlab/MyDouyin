package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/rr"
	"douyin/internal/yt"
)

type fakeRRService struct {
	rr.Service
}

func (fakeRRService) DramaPage(_ context.Context, dramaID, _ string, _ bool) (rr.DramaDetail, error) {
	return rr.DramaDetail{
		Drama: rr.Drama{
			ID: dramaID, Title: "人生切割术 第二季", Director: "本·斯蒂勒",
			Area: "美国", Year: "2026", Score: "9.2", EpisodeTotal: 10,
			Tags: []string{"科幻", "悬疑"}, Actors: "亚当·斯科特 / 布丽特·洛薇尔",
		},
		Intro:           "卢蒙工业记忆分离实验的续篇。",
		DiscussionCount: 4312,
		LikeCount:       18400,
		Episodes:        []rr.Episode{{ID: "e1", SID: "1001", EpisodeNo: 1, Title: "第1集"}},
		Seasons: []rr.Season{
			{DramaID: "100", Label: "第一季", Title: "人生切割术 第一季"},
			{DramaID: dramaID, Label: "第二季", Title: "人生切割术 第二季"},
		},
	}, nil
}

func (fakeRRService) DramaRecommend(context.Context, string) ([]rr.Drama, error) {
	return []rr.Drama{{ID: "200", Title: "流人", Score: "9.1", Area: "英国", Year: "2025"}}, nil
}

func (fakeRRService) Comments(_ context.Context, _ string, _, _ int, _ string) (rr.CommentPage, error) {
	return rr.CommentPage{
		Total:   4312,
		HasMore: true,
		Items: []rr.Comment{{
			ID: "rc-1", Author: "美剧迷", Avatar: "https://img.example.com/a.jpg",
			Content: "第二季开篇节奏拉满。", CreatedAt: time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC),
			Likes: 120, ReplyCount: 3,
			Replies: []rr.Comment{{
				ID: "rr-inline-1", Author: "追剧党", Avatar: "https://img.example.com/b.jpg",
				Content: "太上头了", CreatedAt: time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC), Likes: 14,
			}},
		}},
	}, nil
}

func (fakeRRService) CommentReplies(_ context.Context, commentID string, _, _ int) (rr.CommentPage, error) {
	return rr.CommentPage{
		Total: 3,
		Items: []rr.Comment{{
			ID: "rr-more-1", Author: "影评人", Avatar: "https://img.example.com/c.jpg",
			Content: "回复 " + commentID, Likes: 22,
		}},
	}, nil
}

func TestRenrenDetailSeasonsAndCommentsReplies(t *testing.T) {
	swap(t, &newRRService, func(rr.Config) rr.Service { return fakeRRService{} })
	c := startCore(t, Config{})

	var d Detail
	if code := call(t, c, "GET", "/api/v1/modes/renren/detail?id=101", nil, &d); code != http.StatusOK {
		t.Fatalf("renren detail HTTP %d", code)
	}
	seasons, ok := d.Card.Extra["seasons"].([]any)
	if !ok || len(seasons) != 2 {
		t.Fatalf("renren detail seasons = %#v, want 2 seasons", d.Card.Extra["seasons"])
	}
	if cnt, _ := d.Card.Extra["commentCount"].(float64); int(cnt) != 4312 {
		t.Fatalf("renren detail commentCount = %#v, want 4312", d.Card.Extra["commentCount"])
	}

	var cp CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/renren/comments?id=101", nil, &cp); code != http.StatusOK {
		t.Fatalf("renren comments HTTP %d", code)
	}
	if cp.Total != 4312 || len(cp.Items) != 1 || len(cp.Items[0].Replies) != 1 {
		t.Fatalf("renren comments = %+v", cp)
	}
	if !strings.Contains(cp.Items[0].Avatar, "/api/v1/image?") {
		t.Fatalf("renren comment avatar not proxied: %q", cp.Items[0].Avatar)
	}

	var rp CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/renren/comments?id=101&replyId=rc-1", nil, &rp); code != http.StatusOK {
		t.Fatalf("renren replies HTTP %d", code)
	}
	if rp.Total != 3 || len(rp.Items) != 1 || rp.Items[0].Text != "回复 rc-1" {
		t.Fatalf("renren replies = %+v", rp)
	}
}

func TestYouTubeDetailMetaAndCommentReplies(t *testing.T) {
	swap(t, &newYTService, func(yt.Config) yt.Service { return &fakeYT{} })
	c := startCore(t, Config{})

	var d Detail
	if code := call(t, c, "GET", "/api/v1/modes/youtube/detail?id=dQw4w9WgXcQ", nil, &d); code != http.StatusOK {
		t.Fatalf("youtube detail HTTP %d", code)
	}
	if d.Card.Extra["authorFans"] != "42万位订阅者" || d.Card.Extra["viewCount"] != "94万次观看" {
		t.Fatalf("youtube detail extra = %+v", d.Card.Extra)
	}
	if likes, _ := d.Card.Extra["likeCount"].(float64); int64(likes) != 6800 {
		t.Fatalf("youtube likeCount = %#v, want 6800", d.Card.Extra["likeCount"])
	}

	var cp CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/youtube/comments?id=dQw4w9WgXcQ", nil, &cp); code != http.StatusOK {
		t.Fatalf("youtube comments HTTP %d", code)
	}
	if cp.Total != 2410 || len(cp.Items) != 1 || !cp.Items[0].Pinned || cp.Items[0].LikeCount != 1200 {
		t.Fatalf("youtube comments = %+v", cp)
	}

	var rp CommentPage
	if code := call(t, c, "GET", "/api/v1/modes/youtube/comments?id=dQw4w9WgXcQ&replyId=yt-c1", nil, &rp); code != http.StatusOK {
		t.Fatalf("youtube replies HTTP %d", code)
	}
	if len(rp.Items) != 1 || rp.Items[0].Author != "Bob" || rp.Items[0].Text != "Agreed!" {
		t.Fatalf("youtube replies = %+v", rp)
	}
}

// fakeRRQualities is a drama page as the site answers it for an account:
// each quality flagged playable or not, and a pick it may not play answered
// with SD.
type fakeRRQualities struct {
	fakeRRService
	signedIn, vip bool
	mediaURL      string
}

func (f fakeRRQualities) qualities() []rr.QualityOption {
	return []rr.QualityOption{
		{Code: "SD", Label: "标清", CanPlay: true, Initial: !f.signedIn},
		{Code: "HD", Label: "高清", CanPlay: f.signedIn, CanShowLogin: !f.signedIn, Initial: f.signedIn},
		{Code: "AI_OD", Label: "蓝光", CanPlay: f.vip, CanShowVip: !f.vip},
	}
}

func (f fakeRRQualities) DramaPage(ctx context.Context, dramaID, quality string, aliCDN bool) (rr.DramaDetail, error) {
	d, _ := f.fakeRRService.DramaPage(ctx, dramaID, quality, aliCDN)
	qs := f.qualities()
	served := ""
	for _, q := range qs {
		if q.CanPlay && (strings.EqualFold(q.Code, quality) || quality == "" && q.Initial) {
			served = q.Code
		}
	}
	if served == "" {
		served = "SD"
	}
	d.InitialPlay = &rr.Playback{DramaID: dramaID, EpisodeSID: "1001", Quality: served, URL: f.mediaURL + "/" + served + ".mp4", Qualities: qs}
	return d, nil
}

func (f fakeRRQualities) LoggedIn() bool                { return f.signedIn }
func (f fakeRRQualities) CurrentAccount() rr.Account    { return rr.Account{IsVIP: f.vip} }
func (fakeRRQualities) MediaHeaders() map[string]string { return nil }
func (fakeRRQualities) MediaClient() *http.Client       { return nil }
func (fakeRRQualities) History(context.Context, int, int) (rr.Page[rr.HistoryItem], error) {
	return rr.Page[rr.HistoryItem]{}, nil
}

func TestRenrenQualityNeedsLoginOrVIP(t *testing.T) {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusPartialContent) }))
	t.Cleanup(cdn.Close)
	type errBody struct {
		Error Error `json:"error"`
	}
	play := func(t *testing.T, svc fakeRRQualities, quality string) (PlaySession, errBody, int) {
		t.Helper()
		svc.mediaURL = cdn.URL
		swap(t, &newRRService, func(rr.Config) rr.Service { return svc })
		c := startCore(t, Config{})
		var raw json.RawMessage
		code := call(t, c, "POST", "/api/v1/play", PlayRequest{Source: ModeRenren, ID: "101", Quality: quality}, &raw)
		var s PlaySession
		var e errBody
		if code == http.StatusOK {
			_ = json.Unmarshal(raw, &s)
		} else {
			_ = json.Unmarshal(raw, &e)
		}
		return s, e, code
	}
	labels := func(s PlaySession) (out []string, active string) {
		for _, q := range s.Qualities {
			out = append(out, q.Label)
			if q.Active {
				active = q.ID
			}
		}
		return out, active
	}

	t.Run("signed out starts on SD and marks the rest", func(t *testing.T) {
		s, _, code := play(t, fakeRRQualities{}, "")
		if code != http.StatusOK {
			t.Fatalf("play HTTP %d", code)
		}
		got, active := labels(s)
		if want := []string{"标清", "高清 · 登录", "蓝光 · VIP"}; !slices.Equal(got, want) || active != "SD" {
			t.Fatalf("qualities = %q active %q, want %q active SD", got, active, want)
		}
	})
	t.Run("signed out HD asks for a login", func(t *testing.T) {
		_, e, code := play(t, fakeRRQualities{}, "HD")
		if code != http.StatusUnauthorized || e.Error.Code != "need_login" || e.Error.Action != ActionLogin ||
			e.Error.Message != "登录后可切换「高清」画质，请先在平台账号中登录人人视频" {
			t.Fatalf("HD signed out = HTTP %d %+v", code, e.Error)
		}
	})
	t.Run("signed out AI_OD says VIP", func(t *testing.T) {
		_, e, code := play(t, fakeRRQualities{}, "AI_OD")
		if code == http.StatusOK || e.Error.Message != "「蓝光」画质需要人人视频 VIP 会员" || e.Error.Action == ActionLogin {
			t.Fatalf("AI_OD signed out = HTTP %d %+v", code, e.Error)
		}
	})
	t.Run("signed in starts on HD and switches to it", func(t *testing.T) {
		for _, q := range []string{"", "HD", "hd"} {
			s, _, code := play(t, fakeRRQualities{signedIn: true}, q)
			if code != http.StatusOK {
				t.Fatalf("play %q HTTP %d", q, code)
			}
			got, active := labels(s)
			if want := []string{"标清", "高清", "蓝光 · VIP"}; !slices.Equal(got, want) || active != "HD" {
				t.Fatalf("play %q qualities = %q active %q, want %q active HD", q, got, active, want)
			}
		}
	})
	t.Run("signed in SD still switches", func(t *testing.T) {
		s, _, code := play(t, fakeRRQualities{signedIn: true}, "SD")
		if _, active := labels(s); code != http.StatusOK || active != "SD" {
			t.Fatalf("SD signed in = HTTP %d active %q", code, active)
		}
	})
	t.Run("VIP plays AI_OD unmarked", func(t *testing.T) {
		s, _, code := play(t, fakeRRQualities{signedIn: true, vip: true}, "AI_OD")
		got, active := labels(s)
		if want := []string{"标清", "高清", "蓝光"}; code != http.StatusOK || !slices.Equal(got, want) || active != "AI_OD" {
			t.Fatalf("AI_OD VIP = HTTP %d %q active %q", code, got, active)
		}
	})
}
