package webclient_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// playerHarness opens a three-episode drama in the real static/player.js on
// a minimal DOM and fetch, plays it as a viewer would, and prints what each
// <video> the page built was given and what the page saved.
const playerHarness = `
const flat = c => c.flatMap(x => x == null || x === false ? [] : [typeof x === 'object' ? x : { text: String(x) }])
class Elem {
  constructor(tag) {
    Object.assign(this, { tag, attrs: {}, listeners: {}, children: [], hidden: false, textContent: '', style: {}, className: '' })
    this.classList = { toggle() {}, add() {}, remove() {} }
  }
  addEventListener(type, fn, opts) { (this.listeners[type] ||= []).push({ fn, signal: opts?.signal }) }
  emit(type) { for (const l of [...(this.listeners[type] || [])]) if (!l.signal?.aborted) l.fn({ target: this }) }
  setAttribute(k, v) { this.attrs[k] = v; if (k === 'class') this.className = v; if (k === 'checked') this.checked = true }
  removeAttribute(k) { delete this.attrs[k] }
  append(...c) { this.children.push(...flat(c)) }
  replaceChildren(...c) { this.children = flat(c) }
  get lastChild() { return this.children.at(-1) }
  querySelector(sel) {
    for (const c of this.children) {
      if (!(c instanceof Elem)) continue
      if (sel.startsWith('.') ? c.className.split(' ').includes(sel.slice(1)) : c.tag === sel) return c
      const found = c.querySelector(sel)
      if (found) return found
    }
    return null
  }
}
class Media extends Elem {
  paused = true; volume = 1; muted = false; playbackRate = 1; defaultPlaybackRate = 1
  readyState = 0; currentTime = 0; duration = NaN; src = ''; played = { length: 0 }; videoWidth = 0
  canPlayType() { return '' }
  play() { this.paused = false; return Promise.resolve() }
  pause() { this.paused = true }
  load() {}
}
const store = new Map()
globalThis.localStorage = { getItem: k => store.get(k) ?? null, setItem: (k, v) => store.set(k, String(v)) }
const toastNode = new Elem('div')
globalThis.document = {
  createElement: tag => tag === 'video' || tag === 'audio' ? new Media(tag) : new Elem(tag),
  querySelector: () => toastNode, addEventListener() {}, hidden: false,
}
globalThis.location = { hash: '', href: 'http://nas/' }
const pushed = []
globalThis.history = { state: null, pushState(state, _, url) { this.state = state; pushed.push(url) } }
globalThis.PopStateEvent = class extends Event { constructor(type, init) { super(type); this.state = init?.state } }
const popped = []
globalThis.dispatchEvent = e => popped.push(e.state?.item?.id)

const episodes = [0, 1, 2].map(index => ({ index, id: 'e' + index, title: '第' + (index + 1) + '集' }))
const plays = []
globalThis.fetch = async (path, { method = 'GET', body } = {}) => {
  let data = {}
  if (path.includes('/detail?')) data = { card: { id: 'drama', title: '剧' }, routes: [{ id: 'r', episodes }], resumeRouteId: 'r', resumeEpisodeIndex: 0 }
  else if (path === '/api/v1/play' && method === 'POST') {
    const req = JSON.parse(body)
    plays.push(req.episodeIndex + ':' + req.episodeId)
    data = {
      sessionId: 's' + plays.length, source: req.source, id: req.id, title: '剧', episodes, currentEpisodeIndex: req.episodeIndex,
      streamUrl: '/media/ep' + req.episodeIndex + '.mp4', streamType: 'progressive', durationSec: 60,
      nextCard: req.episodeIndex === 2 ? { source: 'hongguo', id: 'season2', episode: 1 } : undefined,
    }
  }
  return { ok: true, status: path.startsWith('/api/v1/play/') ? 204 : 200, headers: { get: () => null }, json: async () => data }
}
const settle = () => new Promise(r => setTimeout(r, 5))
const { openItem } = await import('./player.js')
const root = new Elem('main')
await openItem(root, { source: 'hongguo', id: 'drama', title: '剧' }, new AbortController().signal)
await settle()

const find = (node, pred) => {
  for (const c of node.children || []) {
    if (pred(c)) return c
    const f = find(c, pred)
    if (f) return f
  }
}
const video = () => find(root, c => c.tag === 'video')
const speed = () => find(root, c => c.tag === 'select')
const auto = () => find(root, c => c.tag === 'input' && c.attrs.type === 'checkbox')
const state = v => ({ src: v.src, rate: v.playbackRate, defaultRate: v.defaultPlaybackRate, volume: v.volume, muted: v.muted })
const out = { steps: [] }
const step = name => out.steps.push({ name, ...state(video()), autoNext: !!auto().checked, plays: plays.length })

step('first episode with nothing saved')
speed().value = '1.5'; speed().emit('change')
const v0 = video()
v0.readyState = 4; v0.volume = 0.3; v0.emit('volumechange')
v0.paused = true; v0.emit('ended')
await settle()
step('ended plays episode 2 at the saved speed and volume')
const v1 = video()
v1.playbackRate = 1; v1.readyState = 0; v1.emit('ratechange')
v1.emit('loadedmetadata')
step('a load resetting the speed is undone')
v1.readyState = 4; v1.muted = true; v1.emit('volumechange')
v1.duration = Infinity; v1.currentTime = 59.5; v1.emit('waiting')
await settle()
step('the transcode stalling at its end plays episode 3 muted')
const v2 = video()
auto().checked = false; auto().emit('change')
v2.emit('ended')
await settle()
step('auto-next off stays put')
auto().checked = true; auto().emit('change')
v2.emit('play'); v2.emit('ended')
await settle()
out.pushed = pushed
out.popped = popped
out.saved = JSON.parse(localStorage.getItem('player-prefs'))
out.playRequests = plays
const { loadPrefs } = await import('./playback.js')
localStorage.setItem('player-prefs', '{broken')
out.broken = loadPrefs()
localStorage.setItem('player-prefs', JSON.stringify({ rate: 99, volume: -2, muted: 'yes', autoNext: 0 }))
out.outOfRange = loadPrefs()
console.log(JSON.stringify(out))
process.exit(0)
`

type playerStep struct {
	Name        string  `json:"name"`
	Src         string  `json:"src"`
	Rate        float64 `json:"rate"`
	DefaultRate float64 `json:"defaultRate"`
	Volume      float64 `json:"volume"`
	Muted       bool    `json:"muted"`
	AutoNext    bool    `json:"autoNext"`
	Plays       int     `json:"plays"`
}

type playerPrefs struct {
	Rate     float64 `json:"rate"`
	Volume   float64 `json:"volume"`
	Muted    bool    `json:"muted"`
	AutoNext bool    `json:"autoNext"`
}

// #944 and #1079: an episode that ends plays the next, at the speed and
// volume the viewer last chose, through every rebuilt <video>.
func TestPlayerAutoNextKeepsSpeedAndVolume(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	for _, name := range []string{"player.js", "media.js", "ui.js", "reader.js", "playback.js"} {
		b, err := os.ReadFile(filepath.Join("static", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range map[string]string{"package.json": `{"type":"module"}`, "harness.js": playerHarness} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), node, "harness.js")
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	var got struct {
		Steps        []playerStep
		Pushed       []string
		Popped       []string
		Saved        playerPrefs
		PlayRequests []string
		Broken       playerPrefs
		OutOfRange   playerPrefs
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	want := []playerStep{
		{"first episode with nothing saved", "/media/ep0.mp4", 1, 1, 1, false, true, 1},
		{"ended plays episode 2 at the saved speed and volume", "/media/ep1.mp4", 1.5, 1.5, 0.3, false, true, 2},
		{"a load resetting the speed is undone", "/media/ep1.mp4", 1.5, 1.5, 0.3, false, true, 2},
		{"the transcode stalling at its end plays episode 3 muted", "/media/ep2.mp4", 1.5, 1.5, 0.3, true, true, 3},
		{"auto-next off stays put", "/media/ep2.mp4", 1.5, 1.5, 0.3, true, false, 3},
	}
	if !reflect.DeepEqual(got.Steps, want) {
		t.Fatalf("steps:\n got  %+v\n want %+v", got.Steps, want)
	}
	if !reflect.DeepEqual(got.PlayRequests, []string{"0:e0", "1:e1", "2:e2"}) {
		t.Fatalf("play requests = %v", got.PlayRequests)
	}
	// The last episode ends into core's next card, another drama.
	if strings.Join(got.Pushed, ",") != "#item?mode=hongguo&id=season2" || strings.Join(got.Popped, ",") != "season2" {
		t.Fatalf("next card: pushed %v, popped %v", got.Pushed, got.Popped)
	}
	if want := (playerPrefs{Rate: 1.5, Volume: 0.3, Muted: true, AutoNext: true}); got.Saved != want {
		t.Fatalf("saved = %+v, want %+v", got.Saved, want)
	}
	defaults := playerPrefs{Rate: 1, Volume: 1, AutoNext: true}
	if got.Broken != defaults {
		t.Fatalf("broken prefs = %+v, want %+v", got.Broken, defaults)
	}
	if want := (playerPrefs{Rate: 1, Volume: 0, AutoNext: true}); got.OutOfRange != want {
		t.Fatalf("out-of-range prefs = %+v, want %+v", got.OutOfRange, want)
	}
}

// Every embedded script parses: a syntax error in one breaks the whole page.
func TestStaticScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	files, err := filepath.Glob(filepath.Join("static", "*.js"))
	if err != nil || len(files) == 0 {
		t.Fatalf("static scripts: %v %v", files, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		copy := filepath.Join(dir, filepath.Base(f))
		if err := os.WriteFile(copy, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(t.Context(), node, "--check", copy).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", f, err, out)
		}
	}
}
