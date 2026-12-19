package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A YouTube broadcast played over SABR through the MPEG-TS bridge, as
// Windows plays H.264: its web HLS manifest's segments answer 403 without
// a token no client can mint for them (2026-12-18), so SABR is the way.
// Each live segment carries its own ftyp+moov, as YouTube's do.
func TestSABRLiveMPEGTS(t *testing.T) {
	t.Parallel()
	vInit, aInit := makeSynthVideoInit(16000, 0), makeSynthAudioInit(48000, 0)
	_, _, vSegs, aSegs := makeSynthSABRMedia()
	const first = 4776248
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var parts []umpPart
		for i := range 3 {
			n := first + i
			parts = append(parts, buildSABRMediaParts(byte(10+i), "vid-live", 136, false, n, int64(i*1000), 1000, append(bytes.Clone(vInit), vSegs[i]...))...)
			parts = append(parts, buildSABRMediaParts(byte(20+i), "vid-live", 140, false, n, int64(i*1000), 1000, append(bytes.Clone(aInit), aSegs[i]...))...)
		}
		w.Header().Set("Content-Type", "application/vnd.yt-ump")
		_, _ = w.Write(writeUMPParts(parts))
	}))
	defer srv.Close()

	src := &SABRSource{
		VideoID:         "vid-live",
		StreamingURL:    srv.URL,
		UstreamerConfig: []byte("cfg"),
		Video:           SABRTrack{Itag: 136, Width: 1280, Height: 720, FPS: 30, Codecs: "avc1.4D401F"},
		Audio:           &SABRTrack{Itag: 140, AudioChannels: 2, Codecs: "mp4a.40.2"},
		Live:            true,
		ForceMPEGTS:     true,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxyURL, release, err := localProxy.registerOptions(ctx, "", StreamOptions{SABR: src, Client: srv.Client()}, false)
	if err != nil {
		t.Fatalf("live SABR through the MPEG-TS bridge: %v", err)
	}
	defer release()

	get := func(u string) (int, []byte) {
		t.Helper()
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	code, pl := get(proxyURL)
	playlist := string(pl)
	if code != http.StatusOK || !strings.Contains(playlist, fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", first)) ||
		!strings.Contains(playlist, fmt.Sprintf("seg_%d.ts", first+2)) || strings.Contains(playlist, "ENDLIST") || strings.Contains(playlist, "EXT-X-MAP") {
		t.Fatalf("live TS playlist (HTTP %d):\n%s", code, playlist)
	}
	base := proxyURL[:strings.LastIndex(proxyURL, "/")+1]
	for i := range 3 {
		code, ts := get(fmt.Sprintf("%sseg_%d.ts", base, first+i))
		if code != http.StatusOK || len(ts) == 0 || len(ts)%188 != 0 || ts[0] != 0x47 {
			t.Fatalf("seg_%d.ts: HTTP %d, %d bytes, not MPEG-TS", first+i, code, len(ts))
		}
		if !tsHasStreamTypes(ts, 0x1b, 0x0f) {
			t.Fatalf("seg_%d.ts lacks H.264 video or AAC audio in its PMT", first+i)
		}
	}
}

// tsHasStreamTypes tells whether ts's PMT lists every stream type in want.
func tsHasStreamTypes(ts []byte, want ...byte) bool {
	for off := 0; off+188 <= len(ts); off += 188 {
		pkt := ts[off : off+188]
		if pkt[1]&0x40 == 0 { // payload_unit_start
			continue
		}
		pay := pkt[4:]
		if pkt[3]&0x20 != 0 {
			pay = pay[1+int(pay[0]):]
		}
		pay = pay[1+int(pay[0]):] // pointer field
		if len(pay) < 12 || pay[0] != 0x02 {
			continue
		}
		secLen := int(pay[1]&0x0f)<<8 | int(pay[2])
		progInfo := int(pay[10]&0x0f)<<8 | int(pay[11])
		es := pay[12+progInfo : min(len(pay), 3+secLen-4)]
		seen := map[byte]bool{}
		for len(es) >= 5 {
			seen[es[0]] = true
			infoLen := int(es[3]&0x0f)<<8 | int(es[4])
			es = es[min(len(es), 5+infoLen):]
		}
		for _, st := range want {
			if !seen[st] {
				return false
			}
		}
		return true
	}
	return false
}
