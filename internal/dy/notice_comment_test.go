package dy

import (
	"net/http"
	"testing"
)

func TestNoticeCommentIDs(t *testing.T) {
	c, _ := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"notice_list_v2":[
 {"type":31,"comment":{"comment":{"cid":"10","aweme_id":"v","reply_id":"0"}}},
 {"type":31,"aweme_id":123,"comment":{"comment_type":2,"comment":{"cid":7200000000000000001,"reply_id":"20"},"level1_comment":{"cid":"20"},"reply_comment":{"cid":"21"}}},
 {"type":31,"comment_id":"31","comment":{"aweme":{"aweme_id":"v"},"reply_comment":{"comment_id":"30"}}},
 {"type":41,"digg":{"digg_type":3,"comment":{"cid":7200000000000000001,"aweme_id":"v","reply_id":7200000000000000000}}},
 {"type":41,"comment_id":"44","aweme_id":"v","digg":{"digg_type":1}}
 ]}`
	})
	c.login.Store(&login{})
	got, err := c.Notices()()
	want := [][3]string{{"v", "10", ""}, {"123", "7200000000000000001", "20"}, {"v", "31", "30"}, {"v", "7200000000000000001", "7200000000000000000"}, {"v", "", ""}}
	if err != nil || len(got) != len(want) {
		t.Fatalf("notices: %+v, %v", got, err)
	}
	for i, n := range got {
		if ids := [3]string{n.VideoID, n.CommentID, n.RootCommentID}; ids != want[i] {
			t.Errorf("notice %d IDs: %v, want %v", i, ids, want[i])
		}
	}
}

// Douyin's web notices (captured 2026) name a reply's thread only in
// comment.parent_id: the reply has no reply_id, level1_comment and
// reply_comment no cid. A top-level comment's parent_id is its video (#867).
func TestNoticeCommentParentID(t *testing.T) {
	c, _ := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"notice_list_v2":[
 {"type":31,"aweme_id":"7400000000000000088","comment":{"comment_type":11,"comment":{"cid":"7400000000000000002","aweme_id":"7400000000000000088","reply_comment":null,"reply_to_userid":"0"},"reply_comment":{"text":"被回复的评论","status":1},"level1_comment":{"status":1},"parent_id":"7400000000000000001"}},
 {"type":31,"aweme_id":"7400000000000000088","comment":{"comment_type":11,"comment":{"cid":"7400000000000000003","aweme_id":"7400000000000000088"},"level1_comment":{"status":1},"parent_id":"7400000000000000088"}}
 ]}`
	})
	c.login.Store(&login{})
	got, err := c.Notices()()
	if err != nil || len(got) != 2 {
		t.Fatalf("notices: %+v, %v", got, err)
	}
	for i, want := range []struct{ id, root, action string }{
		{"7400000000000000002", "7400000000000000001", "回复了你的评论"},
		{"7400000000000000003", "", "评论了你的作品"},
	} {
		if n := got[i]; n.CommentID != want.id || n.RootCommentID != want.root || n.Action != want.action {
			t.Errorf("notice %d: comment %q root %q %q, want %+v", i, n.CommentID, n.RootCommentID, n.Action, want)
		}
	}
}

// A liked reply names its thread as a comment notice does: in reply_id,
// level1_comment or parent_id, never in reply_to_reply_id, the reply a
// third-level reply answers (#1031).
func TestNoticeLikedReplyThread(t *testing.T) {
	c, _ := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"notice_list_v2":[
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"100","aweme_id":"v","reply_id":"0","reply_to_reply_id":"0"}}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"201","aweme_id":"v","reply_id":"100","reply_to_reply_id":"0"}}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"301","aweme_id":"v","reply_id":"100","reply_to_reply_id":"201"}}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"401","aweme_id":"v","reply_id":"0","reply_to_reply_id":"0"},"parent_id":"100"}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"402","aweme_id":"v"},"parent_id":"v"}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"501","reply_id":"0","reply_to_reply_id":"201"},"level1_comment":{"cid":"100"},"reply_comment":{"cid":"201","reply_id":"100"}}},
 {"type":41,"aweme_id":"v","digg":{"digg_type":3,"comment":{"cid":"601","aweme_id":"v","parent_id":"100","reply_to_reply_id":"201"}}}
 ]}`
	})
	c.login.Store(&login{})
	got, err := c.Notices()()
	want := [][2]string{{"100", ""}, {"201", "100"}, {"301", "100"}, {"401", "100"}, {"402", ""}, {"501", "100"}, {"601", "100"}}
	if err != nil || len(got) != len(want) {
		t.Fatalf("notices: %+v, %v", got, err)
	}
	for i, n := range got {
		if ids := [2]string{n.CommentID, n.RootCommentID}; ids != want[i] || n.VideoID != "v" || n.Action != "赞了你的评论" {
			t.Errorf("notice %d: video %q comment/root %v %q, want %v", i, n.VideoID, ids, n.Action, want[i])
		}
	}
}

func TestCommentsAtFirstPageOnly(t *testing.T) {
	c, reqs := fakeDouyin(func(*http.Request) string {
		return `{"status_code":0,"comments":[{"cid":7200000000000000001}],"cursor":20,"has_more":1}`
	})
	c.login.Store(&login{})
	next := c.CommentsAt("v", "27")
	for i, want := range []string{"27", ""} {
		if page, err := next(); err != nil || len(page) != 1 || page[0].ID != "7200000000000000001" {
			t.Fatalf("comments: %+v, %v", page, err)
		}
		if got := (*reqs)[i].URL.Query().Get("insert_ids"); got != want {
			t.Errorf("page %d insert_ids=%q, want %q", i, got, want)
		}
	}
}
