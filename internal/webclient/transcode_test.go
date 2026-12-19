package webclient_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"douyin/internal/core"
	"douyin/internal/webclient"
)

// fakeFFmpeg puts an ffmpeg on PATH that records its arguments, prints the
// start of an MP4 and then runs until it is killed.
func fakeFFmpeg(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ffmpeg is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + dir + "/args\"\necho $$ >> \"" + dir + "/pids\"\nprintf ftypisom\nexec /bin/sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return dir
}

func transcodeState(t *testing.T, base string) string {
	t.Helper()
	var session struct{ Transcode string }
	if err := json.NewDecoder(request(t, "GET", base+"/session", "", nil, 200).Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	return session.Transcode
}

func TestTranscodeSetting(t *testing.T) {
	for _, tc := range []struct {
		value  string
		ffmpeg bool
		want   string
	}{
		{"", true, "auto"}, {"auto", true, "auto"}, {"1", true, "auto"}, {"TRUE", true, "auto"},
		{"force", true, "force"}, {"off", true, "off"}, {"0", true, "off"}, {"bogus", true, "off"},
		{"", false, "no-ffmpeg"}, {"force", false, "no-ffmpeg"}, {"off", false, "off"},
	} {
		t.Run(tc.value+"/"+map[bool]string{true: "ffmpeg", false: "none"}[tc.ffmpeg], func(t *testing.T) {
			if tc.ffmpeg {
				fakeFFmpeg(t)
			} else {
				t.Setenv("PATH", t.TempDir())
			}
			t.Setenv("MYDOUYIN_WEB_TRANSCODE_H264", tc.value)
			base := server(t, webclient.New(core.Info{MediaBaseURL: "http://127.0.0.1:1"}, ""))
			if got := transcodeState(t, base); got != tc.want {
				t.Fatalf("state = %q, want %q", got, tc.want)
			}
			status := map[string]int{"auto": 200, "force": 200, "off": 404, "no-ffmpeg": 501}[tc.want]
			resp := request(t, "GET", base+"/transcode?src=/media/s/id/stream.m3u8", "", nil, status)
			if status == 200 {
				return // the fake encodes until the client leaves
			}
			if body := read(t, resp); tc.want == "no-ffmpeg" && !strings.Contains(body, "ffmpeg") {
				t.Fatalf("missing ffmpeg not explained: %q", body)
			}
		})
	}
	t.Run("unset", func(t *testing.T) {
		fakeFFmpeg(t)
		os.Unsetenv("MYDOUYIN_WEB_TRANSCODE_H264")
		if got := transcodeState(t, server(t, webclient.New(core.Info{}, ""))); got != "auto" {
			t.Fatalf("default state = %q, want auto", got)
		}
	})
}

func TestTranscodeOnlyReadsCoreMedia(t *testing.T) {
	dir := fakeFFmpeg(t)
	t.Setenv("MYDOUYIN_WEB_TRANSCODE_H264", "auto")
	media := "http://127.0.0.1:43123"
	base := server(t, webclient.New(core.Info{APIBaseURL: "http://127.0.0.1:43124", MediaBaseURL: media, Token: coreToken}, "demo"))
	request(t, "GET", base+"/transcode?src=/media/s/id/stream.m3u8", "", nil, 401)
	headers := login(t, base)
	for _, src := range []string{
		"http://169.254.169.254/latest/meta-data", "//192.168.1.1/admin", "file:///etc/passwd",
		"/api/v1/modes", "/media/../api/v1/modes", "/media/s/%2e%2e/%2e%2e/api/v1/modes", "media/s/id/stream.m3u8", "",
	} {
		resp := request(t, "GET", base+"/transcode?src="+url.QueryEscape(src), "", headers, 400)
		if body := read(t, resp); src != "" && strings.Contains(body, src) {
			t.Fatalf("error repeats the source %q: %q", src, body)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
		t.Fatal("ffmpeg ran for a rejected source")
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := "/media/s/id/stream.m3u8?u=a%2Fb&s=signed"
	resp := stream(t, ctx, base+"/transcode?src="+url.QueryEscape(src), headers)
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("Content-Type = %q", ct)
	}
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-protocol_whitelist\nhttp,tcp\n", "-i\n" + media + "/s/id/stream.m3u8?u=a%2Fb&s=signed\n",
		"-c:v\nlibx264\n", "-pix_fmt\nyuv420p\n", "frag_keyframe+empty_moov+default_base_moof", "pipe:1"}
	for _, w := range want {
		if !strings.Contains(string(args), w) {
			t.Fatalf("ffmpeg arguments lack %q:\n%s", w, args)
		}
	}
}

// stream opens a transcode and waits for the first bytes of the MP4.
func stream(t *testing.T, ctx context.Context, addr string, headers http.Header) *http.Response {
	t.Helper()
	r, _ := http.NewRequestWithContext(ctx, "GET", addr, nil)
	r.Header = headers.Clone()
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	head := make([]byte, 8)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, err := io.ReadFull(resp.Body, head); err != nil || string(head) != "ftypisom" {
		t.Fatalf("first bytes %q, %v", head, err)
	}
	return resp
}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

func TestTranscodeStopsFFmpegWhenViewerLeaves(t *testing.T) {
	dir := fakeFFmpeg(t)
	t.Setenv("MYDOUYIN_WEB_TRANSCODE_H264", "force")
	base := server(t, webclient.New(core.Info{MediaBaseURL: "http://127.0.0.1:43123"}, ""))
	addr := base + "/transcode?src=" + url.QueryEscape("/media/s/id/stream.m3u8")
	first, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	stream(t, first, addr, http.Header{})
	stream(t, t.Context(), addr, http.Header{})

	// Two encodes fill the NAS; a third waits, then gives up.
	start := time.Now()
	read(t, request(t, "GET", addr, "", nil, 503))
	if waited := time.Since(start); waited < 2*time.Second {
		t.Fatalf("third transcode refused after %v without waiting for a slot", waited)
	}

	pids, err := os.ReadFile(filepath.Join(dir, "pids"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.Fields(string(pids))[0])
	if err != nil {
		t.Fatal(err)
	}
	cancelFirst()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatal("ffmpeg still running (or unreaped) after the viewer left")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The slot it held serves the next episode.
	stream(t, t.Context(), addr, http.Header{})
}

// TestTranscodeToH264 runs the real ffmpeg over an HEVC HLS stream like the
// one core makes of Hongguo's DASH, and checks the browser gets H.264.
func TestTranscodeToH264(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed")
	}
	if out, _ := exec.Command(ffmpeg, "-hide_banner", "-encoders").Output(); !strings.Contains(string(out), "libx265") || !strings.Contains(string(out), "libx264") {
		t.Skip("ffmpeg lacks libx264 or libx265")
	}
	dir := t.TempDir()
	gen := exec.CommandContext(t.Context(), ffmpeg, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=1080x1920:rate=25:duration=3", "-f", "lavfi", "-i", "sine=duration=3",
		"-c:v", "libx265", "-tag:v", "hev1", "-x265-params", "log-level=error", "-c:a", "aac",
		"-hls_time", "1", "-hls_segment_type", "fmp4", "-hls_playlist_type", "vod", "-f", "hls", filepath.Join(dir, "stream.m3u8"))
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("make HEVC fixture: %v\n%s", err, out)
	}
	media := server(t, http.FileServer(http.Dir(dir)))
	t.Setenv("MYDOUYIN_WEB_TRANSCODE_H264", "auto")
	base := server(t, webclient.New(core.Info{MediaBaseURL: media}, ""))
	r, _ := http.NewRequestWithContext(t.Context(), "GET", base+"/transcode?src="+url.QueryEscape("/media/stream.m3u8"), nil)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	out := filepath.Join(t.TempDir(), "out.mp4")
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, b, 0o600); err != nil {
		t.Fatal(err)
	}
	probe, err := exec.CommandContext(t.Context(), ffprobe, "-v", "error",
		"-show_entries", "stream=codec_name,pix_fmt,width,height", "-of", "compact=p=0", out).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(probe)), "codec_name=h264|width=720|height=1280|pix_fmt=yuv420p\ncodec_name=aac"; !strings.HasPrefix(got, want) {
		t.Fatalf("transcoded streams:\n%s\nwant %s", got, want)
	}
}
