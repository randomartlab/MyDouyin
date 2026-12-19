package app

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/yt"
)

// ytHiding is what *yt.Client keeps out of the recommendations (不感兴趣,
// 不看此频道), and takes out of the watch history.
type ytHiding interface {
	NotInterested(ctx context.Context, v yt.Video, on bool) error
	BlockChannel(id, name string, on bool) error
	Hidden() yt.Hidden
	RemoveFromHistory(ctx context.Context, token string) error
}

// showingHistory tells whether 我的's 观看历史 is the page showing.
func (y *ytApp) showingHistory() bool {
	return y.top() == nil && y.root == ytRootMine && y.mineTabAt(y.mineTab).browseID == yt.BrowseHistory
}

// ytCardMenu is what a right click on v's card opens: 下载封面, and 不感兴趣
// and 不看此频道 on a recommendation, or 从观看记录中移除 in 观看历史.
func (a *app) ytCardMenu(el ui.Element, y *ytApp, v yt.Video) {
	_, canHide := y.svc.(ytHiding)
	history := y.showingHistory()
	el.ContextMenu(func(m *ui.Menu) {
		if y.img != nil && strings.TrimSpace(v.Cover) != "" && m.Item(tl("下载封面")).Chosen() {
			a.downloadCover(v.Cover, "YouTube", v.Title, v.ID, y.img.fetch)
		}
		if !canHide || v.ID == "" {
			return
		}
		if history {
			if m.Item(tl("从观看记录中移除")).Chosen() {
				a.ytRemoveFromHistory(v)
			}
			return
		}
		if m.Item(tl("不感兴趣")).Chosen() {
			a.ytNotInterested(v)
		}
		if v.ChannelID != "" && m.Item(tl("不看此频道")).Chosen() {
			a.ytBlockChannel(v)
		}
	})
}

// ytDropFromFeeds takes the cards drop picks off the recommendation lists.
func (y *ytApp) ytDropFromFeeds(drop func(yt.Video) bool) {
	lists := []*ytVideoList{y.home, y.live}
	for _, l := range y.exploreList {
		lists = append(lists, l)
	}
	for _, l := range lists {
		l.items = slices.DeleteFunc(l.items, drop)
	}
}

func (a *app) ytNotInterested(v yt.Video) {
	y := a.yt
	h := y.svc.(ytHiding)
	y.ytDropFromFeeds(func(x yt.Video) bool { return x.ID == v.ID })
	a.toast = "不会再推荐这个视频"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		err := h.NotInterested(ctx, v, true)
		cancel()
		if err != nil {
			a.post(func() { a.toast = "没能记住不感兴趣：" + err.Error() })
		}
	}()
}

func (a *app) ytBlockChannel(v yt.Video) {
	y := a.yt
	if err := y.svc.(ytHiding).BlockChannel(v.ChannelID, v.Author, true); err != nil {
		a.toast = "没能屏蔽频道：" + err.Error()
		return
	}
	y.ytDropFromFeeds(func(x yt.Video) bool { return x.ChannelID == v.ChannelID })
	a.toast = "不再推荐「" + ytFirstNonEmpty(v.Author, v.ChannelID) + "」的视频，可在设置里恢复"
}

// ytRemoveFromHistory takes v out of the account's 观看记录 and out of the
// watch timeline here.
func (a *app) ytRemoveFromHistory(v yt.Video) {
	y := a.yt
	h := y.svc.(ytHiding)
	l := y.mineLists[yt.BrowseHistory]
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		err := h.RemoveFromHistory(ctx, v.FeedbackToken)
		cancel()
		a.post(func() {
			if a.yt != y {
				return
			}
			if err != nil {
				a.toast = "没能移除观看记录：" + err.Error()
				return
			}
			if l != nil {
				l.items = slices.DeleteFunc(l.items, func(x yt.Video) bool { return x.ID == v.ID })
			}
			a.hub.Forget(hub.YouTube, v.ID)
			a.toast = "已从观看记录中移除"
		})
	}()
}

// ytClearLocalHistory forgets every YouTube video on the watch timeline
// here, their resume points with them; YouTube's own 观看记录 stays.
func (a *app) ytClearLocalHistory() {
	a.hub.Clear(hub.YouTube)
	a.toast = "已清空本地 YouTube 观看记录"
}

// ytBlockedRow is 设置's list of the channels 不看此频道 hid, each a pill
// that shows it again.
func (a *app) ytBlockedRow(c *ui.Context, row func(string, string, func())) {
	if a.yt == nil {
		return
	}
	h, ok := a.yt.svc.(ytHiding)
	if !ok {
		return
	}
	blocked := h.Hidden().Channels
	if len(blocked) == 0 {
		return
	}
	row("不看的 YouTube 频道", "这些频道的视频不会出现在推荐里，点一下恢复", func() {
		ui.Row(c).Gap(6).Wrap().Children(func() {
			for _, ch := range blocked {
				if a.biliPill(c, "yt-unblock:"+ch.ID, "恢复「"+ytFirstNonEmpty(ch.Name, ch.ID)+"」", false) {
					if err := h.BlockChannel(ch.ID, ch.Name, false); err != nil {
						a.toast = "没能恢复频道：" + err.Error()
					}
				}
			}
		})
	})
}
