// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	cloudProgressPageSize          = 50
	cloudProgressMaxPages          = 4
	cloudProgressCodeBan           = 100
	cloudProgressCooldownMin       = 15 * time.Second
	cloudProgressCooldownDef       = 2 * time.Minute
	cloudProgressCooldownMax       = 10 * time.Minute
	cloudProgressRateDiffThreshold = 0.08
	cloudProgressParaDiffThreshold = 3
)

var cloudMinBanTimeRe = regexp.MustCompile(`"?min_ban_time"?\s*[:=]\s*(\d+)`)

// LocalProgressSnapshot is the caller-provided local reading state passed into
// CompareCloudProgress.
type LocalProgressSnapshot struct {
	ItemID         string
	ChapterOrder   int
	ParagraphIndex int
	ScrollRatio    float64
	ReadAt         time.Time
}

// CloudProgressComparison reports how a book's local position compares against
// a cloud snapshot.
type CloudProgressComparison struct {
	CloudNewer         bool
	Differs            bool
	ShouldPrompt       bool
	SameChapter        bool
	ResolvedLocalOrder int
	ResolvedCloudOrder int
}

// LocalReadTime returns the effective local reading timestamp of a ShelfItem,
// falling back to LastReadAt for legacy bookshelf records saved before
// LocalReadAt existed.
func LocalReadTime(it ShelfItem) time.Time {
	if !it.LocalReadAt.IsZero() {
		return it.LocalReadAt.UTC()
	}
	if it.LastItemID != "" || it.LastOrder > 0 {
		return it.LastReadAt.UTC()
	}
	return time.Time{}
}

func clampProgressRate(r float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0
	}
	if r >= 1 {
		return 1
	}
	return r
}

func normalizeCloudProgress(raw CloudProgress) (CloudProgress, bool) {
	id, err := validateCloudBookID(raw.BookID)
	if err != nil {
		return CloudProgress{}, false
	}
	itemID := strings.TrimSpace(raw.ItemID)
	if itemID == "0" {
		itemID = ""
	}
	order := max(0, raw.ChapterOrder)
	if itemID == "" && order <= 0 {
		return CloudProgress{}, false
	}
	rate := raw.ProgressRate
	if rate > 100 && rate <= 10000 {
		rate /= 10000
	} else if rate > 1 && rate <= 100 {
		rate /= 100
	}
	cp := CloudProgress{
		BookID:         id,
		ItemID:         itemID,
		ChapterTitle:   StripHTMLText(raw.ChapterTitle),
		ChapterOrder:   order,
		ProgressRate:   clampProgressRate(rate),
		ParagraphIndex: max(0, raw.ParagraphIndex),
	}
	if !raw.UpdatedAt.IsZero() {
		cp.UpdatedAt = raw.UpdatedAt.UTC()
	}
	return cp, true
}

func shouldPreferCloudProgress(candidate, current CloudProgress) bool {
	if !candidate.UpdatedAt.Equal(current.UpdatedAt) {
		return candidate.UpdatedAt.After(current.UpdatedAt)
	}
	if candidate.ChapterOrder != current.ChapterOrder {
		return candidate.ChapterOrder > current.ChapterOrder
	}
	if candidate.ProgressRate != current.ProgressRate {
		return candidate.ProgressRate > current.ProgressRate
	}
	return candidate.ParagraphIndex > current.ParagraphIndex
}

// CompareCloudProgress decides whether cloud is newer than local and whether
// their positions differ enough to prompt or auto-jump. resolveOrder may be nil;
// when supplied it maps an itemID to its canonical chapter order from the TOC.
func CompareCloudProgress(local LocalProgressSnapshot, cloud CloudProgress, resolveOrder func(itemID string) int) CloudProgressComparison {
	var out CloudProgressComparison
	cloudItem := strings.TrimSpace(cloud.ItemID)
	if cloudItem == "0" {
		cloudItem = ""
	}
	localItem := strings.TrimSpace(local.ItemID)
	if cloudItem == "" && cloud.ChapterOrder <= 0 {
		return out
	}

	localOrd := max(0, local.ChapterOrder)
	cloudOrd := max(0, cloud.ChapterOrder)
	if resolveOrder != nil {
		if localItem != "" {
			if resolved := resolveOrder(localItem); resolved > 0 {
				localOrd = resolved
			}
		}
		if cloudItem != "" {
			if resolved := resolveOrder(cloudItem); resolved > 0 {
				cloudOrd = resolved
			}
		}
	}
	out.ResolvedLocalOrder = localOrd
	out.ResolvedCloudOrder = cloudOrd

	sameChapter := false
	switch {
	case localItem != "" && cloudItem != "":
		sameChapter = localItem == cloudItem
	case localOrd > 0 && cloudOrd > 0:
		sameChapter = localOrd == cloudOrd
	}
	out.SameChapter = sameChapter

	localRate := clampProgressRate(local.ScrollRatio)
	cloudRate := clampProgressRate(cloud.ProgressRate)
	localPara := max(0, local.ParagraphIndex)
	cloudPara := max(0, cloud.ParagraphIndex)

	differs := !sameChapter
	if sameChapter {
		switch {
		case cloudRate > 0:
			differs = math.Abs(cloudRate-localRate) >= cloudProgressRateDiffThreshold
		case cloudPara > 0:
			differs = absInt(cloudPara-localPara) >= cloudProgressParaDiffThreshold
		default:
			differs = false
		}
	}
	out.Differs = differs

	cloudNewer := false
	switch {
	case localItem == "" && localOrd <= 0 && local.ReadAt.IsZero():
		cloudNewer = true
	case !cloud.UpdatedAt.IsZero() && !local.ReadAt.IsZero() && !cloud.UpdatedAt.Equal(local.ReadAt):
		cloudNewer = cloud.UpdatedAt.After(local.ReadAt)
	default:
		// Equal timestamps (or one side missing a timestamp): break ties by later chapter / in-chapter position.
		if cloudOrd > 0 && localOrd > 0 && cloudOrd != localOrd {
			cloudNewer = cloudOrd > localOrd
		} else if !sameChapter {
			cloudNewer = cloudOrd > localOrd || (!cloud.UpdatedAt.IsZero() && local.ReadAt.IsZero())
		} else if cloudRate > 0 {
			cloudNewer = cloudRate >= localRate+cloudProgressRateDiffThreshold
		} else if cloudPara > 0 {
			cloudNewer = cloudPara >= localPara+cloudProgressParaDiffThreshold
		}
	}
	out.CloudNewer = cloudNewer
	out.ShouldPrompt = cloudNewer && differs
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func rowString(row map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := row[k]
		if !ok || v == nil {
			continue
		}
		var s string
		switch x := v.(type) {
		case string:
			s = strings.TrimSpace(x)
		case json.Number:
			s = strings.TrimSpace(x.String())
		case float64:
			if x == math.Trunc(x) {
				s = strconv.FormatInt(int64(x), 10)
			} else {
				s = strconv.FormatFloat(x, 'f', -1, 64)
			}
		case int64:
			s = strconv.FormatInt(x, 10)
		case int:
			s = strconv.Itoa(x)
		}
		if s != "" && s != "0" {
			return s
		}
	}
	return ""
}

func rowInt64(row map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		v, ok := row[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case json.Number:
			if n, err := x.Int64(); err == nil {
				return n, true
			}
			if f, err := x.Float64(); err == nil {
				return int64(f), true
			}
		case float64:
			return int64(x), true
		case int64:
			return x, true
		case int:
			return int64(x), true
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				continue
			}
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n, true
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return int64(f), true
			}
		}
	}
	return 0, false
}

func rowFloat64(row map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		v, ok := row[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case json.Number:
			if f, err := x.Float64(); err == nil {
				return f, true
			}
		case float64:
			return x, true
		case int64:
			return float64(x), true
		case int:
			return float64(x), true
		case string:
			s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(x), "%"))
			if s == "" {
				continue
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func rowPositiveInt(row map[string]any, keys ...string) int {
	for _, k := range keys {
		if n, ok := rowInt64(row, k); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

func mergeCloudProgressEntry(current, candidate CloudProgress) CloudProgress {
	if shouldPreferCloudProgress(candidate, current) {
		out := candidate
		if out.ItemID != "" && out.ItemID == current.ItemID {
			if out.ChapterOrder <= 0 {
				out.ChapterOrder = current.ChapterOrder
			}
			if out.ChapterTitle == "" {
				out.ChapterTitle = current.ChapterTitle
			}
			if out.ProgressRate <= 0 {
				out.ProgressRate = current.ProgressRate
			}
			if out.ParagraphIndex <= 0 {
				out.ParagraphIndex = current.ParagraphIndex
			}
		}
		return out
	}
	out := current
	if out.ItemID != "" && out.ItemID == candidate.ItemID {
		if out.ChapterOrder <= 0 {
			out.ChapterOrder = candidate.ChapterOrder
		}
		if out.ChapterTitle == "" {
			out.ChapterTitle = candidate.ChapterTitle
		}
		if out.ProgressRate <= 0 {
			out.ProgressRate = candidate.ProgressRate
		}
		if out.ParagraphIndex <= 0 {
			out.ParagraphIndex = candidate.ParagraphIndex
		}
	}
	return out
}

func mergeCloudProgressSlices(groups ...[]CloudProgress) []CloudProgress {
	byBook := make(map[string]CloudProgress)
	order := make([]string, 0)
	for _, entries := range groups {
		for _, raw := range entries {
			cp, ok := normalizeCloudProgress(raw)
			if !ok {
				continue
			}
			if prev, exists := byBook[cp.BookID]; exists {
				byBook[cp.BookID] = mergeCloudProgressEntry(prev, cp)
			} else {
				byBook[cp.BookID] = cp
				order = append(order, cp.BookID)
			}
		}
	}
	out := make([]CloudProgress, 0, len(order))
	for _, id := range order {
		out = append(out, byBook[id])
	}
	return out
}

func parseCloudProgressRow(row map[string]any) (CloudProgress, bool) {
	if row == nil {
		return CloudProgress{}, false
	}
	if bt, ok := rowInt64(row, "book_type"); ok && bt != cloudBookTypeRead {
		return CloudProgress{}, false
	}
	bookID := rowString(row, "book_id_str", "book_id", "series_id")
	if _, err := validateCloudBookID(bookID); err != nil {
		return CloudProgress{}, false
	}
	itemID := rowString(row,
		"item_id_str", "item_id",
		"read_chapter_id", "last_read_item_id", "read_item_id",
		"last_chapter_item_id",
		"group_id_str", "group_id", "vid", "chapter_id",
	)
	order := rowPositiveInt(row,
		"real_chapter_order", "chapter_index", "serial_index",
		"read_chapter_order", "read_chapter_index",
		"vid_index", "chapter_order", "order",
	)
	title := StripHTMLText(rowString(row,
		"chapter_name", "item_title", "chapter_title",
		"last_chapter_title", "read_chapter_title", "read_chapter_name", "group_title",
	))

	var rate float64
	if f, ok := rowFloat64(row, "progress_rate", "read_progress", "progress"); ok && f > 0 {
		rate = f
	}
	paraIdx := rowPositiveInt(row, "para_index", "paragraph_index")
	if paraIdx == 0 && rate == 0 {
		paraIdx = rowPositiveInt(row, "words_index")
	}

	var updatedAt time.Time
	for _, k := range []string{
		"read_timestamp_ms", "update_timestamp_ms", "read_timestamp",
		"read_time", "last_read_time", "update_time", "last_operate_time", "modify_time",
	} {
		if ts, ok := rowInt64(row, k); ok && ts > 0 {
			updatedAt = cloudUnixTime(ts)
			break
		}
	}

	return normalizeCloudProgress(CloudProgress{
		BookID:         bookID,
		ItemID:         itemID,
		ChapterTitle:   title,
		ChapterOrder:   order,
		ProgressRate:   rate,
		ParagraphIndex: paraIdx,
		UpdatedAt:      updatedAt,
	})
}

// parseMultiDetailCloudProgressRow extracts only explicit user reading-progress
// fields from /api/bookshelf/multidetail rows so chapter-1 preview fields
// (item_id/order/title) returned for item_id="0" requests never leak as progress.
func parseMultiDetailCloudProgressRow(row map[string]any) (CloudProgress, bool) {
	if row == nil {
		return CloudProgress{}, false
	}
	if bt, ok := rowInt64(row, "book_type"); ok && bt != cloudBookTypeRead {
		return CloudProgress{}, false
	}
	bookID := rowString(row, "book_id_str", "book_id")
	if _, err := validateCloudBookID(bookID); err != nil {
		return CloudProgress{}, false
	}
	itemID := rowString(row, "read_chapter_id", "last_read_item_id", "read_item_id")
	order := rowPositiveInt(row, "read_chapter_order", "read_chapter_index", "real_chapter_order", "chapter_index", "serial_index")
	if itemID == "" && order <= 0 {
		return CloudProgress{}, false
	}
	title := StripHTMLText(rowString(row, "read_chapter_title", "read_chapter_name", "chapter_name"))
	var rate float64
	if f, ok := rowFloat64(row, "progress_rate", "read_progress"); ok && f > 0 {
		rate = f
	}
	paraIdx := rowPositiveInt(row, "para_index", "paragraph_index")
	var updatedAt time.Time
	for _, k := range []string{"read_timestamp_ms", "update_timestamp_ms", "read_timestamp", "read_time", "last_read_time"} {
		if ts, ok := rowInt64(row, k); ok && ts > 0 {
			updatedAt = cloudUnixTime(ts)
			break
		}
	}
	return normalizeCloudProgress(CloudProgress{
		BookID:         bookID,
		ItemID:         itemID,
		ChapterTitle:   title,
		ChapterOrder:   order,
		ProgressRate:   rate,
		ParagraphIndex: paraIdx,
		UpdatedAt:      updatedAt,
	})
}

func decodeJSONObject(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("empty json object")
	}
	return obj, nil
}

func mapObj(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func mapSlice(m map[string]any, key string) []map[string]any {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, el := range raw {
		if row, ok := el.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

// SyncBookProgress reads the mobile position even when the shelf just refreshed
// history. The two sources can advance independently.
func (s *Service) SyncBookProgress(ctx context.Context, bookID string, refreshHistory bool) error {
	id, err := validateCloudBookID(bookID)
	if err != nil {
		return err
	}
	cookie, gen, ok := s.web.auth.activeSession()
	if !ok {
		return ErrSessionExpired
	}
	cp, bookErr := s.web.fetchBookProgress(ctx, id, cookie)
	var entries []CloudProgress
	if bookErr == nil {
		entries = append(entries, cp)
	}
	if refreshHistory {
		history, historyErr := s.web.fetchCloudProgress(ctx)
		if historyErr != nil && bookErr != nil {
			return historyErr
		}
		for _, h := range history {
			if h.BookID == id {
				entries = append(entries, h)
			}
		}
	}
	if _, current, ok := s.web.auth.activeSession(); !ok || current != gen {
		return ErrSessionExpired
	}
	if len(entries) == 0 {
		return bookErr
	}
	_, err = s.store.MergeCloudProgress(s.hydrateCloudProgress(entries))
	return err
}

// The shelf has activity times even when it omits chapter IDs. Check the
// most recently active book without making one request per shelf entry.
func (s *Service) recentBookProgress(ctx context.Context, items []ShelfItem, known []CloudProgress) []CloudProgress {
	var latest ShelfItem
	for _, item := range items {
		if item.UpdatedAt.After(latest.UpdatedAt) {
			latest = item
		}
	}
	if latest.BookID == "" || ctx.Err() != nil {
		return nil
	}
	var readAt time.Time
	for _, cp := range known {
		if cp.BookID == latest.BookID {
			readAt = cp.UpdatedAt
			break
		}
	}
	if it, ok := s.store.GetShelfItem(BuiltinSourceID, latest.BookID); ok && it.CloudProgress != nil && it.CloudProgress.UpdatedAt.After(readAt) {
		readAt = it.CloudProgress.UpdatedAt
	}
	if !latest.UpdatedAt.After(readAt) || (readAt.IsZero() && !latest.UpdatedAt.After(latest.AddedAt)) {
		return nil
	}
	cookie, gen, ok := s.web.auth.activeSession()
	if !ok {
		return nil
	}
	cp, err := s.web.fetchBookProgress(ctx, latest.BookID, cookie)
	if _, current, ok := s.web.auth.activeSession(); err != nil || !ok || current != gen {
		return nil
	}
	return []CloudProgress{cp}
}

func (w *webClient) fetchBookProgress(ctx context.Context, id, cookie string) (CloudProgress, error) {
	endpoint := w.webBaseURL + "/api/reader/book/progress?book_id=" + id
	resp, body, err := w.doCloudJSON(ctx, http.MethodGet, endpoint, cookie, nil)
	if err != nil {
		return CloudProgress{}, err
	}
	if resp.StatusCode != http.StatusOK || isCloudGatewayUnauth(resp) {
		return CloudProgress{}, fmt.Errorf("fq: book progress HTTP %d", resp.StatusCode)
	}
	obj, err := decodeJSONObject(body)
	if err != nil {
		return CloudProgress{}, err
	}
	code, _ := rowInt64(obj, "code")
	if code != 0 {
		return CloudProgress{}, fmt.Errorf("fq: book progress code %d", code)
	}
	rows := mapSlice(obj, "data")
	if row := mapObj(obj, "data"); row != nil {
		if rowString(row, "book_id_str", "book_id", "series_id") == "" {
			row["book_id"] = id
		}
		rows = []map[string]any{row}
	}
	for _, row := range rows {
		// Unlike read_history, this endpoint reports even small values in ten-thousandths.
		if rate, ok := rowFloat64(row, "read_progress"); ok {
			row["read_progress"] = clampProgressRate(rate / 10000)
		}
		if cp, ok := parseCloudProgressRow(row); ok && cp.BookID == id && !cp.UpdatedAt.IsZero() {
			return cp, nil
		}
	}
	return CloudProgress{}, fmt.Errorf("fq: missing book progress")
}

func (w *webClient) fetchCloudProgress(ctx context.Context) ([]CloudProgress, error) {
	cookieHeader, gen, ok := w.auth.activeSession()
	if !ok {
		return nil, ErrSessionExpired
	}

	byBook := make(map[string]CloudProgress)
	order := make([]string, 0, cloudProgressPageSize)
	offset := 0

	for page := 0; page < cloudProgressMaxPages; page++ {
		endpoint := fmt.Sprintf(
			"%s/reading/bookapi/read_history/list/v:version/?%s&book_type=%d&offset=%d&limit=%d&query_soft_deleted=false&is_first_load=%s&last_min_read_timestamp_ms=0&full_field=true",
			w.webBaseURL,
			cloudShelfCommonQuery,
			cloudBookTypeRead,
			offset,
			cloudProgressPageSize,
			strconv.FormatBool(offset == 0),
		)
		resp, body, err := w.doCloudJSON(ctx, http.MethodGet, endpoint, cookieHeader, nil)
		if err != nil {
			if page > 0 && ctx.Err() == nil {
				break
			}
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			w.auth.markExpiredIfGen(gen)
			return nil, ErrSessionExpired
		}
		if resp.StatusCode != http.StatusOK {
			if page > 0 {
				break
			}
			return nil, fmt.Errorf("fq: cloud read_history HTTP %d", resp.StatusCode)
		}

		obj, err := decodeJSONObject(body)
		if err != nil {
			if strings.TrimSpace(resp.Header.Get("x-tt-agw-login")) == "0" {
				w.auth.markExpiredIfGen(gen)
				return nil, ErrSessionExpired
			}
			if page > 0 {
				break
			}
			return nil, fmt.Errorf("fq: parse cloud read_history: %w", err)
		}
		code64, _ := rowInt64(obj, "code")
		code := int(code64)
		msg := StripHTMLText(rowString(obj, "message"))
		if isCloudBookAPIUnauth(resp, code) {
			w.auth.markExpiredIfGen(gen)
			return nil, ErrSessionExpired
		}
		if code != 0 {
			if page > 0 {
				break
			}
			if msg != "" {
				return nil, fmt.Errorf("fq: cloud read_history code %d: %s", code, msg)
			}
			return nil, fmt.Errorf("fq: cloud read_history code %d", code)
		}

		data := mapObj(obj, "data")
		if data == nil {
			if page > 0 {
				break
			}
			return nil, fmt.Errorf("fq: cloud read_history missing data")
		}
		rawList := mapSlice(data, "data_list")
		for _, row := range rawList {
			cp, ok := parseCloudProgressRow(row)
			if !ok {
				continue
			}
			if prev, exists := byBook[cp.BookID]; exists {
				byBook[cp.BookID] = mergeCloudProgressEntry(prev, cp)
			} else {
				byBook[cp.BookID] = cp
				order = append(order, cp.BookID)
			}
		}

		nextOffset := offset + len(rawList)
		if n, ok := rowInt64(data, "next_offset"); ok && int(n) > offset {
			nextOffset = int(n)
		}
		total64, _ := rowInt64(data, "total")
		hasMore := len(rawList) > 0 && (total64 == 0 || int64(nextOffset) < total64)
		if more, ok := data["has_more"].(bool); ok {
			hasMore = more && len(rawList) > 0
		}
		if !hasMore || nextOffset <= offset {
			break
		}
		offset = nextOffset
	}

	out := make([]CloudProgress, 0, len(order))
	for _, id := range order {
		out = append(out, byBook[id])
	}
	return out, nil
}

func (s *Service) isProgressCooling() bool {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	return s.now().Before(s.progressCooldownUntil)
}

func (s *Service) startProgressCooldown(obj map[string]any, message string) {
	wait := cloudProgressCooldownDef
	secs, _ := rowInt64(mapObj(obj, "data"), "min_ban_time")
	if secs <= 0 {
		if m := cloudMinBanTimeRe.FindStringSubmatch(message); m != nil {
			secs, _ = strconv.ParseInt(m[1], 10, 64)
		}
	}
	if secs > 0 {
		wait = min(max(time.Duration(secs)*time.Second, cloudProgressCooldownMin), cloudProgressCooldownMax)
	}
	s.progressMu.Lock()
	if until := s.now().Add(wait); until.After(s.progressCooldownUntil) {
		s.progressCooldownUntil = until
	}
	s.progressMu.Unlock()
}

func (s *Service) uploadCloudProgress(ctx context.Context, req CloudProgressUpload) error {
	if !isBuiltinSource(req.SourceID) {
		return nil
	}
	bookID, err := validateCloudBookID(req.BookID)
	if err != nil {
		return err
	}
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "0" {
		itemID = ""
	}
	order := max(0, req.ChapterOrder)
	if itemID == "" && order <= 0 {
		return ErrInvalidID
	}
	if s.isProgressCooling() {
		return ErrReportCooling
	}
	cookieHeader, gen, ok := s.web.auth.activeSession()
	if !ok {
		return ErrSessionExpired
	}

	bookIDNum, _ := strconv.ParseInt(bookID, 10, 64)
	rate := clampProgressRate(req.ProgressRate)
	rateStr := strconv.FormatFloat(rate, 'f', 4, 64)
	readAt := req.ReadAt
	if readAt.IsZero() {
		readAt = s.now()
	}
	readMs := readAt.UTC().UnixMilli()
	paraIdx := max(0, req.ParagraphIndex)

	historyItem := map[string]any{
		"book_id":             bookIDNum,
		"book_id_str":         bookID,
		"book_type":           cloudBookTypeRead,
		"chapter_index":       order,
		"real_chapter_order":  order,
		"read_timestamp_ms":   readMs,
		"update_timestamp_ms": 0,
		"progress_rate":       rateStr,
		"read_progress":       rate,
		"para_index":          paraIdx,
		"is_delete":           false,
		"use_soft_delete":     false,
	}
	if itemID != "" {
		historyItem["item_id"] = itemID
		historyItem["item_id_str"] = itemID
	}
	if title := strings.TrimSpace(req.ChapterTitle); title != "" {
		historyItem["chapter_name"] = title
		historyItem["item_title"] = title
	}
	if name := strings.TrimSpace(req.BookTitle); name != "" {
		historyItem["book_name"] = name
	}
	if cover := sanitizeCloudCoverURL(req.CoverURL); cover != "" {
		historyItem["thumb_url"] = cover
	}
	if req.ChapterTotal > 0 {
		historyItem["chapter_cnt"] = req.ChapterTotal
	}

	historyPayload, err := json.Marshal(map[string]any{
		"update_datas": []any{historyItem},
	})
	if err != nil {
		return err
	}
	historyEndpoint := s.web.webBaseURL + "/reading/bookapi/read_history/update/v:version/?" + cloudShelfCommonQuery
	resp, body, err := s.web.doCloudJSON(ctx, http.MethodPost, historyEndpoint, cookieHeader, historyPayload)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		s.web.auth.markExpiredIfGen(gen)
		return ErrSessionExpired
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fq: cloud read_history update HTTP %d", resp.StatusCode)
	}
	obj, err := decodeJSONObject(body)
	if err != nil {
		if strings.TrimSpace(resp.Header.Get("x-tt-agw-login")) == "0" {
			s.web.auth.markExpiredIfGen(gen)
			return ErrSessionExpired
		}
		return fmt.Errorf("fq: parse cloud read_history update: %w", err)
	}
	code64, _ := rowInt64(obj, "code")
	code := int(code64)
	msg := StripHTMLText(rowString(obj, "message"))
	if isCloudBookAPIUnauth(resp, code) {
		s.web.auth.markExpiredIfGen(gen)
		return ErrSessionExpired
	}
	if code == cloudProgressCodeBan {
		s.startProgressCooldown(obj, msg)
		return ErrReportCooling
	}
	if code != 0 {
		if msg != "" {
			return fmt.Errorf("fq: cloud read_history update code %d: %s", code, msg)
		}
		return fmt.Errorf("fq: cloud read_history update code %d", code)
	}
	if fails := mapSlice(mapObj(obj, "data"), "update_fail_datas"); len(fails) > 0 {
		return fmt.Errorf("fq: cloud read_history update rejected")
	}

	if itemID == "" {
		return nil
	}

	// Best-effort resume-progress write; failures do not fail the history write,
	// except a code 100 rate limit which activates cooldown.
	progressBook := map[string]any{
		"book_id":           bookID,
		"book_id_str":       bookID,
		"book_type":         cloudBookTypeRead,
		"item_id":           itemID,
		"chapter_index":     order,
		"progress_rate":     rateStr,
		"para_index":        paraIdx,
		"read_timestamp_ms": readMs,
	}
	if title := strings.TrimSpace(req.ChapterTitle); title != "" {
		progressBook["chapter_name"] = title
	}
	uploadPayload, err := json.Marshal(map[string]any{
		"books":      []any{progressBook},
		"write_mode": 1,
	})
	if err != nil {
		return nil
	}
	uploadEndpoint := s.web.webBaseURL + "/reading/bookapi/read_progress/upload/v1/?" + cloudShelfCommonQuery
	uResp, uBody, uErr := s.web.doCloudJSON(ctx, http.MethodPost, uploadEndpoint, cookieHeader, uploadPayload)
	if uErr != nil || uResp == nil || uResp.StatusCode != http.StatusOK {
		return nil
	}
	if uObj, perr := decodeJSONObject(uBody); perr == nil {
		uCode64, _ := rowInt64(uObj, "code")
		if int(uCode64) == cloudProgressCodeBan {
			s.startProgressCooldown(uObj, StripHTMLText(rowString(uObj, "message")))
		}
	}
	return nil
}
