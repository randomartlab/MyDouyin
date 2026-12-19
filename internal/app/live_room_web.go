package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
)

// The official live page owns the push connection and its acknowledgements.
const liveBridge = `
if (location.origin === 'https://live.douyin.com') {
  const frames = [];
  let opened = false, last = 0;
  window.myDouyinLive = () => ({opened, last, frames: frames.splice(0)});
  window.WebSocket = new Proxy(window.WebSocket, {
    construct(target, args, newTarget) {
      const socket = Reflect.construct(target, args, newTarget);
      const url = new URL(socket.url);
      if (url.protocol !== 'wss:' || !url.hostname.endsWith('.douyin.com') || url.pathname !== '/webcast/im/push/v2/') return socket;
      socket.addEventListener('open', () => { opened = true; last = Date.now(); });
      socket.addEventListener('close', () => { opened = false; });
      socket.addEventListener('message', event => {
        last = Date.now();
        const data = event.data;
        if (typeof data === 'string' || (data.size ?? data.byteLength) > 256 * 1024) return;
        Promise.resolve(data instanceof Blob ? data.arrayBuffer() : data).then(data => {
          const bytes = new Uint8Array(data);
          let bin = '';
          for (let i = 0; i < bytes.length; i += 8192) bin += String.fromCharCode(...bytes.subarray(i, i + 8192));
          frames.push(btoa(bin));
          if (frames.length > 12) frames.shift();
        }).catch(() => {});
      });
      return socket;
    }
  });
}`

var liveRoomCode = regexp.MustCompile(`^[0-9]+$`)

var livePageRules = sync.OnceValues(func() (*mygo.ContentRules, error) {
	// The native player owns all media playback.
	return mygo.CompileContentRules("mydouyin-live-chat", `[
		{"trigger":{"url-filter":".*","resource-type":["media"]},"action":{"type":"block"}},
		{"trigger":{"url-filter":"^https?://pull-"},"action":{"type":"block"}}
	]`)
})

// liveWebPage is a hidden live.douyin.com/<webRID> page. The guest reader keeps
// it open; a write opens it signed in and closes it webIdle after its last use.
// alive reports whether its owner still holds it.
type liveWebPage struct {
	webRID  string
	alive   func() bool
	view    *mygo.WebView
	webIdle *time.Timer
	webGen  int
	webBusy int
}

func (wp *liveWebPage) closeWeb() {
	wp.webGen++
	if wp.webIdle != nil {
		wp.webIdle.Stop()
		wp.webIdle = nil
	}
	if wp.view != nil {
		wp.view.Destroy()
		wp.view = nil
	}
}

type guestLiveSigner struct {
	mu     sync.Mutex
	wv     *mygo.WebView
	idle   *time.Timer
	gen    int
	busy   int
	closed bool
}

func (a *app) touchGuestLiveSignerLocked() {
	if a.guestSigner.idle != nil {
		a.guestSigner.idle.Stop()
	}
	a.guestSigner.gen++
	gen := a.guestSigner.gen
	a.guestSigner.idle = time.AfterFunc(45*time.Second, func() {
		a.post(func() {
			if a.guestSigner.gen != gen || a.guestSigner.wv == nil {
				return
			}
			if a.guestSigner.busy > 0 {
				a.touchGuestLiveSignerLocked()
				return
			}
			a.guestSigner.wv.Destroy()
			a.guestSigner.wv = nil
		})
	})
}

func (a *app) destroyGuestLiveSigner() {
	if a.guestSigner.idle != nil {
		a.guestSigner.idle.Stop()
		a.guestSigner.idle = nil
	}
	a.guestSigner.gen++
	if a.guestSigner.wv != nil {
		a.guestSigner.wv.Destroy()
		a.guestSigner.wv = nil
	}
}

func (a *app) destroyGuestLiveSignerIfIdle() {
	if a.guestSigner.wv != nil && a.guestSigner.busy == 0 {
		a.destroyGuestLiveSigner()
	}
}

// signGuestLiveStub reuses a mounted 2x2 idle-expiring WebView at
// https://live.douyin.com/robots.txt with webmssdk.es5.js to compute
// frontierSign({"X-MS-STUB": stub})["X-Bogus"] without spawning new WebViews
// on reconnects or across multiple panes.
func (a *app) signGuestLiveStub(ctx context.Context, stub string) (string, error) {
	if strings.TrimSpace(stub) == "" {
		return "", errors.New("dy: empty live ws stub")
	}
	a.guestSigner.mu.Lock()
	defer a.guestSigner.mu.Unlock()

	var (
		page   *mygo.Page
		err    error
		pinned bool
	)
	a.call(func() {
		if a.win == nil || a.guestSigner.closed || ctx.Err() != nil {
			return
		}
		if a.guestSigner.wv == nil {
			a.guestSigner.wv, err = a.win.NewWebView(mygo.WebViewOptions{
				Page: mygo.PageOptions{
					Untrusted:       true,
					Session:         mygo.NewEphemeralSession(),
					UserAgentSuffix: safariUA,
				},
			})
			if err != nil {
				return
			}
			p := a.guestSigner.wv.Page()
			p.SetAudioMuted(true)
			p.LoadHTML(liveFrontierSignPage, "https://live.douyin.com/robots.txt")
		}
		a.guestSigner.busy++
		pinned = true
		a.touchGuestLiveSignerLocked()
		page = a.guestSigner.wv.Page()
	})
	if pinned {
		defer a.call(func() {
			a.guestSigner.busy--
			if !a.guestSigner.closed && a.guestSigner.wv != nil {
				a.touchGuestLiveSignerLocked()
			}
		})
	}
	if err != nil {
		return "", err
	}
	if page == nil {
		return "", errors.New("dy: guest live signer unavailable")
	}

	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	js := `const ac = window.byted_acrawler || window.BDMS;
if (!ac || typeof ac.frontierSign !== "function") return "";
const res = ac.frontierSign({ "X-MS-STUB": ` + strconv.Quote(stub) + ` });
return (res && res["X-Bogus"]) ? String(res["X-Bogus"]) : "";`

	for sctx.Err() == nil {
		if val, eerr := page.EvalContext(sctx, js); eerr == nil {
			if sig, ok := val.(string); ok && strings.TrimSpace(sig) != "" {
				return strings.TrimSpace(sig), nil
			}
		}
		select {
		case <-sctx.Done():
		case <-time.After(180 * time.Millisecond):
		}
	}
	if err := sctx.Err(); err != nil {
		return "", err
	}
	return "", errors.New("dy: frontierSign timed out")
}

// Guest HTTP responses omit the message cursor. Connect in pure Go via
// LiveConnectWS after a one-shot webmssdk frontierSign (destroying the WebView
// immediately), falling back to the isolated room WebView if webmssdk fails.
func (a *app) readGuestLiveRoom(ctx context.Context, chat *liveRoomView) {
	if a.c != nil && chat != nil && chat.room != nil && (chat.room.RoomID != "" || chat.room.WebRID != "") {
		var (
			mu      sync.Mutex
			pending []dy.LiveMessage
			notify  = make(chan struct{}, 1)
		)
		drain := func() []dy.LiveMessage {
			mu.Lock()
			defer mu.Unlock()
			if len(pending) == 0 {
				return nil
			}
			out := pending
			pending = nil
			return out
		}
		stopWS, err := a.c.LiveConnectWS(ctx, dy.LiveWSConfig{
			RoomID: chat.room.RoomID,
			WebRID: chat.room.WebRID,
			Sign: func(sctx context.Context, _, _, stub string) (string, error) {
				return a.signGuestLiveStub(sctx, stub)
			},
		}, func(msgs []dy.LiveMessage) {
			if len(msgs) == 0 {
				return
			}
			mu.Lock()
			if len(pending) < 256 {
				pending = append(pending, msgs...)
			}
			mu.Unlock()
			select {
			case notify <- struct{}{}:
			default:
			}
		})
		if err == nil {
			defer stopWS()
			a.readLiveRoom(ctx, chat, func(call context.Context) ([]dy.LiveMessage, time.Duration, error) {
				if out := drain(); len(out) > 0 {
					return out, 20 * time.Millisecond, nil
				}
				select {
				case <-notify:
					return drain(), 20 * time.Millisecond, nil
				case <-time.After(400 * time.Millisecond):
					return drain(), 20 * time.Millisecond, nil
				case <-call.Done():
					return nil, 20 * time.Millisecond, call.Err()
				}
			})
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
	a.readGuestLiveRoomWebView(ctx, chat)
}

func (a *app) readGuestLiveRoomWebView(ctx context.Context, chat *liveRoomView) {
	rules, err := livePageRules()
	var page *mygo.Page
	a.call(func() {
		if a.win == nil || a.liveChat != chat || ctx.Err() != nil {
			return
		}
		if err == nil {
			chat.view, err = a.win.NewWebView(mygo.WebViewOptions{URL: liveRoomURL(chat.room.WebRID), Page: mygo.PageOptions{
				Untrusted: true, Session: mygo.NewEphemeralSession(), UserAgentSuffix: safariUA,
				ContentRules: []*mygo.ContentRules{rules}, PreloadScript: liveBridge,
			}})
		}
		if err != nil {
			chat.status = "直播消息暂不可用"
			return
		}
		page = chat.view.Page()
		page.SetAudioMuted(true)
	})
	if page == nil {
		return
	}
	a.readLiveRoom(ctx, chat, func(call context.Context) ([]dy.LiveMessage, time.Duration, error) {
		const interval = 500 * time.Millisecond
		value, err := page.EvalContext(call, `return JSON.stringify(window.myDouyinLive?.() ?? null)`)
		var batch struct {
			Opened bool
			Last   int64
			Frames [][]byte
		}
		if text, ok := value.(string); err == nil && ok {
			_ = json.Unmarshal([]byte(text), &batch)
		}
		var messages []dy.LiveMessage
		for _, frame := range batch.Frames {
			decoded, err := dy.LiveMessages(frame)
			if err == nil {
				messages = append(messages, decoded...)
			}
		}
		if !batch.Opened || time.Since(time.UnixMilli(batch.Last)) >= 40*time.Second {
			return messages, interval, errors.New("dy: live push not connected")
		}
		return messages, interval, nil
	})
}

// liveSendDouyinChat posts text to the Douyin room webRID from MyLive through
// the signed-in room page, as the Douyin mode's live room does. MyLive keeps
// one such page: a send to another room replaces it once it is idle.
func (a *app) liveSendDouyinChat(ctx context.Context, l *liveApp, webRID, text string) (dy.LiveMessage, error) {
	v, err := a.c.LiveRoom(ctx, webRID)
	if err != nil {
		return dy.LiveMessage{}, err
	}
	var wp *liveWebPage
	busy := false
	a.call(func() {
		if a.ml != l {
			return
		}
		if old := l.dyChat; old == nil || old.webRID != webRID {
			if busy = old != nil && old.webBusy > 0; busy {
				return
			}
			if old != nil {
				old.closeWeb()
			}
			page := &liveWebPage{webRID: webRID}
			page.alive = func() bool { return a.ml == l && l.dyChat == page }
			l.dyChat = page
		}
		wp = l.dyChat
	})
	if busy {
		return dy.LiveMessage{}, errors.New("另一个抖音直播间的弹幕还在发送，请稍后再试")
	}
	if wp == nil {
		return dy.LiveMessage{}, errors.New("直播间暂时无法载入，请稍后再试")
	}
	eval, done, err := a.liveWritePage(ctx, wp, false)
	if err != nil {
		return dy.LiveMessage{}, err
	}
	defer done()
	return dy.SendLiveComment(ctx, eval, *v.Live, text)
}

// Open the signed-in room page only while a write or a gift lookup needs it.
func (a *app) liveWritePage(ctx context.Context, wp *liveWebPage, gifts bool) (func(context.Context, string) (any, error), func(), error) {
	unavailable := errors.New("直播间暂时无法载入，请稍后再试")
	rules, err := livePageRules()
	if err != nil {
		return nil, nil, unavailable
	}
	var page *mygo.Page
	a.call(func() {
		if !wp.alive() || a.win == nil || ctx.Err() != nil {
			return
		}
		if wp.view == nil {
			wp.view, err = a.win.NewWebView(mygo.WebViewOptions{URL: liveRoomURL(wp.webRID), Page: mygo.PageOptions{
				Untrusted: true, UserAgentSuffix: safariUA, ContentRules: []*mygo.ContentRules{rules},
				Session: a.web.session.Load(), // the account in use's login
			}})
			if err != nil {
				return
			}
			wp.view.Page().SetAudioMuted(true)
		}
		wp.webGen++
		if wp.webIdle != nil {
			wp.webIdle.Stop()
			wp.webIdle = nil
		}
		wp.webBusy++
		page = wp.view.Page()
	})
	if page == nil {
		return nil, nil, unavailable
	}
	done := func() {
		a.post(func() {
			wp.webBusy--
			if !wp.alive() || wp.webBusy != 0 {
				return
			}
			generation := wp.webGen
			wp.webIdle = time.AfterFunc(webIdle, func() {
				a.post(func() {
					if wp.alive() && wp.webGen == generation && wp.webBusy == 0 {
						wp.closeWeb()
					}
				})
			})
		})
	}
	ready, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	check := `return location.origin === 'https://live.douyin.com' && location.pathname === ` + strconv.Quote("/"+wp.webRID) +
		` && document.readyState === 'complete' && typeof window.bdms === 'object'`
	if gifts {
		check += ` && !!document.querySelector('[data-e2e="gifts-container"] .gift_item_gift_bar')`
	}
	for ready.Err() == nil {
		if value, err := page.EvalContext(ready, check); err == nil && value == true {
			return page.EvalContext, done, nil
		}
		select {
		case <-ready.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	done()
	return nil, nil, unavailable
}
