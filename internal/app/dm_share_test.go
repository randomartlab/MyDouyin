package app

import (
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
)

func TestDMShareStream(t *testing.T) {
	var details atomic.Int32
	c, _ := albumServer(t, func(id string) string {
		details.Add(1)
		return `{"status_code":0,"aweme_detail":{"aweme_id":"` + id + `","aweme_type":68,"images":[{"width":900,"height":1200,"url_list":["https://x.test/fresh.jpeg"]}]}}`
	})
	a, _, _ := newAlbumAppWith(t, func(a *app) { a.c = c }, albumVideo("A", 2, ""))
	d := &dms{chats: []dy.Chat{{Msgs: []dy.Message{
		{Share: dy.Share{ID: "B"}}, {Text: "hello"}, {Share: dy.Share{ID: "C"}},
		{Share: dy.Share{ID: "B"}}, {Share: dy.Share{ID: "D"}},
	}}, {Msgs: []dy.Message{{Share: dy.Share{ID: "other"}}}}},
		works: map[string]dy.Video{"B": albumVideo("B", 2, ""), "C": albumVideo("C", 2, "")}}
	a.dms = d
	a.playShare(d, d.chats[0].Msgs[2].Share)
	check := func(id string) {
		t.Helper()
		if got := a.shownVideo().v.ID; got != id {
			t.Fatalf("playing %q, want %q", got, id)
		}
	}
	check("C")
	a.step(-1)
	check("B")
	a.stepVideo(a.cur(), 1, time.Now())
	check("C")
	if details.Load() != 0 {
		t.Fatal("requested details before reaching the uncached share")
	}
	a.stepVideo(a.cur(), 1, time.Now())
	check("D")
	drain(t, a, func() bool { return a.shownVideo().v.IsAlbum() })
	a.stepVideo(a.cur(), 1, time.Now())
	check("D")
	if details.Load() != 1 {
		t.Fatalf("detail requests = %d", details.Load())
	}
}

func TestDMShareReturn(t *testing.T) {
	for _, action := range []string{"back", "escape"} {
		t.Run(action, func(t *testing.T) {
			a, _, _ := newAlbumApp(t, albumVideo("A", 2, ""))
			origin := a.cur()
			a.paused = true
			d := &dms{chats: []dy.Chat{{ID: "chat"}}, works: map[string]dy.Video{}}
			a.dms = d
			for _, id := range []string{"B", "C", "D"} {
				share := dy.Share{ID: id}
				d.chats[0].Msgs = append(d.chats[0].Msgs, dy.Message{Share: share})
				d.works[id] = albumVideo(id, 2, "")
				a.playShare(d, share)
				if len(a.pages) != 2 || a.shownVideo().v.ID != id || a.dms != d {
					t.Fatalf("clicked %s, playing %s, stack depth %d", id, a.shownVideo().v.ID, len(a.pages))
				}
			}
			if action == "escape" {
				a.escape()
			} else {
				a.back()
			}
			if a.cur() != origin || a.dms != nil || !a.paused || a.shownVideo().v.ID != "A" {
				t.Fatal("one return should restore paused A without the inbox")
			}
		})
	}
}
