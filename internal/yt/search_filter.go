package yt

import (
	"context"
	"encoding/base64"
	"strings"
)

// SearchFilter narrows a search as YouTube's 筛选 does, each field one of
// its group's SearchOption values; the zero value is no filter.
type SearchFilter struct {
	Upload string // when uploaded: SearchUploads
	Sort   string // the order: SearchSorts
	Type   string // what kind: SearchTypes
}

// SearchOption is one choice of a search filter group: Value as clients send
// it, Label as they show it, and what it is in the search's params.
type SearchOption struct {
	Value, Label string
	field, num   uint64 // a varint field of the params' filters, or with group 0 the sort
}

// The search filter groups, each with "" first for no filter. YouTube no
// longer orders 最新发布 strictly by date: it favors recent uploads
// (2026-12-18).
var (
	SearchUploads = []SearchOption{{"", "不限时间", 0, 0}, {"today", "今天", 1, 2}, {"week", "本周", 1, 3}, {"month", "本月", 1, 4}}
	SearchSorts   = []SearchOption{{"", "相关性", 0, 0}, {"date", "最新发布", 0, 2}, {"views", "播放量", 0, 3}}
	SearchTypes   = []SearchOption{{"", "全部", 0, 0}, {"video", "视频", 2, 1}, {"shorts", "Shorts", 2, 9}, {"live", "直播", 8, 1}}
)

func searchOption(opts []SearchOption, value string) (SearchOption, bool) {
	for _, o := range opts {
		if o.Value == value && value != "" {
			return o, true
		}
	}
	return SearchOption{}, false
}

// Params is f as a search's params: the base64 of the protobuf YouTube's
// own 筛选 sends, {1: sort, 2: {1: upload date, 2: type, 8: live}}; "" for
// no filter. Values a group does not have are left out.
func (f SearchFilter) Params() string {
	var filters []byte
	for _, g := range []struct {
		opts  []SearchOption
		value string
	}{{SearchUploads, f.Upload}, {SearchTypes, f.Type}} {
		if o, ok := searchOption(g.opts, g.value); ok {
			filters = appendVarintField(filters, o.field, o.num)
		}
	}
	var msg []byte
	if o, ok := searchOption(SearchSorts, f.Sort); ok {
		msg = appendVarintField(msg, 1, o.num)
	}
	if len(filters) > 0 {
		msg = appendVarint(msg, 2<<3|2)
		msg = appendVarint(msg, uint64(len(filters)))
		msg = append(msg, filters...)
	}
	if len(msg) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(msg)
}

func appendVarintField(b []byte, field, v uint64) []byte {
	return appendVarint(appendVarint(b, field<<3), v)
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// SearchFiltered is Search narrowed by f. A continuation carries its
// search's filter, so f only shapes the first page.
func (c *Client) SearchFiltered(ctx context.Context, query string, f SearchFilter, continuation string) (FeedPage, error) {
	body := map[string]any{"query": strings.TrimSpace(query)}
	if p := f.Params(); p != "" {
		body["params"] = p
	}
	if continuation != "" {
		body = map[string]any{"continuation": continuation}
	}
	doc, err := c.postInnerTube(ctx, "search", body)
	if err != nil {
		return FeedPage{}, err
	}
	items, cont := collectVideosAndContinuation(doc)
	return FeedPage{Items: items, Continuation: cont, HasMore: cont != ""}, nil
}
