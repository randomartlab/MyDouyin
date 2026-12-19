package app

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
)

type emptyReplayTransport struct{}

func (emptyReplayTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{}`
	if r.URL.Path == "/webcast/moment/latest_replay/" && r.URL.Query().Get("uid") == "42" {
		body = `{"data":{"replay_id_str":"0"}}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestDyReplayCreatorTabs(t *testing.T) {
	tr := &http.Transport{}
	tr.RegisterProtocol("https", emptyReplayTransport{})
	client, err := dy.NewAt(t.TempDir(), tr)
	if err != nil {
		t.Fatal(err)
	}
	works := &page{title: "@主播", user: &dy.User{ID: "sec", UID: "42", Name: "主播"}, authorID: "sec", grid: true, done: true}
	a := withRoots(&app{pages: []*page{stub("推荐", 1), works}, c: client, posted: make(chan func(), 16)})
	tt := newTesterSized(a, 1200, 960)
	tt.Frame()
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("直播回放")
	waitUntil(t, a, tt, "empty replays", func() bool { return tt.HasText("暂无可播放的直播回放") })
	p := a.cur()
	start := time.Date(2026, 7, 20, 19, 4, 0, 0, time.UTC)
	for i, title := range []string{"晚场", "午场", "昨天"} {
		v := dy.Video{ID: "replay:" + title, Desc: title, Created: start.Add(-time.Duration(i) * 12 * time.Hour), Duration: time.Hour}
		p.list = append(p.list, &slot{v: v})
	}
	tt.Frame()
	tt.Frame()
	if strings.Count(strings.Join(tt.Texts(), " "), "2026-07-20") != 1 || !tt.HasText("2026-07-19") || !tt.HasText("07:04") {
		t.Fatalf("date groups %q", tt.Texts())
	}
	ready(t, p.list[1])
	defer p.list[1].vp.Close()
	click("午场")
	if !p.plays() || a.shownVideo() != p.list[1] {
		t.Fatal("card did not open the selected recording")
	}
	a.back()
	tt.Frame()
	tt.Frame()
	click("作品")
	if a.cur() != works || !tt.HasText("最新") {
		t.Fatal("lost original works page")
	}
}
