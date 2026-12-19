package app

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

type biliCollectionKey struct {
	id     int64
	season bool
}

type biliMineCollection struct {
	bili.Collection
	videos *biliVideoList
}

func (col *biliMineCollection) key() biliCollectionKey {
	return biliCollectionKey{col.ID, col.Season}
}

func (col *biliMineCollection) label() string {
	label := tl(onOff(col.Season, "合集", "订阅夹")) + " · " + col.Title
	if col.Count > 0 {
		label += fmt.Sprintf(" (%d)", col.Count)
	}
	return label
}

func (a *app) biliLoadMineCollections() {
	b := a.bili
	m := b.mine
	if m.collectionsLoading {
		return
	}
	cs, ok := b.svc.(bili.CollectionService)
	if !ok {
		m.collectionsLoaded = true
		m.collections = nil
		return
	}
	m.collectionsLoading = true
	m.collectionsErr = ""
	m.collectionsGen++
	gen := m.collectionsGen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		cols, err := cs.CollectedFolders(ctx)
		cancel()
		a.post(func() {
			if a.bili != b || b.mine != m || m.collectionsGen != gen {
				return
			}
			m.collectionsLoading = false
			if err != nil {
				m.collectionsErr = err.Error()
				return
			}
			m.collectionsLoaded = true
			// Each refresh owns fresh video lists, even when the selection survives.
			m.collections = make([]biliMineCollection, len(cols))
			if len(cols) == 0 {
				m.activeCollection = nil
				return
			}
			active := &m.collections[0]
			for i, col := range cols {
				m.collections[i].Collection = col
				if m.activeCollection != nil && m.collections[i].key() == m.activeCollection.key() {
					active = &m.collections[i]
				}
			}
			a.biliSelectCollection(active)
		})
	}()
}

func (a *app) biliSelectCollection(col *biliMineCollection) {
	b := a.bili
	b.mine.activeCollection = col
	if col.videos != nil && col.videos.err == "" {
		return
	}
	cs := b.svc.(bili.CollectionService)
	list := &biliVideoList{loading: true}
	col.videos = list
	request := col.Collection
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		info, items, err := cs.CollectionVideos(ctx, request)
		cancel()
		a.post(func() {
			if a.bili != b {
				return
			}
			list.loading = false
			if err != nil {
				list.err = err.Error()
				return
			}
			list.items = items
			list.loaded = true
			col.Title = biliFirstNonEmpty(info.Title, col.Title)
			if info.Count > 0 {
				col.Count = info.Count
			}
			if info.Owner.Name != "" {
				col.Owner.Name = info.Owner.Name
			}
			if info.Owner.MID > 0 {
				col.Owner.MID = info.Owner.MID
			}
		})
	}()
}

func (a *app) biliMineCollectionsBody(c *ui.Context, b *biliApp, m *biliMineState) {
	winW, _ := a.roomSize(c)
	inset := biliFeedMargin(winW - a.pageLeft())
	if m.collectionsErr != "" {
		ui.Column(c).Padding(16, inset).Children(func() {
			a.biliErrorBanner(c, "mine-collections", m.collectionsErr, a.biliLoadMineCollections)
		})
	}
	if len(m.collections) == 0 {
		if m.collectionsErr == "" {
			text := onOff(m.collectionsLoading, "载入合集与订阅中…", "暂无收藏的合集与订阅")
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tl(text)).FontSize(12.5).TextColor(pal.faint)
			})
		}
		return
	}

	ui.ScrollHorizontal(c.Key("bili-collections-bar")).Height(40+barGutter).Padding(8, inset+barGutter, barGutter, inset).Gap(8).AlignItems(ui.Center).Children(func() {
		for i := range m.collections {
			col := &m.collections[i]
			if a.biliPill(c, fmt.Sprintf("bcol:%t:%d", col.Season, col.ID), col.label(), m.activeCollection == col) {
				a.biliSelectCollection(col)
			}
		}
	})
	active := m.activeCollection
	col, list := active.Collection, active.videos
	key := fmt.Sprintf("collection:%t:%d", col.Season, col.ID)
	if len(list.items) > 0 {
		a.biliPlaylistActionBarWithExtra(c, key, inset, len(list.items), func(order biliPlayOrder) {
			a.biliOpenCollectionPlaylist(col, list.items, -1, order)
		}, func() {
			if col.Owner.Name != "" && a.biliPill(c, "up:"+key, tl("UP 主")+" · "+col.Owner.Name, false) {
				a.biliOpenSpace(col.Owner.MID, col.Owner.Name, "")
			}
		})
	}
	list.onOpen = func(idx int, _ bili.Video) {
		a.biliOpenCollectionPlaylist(col, list.items, idx, biliPlayOrderSeq)
	}
	a.biliVideoGrid(c, b, key, list, "暂无可播放的视频", nil, func() { a.biliSelectCollection(active) })
}
