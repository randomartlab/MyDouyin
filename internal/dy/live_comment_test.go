package dy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
)

// #864: every unconfirmed send tells the user the same thing, and the log says
// which part never answered, without the comment or the reply.
func TestSendLiveCommentLogsWhyItIsUnconfirmed(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	room := Live{RoomID: "7709459422975970086", WebRID: "615189692839"}
	for _, tc := range []struct {
		value any
		err   error
		want  string
	}{
		{nil, errors.New("页面正在跳转刷新"), "page: 页面正在跳转刷新"},
		{"<html>", nil, "page answered 6 bytes that are not JSON"},
		{`{}`, nil, "no answer to room/chat"},
		{`{"http":403,"body":"secret-reply"}`, nil, "room/chat HTTP 403, 12 bytes, status_code present false"},
		{`{"http":200,"body":"{\"data\":{}}"}`, nil, "room/chat HTTP 200, 11 bytes, status_code present false"},
	} {
		logged.Reset()
		_, err := SendLiveComment(t.Context(), func(context.Context, string) (any, error) { return tc.value, tc.err }, room, "hidden-draft")
		if err == nil || err.Error() != "没收到抖音的发送确认，请先查看互动栏再重试" {
			t.Fatalf("error %v", err)
		}
		if line := logged.String(); !strings.Contains(line, "dy: live comment unconfirmed: "+tc.want) ||
			strings.Contains(line, "hidden-draft") || strings.Contains(line, "secret-reply") {
			t.Fatalf("log %q, want %q", line, tc.want)
		}
	}
}

func TestSendLiveCommentRequiresExplicitConfirmation(t *testing.T) {
	room := Live{RoomID: "7709459422975970086", WebRID: "615189692839"}
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"status_code":0,"data":{"msg_id_str":"7700000000000000001","content":"你好吗? 👋","user":{"nickname":"小明"}}}`, ""},
		{`{"status_code":50001,"data":{"prompts":"禁止发言"}}`, "禁止发言"},
		{`{"status_code":50008}`, "评论超出抖音的字数限制"},
		{`{"data":{"status_code":0}}`, "没收到抖音的发送确认"},
	} {
		calls := 0
		msg, err := SendLiveComment(t.Context(), func(_ context.Context, js string) (any, error) {
			calls++
			if !strings.Contains(js, `["615189692839","7709459422975970086","你好吗? 👋"]`) || !strings.Contains(js, "/webcast/room/chat/") {
				t.Fatal("missing room or text in the page request")
			}
			result, _ := json.Marshal(map[string]any{"http": 200, "body": tc.body})
			return string(result), nil
		}, room, " 你好吗? 👋 ")
		if calls != 1 {
			t.Fatalf("sent %d times", calls)
		}
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got error %v, want %q", err, tc.want)
			}
		} else if err != nil || msg.ID != 7700000000000000001 || msg.Text != "你好吗? 👋" || msg.User != "小明" {
			t.Fatalf("message %+v, error %v", msg, err)
		}
	}
	_, err := SendLiveComment(t.Context(), func(context.Context, string) (any, error) {
		t.Fatal("an oversized draft should not reach the page")
		return nil, nil
	}, room, strings.Repeat("👋", LiveCommentLimit+1))
	if err == nil {
		t.Fatal("expected a draft length error")
	}
}
