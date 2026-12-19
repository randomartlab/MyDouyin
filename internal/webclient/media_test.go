package webclient_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// mediaHarness mounts the real static/media.js on a minimal DOM: the codec
// support the browser reports and what the <video> element decodes come
// from the scenario, and the script prints the error the viewer sees.
const mediaHarness = `
class Elem {
  constructor(tag) { Object.assign(this, { tag, attrs: {}, listeners: {}, children: [], hidden: false, textContent: '' }) }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn) }
  emit(type) { for (const fn of this.listeners[type] || []) fn({}) }
  setAttribute(k, v) { this.attrs[k] = v }
  removeAttribute(k) { delete this.attrs[k] }
  append(...c) { this.children.push(...c) }
  replaceChildren(...c) { this.children = c }
}
class Media extends Elem {
  paused = true; videoWidth = 0; played = { length: 0 }; src = ''
  canPlayType(type) { return scenario.canPlay(type) }
  play() { this.paused = false; return Promise.resolve() }
  pause() { this.paused = true }
  load() {}
}
globalThis.document = { createElement: tag => tag === 'video' || tag === 'audio' ? new Media(tag) : new Elem(tag) }
const scenario = JSON.parse(process.argv[2])
scenario.canPlay = type => scenario.hevc && type.includes('hvc1') ? 'maybe' : ''
const { mountMedia, setTranscode } = await import('./media.js')
setTranscode(scenario.transcode)
const stage = new Elem('div'), video = new Media('video')
mountMedia(stage, video, { videoCodec: scenario.codec, streamUrl: '/media/ep.mp4', streamType: 'progressive' }, 0, new AbortController().signal)
await new Promise(r => setTimeout(r))
// Play a second of each stream the page loads, drawing scenario.widths.
for (const width of scenario.widths) {
  if (!video.src || video.paused) break
  const src = video.src
  video.videoWidth = width
  video.played = { length: 1, start: () => 0, end: () => 3 }
  video.emit('timeupdate')
  if (video.src === src) break
  video.played = { length: 0 }
}
const error = stage.children.find(c => c.attrs.class === 'media-error')
console.log(JSON.stringify({ src: video.src, playing: !video.paused, error: error.textContent }))
`

func TestHEVCWithoutDecoderSaysSo(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"media.js", "ui.js"} {
		b, err := os.ReadFile(filepath.Join("static", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range map[string]string{"package.json": `{"type":"module"}`, "harness.js": mediaHarness} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const (
		hevcHint = "当前浏览器无法解码 HEVC（H.265）视频，只能听到声音、看不到画面。Edge 和 Chrome 只用显卡硬件解码 HEVC，装了「HEVC 视频扩展」仍无画面说明显卡或驱动不支持。"
		turnOn   = hevcHint + "可在 NAS 部署时设置 MYDOUYIN_WEB_TRANSCODE_H264=auto 让服务器转成 H.264，或换用手机、电视端观看。"
		noFFmpeg = hevcHint + "NAS 已开启 H.264 转码，但容器里没有 ffmpeg，请改用官方 Web 镜像，或换用手机、电视端观看。"
		still    = "服务器转成 H.264 后仍没有画面，请换用手机、电视端观看。"
		h264     = "/transcode?src=%2Fmedia%2Fep.mp4"
	)
	for _, tc := range []struct {
		name, scenario, want string
	}{
		{"Edge without an HEVC decoder, transcode off", `{"codec":"bytevc1","hevc":false,"widths":[0],"transcode":"off"}`,
			`{"src":"","playing":false,"error":"` + turnOn + `"}`},
		{"Edge without an HEVC decoder plays the H.264 transcode", `{"codec":"bytevc1","hevc":false,"widths":[720],"transcode":"auto"}`,
			`{"src":"` + h264 + `","playing":true,"error":""}`},
		{"transcode enabled without ffmpeg says so", `{"codec":"bytevc1","hevc":false,"widths":[0],"transcode":"no-ffmpeg"}`,
			`{"src":"","playing":false,"error":"` + noFFmpeg + `"}`},
		{"browser claims HEVC but shows no picture, transcode off", `{"codec":"bytevc1","hevc":true,"widths":[0],"transcode":"off"}`,
			`{"src":"/media/ep.mp4","playing":false,"error":"` + turnOn + `"}`},
		{"no picture after a second switches to the H.264 transcode", `{"codec":"bytevc1","hevc":true,"widths":[0,720],"transcode":"auto"}`,
			`{"src":"` + h264 + `","playing":true,"error":""}`},
		{"no picture from the transcode either", `{"codec":"bytevc1","hevc":true,"widths":[0,0],"transcode":"auto"}`,
			`{"src":"` + h264 + `","playing":false,"error":"` + still + `"}`},
		{"HEVC with a picture keeps playing the original", `{"codec":"bytevc1","hevc":true,"widths":[720],"transcode":"auto"}`,
			`{"src":"/media/ep.mp4","playing":true,"error":""}`},
		{"force transcodes HEVC the browser could play", `{"codec":"bytevc1","hevc":true,"widths":[720],"transcode":"force"}`,
			`{"src":"` + h264 + `","playing":true,"error":""}`},
		{"no declared codec keeps playing", `{"codec":"","hevc":false,"widths":[0],"transcode":"force"}`,
			`{"src":"/media/ep.mp4","playing":true,"error":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), node, "harness.js", tc.scenario)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("node: %v\n%s", err, out)
			}
			if got := string(out); got != tc.want+"\n" {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
