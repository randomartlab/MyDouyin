package dy

import (
	"os/exec"
	"strings"
	"testing"
)

// #1061: with many friends and groups the list scrolled on for all its time,
// its scrollTop never stuck, and the search never ran: "面板列出 17 行可分享，
// 没来得及搜索". The share script runs here against a long virtual list that
// draws 17 rows at a time and always scrolls on.
func TestShareSearchesALongList(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the WebView script")
	}
	t.Setenv("HOME", t.TempDir())
	runner := func(fn string, to Sharee) string {
		w := &fakeWeb{replies: []string{`{"dry":true}`}}
		c := &Client{}
		c.SetWeb(w)
		c.ShareTo(Video{ID: "1"}, to, false)
		m := shareDeadline.FindStringSubmatch(w.scripts[0])
		if m == nil {
			t.Fatal("the share script is not told its deadline")
		}
		return strings.NewReplacer("__RUN__", fn, "__BASE__", m[1], "__SCRIPT__", w.scripts[0]).Replace(shareListRun)
	}
	js := shareListDOM +
		runner("runGroup", Sharee{Group: true, ID: "55", Name: "家人群"}) +
		runner("runFancy", Sharee{Group: true, ID: "56", Name: "🏠家人群 (北京) | A"}) +
		shareListCases
	if out, err := exec.CommandContext(t.Context(), node, "-e", js).CombinedOutput(); err != nil {
		t.Fatalf("long list share: %v: %s", err, out)
	}
}

const shareListDOM = `
let now = 0, minTimer = 0;
const performance = {now: () => now};
const setTimeout = (fn, ms) => { now += Math.max(ms, minTimer); fn(); };
class Element {
  constructor(tag, text = '', ...kids) { this.tagName = tag.toUpperCase(); this.text = text; this.replace(...kids); }
  replace(...kids) { this._kids = kids; for (const k of kids) k.parentElement = this; }
  get children() { return this._kids; }
  get textContent() { return this.text + this.children.map(k => k.textContent).join(''); }
  querySelectorAll(sel) { return this.children.flatMap(k => [k, ...k.querySelectorAll('*')]).filter(k => sel === '*' || k.tagName === sel.toUpperCase()); }
  querySelector(sel) { return this.querySelectorAll(sel)[0]; }
  getBoundingClientRect() { return {width: 100, height: 30}; }
  contains(e) { return e === this || this.querySelectorAll('*').includes(e); }
  getAttribute(k) { return this[k] || null; }
  closest(sel) { return this.getAttribute(sel.slice(1,-1)) ? this : this.parentElement?.closest(sel); }
  dispatchEvent() {}
}
class HTMLInputElement extends Element { set value(v) { this.val = v; } get value() { return this.val || ''; } }
const getComputedStyle = () => ({overflowY:'auto'}), MouseEvent = Event;
`

// shareListRun runs one share script. names are the list's rows as the page
// writes them, [text, emoji], an emoji drawn as a picture before the text.
// search is 'works', 'misses' or 'none', a box one cannot type in.
const shareListRun = `
async function __RUN__({names, search, throttle = 0}) {
  now = 0; minTimer = throttle;
  const Date = {now: () => __BASE__ - 45000 + now};
  const window = {}, XMLHttpRequest = class {}, icon = new Element('span');
  const input = new HTMLInputElement('input');
  input.type = search === 'none' ? 'hidden' : 'text';
  const clicks = [], typed = [];
  const rows = names.map(([text, emoji]) => {
    const button = new Element('button', '分享');
    button.click = () => { clicks.push({text, at: now}); window.__mdShare = {dry: true}; };
    const label = emoji ? new Element('span', '', new Element('img'), new Element('span', text)) : new Element('span', text);
    return new Element('div', '', new Element('div', '', new Element('img'), label, button));
  });
  let shown = rows, top = 0;
  const per = 17, list = new Element('div');
  Object.defineProperty(list, 'children', {get: () => shown.slice(top / 30, top / 30 + per)});
  Object.defineProperty(list, 'scrollHeight', {get: () => shown.length * 30});
  list.clientHeight = per * 30;
  Object.defineProperty(list, 'scrollTop', {get: () => top, set: v => { top = Math.max(0, Math.min(v, list.scrollHeight - list.clientHeight)); }});
  input.dispatchEvent = e => {
    if (e.type !== 'input') return;
    typed.push(input.value);
    top = 0;
    shown = !input.value ? rows : search === 'misses' ? [] : rows.filter((r, i) => names[i][0].includes(input.value));
  };
  const panel = new Element('div', '', new Element('span', '分享给朋友'), input, list);
  const document = new Element('div', '', panel);
  document.querySelector = () => icon;
  const result = await (async () => {__SCRIPT__})();
  return {clicks, typed, result, end: now};
}
`

const shareListCases = `
const many = (target, at, emoji) => Array.from({length: 200}, (_, i) => i === at ? [target, emoji] : ['好友' + i]);
const want = (label, ok, got) => { if (!ok) throw Error(label + ': ' + JSON.stringify(got)); };
(async () => {
  let got = await runGroup({names: many('家人群', 150), search: 'works'});
  want('searched within two screens', got.typed[0] === '家人群' && got.clicks.length === 1 && got.clicks[0].text === '家人群' && got.clicks[0].at < 2000, got);
  want('filter cleared after the send', got.typed.at(-1) === '', got);

  got = await runGroup({names: many('家人群', 2), search: 'works'});
  want('first screen, no search', got.typed.length === 0 && got.clicks[0]?.text === '家人群' && got.clicks[0].at < 200, got);

  got = await runGroup({names: many('家人群', 150), search: 'none'});
  want('no search box, scrolled', got.typed.length === 0 && got.clicks[0]?.text === '家人群' && got.clicks[0].at < 5000, got);

  got = await runGroup({names: many('家人群', 150), search: 'misses'});
  want('search missed, list back and scrolled', got.typed[0] === '家人群' && got.typed[1] === '' && got.clicks[0]?.text === '家人群' && got.clicks[0].at < 10000, got);

  got = await runGroup({names: many('家人群', 150), search: 'works', throttle: 1000});
  want('timers a second late', got.clicks[0]?.text === '家人群' && got.clicks[0].at < 10000, got);

  got = await runGroup({names: many('别的群', 150), search: 'misses'});
  want('not there', got.clicks.length === 0 && /面板列出 17 行可分享，已按名字搜索（「家人群」），已滚到列表底/.test(got.result.reply) && got.end < 25000, got);

  // The page writes full-width brackets and bars, and the emoji as a picture,
  // so its search misses the API's name, and its first word finds the row.
  got = await runFancy({names: many('家人群（北京）｜A', 150, '🏠'), search: 'works'});
  want('emoji, brackets and bars', got.typed[0] === '🏠家人群 (北京) | A' && got.typed[1] === '家人群' && got.clicks[0]?.text === '家人群（北京）｜A' && got.clicks[0].at < 6000, got);
})().catch(e => { console.error(e); process.exitCode = 1; });
`
