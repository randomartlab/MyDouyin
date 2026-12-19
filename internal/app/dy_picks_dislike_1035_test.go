package app

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// dislikePicksApp is 精选 as picksApp has it, signed in, its covers' posters
// set, and 不感兴趣 sending each id it is given to the returned channel,
// answering with err.
// Its queue is in place before root starts loading 精选, which posts to it.
func dislikePicksApp(n int, err error) (*app, chan string) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 8), signedIn: true})
	sent := make(chan string, 1)
	a.markNotInterested = func(id string) error { sent <- id; return err }
	a.picks = stub("精选", n)
	a.picks.grid = true
	for i, s := range a.picks.list {
		s.v.ID, s.v.Desc, s.loading = fmt.Sprint(i), fmt.Sprint("精选视频", i), false
		s.v.Poster = fmt.Sprintf("https://cdn.invalid/pick%d.png", i)
	}
	a.root(a.picks)
	return a, sent
}

// gameTab shows 精选's 游戏 category, n covers titled 游戏视频i.
func gameTab(a *app, n int) {
	game := stub("精选", n)
	game.grid = true
	for i, s := range game.list {
		s.v.ID, s.v.Desc, s.loading = fmt.Sprint("g", i), fmt.Sprint("游戏视频", i), false
	}
	a.tabPages = map[int]*page{0: a.picks, 300205: game}
	a.showTab(300205)
}

// #1035: 不感兴趣 shows at the top right of the 精选 card the pointer is on,
// the big first card's as the others', in 全部 as in another category, and
// while the card previews; a click tells Douyin, takes the card away at once
// and says so. Where Douyin refuses it the card stays hidden with a plain note.
func TestFeaturedDislike1035(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, desc, id string
		game, preview  bool
		err            error
		toast          string
	}{
		{name: "big card", desc: "精选视频0", id: "0", toast: "已标记不感兴趣"},
		{name: "card", desc: "精选视频3", id: "3", toast: "已标记不感兴趣"},
		{name: "previewing card", desc: "精选视频3", id: "3", preview: true, toast: "已标记不感兴趣"},
		{name: "game card", desc: "游戏视频2", id: "g2", game: true, toast: "已标记不感兴趣"},
		{name: "refused", desc: "游戏视频0", id: "g0", game: true, err: errors.New("dislike not supported"), toast: "已从精选隐藏，抖音未记录这次不感兴趣"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sent := dislikePicksApp(9, tc.err)
			if tc.game {
				gameTab(a, 9)
			}
			p := a.picks
			tt := newTesterSized(a, 1100, 1400)
			tt.Frame()
			r, ok := tt.Find(tc.desc)
			if !ok {
				t.Fatalf("no card %s: %q", tc.desc, tt.Texts())
			}
			if tt.HasText("不感兴趣") {
				t.Fatal("不感兴趣 shows with no card under the pointer")
			}
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Frame()
			i := len(p.list)
			for j, s := range p.list {
				if s.v.ID == tc.id {
					i = j
				}
			}
			gone := p.list[i]
			if tc.preview {
				tt.Advance(pickHoverDelay + 50*time.Millisecond)
				tt.Frame()
				ready(t, gone)
				a.sync()
				tt.Frame()
				if !a.previews(p, i) || !tt.HasText("预览打开声音") {
					t.Fatalf("resting on %s: card %d previews", tc.desc, a.pickPrev.idx)
				}
			}
			shot(t, tt, "picks-dislike-"+tc.id+".png")
			if err := tt.Click("不感兴趣"); err != nil {
				t.Fatalf("不感兴趣: %v; texts %q", err, tt.Texts())
			}
			tt.Frame()
			if got := <-sent; got != tc.id {
				t.Fatalf("marked %q, want %s", got, tc.id)
			}
			if len(p.list) != 8 || tt.HasText(tc.desc) || p.plays() || gone.vp != nil {
				t.Fatalf("after 不感兴趣: %d cards, plays %v, its player kept %v, texts %q", len(p.list), p.plays(), gone.vp != nil, tt.Texts())
			}
			for a.toast == "" {
				select {
				case fn := <-a.posted:
					fn()
				case <-time.After(5 * time.Second):
					t.Fatal("no toast")
				}
			}
			if a.toast != tc.toast {
				t.Fatalf("toast %q, want %q", a.toast, tc.toast)
			}
			tt.Frame()
		})
	}
}

// #1035: on 精选, a right click opens the card's preview with 不感兴趣 in its
// footer, the big card's as another's; it tells Douyin, closes the preview
// and takes the card away.
func TestFeaturedPreviewDislike1035(t *testing.T) {
	t.Parallel()
	for _, desc := range []string{"精选视频0", "精选视频4"} {
		t.Run(desc, func(t *testing.T) {
			a, sent := dislikePicksApp(9, nil)
			tt := newTesterSized(a, 1100, 1400)
			tt.Frame()
			rightClickCard(t, tt, desc)
			shot(t, tt, "picks-preview-dislike.png")
			if !a.dyPreview.open || a.dyPreview.page != a.picks || a.dyPreview.slot.v.Desc != desc {
				t.Fatalf("right click on %s: preview open %v", desc, a.dyPreview.open)
			}
			if err := tt.Click("不感兴趣"); err != nil {
				t.Fatalf("不感兴趣: %v; texts %q", err, tt.Texts())
			}
			tt.Frame()
			if got, want := <-sent, desc[len("精选视频"):]; got != want {
				t.Fatalf("marked %q, want %s", got, want)
			}
			if a.dyPreview.open || len(a.picks.list) != 8 || tt.HasText(desc) || a.picks.plays() {
				t.Fatalf("after 不感兴趣: preview open %v, %d cards, plays %v, texts %q", a.dyPreview.open, len(a.picks.list), a.picks.plays(), tt.Texts())
			}
		})
	}
}
