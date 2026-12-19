package webclient

import (
	"bytes"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"
)

// Hongguo serves only HEVC, and Edge and Chrome decode HEVC only where the
// graphics hardware does: the HEVC Video Extension adds no software decoder
// for them, so such a browser plays the sound with no picture (#944). The
// gateway can then re-encode the stream to H.264 with the NAS's ffmpeg.
const transcodeEnv = "MYDOUYIN_WEB_TRANSCODE_H264"

// transcodeState is what /session tells the browser: whether it may switch
// an HEVC stream to /transcode, always does, or why it cannot.
type transcodeState string

const (
	transcodeOff     transcodeState = "off"
	transcodeAuto    transcodeState = "auto"  // only when the browser shows no picture
	transcodeForce   transcodeState = "force" // every HEVC stream
	transcodeMissing transcodeState = "no-ffmpeg"
)

const (
	// transcodeSlots bounds concurrent ffmpeg processes; one software x264
	// encode at 720p takes most of a small NAS CPU.
	transcodeSlots = 2
	// transcodeQueueWait lets a new episode take the slot its predecessor's
	// closing connection frees.
	transcodeQueueWait = 3 * time.Second
)

type transcoder struct {
	state  transcodeState
	ffmpeg string
	media  *url.URL
	slots  chan struct{}
}

func newTranscoder(media *url.URL) *transcoder {
	t := &transcoder{media: media, slots: make(chan struct{}, transcodeSlots)}
	raw := os.Getenv(transcodeEnv)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto", "1", "true", "on", "yes":
		t.state = transcodeAuto
	case "force", "always":
		t.state = transcodeForce
	case "0", "false", "off", "no":
		t.state = transcodeOff
	default:
		log.Printf("%s=%q 无效，可选 auto、force、off；已关闭 H.264 转码", transcodeEnv, raw)
		t.state = transcodeOff
	}
	if t.state == transcodeOff {
		return t
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		if raw != "" {
			log.Printf("%s=%s 需要 ffmpeg，但 PATH 中找不到，浏览器解不了 HEVC 时将无法转码", transcodeEnv, raw)
		}
		t.state = transcodeMissing
		return t
	}
	t.ffmpeg = ffmpeg
	return t
}

// source maps the browser's /media/ URL of a stream to core's media server.
// Nothing else is reachable: the browser can already fetch this URL through
// the /media/ proxy, so ffmpeg gains no host the browser lacks.
func (t *transcoder) source(raw string) (string, bool) {
	v, err := url.Parse(raw)
	if err != nil || v.Scheme != "" || v.Host != "" || v.User != nil || v.Opaque != "" ||
		!strings.HasPrefix(v.Path, "/media/") || path.Clean(v.Path) != v.Path {
		return "", false
	}
	u := *t.media
	u.Path = strings.TrimSuffix(u.Path, "/") + strings.TrimPrefix(v.Path, "/media")
	u.RawPath, u.RawQuery, u.Fragment = "", v.RawQuery, ""
	return u.String(), true
}

func (t *transcoder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch t.state {
	case transcodeOff:
		http.Error(w, "未开启 H.264 转码（"+transcodeEnv+"=off）", http.StatusNotFound)
		return
	case transcodeMissing:
		http.Error(w, "NAS 上没有 ffmpeg，无法转码为 H.264", http.StatusNotImplemented)
		return
	}
	src, ok := t.source(r.URL.Query().Get("src"))
	if !ok {
		http.Error(w, "只能转码本服务的媒体地址", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	wait := time.NewTimer(transcodeQueueWait)
	defer wait.Stop()
	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	case <-wait.C:
		http.Error(w, "转码路数已满，请关闭其他正在播放的页面后重试", http.StatusServiceUnavailable)
		return
	case <-ctx.Done():
		return
	}
	cmd := exec.CommandContext(ctx, t.ffmpeg,
		"-nostdin", "-hide_banner", "-loglevel", "error",
		// The HLS demuxer follows the playlists core wrote; allow nothing but
		// plain HTTP to reach it, so no file:, pipe: or other protocols.
		"-protocol_whitelist", "http,tcp",
		"-i", src,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
		"-vf", "scale=w='min(iw,1280)':h='min(ih,1280)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		// A fragment closes at each keyframe; every 2 s starts playback soon.
		"-force_key_frames", "expr:gte(t,n_forced*2)",
		"-c:a", "aac", "-b:a", "128k",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1")
	cmd.WaitDelay = 2 * time.Second
	out := &streamWriter{w: w}
	var stderr tail
	cmd.Stdout, cmd.Stderr = out, &stderr
	w.Header().Set("Content-Type", "video/mp4")
	err := cmd.Run()
	if err == nil || ctx.Err() != nil {
		return
	}
	// ffmpeg names its input in errors; the signed query must stay out of logs.
	msg := strings.ReplaceAll(strings.TrimSpace(stderr.String()), src, "<source>")
	log.Printf("H.264 转码失败：%v %s", err, msg)
	if !out.wrote {
		w.Header().Del("Content-Type")
		http.Error(w, "H.264 转码失败", http.StatusBadGateway)
	}
}

// streamWriter sends each chunk of ffmpeg's output on as it is produced.
// Run returns only after exec's copying goroutine stops writing to it.
type streamWriter struct {
	w     http.ResponseWriter
	wrote bool
}

func (s *streamWriter) Write(p []byte) (int, error) {
	s.wrote = true
	n, err := s.w.Write(p)
	if err == nil {
		err = http.NewResponseController(s.w).Flush()
	}
	return n, err
}

// tail keeps the end of ffmpeg's error output.
type tail struct{ bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	const keep = 2048
	t.Buffer.Write(p)
	if extra := t.Len() - keep; extra > 0 {
		t.Next(extra)
	}
	return len(p), nil
}
