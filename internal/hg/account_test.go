package hg

import (
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func signedIn(t *testing.T) (*AccountService, *accountFixture) {
	t.Helper()
	s, f := newTestAccount(t)
	s.session = &accountSession{Cookie: "sessionid=abc", Token: "tt", Account: Account{BizUserID: "7001"}}
	return s, f
}

// readGzipJSON checks the wire format of an account write and decodes it.
func readGzipJSON(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	wire, _ := io.ReadAll(r.Body)
	sum := md5.Sum(wire)
	if r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("x-ss-stub") != strings.ToUpper(hex.EncodeToString(sum[:])) {
		t.Errorf("write headers: encoding=%q stub=%q", r.Header.Get("Content-Encoding"), r.Header.Get("x-ss-stub"))
	}
	zr, err := gzip.NewReader(strings.NewReader(string(wire)))
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	dec := json.NewDecoder(zr)
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCloudHistoryPagesWhenServerIgnoresLimit(t *testing.T) {
	s, f := signedIn(t)
	rows := []any{
		map[string]any{"book_id_str": "7300000000000000001", "book_name": "甲", "vid": 7400000000000000001, "vid_index": 12, "current_play_position": 61000, "duration": 90000, "episode_cnt": 80, "read_timestamp_ms": 1764000000123},
		map[string]any{"book_id": "7300000000000000002", "chapter_index": 3, "read_timestamp_ms": 1764000000},
		map[string]any{"book_id": "not-a-number"},
	}
	f.handle("/reading/bookapi/read_history/list/v", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "sessionid=abc" || r.Header.Get("x-tt-token") != "tt" {
			t.Errorf("credentials missing: %q", r.Header.Get("Cookie"))
		}
		q := r.URL.Query()
		if q.Get("book_type") != "2" {
			t.Errorf("book_type = %q", q.Get("book_type"))
		}
		// The first page must ask fresh: is_first_load=false answers from a
		// stale cache that misses what the phone watched.
		if first := q.Get("offset") == "0"; q.Get("is_first_load") != strconv.FormatBool(first) {
			t.Errorf("offset %s: is_first_load = %q", q.Get("offset"), q.Get("is_first_load"))
		}
		if q.Get("offset") == "0" {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"data_list": rows}})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"data_list": []any{}}})
	})
	page, err := s.CloudHistory(context.Background(), BookTypeSeries, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.NextOffset != 3 || !page.HasMore || len(page.Items) != 2 {
		t.Fatalf("first page = next %d more %v items %d", page.NextOffset, page.HasMore, len(page.Items))
	}
	a, b := page.Items[0], page.Items[1]
	if a.EpisodeID != "7400000000000000001" || a.EpisodeIndex != 12 || a.Position != 61*time.Second || a.Duration != 90*time.Second || a.EpisodeCount != 80 || a.Series.Title != "甲" {
		t.Fatalf("item a = %+v", a)
	}
	if a.UpdatedAt.UnixMilli() != 1764000000123 || b.UpdatedAt.Unix() != 1764000000 || b.EpisodeIndex != 3 || b.EpisodeID != "" {
		t.Fatalf("timestamps/index: a=%v b=%+v", a.UpdatedAt, b)
	}
	next, err := s.CloudHistory(context.Background(), BookTypeSeries, page.NextOffset, 2)
	if err != nil || next.HasMore || len(next.Items) != 0 {
		t.Fatalf("second page = %+v, %v", next, err)
	}
}

// A single video (漫剧 push) is listed under book_type=4 at vid_index 0;
// it resumes as episode 1 of 1.
func TestCloudHistoryReadsSingleVideos(t *testing.T) {
	s, f := signedIn(t)
	f.handle("/reading/bookapi/read_history/list/v", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("book_type") != "4" {
			t.Errorf("book_type = %q", r.URL.Query().Get("book_type"))
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{
			map[string]any{"book_id_str": "7300000000000000011", "book_name": "单集", "thumb_url": "https://p.example/s.jpg", "vid_index": 0,
				"current_play_position": 42000, "read_timestamp_ms": 1764000000500, "book_type": 4},
		}}})
	})
	page, err := s.CloudHistory(context.Background(), BookTypeSingle, 0, 100)
	if err != nil || page.HasMore || len(page.Items) != 1 {
		t.Fatalf("page = %+v, %v", page, err)
	}
	p := page.Items[0]
	if p.BookType != BookTypeSingle || p.EpisodeIndex != 1 || p.EpisodeCount != 1 || p.Position != 42*time.Second || p.Series.Title != "单集" {
		t.Fatalf("single video = %+v", p)
	}
}

func TestUploadCloudProgressGzipAndCooldown(t *testing.T) {
	s, f := signedIn(t)
	var last, lastProgress map[string]any
	reply := map[string]any{"code": 0, "data": map[string]any{}}
	progressReply := map[string]any{"code": 0}
	f.handle("/reading/bookapi/read_history/update/v", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		last = readGzipJSON(t, r)
		writeJSON(w, reply)
	})
	f.handle("/reading/bookapi/read_progress/upload/v1/", func(w http.ResponseWriter, r *http.Request) {
		lastProgress = readGzipJSON(t, r)
		writeJSON(w, progressReply)
	})
	p := CloudProgress{
		Series:       Series{ID: "7300000000000000001", Title: "甲", CoverURL: "https://p.example/c.jpg"},
		EpisodeID:    "7400000000000000009",
		EpisodeIndex: 9,
		Position:     12500 * time.Millisecond,
		Duration:     time.Minute,
		EpisodeCount: 80,
	}
	if err := s.UploadCloudProgress(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	item := last["update_datas"].([]any)[0].(map[string]any)
	want := map[string]string{"book_id": "7300000000000000001", "book_id_str": "7300000000000000001", "book_type": "2", "vid": "7400000000000000009",
		"vid_index": "9", "chapter_index": "9", "current_play_position": "12500", "duration": "60000", "episode_cnt": "80", "genre_type": "2150", "book_name": "甲"}
	for k, v := range want {
		if got := strings.TrimSpace(jsonText(item[k])); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	// The same position also goes to the progress list the phone resumes from.
	book := lastProgress["books"].([]any)[0].(map[string]any)
	wantBook := map[string]string{"book_id": "7300000000000000001", "item_id": "7400000000000000009", "vid_index": "9", "current_play_time": "12500",
		"current_total_time": "60000", "episode_count": "80", "book_type": "2", "progress_rate": "0.2083", "player_cumulative_total_duration": "12500",
		"is_listen_mode": "false", "effective_consumption_status": "1"}
	for k, v := range wantBook {
		if got := jsonText(book[k]); got != v {
			t.Errorf("progress %s = %q, want %q", k, got, v)
		}
	}
	if jsonText(item["is_listen_mode"]) != "false" || jsonText(item["effective_consumption_status"]) != "1" {
		t.Errorf("history item flags = %v", item)
	}
	if jsonText(lastProgress["write_mode"]) != "1" || jsonText(book["read_timestamp_ms"]) != jsonText(item["read_timestamp_ms"]) {
		t.Errorf("progress body = %v", lastProgress)
	}

	// The progress list refusing does not fail the history write.
	progressReply = map[string]any{"code": 4001, "message": "nope"}
	if err := s.UploadCloudProgress(context.Background(), p); err != nil {
		t.Fatalf("secondary failure surfaced: %v", err)
	}
	// Its code 100 cools both down.
	progressReply = map[string]any{"code": 100, "message": `{"min_ban_time":60}`}
	if err := s.UploadCloudProgress(context.Background(), p); err != nil {
		t.Fatalf("secondary cooldown surfaced: %v", err)
	}
	if err := s.UploadCloudProgress(context.Background(), p); !errors.Is(err, ErrReportCooling) {
		t.Fatalf("after secondary code 100 err = %v", err)
	}
	s.cooldownUntil = time.Time{}

	reply = map[string]any{"code": 100, "message": `{"min_ban_time":120}`}
	if err := s.UploadCloudProgress(context.Background(), p); !errors.Is(err, ErrReportCooling) {
		t.Fatalf("code 100 err = %v", err)
	}
	if wait := time.Until(s.cooldownUntil); wait < 110*time.Second || wait > 121*time.Second {
		t.Fatalf("cooldown = %v, want ~120s", wait)
	}
	before := f.count("/reading/bookapi/read_history/update/v")
	if err := s.UploadCloudProgress(context.Background(), p); !errors.Is(err, ErrReportCooling) {
		t.Fatalf("cooling err = %v", err)
	}
	if f.count("/reading/bookapi/read_history/update/v") != before {
		t.Fatal("upload sent during cooldown")
	}
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return strings.Trim(string(b), `"`)
}

func TestCloudFavoritesReadWriteReadback(t *testing.T) {
	s, f := signedIn(t)
	shelf := []any{map[string]any{"series_id": "7300000000000000001", "series_title": "甲", "collect_time": 1764000000}}
	f.handle("/reading/bookapi/bookshelf/video/info/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"video_shelf_info": shelf}})
	})
	f.handle("/reading/bookapi/bookshelf/video/update/v1/", func(w http.ResponseWriter, r *http.Request) {
		body := readGzipJSON(t, r)
		entry := body["update_bookshelf_video_list"].([]any)[0].(map[string]any)
		if entry["book_id"] != "7300000000000000002" || jsonText(entry["video_shelf_operate_type"]) != "0" || jsonText(entry["book_type"]) != "2" {
			t.Errorf("shelf entry = %v", entry)
		}
		added := map[string]any{"video_data": map[string]any{"series_id": "7300000000000000002", "title": "乙"}, "collect_time": 1764000100000}
		shelf = append([]any{added}, shelf...)
		writeJSON(w, map[string]any{"code": 0})
	})
	favs, err := s.SetCloudFavorite(context.Background(), "7300000000000000002", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(favs) != 2 || favs[0].Series.ID != "7300000000000000002" || favs[0].Series.Title != "乙" {
		t.Fatalf("favorites after add = %+v", favs)
	}

	// The server accepts a removal that never shows on the shelf.
	f.handle("/reading/bookapi/bookshelf/video/update/v1/", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"code": 0}) })
	writes := f.count("/reading/bookapi/bookshelf/video/update/v1/")
	if _, err := s.SetCloudFavorite(context.Background(), "7300000000000000002", false); !errors.Is(err, ErrFavoriteUnconfirmed) {
		t.Fatalf("unconfirmed removal err = %v", err)
	}
	if got := f.count("/reading/bookapi/bookshelf/video/update/v1/") - writes; got != 1 {
		t.Fatalf("removal written %d times, want once", got)
	}
}

func TestCloudFavoritesFallbackHydratesTitles(t *testing.T) {
	s, f := signedIn(t)
	f.handle("/reading/bookapi/bookshelf/video/info/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 4001, "message": "gone"})
	})
	f.handle("/reading/bookapi/bookshelf/video/list/v", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"video_shelf_info": []any{map[string]any{"series_id": "7300000000000000003", "collect_time": 1}}}})
	})
	s.hydrate = func(_ context.Context, ids []string) (map[string]Series, error) {
		return map[string]Series{ids[0]: {ID: ids[0], Title: "丙", CoverURL: "https://p.example/3.jpg", EpisodeCount: 60, ContentType: ContentTypeMotionComic}}, nil
	}
	favs, err := s.CloudFavorites(context.Background())
	if err != nil || len(favs) != 1 || favs[0].Series.Title != "丙" || favs[0].Series.EpisodeCount != 60 || favs[0].Series.ContentType != ContentTypeMotionComic {
		t.Fatalf("favorites = %+v, %v", favs, err)
	}
}

func TestCloudFavoritesContentTypeAndPagination(t *testing.T) {
	s, f := signedIn(t)
	var asked []string
	f.handle("/reading/bookapi/bookshelf/video/info/v1/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		asked = append(asked, q.Get("offset")+"/"+q.Get("count"))
		switch q.Get("offset") {
		case "":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{
				"has_more":    true,
				"next_offset": 2,
				"video_shelf_info": []any{
					map[string]any{
						"series_id":        "7300000000000000101",
						"series_title":     "漫剧甲",
						"series_cover_url": "https://p.example/101.jpg",
						"content_type":     ContentTypeMotionComic,
						"collect_time":     1764000100,
					},
					map[string]any{
						"video_data": map[string]any{
							"series_id":    "7300000000000000102",
							"title":        "短剧乙",
							"cover":        "https://p.example/102.jpg",
							"content_type": ContentTypeShortPlay,
						},
						"modify_time": 1764000300,
					},
				},
			}})
		case "2":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{
				"has_more":    false,
				"next_offset": 3,
				"video_shelf_info": []any{
					// Duplicate from page 1 should be collapsed.
					map[string]any{"series_id": "7300000000000000101", "series_title": "漫剧甲", "collect_time": 1764000100},
					// Missing title/cover/content_type is hydrated via fillSeries.
					map[string]any{"series_id": "7300000000000000103", "collect_time": 1764000200},
				},
			}})
		default:
			t.Errorf("unexpected offset %q", q.Get("offset"))
		}
	})
	s.hydrate = func(_ context.Context, ids []string) (map[string]Series, error) {
		return map[string]Series{
			"7300000000000000103": {ID: "7300000000000000103", Title: "漫剧丙", CoverURL: "https://p.example/103.jpg", EpisodeCount: 48, ContentType: ContentTypeMotionComic},
		}, nil
	}

	favs, err := s.CloudFavorites(context.Background())
	if err != nil {
		t.Fatalf("CloudFavorites: %v", err)
	}
	if !slices.Equal(asked, []string{"/", "2/100"}) {
		t.Fatalf("pages asked = %v, want [\"/\" \"2/100\"]", asked)
	}
	if len(favs) != 3 {
		t.Fatalf("len(favs) = %d, want 3: %+v", len(favs), favs)
	}
	// Neither a later modification nor a timestamp on page two changes the phone's order.
	if favs[0].Series.ID != "7300000000000000101" || favs[0].Series.ContentType != ContentTypeMotionComic ||
		favs[1].Series.ID != "7300000000000000102" || favs[1].Series.ContentType != ContentTypeShortPlay ||
		favs[2].Series.ID != "7300000000000000103" || favs[2].Series.Title != "漫剧丙" || favs[2].Series.ContentType != ContentTypeMotionComic {
		t.Fatalf("phone shelf after pagination and hydration = %+v", favs)
	}

	// Fallback video/list/v returning code: 0, data: null is treated cleanly as empty.
	f.handle("/reading/bookapi/bookshelf/video/info/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": nil})
	})
	f.handle("/reading/bookapi/bookshelf/video/list/v", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": nil})
	})
	empty, err := s.CloudFavorites(context.Background())
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty fallback = %+v, err=%v", empty, err)
	}
}

func TestCloudReservationsKeepUpcomingItemsOffPlayback(t *testing.T) {
	s, f := signedIn(t)
	f.handle("/reading/user/subscribe/list/v0/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tab_type") != "13" {
			t.Errorf("tab_type = %q", r.URL.Query().Get("tab_type"))
		}
		if r.URL.Query().Get("is_online") == "true" {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"subscribe_items": []any{
				map[string]any{"subscribe_data": map[string]any{"series_id": "7300000000000000005", "title": "已上线甲"}},
			}}})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"subscribe_items": []any{
			map[string]any{"item_id": "7500000000000000001", "name": "待上线乙", "item_desc": "简介", "cover": "https://p.example/r.jpg", "expected_rec_text": "12月8日上线", "schedule_publish_time": 1765152000},
			map[string]any{"subscribe_data": map[string]any{"series_id": "7300000000000000006", "title": "待上线丙"}},
			map[string]any{"item_id": "7500000000000000002", "name": "错类", "is_online": true},
		}}})
	})
	s.hydrate = func(_ context.Context, ids []string) (map[string]Series, error) {
		return map[string]Series{"7300000000000000005": {EpisodeCount: 72}}, nil
	}
	online, err := s.CloudReservations(context.Background(), true)
	if err != nil || len(online) != 1 || !online[0].Playable || online[0].Series.EpisodeCount != 72 || !online[0].Online {
		t.Fatalf("online = %+v, %v", online, err)
	}
	upcoming, err := s.CloudReservations(context.Background(), false)
	if err != nil || len(upcoming) != 2 {
		t.Fatalf("upcoming = %+v, %v", upcoming, err)
	}
	flat := upcoming[0]
	if flat.Series.ID != "reservation:7500000000000000001" || flat.Playable || flat.PublishText != "12月8日上线" ||
		flat.PublishAt.Unix() != 1765152000 || flat.Series.Abstract != "简介" || !flat.Series.IsUpcoming() {
		t.Fatalf("flat upcoming = %+v", flat)
	}
	if upcoming[1].Series.ID != "7300000000000000006" || !upcoming[1].Playable {
		t.Fatalf("nested upcoming = %+v", upcoming[1])
	}
}

// #344: an account with 35 upcoming and 62 online reservations gets all of
// them, 20 a page, each page sending back the offset and session the last
// one named; a series a later page repeats is listed once.
func TestCloudReservationsReadEveryPage(t *testing.T) {
	s, f := signedIn(t)
	var mu sync.Mutex
	asked := map[string][]string{}
	f.handle("/reading/user/subscribe/list/v0/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		online := q.Get("is_online") == "true"
		total, base := 35, 7300000000000000000
		if online {
			total, base = 62, 7400000000000000000
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		mu.Lock()
		asked[q.Get("is_online")] = append(asked[q.Get("is_online")], q.Get("offset")+"/"+q.Get("session_id"))
		mu.Unlock()
		var rows []any
		for i := offset; i < min(offset+20, total); i++ {
			rows = append(rows, map[string]any{"subscribe_data": map[string]any{"series_id": strconv.Itoa(base + i), "title": fmt.Sprintf("剧%d", i), "episode_cnt": 80}})
		}
		if offset == 20 { // the server repeats the last item of page one
			rows = append(rows, map[string]any{"subscribe_data": map[string]any{"series_id": strconv.Itoa(base + 19), "title": "剧19", "episode_cnt": 80}})
		}
		next := min(offset+20, total)
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{
			"subscribe_items": rows, "has_more": next < total, "next_offset": next, "session_id": "sess-" + q.Get("is_online"),
			"offline_total_count": 35, "online_total_count": 62,
		}})
	})
	for _, c := range []struct {
		online bool
		want   int
		pages  []string
	}{
		{false, 35, []string{"0/", "20/sess-false"}},
		{true, 62, []string{"0/", "20/sess-true", "40/sess-true", "60/sess-true"}},
	} {
		got, err := s.CloudReservations(context.Background(), c.online)
		if err != nil || len(got) != c.want {
			t.Fatalf("online=%v: %d reservations, %v; want %d", c.online, len(got), err, c.want)
		}
		if last := got[len(got)-1].Series.Title; last != fmt.Sprintf("剧%d", c.want-1) {
			t.Fatalf("online=%v: last = %q", c.online, last)
		}
		if p := asked[strconv.FormatBool(c.online)]; !slices.Equal(p, c.pages) {
			t.Fatalf("online=%v: pages asked %v, want %v", c.online, p, c.pages)
		}
	}
}

func TestCloudReserveSendsNumericItem(t *testing.T) {
	s, f := signedIn(t)
	f.handle("/reading/bookapi/search/uncover_subscribe/v1/", func(w http.ResponseWriter, r *http.Request) {
		body := readGzipJSON(t, r)
		if jsonText(body["item_id"]) != "7300000000000000007" || jsonText(body["item_type"]) != "3" || jsonText(body["op_type"]) != "1" {
			t.Errorf("reserve body = %v", body)
		}
		writeJSON(w, map[string]any{"code": 0})
	})
	if err := s.CloudReserve(context.Background(), "7300000000000000007"); err != nil {
		t.Fatal(err)
	}
	if err := s.CloudReserve(context.Background(), "reservation:1"); err == nil {
		t.Fatal("namespaced reservation id accepted")
	}
}

func TestDeleteCloudReservationsWireFormatAndReadback(t *testing.T) {
	s, f := signedIn(t)
	onlineRows := []any{
		map[string]any{"item_id": "9900000000000000001", "subscribe_data": map[string]any{"series_id": "7300000000000000005", "title": "已上线甲"}},
		map[string]any{"item_id": "9900000000000000002", "subscribe_data": map[string]any{"series_id": "7300000000000000006", "title": "已上线乙"}},
	}
	upcomingRows := []any{
		map[string]any{"item_id": "7500000000000000001", "name": "待上线乙", "expected_rec_text": "12月8日上线"},
	}
	f.handle("/reading/user/subscribe/list/v0/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("is_online") == "true" {
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"subscribe_items": onlineRows}})
			return
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"subscribe_items": upcomingRows}})
	})

	// Verify ItemID retains top-level row item_id when it differs from series_id.
	initial, err := s.CloudReservations(context.Background(), true)
	if err != nil || len(initial) != 2 || initial[0].ItemID != "9900000000000000001" {
		t.Fatalf("initial online = %+v, %v", initial, err)
	}

	var lastBody map[string]any
	f.handle("/reading/user/subscribe/delete/v1/", func(w http.ResponseWriter, r *http.Request) {
		lastBody = readGzipJSON(t, r)
		isOnline, _ := lastBody["is_online"].(bool)
		if isOnline {
			onlineRows = onlineRows[1:]
		} else {
			upcomingRows = nil
		}
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"StatusCode": 0, "StatusMessage": ""}})
	})

	// Delete online item using its top-level item_id.
	afterOnline, err := s.DeleteCloudReservations(context.Background(), []string{"9900000000000000001"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterOnline) != 1 || afterOnline[0].Series.ID != "7300000000000000006" {
		t.Fatalf("afterOnline = %+v", afterOnline)
	}
	if jsonText(lastBody["is_online"]) != "true" || jsonText(lastBody["tab_type"]) != "13" || jsonText(lastBody["all_select"]) != "false" {
		t.Fatalf("online delete body = %v", lastBody)
	}
	if ids, _ := lastBody["item_id"].([]any); len(ids) != 1 || ids[0] != "9900000000000000001" {
		t.Fatalf("online delete item_id = %v", lastBody["item_id"])
	}

	// Delete upcoming item with reservation: prefix normalized cleanly.
	afterUpcoming, err := s.DeleteCloudReservations(context.Background(), []string{"reservation:7500000000000000001"}, false)
	if err != nil || len(afterUpcoming) != 0 {
		t.Fatalf("afterUpcoming = %+v, %v", afterUpcoming, err)
	}
	if jsonText(lastBody["is_online"]) != "false" {
		t.Fatalf("upcoming delete body = %v", lastBody)
	}

	// Server del_fail_list returns an error without claiming success.
	f.handle("/reading/user/subscribe/delete/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"del_fail_list": []string{"9900000000000000002"}}})
	})
	if _, err := s.DeleteCloudReservations(context.Background(), []string{"9900000000000000002"}, true); err == nil {
		t.Fatal("expected error on del_fail_list")
	}

	// Server accepts delete but readback still contains item -> ErrReservationDeleteUnconfirmed.
	f.handle("/reading/user/subscribe/delete/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"StatusCode": 0}})
	})
	if _, err := s.DeleteCloudReservations(context.Background(), []string{"9900000000000000002"}, true); !errors.Is(err, ErrReservationDeleteUnconfirmed) {
		t.Fatalf("unconfirmed delete err = %v, want ErrReservationDeleteUnconfirmed", err)
	}

	// Rejects non-numeric / empty IDs before calling server.
	if _, err := s.DeleteCloudReservations(context.Background(), []string{"", "abc", "0"}, true); err == nil {
		t.Fatal("expected error for invalid reservation ids")
	}
}

func TestReadCloudHistoryIncludesAlbumAndMapsContentType(t *testing.T) {
	if got := BookTypeForContent(ContentTypeAlbum); got != BookTypeAlbum {
		t.Fatalf("BookTypeForContent(ContentTypeAlbum) = %d, want %d", got, BookTypeAlbum)
	}
	s, f := signedIn(t)
	var askedTypes []string
	f.handle("/reading/bookapi/read_history/list/v", func(w http.ResponseWriter, r *http.Request) {
		bt := r.URL.Query().Get("book_type")
		askedTypes = append(askedTypes, bt)
		switch bt {
		case "2":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{
				map[string]any{"book_id_str": "7300000000000000010", "book_name": "短剧", "vid_index": 2, "read_timestamp_ms": 1764000001000, "book_type": 2},
			}}})
		case "3":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{
				map[string]any{"book_id_str": "7300000000000000011", "book_name": "专辑剧", "vid_index": 5, "read_timestamp_ms": 1764000002000, "book_type": 3},
			}}})
		default:
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{}}})
		}
	})
	items, err := ReadCloudHistory(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Series.ID != "7300000000000000011" || items[1].Series.ID != "7300000000000000010" {
		t.Fatalf("ReadCloudHistory = %+v", items)
	}
	if !slices.Equal(askedTypes, []string{"2", "3", "4"}) {
		t.Fatalf("asked book_types = %v, want [2 3 4]", askedTypes)
	}
}

func TestReadCloudHistoryDeduplicatesEqualTimestampAndFallsBackFields(t *testing.T) {
	s, f := signedIn(t)
	const (
		seriesID = "7703120312447028248"
		tsMs     = int64(1764000010000)
	)
	f.handle("/reading/bookapi/read_history/list/v", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("book_type") {
		case "2":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{
				map[string]any{
					"book_id_str":           seriesID,
					"book_name":             "天道余途：苍途问道4",
					"thumb_url":             "https://c.example/s4.jpg",
					"episode_cnt":           999,
					"vid":                   "0",
					"item_id_str":           "ep-281",
					"vid_index":             281,
					"current_play_position": 37000,
					"read_timestamp_ms":     0,
					"update_timestamp_ms":   tsMs,
					"book_type":             2,
				},
				map[string]any{
					"book_id_str":         "7703120312447028249",
					"book_name":           "保留阅读时间",
					"vid_index":           12,
					"read_timestamp_ms":   tsMs,
					"update_timestamp_ms": tsMs + 60_000,
					"book_type":           2,
				},
			}}})
		case "3":
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{
				map[string]any{
					"book_id_str":           seriesID,
					"item_id_str":           "ep-319",
					"vid_index":             319,
					"current_play_position": 12000,
					"read_timestamp_ms":     tsMs,
					"book_type":             3,
				},
			}}})
		default:
			writeJSON(w, map[string]any{"code": 0, "data": map[string]any{"has_more": false, "data_list": []any{}}})
		}
	})

	items, err := ReadCloudHistory(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2: %+v", len(items), items)
	}

	var s4, keep CloudProgress
	for _, it := range items {
		switch it.Series.ID {
		case seriesID:
			s4 = it
		case "7703120312447028249":
			keep = it
		}
	}
	if s4.EpisodeIndex != 319 || s4.EpisodeID != "ep-319" || s4.Position != 12*time.Second {
		t.Fatalf("merged s4 progress = %+v, want ep 319 (ep-319) @ 12s", s4)
	}
	if s4.Series.Title != "天道余途：苍途问道4" || s4.Series.CoverURL != "https://c.example/s4.jpg" || s4.EpisodeCount != 999 {
		t.Fatalf("merged s4 metadata lost: %+v", s4)
	}
	if !s4.UpdatedAt.Equal(time.UnixMilli(tsMs)) {
		t.Fatalf("merged s4 UpdatedAt = %v, want %v", s4.UpdatedAt, time.UnixMilli(tsMs))
	}
	if !keep.UpdatedAt.Equal(time.UnixMilli(tsMs)) {
		t.Fatalf("read_timestamp_ms was overridden by update_timestamp_ms: got %v, want %v", keep.UpdatedAt, time.UnixMilli(tsMs))
	}
}
