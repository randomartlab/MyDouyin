package app

import (
	"context"
	"image"
	"image/draw"
	"testing"
	"time"

	"douyin/internal/bili"

	"github.com/egoist/mygo/ui"
)

// The author line under a card of 排行榜, 观看历史 or 稍后再看 opens the
// uploader's space by click, Enter or Space once Tab reaches it, turns the
// theme color under the pointer, and never also opens the video; an author
// with no MID stays plain text (#1056).
func TestBiliWideCardAuthorOpensSpace(t *testing.T) {
	t.Parallel()
	up := bili.Author{MID: 77, Name: "宽卡UP主"}
	anon := bili.Author{Name: "无号作者"}
	video := func(aid int64, title string, owner bili.Author) bili.Video {
		return bili.Video{AID: aid, BVID: "BV1wc00000" + string(rune('0'+aid)) + "0", CID: aid * 10, Title: title, Duration: 5 * time.Minute, Owner: owner}
	}
	withUP, withoutMID := video(1, "有主页的视频", up), video(2, "无主页的视频", anon)
	for _, view := range []struct {
		name   string
		open   func(a *app)
		loaded func(a *app) bool
	}{
		{"排行榜", func(a *app) { a.biliSelectRoot(biliRootRank) }, func(a *app) bool { return a.bili.rankList(0).loaded }},
		{"观看历史", func(a *app) { a.biliOpenMineTab(biliMineTabHistory) }, func(a *app) bool { return a.bili.mine != nil && a.bili.mine.history.loaded }},
		{"稍后再看", func(a *app) { a.biliOpenMineTab(biliMineTabWatchLater) }, func(a *app) bool { return a.bili.mine != nil && a.bili.mine.watchLaterLoaded }},
	} {
		t.Run(view.name, func(t *testing.T) {
			t.Parallel()
			list := []bili.Video{withUP, withoutMID}
			svc := &stubBiliService{
				loggedIn:  true,
				account:   bili.Account{MID: 1, Name: "我"},
				rankingFn: func(context.Context, int) ([]bili.Video, error) { return list, nil },
				historyFn: func(context.Context, bili.HistoryCursor) (bili.HistoryPage, error) {
					return bili.HistoryPage{Items: []bili.HistoryItem{
						{Video: withUP, Business: "archive", Progress: time.Minute},
						{Video: withoutMID, Business: "archive", Progress: -1},
					}}, nil
				},
				watchLaterFn: func(context.Context) ([]bili.Video, error) { return list, nil },
			}
			a, tt, _ := newBiliTestApp(t, svc)
			a.switchMode(modeBili)
			tt.SetSize(1620, 900)
			tt.Frame()
			waitUntil(t, a, tt, "signed in", func() bool { return a.bili.authChecked })
			view.open(a)
			tt.Frame()
			waitUntil(t, a, tt, view.name+" loaded", func() bool { return view.loaded(a) })
			tt.Frame()
			tt.Frame()

			nothingOpened := func(after string) {
				t.Helper()
				if top := a.bili.top(); top != nil && top.kind == biliPageSpace {
					t.Fatalf("%s opened a space: %+v", after, top.space)
				}
				if a.bili.player != nil {
					t.Fatalf("%s opened the video %s", after, a.bili.player.video.BVID)
				}
			}
			spaceOnly := func(after string) {
				t.Helper()
				tt.Frame()
				top := a.bili.top()
				if top == nil || top.kind != biliPageSpace || top.space.mid != up.MID {
					t.Fatalf("%s: top page %+v, want the space of %d", after, top, up.MID)
				}
				if a.bili.player != nil {
					t.Fatalf("%s also opened the video %s", after, a.bili.player.video.BVID)
				}
				a.biliPop()
				tt.Frame()
				tt.Frame()
			}

			const label = "查看 宽卡UP主 的主页"
			if info, ok := tt.Access(label); !ok || info.Role != ui.RoleButton {
				t.Fatalf("author line is not a button: %+v %v", info, ok)
			}
			if _, ok := tt.Access("查看 无号作者 的主页"); ok {
				t.Fatal("an author with no MID got a button")
			}
			if !tt.HasText("无号作者") {
				t.Fatalf("plain author name missing: %q", tt.Texts())
			}
			if err := tt.Click("无号作者"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			nothingOpened("clicking an author with no MID")

			// Hover turns the name the theme color and shows a pointer.
			tt.SetScale(1)
			tt.Frame()
			r, ok := tt.Find("宽卡UP主")
			if !ok {
				t.Fatalf("author name missing: %q", tt.Texts())
			}
			// The ink is compared with itself, not with pal.accent: tests
			// running alongside switch the shared palette.
			box := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H))
			tt.Move(2, 2)
			tt.Frame()
			rest := image.NewRGBA(box)
			draw.Draw(rest, box, tt.Image(), box.Min, draw.Src)
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Frame()
			hover, recolored := tt.Image(), 0
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					if rest.RGBAAt(x, y) != hover.RGBAAt(x, y) {
						recolored++
					}
				}
			}
			if recolored < 10 {
				t.Fatalf("hovering the name recolored %d of its pixels", recolored)
			}
			if tt.Cursor() != ui.CursorPointer {
				t.Fatalf("cursor over the author is %v", tt.Cursor())
			}
			tt.Move(2, 2)

			if err := tt.Click("宽卡UP主"); err != nil {
				t.Fatal(err)
			}
			spaceOnly("clicking the author")

			for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace} {
				for i := 0; i < 80 && !tt.Focused(label); i++ {
					tt.Key(0, ui.KeyTab)
				}
				if !tt.Focused(label) {
					t.Fatal("Tab never reaches the author line")
				}
				nothingOpened("Tab onto the author")
				tt.Key(0, key)
				spaceOnly("pressing the key on the focused author")
			}

			// The title still opens the video.
			if err := tt.Click(withUP.Title); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, a, tt, "video opens from its title", func() bool {
				return a.bili.player != nil && a.bili.player.video.BVID == withUP.BVID
			})
			if top := a.bili.top(); top != nil && top.kind == biliPageSpace {
				t.Fatal("the title opened a space")
			}
		})
	}
}
