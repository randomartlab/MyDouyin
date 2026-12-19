package bili

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// #784: 正在看 is data.total, shown only where show_switch.total allows it,
// asked by bvid and cid for a video's part and a Bangumi episode alike.
func TestOnlineTotal(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/x/player/online/total" || r.URL.Query().Has("ep_id") {
			http.NotFound(w, r)
			return
		}
		switch q := r.URL.Query(); q.Get("bvid") + "/" + q.Get("cid") {
		case "BV1video/11": // a video's part
			_, _ = w.Write([]byte(`{"code":0,"data":{"total":"38","count":"32","show_switch":{"total":true,"count":true}}}`))
		case "BV1wi4y1b7rM/184593713": // a Bangumi episode
			_, _ = w.Write([]byte(`{"code":0,"data":{"total":"1.2万+","count":"43","show_switch":{"total":true,"count":true}}}`))
		case "BV1hidden/22":
			_, _ = w.Write([]byte(`{"code":0,"data":{"total":"38","count":"32","show_switch":{"total":false,"count":true}}}`))
		case "BV1empty/33":
			_, _ = w.Write([]byte(`{"code":0,"data":{"total":"","show_switch":{"total":true}}}`))
		default:
			_, _ = w.Write([]byte(`{"code":-400,"message":"请求错误"}`))
		}
	}))
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})
	ctx := context.Background()

	for _, tc := range []struct {
		bvid    string
		cid     int64
		want    string
		wantErr bool
	}{
		{bvid: "BV1video", cid: 11, want: "38"},
		{bvid: "BV1wi4y1b7rM", cid: 184593713, want: "1.2万+"},
		{bvid: "BV1hidden", cid: 22},
		{bvid: "BV1empty", cid: 33},
		{bvid: "BV1gone", cid: 44, wantErr: true},
		{bvid: "", cid: 11},
		{bvid: "BV1video", cid: 0},
	} {
		got, err := c.OnlineTotal(ctx, tc.bvid, tc.cid)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("OnlineTotal(%q, %d) = %q, %v; want %q, error %v", tc.bvid, tc.cid, got, err, tc.want, tc.wantErr)
		}
	}
}
