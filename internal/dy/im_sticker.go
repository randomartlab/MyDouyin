package dy

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
)

type StickerTab int

const (
	Interactive StickerTab = iota + 1
	Favorites
	GIFs
)

// The interactive catalog uses plain URLs. Saved stickers and GIFs carry
// an opaque resource ID alongside a list of preview addresses.
type stickerURL struct {
	URI  string   `json:"uri"`
	URLs []string `json:"url_list"`
}

func (u *stickerURL) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		if err := json.Unmarshal(b, &u.URI); err != nil {
			return err
		}
		if u.URI != "" {
			u.URLs = []string{u.URI}
		}
		return nil
	}
	type plain stickerURL
	return json.Unmarshal(b, (*plain)(u))
}

type DMSticker struct {
	Name        string          `json:"display_name"`
	ID          json.RawMessage `json:"id"`
	IDStr       string          `json:"id_str"`
	GIFID       json.RawMessage `json:"single_hey_can_id"`
	Package     json.RawMessage `json:"origin_package_id"`
	Type        string          `json:"animate_type"`
	StickerType int             `json:"sticker_type"`
	Author      struct {
		SecUID string `json:"sec_uid"`
	} `json:"author"`
	Resource      int `json:"resource_type"`
	Width, Height int
	Static        stickerURL `json:"static_url"`
	Animated      stickerURL `json:"animate_url"`
	Outcomes      []struct {
		URL string `json:"static_url"`
	} `json:"static_url_list"`
	tab StickerTab
}

func (s DMSticker) Preview() string {
	for _, list := range [][]string{s.Animated.URLs, s.Static.URLs} {
		for _, u := range list {
			if strings.HasPrefix(u, "https://") {
				return u
			}
		}
	}
	return ""
}

func (s DMSticker) stickerID() string {
	id := cmp.Or(s.IDStr, strings.Trim(string(s.ID), `"`))
	if n, err := strconv.ParseUint(id, 10, 64); err == nil && n != 0 {
		return strconv.FormatUint(n, 10)
	}
	return ""
}

const collectStickerEndpoint = "https://www.douyin.com/aweme/v1/web/im/resource/sticker/collect"

func (p CommentPic) CanCollectSticker() bool {
	return p.Sticker && p.StickerType != 19 && (p.StickerID != "" || p.StickerURI != "")
}

func (c *Client) CollectCommentSticker(p CommentPic) error {
	if !p.CanCollectSticker() {
		return errors.New("无法添加此表情")
	}
	q := url.Values{"app_id": {"1128"}, "action": {"1"}, "sticker_type": {"2"}, "sticker_url": {p.Thumb}, "sticker_uri": {p.StickerURI}}
	if p.StickerID != "" {
		q.Set("sticker_ids", "["+p.StickerID+"]")
	}
	_, err := c.sendResult(collectStickerEndpoint, q.Encode(), "", form, 1, true, true)
	return err
}

type stickerNode struct {
	Attribute string        `json:"node_attribute"`
	Type      string        `json:"node_type"`
	Value     string        `json:"node_value"`
	Name      string        `json:"config_name"`
	Children  []stickerNode `json:"sub_node"`
}

func (n stickerNode) selected() string {
	if n.Attribute != "default" && !(n.Type == "hit_node" && n.Value == "true") {
		return ""
	}
	for _, child := range n.Children {
		if name := child.selected(); name != "" {
			return name
		}
	}
	return n.Name
}

func (c *Client) DMStickers(tab StickerTab, cursor int64) ([]DMSticker, int64, error) {
	var list []DMSticker
	var next int64
	const base = "/aweme/v1/web/im/"
	switch tab {
	case Interactive:
		var r struct {
			status
			Trees struct {
				Interactive struct {
					Root    stickerNode
					Default string `json:"default_config_name"`
				} `json:"interactive_resources"`
			} `json:"decision_trees"`
			Config map[string]struct {
				Items []DMSticker `json:"interactive_resources"`
			} `json:"interactive_resource_config"`
		}
		if err := c.getJSON(base+"strategy/config", "app_id=1128&scenes=%5B%22interactive_resources%22%5D", &r); err != nil {
			return nil, 0, err
		}
		tree := r.Trees.Interactive
		list = r.Config[cmp.Or(tree.Root.selected(), tree.Default)].Items
		if len(list) == 0 && len(r.Config) == 1 {
			for _, v := range r.Config {
				list = v.Items
			}
		}
	case GIFs:
		var r struct {
			status
			Data struct{ Stickers []DMSticker } `json:"emoticon_data"`
		}
		if err := c.getJSON(base+"resources/emoticon/trending", "cursor=0&count=50&groupId=1", &r); err != nil {
			return nil, 0, err
		}
		list = r.Data.Stickers
	case Favorites:
		var r struct {
			status
			Page *struct {
				Resources []struct{ Stickers []DMSticker }
				Done      bool  `json:"is_completed"`
				Next      int64 `json:"next_cursor"`
			} `json:"custom_sticker_page_list"`
		}
		q := fmt.Sprintf("app_id=1128&scenes=CUSTOM_STICKER_PAGE&custom_cursor=%d&custom_page_size=50&source=CUSTOM_STICKER_PAGE", cursor)
		if err := c.getJSON(base+"resource/list/aggregation/", q, &r); err != nil {
			if r.Code == 8 {
				return nil, 0, ErrNeedLogin
			}
			return nil, 0, err
		}
		if r.Page == nil {
			return nil, 0, errors.New("暂时加载不到表情")
		}
		for _, row := range r.Page.Resources {
			list = append(list, row.Stickers...)
		}
		if !r.Page.Done && r.Page.Next > cursor {
			next = r.Page.Next
		}
	}
	out := list[:0]
	for _, s := range list {
		if s.Preview() != "" {
			s.tab = tab
			out = append(out, s)
		}
	}
	if len(out) == 0 && (len(list) > 0 || tab != Favorites) {
		return nil, 0, errors.New("暂时加载不到表情")
	}
	return out, next, nil
}

// Pick a dice or rock-paper-scissors outcome once, including on a manual retry.
func (s DMSticker) message() (json.RawMessage, Message) {
	u, id, pkg, awe := s.Animated, s.ID, s.Package, 501
	if len(u.URLs) == 0 {
		u = s.Static
	}
	switch s.tab {
	case Favorites:
		if (len(id) == 0 || string(id) == "null") && s.IDStr != "" {
			id, _ = json.Marshal(s.IDStr)
		}
	case GIFs:
		id = s.GIFID
	case Interactive:
		awe = 507
		u.URI = s.Static.URI
	}
	zero := func(v json.RawMessage) json.RawMessage {
		if len(v) == 0 || string(v) == "null" {
			return json.RawMessage("0")
		}
		return v
	}
	body := map[string]any{"display_name": s.Name, "height": s.Height, "width": s.Width, "image_id": zero(id), "image_type": s.Type, "package_id": zero(pkg), "show_notice": false, "resource_type": s.Resource, "updateConversationTime": true, "createdAt": 0, "is_card": false, "msgHint": "", "aweType": awe}
	if len(s.Outcomes) > 0 && s.tab == Interactive {
		link := func(id, typ string, urls []string) any {
			return map[string]any{"id": id, "static_type": typ, "static_url": stickerURL{URLs: urls}}
		}
		var options []any
		for _, v := range s.Outcomes {
			options = append(options, link("0", "png", []string{v.URL}))
		}
		body["potential_static_url_list"] = options
		body["animate_url"] = link(strings.Trim(string(zero(id)), `"`), "webp", u.URLs)
		body["package_id"], body["sticker_type"], body["emoji_type"], body["emoji_from"], body["enter_method"] = 339757, 12, "lite_emoji", "little", "select"
		u = stickerURL{URLs: []string{s.Outcomes[rand.IntN(len(s.Outcomes))].URL}}
	}
	body["url"] = u
	b, _ := json.Marshal(body)
	return b, Message{Text: strings.TrimSpace("[表情] " + s.Name), Sticker: &Sticker{URLs: u.URLs, Width: s.Width, Height: s.Height}}
}
