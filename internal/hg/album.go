package hg

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	sdk "github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

// A 合集 (content type 1003) is an uploader's album of single PUGC videos,
// each its own series of content type 1001. video_detail answers for the
// album with 全0集 and no episodes, and openhongguo reads neither the album's
// videos from album_detail nor its card from search (#924). The answers carry
// both, so the client reads them from the raw body.
const (
	albumDetailPath = "/novel/player/album_detail/v1/"
	searchTabPath   = "/reading/bookapi/search/tab/v"
)

type rawCaptureKey struct{}

// rawCapture keeps the body of the last response to path made under its
// context.
type rawCapture struct {
	path string
	mu   sync.Mutex
	body []byte
}

func withRawCapture(ctx context.Context, path string) (context.Context, *rawCapture) {
	rc := &rawCapture{path: path}
	return context.WithValue(ctx, rawCaptureKey{}, rc), rc
}

func (rc *rawCapture) bytes() []byte {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.body
}

func captureRaw(ctx context.Context, reqURL string, body []byte) {
	rc, ok := ctx.Value(rawCaptureKey{}).(*rawCapture)
	if !ok {
		return
	}
	if u, err := url.Parse(reqURL); err != nil || u.Path != rc.path {
		return
	}
	rc.mu.Lock()
	rc.body = body
	rc.mu.Unlock()
}

type pugcAlbum struct {
	Count    int
	Status   model.SeriesStatus
	Episodes []model.Episode
}

// albumDetail lists the videos of the 合集 albumID.
func albumDetail(ctx context.Context, sc *sdk.Client, albumID string) (pugcAlbum, error) {
	ctx, rc := withRawCapture(ctx, albumDetailPath)
	if _, err := sc.GetAlbum(ctx, albumID, sdk.AlbumOptions{}); err != nil {
		return pugcAlbum{}, err
	}
	return parsePUGCAlbum(rc.bytes(), albumID)
}

func parsePUGCAlbum(raw []byte, albumID string) (pugcAlbum, error) {
	var env struct {
		Data struct {
			Album json.RawMessage `json:"album_data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return pugcAlbum{}, fmt.Errorf("hg: album %s: %w", albumID, err)
	}
	body := env.Data.Album
	var encoded string
	if json.Unmarshal(body, &encoded) == nil {
		body = json.RawMessage(encoded)
	}
	var album struct {
		Title  string `json:"title"`
		Count  int    `json:"episode_cnt"`
		Status int    `json:"series_status"`
		Videos []struct {
			ID          string          `json:"series_id_str"`
			Num         json.RawMessage `json:"series_id"`
			Title       string          `json:"series_title"`
			Cover       string          `json:"series_cover"`
			Duration    int64           `json:"duration"`
			ContentType int             `json:"content_type"`
			List        []struct {
				Index    int  `json:"vid_index"`
				Vertical bool `json:"vertical"`
			} `json:"video_list"`
		} `json:"video_detail_list"`
	}
	if len(body) == 0 || json.Unmarshal(body, &album) != nil {
		return pugcAlbum{}, fmt.Errorf("hg: album %s: no album_data", albumID)
	}
	out := pugcAlbum{Status: model.SeriesStatus(album.Status)}
	for i, v := range album.Videos {
		id := strings.TrimSpace(v.ID)
		if id == "" {
			id = parseRawID(v.Num)
		}
		if id == "" || id == "0" {
			continue
		}
		ep := model.Episode{
			ID:          id,
			SeriesID:    albumID,
			Number:      i + 1,
			Title:       albumEpisodeTitle(album.Title, v.Title),
			Duration:    time.Duration(v.Duration) * time.Second,
			Playable:    true,
			CoverURL:    v.Cover,
			ContentType: model.ContentType(ContentTypePUGC),
		}
		if v.ContentType > 0 {
			ep.ContentType = model.ContentType(v.ContentType)
		}
		if len(v.List) > 0 {
			ep.Vertical = v.List[0].Vertical
			if v.List[0].Index > 0 {
				ep.Number = v.List[0].Index
			}
		}
		out.Episodes = append(out.Episodes, ep)
	}
	out.Count = max(album.Count, len(out.Episodes))
	return out, nil
}

// albumEpisodeTitle drops the album title each video repeats
// (「我在大明有金手指：任意门 第01集」 is 第01集).
func albumEpisodeTitle(album, video string) string {
	video = strings.TrimSpace(video)
	if album = strings.TrimSpace(album); album != "" {
		if rest := strings.TrimSpace(strings.TrimPrefix(video, album)); rest != "" {
			return rest
		}
	}
	return video
}

// settleAlbum gives a 合集 whose detail answered 全0集 its count and status
// from album_detail. A failed album answer leaves the detail as it was.
func settleAlbum(ctx context.Context, sc *sdk.Client, m *model.Series) {
	if m == nil || int(m.ContentType) != ContentTypeAlbum || m.EpisodeCount > 0 {
		return
	}
	album, err := albumDetail(ctx, sc, m.ID)
	if err != nil || album.Count == 0 {
		return
	}
	m.EpisodeCount = album.Count
	m.Status = album.Status
}

// searchAlbums reads the 合集 cards of a search answer, in answer order, with
// the series ids of the other cards around them so the albums keep their
// rank.
func searchAlbums(raw []byte) []searchCard {
	var env struct {
		Tabs []struct {
			Data []struct {
				Videos json.RawMessage `json:"video_data"`
			} `json:"data"`
		} `json:"search_tabs"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	type albumInfo struct {
		ID     string          `json:"album_id_str"`
		Num    json.RawMessage `json:"album_id"`
		Title  string          `json:"title"`
		Intro  string          `json:"intro"`
		Cover  string          `json:"cover"`
		Count  int             `json:"episode_cnt"`
		Status int             `json:"series_status"`
	}
	type video struct {
		SeriesID    json.RawMessage `json:"series_id"`
		ContentType int             `json:"content_type"`
		Album       *albumInfo      `json:"album_info"`
	}
	var out []searchCard
	hasAlbum := false
	for _, tab := range env.Tabs {
		for _, row := range tab.Data {
			var videos []video
			if json.Unmarshal(row.Videos, &videos) != nil {
				var one video
				if json.Unmarshal(row.Videos, &one) != nil {
					continue
				}
				videos = []video{one}
			}
			for _, v := range videos {
				card := searchCard{ID: parseRawID(v.SeriesID)}
				if a := v.Album; a != nil && v.ContentType == ContentTypeAlbum {
					id := strings.TrimSpace(a.ID)
					if id == "" {
						id = parseRawID(a.Num)
					}
					title := strings.TrimSpace(a.Title)
					if id == "" || id == "0" || title == "" {
						continue
					}
					status := formatSeriesStatus(model.SeriesStatus(a.Status), a.Count)
					card = searchCard{ID: id, Album: &Series{
						ID: id, Title: title, CoverURL: a.Cover, Abstract: a.Intro,
						EpisodeCount: a.Count, StatusText: status, ContentType: ContentTypeAlbum,
					}}
					hasAlbum = true
				}
				if card.ID != "" {
					out = append(out, card)
				}
			}
		}
	}
	if !hasAlbum {
		return nil
	}
	return out
}

type searchCard struct {
	ID    string
	Album *Series
}

// withSearchAlbums puts the albums of cards among items at their rank: each
// album goes before the first item ranked after it.
func withSearchAlbums(items []Series, cards []searchCard) []Series {
	if len(cards) == 0 {
		return items
	}
	have := make(map[string]bool, len(items))
	for _, s := range items {
		have[s.ID] = true
	}
	rank := make(map[string]int, len(cards))
	for i, c := range cards {
		if _, ok := rank[c.ID]; !ok {
			rank[c.ID] = i
		}
	}
	out := make([]Series, 0, len(items)+len(cards))
	next := 0
	emitAlbumsBefore := func(limit int) {
		for ; next < limit && next < len(cards); next++ {
			if a := cards[next].Album; a != nil && !have[a.ID] {
				have[a.ID] = true
				out = append(out, *a)
			}
		}
	}
	for _, s := range items {
		if r, ok := rank[s.ID]; ok {
			emitAlbumsBefore(r)
		}
		out = append(out, s)
	}
	emitAlbumsBefore(len(cards))
	return out
}
