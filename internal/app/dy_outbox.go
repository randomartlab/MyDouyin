package app

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

// dyOutbox sends what the user asked Douyin to deliver (a share to a friend,
// a direct message) in the background, one at a time in the order asked
// (#950). Every send goes through the app's one Douyin page, which takes one
// at a time anyway; a queue keeps them in order instead of racing for it.
// Its goroutine ends when nothing is left to send.
type dyOutbox struct {
	mu      sync.Mutex
	jobs    []func()
	running bool
}

func (o *dyOutbox) add(job func()) {
	o.mu.Lock()
	o.jobs = append(o.jobs, job)
	start := !o.running
	o.running = true
	o.mu.Unlock()
	if start {
		go o.drain()
	}
}

func (o *dyOutbox) drain() {
	for {
		o.mu.Lock()
		if len(o.jobs) == 0 {
			o.running = false
			o.mu.Unlock()
			return
		}
		job := o.jobs[0]
		o.jobs[0] = nil
		o.jobs = o.jobs[1:]
		o.mu.Unlock()
		job()
	}
}

// shareTo sends v to u in a direct message, the panel's button showing how
// it goes; one that fails can be tried again, and says why. It goes in the
// background behind the other sends (#950): the panel can close, the video
// go on. One that may have gone without Douyin confirming it stays
// unconfirmed, not to be sent twice (#993).
func (a *app) shareTo(v dy.Video, u dy.Sharee) {
	if a.sendShare == nil {
		return
	}
	if a.shared == nil {
		a.shared = map[string]string{}
	}
	key := shareKey(v, u)
	a.shared[key] = "sending"
	send := a.sendShare
	a.outbox.add(func() {
		err := send(v, u)
		a.post(func() {
			if errors.Is(err, dy.ErrShareUnconfirmed) {
				a.shared[key] = "unconfirmed"
				a.toast = "分享给" + u.Name + "：" + err.Error()
				return
			}
			if err != nil {
				delete(a.shared, key)
				a.toast = "没分享给" + u.Name + "：" + err.Error()
				return
			}
			a.shared[key] = "done"
		})
	})
}

// dmOutgoing is a text reply on its way: shown at the end of its chat as
// soon as it is sent, its draft cleared for the next one, until Douyin
// confirms it or turns it down.
type dmOutgoing struct {
	chat string
	text string
}

// queueDMText sends text to ch in the background: the composer is free at
// once, and the reply shows as sending in the chat. draft is what the box
// held, put back if the send fails.
func (a *app) queueDMText(d *dms, ch dy.Chat, draft, text string, send func(dy.Chat, string) (dy.Message, error)) {
	d.outgoing = append(d.outgoing, dmOutgoing{chat: ch.ID, text: text})
	if !d.sending {
		d.sending, d.sendChat = true, ch.ID
	}
	d.draft, d.sendError = "", ""
	delete(d.drafts, ch.ID)
	a.outbox.add(func() {
		msg, err := send(ch, text)
		a.post(func() { a.dmTextDone(d, ch, draft, text, msg, err) })
	})
}

// dmTextDone settles the oldest reply on its way, which the outbox sent.
func (a *app) dmTextDone(d *dms, ch dy.Chat, draft, text string, msg dy.Message, err error) {
	if a.dms != d || len(d.outgoing) == 0 {
		return
	}
	d.outgoing = d.outgoing[1:]
	d.sending, d.sendChat = len(d.outgoing) > 0, ""
	if d.sending {
		d.sendChat = d.outgoing[0].chat
	}
	if err != nil {
		// The words go back to be sent again, unless the user typed others.
		if d.open >= 0 && d.open < len(d.chats) && d.chats[d.open].ID == ch.ID {
			if d.draft == "" {
				d.draft = draft
			}
		} else if d.drafts[ch.ID] == "" {
			if d.drafts == nil {
				d.drafts = map[string]string{}
			}
			d.drafts[ch.ID] = draft
		}
		a.dmSendFailed(d, ch, err)
		return
	}
	if msg.Text == "" {
		msg.Text = text
	}
	a.dmAppendSent(d, ch, msg)
}

// dmOutgoingBubbles shows the replies to chat still on their way.
func (a *app) dmOutgoingBubbles(c *ui.Context, d *dms, chat string) {
	for i, o := range d.outgoing {
		if o.chat != chat {
			continue
		}
		ui.Row(c.Key(fmt.Sprint("outgoing:", i))).Justify(ui.End).Children(func() {
			ui.Column(c).MaxWidth(250).Padding(8, 12).Radius(12).Background(pal.accent.Alpha(0.6)).Gap(3).Children(func() {
				a.chatText(c, strings.TrimSpace(o.text), 13.5, white).Selectable()
				ui.Text(c, tl("发送中…")).FontSize(10).TextColor(ui.RGBA(255, 255, 255, 0.7))
			})
		})
	}
}
