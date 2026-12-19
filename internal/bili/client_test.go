package bili

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"douyin/internal/media"
)

func TestVideoSearchOrder(t *testing.T) {
	const path = "/x/web-interface/wbi/search/type"
	c, req := pgcTestServer(t, map[string]string{path: `{"code":0,"data":{"numPages":3,"result":[{"bvid":"BV1"}]}}`})
	c.wbiKey, c.wbiAt = "test", time.Now()
	if _, _, err := c.Search(t.Context(), "Go", 1); err != nil || req(path).Get("order") != "totalrank" {
		t.Fatalf("default search order = %q, err = %v", req(path).Get("order"), err)
	}
	for order, want := range map[SearchOrder]string{SearchViews: "click", SearchNewest: "pubdate", SearchDanmaku: "dm", SearchFavorites: "stow"} {
		videos, more, err := c.SearchWithOrder(t.Context(), "Go", 2, order)
		q := req(path)
		if err != nil || !more || len(videos) != 1 || q.Get("order") != want || q.Get("page") != "2" || q.Get("search_type") != "video" || q.Get("w_rid") == "" {
			t.Fatalf("%s search: got order %q, page %q, %d videos, more=%v, err=%v", want, q.Get("order"), q.Get("page"), len(videos), more, err)
		}
	}
}

// Bilibili sends volume only to a playurl request that has voice_balance=1.
func TestPlayURLLoudness(t *testing.T) {
	volumes := map[string]string{
		"BV1WvykzsEmt": `,"volume":{"measured_i":-19.5,"measured_lra":4.9,"measured_tp":-3.2,"measured_threshold":-29.6,"target_offset":-0.1,"target_i":-14,"target_tp":-1}`,
		"BV19LykzMEW7": `,"volume":{"measured_i":-8.1,"measured_tp":2.1,"target_i":-14}`,
		"BV1tpUnknown": `,"volume":{"measured_i":-12,"measured_tp":99}`,
		"BV1noVolume0": ``,
		"BV1nullVol00": `,"volume":null`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/player/wbi/playurl":
			vol := ""
			if r.URL.Query().Get("voice_balance") == "1" {
				vol = volumes[r.URL.Query().Get("bvid")]
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"quality":64,"timelength":60000,"accept_quality":[64],"durl":[{"url":"https://upos-sz-mirrorcos.bilivideo.com/720.mp4","length":60000}]` + vol + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{HTTPClient: srv.Client(), BaseURL: srv.URL})

	for bvid, want := range map[string]media.LoudnessMeta{
		"BV1WvykzsEmt": {Valid: true, LUFS: -19.5, Peak: math.Pow(10, -3.2/20)}, // -3.2 dBTP is 0.692
		"BV19LykzMEW7": {Valid: true, LUFS: -8.1, Peak: math.Pow(10, 2.1/20)},   // 2.1 dBTP is 1.274
		"BV1tpUnknown": {Valid: true, LUFS: -12},
		"BV1noVolume0": {},
		"BV1nullVol00": {},
	} {
		pb, err := c.PlayURL(context.Background(), bvid, 1001, 0)
		if err != nil {
			t.Fatalf("%s: %v", bvid, err)
		}
		if pb.Loudness != want {
			t.Errorf("%s: got %+v, want %+v", bvid, pb.Loudness, want)
		}
	}
}

// The player gives each stream 12 s and tries a track's CDN addresses one
// after another in it. A CDN host that takes the connection and then says
// nothing, in the TLS handshake or before the response, has to be given up
// in under half of that, so that the next address still gets its turn when
// two of them are dead (#271).
func TestMediaClientGivesUpOnSilentCDNHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		var conns []net.Conn
		for {
			conn, err := ln.Accept()
			if err != nil {
				for _, c := range conns {
					c.Close()
				}
				return
			}
			conns = append(conns, conn)
		}
	}()
	mc := New(Config{Direct: true}).MediaClient()
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+ln.Addr().String()+"/v.m4s", nil)
			start := time.Now()
			resp, err := mc.Do(req)
			if err == nil {
				resp.Body.Close()
				t.Fatal("a host that never answers gave a response")
			}
			if took := time.Since(start); took >= 6*time.Second {
				t.Fatalf("gave up after %v, want under 6s: %v", took.Round(time.Millisecond), err)
			}
		})
	}
}

// #334: an SDROnly client (Windows' built-in player) still leaves HDR out of
// PlayURL and PGCPlayURL, while HDRPlayURL fetches the 125 真彩 HDR tier for
// 外部播放, and says ErrNoHDR for a video without one.
func TestHDRPlayURLBypassesSDROnly(t *testing.T) {
	const hdrTrack = `{"id":125,"baseUrl":"https://upos.bilivideo.com/hdr125.m4s","bandwidth":12000000,"codecs":"hvc1.2.4.L153.90","codecid":12,"width":3840,"height":2160,"SegmentBase":{"Initialization":"0-999","indexRange":"1000-1500"}},`
	payload := func(hdr bool) string {
		accept, tracks := `[120,80]`, ``
		if hdr {
			accept, tracks = `[125,120,80]`, hdrTrack
		}
		return `{"quality":120,"timelength":60000,"accept_quality":` + accept + `,"dash":{"duration":60,"video":[` + tracks +
			`{"id":120,"baseUrl":"https://upos.bilivideo.com/4k.m4s","bandwidth":9000000,"codecs":"avc1.640033","codecid":7,"width":3840,"height":2160,"SegmentBase":{"Initialization":"0-999","indexRange":"1000-1500"}},` +
			`{"id":80,"baseUrl":"https://upos.bilivideo.com/1080.m4s","bandwidth":3000000,"codecs":"avc1.640032","codecid":7,"width":1920,"height":1080,"SegmentBase":{"Initialization":"0-999","indexRange":"1000-1500"}}],` +
			`"audio":[{"id":30280,"baseUrl":"https://upos.bilivideo.com/a192.m4s","bandwidth":192000,"codecs":"mp4a.40.2","SegmentBase":{"Initialization":"0-600","indexRange":"601-900"}}]}}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			_, _ = w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/web-interface/nav":
			_, _ = w.Write([]byte(`{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/player/wbi/playurl":
			_, _ = w.Write([]byte(`{"code":0,"data":` + payload(q.Get("bvid") == "BV1uV4y1d7K2") + `}`))
		case "/pgc/player/web/v2/playurl":
			_, _ = w.Write([]byte(`{"code":0,"result":{"video_info":` + payload(q.Get("ep_id") == "733316") + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client(), SDROnly: true})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", Account: Account{MID: 77, VIPType: 2}})
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		sdr   func() (Playback, error)
		hdr   func() (Playback, error)
		noHDR func() (Playback, error)
	}{
		{"ugc",
			func() (Playback, error) { return c.PlayURL(ctx, "BV1uV4y1d7K2", 1001, 125) },
			func() (Playback, error) { return c.HDRPlayURL(ctx, "BV1uV4y1d7K2", 0, 1001) },
			func() (Playback, error) { return c.HDRPlayURL(ctx, "BV1sdrOnly00", 0, 1001) }},
		{"pgc",
			func() (Playback, error) { return c.PGCPlayURL(ctx, 733316, 1002, 125) },
			func() (Playback, error) { return c.HDRPlayURL(ctx, "BV1uV4y1d7K2", 733316, 1002) },
			func() (Playback, error) { return c.HDRPlayURL(ctx, "BV1uV4y1d7K2", 733317, 1002) }},
	} {
		sdr, err := tc.sdr()
		if err != nil || sdr.Quality != 120 {
			t.Fatalf("%s: SDROnly playurl(125) qn=%d err=%v, want 4K 120", tc.name, sdr.Quality, err)
		}
		for _, q := range sdr.AcceptQualities {
			if q.QN == 125 {
				t.Fatalf("%s: SDROnly still offers HDR: %+v", tc.name, sdr.AcceptQualities)
			}
		}
		hdr, err := tc.hdr()
		if err != nil || hdr.Quality != 125 || hdr.DASH == nil || hdr.DASH.Video.URLs[0] != "https://upos.bilivideo.com/hdr125.m4s" ||
			hdr.DASH.Video.Codecs != "hvc1.2.4.L153.90" || hdr.DASH.Audio == nil {
			t.Fatalf("%s: HDRPlayURL qn=%d dash=%+v err=%v, want 125 hvc1 with audio", tc.name, hdr.Quality, hdr.DASH, err)
		}
		if _, err := tc.noHDR(); !errors.Is(err, ErrNoHDR) {
			t.Fatalf("%s: HDRPlayURL on an SDR video: err=%v, want ErrNoHDR", tc.name, err)
		}
	}
}
