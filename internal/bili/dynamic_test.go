package bili

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

func TestMovieArchiveEpisode(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   int64
	}{
		{`"jump_url":"//www.bilibili.com/bangumi/play/ep8709645?theme=movie"`, 8709645},
		{`"ep_id":"8709645"`, 8709645},
		{`"jump_url":"//www.bilibili.com/video/BV1gnCizmEBU"`, 0},
		{`"redirect_url":"/bangumi/play/epinvalid"`, 0},
	} {
		var item rawDynamicItem
		if err := json.Unmarshal([]byte(`{"modules":{"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"bvid":"BV1gnCizmEBU",`+tc.fields+`}}}}}`), &item); err != nil {
			t.Fatal(err)
		}
		if v, ok := item.card(false); !ok || v.EPID != tc.want || v.BVID != "BV1gnCizmEBU" {
			t.Errorf("%s: got %q ep%d, want ep%d", tc.fields, v.BVID, v.EPID, tc.want)
		}
	}
}

// 关注动态 (#280): 综合 holds videos, picture posts and forwards, 视频 the
// videos only, either of one followed UP; the side panel lists the UPs.
func TestDynamicFeedKindsUploaderAndUpList(t *testing.T) {
	t.Parallel()
	var (
		mu      sync.Mutex
		queries []url.Values
	)
	upList := `[{"mid":99,"uname":"影视飓风","face":"//i0.hdslb.com/a.jpg","has_update":true},{"mid":0,"uname":"坏数据"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/all":
			mu.Lock()
			queries = append(queries, r.URL.Query())
			mu.Unlock()
			if r.URL.Query().Get("offset") == "" {
				w.Write([]byte(`{"code":0,"data":{"has_more":true,"offset":"off_1","items":[{"type":"DYNAMIC_TYPE_WORD","modules":{"module_dynamic":{"desc":{"text":"只有文字"}}}}]}}`))
				return
			}
			w.Write([]byte(`{"code":0,"data":{"has_more":true,"offset":"off_2","items":[
				{"id_str":"1","type":"DYNAMIC_TYPE_AV","modules":{"module_author":{"mid":99,"name":"影视飓风","pub_ts":1735000000},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_ARCHIVE","archive":{"aid":"500","bvid":"BV1dyn000001","title":"动态新片","cover":"//i0.hdslb.com/c.jpg","duration_text":"12:34","stat":{"play":"15.2万","danmaku":"1.2万"}}}}}},
				{"id_str":"2","type":"DYNAMIC_TYPE_DRAW","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":null,"major":{"type":"MAJOR_TYPE_OPUS","opus":{"title":"","summary":{"text":"新器材\n开箱"},"pics":[{"url":"http://i0.hdslb.com/p1.jpg"},{"url":"//i0.hdslb.com/p2.jpg"}]}}}}},
				{"id_str":"3","type":"DYNAMIC_TYPE_WORD","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":{"text":"只有文字"},"major":{"type":"MAJOR_TYPE_OPUS","opus":{"summary":{"text":"只有文字"},"pics":[]}}}}},
				{"id_str":"4","type":"DYNAMIC_TYPE_FORWARD","modules":{"module_author":{"mid":7,"name":"转发的人","pub_ts":1735000100},
					"module_dynamic":{"desc":{"text":"推荐"},"major":null}},
					"orig":{"id_str":"9","type":"DYNAMIC_TYPE_AV","modules":{"module_author":{"mid":99,"name":"影视飓风"},
						"module_dynamic":{"major":{"archive":{"aid":"600","bvid":"BV1orig00001","title":"被转发的片","duration_text":"01:00","stat":{"play":"10","danmaku":"0"}}}}}}},
				{"id_str":"6","type":"DYNAMIC_TYPE_DRAW","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":null,"topic":{"id":7,"name":"新器材"},"major":{"type":"MAJOR_TYPE_DRAW","draw":{"id":1,"items":[{"src":"http://i0.hdslb.com/d1.jpg","width":1080}]},"opus":null}}}},
				{"id_str":"7","type":"DYNAMIC_TYPE_PGC","modules":{"module_author":{"name":"凡人修仙传"},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_PGC","pgc":{"epid":785544,"title":"第1话 凡人风起天南","cover":"//i0.hdslb.com/ep.jpg","sub_type":4}}}}},
				{"id_str":"5","type":"DYNAMIC_TYPE_LIVE_RCMD","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"major":{"type":"MAJOR_TYPE_LIVE_RCMD","live_rcmd":{"content":"{}"}}}}}
			]}}`))
		case "/x/polymer/web-dynamic/v1/portal":
			mu.Lock()
			list := upList
			mu.Unlock()
			w.Write([]byte(`{"code":0,"data":{"live_users":null,"up_list":` + list + `}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})
	ctx := context.Background()

	all, err := c.DynamicVideos(ctx, DynamicQuery{All: true, MID: 99, Offset: "off_1"})
	if err != nil || len(all.Items) != 5 || all.NextOffset != "off_2" || !all.HasMore {
		t.Fatalf("综合: %+v, %v", all, err)
	}
	video, pics, fwd, draw := all.Items[0], all.Items[1], all.Items[2], all.Items[3]
	if draw.Link != "https://t.bilibili.com/6" || draw.Cover != "https://i0.hdslb.com/d1.jpg" || draw.Title != "#新器材#" {
		t.Fatalf("draw post, as the feed sends most picture posts: %+v", draw)
	}
	if video.BVID != "BV1dyn000001" || video.Link != "" || video.Stat.View != 152000 {
		t.Fatalf("video post: %+v", video)
	}
	if pics.BVID != "" || pics.Link != "https://t.bilibili.com/2" || pics.Title != "新器材 开箱" || pics.Cover != "https://i0.hdslb.com/p1.jpg" || pics.TName != "图文" {
		t.Fatalf("picture post: %+v", pics)
	}
	if fwd.BVID != "BV1orig00001" || fwd.Owner.MID != 7 || fwd.TName != "转发" || fwd.PubDate.Unix() != 1735000100 {
		t.Fatalf("forward: %+v", fwd)
	}

	videos, err := c.DynamicVideos(ctx, DynamicQuery{})
	if err != nil || len(videos.Items) != 3 || videos.Items[0].BVID != "BV1dyn000001" || videos.Items[1].BVID != "BV1orig00001" {
		t.Fatalf("视频: %+v, %v", videos.Items, err)
	}
	for _, ep := range []Video{all.Items[4], videos.Items[2]} {
		if ep.EPID != 785544 || ep.Title != "第1话 凡人风起天南" || ep.Cover != "https://i0.hdslb.com/ep.jpg" || ep.TName != "国创" {
			t.Fatalf("episode card = %+v", ep)
		}
	}
	mu.Lock()
	q1, q2 := queries[0], queries[1]
	mu.Unlock()
	if q1.Get("type") != "all" || q1.Get("host_mid") != "99" || q1.Get("offset") != "off_1" {
		t.Fatalf("综合 of one UP asked %v", q1)
	}
	if q2.Get("type") != "all" || q2.Has("host_mid") || q2.Has("offset") {
		t.Fatalf("视频 of everyone asked %v", q2)
	}

	for _, list := range []string{upList, `{"has_more":false,"offset":"","items":` + upList + `}`} {
		mu.Lock()
		upList = list
		mu.Unlock()
		ups, err := c.DynamicUps(ctx)
		if err != nil || len(ups) != 1 || ups[0].MID != 99 || ups[0].Name != "影视飓风" || !ups[0].Updated || ups[0].Avatar != "https://i0.hdslb.com/a.jpg" {
			t.Fatalf("up_list %s: %+v, %v", list, ups, err)
		}
	}
}

func TestBiliDynamicFeedIncludeTextAndRichPostMetadata(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/all":
			w.Write([]byte(`{"code":0,"data":{"has_more":false,"offset":"","items":[
				{"id_str":"20","type":"DYNAMIC_TYPE_DRAW","basic":{"comment_type":11,"comment_id_str":"998877665544332211"},"modules":{"module_author":{"mid":99,"name":"影视飓风","face":"//i0.hdslb.com/up.jpg","pub_time":"2小时前"},
					"module_dynamic":{"topic":{"name":"摄影"},"major":{"type":"MAJOR_TYPE_OPUS","opus":{"title":"开箱报告","summary":{"text":"第一行\n第二行"},"pics":[{"url":"http://i0.hdslb.com/p1.jpg"},{"url":"//i0.hdslb.com/p2.jpg"}]}}}}},
				{"id_str":"21","type":"DYNAMIC_TYPE_WORD","modules":{"module_author":{"mid":100,"name":"文字君","pub_ts":1735000200},
					"module_dynamic":{"desc":{"text":"纯文字第一行\n纯文字第二行"},"major":null}}},
				{"id_str":"22","type":"DYNAMIC_TYPE_FORWARD","modules":{"module_author":{"mid":7,"name":"转发者","pub_time":"10分钟前"},
					"module_dynamic":{"desc":{"text":"说得太好了"},"major":null}},
					"orig":{"id_str":"23","type":"DYNAMIC_TYPE_DRAW","modules":{"module_author":{"mid":88,"name":"原作者","face":"//i0.hdslb.com/orig.jpg"},
						"module_dynamic":{"desc":{"text":"原动态正文"},"major":{"type":"MAJOR_TYPE_DRAW","draw":{"items":[{"src":"//i0.hdslb.com/orig1.jpg"}]}}}}}},
				{"id_str":"24","type":"DYNAMIC_TYPE_LIVE_RCMD","modules":{"module_author":{"mid":99,"name":"影视飓风"},
					"module_dynamic":{"desc":{"text":"正在直播"},"major":{"type":"MAJOR_TYPE_LIVE_RCMD","live_rcmd":{"content":"{}"}}}}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})

	page, err := c.DynamicVideos(context.Background(), DynamicQuery{All: true, IncludeText: true})
	if err != nil {
		t.Fatalf("DynamicVideos(IncludeText): %v", err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("want 3 items (draw, word, forward; live skipped), got %d: %+v", len(page.Items), page.Items)
	}

	draw, word, fwd := page.Items[0], page.Items[1], page.Items[2]
	if draw.Dynamic == nil || draw.Dynamic.Kind != "draw" || draw.Dynamic.Title != "开箱报告" || draw.Dynamic.Text != "第一行\n第二行" || draw.Dynamic.Topic != "摄影" {
		t.Fatalf("draw dynamic = %+v", draw.Dynamic)
	}
	if draw.Dynamic.CommentType != 11 || draw.Dynamic.CommentOID != 998877665544332211 {
		t.Fatalf("album comment target = %+v", draw.Dynamic)
	}
	if len(draw.Dynamic.Pictures) != 2 || draw.Dynamic.Pictures[0] != "https://i0.hdslb.com/p1.jpg" || draw.Dynamic.Pictures[1] != "https://i0.hdslb.com/p2.jpg" {
		t.Fatalf("draw pictures = %+v", draw.Dynamic.Pictures)
	}

	if word.Cover != "" || word.TName != "动态" || word.Dynamic == nil || word.Dynamic.Kind != "word" || word.Dynamic.Text != "纯文字第一行\n纯文字第二行" {
		t.Fatalf("word dynamic = %+v (post=%+v)", word, word.Dynamic)
	}

	if fwd.Owner.Name != "转发者" || fwd.TName != "转发" || fwd.Cover != "https://i0.hdslb.com/orig1.jpg" || fwd.Dynamic == nil {
		t.Fatalf("forward item = %+v", fwd)
	}
	if word.Dynamic.CommentType != 17 || word.Dynamic.CommentOID != 21 || fwd.Dynamic.CommentType != 17 || fwd.Dynamic.CommentOID != 22 {
		t.Fatalf("word and forward threads = %+v, %+v", word.Dynamic, fwd.Dynamic)
	}
	if fwd.Dynamic.Kind != "forward" || fwd.Dynamic.ForwardText != "说得太好了" || fwd.Dynamic.OrigAuthor.Name != "原作者" || fwd.Dynamic.OrigText != "原动态正文" || len(fwd.Dynamic.OrigPictures) != 1 {
		t.Fatalf("forward post = %+v", fwd.Dynamic)
	}
}

func TestBiliSpacePostCommentTargets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/space":
			if r.FormValue("host_mid") != "123" {
				t.Error("missing space mid")
			}
			w.Write([]byte(`{"code":0,"data":{"items":[
				{"id_str":"1","type":"DYNAMIC_TYPE_DRAW","modules":{"module_dynamic":{"major":{"draw":{"id":41,"items":[{"src":"//i0.hdslb.com/1.jpg"}]}}}}},
				{"id_str":"2","type":"DYNAMIC_TYPE_ARTICLE","modules":{"module_dynamic":{"major":{"article":{"cvid":"42","title":"专栏"}}}}},
				{"id_str":"3","type":"DYNAMIC_TYPE_WORD","basic":{"comment_type":12,"comment_id_str":"43"},"modules":{"module_dynamic":{"desc":{"text":"正文"}}}}
			]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	pg, err := c.DynamicVideos(t.Context(), DynamicQuery{Space: true, MID: 123, All: true, IncludeText: true})
	if err != nil || len(pg.Items) != 3 {
		t.Fatalf("space = %+v, %v", pg, err)
	}
	for i, kind := range []int{11, 12, 12} {
		if p := pg.Items[i].Dynamic; p == nil || p.CommentType != kind || p.CommentOID != int64(i+41) {
			t.Fatalf("post %d target = %+v", i, p)
		}
	}
}

func TestBiliDynamicCommentRequests(t *testing.T) {
	const oid = 998877665544332211
	calls := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
			return
		case "/x/web-interface/nav":
			w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
			return
		case "/x/v2/reply/wbi/main":
			if r.FormValue("mode") != "2" || r.FormValue("pagination_str") != `{"offset":"next"}` {
				t.Error("wrong sort or pagination")
			}
		case "/x/v2/reply/reply":
			if r.FormValue("root") != "5" || r.FormValue("pn") != "2" {
				t.Error("wrong replies page")
			}
		case "/x/v2/reply/add":
			if r.PostFormValue("root") != "5" || r.PostFormValue("parent") != "6" || r.PostFormValue("message") != "赞" {
				t.Error("wrong reply parent or content")
			}
		case "/x/v2/reply/action":
			if r.PostFormValue("rpid") != "6" || r.PostFormValue("action") != "1" {
				t.Error("wrong like")
			}
		default:
			http.NotFound(w, r)
			return
		}
		if r.FormValue("type") != "11" || r.FormValue("oid") != "998877665544332211" {
			t.Errorf("wrong target for %s", r.URL.Path)
		}
		calls <- r.URL.Path
		w.Write([]byte(`{"code":0,"data":{}}`))
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})
	var read DynamicCommentService = c
	var write DynamicCommentInteractions = c
	if _, err := read.CommentsByType(t.Context(), 11, oid, "next", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := read.RepliesByType(t.Context(), 11, oid, 5, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := write.PostCommentByType(t.Context(), 11, oid, 5, 6, "赞"); err != nil {
		t.Fatal(err)
	}
	if err := write.LikeCommentByType(t.Context(), 11, oid, 6, true); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 {
		t.Fatalf("saw %d comment requests", len(calls))
	}
}
