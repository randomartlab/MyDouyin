package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	// autoLoadMargin is how near, in DIPs, the end of a paged list comes
	// to the window before its next page loads by itself.
	autoLoadMargin = 160
	// autoLoadDwell is how long the end stays in view before a page loads:
	// scrolling past it asks nothing, and a list short of the window fills
	// a page at a time, no faster.
	autoLoadDwell = 300 * time.Millisecond
	// autoLoadFills caps the pages loaded in a row while the end never left
	// the view: a source of tiny pages, or a reply thread hundreds long,
	// waits for the user's scroll or press after that many.
	autoLoadFills = 5
	// autoLoadStalls caps the pages in a row that brought no new rows: a
	// source that says it has more but sends nothing is not asked forever.
	autoLoadStalls = 2
)

// autoPager loads the next page of a paged list by itself as the list's
// end shows, where a press on 更多 used to: a list too short to scroll,
// or a reply thread scrolled to. Its button stays for when it stops.
type autoPager struct {
	rows   int       // the rows when it last looked
	since  time.Time // when the end showed with the list ready to load, zero while not
	asked  bool      // it asked for a page at rows, and no rows came since
	stalls int       // pages in a row it asked for that brought no rows
	fills  int       // pages it asked for since the end last left the view
}

// load calls more once end, what ends the list (its footer, or a thread's
// row with 展开更多), showed within autoLoadMargin for autoLoadDwell. can
// tells the list may load now: it has more, is not loading, and its last
// page did not fail; a failed page waits for 重试. A list with no rows
// loads its first page elsewhere. Call it after building end, every
// frame end is built; end keeps its identity as pages come, as a keyed
// row of a ui.List does, so that showing it anew means it was away.
func (p *autoPager) load(c *ui.Context, end ui.Element, rows int, can bool, more func()) {
	in := end.InViewMargin(autoLoadMargin)
	if rows != p.rows {
		if rows < p.rows {
			p.fills = 0 // the list started again
		}
		p.rows, p.asked, p.stalls, p.since = rows, false, 0, time.Time{}
	}
	if !in {
		p.fills = 0
	}
	if !in || !can || rows == 0 || p.fills >= autoLoadFills || p.stalls >= autoLoadStalls {
		p.since = time.Time{}
		return
	}
	now := c.Now()
	if p.since.IsZero() {
		p.since = now
	}
	if wait := autoLoadDwell - now.Sub(p.since); wait > 0 {
		c.After(wait)
		return
	}
	p.since = time.Time{}
	if p.asked {
		if p.stalls++; p.stalls >= autoLoadStalls {
			return
		}
	}
	p.asked = true
	p.fills++
	more()
	c.Invalidate()
}

// footPager is the autoPager of a footer shared by lists that keep no
// pager of their own (fqListFooter), by the footer's key: a list loaded
// again from its start shows fewer rows, which starts its pager over.
func (a *app) footPager(key string) *autoPager {
	p := a.footPagers[key]
	if p == nil {
		if a.footPagers == nil {
			a.footPagers = map[string]*autoPager{}
		}
		p = &autoPager{}
		a.footPagers[key] = p
	}
	return p
}
