package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// newLiveFeed995 is 推荐 with a live room first and two videos after it,
// shown, its clock the tester's.
func newLiveFeed995(t *testing.T, autoNext bool, setup func(*app, *page)) (*app, *ui.Tester, *page) {
	t.Helper()
	p := stub("推荐", 3)
	p.list[0].v = testLiveVideo("room-1", "主播")
	a := withRoots(&app{pages: []*page{p}, autoNext: autoNext, posted: make(chan func(), 64)})
	if setup != nil {
		setup(a, p)
	}
	tt := newTester(a)
	a.now = tt.Now
	a.lastNav = tt.Now() // the move to the room, on the tester's clock
	tt.Frame()
	return a, tt, p
}

// With 连播 on, a live room met in 推荐 counts down 10 seconds, saying so,
// and the feed goes on to the next video when the wait is up, with no input
// (#995). 5 seconds left too little time to choose to stay (#1020).
func TestLiveRoomAutoNextSkips995(t *testing.T) {
	t.Parallel()
	for _, mode := range []appMode{modeDouyin, modeTikTok} {
		t.Run(mode.String(), func(t *testing.T) {
			a, tt, p := newLiveFeed995(t, true, func(a *app, _ *page) { a.mode = mode })
			if !tt.HasText("10 秒后跳过直播间…") {
				t.Fatalf("no 10 s countdown over the live room: %q", tt.Texts())
			}
			run(a, tt, 5*time.Second+100*time.Millisecond)
			if p.idx != 0 || !tt.HasText("5 秒后跳过直播间…") {
				t.Fatalf("5.1 s in: at %d, texts %q, want the room still counting down", p.idx, tt.Texts())
			}
			run(a, tt, 4*time.Second)
			if p.idx != 0 || !tt.HasText("1 秒后跳过直播间…") {
				t.Fatalf("9.1 s in: at %d, texts %q, want the room counting its last second", p.idx, tt.Texts())
			}
			run(a, tt, time.Second)
			if p.idx != 1 {
				t.Fatalf("after the wait: at %d, want the video after the room", p.idx)
			}
		})
	}
}

// Taking to the room, by pausing it, entering it, opening its gifts or
// going to another page and back, keeps it: 连播 does not skip it.
func TestLiveRoomEngagedNoAutoNext995(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		engage func(t *testing.T, a *app, tt *ui.Tester)
	}{
		{"pause and play again", func(t *testing.T, a *app, tt *ui.Tester) {
			tt.ClickAt(400, 300)
			run(a, tt, 100*time.Millisecond)
			if !a.paused {
				t.Fatal("a click on the picture did not pause the room")
			}
			tt.ClickAt(400, 300)
			run(a, tt, 100*time.Millisecond)
		}},
		{"enter", func(t *testing.T, a *app, tt *ui.Tester) {
			if err := tt.Click("进入直播间"); err != nil {
				t.Fatal(err)
			}
		}},
		{"gifts", func(t *testing.T, a *app, tt *ui.Tester) {
			a.openLiveGifts(&liveRoomView{})
		}},
		{"another page and back", func(t *testing.T, a *app, tt *ui.Tester) {
			a.open(stub("作者", 1))
			run(a, tt, time.Second)
			a.back()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, p := newLiveFeed995(t, true, nil)
			run(a, tt, 2*time.Second)
			tc.engage(t, a, tt)
			run(a, tt, 2*liveSkipWait)
			if p.idx != 0 || tt.HasText("1 秒后跳过直播间…") || tt.HasText("进入直播间") {
				t.Fatalf("engaged room: at %d, texts %q, want it kept without a countdown", p.idx, tt.Texts())
			}
		})
	}
}

// A 直播 tab is for watching rooms, and with 连播 off nothing goes on by
// itself: neither counts down nor skips the room.
func TestLiveRoomNoAutoNextSkip995(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		autoNext bool
		setup    func(*app, *page)
	}{
		{"live tab", true, func(_ *app, p *page) { p.liveOnly = true }},
		{"autoNext off", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, p := newLiveFeed995(t, tc.autoNext, tc.setup)
			run(a, tt, 2*liveSkipWait)
			if p.idx != 0 || tt.HasText("进入直播间") {
				t.Fatalf("at %d, texts %q, want the room kept without a countdown", p.idx, tt.Texts())
			}
		})
	}
}
