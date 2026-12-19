package livehub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"douyin/internal/dy"
	"douyin/internal/live"
)

// #888: MyLive picks Douyin's streams as MyDouyin does. Where HEVC decodes,
// 原画 of an anchor who pushes HEVC plays the push itself first, Douyin's
// H.264 re-encode of it behind; where it does not, or a line is chosen,
// nothing changes.
func TestDouyinOriginalPlaysBeforeTheReencode(t *testing.T) {
	sdk, _ := json.Marshal(map[string]any{"data": map[string]any{
		"hd": map[string]any{"main": map[string]any{
			"flv": "http://flv.test/third/stream-1_hd.flv?sign=h", "hls": "http://hls.test/third/stream-1_hd/index.m3u8", "sdk_params": `{"VCodec":"h264"}`}},
		"origin": map[string]any{"main": map[string]any{
			"flv": "http://flv.test/third/stream-1_or4.flv?sign=o", "hls": "http://hls.test/third/stream-1_or4/index.m3u8", "sdk_params": `{"VCodec":"h264"}`}},
		"ao": map[string]any{"main": map[string]any{
			"flv": "http://flv.test/third/stream-1.flv?sign=a&only_audio=1", "sdk_params": `{"VCodec":"h264"}`}},
	}})
	enter, _ := json.Marshal(map[string]any{"status_code": 0, "data": map[string]any{"room_status": 0, "data": []any{map[string]any{
		"id_str": "77", "status": 2, "title": "原画测试", "owner": map[string]any{"nickname": "主播", "web_rid": "885087129413"},
		"stream_url": map[string]any{"live_core_sdk_data": map[string]any{"pull_data": map[string]any{
			"options": map[string]any{
				"default_quality": map[string]any{"sdk_key": "hd"},
				"qualities":       []any{map[string]any{"name": "超清", "sdk_key": "hd", "level": 3}, map[string]any{"name": "原画", "sdk_key": "origin", "level": 5}},
			},
			"stream_data": string(sdk),
		}}},
	}}}})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "ttwid", Value: "anon", Path: "/"})
		case "/webcast/room/web/enter/":
			w.Write(enter)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	c, err := dy.NewAt(t.TempDir(), tr)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{Douyin: c})
	if err != nil {
		t.Fatal(err)
	}
	p := &douyinProvider{h: h}
	const push, reencode = "https://flv.test/third/stream-1.flv?sign=a", "https://flv.test/third/stream-1_or4.flv?sign=o"

	plan, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: "885087129413", QualityID: "origin", SupportsHEVC: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.FlvURL != push || plan.FlvFallbackURL != reencode {
		t.Fatalf("HEVC decodes: FLV %q then %q, want the push %q then its re-encode %q", plan.FlvURL, plan.FlvFallbackURL, push, reencode)
	}
	plan, err = p.ResolveStream(t.Context(), live.StreamRequest{RoomID: "885087129413", QualityID: "origin"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.FlvURL != reencode {
		t.Fatalf("HEVC does not decode: FLV %q, want the H.264 re-encode %q", plan.FlvURL, reencode)
	}
	plan, err = p.ResolveStream(t.Context(), live.StreamRequest{RoomID: "885087129413", QualityID: "origin", LineID: "flv", SupportsHEVC: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.FlvURL != reencode {
		t.Fatalf("a chosen line plays as chosen: FLV %q, want %q", plan.FlvURL, reencode)
	}
	plan, err = p.ResolveStream(t.Context(), live.StreamRequest{RoomID: "885087129413", QualityID: "hd", SupportsHEVC: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.FlvURL != "https://flv.test/third/stream-1_hd.flv?sign=h" {
		t.Fatalf("超清 is no push: FLV %q", plan.FlvURL)
	}
}
