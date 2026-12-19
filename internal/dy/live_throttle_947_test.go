package dy

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"douyin/internal/sign"
)

// #947: after a burst of room checks live.douyin.com answers the ttwid that
// made them with HTTP 444 for minutes, while a fresh ttwid is let through at
// once. Rooms on air must keep reading as on air, and the checks that ran
// into the throttle together must not each mint a ttwid of their own.
func TestLiveRoomReplacesThrottledTTWID(t *testing.T) {
	const enter = `{"status_code":0,"data":{"room_status":0,"data":[{"id_str":"7399001122","status":2,
		"owner":{"web_rid":"909090"},
		"stream_url":{"hls_pull_url_map":{"FULL_HD1":"http://cdn.test/a.m3u8"}}}]}}`
	var mints atomic.Int32
	var mu sync.Mutex
	cookies := map[string]int{}
	c := &Client{
		signer: sign.New(ua),
		http: &http.Client{Transport: livePollTransport(func(req *http.Request) (*http.Response, error) {
			resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}
			switch {
			case req.URL.Host == "live.douyin.com" && req.URL.Path == "/":
				resp.Header.Add("Set-Cookie", "ttwid=ANON_"+string(rune('0'+mints.Add(1)))+"; Path=/")
			case req.URL.Host == "live.douyin.com" && req.URL.Path == "/webcast/room/web/enter/":
				ck := req.Header.Get("Cookie")
				mu.Lock()
				cookies[ck]++
				mu.Unlock()
				if strings.HasPrefix(ck, "ttwid=ANON_1;") {
					resp.StatusCode, resp.Status = 444, "444 "
				} else {
					resp.Body = io.NopCloser(strings.NewReader(enter))
				}
			default:
				resp.StatusCode = http.StatusNotFound
			}
			return resp, nil
		})},
	}

	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Go(func() {
			v, err := c.LiveRoom(context.Background(), "909090")
			if err == nil && (v.Live == nil || v.Live.Ended) {
				t.Errorf("check %d: room read as not on air: %+v", i, v.Live)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("check %d of a room on air failed under a throttled ttwid: %v", i, err)
		}
	}
	if got := mints.Load(); got != 2 {
		t.Fatalf("minted %d ttwids, want 2: one throttled, one shared replacement", got)
	}

	if _, err := c.LiveRoom(context.Background(), "909090"); err != nil {
		t.Fatalf("check after the replacement: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := cookies["ttwid=ANON_1; "+liveACNonce]; n > 6 {
		t.Fatalf("throttled ttwid sent %d times, want it dropped after the first 444s", n)
	}
}
