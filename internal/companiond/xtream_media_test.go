package companiond

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"douyin/internal/live"
)

func TestXtreamMediaBoundary(t *testing.T) {
	p := live.PlatformHuya
	base, _ := url.Parse("https://cdn.huya.com/path/index.m3u8")
	for _, line := range []string{"http://127.0.0.1/a.ts", "//cdn.huya.com.example.org/a.ts", "file:///local", "https://user@cdn.huya.com/a.ts", "#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\na.ts"} {
		if _, err := parseSegments(p, base, "#EXTM3U\n"+line); err == nil {
			t.Error(line)
		}
	}
	list, err := parseSegments(p, base, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:42\npart.ts\n")
	if err != nil || list.first != 42 || list.urls[0] != "https://cdn.huya.com/path/part.ts" {
		t.Fatal(list, err)
	}
	if _, err := dialMedia(t.Context(), "tcp", "127.0.0.1:80"); !errors.Is(err, errMedia) {
		t.Fatal(err)
	}
}

func TestXtreamChild(t *testing.T) {
	if os.Getenv("MYDOUYIN_CHILD_TEST") != "1" {
		return
	}
	packet := make([]byte, 188)
	packet[0] = 0x47
	os.Stdout.Write(packet)
	time.Sleep(time.Minute)
}

type cancelWriter struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w cancelWriter) Write(p []byte) (int, error) { w.cancel(); return w.ResponseRecorder.Write(p) }

func TestXtreamReapsChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestXtreamChild$")
	cmd.Env = append(os.Environ(), "MYDOUYIN_CHILD_TEST=1")
	w := cancelWriter{httptest.NewRecorder(), cancel}
	serveTransport(w, cmd, cancel, func(dst io.Writer) error { <-ctx.Done(); return ctx.Err() })
	if cmd.ProcessState == nil || ctx.Err() != context.Canceled || w.Body.Len() != 188 {
		t.Fatal("child was not reaped on cancellation", ctx.Err(), w.Code)
	}
}
