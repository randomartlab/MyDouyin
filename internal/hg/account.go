package hg

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"douyin/internal/hg/hgsign"
)

const (
	appVersionName      = "7.3.9.32"
	appVersionCode      = "73932"
	appAID              = "8662"
	appName             = "novelread"
	appPackage          = "com.phoenix.read"
	maxAccountBodyBytes = 4 << 20
	reportCooldownMin   = 30 * time.Second
	reportCooldownMax   = 600 * time.Second
	reportCooldownDef   = 90 * time.Second
	hydrateBatchSize    = 20
)

var (
	ErrReportCooling                = errors.New("进度上报过于频繁，正在冷却")
	ErrFavoriteUnconfirmed          = errors.New("收藏暂时未同步，请稍后重试")
	ErrReservationDeleteUnconfirmed = errors.New("预约移除暂时未同步，请稍后重试")
)

// AccountAPIError is a non-zero code from an account endpoint.
type AccountAPIError struct {
	Code    int64
	Message string
}

func (e *AccountAPIError) Error() string {
	return fmt.Sprintf("红果账号接口返回错误（%d）", e.Code)
}

// The account keeps its watch history apart per book type: series are
// BookTypeSeries, long-form albums BookTypeAlbum, and single videos (PUGC 漫剧
// pushes) BookTypeSingle.
const (
	BookTypeSeries = 2
	BookTypeAlbum  = 3
	BookTypeSingle = 4
)

// CloudProgress is one series' watch position in the account. EpisodeIndex
// is 1-based like Episode.Index; a single video is its episode 1.
type CloudProgress struct {
	Series       Series
	EpisodeID    string
	EpisodeIndex int
	Position     time.Duration
	Duration     time.Duration
	UpdatedAt    time.Time
	EpisodeCount int
	BookType     int // 0 means BookTypeSeries
}

type CloudHistoryPage struct {
	Items      []CloudProgress
	NextOffset int
	HasMore    bool
}

type CloudFavorite struct {
	Series      Series
	CollectedAt time.Time
}

// CloudReservation is one account reservation. ItemID is the top-level item_id
// from /reading/user/subscribe/list/ that /reading/user/subscribe/delete/v1/
// expects; when the list omits it (or sends "0"), it falls back to Series.ID.
// An upcoming entry the server lists without a series id gets Series.ID
// "reservation:<item id>" and Playable false; it must never reach a series or
// playback API.
type CloudReservation struct {
	Series      Series
	ItemID      string
	Online      bool
	Playable    bool
	PublishAt   time.Time
	PublishText string
}

var numericID = regexp.MustCompile(`^[0-9]{1,24}$`)

func (sess *accountSession) apply(req *http.Request) {
	if sess.Cookie != "" {
		req.Header.Set("Cookie", sess.Cookie)
	}
	if sess.Token != "" {
		req.Header.Set("x-tt-token", sess.Token)
	}
}

// call signs and sends one account request under the current session. A
// payload is sent as gzipped JSON. Writes are never retried.
func (s *AccountService) call(ctx context.Context, method, path string, params [][2]string, payload any) (map[string]any, error) {
	sess, _ := s.snapshot()
	if sess == nil {
		return nil, ErrNotLoggedIn
	}
	return s.callWith(ctx, sess, method, path, params, payload, nil)
}

// callWith sends one account request under sess; extra are headers an
// endpoint wants besides the app's own, as the 弹幕 ones' Comment-Source.
func (s *AccountService) callWith(ctx context.Context, sess *accountSession, method, path string, params [][2]string, payload any, extra map[string]string) (map[string]any, error) {
	dev, err := s.device(ctx)
	if err != nil {
		return nil, err
	}
	pairs := append(deviceQueryPairs(dev), params...)
	now := s.now().UnixMilli()
	var (
		query   string
		headers map[string]string
		wire    []byte
	)
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		if wire, err = gzipBytes(raw); err != nil {
			return nil, err
		}
		query, headers = hgsign.SignPOST(path, pairs, now, dev.DeviceID, appVersionName, wire, nil)
		headers["Content-Encoding"] = "gzip"
	} else {
		query, headers = hgsign.SignGET(pairs, now, dev.DeviceID, appVersionName, nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.apiBase+path+"?"+query, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	d := dev.Device
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s (Linux; U; Android %s; zh_CN; %s; Build/%s; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)",
		appPackage, appVersionCode, d.OSVersion, d.Model, d.Build))
	req.Header.Set("x-ss-dp", appAID)
	req.Header.Set("lc", "101")
	req.Header.Set("x-reading-request", strconv.FormatInt(now, 10)+"-"+strconv.FormatInt(int64(mrand.Int32()), 10))
	sess.apply(req)
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("红果账号网络请求失败，请稍后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("红果账号请求失败（HTTP %d）", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAccountBodyBytes+1))
	if err != nil {
		return nil, errors.New("红果账号网络请求失败，请稍后重试")
	}
	if len(body) > maxAccountBodyBytes {
		return nil, errors.New("红果账号接口响应过大")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errors.New("红果账号接口返回空响应，请稍后重试")
	}
	obj, err := decodeJSONObject(body)
	if err != nil {
		return nil, errors.New("红果账号接口返回格式异常")
	}
	if code := jsonInt(obj, "code"); code != 0 {
		return obj, &AccountAPIError{Code: code, Message: stringField(obj, "message")}
	}
	return obj, nil
}

// deviceQueryPairs is the app's ordered device query; the order is part of
// the signature.
func deviceQueryPairs(id deviceIdentity) [][2]string {
	d := id.Device
	kind, pad := "phone", "0"
	if d.Pad {
		kind, pad = "pad", "1"
	}
	return [][2]string{
		{"iid", id.InstallID},
		{"device_id", id.DeviceID},
		{"ac", "wifi"},
		{"channel", d.Channel},
		{"aid", appAID},
		{"app_name", appName},
		{"cdid", id.CDID},
		{"version_code", appVersionCode},
		{"version_name", appVersionName},
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"manifest_version_code", appVersionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"update_version_code", appVersionCode},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", kind},
		{"pv_player", appVersionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", pad},
		{"openudid", id.OpenUDID},
	}
}

// fetchProfile reads the account behind sess; a session whose phone number
// never opened the official app has no biz_user_id.
func (s *AccountService) fetchProfile(ctx context.Context, sess *accountSession) (Account, error) {
	obj, err := s.callWith(ctx, sess, http.MethodGet, "/reading/user/info/v1/", nil, nil, nil)
	if err != nil {
		var apiErr *AccountAPIError
		if errors.As(err, &apiErr) || ctx.Err() != nil {
			return Account{}, err
		}
		if obj, err = s.callWith(ctx, sess, http.MethodGet, "/reading/user/info/v", nil, nil, nil); err != nil {
			return Account{}, err
		}
	}
	data := mapField(obj, "data")
	if data == nil || data["is_login"] == false {
		return Account{}, errors.New("扫码账号暂时无法连接红果账号数据，请重试")
	}
	acc := Account{
		UserID:    firstNonEmpty(stringField(data, "user_id"), stringField(data, "user_id_str"), stringField(data, "uid")),
		BizUserID: stringField(data, "biz_user_id"),
		Name:      firstNonEmpty(stringField(data, "user_name"), stringField(data, "name")),
		AvatarURL: firstNonEmpty(stringField(data, "avatar_url"), stringField(data, "avatar")),
	}
	if acc.UserID == "0" {
		acc.UserID = ""
	}
	if acc.BizUserID == "" || acc.BizUserID == "0" {
		if acc.UserID != "" {
			return Account{}, ErrAccountNotProvisioned
		}
		return Account{}, errors.New("扫码账号暂时无法连接红果账号数据，请重试")
	}
	return acc, nil
}

// AccountProfile rereads the signed-in account and refreshes the saved name
// and avatar.
func (s *AccountService) AccountProfile(ctx context.Context) (Account, error) {
	sess, gen := s.snapshot()
	if sess == nil {
		return Account{}, ErrNotLoggedIn
	}
	acc, err := s.fetchProfile(ctx, sess)
	if err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen == gen && s.session != nil && s.session.Account != acc {
		s.session.Account = acc
		_ = writeSessionFile(s.sessionPath, s.session)
	}
	return acc, nil
}

// CloudHistory reads one page of the account's watch history of one book
// type. The server may ignore limit, so the next offset counts what it
// actually returned. The first page must say is_first_load=true: otherwise
// the server answers from a stale cache that misses what the phone watched.
func (s *AccountService) CloudHistory(ctx context.Context, bookType, offset, limit int) (CloudHistoryPage, error) {
	obj, err := s.call(ctx, http.MethodGet, "/reading/bookapi/read_history/list/v", [][2]string{
		{"book_type", strconv.Itoa(bookType)},
		{"offset", strconv.Itoa(offset)},
		{"limit", strconv.Itoa(limit)},
		{"query_soft_deleted", "false"},
		{"is_first_load", strconv.FormatBool(offset == 0)},
		{"last_min_read_timestamp_ms", "0"},
		{"full_field", "false"},
	}, nil)
	if err != nil {
		return CloudHistoryPage{}, err
	}
	data := mapField(obj, "data")
	if data == nil {
		return CloudHistoryPage{}, errors.New("云端历史数据格式已变化")
	}
	raw := jsonArr(data, "data_list")
	page := CloudHistoryPage{NextOffset: offset + len(raw)}
	if next := int(jsonInt(data, "next_offset")); next > offset {
		page.NextOffset = next
	}
	total := int(jsonInt(data, "total"))
	page.HasMore = len(raw) > 0 && (total == 0 || page.NextOffset < total)
	if more, ok := data["has_more"].(bool); ok {
		page.HasMore = more && len(raw) > 0
	}
	for _, row := range raw {
		if p, ok := parseCloudProgress(row); ok {
			page.Items = append(page.Items, p)
		}
	}
	return page, nil
}

func parseCloudProgress(row map[string]any) (CloudProgress, bool) {
	id := firstNonEmpty(stringField(row, "book_id_str"), stringField(row, "book_id"), stringField(row, "series_id"))
	if !numericID.MatchString(id) {
		return CloudProgress{}, false
	}
	idx := int(jsonInt(row, "vid_index"))
	if idx <= 0 {
		idx = int(jsonInt(row, "chapter_index"))
	}
	count := int(jsonInt(row, "episode_cnt"))
	bookType := int(jsonInt(row, "book_type"))
	if bookType <= 0 {
		bookType = BookTypeSeries
	}
	if bookType == BookTypeSingle {
		idx, count = max(idx, 1), max(count, 1)
	}
	vid := ""
	for _, key := range []string{"vid", "item_id_str", "item_id"} {
		if v := stringField(row, key); v != "" && v != "0" {
			vid = v
			break
		}
	}
	return CloudProgress{
		Series: Series{
			ID:           id,
			Title:        stringField(row, "book_name"),
			CoverURL:     stringField(row, "thumb_url"),
			EpisodeCount: count,
		},
		EpisodeID:    vid,
		EpisodeIndex: max(idx, 0),
		Position:     time.Duration(max(jsonInt(row, "current_play_position"), 0)) * time.Millisecond,
		Duration:     time.Duration(max(jsonInt(row, "duration"), 0)) * time.Millisecond,
		UpdatedAt: parseTimestamp(firstPositive(
			jsonInt(row, "read_timestamp_ms"),
			jsonInt(row, "update_timestamp_ms"),
			jsonInt(row, "read_timestamp"),
			jsonInt(row, "read_time"),
			jsonInt(row, "last_read_time"),
			jsonInt(row, "update_time"),
			jsonInt(row, "modify_time"),
		)),
		EpisodeCount: count,
		BookType:     bookType,
	}, true
}

// UploadCloudProgress reports the episode being watched to the history list,
// then to the progress list the phone resumes from, which the history write
// does not reach. The second write is best effort. A code 100 answer to
// either starts a cooldown during which uploads are skipped.
func (s *AccountService) UploadCloudProgress(ctx context.Context, p CloudProgress) error {
	if !numericID.MatchString(p.Series.ID) || p.EpisodeIndex < 1 {
		return errors.New("剧集标识不合法")
	}
	s.mu.Lock()
	cooling := s.now().Before(s.cooldownUntil)
	s.mu.Unlock()
	if cooling {
		return ErrReportCooling
	}
	bookID, _ := strconv.ParseInt(p.Series.ID, 10, 64)
	bookType := cmp.Or(p.BookType, BookTypeSeries)
	pos, dur := max(p.Position.Milliseconds(), 0), max(p.Duration.Milliseconds(), 0)
	nowMs := s.now().UnixMilli()
	item := map[string]any{
		"book_id":                      bookID,
		"book_id_str":                  p.Series.ID,
		"book_type":                    bookType,
		"vid_index":                    p.EpisodeIndex,
		"chapter_index":                p.EpisodeIndex,
		"read_timestamp_ms":            nowMs,
		"update_timestamp_ms":          0,
		"current_play_position":        pos,
		"player_accumulate_total_time": pos,
		"duration":                     dur,
		"episode_cnt":                  max(p.EpisodeCount, 0),
		"is_delete":                    false,
		"use_soft_delete":              false,
		"is_listen_mode":               false,
		"effective_consumption_status": 1,
		"genre_type":                   2150,
	}
	if vid, err := strconv.ParseInt(p.EpisodeID, 10, 64); err == nil && vid > 0 {
		item["vid"] = vid
	}
	if t := strings.TrimSpace(p.Series.Title); t != "" {
		item["book_name"] = t
	}
	if c := strings.TrimSpace(p.Series.CoverURL); c != "" {
		item["thumb_url"] = c
	}
	obj, err := s.call(ctx, http.MethodPost, "/reading/bookapi/read_history/update/v", nil, map[string]any{"update_datas": []any{item}})
	var apiErr *AccountAPIError
	if errors.As(err, &apiErr) && apiErr.Code == 100 {
		s.startCooldown(obj, apiErr.Message)
		return ErrReportCooling
	}
	if err != nil {
		return err
	}
	if fails := jsonArr(mapField(obj, "data"), "update_fail_datas"); len(fails) > 0 {
		return errors.New("云端拒绝了这次进度上报")
	}
	if !numericID.MatchString(p.EpisodeID) {
		return nil
	}
	rate := "0"
	if dur > 0 {
		rate = strconv.FormatFloat(min(float64(pos)/float64(dur), 1), 'f', 4, 64)
	}
	obj, err = s.call(ctx, http.MethodPost, "/reading/bookapi/read_progress/upload/v1/", nil, map[string]any{
		"books": []any{map[string]any{
			"book_id":                          p.Series.ID,
			"item_id":                          p.EpisodeID,
			"vid_index":                        p.EpisodeIndex,
			"current_play_time":                pos,
			"current_total_time":               dur,
			"episode_count":                    max(p.EpisodeCount, 0),
			"read_timestamp_ms":                nowMs,
			"book_type":                        bookType,
			"progress_rate":                    rate,
			"player_cumulative_total_duration": pos,
			"is_listen_mode":                   false,
			"effective_consumption_status":     1,
		}},
		"write_mode": 1,
	})
	if errors.As(err, &apiErr) && apiErr.Code == 100 {
		s.startCooldown(obj, apiErr.Message)
	} else if err != nil {
		log.Printf("hongguo: read_progress/upload failed for series %s ep %d: %v", p.Series.ID, p.EpisodeIndex, err)
	}
	return nil
}

var minBanTime = regexp.MustCompile(`"?min_ban_time"?\s*[:=]\s*(\d+)`)

func (s *AccountService) startCooldown(obj map[string]any, message string) {
	wait := reportCooldownDef
	secs := jsonInt(mapField(obj, "data"), "min_ban_time")
	if secs <= 0 {
		if m := minBanTime.FindStringSubmatch(message); m != nil {
			secs, _ = strconv.ParseInt(m[1], 10, 64)
		}
	}
	if secs > 0 {
		wait = min(max(time.Duration(secs)*time.Second, reportCooldownMin), reportCooldownMax)
	}
	s.mu.Lock()
	if until := s.now().Add(wait); until.After(s.cooldownUntil) {
		s.cooldownUntil = until
	}
	s.mu.Unlock()
}

// ReportCooldownRemaining returns how long UploadCloudProgress remains in
// rate-limit cooldown, or 0 when uploads may proceed.
func (s *AccountService) ReportCooldownRemaining() time.Duration {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rem := s.cooldownUntil.Sub(s.now()); rem > 0 {
		return rem
	}
	return 0
}

// cloudFavoritePages bounds how many pages CloudFavorites fetches from
// /reading/bookapi/bookshelf/video/info/v1/.
const cloudFavoritePages = 20

// CloudFavorites keeps the phone's shelf order across pages. CollectedAt is
// the entry's collect_time, zero without one: modify_time changes as the
// series is watched, and is no collection time (#841).
func (s *AccountService) CloudFavorites(ctx context.Context) ([]CloudFavorite, error) {
	obj, err := s.call(ctx, http.MethodGet, "/reading/bookapi/bookshelf/video/info/v1/", nil, nil)
	var favs []CloudFavorite
	if err == nil {
		favs, err = parseCloudFavorites(obj)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if obj, err = s.call(ctx, http.MethodGet, "/reading/bookapi/bookshelf/video/list/v", nil, nil); err != nil {
			return nil, err
		}
		if raw, present := obj["data"]; !present || raw == nil {
			return nil, nil
		}
		if favs, err = parseCloudFavorites(obj); err != nil {
			return nil, err
		}
	} else {
		seen := make(map[string]bool, len(favs))
		for _, f := range favs {
			seen[f.Series.ID] = true
		}
		offset := 0
		for page := 1; page < cloudFavoritePages; page++ {
			data := mapField(obj, "data")
			more, _ := data["has_more"].(bool)
			next := int(jsonInt(data, "next_offset"))
			if !more || next <= offset || len(jsonArr(data, "video_shelf_info")) == 0 {
				break
			}
			offset = next
			nextObj, nextErr := s.call(ctx, http.MethodGet, "/reading/bookapi/bookshelf/video/info/v1/", [][2]string{
				{"offset", strconv.Itoa(offset)},
				{"count", "100"},
			}, nil)
			if nextErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				break
			}
			obj = nextObj
			if raw, present := obj["data"]; !present || raw == nil {
				break
			}
			pageFavs, parseErr := parseCloudFavorites(obj)
			if parseErr != nil || len(pageFavs) == 0 {
				break
			}
			for _, f := range pageFavs {
				if !seen[f.Series.ID] {
					seen[f.Series.ID] = true
					favs = append(favs, f)
				}
			}
		}
	}
	var missing []string
	for _, f := range favs {
		if f.Series.Title == "" || f.Series.CoverURL == "" {
			missing = append(missing, f.Series.ID)
		}
	}
	if meta := s.hydrateBestEffort(ctx, missing); len(meta) > 0 {
		for i := range favs {
			if m, ok := meta[favs[i].Series.ID]; ok {
				favs[i].Series = fillSeries(favs[i].Series, m)
			}
		}
	}
	return favs, nil
}

func parseCloudFavorites(obj map[string]any) ([]CloudFavorite, error) {
	data := mapField(obj, "data")
	if data == nil {
		return nil, errors.New("账户收藏数据格式已变化")
	}
	shelf, present := data["video_shelf_info"]
	if !present {
		return nil, errors.New("账户收藏列表格式已变化")
	}
	if shelf != nil {
		if _, ok := shelf.([]any); !ok {
			return nil, errors.New("账户收藏列表格式已变化")
		}
	}
	rows := jsonArr(data, "video_shelf_info")
	var out []CloudFavorite
	seen := map[string]bool{}
	for _, row := range rows {
		video := mapField(row, "video_data")
		if video == nil {
			video = row
		}
		id := firstNonEmpty(stringField(video, "series_id"), stringField(row, "series_id"), stringField(row, "book_id"))
		if !numericID.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		count := int(firstPositive(jsonInt(video, "episode_cnt"), jsonInt(video, "episode_count"), jsonInt(row, "episode_cnt")))
		out = append(out, CloudFavorite{
			Series: Series{
				ID:           id,
				Title:        firstNonEmpty(stringField(row, "series_title"), stringField(video, "title"), stringField(row, "book_name")),
				CoverURL:     firstNonEmpty(stringField(row, "series_cover_url"), stringField(video, "cover"), stringField(video, "cover_url"), stringField(video, "thumb_url"), stringField(row, "thumb_url")),
				Abstract:     firstNonEmpty(stringField(row, "series_intro"), stringField(video, "video_desc"), stringField(row, "abstract")),
				EpisodeCount: count,
				ContentType:  int(firstPositive(jsonInt(row, "content_type"), jsonInt(video, "content_type"))),
			},
			CollectedAt: parseTimestamp(jsonInt(row, "collect_time")),
		})
	}
	if len(rows) > 0 && len(out) == 0 {
		return nil, errors.New("账户收藏条目格式已变化")
	}
	return out, nil
}

// SetCloudFavorite adds or removes one series on the account's video shelf,
// then reads the shelf back; only a shelf that shows the change counts. The
// write itself is sent once.
func (s *AccountService) SetCloudFavorite(ctx context.Context, seriesID string, add bool) ([]CloudFavorite, error) {
	if !numericID.MatchString(seriesID) {
		return nil, errors.New("剧集标识不合法")
	}
	op := 0
	if !add {
		op = 1
	}
	entry := map[string]any{
		"book_id":                  seriesID,
		"book_type":                2,
		"modify_time":              s.now().UnixMilli(),
		"video_shelf_operate_type": op,
	}
	if !add {
		entry["group_name"] = ""
	}
	_, writeErr := s.call(ctx, http.MethodPost, "/reading/bookapi/bookshelf/video/update/v1/", nil, map[string]any{
		"is_cancelled":                false,
		"update_bookshelf_video_list": []any{entry},
	})
	if errors.Is(writeErr, ErrNotLoggedIn) {
		return nil, writeErr
	}
	for _, d := range s.readbackDelays {
		if d > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(d):
			}
		}
		favs, err := s.CloudFavorites(ctx)
		if err != nil {
			continue
		}
		has := slices.ContainsFunc(favs, func(f CloudFavorite) bool { return f.Series.ID == seriesID })
		if has == add {
			return favs, nil
		}
	}
	if writeErr != nil {
		return nil, writeErr
	}
	return nil, ErrFavoriteUnconfirmed
}

// reservationPages bounds how many pages of 20 CloudReservations reads of
// one list: 1000 reservations.
const reservationPages = 50

// CloudReservations reads all of the account's online or upcoming
// reservations. The list answers 20 a page with has_more, next_offset and a
// session_id the next page sends back (#344), as the 上新 calendar on the
// same endpoint does.
func (s *AccountService) CloudReservations(ctx context.Context, online bool) ([]CloudReservation, error) {
	var items []CloudReservation
	seen := map[string]bool{}
	offset, session := 0, ""
	for range reservationPages {
		params := [][2]string{
			{"offset", strconv.Itoa(offset)},
			{"limit", "20"},
			{"is_online", strconv.FormatBool(online)},
			{"tab_type", "13"},
			{"subscribe_order_type", "0"},
			{"swipe_type", "0"},
			{"need_calendar_schema", "false"},
			{"subscribe_offset", "0"},
		}
		if session != "" {
			params = append(params, [2]string{"session_id", session})
		}
		obj, err := s.call(ctx, http.MethodGet, "/reading/user/subscribe/list/v0/", params, nil)
		if err != nil {
			return nil, err
		}
		page, err := parseCloudReservations(obj, online)
		if err != nil {
			return nil, err
		}
		for _, r := range page {
			if !seen[r.Series.ID] {
				seen[r.Series.ID] = true
				items = append(items, r)
			}
		}
		data := mapField(obj, "data")
		next := int(jsonInt(data, "next_offset"))
		if more, _ := data["has_more"].(bool); !more || len(jsonArr(data, "subscribe_items")) == 0 || next <= offset {
			break
		}
		offset, session = next, firstNonEmpty(stringField(data, "session_id"), session)
	}
	if !online {
		return items, nil
	}
	var missing []string
	for _, r := range items {
		if r.Playable && r.Series.EpisodeCount == 0 {
			missing = append(missing, r.Series.ID)
		}
	}
	if meta := s.hydrateBestEffort(ctx, missing); len(meta) > 0 {
		for i := range items {
			if m, ok := meta[items[i].Series.ID]; ok {
				items[i].Series = fillSeries(items[i].Series, m)
			}
		}
	}
	return items, nil
}

func parseCloudReservations(obj map[string]any, online bool) ([]CloudReservation, error) {
	data := mapField(obj, "data")
	if data == nil {
		return nil, errors.New("预约数据格式已变化，请稍后重试")
	}
	list, present := data["subscribe_items"]
	if !present {
		return nil, errors.New("预约列表格式已变化，请稍后重试")
	}
	if list != nil {
		if _, ok := list.([]any); !ok {
			return nil, errors.New("预约列表格式已变化，请稍后重试")
		}
	}
	rows := jsonArr(data, "subscribe_items")
	var out []CloudReservation
	seen := map[string]bool{}
	for _, row := range rows {
		video := mapField(row, "subscribe_data")
		if video == nil {
			video = mapField(row, "video_data")
		}
		flat := video == nil
		if flat {
			video = row
		}
		rawItemID := stringField(row, "item_id")
		seriesID := firstNonEmpty(stringField(video, "series_id"), stringField(row, "series_id"), stringField(row, "book_id"))
		id, playable := seriesID, true
		if !numericID.MatchString(seriesID) {
			if online || !flat || !numericID.MatchString(rawItemID) || rawItemID == "0" {
				continue
			}
			id, playable = "reservation:"+rawItemID, false
		}
		deleteID := rawItemID
		if !numericID.MatchString(deleteID) || deleteID == "0" {
			deleteID = strings.TrimPrefix(id, "reservation:")
		}
		if v, ok := row["is_online"].(bool); ok && v != online {
			continue
		}
		title := firstNonEmpty(stringField(row, "series_title"), stringField(video, "title"), stringField(video, "book_name"), stringField(row, "name"))
		if title == "" || seen[id] {
			continue
		}
		seen[id] = true
		series := Series{
			ID:           id,
			Title:        title,
			CoverURL:     firstNonEmpty(stringField(row, "series_cover_url"), stringField(video, "cover"), stringField(video, "cover_url"), stringField(video, "thumb_url")),
			Abstract:     firstNonEmpty(stringField(video, "video_desc"), stringField(row, "abstract"), stringField(row, "item_desc")),
			Category:     stringField(video, "category"),
			EpisodeCount: int(firstPositive(jsonInt(video, "episode_cnt"), jsonInt(video, "episode_count"), jsonInt(row, "episode_cnt"))),
		}
		if online {
			series.ReleaseStatus = ReleaseReleased
		} else {
			series.ReleaseStatus = ReleaseUpcoming
			series.StatusText = stringField(row, "expected_rec_text")
		}
		out = append(out, CloudReservation{
			Series:      series,
			ItemID:      deleteID,
			Online:      online,
			Playable:    playable,
			PublishAt:   parseTimestamp(jsonInt(row, "schedule_publish_time")),
			PublishText: stringField(row, "expected_rec_text"),
		})
	}
	if len(rows) > 0 && len(out) == 0 {
		return nil, errors.New("预约条目格式已变化，请稍后重试")
	}
	return out, nil
}

// CloudReserve asks the account to reserve an upcoming series. code 0 only
// means the server accepted the request; the caller confirms by rereading
// CloudReservations(false).
func (s *AccountService) CloudReserve(ctx context.Context, seriesID string) error {
	id, err := strconv.ParseInt(seriesID, 10, 64)
	if err != nil || id <= 0 {
		return errors.New("预约编号无效")
	}
	_, err = s.call(ctx, http.MethodPost, "/reading/bookapi/search/uncover_subscribe/v1/", nil, map[string]any{
		"item_id":          id,
		"item_type":        3,
		"op_type":          1,
		"subscribe_source": 0,
	})
	return err
}

// DeleteCloudReservations removes one or more online or upcoming reservations
// from the account via /reading/user/subscribe/delete/v1/ (tab_type=13), then
// rereads CloudReservations(online) to confirm they are gone. The write itself
// is sent once.
func (s *AccountService) DeleteCloudReservations(ctx context.Context, itemIDs []string, online bool) ([]CloudReservation, error) {
	seen := make(map[string]bool, len(itemIDs))
	clean := make([]string, 0, len(itemIDs))
	for _, raw := range itemIDs {
		id := strings.TrimPrefix(strings.TrimSpace(raw), "reservation:")
		if !numericID.MatchString(id) || id == "0" || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	if len(clean) == 0 {
		return nil, errors.New("预约编号无效")
	}
	obj, writeErr := s.call(ctx, http.MethodPost, "/reading/user/subscribe/delete/v1/", nil, map[string]any{
		"item_id":         clean,
		"all_select":      false,
		"not_del_item_id": []string{},
		"is_online":       online,
		"tab_type":        13,
	})
	if errors.Is(writeErr, ErrNotLoggedIn) {
		return nil, writeErr
	}
	if writeErr == nil {
		if fails, ok := mapField(obj, "data")["del_fail_list"].([]any); ok && len(fails) > 0 {
			writeErr = errors.New("红果账号拒绝删除部分预约")
		}
	}
	for _, d := range s.readbackDelays {
		if d > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(d):
			}
		}
		list, err := s.CloudReservations(ctx, online)
		if err != nil {
			continue
		}
		stillPresent := slices.ContainsFunc(list, func(r CloudReservation) bool {
			return seen[r.ItemID] || seen[strings.TrimPrefix(r.Series.ID, "reservation:")]
		})
		if !stillPresent {
			return list, nil
		}
	}
	if writeErr != nil {
		return nil, writeErr
	}
	return nil, ErrReservationDeleteUnconfirmed
}

// MaxDanmakuRunes is the longest 弹幕 SendDanmaku takes.
const MaxDanmakuRunes = 100

// danmakuHeaders select the timed 弹幕 service, as ListDanmaku's body does.
var danmakuHeaders = map[string]string{"Comment-Source": "601", "Server-Channel": "1000", "Sdk-Version": "2"}

// SendDanmaku posts text as a white scrolling 弹幕 on episodeID of seriesID
// at at, as the app's player does: comment/add with comment_type 20 (#120).
// The account must be signed in. It returns the 弹幕 as it will list.
func (s *AccountService) SendDanmaku(ctx context.Context, seriesID, episodeID string, at time.Duration, text string) (Danmaku, error) {
	text = strings.Join(strings.Fields(text), " ")
	switch n := len([]rune(text)); {
	case !isNumericID(seriesID) || !isNumericID(episodeID):
		return Danmaku{}, errors.New("剧集编号无效")
	case n == 0:
		return Danmaku{}, errors.New("弹幕内容不能为空")
	case n > MaxDanmakuRunes:
		return Danmaku{}, fmt.Errorf("弹幕最多 %d 个字，现在 %d 个", MaxDanmakuRunes, n)
	}
	sess, _ := s.snapshot()
	if sess == nil {
		return Danmaku{}, ErrNotLoggedIn
	}
	at = max(at, 0)
	ms := at.Milliseconds()
	obj, err := s.callWith(ctx, sess, http.MethodPost, "/novel/commentapi/comment/add/v1/", nil, map[string]any{
		"aid":            json.Number(appAID),
		"comment_source": 601,
		"server_channel": 1000,
		"comment_type":   20,
		"commit_source":  1500,
		"data_type":      20,
		"group_type":     30,
		"group_id":       episodeID,
		"text":           text,
		"rich_text":      []any{},
		"business_param": map[string]any{
			"book_id":          seriesID,
			"offset_time":      ms,
			"offset":           ms,
			"color":            "#FFFFFF",
			"danmaku_type":     1, // scrolling; 2 top, 3 bottom
			"ignore_urge_rule": false,
			"shark_param": map[string]any{
				"enter_from": "MainFragmentActivity", "previous_page": "", "page_list": "MainFragmentActivity",
				"type": "short_play", "aid": appAID,
			},
		},
	}, danmakuHeaders)
	// The service says why in words a user reads, as 弹幕长度不正确
	// (103001, 2026-12-04).
	var apiErr *AccountAPIError
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		return Danmaku{}, errors.New(apiErr.Message)
	}
	if err != nil {
		return Danmaku{}, err
	}
	data := mapField(obj, "data")
	posted := data
	if m := mapField(data, "comment_info"); m != nil {
		posted = m
	} else if m := mapField(data, "comment"); m != nil {
		posted = m
	}
	id := cmp.Or(stringField(posted, "comment_id"), stringField(data, "comment_id"))
	if !isNumericID(id) || id == "0" || jsonInt(mapField(obj, "BaseResp"), "StatusCode") != 0 {
		return Danmaku{}, errors.New("红果没有确认这条弹幕，先别重发，稍后看看它有没有出现")
	}
	created := time.Now()
	if ts, ok := int64Field(mapField(posted, "common"), "create_timestamp"); ok && ts > 0 {
		created = parseTimestamp(ts)
	}
	return Danmaku{ID: id, At: at, Text: text, CreatedAt: created}, nil
}

func (s *AccountService) hydrateBestEffort(ctx context.Context, ids []string) map[string]Series {
	if len(ids) == 0 || s.hydrate == nil {
		return nil
	}
	meta, _ := s.hydrate(ctx, ids)
	return meta
}

func hydrateSeries(ctx context.Context, c *Client, ids []string) (map[string]Series, error) {
	out := map[string]Series{}
	var valid []string
	for _, id := range ids {
		if len(id) >= 4 && numericID.MatchString(id) {
			valid = append(valid, id)
		}
	}
	for chunk := range slices.Chunk(valid, hydrateBatchSize) {
		details, err := c.sdkClient().GetSeriesBatch(ctx, chunk)
		if err != nil {
			return out, err
		}
		for _, d := range details {
			if d.Series != nil {
				m := mapSeriesDetail(d.Series)
				c.noteContentType(m.ID, m.ContentType)
				out[m.ID] = m
			}
		}
	}
	return out, nil
}

func fillSeries(base, meta Series) Series {
	if base.Title == "" {
		base.Title = meta.Title
	}
	if base.CoverURL == "" {
		base.CoverURL = meta.CoverURL
	}
	if base.Abstract == "" {
		base.Abstract = meta.Abstract
	}
	if base.EpisodeCount == 0 {
		base.EpisodeCount = meta.EpisodeCount
	}
	if base.ContentType == 0 {
		base.ContentType = meta.ContentType
	}
	return base
}

func gzipBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func jsonArr(m map[string]any, key string) []map[string]any {
	raw, _ := m[key].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if o, ok := v.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}

func jsonInt(m map[string]any, key string) int64 {
	n, _ := int64Field(m, key)
	return n
}

func firstPositive(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}
