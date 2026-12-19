package app

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"

	"github.com/egoist/mygo/ui"
)

func TestDownloadMixFromFirstEpisode(t *testing.T) {
	dir := t.TempDir()
	useDownloads(t, dir)
	existing := filepath.Join(dir, "抖音-作者-1.mp4")
	if err := os.WriteFile(existing, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	var started atomic.Bool
	client, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("mix_id") == "m" {
			var ids []string
			switch q.Get("cursor") {
			case "0":
				ids = []string{"1", "2"}
			case "2":
				ids = []string{"2", "3", "4"}
			default:
				t.Errorf("unexpected cursor %q", q.Get("cursor"))
				return
			}
			fmt.Fprintf(w, `{"status_code":0,"cursor":%d,"has_more":1,"aweme_list":[`, len(ids))
			for i, id := range ids {
				if i > 0 {
					io.WriteString(w, ",")
				}
				fmt.Fprintf(w, `{"aweme_id":%q,"author":{"nickname":"作者"},"video":{"play_addr":{"url_list":["https://x.test/aweme/v1/play/?id=%s"]}}}`, id, id)
			}
			io.WriteString(w, ` ]}`)
			return
		}
		switch q.Get("id") {
		case "2":
			io.WriteString(w, "episode two")
		case "3":
			started.Store(true)
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("download not cancelled")
			}
		default:
			t.Errorf("unexpected download %s", r.URL.Path)
		}
	})
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, c: client, posted: make(chan func(), 64)})
	a.dl.gap = time.Millisecond
	sh := &sheet{v: dy.Video{Mix: dy.Mix{ID: "m", Name: "某剧", Episode: 30}}, tab: sheetTabMix, done: true}
	sh.feed(sheetTabMix).done = true
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh, sideW(1100)); a.downloadsDialog(c) }, 1100, 760)
	tt.Frame()
	if err := tt.Click("缓存全部"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return started.Load() && tt.HasText("等待中") && tt.HasText("已完成") })
	if err := tt.Click("全部取消"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("已中断") })
	if a.dl.batch != nil || len(a.dl.jobs) != 2 || a.dl.jobs[0].ID != "2" || a.dl.jobs[1].ID != "3" {
		t.Fatalf("jobs after cancellation: %+v", a.dl.jobs)
	}
	for path, want := range map[string]string{existing: "mine", filepath.Join(dir, "抖音-作者-2.mp4"): "episode two"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
}
