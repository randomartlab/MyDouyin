package bili

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/netproxy"
)

// SponsorCategories are the kinds of segment a SponsorBlock-compatible
// server for Bilibili knows (#278); a query names each it wants, or the
// server returns sponsor alone.
var SponsorCategories = []string{
	"sponsor", "selfpromo", "interaction", "intro", "outro", "preview",
	"padding", "music_offtopic", "poi_highlight", "filler", "exclusive_access", "jumpscare",
}

// SponsorSegment is a stretch of a video the community marked: Action is
// skip or mute over Start..End, poi for a moment at Start, full for the
// whole video.
type SponsorSegment struct {
	UUID       string
	CID        int64
	Category   string
	Action     string
	Start, End time.Duration
}

const (
	sponsorTTL     = 10 * time.Minute
	sponsorFailTTL = time.Minute
	sponsorTimeout = 8 * time.Second
	sponsorBuckets = 64
)

// SponsorClient asks a SponsorBlock-compatible server for segments by the
// first four hex digits of the video's SHA-256, so the server never learns
// which video plays. Each answer covers every video of that prefix and is
// kept for a while, so the parts of a video, and requests made at once,
// share one request.
type SponsorClient struct {
	HTTP *http.Client // nil: the system proxy

	mu      sync.Mutex
	buckets map[string]*sponsorBucket
}

type sponsorBucket struct {
	ready  chan struct{} // closed once videos and err are set
	at     time.Time
	videos map[string][]SponsorSegment
	err    error
}

// SponsorPrefix is what a query sends of bvid.
func SponsorPrefix(bvid string) string {
	sum := sha256.Sum256([]byte(bvid))
	return hex.EncodeToString(sum[:])[:4]
}

// sponsorBase reads the server address the user typed: http(s), no trailing
// slash, and /api, as the docs write it, left off.
func sponsorBase(server string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(server), "/")
	s = strings.TrimRight(strings.TrimSuffix(s, "/api"), "/")
	u, err := url.Parse(s)
	if s == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("空降助手服务器地址要以 http:// 或 https:// 开头")
	}
	return s, nil
}

// Segments are bvid's segments on every part, by start.
func (c *SponsorClient) Segments(ctx context.Context, server, bvid string) ([]SponsorSegment, error) {
	base, err := sponsorBase(server)
	if err != nil {
		return nil, err
	}
	prefix := SponsorPrefix(bvid)
	key := base + "\n" + prefix
	c.mu.Lock()
	bk := c.buckets[key]
	if bk != nil {
		select {
		case <-bk.ready:
			ttl := sponsorTTL
			if bk.err != nil {
				ttl = sponsorFailTTL
			}
			if time.Since(bk.at) > ttl {
				bk = nil
			}
		default: // another caller is fetching it
		}
	}
	if bk == nil {
		if c.buckets == nil || len(c.buckets) >= sponsorBuckets {
			c.buckets = map[string]*sponsorBucket{}
		}
		bk = &sponsorBucket{ready: make(chan struct{})}
		c.buckets[key] = bk
		go func() {
			fctx, cancel := context.WithTimeout(context.Background(), sponsorTimeout)
			bk.videos, bk.err = c.fetch(fctx, base, prefix)
			cancel()
			bk.at = time.Now()
			close(bk.ready)
		}()
	}
	c.mu.Unlock()
	select {
	case <-bk.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return bk.videos[bvid], bk.err
}

// Check is 测试连接: the server answers a segment query as the protocol says,
// with its list or, for no video of the prefix, 404.
func (c *SponsorClient) Check(ctx context.Context, server string) error {
	base, err := sponsorBase(server)
	if err != nil {
		return err
	}
	_, err = c.fetch(ctx, base, SponsorPrefix("BV1xx411c7mD"))
	return err
}

var errNotSponsorServer = errors.New("这不是空降助手服务器的回应，请检查地址")

func (c *SponsorClient) fetch(ctx context.Context, base, prefix string) (map[string][]SponsorSegment, error) {
	cats, _ := json.Marshal(SponsorCategories)
	q := url.Values{"categories": {string(cats)}, "actionTypes": {`["skip","mute","poi","full"]`}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/skipSegments/"+prefix+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Transport: netproxy.NewTransport((*netproxy.Resolver)(nil).Proxy)}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上空降助手服务器：%w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound: // no video of the prefix has segments
		// A web page's 404 is a site with no such API, as a server shut down
		// behind its front page answers every query (#926).
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
			return nil, errNotSponsorServer
		}
		return map[string][]SponsorSegment{}, nil
	default:
		return nil, fmt.Errorf("空降助手服务器出错（HTTP %d）", resp.StatusCode)
	}
	var videos []struct {
		VideoID  string `json:"videoID"`
		Segments []struct {
			UUID       string    `json:"UUID"`
			CID        flexInt64 `json:"cid"`
			Category   string    `json:"category"`
			ActionType string    `json:"actionType"`
			Segment    []float64 `json:"segment"`
		} `json:"segments"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&videos); err != nil {
		return nil, errNotSponsorServer
	}
	out := make(map[string][]SponsorSegment, len(videos))
	for _, v := range videos {
		var segs []SponsorSegment
		for _, s := range v.Segments {
			if len(s.Segment) != 2 || s.Segment[0] < 0 || s.Segment[1] < s.Segment[0] {
				continue
			}
			segs = append(segs, SponsorSegment{
				UUID:     s.UUID,
				CID:      int64(s.CID),
				Category: s.Category,
				Action:   cmp.Or(s.ActionType, "skip"),
				Start:    time.Duration(s.Segment[0] * float64(time.Second)),
				End:      time.Duration(s.Segment[1] * float64(time.Second)),
			})
		}
		slices.SortStableFunc(segs, func(a, b SponsorSegment) int { return cmp.Compare(a.Start, b.Start) })
		out[v.VideoID] = segs
	}
	return out, nil
}
