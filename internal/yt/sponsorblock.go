package yt

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// DefaultSponsorBlockURL is SponsorBlock's own server.
const DefaultSponsorBlockURL = "https://sponsor.ajay.app"

// sponsorCategories are the segment kinds asked for: SponsorBlock's, and
// those the Bilibili servers add, which it takes and ignores (2026-12-18).
const sponsorCategories = `["sponsor","selfpromo","interaction","intro","outro","preview","padding","music_offtopic","poi_highlight","filler","exclusive_access","jumpscare"]`

// Segment is a stretch of a video the SponsorBlock community marked: Action
// is skip or mute over Start..End, poi for a moment at Start, full for the
// whole video.
type Segment struct {
	UUID, Category, Action string
	Start, End             time.Duration
}

// SkipSegments are videoID's SponsorBlock segments, by start. The query
// names only the first four hex digits of the ID's SHA-256, so the server
// never learns which video plays; it goes through YouTube's proxy.
func (c *Client) SkipSegments(ctx context.Context, videoID string) ([]Segment, error) {
	sum := sha256.Sum256([]byte(videoID))
	base := strings.TrimRight(cmp.Or(c.cfg.SponsorBlockURL, DefaultSponsorBlockURL), "/")
	q := url.Values{"categories": {sponsorCategories}, "actionTypes": {`["skip","mute","poi","full"]`}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/skipSegments/"+hex.EncodeToString(sum[:])[:4]+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound: // no video of the prefix has segments
		return nil, nil
	default:
		return nil, fmt.Errorf("yt: SponsorBlock HTTP %d", resp.StatusCode)
	}
	var videos []struct {
		VideoID  string `json:"videoID"`
		Segments []struct {
			UUID       string    `json:"UUID"`
			Category   string    `json:"category"`
			ActionType string    `json:"actionType"`
			Segment    []float64 `json:"segment"`
		} `json:"segments"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&videos); err != nil {
		return nil, fmt.Errorf("yt: decode SponsorBlock: %w", err)
	}
	var out []Segment
	for _, v := range videos {
		if v.VideoID != videoID {
			continue
		}
		for _, s := range v.Segments {
			if len(s.Segment) != 2 || s.Segment[0] < 0 || s.Segment[1] < s.Segment[0] {
				continue
			}
			out = append(out, Segment{
				UUID: s.UUID, Category: s.Category, Action: cmp.Or(s.ActionType, "skip"),
				Start: time.Duration(s.Segment[0] * float64(time.Second)),
				End:   time.Duration(s.Segment[1] * float64(time.Second)),
			})
		}
	}
	slices.SortFunc(out, func(a, b Segment) int { return cmp.Compare(a.Start, b.Start) })
	return out, nil
}
