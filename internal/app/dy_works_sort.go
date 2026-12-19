package app

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

type worksSort struct {
	latest map[string]int
	ranked int
	reads  int
	after  time.Time
}

func (o *worksSort) hot() bool { return o.latest != nil }

func (o *worksSort) rank(p *page, items []dy.Video, hot bool) {
	n := len(items)
	if p != nil {
		n = len(p.list)
	}
	if hot == o.hot() && (!hot || o.ranked == n) {
		return
	}
	if !o.hot() {
		o.latest = make(map[string]int, n)
	}
	video := func(i int) *dy.Video {
		if p != nil {
			return &p.list[i].v
		}
		return &items[i]
	}
	for i := o.ranked; i < n; i++ {
		o.latest[video(i).ID] = i
	}
	less := func(i, j int) bool {
		a, b := video(i), video(j)
		if !hot {
			return o.latest[a.ID] < o.latest[b.ID]
		}
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		return !a.Pinned && a.Likes > b.Likes
	}
	if p != nil {
		var current *slot
		if p.idx < n {
			current = p.list[p.idx]
		}
		sort.SliceStable(p.list, less)
		if current != nil {
			p.idx = slices.Index(p.list, current)
		}
	} else {
		sort.SliceStable(items, less)
	}
	if hot {
		o.ranked = n
	} else {
		o.latest, o.ranked = nil, 0
	}
}

func (a *app) setWorksSort(sh *sheet, hot bool) {
	f := sh.author
	if hot && (f.startCursor != 0 || f.seeking) {
		oldest, _ := worksHeadBounds(f.headItems)
		f = &sheetFeed{of: f.of, profile: f.profile, items: slices.Clone(f.headItems), next: a.feedPager(sh, sheetTabAuthor, oldest)}
		sh.author = f
	}
	f.order.rank(f.page, f.items, hot)
	if f.page != nil {
		f.items = f.items[:0]
	}
	f.recenterID = ""
	f.list.ScrollTo(0, ui.Start)
}

func (o *worksSort) prefetch(c *ui.Context, n int, more func()) {
	if !o.hot() || n >= 60 || o.reads >= 4 {
		return
	}
	if wait := o.after.Sub(c.Now()); wait > 0 {
		c.After(wait)
		return
	}
	o.after = c.Now().Add(350 * time.Millisecond)
	o.reads++
	more()
}

func (o *worksSort) controls(c *ui.Context, pad float32, n int, done bool, change func(bool)) {
	ui.Row(c.Key("works-order")).Padding(0, pad, 10, pad).Gap(10).AlignItems(ui.Center).Children(func() {
		(&settingsUI{c: c}).seg("works-sort", "作品排序", onOff(o.hot(), "最热", "最新"), []string{"最新", "最热"}, func(label string) {
			change(label == "最热")
			c.Invalidate()
		})
		if o.hot() {
			text := onOff(done, "全部 %d 个作品 · 按赞排序", "已加载 %d 个作品 · 按赞排序")
			ui.Text(c, tl(fmt.Sprintf(text, n))).FontSize(12).TextColor(pal.muted).Shrink(1).MinWidth(0)
		}
	})
}

func (a *app) authorWorksHeader(c *ui.Context, p *page) {
	o := &p.order
	o.controls(c, 24, len(p.list), p.done, func(hot bool) {
		o.rank(p, nil, hot)
		p.gridList.ScrollTo(0, ui.Start)
	})
	if !p.fetching && !p.done && p.msg == "" {
		o.prefetch(c, len(p.list), func() { a.more(p) })
	}
}
