package bili

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDynamicDrawOpusBody(t *testing.T) {
	const id = "1281589037558136837"
	const title = "流形理论 | 特惠礼包"
	const lines = "\n全新S级角色「妮夏」即将登场！我们为鉴定师带来了「流形理论」特惠礼包一览。\n*更多礼包详情，鉴定师可于版本更新后前往游戏内查看。"
	const text = "#绯愿的终幕曲# #异环妮夏# #异环#" + lines
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/web-interface/nav":
			w.Write([]byte(`{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/polymer/web-dynamic/v1/feed/all", "/x/polymer/web-dynamic/v1/feed/space":
			if strings.HasSuffix(r.URL.Path, "/space") && r.FormValue("w_rid") == "" {
				w.Write([]byte(`{"code":-352}`))
				return
			}
			major := `{"type":"MAJOR_TYPE_DRAW","draw":{"id":"418738527","items":[{"src":"//i0.hdslb.com/long.jpg"}]},"opus":null}`
			if strings.Contains(r.FormValue("features"), "itemOpusStyle") && r.FormValue("offset") == "" {
				major = fmt.Sprintf(`{"type":"MAJOR_TYPE_OPUS","opus":{
					"title":%q,"summary":{"text":%q},
					"pics":[{"url":"//i0.hdslb.com/long.jpg","width":750,"height":6210}]}}`, title, text+"\n")
			}
			fmt.Fprintf(w, `{"code":0,"data":{"items":[{"id_str":%q,"type":"DYNAMIC_TYPE_DRAW",
				"basic":{"comment_id_str":"418738527","comment_type":11},
				"modules":{"module_author":{"name":"异环"},"module_dynamic":{"desc":null,"major":%s}}}]}}`, id, major)
		case "/x/polymer/web-dynamic/v1/opus/detail":
			if r.FormValue("id") != id {
				t.Error("wrong opus id")
			}
			fmt.Fprintf(w, `{"code":0,"data":{"item":{"modules":[{"module_title":{"text":%q}},{"module_content":{"paragraphs":[
				{"text":{"nodes":[{"rich":{"text":"#绯愿的终幕曲#"}},{"word":{"words":" "}},
					{"rich":{"text":"#异环妮夏#"}},{"word":{"words":" "}},{"rich":{"text":"#异环#"}},{"word":{"words":%q}}]}},
				{"pic":{"pics":[{"url":"//i0.hdslb.com/long.jpg","width":750,"height":6210}]}}
			]}}]}}}`, title, lines)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "s", BiliJCT: "j", DedeUserID: "77"})
	for _, q := range []DynamicQuery{
		{All: true, IncludeText: true},
		{All: true, IncludeText: true, Space: true, MID: 3546636978489848},
		{All: true, IncludeText: true, Offset: "legacy"},
	} {
		page, err := c.DynamicVideos(t.Context(), q)
		if err != nil || len(page.Items) != 1 {
			t.Errorf("feed %+v: %v", q, err)
			continue
		}
		post := page.Items[0].Dynamic
		if q.Offset == "" && (post.Title != title || post.Text != text) {
			t.Errorf("preview: %q %q", page.Items[0].Title, post.Text)
		}
		body, err := c.PostBody(t.Context(), post.BodyRef)
		if err != nil || post.CommentOID != 418738527 || body.Title != title || len(body.Blocks) != 2 ||
			body.Blocks[1].Kind != "image" || body.Blocks[1].Ratio != float32(750)/6210 ||
			len(body.Images) != 1 || body.Images[0] != "https://i0.hdslb.com/long.jpg" {
			t.Errorf("draw %+v: %+v %v", q, body, err)
			continue
		}
		var got string
		for _, run := range body.Blocks[0].Runs {
			got += run.Text
		}
		if got != text {
			t.Errorf("body text = %q", got)
		}
	}
}

func TestDynamicTopAlbum(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/x/frontend/finger/spi" {
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
			return
		}
		w.Write([]byte(`{"code":0,"data":{"item":{"modules":[
			{"module_top":{"display":{"album":{"pics":[
				{"url":"http://i0.hdslb.com/a.jpg","width":3508,"height":5796},
				{"url":"//i0.hdslb.com/b.jpg","width":800,"height":400}]}}}},
			{"module_content":{"paragraphs":[{"text":{"nodes":[{"word":{"words":"分享图片"}}]}}]}}
		]}}}`))
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	body, err := c.PostBody(t.Context(), PostRef{OpusID: "1243471252141637635"})
	want := PostBody{Images: []string{"https://i0.hdslb.com/a.jpg", "https://i0.hdslb.com/b.jpg"}, Blocks: []PostBlock{
		{Kind: "paragraph", Runs: []PostRun{{Text: "分享图片"}}},
		{Kind: "image", Ratio: float32(3508) / 5796}, {Kind: "image", ImageIndex: 1, Ratio: 2},
	}}
	if err != nil || !reflect.DeepEqual(body, want) {
		t.Fatalf("album: %+v %v", body, err)
	}
}

func TestDynamicForwardOpusBody(t *testing.T) {
	const original = "1278163794697125911"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/feed/space":
			w.Write([]byte(`{"code":0,"data":{"items":[{"id_str":"80","type":"DYNAMIC_TYPE_FORWARD","modules":{"module_dynamic":{"desc":{"text":"转发语"}}},"orig":{"id_str":"1278163794697125911","type":"DYNAMIC_TYPE_ARTICLE","modules":{"module_dynamic":{"major":{"article":{"cvid":42,"title":"标题","desc":"摘要"}}}}}}]}}`))
		case "/x/polymer/web-dynamic/v1/opus/detail":
			if r.FormValue("id") != original || !strings.Contains(r.FormValue("features"), "sunflowerStyle") {
				t.Error("wrong opus parameters")
			}
			w.Write([]byte(`{"code":0,"data":{"item":{"modules":[{"module_title":{"text":"标题"}},{"module_content":{"paragraphs":[
				{"heading":{"nodes":[{"word":{"words":"章节"}}]}},
				{"text":{"nodes":[{"word":{"words":"见 "}},{"rich":{"text":"链接","jump_url":"//www.bilibili.com/"}}]}},
				{"pic":{"pics":[{"url":"//i0.hdslb.com/1.jpg","width":600,"height":300},{"url":"http://i0.hdslb.com/2.jpg"}]}},
				{"blockquote":{"children":[{"text":{"nodes":[{"word":{"words":"引文"}}]}}]}},
				{"list":{"children":[{"children":[{"text":{"nodes":[{"word":{"words":"正文结尾"}}]}}]}]}}
			]}}]}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	page, err := c.DynamicVideos(t.Context(), DynamicQuery{All: true, IncludeText: true, Space: true, MID: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("feed: %+v %v", page, err)
	}
	post := page.Items[0].Dynamic
	if post.CommentOID != 80 || post.OrigText != "摘要" || post.BodyRef != (PostRef{OpusID: original, CVID: "42"}) {
		t.Fatalf("forward: %+v", post)
	}
	got, err := c.PostBody(t.Context(), post.BodyRef)
	want := PostBody{Title: "标题", Images: []string{"https://i0.hdslb.com/1.jpg", "https://i0.hdslb.com/2.jpg"}, Blocks: []PostBlock{
		{Kind: "heading", Runs: []PostRun{{Text: "章节"}}},
		{Kind: "paragraph", Runs: []PostRun{{Text: "见 "}, {Text: "链接", URL: "https://www.bilibili.com/"}}},
		{Kind: "image", Ratio: 2}, {Kind: "image", ImageIndex: 1},
		{Kind: "quote", Runs: []PostRun{{Text: "引文"}}},
		{Kind: "paragraph", Runs: []PostRun{{Text: "正文结尾"}}},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("body: %+v %v", got, err)
	}
}

func TestDynamicArticleFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/frontend/finger/spi":
			w.Write([]byte(`{"code":0,"data":{"b_3":"B3","b_4":"B4"}}`))
		case "/x/polymer/web-dynamic/v1/opus/detail":
			w.Write([]byte(`{"code":0,"data":{"item":null,"fallback":{"type":2,"id":"42"}}}`))
		case "/x/article/view":
			switch r.FormValue("id") {
			case "42":
				w.Write([]byte(`{"code":0,"data":{"title":"旧专栏","content":"<h2>章节</h2><blockquote><p>甲&amp;乙</p></blockquote><figure><img data-src='//i0.hdslb.com/a.jpg'></figure><script>hidden</script><p><a href='javascript:bad'>末段</a></p>"}}`))
			case "43":
				w.Write([]byte(`{"code":0,"data":{"content":"缩略内容","opus":{"content":{"paragraphs":[{"format":{"heading_type":1},"text":{"nodes":[{"word":{"words":"完整标题"}},{"link":{"show_text":"出处","link":"https://www.bilibili.com/"}}]}}]}}}}`))
			default:
				w.Write([]byte(`{"code":0,"data":{}}`))
			}
		}
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	got, err := c.PostBody(t.Context(), PostRef{OpusID: "9"})
	if err != nil || got.Title != "旧专栏" || len(got.Blocks) != 4 || got.Blocks[0].Kind != "heading" || got.Blocks[1].Kind != "quote" || got.Blocks[1].Runs[0].Text != "甲&乙" || got.Images[0] != "https://i0.hdslb.com/a.jpg" || got.Blocks[3].Runs[0] != (PostRun{Text: "末段"}) {
		t.Fatalf("HTML body: %+v %v", got, err)
	}
	got, err = c.PostBody(t.Context(), PostRef{CVID: "43"})
	if err != nil || len(got.Blocks) != 1 || got.Blocks[0].Kind != "heading" || got.Blocks[0].Runs[0].Text != "完整标题" || got.Blocks[0].Runs[1].URL != "https://www.bilibili.com/" {
		t.Fatalf("structured column: %+v %v", got, err)
	}
	if _, err := c.PostBody(t.Context(), PostRef{CVID: "44"}); err == nil {
		t.Error("empty article replaced preview")
	}
}

func TestDynamicPostBodyLive(t *testing.T) {
	if os.Getenv("BILI_LIVE_TEST") != "1" {
		t.Skip("set BILI_LIVE_TEST=1 to read public Bilibili posts")
	}
	c := New(Config{Direct: true})
	for _, ref := range []PostRef{{OpusID: "1175595959841718277"}, {OpusID: "783645284789911604", CVID: "23014958"}, {OpusID: "1278163794697125911", CVID: "54233899"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		body, err := c.PostBody(ctx, ref)
		cancel()
		headings, links := 0, 0
		for _, p := range body.Blocks {
			if p.Kind == "heading" {
				headings++
			}
			for _, r := range p.Runs {
				if r.URL != "" {
					links++
				}
			}
		}
		t.Logf("%+v blocks=%d images=%d headings=%d links=%d", ref, len(body.Blocks), len(body.Images), headings, links)
		if err != nil || body.Title == "" || len(body.Images) == 0 || len(body.Blocks) <= len(body.Images) {
			t.Errorf("incomplete body: %v", err)
		}
	}
}
