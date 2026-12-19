package tvbox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type DanmakuEpisode struct {
	ID, Work, Title string
}

type Danmaku struct {
	At    time.Duration
	Text  string
	Mode  uint8
	Color uint32
}

func ValidDanmakuSource(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// A direct URL is used verbatim. API servers can be configured at the host,
// a reverse proxy prefix, /api/v2 or the search endpoint itself.
func (c *Client) danmakuRequest(ctx context.Context, source, endpoint, key, value string) ([]byte, error) {
	if !ValidDanmakuSource(source) {
		return nil, errors.New("弹幕源地址无效")
	}
	if endpoint != "" {
		u, _ := url.Parse(source)
		path := strings.TrimRight(u.Path, "/")
		path = strings.TrimSuffix(path, "/search/episodes")
		if !strings.HasSuffix(path, "/api/v2") {
			path += "/api/v2"
		}
		u.Path = path + "/" + endpoint
		q := u.Query()
		q.Del("anime")
		q.Set(key, value)
		u.RawQuery = q.Encode()
		source = u.String()
	}
	b, _, err := c.sendNoDowngrade(ctx, http.MethodGet, source, nil, "", nil, c.ua, 16<<20)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("弹幕源请求失败")
	}
	return bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))), nil
}

func (c *Client) SearchDanmaku(ctx context.Context, source, title string) ([]DanmakuEpisode, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("请输入片名")
	}
	b, err := c.danmakuRequest(ctx, source, "search/episodes", "anime", title)
	if err != nil {
		return nil, err
	}
	var result struct {
		Success *bool
		Animes  []struct {
			AnimeTitle string
			Episodes   []struct {
				EpisodeID    flexString
				EpisodeTitle string
			}
		}
	}
	if json.Unmarshal(b, &result) != nil || result.Success != nil && !*result.Success || result.Animes == nil {
		return nil, errors.New("弹幕搜索失败")
	}
	var out []DanmakuEpisode
	for _, work := range result.Animes {
		for _, ep := range work.Episodes {
			id := string(ep.EpisodeID)
			if !validEpisodeID(id) {
				continue
			}
			out = append(out, DanmakuEpisode{ID: id, Work: strings.TrimSpace(work.AnimeTitle), Title: cmp.Or(strings.TrimSpace(ep.EpisodeTitle), id)})
		}
	}
	return out, nil
}

func validEpisodeID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// LoadDanmaku fetches a selected episode or, with an empty ID, a direct feed.
func (c *Client) LoadDanmaku(ctx context.Context, source, id string) ([]Danmaku, error) {
	endpoint := ""
	if id != "" {
		if !validEpisodeID(id) {
			return nil, errors.New("弹幕剧集无效")
		}
		endpoint = "comment/" + id
	}
	b, err := c.danmakuRequest(ctx, source, endpoint, "withRelated", "true")
	if err != nil {
		return nil, err
	}
	var out []Danmaku
	add := func(p, text string, colorIndex int) {
		fields := strings.SplitN(p, ",", 5)
		text = strings.TrimSpace(text)
		if text == "" || len(text) > 4096 {
			return
		}
		seconds, err := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64)
		if err != nil || math.IsNaN(seconds) || seconds < 0 || seconds >= float64(math.MaxInt64)/float64(time.Second) {
			return
		}
		var mode, color uint64
		if len(fields) > 1 {
			mode, _ = strconv.ParseUint(strings.TrimSpace(fields[1]), 10, 8)
		}
		if len(fields) > colorIndex {
			color, _ = strconv.ParseUint(strings.TrimSpace(fields[colorIndex]), 10, 32)
		}
		out = append(out, Danmaku{At: time.Duration(seconds * float64(time.Second)), Text: text, Mode: uint8(mode), Color: uint32(color) & 0xffffff})
	}
	invalid := errors.New("弹幕格式无效")
	if bytes.HasPrefix(b, []byte("<")) {
		var doc struct {
			Items []struct {
				P    string `xml:"p,attr"`
				Text string `xml:",chardata"`
			} `xml:"d"`
		}
		if xml.Unmarshal(b, &doc) != nil {
			return nil, invalid
		}
		for _, item := range doc.Items {
			add(item.P, item.Text, 3)
		}
	} else {
		type comment struct{ P, M string }
		var result struct {
			Success  *bool
			Comments []comment
		}
		if bytes.HasPrefix(b, []byte("[")) {
			err = json.Unmarshal(b, &result.Comments)
		} else {
			err = json.Unmarshal(b, &result)
		}
		if err != nil || result.Success != nil && !*result.Success || result.Comments == nil {
			return nil, invalid
		}
		for _, item := range result.Comments {
			add(item.P, item.M, 2)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("没有可用弹幕")
	}
	slices.SortStableFunc(out, func(a, b Danmaku) int { return cmp.Compare(a.At, b.At) })
	return out, nil
}
