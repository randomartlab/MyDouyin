package bili

import (
	"context"
	"encoding/json"
	"strings"
)

// EmotePackage is a tab of Bilibili's comment emote panel: picture emotes
// such as [doge], or a kaomoji tab whose entries are plain text (Text).
type EmotePackage struct {
	ID     int64
	Title  string
	Icon   string
	Text   bool
	Emotes []Emote
}

// Emote is one entry of a panel tab: Text is what the comment carries, URL
// its picture (empty in a kaomoji tab).
type Emote struct {
	Text string
	URL  string
}

// defaultEmotePackages are 小黄脸 and 颜文字, which Bilibili serves without
// a login; the signed-in panel lists the account's own tabs instead.
const defaultEmotePackages = "1,4"

// EmotePanel is the comment emote panel: the account's tabs when signed in,
// else Bilibili's default ones.
func (c *Client) EmotePanel(ctx context.Context) ([]EmotePackage, error) {
	if c.LoggedIn() {
		data, _, err := c.getAPI(ctx, "/x/emote/user/panel/web", map[string]string{"business": "reply"}, false, defaultReferer)
		if err == nil {
			if pkgs, err := parseEmotePackages(data); err == nil && len(pkgs) > 0 {
				return pkgs, nil
			}
		}
	}
	data, _, err := c.getAPI(ctx, "/x/emote/package", map[string]string{"business": "reply", "ids": defaultEmotePackages}, false, defaultReferer)
	if err != nil {
		return nil, err
	}
	return parseEmotePackages(data)
}

func parseEmotePackages(data json.RawMessage) ([]EmotePackage, error) {
	var payload struct {
		Packages []struct {
			ID    flexInt64 `json:"id"`
			Text  string    `json:"text"`
			URL   string    `json:"url"`
			Type  int       `json:"type"`
			Emote []struct {
				Text string `json:"text"`
				URL  string `json:"url"`
			} `json:"emote"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]EmotePackage, 0, len(payload.Packages))
	for _, p := range payload.Packages {
		// Type 4 is kaomoji: its entries' url repeats their text.
		pkg := EmotePackage{ID: int64(p.ID), Title: strings.TrimSpace(p.Text), Icon: NormalizeImageURL(p.URL), Text: p.Type == 4}
		for _, e := range p.Emote {
			text := strings.TrimSpace(e.Text)
			if text == "" {
				continue
			}
			em := Emote{Text: text}
			if !pkg.Text {
				if em.URL = NormalizeImageURL(e.URL); em.URL == "" {
					continue
				}
			}
			pkg.Emotes = append(pkg.Emotes, em)
		}
		if len(pkg.Emotes) > 0 {
			out = append(out, pkg)
		}
	}
	return out, nil
}
