package core

import (
	"context"
	"errors"
	"testing"

	"douyin/internal/hg"
)

type hgRankService struct {
	hg.Service
	fail bool
}

func (s hgRankService) ShortRank(context.Context, string, string, string) (hg.ShortRankPage, error) {
	return hg.ShortRankPage{Items: []hg.RankItem{
		{Position: 1, SeriesID: "1001", Score: "7921万热度"},
		{Position: 2, SeriesID: "1002", Score: "平台推荐"},
		{Position: 3, SeriesID: "1003", Score: "10万热度"},
		{Position: 4, SeriesID: "1004", Score: "0.0"},
	}}, nil
}

func (s hgRankService) GetSeriesBatch(context.Context, []string) ([]hg.Series, error) {
	if s.fail {
		return nil, errors.New("details unavailable")
	}
	return []hg.Series{{ID: "1003", Score: "10万热度"}, {ID: "1001", Score: "9.2分"}, {ID: "1002", Score: "0"}}, nil
}

func TestHongguoRankKeepsHeatAndAddsOnlyRealRatings(t *testing.T) {
	for _, fail := range []bool{false, true} {
		h := hongguoMode{e: &env{}, svc: hgRankService{fail: fail}, series: newAdaptCache[hg.Series](64)}
		page, err := h.Feed(context.Background(), FeedQuery{Channel: "rank"})
		if err != nil || len(page.Items) != 4 {
			t.Fatalf("rank: %+v, %v", page, err)
		}
		first := page.Items[0]
		if first.Score != "7921万热度" || first.Badge != "TOP 1" || page.Items[1].Score != "平台推荐" || page.Items[3].Score != "" {
			t.Fatalf("rank metrics: %+v", page.Items)
		}
		for i, card := range page.Items {
			var want any
			if !fail && i == 0 {
				want = "9.2"
			}
			if got := card.Extra["rating"]; got != want {
				t.Errorf("details failed=%t, %s rating=%v, want %v", fail, card.ID, got, want)
			}
		}
	}
}
