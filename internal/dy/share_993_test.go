package dy

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// clockWeb is fakeWeb that keeps the deadline each call was given, and may
// answer Eval with an error instead.
type clockWeb struct {
	fakeWeb
	loadDeadlines, evalDeadlines []time.Time
	evalErr                      error
}

func (w *clockWeb) Load(ctx context.Context, url string, layout bool) error {
	d, _ := ctx.Deadline()
	w.loadDeadlines = append(w.loadDeadlines, d)
	return w.fakeWeb.Load(ctx, url, layout)
}

func (w *clockWeb) Eval(ctx context.Context, js string) ([]byte, error) {
	d, _ := ctx.Deadline()
	w.evalDeadlines = append(w.evalDeadlines, d)
	if w.evalErr != nil {
		w.scripts = append(w.scripts, js)
		return nil, w.evalErr
	}
	return w.fakeWeb.Eval(ctx, js)
}

var shareDeadline = regexp.MustCompile(`const deadline = (\d+), receiptWait = (\d+);`)

// #993: the share script is told its deadline, and Go waits past it for the
// script's own answer. One that may have pressed 分享 without a receipt is
// unconfirmed, not failed, whether the script says so or its time ran out; a
// share that never found its row is still a failure to try again.
func TestShareKeepsTimeForItsReceipt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	to := Sharee{Group: true, ID: "55", Name: "家人群"}
	w := &clockWeb{fakeWeb: fakeWeb{replies: []string{`{"receipt":{"http":200,"body":""}}`}}}
	c := &Client{}
	c.SetWeb(w)
	start := time.Now()
	c.ShareTo(Video{ID: "1"}, to, false)
	m := shareDeadline.FindStringSubmatch(w.scripts[0])
	if m == nil {
		t.Fatalf("the share script is not told its deadline:\n%.300s", w.scripts[0])
	}
	ms, _ := strconv.ParseInt(m[1], 10, 64)
	deadline := time.UnixMilli(ms)
	if left := deadline.Sub(start); left < 40*time.Second || m[2] != "20000" {
		t.Fatalf("script deadline %v from the start, receipt wait %s ms", left, m[2])
	}
	if len(w.evalDeadlines) != 1 || !w.evalDeadlines[0].After(deadline) {
		t.Fatalf("Eval's deadline %v is not past the script's %v", w.evalDeadlines, deadline)
	}
	// The page's load has a deadline of its own: a slow load leaves the
	// script its whole time, not what the load left of one shared deadline.
	if len(w.loadDeadlines) == 0 || !w.loadDeadlines[0].Before(w.evalDeadlines[0]) || w.loadDeadlines[0].Sub(start) > 45*time.Second {
		t.Fatalf("load deadline %v, eval deadline %v", w.loadDeadlines, w.evalDeadlines)
	}

	for _, tc := range []struct {
		name    string
		reply   string
		evalErr error
		want    error
	}{
		{name: "clicked, no receipt", reply: `{"clicked":true,"reply":"点了分享，没等到发送的回执"}`, want: ErrShareUnconfirmed},
		{name: "ran out of time", evalErr: context.DeadlineExceeded, want: ErrShareUnconfirmed},
	} {
		w := &clockWeb{fakeWeb: fakeWeb{replies: []string{tc.reply}}, evalErr: tc.evalErr}
		c.SetWeb(w)
		if err := c.ShareTo(Video{ID: "1"}, to, false); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	w = &clockWeb{fakeWeb: fakeWeb{replies: []string{`{"reply":"抖音网页分享面板未找到可分享的群聊「家人群」"}`}}}
	c.SetWeb(w)
	if err := c.ShareTo(Video{ID: "1"}, to, false); err == nil || errors.Is(err, ErrShareUnconfirmed) || !strings.Contains(err.Error(), "未找到可分享的群聊") {
		t.Fatalf("a row not found: %v", err)
	}
	// A dry run whose time ran out pressed nothing that sends.
	w = &clockWeb{evalErr: context.DeadlineExceeded}
	c.SetWeb(w)
	if err := c.ShareTo(Video{ID: "1"}, to, true); errors.Is(err, ErrShareUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dry run out of time: %v", err)
	}
}

// #993: the script keeps to its deadline by the clock while its page runs
// timers late, as WebView2 does a page it does not show: it presses 分享 only
// with receiptWait left, and returns by the deadline either way.
func TestShareScriptKeepsToItsDeadline(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the WebView script")
	}
	t.Setenv("HOME", t.TempDir())
	w := &fakeWeb{replies: []string{`{"dry":true}`}}
	c := &Client{}
	c.SetWeb(w)
	if err := c.ShareTo(Video{ID: "1"}, Sharee{ID: "sec-1", Name: "张三"}, false); err == nil {
		t.Fatal("a reply without a receipt went as shared")
	}
	m := shareDeadline.FindStringSubmatch(w.scripts[0])
	if m == nil {
		t.Fatal("the share script is not told its deadline")
	}
	script := `
let now = 0, minTimer = 0, base = ` + m[1] + ` - 45000;
const performance = {now: () => now}, Date = {now: () => base + now};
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
async function check(label, throttle, panelAt, rowAt, want) {
  now = 0; minTimer = throttle;
  const window = {}, XMLHttpRequest = class {}, icon = new Element('span');
  const input = new HTMLInputElement('input'); input.type = 'text';
  const clicks = [];
  const button = new Element('button', '分享');
  button.click = () => clicks.push(now);
  const row = new Element('div', '', new Element('div', '', new Element('img'), new Element('span', '张三'), button));
  const list = new Element('div', '', row);
  Object.defineProperty(list, 'children', {get: () => now >= rowAt ? [row] : []});
  list.scrollHeight = list.clientHeight = 100;
  const panel = new Element('div', '', new Element('span', '分享给朋友'), input, list);
  const document = new Element('div');
  Object.defineProperty(document, 'children', {get: () => now >= panelAt ? [panel] : []});
  panel.parentElement = document;
  document.querySelector = () => icon;
  const result = await (async () => {` + w.scripts[0] + `})();
  const got = {clicked: clicks.length > 0, late: clicks.some(at => at > 25000), end: now, result};
  if (got.clicked !== want.clicked || got.late || now > 45000 + throttle || !want.reply.test(JSON.stringify(result)))
    throw Error(label + ': ' + JSON.stringify(got));
}
(async () => {
  await check('panel never opens', 1000, Infinity, 0, {clicked: false, reply: /分享面板没打开/});
  await check('throttled page, no receipt', 1000, 0, 0, {clicked: true, reply: /"clicked":true/});
  await check('row after the time to press', 1000, 0, 30000, {clicked: false, reply: /未找到可分享的好友/});
  await check('row in time', 0, 0, 3000, {clicked: true, reply: /"clicked":true/});
})().catch(e => { console.error(e); process.exitCode = 1; });`
	if out, err := exec.CommandContext(t.Context(), node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("share script deadline: %v: %s", err, out)
	}
}
