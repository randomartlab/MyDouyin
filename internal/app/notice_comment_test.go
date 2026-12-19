package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

type noticeReplyWeb struct{ dy.Web }

func (noticeReplyWeb) Cookies() ([]dy.Cookie, error) { return nil, nil }
func (noticeReplyWeb) Eval(_ context.Context, js string) ([]byte, error) {
	if !strings.Contains(js, "/comment/list/reply/") || !strings.Contains(js, "comment_id=99") {
		return nil, fmt.Errorf("unexpected reply query")
	}
	for cursor := 0; cursor < 80; cursor += 20 {
		if strings.Contains(js, fmt.Sprintf("cursor=%d", cursor)) {
			if strings.Contains(js, "insert_ids=7200000000000000001") != (cursor == 0) {
				return nil, fmt.Errorf("unexpected reply insert_ids")
			}
			return json.Marshal(map[string]any{"http": 200, "text": fmt.Sprintf(`{"comments":[{"cid":"r%d"}],"cursor":%d,"has_more":1}`, cursor, cursor+20)})
		}
	}
	if !strings.Contains(js, "cursor=80") {
		return nil, fmt.Errorf("unexpected reply cursor")
	}
	return json.Marshal(map[string]any{"http": 200, "text": `{"status_code":0,"comments":[{"cid":"1"},{"cid":"2"},{"cid":"3"},{"cid":"4"},{"cid":"5"},{"cid":"7200000000000000001","text":"回复内容","user":{"nickname":"目标回复","sec_uid":"a"}}]}`})
}

func TestNoticeCommentJump(t *testing.T) {
	for _, tc := range []struct{ name, notice, id, root, label string }{
		{"comment", `"type":31,"comment":{"comment":{"cid":99,"reply_id":"0"}}`, "99", "99", "目标楼主"},
		{"reply", `"type":31,"comment":{"comment_type":2,"comment":{"cid":7200000000000000001,"reply_id":"99"},"level1_comment":{"cid":99}}`, "7200000000000000001", "99", "目标回复"},
		{"liked", `"type":41,"digg":{"digg_type":3,"comment":{"cid":"99"}}`, "99", "99", "目标楼主"},
		{"missing", `"type":31,"comment":{"comment":{"cid":"77"}}`, "77", "77", ""},
		// #867: the shape Douyin sends, the thread only in parent_id.
		{"reply-parent", `"type":31,"comment":{"comment_type":11,"comment":{"cid":"7200000000000000001","aweme_id":"88","reply_comment":null},"reply_comment":{"text":"我的评论"},"level1_comment":{"status":1},"parent_id":"99"}`, "7200000000000000001", "99", "目标回复"},
		{"comment-parent", `"type":31,"comment":{"comment_type":11,"comment":{"cid":"99","aweme_id":"88"},"level1_comment":{"status":1},"parent_id":"88"}`, "99", "99", "目标楼主"},
		// #1031: a like of a second- or third-level reply opens its thread.
		{"liked-reply", `"type":41,"digg":{"digg_type":3,"comment":{"cid":"7200000000000000001","aweme_id":"88","reply_id":"99","reply_to_reply_id":"0"}}`, "7200000000000000001", "99", "目标回复"},
		{"liked-nested", `"type":41,"digg":{"digg_type":3,"comment":{"cid":"7200000000000000001","aweme_id":"88","reply_id":"99","reply_to_reply_id":"7200000000000000000"}}`, "7200000000000000001", "99", "目标回复"},
		{"liked-parent", `"type":41,"digg":{"digg_type":3,"comment":{"cid":"7200000000000000001","aweme_id":"88","reply_id":"0","reply_to_reply_id":"0"},"parent_id":"99"}`, "7200000000000000001", "99", "目标回复"},
		{"liked-level1", `"type":41,"digg":{"digg_type":3,"comment":{"cid":"7200000000000000001","aweme_id":"88","reply_id":"0","reply_to_reply_id":"7200000000000000000"},"level1_comment":{"cid":"99"}}`, "7200000000000000001", "99", "目标回复"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/aweme/v1/web/notice/":
					fmt.Fprintf(w, `{"notice_list_v2":[{"aweme_id":88,%s},{"type":41,"aweme_id":"89","digg":{"digg_type":1}}]}`, tc.notice)
				case "/aweme/v1/web/aweme/detail/":
					fmt.Fprint(w, `{"status_code":0,"aweme_detail":{"aweme_id":"88","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?id=88"]}}}}`)
				case "/aweme/v1/web/comment/list/":
					q := r.URL.Query()
					cursor, _ := strconv.Atoi(q.Get("cursor"))
					if q.Get("aweme_id") != "88" || q.Get("insert_ids") != onOff(cursor == 0, tc.root, "") {
						t.Errorf("comment query: aweme_id=%s insert_ids=%s", q.Get("aweme_id"), q.Get("insert_ids"))
					}
					if tc.name == "comment" && cursor < 80 {
						fmt.Fprintf(w, `{"comments":[{"cid":"p%d"}],"cursor":%d,"has_more":1}`, cursor, cursor+20)
						return
					}
					fmt.Fprint(w, `{"status_code":0,"comments":[`)
					for i := range 18 {
						fmt.Fprintf(w, `{"cid":"c%d","text":"同样内容","reply_comment_total":3},`, i)
					}
					fmt.Fprint(w, `{"cid":"99","text":"同样内容","reply_comment_total":1000,"user":{"nickname":"目标楼主","sec_uid":"b"}}]}`)
				default:
					fmt.Fprint(w, `{"status_code":0}`)
				}
			})
			client.SetWeb(noticeReplyWeb{})
			client.KeepReplyPage()
			a := withRoots(&app{c: client, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
			s := a.cur().list[0]
			s.v.ID = "88"
			old := a.videoSheet(s)
			loaded := make(chan struct{})
			if tc.name == "reply" {
				old.next = func() ([]dy.Comment, error) {
					<-loaded
					return []dy.Comment{{ID: "late"}}, nil
				}
				a.moreComments(old)
			} else {
				old.items = []dy.Comment{{ID: "cached"}}
				old.done = true
			}
			items, err := client.NoticesRead()()
			if err != nil {
				t.Fatal(err)
			}
			a.notes = &notes{done: true, items: items}
			tt := newTester(a)
			if !tt.HasText("查看视频") {
				t.Fatal("missing video button for like")
			}
			if err := tt.Click("查看评论"); err != nil {
				t.Fatal(err)
			}
			a.quitting = true // suppress media preparation during a.open
			drain(t, a, func() bool { return a.sheet != nil && !a.sheet.fetching || a.toast != "" })
			close(loaded)
			drain(t, a, func() bool { return !old.fetching })
			a.quitting = false
			sh := a.sheet
			if sh == nil || a.notes != nil || a.cur().list[0].v.ID != "88" || sh.tab != sheetTabComments || sh.msg != "" {
				t.Fatalf("notice did not open comments: %v, %q", sh, a.toast)
			}
			tt.Frame()
			drain(t, a, func() bool {
				tt.Frame()
				return sh.focus == nil || !sh.focus.until.IsZero()
			})
			tt.Advance(300 * time.Millisecond)
			if tc.label == "" {
				if sh.focus != nil || !tt.HasText("未找到这条评论") {
					t.Fatalf("missing target: %v", tt.Texts())
				}
				return
			}
			if tt.HasText("未找到这条评论") {
				t.Fatal("未找到这条评论")
			}
			rect, ok := tt.Find(tc.label)
			if !ok || rect.Y < 0 || rect.Y+rect.H > 760 {
				t.Fatalf("target not visible: %v, %v", rect, tt.Texts())
			}
			tt.Advance(1600 * time.Millisecond)
			if sh.commentHighlight(tc.id) == (ui.Color{}) || sh.commentHighlight("c1") != (ui.Color{}) {
				t.Fatal("only the target should be highlighted at 1.9 s")
			}
			x, y := int(rect.X)-5, int(rect.Y+rect.H/2) // gap beside the author's name
			highlight := tt.Image().RGBAAt(x, y)
			tt.Advance(200 * time.Millisecond)
			if tt.Image().RGBAAt(x, y) == highlight || sh.commentHighlight(tc.id) != (ui.Color{}) {
				t.Fatal("highlight still on at 2.1 s")
			}
		})
	}
}
