package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// turnApp is a signed-in 抖音 feed of one video whose likes and saves
// Douyin takes, unless fail says otherwise.
func turnApp(t *testing.T, fail *bool) (*app, *slot, *ui.Tester) {
	t.Helper()
	p := stub("推荐", 1)
	p.list[0].v = dy.Video{ID: "42", Author: "博主甲", Likes: 10, Collects: 5}
	ready(t, p.list[0])
	a := withRoots(&app{pages: []*page{p}, mode: modeDouyin, signedIn: true, posted: make(chan func(), 16)})
	send := func() error {
		if *fail {
			return errors.New("网络错误")
		}
		return nil
	}
	a.setLiked = func(string, bool) error { return send() }
	a.setSaved = func(dy.Video, bool) error { return send() }
	tt := newTester(a)
	a.now = tt.Now
	tt.Frame()
	return a, p.list[0], tt
}

// #976: 点赞 / 收藏操作提示 on, as by default, a like and a save say what
// they did, as #967 has them.
func TestTurnToastsShowByDefault976(t *testing.T) {
	fail := false
	a, _, tt := turnApp(t, &fail)
	if a.turnToastsOff {
		t.Fatal("点赞 / 收藏操作提示 should be on by default")
	}
	for _, step := range []struct {
		key  ui.Key
		want string
	}{{ui.KeyZ, "已点赞"}, {ui.KeyZ, "已取消点赞"}, {ui.KeyC, "已收藏"}, {ui.KeyC, "已取消收藏"}} {
		tt.Key(0, step.key)
		waitFor(t, a, tt, func() bool { return tt.HasText(step.want) })
		tt.Advance(5 * time.Second)
	}
}

// #976: with 点赞 / 收藏操作提示 off, a like, a save and their undoing turn
// the icon and its count without a toast; a write Douyin did not take still
// says why.
func TestTurnToastsOff976(t *testing.T) {
	fail := false
	a, s, tt := turnApp(t, &fail)
	a.turnToastsOff = true
	for _, step := range []struct {
		key           ui.Key
		said          string
		liked, saved  bool
		likes, collct int
	}{
		{ui.KeyZ, "已点赞", true, false, 11, 5},
		{ui.KeyZ, "已取消点赞", false, false, 10, 5},
		{ui.KeyC, "已收藏", false, true, 10, 6},
		{ui.KeyC, "已取消收藏", false, false, 10, 5},
	} {
		tt.Key(0, step.key)
		waitFor(t, a, tt, func() bool { return !s.liking && !s.saving })
		tt.Frame()
		if tt.HasText(step.said) || a.toast != "" {
			t.Fatalf("toasts off: %q shown (toast %q)", step.said, a.toast)
		}
		if s.v.Liked != step.liked || s.v.Saved != step.saved || s.v.Likes != step.likes || s.v.Collects != step.collct {
			t.Fatalf("after %q: liked %v saved %v likes %d collects %d", step.said, s.v.Liked, s.v.Saved, s.v.Likes, s.v.Collects)
		}
	}

	fail = true
	for _, step := range []struct {
		key  ui.Key
		want string
	}{{ui.KeyZ, "点赞没成功：网络错误"}, {ui.KeyC, "收藏没成功：网络错误"}} {
		tt.Key(0, step.key)
		waitFor(t, a, tt, func() bool { return tt.HasText(step.want) })
		tt.Advance(5 * time.Second)
	}
	if s.v.Liked || s.v.Saved || s.v.Likes != 10 || s.v.Collects != 5 {
		t.Fatalf("failed writes not put back: liked %v saved %v likes %d collects %d", s.v.Liked, s.v.Saved, s.v.Likes, s.v.Collects)
	}
}

func TestTurnToastsPersist976(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	saved := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	saved.loadSettings(file)
	if saved.turnToastsOff {
		t.Fatal("a new settings.json turned 点赞 / 收藏操作提示 off")
	}
	saved.turnToastsOff = true
	flushTestSettings(t, saved)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.turnToastsOff {
		t.Fatal("点赞 / 收藏操作提示 off not persisted")
	}
	reloaded.turnToastsOff = false
	flushTestSettings(t, reloaded)
	again := &app{}
	again.loadSettings(file)
	if again.turnToastsOff {
		t.Fatal("点赞 / 收藏操作提示 back on not persisted")
	}
}
