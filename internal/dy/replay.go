package dy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

const replayPrefix = "replay:"

// Replay episodes have their own detail page and are not aweme IDs.
func (v Video) IsReplay() bool { return strings.HasPrefix(v.ID, replayPrefix) }

type replayURL struct {
	Main, Backup, Definition string
	Width, Height            int
}

type replayEpisode struct {
	ID    string      `json:"episode_id_str"`
	Room  string      `json:"attach_room_id_str"`
	UID   json.Number `json:"owner_user_id"`
	Owner struct {
		SecUID   string `json:"sec_uid"`
		Nickname string
		Avatar   addr `json:"avatar_thumb"`
	}
	Title   string
	Cover   addr
	Release string `json:"release_time"`
	Extra   struct {
		Start int64 `json:"room_start_time"`
	} `json:"episode_extra_basic_info"`
	Season struct {
		Type int `json:"season_type"`
	} `json:"season_basic_info"`
	Video struct {
		Duration float64
		Play     struct {
			Format string
			URLs   []replayURL `json:"play_urls"`
		} `json:"unfold_play_info"`
	} `json:"video_info"`
}

var replayZone = time.FixedZone("UTC+8", 8*60*60)

func (e replayEpisode) video(u User) (Video, bool) {
	if e.ID == "" || e.ID == "0" || u.UID != "" && e.UID.String() != u.UID || e.Video.Play.Format != "mp4" {
		return Video{}, false
	}
	if u.UID == "" {
		u = User{UID: e.UID.String(), ID: e.Owner.SecUID, Name: e.Owner.Nickname, Avatar: e.Owner.Avatar.first()}
	}
	v := Video{ID: replayPrefix + e.ID, Desc: e.Title, Author: u.Name, AuthorID: u.ID, AuthorUID: u.UID, Avatar: u.Avatar, AuthorFollow: u.FollowStatus,
		Cover: e.Cover.first(), Poster: e.Cover.first(), Duration: time.Duration(e.Video.Duration * float64(time.Second))}
	if e.Extra.Start > 0 {
		v.Created = time.Unix(e.Extra.Start, 0).In(replayZone)
	} else {
		v.Created, _ = time.ParseInLocation("2006-01-02", e.Release, replayZone)
	}
	slices.SortStableFunc(e.Video.Play.URLs, func(a, b replayURL) int { return b.Width*b.Height - a.Width*a.Height })
	for _, p := range e.Video.Play.URLs {
		if !strings.HasPrefix(p.Main, "https://") {
			continue
		}
		q := Quality{Name: strings.ToUpper(p.Definition), URL: p.Main}
		if strings.HasPrefix(p.Backup, "https://") {
			q.BackupURLs = []string{p.Backup}
		}
		// In split MP4 replays the unnamed, dimensionless rendition is AAC.
		if p.Definition == "" && p.Width == 0 && p.Height == 0 {
			v.ReplayAudioURLs = append([]string{p.Main}, q.BackupURLs...)
			continue
		}
		if v.PlayURL == "" {
			v.PlayURL, v.PlayBackupURLs, v.W, v.H = q.URL, q.BackupURLs, p.Width, p.Height
		}
		if q.Name != "" {
			v.Qualities = append(v.Qualities, q)
		}
	}
	return v, v.PlayURL != ""
}

func (c *Client) replayEpisode(id string) (replayEpisode, error) {
	var r struct {
		status
		Data struct{ Episode replayEpisode }
	}
	err := c.getJSON("/aweme/v1/web/show/episode/enter/", "episode_id="+url.QueryEscape(id), &r)
	if err == nil && r.Data.Episode.ID != id {
		err = errors.New("dy: replay episode not found")
	}
	return r.Data.Episode, err
}

// LiveReplays follows the PC profile's latest_replay entry, then the current
// room's recordings and the older episodes in the detail page's 更多回放.
func (c *Client) LiveReplays(u User) Pager[Video] {
	var latest replayEpisode
	cursor := 0
	seen := map[string]bool{}
	return pager(func() ([]Video, bool, error) {
		var episodes []replayEpisode
		more := true
		if latest.ID == "" {
			if u.UID == "" {
				return nil, false, nil
			}
			var r struct {
				status
				Data struct {
					ID string `json:"replay_id_str"`
				}
			}
			if err := c.getJSON("/webcast/moment/latest_replay/", "source=channel_pc_web&max_time=0&version=1&uid="+url.QueryEscape(u.UID), &r); err != nil {
				return nil, false, err
			}
			if r.Data.ID == "" || r.Data.ID == "0" {
				return nil, false, nil
			}
			e, err := c.replayEpisode(r.Data.ID)
			if err != nil {
				return nil, false, err
			}
			latest = replayEpisode{ID: e.ID, Room: e.Room, Season: e.Season}
			episodes = append(episodes, e)
			if e.Room != "" && e.Room != "0" {
				var list struct {
					status
					Data struct {
						Groups []struct {
							Items []replayEpisode `json:"info_list"`
						} `json:"all_replay"`
					}
				}
				if c.getJSON("/aweme/v1/web/show/episode/replay_list/", "episode_id="+url.QueryEscape(e.ID)+"&room_id="+url.QueryEscape(e.Room), &list) == nil {
					for _, g := range list.Data.Groups {
						episodes = append(episodes, g.Items...)
					}
				}
			}
		} else {
			var r struct {
				status
				Data struct {
					Items   []replayEpisode `json:"info_list"`
					HasMore bool            `json:"has_more"`
					Cursor  int
				}
			}
			q := fmt.Sprintf("episode_id=%s&room_id=%s&uid=%s&cursor=%d&page_size=10&relation_type=2&season_type=%d", url.QueryEscape(latest.ID), url.QueryEscape(latest.Room), url.QueryEscape(u.UID), cursor, latest.Season.Type)
			if err := c.getJSON("/aweme/v1/web/show/episode/more_replay/", q, &r); err != nil {
				return nil, false, err
			}
			episodes = r.Data.Items
			more = r.Data.HasMore && r.Data.Cursor > cursor && len(episodes) > 0
			cursor = r.Data.Cursor
		}
		var out []Video
		for _, e := range episodes {
			if seen[e.ID] {
				continue
			}
			if v, ok := e.video(u); ok {
				out = append(out, v)
				seen[e.ID] = true
			}
		}
		return out, more, nil
	})
}
