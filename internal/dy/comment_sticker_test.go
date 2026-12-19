package dy

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCommentStickerPublishAndCollect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, _ := fakeDouyin(func(r *http.Request) string {
		q := r.URL.Query()
		if q.Get("scenes") != "CUSTOM_STICKER_PAGE" || q.Get("aid") != "1128" || q.Get("custom_cursor") != "5" {
			t.Errorf("wrong favorites request")
		}
		return `{"status_code":0,"custom_sticker_page_list":{"next_cursor":7,"resources":[{"stickers":[{"id":7123456789012345678,"animate_url":{"uri":"tos/a+b","url_list":["https://cdn/ani"]},"width":100,"height":80,"animate_type":"webp","sticker_type":2,"author":{"sec_uid":"author"}}]}]}}`
	})
	items, next, err := c.DMStickers(Favorites, 5)
	if err != nil || next != 7 || len(items) != 1 {
		t.Fatalf("favorites %v %d %v", items, next, err)
	}
	w := &fakeWeb{replies: []string{reply(`{"status_code":0,"comment":{"cid":"2","sticker":{"id_str":"7123456789012345678","static_url":{"uri":"tos/static","url_list":["https://cdn/img?a=1&b=2"]}}}}`), reply(`{"status_code":0}`), reply(`{"status_code":8}`)}}
	c.SetWeb(w)
	cm, err := c.PublishComment(PublishCommentReq{VideoID: "1", ReplyID: "3", Sticker: &items[0]})
	if err != nil || len(cm.Pics) != 1 || !cm.Pics[0].CanCollectSticker() {
		t.Fatalf("published %+v %v", cm, err)
	}
	args := func(js string) []string {
		_, rest, _ := strings.Cut(js, " = ")
		data, _, _ := strings.Cut(rest, ";\n")
		var a []string
		if err := json.Unmarshal([]byte(data), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	q, err := url.ParseQuery(args(w.scripts[0])[0])
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"sticker_id": "7123456789012345678", "sticker_uri": "tos/a+b", "sticker_type": "2", "sticker_width": "100", "sticker_height": "80", "sticker_format": "webp", "sticker_author_sec_uid": "author", "reply_id": "3"} {
		if q.Get(k) != v {
			t.Errorf("%s = %s", k, q.Get(k))
		}
	}
	if q.Has("image_uri_list") || q.Get("text") != "" {
		t.Fatal(q)
	}
	pic := cm.Pics[0]
	if err := c.CollectCommentSticker(pic); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(args(w.scripts[1])[0])
	if err != nil {
		t.Fatal(err)
	}
	q = u.Query()
	if u.Path != "/aweme/v1/web/im/resource/sticker/collect" || q.Get("action") != "1" || q.Get("sticker_ids") != "[7123456789012345678]" || q.Get("sticker_url") != "https://cdn/img?a=1&b=2" || q.Get("sticker_uri") != "tos/static" || q.Get("aid") != "1128" || q.Get("sticker_type") != "2" {
		t.Fatal(u)
	}
	if err := c.CollectCommentSticker(pic); !errors.Is(err, ErrNeedLogin) {
		t.Fatal(err)
	}
	pic.StickerType = 19
	if c.CollectCommentSticker(pic) == nil || len(w.scripts) != 3 {
		t.Fatal("attempted to collect restricted sticker")
	}
}

func TestCommentStickerErrors(t *testing.T) {
	c, _ := fakeDouyin(func(*http.Request) string { return `{"status_code":8}` })
	if _, _, err := c.DMStickers(Favorites, 0); !errors.Is(err, ErrNeedLogin) {
		t.Fatal(err)
	}
	w := &fakeWeb{replies: []string{reply(`{"status_code":8}`)}}
	c.SetWeb(w)
	if _, err := c.PublishComment(PublishCommentReq{VideoID: "1", Text: "hi", Sticker: &DMSticker{}}); err == nil || len(w.scripts) != 0 {
		t.Fatal("sent incomplete attachment")
	}
	if _, err := c.PublishComment(PublishCommentReq{VideoID: "1", Sticker: &DMSticker{IDStr: "3"}}); !errors.Is(err, ErrNeedLogin) {
		t.Fatal(err)
	}
}
