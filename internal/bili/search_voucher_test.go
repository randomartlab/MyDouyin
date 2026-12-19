package bili

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const voucherBody = `{"code":0,"message":"0","ttl":1,"data":{"v_voucher":"voucher_68bd9f13-aae1-45ed-aa6b-dfcbb21b30b7"}}`

// voucherServer answers /x/web-interface/wbi/search/type with Bilibili's
// risk-control challenge whenever challenge(r, n) says so, where n counts
// search requests from 1.
func voucherServer(t *testing.T, challenge func(r *http.Request, n int32) bool) *Client {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/web-interface/wbi/search/type":
			if challenge(r, n.Add(1)) {
				_, _ = w.Write([]byte(voucherBody))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"numPages":2,"numResults":2,"result":[{"bvid":"BV1a","title":"a"},{"bvid":"BV1b","title":"b"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
}

// #998: Bilibili answers a challenged search with code 0 and data
// {"v_voucher": ...}. That used to parse as zero videos with no error.
func TestSearchRetriesTransientVoucher(t *testing.T) {
	c := voucherServer(t, func(_ *http.Request, n int32) bool { return n == 1 })
	videos, more, err := c.Search(t.Context(), "猫", 1)
	if err != nil || len(videos) != 2 || !more {
		t.Fatalf("Search = %d videos, more=%v, err=%v; want 2 videos after the voucher retry", len(videos), more, err)
	}
}

func TestSearchFallsBackToAnonymousWhenDeviceIsChallenged(t *testing.T) {
	c := voucherServer(t, func(r *http.Request, _ int32) bool {
		return strings.Contains(r.Header.Get("Cookie"), "buvid3=")
	})
	videos, _, err := c.Search(t.Context(), "猫", 1)
	if err != nil || len(videos) != 2 {
		t.Fatalf("Search = %d videos, err=%v; want 2 videos from the cookie-less fallback", len(videos), err)
	}
}

func TestSearchReportsPersistentVoucher(t *testing.T) {
	c := voucherServer(t, func(*http.Request, int32) bool { return true })
	videos, _, err := c.Search(t.Context(), "猫", 1)
	var ae *apiError
	if !errors.As(err, &ae) || !ae.Voucher {
		t.Fatalf("Search = %d videos, err=%v; want a v_voucher risk error, not an empty list", len(videos), err)
	}
	if _, _, err := c.SearchLive(t.Context(), "猫", 1); !errors.As(err, &ae) || !ae.Voucher {
		t.Fatalf("SearchLive err=%v; want a v_voucher risk error", err)
	}
}
