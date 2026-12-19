package dy

import (
	"encoding/json"
	"testing"
)

// #1055: a 共创 video keeps its author as Douyin gave them, whatever
// cooperation_info lists and in whatever order: the author named among the
// co_creators, by sec_uid or by uid alone, stays out of CoCreators and lends
// them their part (AuthorRole), and the first co-creator never takes the
// author's place.
func TestVideosCoCreatorsKeepAuthor(t *testing.T) {
	const play = `"video":{"duration":15000,"play_addr":{"width":1080,"height":1920,"url_list":["https://www.douyin.com/aweme/v1/play/?video_id=v"]}}`
	body := `{"status_code":0,"aweme_list":[
		{"aweme_id":"1","author":{"nickname":"主作者","uid":"10","sec_uid":"sec-main","avatar_thumb":{"url_list":["https://p3.douyinpic.com/main.jpeg"]},"follow_status":2},` + play + `,
		 "cooperation_info":{"co_creator_nums":3,"co_creators":[
			{"nickname":"联合甲","role_id":13,"role_title":"出镜","sec_uid":"sec-a","uid":"11","avatar_thumb":{"url_list":["https://p3.douyinpic.com/a.jpeg"]}},
			{"nickname":"主作者","role_id":1,"role_title":"策划","uid":"10"},
			{"nickname":"联合乙","role_id":14,"role_title":"剪辑","sec_uid":"sec-b","uid":"12"}
		 ],"extra":"{\"is_cooperation\":1}","tag":"共创"}},
		{"aweme_id":"2","author":{"nickname":"联合甲","uid":"11","sec_uid":"sec-a"},` + play + `,
		 "cooperation_info":{"co_creators":[{"nickname":"主作者","role_title":"策划","sec_uid":"sec-main","uid":"10"}]}}
	]}`
	var r awemeList
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	vs := videos(r.List)
	if len(vs) != 2 {
		t.Fatalf("videos: %+v", vs)
	}
	v := vs[0]
	if v.Author != "主作者" || v.AuthorID != "sec-main" || v.AuthorUID != "10" || v.Avatar != "https://p3.douyinpic.com/main.jpeg" || v.AuthorFollow != 2 {
		t.Fatalf("author taken over: %q %q %q %q %d", v.Author, v.AuthorID, v.AuthorUID, v.Avatar, v.AuthorFollow)
	}
	if v.AuthorRole != "策划" {
		t.Fatalf("author's part %q, want 策划", v.AuthorRole)
	}
	if len(v.CoCreators) != 2 || v.CoCreators[0].ID != "sec-a" || v.CoCreators[0].Role != "出镜" || v.CoCreators[1].ID != "sec-b" || v.CoCreators[1].Role != "剪辑" {
		t.Fatalf("co-creators: %+v", v.CoCreators)
	}
	// The same 共创 as listed among 联合甲's works: Douyin names them its
	// author there, and the author of the first is then a co-creator.
	w := vs[1]
	if w.AuthorID != "sec-a" || w.Author != "联合甲" || w.AuthorRole != "" || len(w.CoCreators) != 1 || w.CoCreators[0].ID != "sec-main" {
		t.Fatalf("second: author %q %q role %q co %+v", w.Author, w.AuthorID, w.AuthorRole, w.CoCreators)
	}
}
