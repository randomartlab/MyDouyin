package yt

import (
	"context"
	"errors"
	"strings"
)

// WatchLaterID is 稍后观看's playlist ID.
const WatchLaterID = "WL"

// OwnPlaylist is a playlist the signed-in account can add videos to:
// 稍后观看 and the playlists it made.
type OwnPlaylist struct {
	ID      string
	Title   string
	Private bool
	// Contains tells whether it holds the video Playlists was asked about.
	Contains bool
}

// Playlists lists the account's own playlists, 稍后观看 first, each saying
// whether it holds videoID.
func (c *Client) Playlists(ctx context.Context, videoID string) ([]OwnPlaylist, error) {
	if !c.HasSession() {
		return nil, ErrNeedLogin
	}
	doc, err := c.postAuthInnerTube(ctx, "playlist/get_add_to_playlist", map[string]any{"videoIds": []string{videoID}})
	if err != nil {
		return nil, err
	}
	lists := []OwnPlaylist{}
	for _, r := range findAll(doc, "playlistAddToOptionRenderer") {
		p := OwnPlaylist{
			ID:       asString(r["playlistId"]),
			Title:    textOf(r["title"]),
			Private:  asString(r["privacy"]) == "PRIVATE",
			Contains: asString(r["containsSelectedVideos"]) == "ALL",
		}
		if p.ID != "" && p.Title != "" {
			lists = append(lists, p)
		}
	}
	return lists, nil
}

// SetInPlaylist adds videoID to playlistID, or takes it out.
func (c *Client) SetInPlaylist(ctx context.Context, playlistID, videoID string, in bool) error {
	if !c.HasSession() {
		return ErrNeedLogin
	}
	action := map[string]any{"addedVideoId": videoID, "action": "ACTION_ADD_VIDEO"}
	if !in {
		action = map[string]any{"removedVideoId": videoID, "action": "ACTION_REMOVE_VIDEO_BY_VIDEO_ID"}
	}
	_, err := c.postAuthInnerTube(ctx, "browse/edit_playlist", map[string]any{
		"playlistId": playlistID,
		"actions":    []map[string]any{action},
	})
	return err
}

func (c *Client) AddToWatchLater(ctx context.Context, videoID string) error {
	return c.SetInPlaylist(ctx, WatchLaterID, videoID, true)
}

// RemoveFromWatchLater takes videoID off 稍后观看 (#758).
func (c *Client) RemoveFromWatchLater(ctx context.Context, videoID string) error {
	return c.SetInPlaylist(ctx, WatchLaterID, videoID, false)
}

// CreatePlaylist makes a playlist titled title holding videoID, or empty
// when videoID is "".
func (c *Client) CreatePlaylist(ctx context.Context, title string, private bool, videoID string) (OwnPlaylist, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return OwnPlaylist{}, errors.New("yt: 播放列表需要名称")
	}
	if !c.HasSession() {
		return OwnPlaylist{}, ErrNeedLogin
	}
	privacy := "PUBLIC"
	if private {
		privacy = "PRIVATE"
	}
	body := map[string]any{"title": title, "privacyStatus": privacy}
	if videoID != "" {
		body["videoIds"] = []string{videoID}
	}
	doc, err := c.postAuthInnerTube(ctx, "playlist/create", body)
	if err != nil {
		return OwnPlaylist{}, err
	}
	id := asString(doc["playlistId"])
	if id == "" {
		return OwnPlaylist{}, errors.New("yt: YouTube 没有返回新播放列表")
	}
	return OwnPlaylist{ID: id, Title: title, Private: private, Contains: videoID != ""}, nil
}
