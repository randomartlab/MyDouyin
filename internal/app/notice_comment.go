package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

type commentFocus struct {
	id, root string
	until    time.Time
}

func (a *app) locateNoticeComment(c *ui.Context, sh *sheet) {
	f := sh.focus
	if f == nil || a.sheet != sh || sh.tab != sheetTabComments {
		return
	}
	if !f.until.IsZero() {
		if left := f.until.Sub(c.Now()); left > 0 {
			c.After(left)
		} else {
			sh.focus = nil
		}
		return
	}
	for row, r := range sh.rows {
		if r.kind != rowComment || sh.items[r.ci].ID != f.root {
			continue
		}
		if f.id == f.root {
			f.show(c, sh, row)
		} else {
			a.locateNoticeReply(c, sh, row)
		}
		return
	}
	if sh.fetching || sh.msg != "" {
		return
	}
	if !sh.done {
		a.moreComments(sh)
		return
	}
	sh.focus = nil
	a.toast = "未找到这条评论"
}

func (a *app) locateNoticeReply(c *ui.Context, sh *sheet, row int) {
	f := sh.focus
	th := sh.threads[f.root]
	if th == nil {
		cm := &sh.items[sh.rows[row].ci]
		cm.Replies = max(1, cm.Replies)
		th = &thread{video: sh.v.ID, cid: cm.ID, open: true, next: a.c.RepliesAt(sh.v.ID, cm.ID, f.id)}
		if sh.threads == nil {
			sh.threads = map[string]*thread{}
		}
		sh.threads[cm.ID] = th
		sh.list.ScrollTo(row, ui.Center)
		a.moreReplies(th)
		return
	}
	if !th.open {
		sh.focus = nil
		return
	}
	if th.fetching || th.msg != "" {
		return
	}
	for j, reply := range th.items {
		if reply.ID != f.id {
			continue
		}
		if j >= th.visibleReplies() {
			th.limit = j + 1
			c.Invalidate() // rebuild sh.rows with this reply
			return
		}
		f.show(c, sh, row+j+1)
		return
	}
	if !th.done {
		a.moreReplies(th)
		return
	}
	sh.focus = nil
	a.toast = "未找到这条评论"
}

func (f *commentFocus) show(c *ui.Context, sh *sheet, row int) {
	sh.list.ScrollTo(row, ui.Center)
	f.until = c.Now().Add(2 * time.Second)
	c.After(2 * time.Second)
}

func (sh *sheet) commentHighlight(id string) ui.Color {
	if f := sh.focus; f != nil && !f.until.IsZero() && f.id == id {
		return pal.accent.Alpha(0.13)
	}
	return ui.Color{}
}
