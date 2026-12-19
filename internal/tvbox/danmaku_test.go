package tvbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestDanmakuSearchAndLoad(t *testing.T) {
	const title = "冬天 & Summer+"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || q.Get("lang") != "zh" {
			t.Errorf("request %v", r.URL)
		}
		switch r.URL.Path {
		case "/proxy/api/v2/search/episodes":
			if q.Get("anime") != title {
				t.Error(q)
			}
			fmt.Fprint(w, `{"success":true,"animes":[{"animeTitle":"剧名","episodes":[{"episodeId":9007199254740993,"episodeTitle":"第一集"},{"episodeId":"second-ep","episodeTitle":"第二集"}]},{"animeTitle":"电影","episodes":[{"episodeId":"99","episodeTitle":"正片"}]}]}`)
		case "/proxy/api/v2/comment/9007199254740993":
			if q.Get("withRelated") != "true" || q.Has("anime") {
				t.Error(q)
			}
			fmt.Fprint(w, `{"success":true,"comments":[{"p":"3.25,5,16711680,user","m":"红"},{"p":"1.5,1,255,user","m":" 蓝 "},{"p":"NaN,1,1","m":"bad"},{"p":"-1,1,1","m":"bad"},{"p":"1,1,1","m":" "}]}`)
		case "/feed.xml":
			fmt.Fprint(w, `<?xml version="1.0"?><i><d p="3.25,5,25,16711680,0,0,0">红</d><d p="1.5,1,18,255,0,0,0">蓝</d></i>`)
		case "/raw":
			fmt.Fprint(w, `[{"p":"0,4,42,who","m":"底部"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := New(Config{})
	ctx := context.Background()
	for _, path := range []string{"/proxy", "/proxy/api/v2/", "/proxy/api/v2/search/episodes"} {
		source := server.URL + path + "?lang=zh"
		got, err := c.SearchDanmaku(ctx, source, title)
		if err != nil || !slices.Equal(got, []DanmakuEpisode{{"9007199254740993", "剧名", "第一集"}, {"second-ep", "剧名", "第二集"}, {"99", "电影", "正片"}}) {
			t.Fatalf("%v %v", got, err)
		}
		want := []Danmaku{{1500 * time.Millisecond, "蓝", 1, 255}, {3250 * time.Millisecond, "红", 5, 16711680}}
		for _, tc := range []struct{ url, id string }{{source, got[0].ID}, {server.URL + "/feed.xml?lang=zh", ""}} {
			list, err := c.LoadDanmaku(ctx, tc.url, tc.id)
			if err != nil || !slices.Equal(list, want) {
				t.Fatalf("%v %v", list, err)
			}
		}
	}
	got, err := c.LoadDanmaku(ctx, server.URL+"/raw?lang=zh", "")
	if err != nil || !slices.Equal(got, []Danmaku{{0, "底部", 4, 42}}) {
		t.Fatal(got, err)
	}
}

func TestDanmakuSourceFailures(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/search/episodes":
			fmt.Fprint(w, `{"success":false,"animes":[]}`)
		case "/invalid":
			fmt.Fprint(w, `{"comments":[{"p":"oops","m":"bad"}]}`)
		case "/empty":
			fmt.Fprint(w, `<i/>`)
		case "/broken":
			fmt.Fprint(w, `<i><d p="1,1,25,0">incomplete`)
		default:
			http.Error(w, "error", 503)
		}
	}))
	defer s.Close()
	c := New(Config{})
	ctx := context.Background()
	for _, raw := range []string{s.URL + "/invalid", s.URL + "/broken", s.URL + "/empty", s.URL + "/down", "file:///tmp/file.xml", "://"} {
		if _, err := c.LoadDanmaku(ctx, raw, ""); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := c.SearchDanmaku(ctx, s.URL, "剧"); err == nil {
		t.Error("accepted failed search")
	}
	if _, err := c.LoadDanmaku(ctx, s.URL, "../other"); err == nil {
		t.Error("accepted invalid episode")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.LoadDanmaku(ctx, s.URL, "1"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
