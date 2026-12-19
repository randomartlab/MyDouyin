package dy

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

type loadCall struct {
	url    string
	layout bool
}

// fakeWeb answers each Eval with the next of replies, and keeps the scripts.
type fakeWeb struct {
	replies []string
	scripts []string
	loads   []loadCall
	cookies []Cookie
}

func (w *fakeWeb) Eval(_ context.Context, js string) ([]byte, error) {
	w.scripts = append(w.scripts, js)
	r := w.replies[0]
	if len(w.replies) > 1 {
		w.replies = w.replies[1:]
	}
	return []byte(r), nil
}

func (w *fakeWeb) Load(_ context.Context, url string, layout bool) error {
	w.loads = append(w.loads, loadCall{url: url, layout: layout})
	return nil
}
func (w *fakeWeb) Cookies() ([]Cookie, error) { return w.cookies, nil }

// reply is what the page reports of an answer of Douyin's, text.
func reply(text string) string {
	var top struct {
		Code *int `json:"status_code"`
	}
	json.Unmarshal([]byte(text), &top)
	b, _ := json.Marshal(map[string]any{"http": 200, "code": top.Code, "text": text})
	return string(b)
}

// A write goes through the page, once it signs; the page's renewed cookies
// become the client's. Douyin's 用户未登录 is not tried again.
func TestWriteThroughWeb(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // cookies.json is the user's
	c := &Client{}
	if err := c.SetLiked("1", true); !errors.Is(err, errNoWeb) {
		t.Fatalf("without a page: %v", err)
	}
	// A refusal nesting a status of 0 is a refusal.
	w := &fakeWeb{replies: []string{reply(`{"status_code":2154,"user_collect_count":{"status_code":0}}`), reply(`{"status_code":0,"is_digg":0}`)},
		cookies: []Cookie{{Name: "sessionid", Value: "s"}, {Name: "ttwid", Value: "t"}}}
	c.SetWeb(w)
	if err := c.SetLiked("7", true); err != nil {
		t.Fatal(err)
	}
	if len(w.scripts) != 2 || !strings.Contains(w.scripts[0], "/aweme/v1/web/commit/item/digg/") || !strings.Contains(w.scripts[0], `"aweme_id=7\u0026item_type=0\u0026type=1"`) {
		t.Fatalf("scripts: %q", w.scripts)
	}
	if got := c.cookies().cookie; got != "sessionid=s; ttwid=t" {
		t.Fatalf("cookies after: %q", got)
	}
	w.replies, w.scripts = []string{reply(`{"status_code":8,"status_msg":"用户未登录"}`)}, nil
	if err := c.SetSaved("7", 0, true); !errors.Is(err, ErrNeedLogin) || len(w.scripts) != 1 {
		t.Fatalf("logged out: %v after %d tries", err, len(w.scripts))
	}
}

func TestVideoFeedbackWrites(t *testing.T) {
	w := &fakeWeb{replies: []string{reply(`{"status_code":0}`)}}
	c := &Client{}
	c.SetWeb(w)
	for _, tc := range []struct {
		path, query, body string
		send              func() error
	}{
		{"commit/dislike/item/", "aweme_id=42&device_platform=webapp", "aweme_id=42", func() error { return c.MarkNotInterested("42") }},
		{"familiar/recommend/submit", "app_name=douyin_web&device_platform=", "is_friend_recommend=0&item_id=42&source=0&type=2", func() error { return c.SetRecommended("42", true) }},
		{"familiar/recommend/cancel", "app_name=douyin_web&device_platform=", "item_id=42&source=0&type=2", func() error { return c.SetRecommended("42", false) }},
	} {
		w.scripts = nil
		if err := tc.send(); err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if len(w.scripts) != 1 {
			t.Fatalf("%s sent %d requests", tc.path, len(w.scripts))
		}
		args, _ := strings.CutPrefix(w.scripts[0], "const [u, type, body] = ")
		args, _, _ = strings.Cut(args, ";\n")
		var fields [3]string
		if err := json.Unmarshal([]byte(args), &fields); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(fields[0])
		if err != nil {
			t.Fatal(err)
		}
		if u.Path != "/aweme/v1/web/"+tc.path || fields[1] != form || fields[2] != tc.body {
			t.Fatalf("%s sent %q", tc.path, fields)
		}
		want, _ := url.ParseQuery(tc.query)
		for key, value := range want {
			if !u.Query().Has(key) || u.Query().Get(key) != value[0] {
				t.Fatalf("%s query %q missing %s=%q", tc.path, u.RawQuery, key, value[0])
			}
		}
	}
}

type blockingWeb struct {
	mu      sync.Mutex
	order   []string
	started chan string
	release chan struct{}
}

func (w *blockingWeb) Eval(_ context.Context, js string) ([]byte, error) {
	kind := "other"
	switch {
	case strings.Contains(js, "history/write"):
		kind = "history"
	case strings.Contains(js, "aweme/stats"):
		kind = "stats"
	case strings.Contains(js, "commit/item/digg"):
		kind = "like"
	}
	w.mu.Lock()
	w.order = append(w.order, kind)
	w.mu.Unlock()
	if kind == "history" && w.started != nil {
		select {
		case w.started <- kind:
		default:
		}
		<-w.release
	}
	return []byte(reply(`{"status_code":0}`)), nil
}

func (w *blockingWeb) Load(context.Context, string, bool) error { return nil }
func (w *blockingWeb) Cookies() ([]Cookie, error)               { return nil, nil }

func TestInteractiveWritePreemptsWatched(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w := &blockingWeb{started: make(chan string, 1), release: make(chan struct{})}
	c := &Client{}
	c.SetWeb(w)

	done := make(chan error, 2)
	go func() { done <- c.Watched("v1", "u1", 0) }()
	<-w.started // history/write holds the gate; aweme/stats will wait behind interactive writes

	// Queue an interactive like while history/write is still in flight.
	go func() { done <- c.SetLiked("v2", true) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		writeGate.mu.Lock()
		waiting := writeGate.interactive
		writeGate.mu.Unlock()
		if waiting > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(w.release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.order) != 3 || w.order[0] != "history" || w.order[1] != "like" || w.order[2] != "stats" {
		t.Fatalf("interactive write did not preempt watched: order=%v", w.order)
	}
}

func TestSaveCookiesSkipsUnchangedWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &Client{}
	cs := []Cookie{{Name: "sessionid", Value: "abc"}, {Name: "ttwid", Value: "xyz"}}
	if err := c.SaveCookies(cs); err != nil {
		t.Fatal(err)
	}
	file, err := cookieFile()
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, past, past); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveCookies(cs); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().After(past.Add(time.Second)) {
		t.Fatalf("unchanged cookies rewrote %s", file)
	}
}

func TestSocialWritesWaitForPageSigning(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the WebView script")
	}
	w := &fakeWeb{replies: []string{reply(`{"status_code":0,"follow_status":1}`)}}
	c := &Client{}
	c.SetWeb(w)
	if _, err := c.SetFollowed("123", "", true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetLiked("7", true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSaved("7", 0, true); err != nil {
		t.Fatal(err)
	}
	// Android's onPageFinished can precede both script initialization and
	// the ticket guard's transition from starting to ready.
	script := `
const document = {readyState: 'complete'}, window = {};
let ready = false, calls = 0;
setTimeout(() => {
  window.bdms = {};
  window.ucSecureConsumerSDK = {getStatus: () => ({state: ready ? 'ready' : 'starting'})};
  setTimeout(() => { ready = true; }, 120);
}, 10);
const fetch = async () => {
  calls++;
  if (!ready) throw Error('POST before signing ready');
  return {status: 200, text: async () => '{"status_code":0}', headers: {get: () => null}};
};
Promise.all([ (async () => {` + strings.Join(w.scripts, `})(), (async () => {`) + `})() ]).then(results => {
  if (calls !== 3 || results.some(r => r.code !== 0)) throw Error('expected three signed POSTs');
}).catch(e => { console.error(e.message); process.exitCode = 1; });`
	if out, err := exec.CommandContext(t.Context(), node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("write scripts: %v: %s", err, out)
	}
}

func TestFollowEmptyForbidden(t *testing.T) {
	w := &fakeWeb{replies: []string{`{"http":403,"text":""}`}}
	c := &Client{}
	c.SetWeb(w)
	_, err := c.SetFollowed("123", "", true)
	if err == nil || !strings.Contains(err.Error(), "403") || strings.HasSuffix(err.Error(), "：") {
		t.Fatalf("empty refusal: %v", err)
	}
}

func TestSetFollowedThroughWeb(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &Client{}
	w := &fakeWeb{
		replies: []string{
			`{"http":200,"code":0,"follow":2,"text":"{\"status_code\":0,\"follow_status\":2}"}`,
			`{"http":200,"code":0,"follow":0,"text":"{\"status_code\":0,\"follow_status\":0}"}`,
			reply(`{"status_code":8}`),
			`{"http":200,"code":0,"follow":1,"text":"{\"status_code\":0,\"follow_status\":1}"}`,
			reply(`{"status_code":0}`),
		},
		cookies: []Cookie{{Name: "sessionid", Value: "s"}},
	}
	c.SetWeb(w)

	st, err := c.SetFollowed("12345", "MS4wLjAB_test", true)
	if err != nil || st != 2 {
		t.Fatalf("follow: st=%d err=%v", st, err)
	}
	st, err = c.SetFollowed("12345", "MS4wLjAB_test", false)
	if err != nil || st != 0 {
		t.Fatalf("unfollow: st=%d err=%v", st, err)
	}
	for i, wantBody := range []string{"type=1&user_id=12345", "type=0&user_id=12345"} {
		line, _, _ := strings.Cut(w.scripts[i], ";\n")
		_, argsJSON, _ := strings.Cut(line, " = ")
		var args []string
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || len(args) != 3 {
			t.Fatalf("invalid fetch arguments %q: %v", argsJSON, err)
		}
		u, err := url.Parse(args[0])
		if err != nil || u.Host != "www.douyin.com" || u.Path != "/aweme/v1/web/commit/follow/user/" ||
			u.Query().Get("aid") != "6383" || args[1] != form || args[2] != wantBody {
			t.Errorf("follow request: %q, want body %q", args, wantBody)
		}
		if !strings.Contains(w.scripts[i], `method: "POST", credentials: "include"`) {
			t.Fatalf("expected a credentialed POST: %s", w.scripts[i])
		}
	}
	if _, err := c.SetFollowed("12345", "MS4wLjAB_test", true); !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("need login: %v", err)
	}
	for _, label := range []string{"still followed", "missing follow status"} {
		if _, err := c.SetFollowed("12345", "MS4wLjAB_test", false); err == nil {
			t.Errorf("unfollow reported success with %s", label)
		}
	}
	if _, err := c.SetFollowed("", "MS4wLjAB_test", false); err == nil || len(w.scripts) != 5 {
		t.Fatalf("missing UID: err=%v, requests=%d", err, len(w.scripts))
	}
}

// #260: a write Douyin's gateway holds for identity verification answers
// HTTP 200 with nothing and x-tt-verify-passport-decision. It is
// ErrVerifyPassport at once, not tried again, and Resend sends the very
// write again, until Douyin takes it.
func TestWriteHeldForPassportVerification(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	decision := `{"account_flow":"verify","url":"https://lf-douyin-pc-web.douyinstatic.com/obj/passport-fe/verify.js","event_params":{"verify_reason":"gateway_biz_verify","verify_scene":"/aweme/v1/web/commit/item/digg/"},"verify_way_name_list":"mobile_sms_verify,qr_code_verify"}`
	held, _ := json.Marshal(map[string]any{"http": 200, "code": nil, "text": "", "passport": decision})
	w := &fakeWeb{replies: []string{string(held)}, cookies: []Cookie{{Name: "sessionid", Value: "s"}}}
	c := &Client{}
	c.SetWeb(w)
	err := c.SetLiked("7", true)
	var pe *PassportError
	if !errors.Is(err, ErrVerifyPassport) || !errors.As(err, &pe) || pe.Scene != "/aweme/v1/web/commit/item/digg/" || pe.Decision != decision {
		t.Fatalf("held like: %v (scene=%q decision=%q)", err, pe.Scene, pe.Decision)
	}
	if len(w.scripts) != 1 || !strings.Contains(w.scripts[0], `r.headers.get("x-tt-verify-passport-decision")`) {
		t.Fatalf("held like asked %d times", len(w.scripts))
	}
	// Still held: the same write goes, and is held again with Decision preserved.
	_, err = pe.Resend(context.Background())
	var pe2 *PassportError
	if !errors.Is(err, ErrVerifyPassport) || !errors.As(err, &pe2) || pe2.Decision != decision || w.scripts[1] != w.scripts[0] {
		t.Fatalf("resend while held: %v", err)
	}
	w.replies = []string{reply(`{"status_code":0,"is_digg":0}`)}
	b, err := pe.Resend(context.Background())
	if err != nil || !strings.Contains(string(b), `"status_code":0`) || w.scripts[2] != w.scripts[0] {
		t.Fatalf("resend once passed: %q %v", b, err)
	}
	if got := c.cookies().cookie; got != "sessionid=s" {
		t.Fatalf("cookies after the resend: %q", got)
	}

	// Another account_flow, or none, is no verification: tried again as before.
	other, _ := json.Marshal(map[string]any{"http": 200, "code": nil, "text": "", "passport": `{"account_flow":"login"}`})
	w.replies, w.scripts = []string{string(other)}, nil
	if err := c.SetSaved("7", 0, true); errors.Is(err, ErrVerifyPassport) || len(w.scripts) != 3 {
		t.Fatalf("other flow: %v after %d tries", err, len(w.scripts))
	}

	// A follow held so lands with its follow_status once resent.
	w.replies, w.scripts = []string{string(held), `{"http":200,"code":0,"text":"{\"status_code\":0,\"follow_status\":2}"}`}, nil
	if _, err := c.SetFollowed("1", "", true); !errors.As(err, &pe) {
		t.Fatalf("held follow: %v", err)
	}
	b, err = pe.Resend(context.Background())
	if st, ferr := FollowStatus(b, true); err != nil || ferr != nil || st != 2 {
		t.Fatalf("follow resent: st=%d %v %v", st, err, ferr)
	}
}

func TestShareGroupLookup(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the WebView script")
	}
	w := &fakeWeb{replies: []string{`{"dry":true}`}}
	c := &Client{}
	c.SetWeb(w)
	to := Sharee{Group: true, ID: "55", Name: "想不出来群名", Avatar: "https://p1/group/abc123~tpl.jpg"}
	if err := c.ShareTo(Video{ID: "1"}, to, true); err != nil {
		t.Fatal(err)
	}
	// Run the actual script against a virtual list. A click only records
	// the selected row and supplies a dry receipt.
	script := `
let now = 0;
const performance = {now: () => now}, setTimeout = (fn, ms) => { now += ms; fn(); };
class Element {
  constructor(tag, text = '', ...kids) {
    this.tagName = tag.toUpperCase(); this.text = text; this.replace(...kids);
  }
  replace(...kids) { this.children = kids; for (const k of kids) k.parentElement = this; }
  get textContent() { return this.text + this.children.map(k => k.textContent).join(''); }
  querySelectorAll(sel) { return this.children.flatMap(k => [k, ...k.querySelectorAll('*')]).filter(k => sel === '*' || k.tagName === sel.toUpperCase()); }
  querySelector(sel) { return this.querySelectorAll(sel)[0]; }
  getBoundingClientRect() { return {width: 100, height: 30}; }
  contains(e) { return e === this || this.querySelectorAll('*').includes(e); }
  getAttribute(k) { return this[k] || null; }
  closest(sel) { return this.getAttribute(sel.slice(1,-1)) ? this : this.parentElement?.closest(sel); }
  dispatchEvent() {}
}
class HTMLInputElement extends Element {
  set value(v) { this.val = v; }
  get value() { return this.val || ''; }
}
const getComputedStyle = () => ({overflowY:'auto'}), MouseEvent = Event;
async function check(label, initial, scrolled, filtered, want) {
  const window = {}, XMLHttpRequest = class {}, icon = new Element('span');
  const input = new HTMLInputElement('input'), list = new Element('div');
  input.type = 'text';
  const panel = new Element('div', '', new Element('span','分享给朋友'), input, list);
  const document = new Element('div', '', panel);
  document.querySelector = () => icon;
  let clicks = [], top = 0;
  function show(rows) {
    list.replace(...rows.map(([text, src, id, nestedTitle]) => {
      const img = new Element('img'), button = new Element('button', '分享');
      img.src = src || ''; button.click = () => { clicks.push(text); window.__mdShare = {dry:true}; };
      let content;
      if (nestedTitle) {
        const nameEl = new Element('span', text);
        nameEl.title = nestedTitle;
        content = new Element('div', '', img, new Element('div', '', nameEl, new Element('span', '在线')));
      } else {
        content = new Element('span','',new Element('b', text.slice(0,6)),new Element('span',text.slice(6)));
      }
      const row = nestedTitle
        ? new Element('div','',new Element('div','',content,button))
        : new Element('div','',new Element('div','',img,content,button));
      row['data-conversation-short-id'] = id;
      return row;
    }));
  }
  show(initial);
  list.scrollHeight = scrolled ? 200 : 100; list.clientHeight = 100;
  Object.defineProperty(list, 'scrollTop', {get: () => top, set: v => {
    top = Math.min(v, 100); if (top && scrolled) show(scrolled);
  }});
  input.dispatchEvent = e => { if (e.type === 'input' && input.value === '想不出来群名') { list.scrollHeight = 100; show(filtered || []); } };
  const result = await (async () => {` + w.scripts[0] + `})();
  if (JSON.stringify(clicks) !== JSON.stringify(want) || (!want.length && !result.reply)) throw Error(label + ': ' + JSON.stringify({clicks,result}));
}
(async () => {
  const n = '想不出来群名';
  await check('count', [[n+'2'],[n+' (6)']], null, null, [n+' (6)']);
  await check('scroll', [['其他']], [[n+'（18人）']], null, [n+'（18人）']);
  await check('filter', [['其他']], null, [[n]], [n]);
  await check('avatar', [['想不出…','https://p2/group/abc123~small.webp']], null, null, ['想不出…']);
  await check('nested title', [['想不出…','','',n]], null, null, ['想不出…']);
  await check('wrong target', [[n+'2'],[n,'','56'],['想不出…','https://p/group2/abc123']], null, null, []);
  await check('ambiguous', [[n],[n]], null, null, []);
  await check('identity', [[n,'','56'],['群新名','','55']], null, null, ['群新名']);
})().catch(e => {console.error(e); process.exitCode = 1;});`
	if out, err := exec.CommandContext(t.Context(), node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("share lookup: %v: %s", err, out)
	}
	// Friend shares (empty groupID) must not skip rows that carry a conversation short ID.
	wf := &fakeWeb{replies: []string{`{"dry":true}`}}
	c.SetWeb(wf)
	if err := c.ShareTo(Video{ID: "1"}, Sharee{ID: "sec-1", Name: "张三"}, true); err != nil {
		t.Fatal(err)
	}
	friendScript := strings.Replace(script, w.scripts[0], wf.scripts[0], 1)
	friendScript = strings.Replace(friendScript, `const n = '想不出来群名';
  await check('count', [[n+'2'],[n+' (6)']], null, null, [n+' (6)']);
  await check('scroll', [['其他']], [[n+'（18人）']], null, [n+'（18人）']);
  await check('filter', [['其他']], null, [[n]], [n]);
  await check('avatar', [['想不出…','https://p2/group/abc123~small.webp']], null, null, ['想不出…']);
  await check('nested title', [['想不出…','','',n]], null, null, ['想不出…']);
  await check('wrong target', [[n+'2'],[n,'','56'],['想不出…','https://p/group2/abc123']], null, null, []);
  await check('ambiguous', [[n],[n]], null, null, []);
  await check('identity', [[n,'','56'],['群新名','','55']], null, null, ['群新名']);`, `await check('friend with conv id', [['张三','','777']], null, null, ['张三']);
  await check('friend nested title', [['张…','','778','张三']], null, null, ['张…']);`, 1)
	if out, err := exec.CommandContext(t.Context(), node, "-e", friendScript).CombinedOutput(); err != nil {
		t.Fatalf("friend share lookup: %v: %s", err, out)
	}
	// #850: group rows that keep the name above or beside their member count,
	// and what a miss reports. Rows here may carry a subtitle on a line of
	// its own, and another button.
	identity := "  await check('identity', [[n,'','56'],['群新名','','55']], null, null, ['群新名']);"
	groupScript := strings.NewReplacer(
		"([text, src, id, nestedTitle]) => {", "([text, src, id, nestedTitle, sub, label = '分享']) => {",
		"button = new Element('button', '分享');", "button = new Element('button', label);",
		"if (nestedTitle) {\n", "if (sub) {\n        content = new Element('div', '', new Element('span', text), new Element('span', sub));\n        content.children[1].getBoundingClientRect = () => ({width: 100, height: 15, top: 20});\n      } else if (nestedTitle) {\n",
		"JSON.stringify({clicks,result}));\n}", "JSON.stringify({clicks,result}));\n  return result;\n}",
		identity, identity+`
  await check('group subtitle', [['其他','','','','2人'],[n,'','','','3人']], null, null, [n]);
  await check('bare count', [[n+'3人']], null, null, [n+'3人']);
  const miss = async (label, rows, filtered, want) => {
    const {reply} = await check(label, rows, null, filtered, []);
    if (!reply.includes(want)) throw Error(label + ': ' + reply);
  };
  await miss('searched', [['其他']], [['其他'],['另一个']], '面板列出 2 行可分享，已按名字搜索');
  await miss('no button', [[n,'','','','','已发送']], null, '1 处同名但没对上可分享的行');`,
	).Replace(script)
	if strings.Count(groupScript, "label = '分享'") != 1 || strings.Count(groupScript, "return result;") != 1 || strings.Count(groupScript, "group subtitle") != 1 {
		t.Fatal("group cases not added to the share lookup script")
	}
	if out, err := exec.CommandContext(t.Context(), node, "-e", groupScript).CombinedOutput(); err != nil {
		t.Fatalf("group share lookup: %v: %s", err, out)
	}
}

func TestLiveRoomShareThroughWeb(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	room := Video{
		ID:     "live:7001",
		Author: "主播",
		Live:   &Live{RoomID: "7001", WebRID: "80017709309"},
	}
	if got := room.PageURL(); got != "https://live.douyin.com/80017709309" {
		t.Fatalf("live PageURL = %q", got)
	}
	missing := Video{ID: "live:", Live: &Live{}}
	if got := missing.PageURL(); got != "" {
		t.Fatalf("empty live WebRID PageURL = %q", got)
	}

	receipt := func(body pb) string {
		b, _ := json.Marshal(map[string]imSendReply{"receipt": {HTTP: 200, Body: body}})
		return string(b)
	}
	w := &fakeWeb{
		replies: []string{
			`{"dry":true,"reply":"演练：发送已拦下"}`,
			receipt(pb(nil).bytes(6, pb(nil).bytes(100, pb(nil).uint(1, 123)))),
			receipt(pb(nil).bytes(6, pb(nil).bytes(100, pb(nil).uint(3, 3).str(6, `{"status_code":8610}`)))),
		},
		cookies: []Cookie{{Name: "sessionid", Value: "s"}},
	}
	c := &Client{}
	c.SetWeb(w)

	if err := c.PrepareShare(missing); err == nil {
		t.Fatal("PrepareShare with empty WebRID succeeded")
	}
	if err := c.ShareTo(missing, Sharee{ID: "u1", Name: "甲"}, true); err == nil {
		t.Fatal("ShareTo with empty WebRID succeeded")
	}
	if len(w.loads) != 0 {
		t.Fatalf("missing WebRID triggered loads: %+v", w.loads)
	}

	if err := c.PrepareShare(room); err != nil {
		t.Fatalf("PrepareShare: %v", err)
	}
	if len(w.loads) != 1 || w.loads[0] != (loadCall{url: "https://live.douyin.com/80017709309", layout: false}) {
		t.Fatalf("PrepareShare loads = %+v", w.loads)
	}

	if err := c.ShareTo(room, Sharee{ID: "u1", Name: "甲", Avatar: "https://p/aweme-avatar/a1.jpg"}, true); err != nil {
		t.Fatalf("ShareTo dry: %v", err)
	}
	if len(w.loads) != 3 ||
		w.loads[1] != (loadCall{url: "https://live.douyin.com/80017709309", layout: true}) ||
		w.loads[2] != (loadCall{url: "", layout: false}) {
		t.Fatalf("ShareTo loads = %+v", w.loads)
	}
	line, _, _ := strings.Cut(w.scripts[0], ";\n")
	if !strings.HasPrefix(line, "const [name, avatar, dry, live, groupID] = ") {
		t.Fatalf("unexpected shareJS header: %q", line)
	}
	var args []any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "const [name, avatar, dry, live, groupID] = ")), &args); err != nil {
		t.Fatal(err)
	}
	if len(args) != 5 || args[0] != "甲" || args[2] != true || args[3] != true || args[4] != "" {
		t.Fatalf("shareJS args = %#v, want [甲, avatar, true, true, empty group ID]", args)
	}
	if !strings.Contains(w.scripts[0], `.__leftContainer`) || !strings.Contains(w.scripts[0], `rooom-info-bar-anchor`) {
		t.Fatalf("shareJS missing live room share trigger lookup")
	}

	if err := c.ShareTo(room, Sharee{ID: "u1", Name: "甲"}, false); err != nil {
		t.Fatalf("ShareTo send: %v", err)
	}
	if got := c.cookies().cookie; got != "sessionid=s" {
		t.Fatalf("cookies after ShareTo = %q", got)
	}
	if err := c.ShareTo(room, Sharee{ID: "u1", Name: "甲"}, false); err == nil || !strings.Contains(err.Error(), "私信发送受限（8610）") {
		t.Fatalf("restricted share = %v", err)
	}
}
