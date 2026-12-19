package core

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"douyin/internal/hg"
)

type hgThemeService struct {
	hgDiscoverService
	panels   int
	panelErr error
}

func (s *hgThemeService) ShortFilterPanel(_ context.Context, genre string) ([]hg.FilterRow, error) {
	s.panels++
	if genre != "" {
		return nil, errors.New("expected all genres")
	}
	return []hg.FilterRow{
		{Key: "sort", Options: []hg.FilterOption{{Name: "最新", Value: "new"}}},
		{Key: "category_dim_epoch", Options: []hg.FilterOption{{Name: "古装", Value: "cate_3"}}},
		{Key: "category_dim_role", Options: []hg.FilterOption{{Name: "战神", Value: "cate_2"}, {Name: "悬疑", Value: "cate_4"}}},
		{Key: "category_dim_theme", Options: []hg.FilterOption{{Name: "全部主题"}, {Name: "悬疑", Value: "cate_165"}, {Name: "推理", Value: "cate_165"}}},
	}, s.panelErr
}

func (s *hgThemeService) ShortFilter(_ context.Context, genre string, selected map[string]string, cursor string) (hg.Page[hg.Series], error) {
	if genre != "" || len(selected) != 1 || selected["category_dim_theme"] != "cate_165" {
		return hg.Page[hg.Series]{}, errors.New("expected 悬疑 as the only selection")
	}
	return hg.Page[hg.Series]{Items: []hg.Series{{ID: "悬疑" + cursor}}, Cursor: "next", HasMore: true}, nil
}

func TestHongguoDiscoverThemes(t *testing.T) {
	var asked []string
	svc := &hgThemeService{hgDiscoverService: hgDiscoverService{channels: &asked}}
	h := hongguoMode{svc: svc}
	q := FeedQuery{Channel: "discover", Filter: url.Values{"theme": {"all"}}}
	page, err := h.Feed(t.Context(), q)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "s1" || len(page.Filters) != 1 {
		t.Fatalf("recommendations = %+v, %v", page, err)
	}
	group := page.Filters[0]
	want := []FilterOption{
		{Value: "all", Label: "全部"},
		{Value: "category_dim_theme:cate_165", Label: "悬疑"},
		{Value: "category_dim_role:cate_2", Label: "战神"},
		{Value: "category_dim_epoch:cate_3", Label: "古装"},
	}
	if group.Key != "theme" || group.Label != "题材" || !slices.Equal(group.Options, want) {
		t.Fatalf("theme group = %+v", group)
	}
	allNext, err := h.Feed(t.Context(), FeedQuery{Channel: q.Channel, Filter: q.Filter, Cursor: page.NextCursor})
	if err != nil || len(allNext.Filters) != 0 || len(allNext.Items) != 1 {
		t.Fatalf("next recommendations = %+v, %v", allNext, err)
	}
	q.Filter.Set(group.Key, group.Options[1].Value)
	first, err := h.Feed(t.Context(), q)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != "悬疑" || !first.HasMore || first.NextCursor != "next" {
		t.Fatalf("first filtered page = %+v, %v", first, err)
	}
	q.Cursor = first.NextCursor
	next, err := h.Feed(t.Context(), q)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID != "悬疑next" || next.HasMore || next.NextCursor != "" {
		t.Fatalf("repeated cursor should stop paging = %+v, %v", next, err)
	}
	if svc.panels != 1 {
		t.Fatalf("requested panel %d times before returning to 全部", svc.panels)
	}
	q.Cursor = ""
	q.Filter.Set(group.Key, group.Options[0].Value)
	svc.panelErr = errors.New("panel unavailable")
	all, err := h.Feed(t.Context(), q)
	if err != nil || len(all.Filters) != 0 || len(all.Items) != 1 || all.Items[0].ID != "s1" || !slices.Equal(asked, []string{"推荐", "推荐", "推荐"}) {
		t.Fatalf("全部 with failed panel = %+v, %v, asked %v", all, err, asked)
	}
}

func TestHongguoDiscoverRejectsInvalidTheme(t *testing.T) {
	h := hongguoMode{}
	for _, value := range []string{"sort:new", "category_dim_theme:", "cate_165"} {
		_, err := h.Feed(t.Context(), FeedQuery{Channel: "discover", Filter: url.Values{"theme": {value}}})
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
			t.Fatalf("theme %q returned %v", value, err)
		}
	}
}
