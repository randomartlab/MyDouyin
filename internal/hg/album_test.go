package hg

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beilunyang/openhongguo/adapters/filestore"
	"github.com/beilunyang/openhongguo/sdk"
)

// The live answers for 《我在大明有金手指：任意门》 (#924), cut to three
// videos: the drama is a 合集 (content type 1003) of PUGC videos.
const (
	albumID           = "7712707322199428121"
	albumVideoDetail  = `{"code":0,"data":{"video_data":{"content_type":1003,"episode":true,"episode_right_text":"全0集","series_id":7712707322199428121,"series_id_str":"7712707322199428121","series_title":"我在大明有金手指：任意门","series_intro":"我在大明有金手指：任意门","series_status":1,"series_sub_title_list":["更新至0集"],"status":1}},"message":"请求成功"}`
	albumBatchDetail  = `{"code":0,"data":{"7712707322199428121":{"video_data":{"content_type":1003,"episode_right_text":"全0集","series_id_str":"7712707322199428121","series_title":"我在大明有金手指：任意门","series_status":1,"status":1}}},"message":"请求成功"}`
	albumDetailAnswer = `{"code":0,"data":{"album_data":{"album_id":7712707322199428121,"album_id_str":"7712707322199428121","title":"我在大明有金手指：任意门","episode_cnt":3,"series_status":1,"video_detail_list":[` +
		`{"content_type":1001,"duration":65,"series_id":7712775130832718910,"series_id_str":"7712775130832718910","series_title":"我在大明有金手指：任意门 第01集","video_list":[{"vertical":true,"vid_index":1}]},` +
		`{"content_type":1001,"duration":64,"series_id":7712775138327923736,"series_id_str":"7712775138327923736","series_title":"我在大明有金手指：任意门 第02集","video_list":[{"vertical":true,"vid_index":2}]},` +
		`{"content_type":1001,"duration":67,"series_id":7712775147127573529,"series_id_str":"7712775147127573529","series_title":"我在大明有金手指：任意门 第03集","video_list":[{"vertical":true,"vid_index":3}]}]}},"message":"请求成功"}`
	albumSearchAnswer = `{"code":0,"search_tabs":[{"tab_type":11,"has_more":true,"next_offset":6,"data":[` +
		`{"show_type":532,"book_id":"7712707322199428121","video_data":[{"title":"我在大明有金手指：任意门","series_id":"7712707322199428121","content_type":1003,"album_info":{"album_id":7712707322199428121,"album_id_str":"7712707322199428121","title":"我在大明有金手指：任意门","intro":"我在大明有金手指：任意门","episode_cnt":84,"series_status":1}}]},` +
		`{"show_type":369,"book_id":"7648520552428096536","video_data":[{"title":"大明王朝，我为大明续运三百年","series_id":"7648520552428096536","video_detail":{"series_id":7648520552428096536,"series_title":"大明王朝，我为大明续运三百年","episode_cnt":80}}]},` +
		`{"show_type":532,"book_id":"7712775130832718910","video_data":[{"title":"我在大明有金手指：任意门 第01集","series_id":"7712775130832718910","content_type":1001,"video_detail":{"series_id":7712775130832718910,"related_album_id":7712707322199428121}}]}` +
		`]}]}`
)

func newAlbumTestClient(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			http.SetCookie(w, &http.Cookie{Name: "ttreq", Value: "ticket-ok"})
			_, _ = io.WriteString(w, `{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
		case r.URL.Path == searchTabPath:
			_, _ = io.WriteString(w, albumSearchAnswer)
		case r.URL.Path == albumDetailPath:
			_, _ = io.WriteString(w, albumDetailAnswer)
		case strings.Contains(r.URL.Path, "multi_video_detail"):
			_, _ = io.WriteString(w, albumBatchDetail)
		case strings.Contains(r.URL.Path, "video_detail"):
			_, _ = io.WriteString(w, albumVideoDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	c.sdk, err = sdk.NewClient(sdk.Options{
		Transport:      newSDKTransport(true),
		ProfileStore:   filestore.New(filepath.Join(t.TempDir(), defaultProfileFile)),
		APIOrigin:      srv.URL,
		RegisterOrigin: srv.URL,
		DeviceResets:   sdk.Int(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// #924: searching the drama finds the 合集 card at its rank.
func TestSearchFindsAlbum(t *testing.T) {
	c := newAlbumTestClient(t)
	page, err := c.Search(context.Background(), "我在大明有金手指", "", SearchAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 {
		t.Fatal("Search found nothing")
	}
	got := page.Items[0]
	if got.ID != albumID || got.Title != "我在大明有金手指：任意门" || got.EpisodeCount != 84 || got.ContentType != ContentTypeAlbum || got.IsUpcoming() {
		t.Fatalf("first result = %+v, want the 84-episode 合集", got)
	}
	if len(page.Items) < 2 || page.Items[1].ID != "7648520552428096536" {
		t.Fatalf("results = %+v, want the series ranked after the album to follow it", page.Items)
	}
}

// #924: the 合集 is out with its videos as episodes, not 暂未上线 with none.
func TestAlbumDetailAndEpisodes(t *testing.T) {
	c := newAlbumTestClient(t)
	ctx := context.Background()
	s, err := c.GetSeries(ctx, albumID)
	if err != nil {
		t.Fatal(err)
	}
	if s.IsUpcoming() || s.EpisodeCount != 3 || s.StatusText != "全3集" {
		t.Fatalf("GetSeries = %+v, want a released 全3集 drama", s)
	}
	eps, err := c.ListEpisodes(ctx, albumID)
	if err != nil {
		t.Fatal(err)
	}
	want := []Episode{
		{ID: "7712775130832718910", Index: 1, Title: "第01集"},
		{ID: "7712775138327923736", Index: 2, Title: "第02集"},
		{ID: "7712775147127573529", Index: 3, Title: "第03集"},
	}
	if len(eps) != len(want) {
		t.Fatalf("ListEpisodes = %+v, want %d episodes", eps, len(want))
	}
	for i, w := range want {
		if eps[i].ID != w.ID || eps[i].Index != w.Index || eps[i].Title != w.Title || eps[i].ContentType != ContentTypePUGC {
			t.Fatalf("episode %d = %+v, want %+v as a PUGC video", i, eps[i], w)
		}
	}
	batch, err := c.GetSeriesBatch(ctx, []string{albumID})
	if err != nil || len(batch) != 1 || batch[0].IsUpcoming() || batch[0].EpisodeCount != 3 {
		t.Fatalf("GetSeriesBatch = (%+v, %v), want the released album", batch, err)
	}
}
