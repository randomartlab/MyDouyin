package bili

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLiveAudioURL(t *testing.T) {
	const path = "/xlive/web-room/v2/index/getRoomPlayInfo"
	const hls = `{"protocol_name":"http_hls","format":[{"format_name":"ts","codec":[{"current_qn":80,"base_url":"/live.m3u8","url_info":[{"host":"https://cdn","extra":"?ptype=1"}]}]}]}`
	const flv = `{"protocol_name":"http_stream","format":[{"format_name":"flv","codec":[{"codec_name":"avc","current_qn":250,"base_url":"/live.flv","url_info":[{"host":"https://video"},{"host":"https://audio","extra":"?ptype=1"}]}]}]}`
	for _, streams := range []string{hls, hls + "," + flv} {
		c, req := pgcTestServer(t, map[string]string{path: `{"code":0,"data":{"live_status":1,"playurl_info":{"playurl":{"stream":[` + streams + `]}}}}`})
		c.liveBaseURL, c.wbiKey, c.wbiAt = c.baseURL, "test", time.Now()
		pb, err := c.LiveAudioURL(t.Context(), 7)
		q := req(path)
		if q.Get("only_audio") != "1" || q.Get("room_id") != "7" || q.Get("format") != "0" || q.Get("w_rid") == "" {
			t.Fatalf("unexpected playinfo request %v", q)
		}
		if streams == hls {
			if !errors.Is(err, errNoCompatibleLiveStream) {
				t.Fatalf("accepted mixed HLS: %v", err)
			}
		} else if err != nil || len(pb.URLs) != 1 || pb.URLs[0] != "https://audio/live.flv?ptype=1" {
			t.Fatalf("audio-only lines %v, %v", pb.URLs, err)
		}
	}
}

func TestLiveAudioClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flags := byte(4)
		if r.URL.Path == "/video" {
			flags = 5
		}
		w.Write([]byte{'F', 'L', 'V', 1, flags, 0, 0, 0, 9})
		for _, payload := range [][]byte{{0xaf, 0, 0x11, 0x90}, {0xaf, 1, 1, 2, 3}} {
			w.Write([]byte{0, 0, 0, 0, 8, 0, 0, byte(len(payload)), 0, 0, 0, 0, 0, 0, 0})
			w.Write(payload)
		}
	}))
	defer srv.Close()
	client := LiveAudioClient(srv.Client())
	if resp, err := client.Get(srv.URL + "/video"); err == nil {
		resp.Body.Close()
		t.Fatal("accepted a video feed")
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	// AAC-LC, 48 kHz stereo, 7-byte ADTS header and 3 bytes of audio.
	if err != nil || resp.Header.Get("Content-Type") != "audio/aac" || !bytes.Equal(got, []byte{0xff, 0xf1, 0x4c, 0x80, 1, 0x5f, 0xfc, 1, 2, 3}) {
		t.Fatalf("AAC frame %x, %v", got, err)
	}
}
