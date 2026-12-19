package yt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const hiddenFilename = "youtube-hidden.json"

// maxHiddenVideos is how many 不感兴趣 videos are kept, the latest.
const maxHiddenVideos = 1000

// Hidden is what was asked never to come back in the recommendations: the
// videos marked 不感兴趣 and the channels blocked (不看此频道). It is kept
// here, in youtube-hidden.json, whatever YouTube makes of the feedback:
// the TV client offers 不感兴趣 on some cards only and never 不推荐此频道.
type Hidden struct {
	Videos   []string     `json:"videos,omitempty"`
	Channels []SubChannel `json:"channels,omitempty"`
}

func (c *Client) hiddenPath() string {
	if strings.TrimSpace(c.cfg.ProfileDir) == "" {
		return ""
	}
	return filepath.Join(c.cfg.ProfileDir, hiddenFilename)
}

func (c *Client) loadHidden() {
	path := c.hiddenPath()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var h Hidden
	if json.Unmarshal(b, &h) == nil {
		c.mu.Lock()
		c.hidden = h
		c.mu.Unlock()
	}
}

// Hidden is what the recommendations leave out.
func (c *Client) Hidden() Hidden {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Hidden{Videos: slices.Clone(c.hidden.Videos), Channels: slices.Clone(c.hidden.Channels)}
}

// changeHidden applies change to what is hidden and keeps it.
func (c *Client) changeHidden(change func(*Hidden)) error {
	c.hiddenSaveMu.Lock()
	defer c.hiddenSaveMu.Unlock()
	c.mu.Lock()
	change(&c.hidden)
	if n := len(c.hidden.Videos); n > maxHiddenVideos {
		c.hidden.Videos = slices.Clone(c.hidden.Videos[n-maxHiddenVideos:])
	}
	b, err := json.MarshalIndent(c.hidden, "", "  ")
	c.mu.Unlock()
	path := c.hiddenPath()
	if err != nil || path == "" {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// NotInterested hides v from the recommendations, or with on false shows it
// again; the error is only of keeping that. Hiding it also tells YouTube,
// as best it can, when the card came with a 不感兴趣 token and an account
// is signed in.
func (c *Client) NotInterested(ctx context.Context, v Video, on bool) error {
	if v.ID == "" {
		return errors.New("yt: 缺少视频 ID")
	}
	err := c.changeHidden(func(h *Hidden) {
		h.Videos = slices.DeleteFunc(h.Videos, func(id string) bool { return id == v.ID })
		if on {
			h.Videos = append(h.Videos, v.ID)
		}
	})
	if err == nil && on && v.FeedbackToken != "" && c.HasSession() {
		_ = c.sendFeedback(ctx, v.FeedbackToken) // hidden here either way
	}
	return err
}

// BlockChannel hides channel id's videos from the recommendations, or with
// on false shows them again.
func (c *Client) BlockChannel(id, name string, on bool) error {
	if !strings.HasPrefix(id, "UC") {
		return errors.New("yt: 缺少频道 ID")
	}
	return c.changeHidden(func(h *Hidden) {
		h.Channels = slices.DeleteFunc(h.Channels, func(ch SubChannel) bool { return ch.ID == id })
		if on {
			h.Channels = append(h.Channels, SubChannel{ID: id, Name: name})
		}
	})
}

// RemoveFromHistory takes a video out of the account's watch history by
// the token its 观看记录 card came with (Video.FeedbackToken).
func (c *Client) RemoveFromHistory(ctx context.Context, token string) error {
	if !c.HasSession() {
		return ErrNeedLogin
	}
	if token == "" {
		return errors.New("yt: YouTube 没给这条观看记录移除的凭据")
	}
	return c.sendFeedback(ctx, token)
}

// sendFeedback sends a card's feedback token, as its menu item does.
func (c *Client) sendFeedback(ctx context.Context, token string) error {
	doc, err := c.postAuthInnerTube(ctx, "feedback", map[string]any{"feedbackTokens": []string{token}})
	if err != nil {
		return err
	}
	for _, r := range asSlice(doc["feedbackResponses"]) {
		if getPath(r, "isProcessed") == false {
			return errors.New("yt: YouTube 没有处理这条反馈")
		}
	}
	return nil
}

// dropHidden leaves out of p the videos and channels hidden.
func (c *Client) dropHidden(p FeedPage, err error) (FeedPage, error) {
	if err != nil {
		return p, err
	}
	c.mu.RLock()
	h := c.hidden
	c.mu.RUnlock()
	if len(h.Videos) == 0 && len(h.Channels) == 0 {
		return p, nil
	}
	p.Items = slices.DeleteFunc(p.Items, func(v Video) bool {
		return slices.Contains(h.Videos, v.ID) || slices.ContainsFunc(h.Channels, func(ch SubChannel) bool {
			return ch.ID == v.ChannelID || (v.ChannelID == "" && ch.Name != "" && ch.Name == v.Author)
		})
	})
	return p, nil
}
