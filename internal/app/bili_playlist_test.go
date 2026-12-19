package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func makeBiliTestVideos(prefix string, n int) []bili.Video {
	out := make([]bili.Video, n)
	for i := range n {
		id := i + 1
		out[i] = bili.Video{
			AID:      int64(1000 + id),
			BVID:     fmt.Sprintf("BV1%s%07d", prefix, id),
			CID:      int64(2000 + id),
			Title:    fmt.Sprintf("测试视频 %d", id),
			Duration: time.Minute,
			Owner:    bili.Author{MID: 88, Name: "测试UP"},
		}
	}
	return out
}

func newBiliPlaylistTestService(wl []bili.Video, favPages map[int][]bili.Video, multiP map[string][]bili.Page) *stubBiliService {
	byBVID := map[string]bili.Video{}
	for _, v := range wl {
		byBVID[v.BVID] = v
	}
	for _, page := range favPages {
		for _, v := range page {
			byBVID[v.BVID] = v
		}
	}
	return &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试用户"},
		navFn: func(context.Context) (bili.Account, bool, error) {
			return bili.Account{MID: 42, Name: "测试用户"}, true, nil
		},
		watchLaterFn: func(context.Context) ([]bili.Video, error) {
			return append([]bili.Video(nil), wl...), nil
		},
		favFoldersFn: func(context.Context, int64) ([]bili.FavFolder, error) {
			total := 0
			for _, p := range favPages {
				total += len(p)
			}
			return []bili.FavFolder{{ID: 501, Title: "学习资料", Count: total}}, nil
		},
		favResourcesFn: func(_ context.Context, folderID int64, page int) ([]bili.Video, bool, error) {
			if folderID != 501 {
				return nil, false, nil
			}
			items := favPages[page]
			_, more := favPages[page+1]
			return append([]bili.Video(nil), items...), more, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			v := byBVID[bvid]
			if v.BVID == "" {
				v = bili.Video{AID: 9999, BVID: bvid, CID: 9999, Title: bvid, Duration: time.Minute}
			}
			pages := multiP[bvid]
			if len(pages) == 0 {
				pages = []bili.Page{{CID: v.CID, Index: 1, Part: "正片", Duration: v.Duration}}
			}
			return bili.VideoDetail{Video: v, Pages: pages}, nil
		},
	}
}

func TestBiliWatchLaterPlaylistPlayAllAndCardClick(t *testing.T) {
	t.Parallel()
	wl := makeBiliTestVideos("wl", 3)
	svc := newBiliPlaylistTestService(wl, nil, nil)
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "auth checked", func() bool { return a.bili.authChecked && a.bili.signedIn })

	a.biliSelectRoot(biliRootMine)
	a.bili.mine.tab = biliMineTabWatchLater
	tt.Frame()
	waitUntil(t, a, tt, "watch later loaded", func() bool { return a.bili.mine.watchLaterLoaded })
	tt.Frame()

	for _, btn := range []string{"播放全部", "倒序播放", "随机播放"} {
		if _, ok := tt.Access(btn); !ok {
			t.Fatalf("watch later bar missing %q button", btn)
		}
	}

	// Click "播放全部" -> opens player with playlist starting at item 1.
	if err := tt.Click("播放全部"); err != nil {
		t.Fatalf("click 播放全部: %v", err)
	}
	waitUntil(t, a, tt, "playing first watch later", func() bool {
		return a.biliPlaying() && a.bili.player.detailLoaded && a.bili.player.video.BVID == wl[0].BVID
	})
	bp := a.bili.player
	if !bp.hasPlaylist() || bp.playlist.pos != 0 || len(bp.playlist.queue) != 3 {
		t.Fatalf("playlist = %+v, want 3 items at pos 0", bp.playlist)
	}
	if bp.drawerTab != biliDrawerTabComments {
		t.Fatalf("watch later opened tab %d, want comments", bp.drawerTab)
	}
	click(t, tt, "播放列表")
	if bp.drawerTab != biliDrawerTabPlaylist || !tt.HasText("1 / 3") {
		t.Fatalf("drawerTab=%d texts=%q; want playlist tab showing 1 / 3", bp.drawerTab, tt.Texts())
	}

	// Return to Watch Later and click the 2nd video card directly -> attaches playlist at index 1.
	a.biliPop()
	tt.Frame()
	if err := tt.Click(wl[1].Title); err != nil {
		t.Fatalf("click card 2: %v", err)
	}
	waitUntil(t, a, tt, "playing second watch later", func() bool {
		return a.biliPlaying() && a.bili.player.detailLoaded && a.bili.player.video.BVID == wl[1].BVID
	})
	if a.bili.player.playlist == nil || a.bili.player.playlist.pos != 1 {
		t.Fatalf("card click playlist pos = %v, want 1", a.bili.player.playlist)
	}
	if len(a.bili.stack) != 1 {
		t.Fatalf("stack depth = %d, want 1", len(a.bili.stack))
	}

	// Bottom control bar exposes 上一条 / 下一条 and steps through playlist without stacking pages.
	if err := tt.Click("下一条"); err != nil {
		t.Fatalf("click 下一条: %v", err)
	}
	waitUntil(t, a, tt, "stepped to item 3", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == wl[2].BVID
	})
	if len(a.bili.stack) != 1 || a.bili.player.playlist.pos != 2 {
		t.Fatalf("after 下一条: stack=%d pos=%d, want 1 / 2", len(a.bili.stack), a.bili.player.playlist.pos)
	}

	if err := tt.Click("上一条"); err != nil {
		t.Fatalf("click 上一条: %v", err)
	}
	waitUntil(t, a, tt, "stepped back to item 2", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == wl[1].BVID
	})
	if len(a.bili.stack) != 1 || a.bili.player.playlist.pos != 1 {
		t.Fatalf("after 上一条: stack=%d pos=%d, want 1 / 1", len(a.bili.stack), a.bili.player.playlist.pos)
	}

	// Return and click "倒序播放" -> starts from the last video (wl[2]) in reverse order.
	a.biliPop()
	tt.Frame()
	if err := tt.Click("倒序播放"); err != nil {
		t.Fatalf("click 倒序播放: %v", err)
	}
	waitUntil(t, a, tt, "playing last item in reverse", func() bool {
		return a.biliPlaying() && a.bili.player.video.BVID == wl[2].BVID && a.bili.player.playlist.order == biliPlayOrderReverse
	})
}

func TestBiliFavFolderPlaylistAndPagination(t *testing.T) {
	t.Parallel()
	allFav := makeBiliTestVideos("fv", 5)
	favPages := map[int][]bili.Video{
		1: allFav[:3],
		2: allFav[3:],
	}
	svc := newBiliPlaylistTestService(nil, favPages, nil)
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "auth checked", func() bool { return a.bili.authChecked && a.bili.signedIn })

	a.biliSelectRoot(biliRootMine)
	a.bili.mine.tab = biliMineTabFavorites
	tt.Frame()
	waitUntil(t, a, tt, "fav page 1 loaded", func() bool {
		return a.bili.mine.activeFolderID == 501 && a.bili.mine.favList(501).loaded
	})
	tt.Frame()

	// Click card 2 directly from favorites grid -> attaches playlist and triggers page 2 prefetch.
	if err := tt.Click(allFav[1].Title); err != nil {
		t.Fatalf("click fav card 2: %v", err)
	}
	waitUntil(t, a, tt, "fav playlist loaded with page 2", func() bool {
		bp := a.bili.player
		return bp != nil && bp.hasPlaylist() && len(bp.playlist.queue) == 5 && !bp.playlist.hasMore
	})
	bp := a.bili.player
	if bp.video.BVID != allFav[1].BVID || bp.playlist.pos != 1 {
		t.Fatalf("active=%s pos=%d, want %s / 1", bp.video.BVID, bp.playlist.pos, allFav[1].BVID)
	}
	if bp.drawerTab != biliDrawerTabComments {
		t.Fatalf("favorite opened tab %d, want comments", bp.drawerTab)
	}
	click(t, tt, "播放列表")
	if !tt.HasText("收藏夹 · 学习资料") {
		t.Fatalf("missing favorite folder header in drawer, texts=%q", tt.Texts())
	}

	// Step forward to page 2 video (index 3) via keyboard shortcut N.
	tt.Key(0, ui.KeyN)
	tt.Frame()
	waitUntil(t, a, tt, "moved to fav 3", func() bool { return a.bili.player.video.BVID == allFav[2].BVID })
	tt.Key(0, ui.KeyN)
	tt.Frame()
	waitUntil(t, a, tt, "moved to fav 4 from page 2", func() bool { return a.bili.player.video.BVID == allFav[3].BVID })
	if a.bili.player.drawerTab != biliDrawerTabPlaylist {
		t.Fatal("changing videos lost the selected playlist tab")
	}
	if len(a.bili.stack) != 1 {
		t.Fatalf("stack depth = %d, want 1", len(a.bili.stack))
	}
}

func TestBiliPlaylistOrderModesAutoNextAndMultiP(t *testing.T) {
	t.Parallel()
	wl := makeBiliTestVideos("od", 5)
	multiP := map[string][]bili.Page{
		wl[0].BVID: {
			{CID: wl[0].CID, Index: 1, Part: "第一P", Duration: time.Minute},
			{CID: wl[0].CID + 100, Index: 2, Part: "第二P", Duration: time.Minute},
		},
	}
	svc := newBiliPlaylistTestService(wl, nil, multiP)
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "auth checked", func() bool { return a.bili.authChecked && a.bili.signedIn })

	// Open playlist with deterministic seed in sequential order.
	pl := newBiliPlaylist(biliPlaylistWatchLater, 0, "", wl, 0, biliPlayOrderSeq, false, 12345)
	a.biliOpenPlaylist(pl)
	tt.Frame()
	waitUntil(t, a, tt, "first multi-P video ready", func() bool {
		bp := a.bili.player
		return bp != nil && bp.detailLoaded && len(bp.detail.Pages) == 2 && bp.pl.vp != nil
	})

	a.autoNext = true
	a.biliAutoNext = true // B 站 has its own 连播 (#949)
	// 1. Multi-P video finishing P1 advances to P2 first, NOT the next playlist item.
	a.biliFinish(a.bili.player, time.Minute, time.Minute)
	waitUntil(t, a, tt, "advanced to P2", func() bool {
		bp := a.bili.player
		return bp != nil && bp.video.BVID == wl[0].BVID && bp.partIdx == 1 && bp.pl.vp != nil
	})

	// 2. Finishing last P (P2) automatically plays next playlist video (wl[1]).
	a.biliFinish(a.bili.player, time.Minute, time.Minute)
	waitUntil(t, a, tt, "auto-advanced to wl[1]", func() bool {
		bp := a.bili.player
		return bp != nil && bp.video.BVID == wl[1].BVID && bp.pl.vp != nil
	})
	if len(a.bili.stack) != 1 {
		t.Fatalf("stack depth after auto-next = %d, want 1", len(a.bili.stack))
	}

	// 3. Switch to Reverse mode via drawer button: stays on wl[1], next plays wl[0].
	click(t, tt, "播放列表")
	if err := tt.Click("倒序"); err != nil {
		t.Fatalf("click 倒序: %v", err)
	}
	tt.Frame()
	if a.bili.player.video.BVID != wl[1].BVID || pl.order != biliPlayOrderReverse {
		t.Fatalf("after 倒序: bvid=%s order=%v", a.bili.player.video.BVID, pl.order)
	}
	a.biliFinish(a.bili.player, time.Minute, time.Minute)
	waitUntil(t, a, tt, "reverse auto-next to wl[0]", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == wl[0].BVID
	})

	// 4. Switch to Shuffle mode via drawer button: current stays at pos 0, stepping visits
	// all remaining unique videos without repeating, and Prev returns to the exact prior video.
	if err := tt.Click("随机"); err != nil {
		t.Fatalf("click 随机: %v", err)
	}
	tt.Frame()
	if pl.order != biliPlayOrderShuffle || pl.pos != 0 || a.bili.player.video.BVID != wl[0].BVID {
		t.Fatalf("after 随机: order=%v pos=%d bvid=%s", pl.order, pl.pos, a.bili.player.video.BVID)
	}
	visited := []string{a.bili.player.video.BVID}
	seen := map[string]bool{visited[0]: true}
	for step := 1; step < len(wl); step++ {
		if !a.biliStepPlaylist(1) {
			t.Fatalf("shuffle step %d failed", step)
		}
		tt.Frame()
		cur := a.bili.player.video.BVID
		if seen[cur] {
			t.Fatalf("shuffle repeated video %s in %v", cur, visited)
		}
		seen[cur] = true
		visited = append(visited, cur)
	}
	if len(visited) != len(wl) {
		t.Fatalf("shuffle visited %d items, want %d", len(visited), len(wl))
	}
	// Pressing Prev twice walks back along the exact played shuffle history.
	if !a.biliStepPlaylist(-1) || a.bili.player.video.BVID != visited[len(visited)-2] {
		t.Fatalf("shuffle prev 1 got %s, want %s", a.bili.player.video.BVID, visited[len(visited)-2])
	}
	if !a.biliStepPlaylist(-1) || a.bili.player.video.BVID != visited[len(visited)-3] {
		t.Fatalf("shuffle prev 2 got %s, want %s", a.bili.player.video.BVID, visited[len(visited)-3])
	}

	// 5. Clicking a playlist entry directly in the sidebar switches in-place without stacking pages.
	targetVideo, _ := pl.entryAt(0)
	if err := tt.Click(targetVideo.Title); err != nil {
		t.Fatalf("click sidebar playlist row %q: %v", targetVideo.Title, err)
	}
	waitUntil(t, a, tt, "jumped via sidebar row", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == targetVideo.BVID
	})
	if len(a.bili.stack) != 1 || pl.pos != 0 {
		t.Fatalf("after sidebar jump: stack=%d pos=%d, want 1 / 0", len(a.bili.stack), pl.pos)
	}
}
