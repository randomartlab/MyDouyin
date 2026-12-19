package dy

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"douyin/internal/sign"
)

func TestLiveReplayPages(t *testing.T) {
	const episode = `{"episode_id_str":"7664443285972980787","attach_room_id_str":"23","owner_user_id":42,"title":"足球","cover":{"url_list":["cover"]},"episode_extra_basic_info":{"room_start_time":1784544262},"season_basic_info":{"season_type":7},"video_info":{"duration":6803,"unfold_play_info":{"format":"mp4","play_urls":[{"main":"https://cdn/audio","backup":"https://cdn/audio2"},{"main":"https://cdn/small","width":854,"height":480,"definition":"480p"},{"main":"https://cdn/large","backup":"https://cdn/alt","width":1280,"height":720,"definition":"720p"}]}}}`
	id := "7664443285972980787"
	c := &Client{http: &http.Client{}, signer: sign.New(ua)}
	c.http.Transport = funcRT(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		body := ""
		switch req.URL.Path {
		case "/webcast/moment/latest_replay/":
			if q.Get("uid") != "42" {
				t.Fatal("profile UID missing")
			}
			body = `{"data":{"replay_id_str":"` + id + `"}}`
		case "/aweme/v1/web/show/episode/enter/":
			if q.Get("episode_id") != "7664443285972980787" {
				t.Fatal("episode lost precision")
			}
			body = `{"data":{"episode":` + episode + `}}`
		case "/aweme/v1/web/show/episode/replay_list/":
			body = `{"data":{"all_replay":[{"info_list":[` + episode + `]}]}}`
		case "/aweme/v1/web/show/episode/more_replay/":
			if q.Get("room_id") != "23" || q.Get("season_type") != "7" || q.Get("uid") != "42" {
				t.Fatal("wrong replay context")
			}
			if q.Get("cursor") == "0" {
				other := strings.NewReplacer(id, "101", "owner_user_id\":42", "owner_user_id\":99").Replace(episode)
				body = fmt.Sprintf(`{"data":{"info_list":[%s,%s,%s],"cursor":10,"has_more":true}}`, episode, other, strings.Replace(episode, id, "102", 1))
			} else if q.Get("cursor") == "10" {
				body = `{"data":{"info_list":[],"has_more":false}}`
			} else {
				t.Fatal("wrong cursor")
			}
		default:
			t.Fatal(req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	u := User{ID: "sec", Name: "主播", UID: "42"}
	next := c.LiveReplays(u)
	vs, err := next()
	if err != nil || len(vs) != 1 {
		t.Fatalf("latest count=%d err=%v", len(vs), err)
	}
	v := vs[0]
	if !v.IsReplay() || v.PageURL() != "https://www.douyin.com/vsdetail/"+id || v.Created.Format("2006-01-02 15:04") != "2026-07-20 18:44" || v.Duration != 6803*time.Second || v.Cover != "cover" || v.AuthorID != "sec" || v.Desc != "足球" {
		t.Fatalf("metadata %+v", v)
	}
	if len(v.Qualities) != 2 || v.Qualities[0].Name != "720P" || v.PlayURL != "https://cdn/large" || len(v.PlayBackupURLs) != 1 || v.PlayBackupURLs[0] != "https://cdn/alt" {
		t.Fatal("missing rendition or backup")
	}
	if len(v.ReplayAudioURLs) != 2 || v.ReplayAudioURLs[0] != "https://cdn/audio" || v.ReplayAudioURLs[1] != "https://cdn/audio2" {
		t.Fatal("missing separate audio or backup")
	}
	if fresh, err := c.Video(v.ID); err != nil || fresh.PlayURL != v.PlayURL {
		t.Fatalf("refresh: %v", err)
	}
	if vs, err = next(); err != nil || len(vs) != 1 || vs[0].PageURL() != "https://www.douyin.com/vsdetail/102" {
		t.Fatalf("older replays %+v %v", vs, err)
	}
	if vs, err = next(); err != nil || len(vs) != 0 {
		t.Fatal("pagination did not end")
	}
	id = "0"
	if vs, err = c.LiveReplays(u)(); err != nil || len(vs) != 0 {
		t.Fatal("no replays should give an empty page")
	}
}
