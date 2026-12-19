// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	fqsign "douyin/internal/sign/fq"
)

const (
	defaultCommentAPIOrigin = "https://api5-normal-sinfonlineb.fqnovel.com"

	commentPageSize     = 20
	replyPageSize       = 10
	maxCommentItemsPage = 100

	commentSourceBook      = 1
	commentSourceParagraph = 2
	commentSourceBookReply = 501
	commentSourceParaReply = 502

	commentChannelBook = 34
	commentChannelPara = 0

	commentUpstreamSortHot      = 1
	commentUpstreamSortTimeDesc = 3

	commentActionLike        = 8
	commentActionUnlike      = 9
	commentObjectTypeComment = 2
	commentCodeNotLoggedIn   = 103006
)

func isCommentNumericID(s string) bool {
	if len(s) < 6 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func randomCommentNumericID() string {
	var b [15]byte
	_, _ = rand.Read(b[:])
	var sb strings.Builder
	sb.Grow(16)
	sb.WriteByte('3')
	for _, v := range b {
		sb.WriteByte('0' + (v % 10))
	}
	return sb.String()
}

func resolveUpstreamCommentSort(sort int) int {
	if sort == CommentSortLatest || sort == commentUpstreamSortTimeDesc {
		return commentUpstreamSortTimeDesc
	}
	return commentUpstreamSortHot
}

func isValidCommentImageURL(s string) bool {
	if len(s) == 0 || len(s) > 4096 {
		return false
	}
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

func truncateCommentRunes(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func validateCommentCursor(cursor string) (offset int64, hasOffset bool, err error) {
	if len(cursor) > 8192 {
		return 0, false, fmt.Errorf("%w: comment cursor too long", ErrInvalidID)
	}
	if cursor == "" {
		return 0, true, nil
	}
	allDigits := true
	for i := 0; i < len(cursor); i++ {
		if cursor[i] < '0' || cursor[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		if len(cursor) > 16 {
			return 0, false, fmt.Errorf("%w: invalid numeric comment cursor", ErrInvalidID)
		}
		n, perr := strconv.ParseInt(cursor, 10, 64)
		if perr != nil || n < 0 || n > 10_000_000 {
			return 0, false, fmt.Errorf("%w: invalid comment cursor offset", ErrInvalidID)
		}
		return n, true, nil
	}
	obj, derr := decodeJSONObject([]byte(cursor))
	if derr != nil {
		return 0, false, fmt.Errorf("%w: invalid comment cursor json", ErrInvalidID)
	}
	session := strings.TrimSpace(commentStringField(obj, "session_id"))
	if session == "" || len(session) > 200 {
		return 0, false, fmt.Errorf("%w: invalid comment cursor session", ErrInvalidID)
	}
	n, ok := rowInt64(obj, "offset")
	if !ok || n < 0 || n > 10_000_000 {
		return 0, false, fmt.Errorf("%w: invalid comment cursor offset", ErrInvalidID)
	}
	return n, true, nil
}

func validateReplyCursor(cursor string) (int64, error) {
	if len(cursor) > 32 {
		return 0, fmt.Errorf("%w: reply cursor too long", ErrInvalidID)
	}
	if cursor == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(cursor, 10, 64)
	if err != nil || n < 0 || n > 10_000_000 {
		return 0, fmt.Errorf("%w: invalid reply cursor", ErrInvalidID)
	}
	return n, nil
}

func commentStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case int:
		return strconv.Itoa(v)
	default:
		return ""
	}
}

func commentBoolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case json.Number:
		n, err := v.Int64()
		return err == nil && n != 0
	case float64:
		return v != 0
	case string:
		s := strings.TrimSpace(v)
		return s == "1" || strings.EqualFold(s, "true")
	default:
		return false
	}
}

func commentSliceField(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	v, _ := m[key].([]any)
	return v
}

func mergeCommentCookies(guestCookie, userCookie string) string {
	return mergeAppCookies(guestCookie, userCookie)
}

func (s *Service) commentProfile(ctx context.Context) (*appProfile, error) {
	if s.commentApp == nil {
		return nil, ErrUnavailable
	}
	if p, err := s.commentApp.ensureGuest(ctx); err == nil && p != nil {
		return p, nil
	} else if ctx.Err() != nil {
		return nil, err
	}
	s.commentMu.Lock()
	defer s.commentMu.Unlock()
	if s.commentFallbackProfile != nil {
		snap := *s.commentFallbackProfile
		return &snap, nil
	}
	p, err := newAppProfile(s.now())
	if err != nil {
		return nil, err
	}
	p.DeviceID = randomCommentNumericID()
	p.InstallID = randomCommentNumericID()
	s.commentFallbackProfile = p
	snap := *p
	return &snap, nil
}

func (s *Service) doCommentGET(ctx context.Context, path string, extraPairs [][2]string) (*http.Response, []byte, error) {
	if s.commentApp == nil {
		return nil, nil, ErrUnavailable
	}
	p, err := s.commentProfile(ctx)
	if err != nil {
		return nil, nil, err
	}
	ticket := s.now().UnixMilli()
	pairs := append(s.commentApp.deviceQueryPairs(p), extraPairs...)
	signed := fqsign.SignGET(pairs, ticket, p.DeviceID, appVersionName, nil)
	endpoint := s.commentOrigin + path + "?" + signed.Query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, err
	}
	headers := s.commentApp.baseHeaders(p, signed.Headers)
	headers["x-reading-request"] = readingRequestID(ticket)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return s.commentApp.do(ctx, req)
}

func (s *Service) doCommentPOST(ctx context.Context, path string, extraPairs [][2]string, payload any, commentSource, serverChannel int, userCookie string) (*http.Response, []byte, error) {
	if s.commentApp == nil {
		return nil, nil, ErrUnavailable
	}
	p, err := s.commentProfile(ctx)
	if err != nil {
		return nil, nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	ticket := s.now().UnixMilli()
	pairs := append(s.commentApp.deviceQueryPairs(p), extraPairs...)
	signed := fqsign.SignPOST(path, pairs, ticket, p.DeviceID, appVersionName, body, nil)
	endpoint := s.commentOrigin + path + "?" + signed.Query
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	headers := s.commentApp.baseHeaders(p, signed.Headers)
	headers["x-reading-request"] = readingRequestID(ticket)
	if commentSource >= 0 {
		headers["Comment-Source"] = strconv.Itoa(commentSource)
	}
	if serverChannel >= 0 {
		headers["Server-Channel"] = strconv.Itoa(serverChannel)
	}
	if userCookie != "" {
		headers["Cookie"] = mergeCommentCookies(headers["Cookie"], userCookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return s.commentApp.do(ctx, req)
}

// BookComments fetches paginated Fanqie App book reviews (书评) for bookID,
// supporting CommentSortHot (1) and CommentSortLatest (2).
func (s *Service) BookComments(ctx context.Context, bookID, cursor string, sort int) (CommentPage, error) {
	bookID = strings.TrimSpace(bookID)
	cursor = strings.TrimSpace(cursor)
	if !isCommentNumericID(bookID) {
		return CommentPage{}, fmt.Errorf("%w: invalid book id", ErrInvalidID)
	}
	if _, _, err := validateCommentCursor(cursor); err != nil {
		return CommentPage{}, err
	}
	payload := map[string]any{
		"comment_source": commentSourceBook,
		"server_channel": commentChannelBook,
		"group_id":       bookID,
		"group_type":     BookCommentGroupType,
		"comment_type":   BookCommentType,
		"sort":           resolveUpstreamCommentSort(sort),
		"count":          commentPageSize,
		"fold_type":      0,
		"business_param": map[string]any{
			"book_id":    bookID,
			"need_count": true,
			"real_level": 2,
			"req_type":   0,
		},
	}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	path := "/novel/commentapi/comment/list/" + url.PathEscape(bookID) + "/v1/"
	resp, raw, err := s.doCommentPOST(ctx, path, nil, payload, commentSourceBook, commentChannelBook, "")
	if err != nil {
		return CommentPage{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CommentPage{}, fmt.Errorf("fq: book comments HTTP %d", resp.StatusCode)
	}
	page, err := parseFQCommentListResponse(raw, bookID, bookID, cursor, BookCommentGroupType, BookCommentType, -1, true)
	if err != nil {
		return CommentPage{}, err
	}
	if page.Score != "" {
		page.Score = s.RecordBookScore(BuiltinSourceID, bookID, page.Score)
	}
	return page, nil
}

// ChapterCommentSummary fetches per-paragraph and chapter-title comment counts
// for one chapter from /novel/commentapi/idea/list/<itemID>/v1/.
func (s *Service) ChapterCommentSummary(ctx context.Context, bookID, itemID string) (*ChapterCommentSummary, error) {
	bookID = strings.TrimSpace(bookID)
	itemID = strings.TrimSpace(itemID)
	if !isCommentNumericID(bookID) || !isCommentNumericID(itemID) {
		return nil, fmt.Errorf("%w: invalid book or item id", ErrInvalidID)
	}
	path := "/novel/commentapi/idea/list/" + url.PathEscape(itemID) + "/v1/"
	resp, raw, err := s.doCommentGET(ctx, path, [][2]string{
		{"book_id", bookID},
		{"item_id", itemID},
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("fq: idea list HTTP %d", resp.StatusCode)
	}
	return parseFQChapterCommentSummary(raw, bookID, itemID)
}

// ParagraphCommentCounts returns a map of paragraph index -> comment count for
// a chapter (including TitleParaIndex = 10000 when chapter-title comments exist).
func (s *Service) ParagraphCommentCounts(ctx context.Context, bookID, itemID string) (map[int]int, error) {
	sum, err := s.ChapterCommentSummary(ctx, bookID, itemID)
	if err != nil {
		return nil, err
	}
	return sum.Counts, nil
}

// ParagraphComments fetches paginated paragraph comments (段评) for
// (bookID, itemID, paraIndex), supporting CommentSortHot (1) and CommentSortLatest (2).
func (s *Service) ParagraphComments(ctx context.Context, bookID, itemID string, paraIndex int, cursor string, sort int) (CommentPage, error) {
	bookID = strings.TrimSpace(bookID)
	itemID = strings.TrimSpace(itemID)
	cursor = strings.TrimSpace(cursor)
	if !isCommentNumericID(bookID) || !isCommentNumericID(itemID) {
		return CommentPage{}, fmt.Errorf("%w: invalid book or item id", ErrInvalidID)
	}
	if paraIndex < 0 || paraIndex > TitleParaIndex {
		return CommentPage{}, fmt.Errorf("%w: invalid paragraph index %d", ErrInvalidID, paraIndex)
	}
	if _, _, err := validateCommentCursor(cursor); err != nil {
		return CommentPage{}, err
	}
	payload := map[string]any{
		"comment_source": commentSourceParagraph,
		"server_channel": commentChannelPara,
		"group_id":       itemID,
		"group_type":     ParagraphCommentGroupType,
		"comment_type":   ParagraphCommentType,
		"sort":           resolveUpstreamCommentSort(sort),
		"count":          commentPageSize,
		"business_param": map[string]any{
			"book_id":      bookID,
			"item_id":      itemID,
			"para_index":   paraIndex,
			"version":      "1",
			"item_version": "1",
			"need_count":   true,
		},
	}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	path := "/novel/commentapi/comment/list/" + url.PathEscape(itemID) + "/v1/"
	resp, raw, err := s.doCommentPOST(ctx, path, nil, payload, commentSourceParagraph, commentChannelPara, "")
	if err != nil {
		return CommentPage{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CommentPage{}, fmt.Errorf("fq: paragraph comments HTTP %d", resp.StatusCode)
	}
	return parseFQCommentListResponse(raw, bookID, itemID, cursor, ParagraphCommentGroupType, ParagraphCommentType, paraIndex, false)
}

// ChapterComments fetches paginated chapter-heading comments (章评, TitleParaIndex = 10000)
// for (bookID, itemID), supporting CommentSortHot (1) and CommentSortLatest (2).
func (s *Service) ChapterComments(ctx context.Context, bookID, itemID, cursor string, sort int) (CommentPage, error) {
	return s.ParagraphComments(ctx, bookID, itemID, TitleParaIndex, cursor, sort)
}

// CommentReplies fetches paginated nested floor replies (楼中楼) for commentID.
func (s *Service) CommentReplies(ctx context.Context, bookID, groupID, commentID, cursor string, groupType, commentType int) (ReplyPage, error) {
	bookID = strings.TrimSpace(bookID)
	groupID = strings.TrimSpace(groupID)
	commentID = strings.TrimSpace(commentID)
	cursor = strings.TrimSpace(cursor)
	if groupID == "" {
		groupID = bookID
	}
	if !isCommentNumericID(bookID) || !isCommentNumericID(groupID) || !isCommentNumericID(commentID) {
		return ReplyPage{}, fmt.Errorf("%w: invalid reply parameters", ErrInvalidID)
	}
	if _, err := validateReplyCursor(cursor); err != nil {
		return ReplyPage{}, err
	}

	isPara := groupType == ParagraphCommentGroupType || commentType == ParagraphCommentType
	source := commentSourceBookReply
	channel := commentChannelBook
	gt := BookCommentGroupType
	ct := BookCommentType
	bp := map[string]any{
		"book_id":    bookID,
		"need_count": cursor == "",
		"real_level": 2,
	}
	if isPara {
		source = commentSourceParaReply
		channel = commentChannelPara
		gt = ParagraphCommentGroupType
		ct = ParagraphCommentType
		bp = map[string]any{
			"book_id":      bookID,
			"item_id":      groupID,
			"version":      "1",
			"item_version": "1",
			"need_count":   cursor == "",
		}
	}

	payload := map[string]any{
		"comment_id":     commentID,
		"comment_source": source,
		"comment_type":   ct,
		"count":          replyPageSize,
		"group_id":       groupID,
		"group_type":     gt,
		"server_channel": channel,
		"business_param": bp,
	}
	if cursor != "" {
		payload["cursor"] = cursor
	}
	path := "/novel/commentapi/reply/list/" + url.PathEscape(commentID) + "/v1/"
	resp, raw, err := s.doCommentPOST(ctx, path, nil, payload, source, channel, "")
	if err != nil {
		return ReplyPage{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ReplyPage{}, fmt.Errorf("fq: comment replies HTTP %d", resp.StatusCode)
	}
	return parseFQReplyListResponse(raw, bookID, groupID, cursor, gt, ct)
}

// LikeComment likes (liked=true, action_type=8) or unlikes (liked=false, action_type=9)
// a comment using the signed-in Fanqie session cookies stored in s.auth.
// Returns ErrAuthRequired when no active session is configured or upstream rejects login.
func (s *Service) LikeComment(ctx context.Context, commentID string, commentType int, liked bool) error {
	commentID = strings.TrimSpace(commentID)
	if !isCommentNumericID(commentID) {
		return fmt.Errorf("%w: invalid comment id", ErrInvalidID)
	}
	cookieHeader, _, ok := s.auth.activeSession()
	if !ok {
		return ErrAuthRequired
	}
	ct := BookCommentType
	source := commentSourceBook
	channel := commentChannelBook
	if commentType == ParagraphCommentType {
		ct = ParagraphCommentType
		source = commentSourceParagraph
		channel = commentChannelPara
	}
	actionType := commentActionUnlike
	if liked {
		actionType = commentActionLike
	}
	payload := map[string]any{
		"action_type":  actionType,
		"comment_id":   commentID,
		"comment_type": ct,
		"object_type":  commentObjectTypeComment,
	}
	resp, raw, err := s.doCommentPOST(ctx, "/novel/commentapi/comment/do_action/v1/", nil, payload, source, channel, cookieHeader)
	if err != nil {
		return err
	}
	if isCloudGatewayUnauth(resp) {
		return ErrAuthRequired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("fq: comment do_action HTTP %d", resp.StatusCode)
	}
	root, err := decodeJSONObject(raw)
	if err != nil {
		return fmt.Errorf("fq: decode comment do_action: %w", err)
	}
	code, hasCode := rowInt64(root, "code", "Code")
	if !hasCode {
		code, hasCode = rowInt64(mapObj(root, "BaseResp"), "StatusCode")
	}
	msg := commentStringField(root, "message")
	if msg == "" {
		msg = commentStringField(root, "msg")
	}
	if code == commentCodeNotLoggedIn || isCloudBookAPIUnauth(resp, int(code)) || strings.Contains(msg, "未登录") {
		return ErrAuthRequired
	}
	if !hasCode || code != 0 {
		if msg != "" {
			return fmt.Errorf("fq: comment do_action rejected (code=%d %s)", code, msg)
		}
		return fmt.Errorf("fq: comment do_action rejected (code=%d)", code)
	}
	return nil
}

// --- JSON response parsers ---

func parseFQChapterCommentSummary(raw []byte, bookID, itemID string) (*ChapterCommentSummary, error) {
	root, err := decodeJSONObject(raw)
	if err != nil {
		return nil, fmt.Errorf("fq: decode idea list: %w", err)
	}
	code, ok := rowInt64(root, "code", "Code")
	if !ok || code != 0 {
		msg := firstNonEmpty(commentStringField(root, "message"), commentStringField(root, "msg"))
		return nil, fmt.Errorf("fq: idea list rejected (code=%d %s)", code, msg)
	}
	data := mapObj(root, "data")
	inner := mapObj(data, "data")
	if inner == nil && data != nil {
		// Fallback if upstream ever flattens data map directly.
		inner = data
	}
	out := &ChapterCommentSummary{
		BookID:     bookID,
		ItemID:     itemID,
		Counts:     make(map[int]int),
		Paragraphs: make(map[int]ParagraphCommentMeta),
	}
	for k, v := range inner {
		idx, perr := strconv.Atoi(strings.TrimSpace(k))
		if perr != nil || idx < 0 || idx > TitleParaIndex {
			continue
		}
		entry, ok := v.(map[string]any)
		if !ok || entry == nil {
			continue
		}
		cnt64, _ := rowInt64(entry, "count")
		cnt := int(max(0, cnt64))
		isAuthor := commentBoolField(entry, "is_author_comment")
		if cnt <= 0 && !isAuthor {
			continue
		}
		out.Counts[idx] = cnt
		out.Paragraphs[idx] = ParagraphCommentMeta{
			Count:           cnt,
			IsAuthorComment: isAuthor,
		}
		if idx == TitleParaIndex {
			out.TitleCount = cnt
		}
		out.TotalCount += cnt
	}
	return out, nil
}

func parseFQCommentImages(content map[string]any) []CommentImage {
	imgListObj := mapObj(content, "image_data_list")
	if imgListObj == nil {
		return nil
	}
	rows := commentSliceField(imgListObj, "image_data")
	if len(rows) == 0 {
		return nil
	}
	var out []CommentImage
	for i := 0; i < len(rows) && i < 16; i++ {
		rm, _ := rows[i].(map[string]any)
		if rm == nil {
			continue
		}
		fullURL := firstNonEmpty(
			commentStringField(rm, "web_url"),
			commentStringField(rm, "expand_web_url"),
			commentStringField(rm, "web_uri"),
		)
		if !isValidCommentImageURL(fullURL) {
			continue
		}
		thumbURL := commentStringField(rm, "web_uri")
		if !isValidCommentImageURL(thumbURL) {
			thumbURL = fullURL
		}
		w, _ := rowInt64(rm, "width")
		h, _ := rowInt64(rm, "height")
		out = append(out, CommentImage{
			URL:      fullURL,
			ThumbURL: thumbURL,
			Width:    int(max(0, w)),
			Height:   int(max(0, h)),
		})
	}
	return out
}

func parseFQCommentListResponse(raw []byte, bookID, groupID, cursor string, groupType, commentType, paraIndex int, bookDim bool) (CommentPage, error) {
	root, err := decodeJSONObject(raw)
	if err != nil {
		return CommentPage{}, fmt.Errorf("fq: decode comment response: %w", err)
	}
	code, ok := rowInt64(root, "code", "Code")
	if !ok || code != 0 {
		msg := firstNonEmpty(commentStringField(root, "message"), commentStringField(root, "msg"))
		return CommentPage{}, fmt.Errorf("fq: comment api rejected request (code=%d %s)", code, msg)
	}

	prevOffset, prevHasOffset, err := validateCommentCursor(cursor)
	if err != nil {
		return CommentPage{}, err
	}

	data := mapObj(root, "data")
	info := mapObj(data, "common_list_info")
	if info == nil {
		info = mapObj(data, "comment_list_info")
	}
	hasMore := commentBoolField(info, "has_more")
	nextCursor := commentStringField(info, "cursor")
	if hasMore {
		nextOffset, nextHasOffset, cerr := validateCommentCursor(nextCursor)
		if cerr != nil || nextCursor == "" || nextCursor == cursor || (cursor != "" && prevHasOffset && nextHasOffset && nextOffset <= prevOffset) {
			hasMore = false
			nextCursor = ""
		}
	} else {
		nextCursor = ""
	}

	extra := mapObj(data, "extra")
	pageQuote := strings.TrimSpace(commentStringField(extra, "para_content"))

	rows := commentSliceField(data, "data_list")
	items := make([]Comment, 0, min(len(rows), maxCommentItemsPage))
	seen := make(map[string]struct{}, len(rows))
	for i := 0; i < len(rows) && i < maxCommentItemsPage; i++ {
		row, _ := rows[i].(map[string]any)
		if row == nil {
			continue
		}
		cm := mapObj(row, "comment")
		if cm == nil {
			continue
		}
		common := mapObj(cm, "common")
		expand := mapObj(cm, "expand")
		if common == nil {
			continue
		}
		if gid := commentStringField(common, "group_id"); gid != "" && gid != groupID {
			return CommentPage{}, fmt.Errorf("fq: comment group mismatch")
		}
		if bid := commentStringField(expand, "book_id"); bid != "" && bid != bookID {
			return CommentPage{}, fmt.Errorf("fq: comment book mismatch")
		}
		if status, hasStatus := rowInt64(common, "status"); hasStatus && status != 1 {
			continue
		}
		id := commentStringField(cm, "comment_id")
		contentObj := mapObj(common, "content")
		text := commentStringField(contentObj, "text")
		images := parseFQCommentImages(contentObj)
		if id == "" || len(id) > 120 || (text == "" && len(images) == 0) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		userInfo := mapObj(common, "user_info")
		base := mapObj(userInfo, "base_info")
		userTag := mapObj(userInfo, "user_tag")
		author := truncateCommentRunes(commentStringField(base, "user_name"), 200)
		if author == "" {
			author = "番茄书友"
		}
		userID := firstNonEmpty(commentStringField(base, "user_id"), commentStringField(userInfo, "user_id"))
		avatar := firstNonEmpty(commentStringField(base, "user_avatar"), commentStringField(base, "expand_user_avatar"))
		if !isValidCommentImageURL(avatar) {
			avatar = ""
		}
		isAuthor := commentBoolField(userTag, "is_author")
		isVIP := commentBoolField(userTag, "is_vip") || commentBoolField(userTag, "is_blue_vip")
		var badge string
		if stickerWrap := mapObj(userTag, "sticker"); commentBoolField(stickerWrap, "is_worn") {
			badge = truncateCommentRunes(commentStringField(mapObj(stickerWrap, "sticker"), "name"), 32)
		}

		stat := mapObj(cm, "stat")
		likes, hasLikes := rowInt64(stat, "digg_count")
		if !hasLikes {
			likes, hasLikes = rowInt64(mapObj(row, "stat"), "digg_count")
		}
		if !hasLikes {
			likes, _ = rowInt64(expand, "digg_count")
		}
		likes = max(0, likes)
		replyCount, _ := rowInt64(stat, "reply_count")
		replyCount = max(0, replyCount)
		createdTS, _ := rowInt64(common, "create_timestamp")

		userAction := mapObj(cm, "user_action")
		userDigg := commentBoolField(userAction, "user_digg")
		authorPin := commentBoolField(userAction, "is_author_stick")
		authorLikeVal, _ := rowInt64(userAction, "author")
		authorDigg := authorLikeVal > 0 || commentBoolField(userAction, "author_digg")

		var score, scoreSuffix string
		if bookDim {
			score = commentStringField(expand, "score")
			if score == "0" {
				score = ""
			}
			scoreSuffix = truncateCommentRunes(commentStringField(expand, "score_suffix_text"), 120)
		}
		paraQuote := strings.TrimSpace(commentStringField(expand, "para_src_content"))
		if paraQuote == "" {
			paraQuote = pageQuote
		}

		items = append(items, Comment{
			ID:              id,
			BookID:          bookID,
			GroupID:         groupID,
			GroupType:       groupType,
			CommentType:     commentType,
			ParaIndex:       paraIndex,
			ParaQuote:       truncateCommentRunes(paraQuote, 2000),
			Author:          author,
			UserID:          userID,
			AvatarURL:       avatar,
			IsAuthor:        isAuthor,
			IsVIP:           isVIP,
			UserBadge:       badge,
			AuthorDigg:      authorDigg,
			AuthorPin:       authorPin,
			Text:            truncateCommentRunes(text, 20000),
			Images:          images,
			CreatedAt:       cloudUnixTime(createdTS),
			Likes:           likes,
			UserDigg:        userDigg,
			ReplyCount:      replyCount,
			Score:           score,
			ScoreSuffixText: scoreSuffix,
		})
	}

	total, _ := rowInt64(info, "total")
	total = max(0, total)
	page := CommentPage{
		Items:     items,
		Total:     total,
		Cursor:    nextCursor,
		HasMore:   hasMore,
		ParaQuote: truncateCommentRunes(pageQuote, 2000),
	}
	if bookDim && extra != nil {
		s := commentStringField(mapObj(extra, "book_info"), "score")
		if s == "" || s == "0" || strings.HasPrefix(s, "-") {
			s = commentStringField(extra, "credibility_score")
		}
		if s == "0" || strings.HasPrefix(s, "-") {
			s = ""
		}
		if norm := NormalizeBookScore(s); norm != "" {
			s = norm
		}
		page.Score = s
		cnt, _ := rowInt64(extra, "score_cnt")
		if cnt <= 0 {
			cnt, _ = rowInt64(extra, "credibility_score_count")
		}
		if cnt > 0 {
			page.ScoreCount = cnt
		}
	}
	return page, nil
}

func parseFQReplyListResponse(raw []byte, bookID, groupID, cursor string, groupType, commentType int) (ReplyPage, error) {
	root, err := decodeJSONObject(raw)
	if err != nil {
		return ReplyPage{}, fmt.Errorf("fq: decode reply response: %w", err)
	}
	code, ok := rowInt64(root, "code", "Code")
	if !ok || code != 0 {
		msg := firstNonEmpty(commentStringField(root, "message"), commentStringField(root, "msg"))
		return ReplyPage{}, fmt.Errorf("fq: reply api rejected request (code=%d %s)", code, msg)
	}

	prevNum, err := validateReplyCursor(cursor)
	if err != nil {
		return ReplyPage{}, err
	}

	data := mapObj(root, "data")
	if parent := mapObj(data, "comment"); parent != nil {
		if bid := commentStringField(mapObj(parent, "expand"), "book_id"); bid != "" && bid != bookID {
			return ReplyPage{}, fmt.Errorf("fq: reply book mismatch")
		}
		if gid := commentStringField(mapObj(parent, "common"), "group_id"); gid != "" && gid != groupID {
			return ReplyPage{}, fmt.Errorf("fq: reply group mismatch")
		}
	}

	info := mapObj(data, "comment_list_info")
	if info == nil {
		info = mapObj(data, "common_list_info")
	}
	hasMore := commentBoolField(info, "has_more")
	nextCursor := commentStringField(info, "cursor")
	if hasMore {
		nextNum, cerr := validateReplyCursor(nextCursor)
		if cerr != nil || nextNum <= prevNum {
			hasMore = false
			nextCursor = ""
		}
	} else {
		nextCursor = ""
	}

	rows := commentSliceField(data, "reply_list")
	items := make([]Comment, 0, min(len(rows), maxCommentItemsPage))
	seen := make(map[string]struct{}, len(rows))
	for i := 0; i < len(rows) && i < maxCommentItemsPage; i++ {
		row, _ := rows[i].(map[string]any)
		if row == nil {
			continue
		}
		common := mapObj(row, "Common")
		if common == nil {
			common = mapObj(row, "common")
		}
		if common == nil {
			continue
		}
		if status, hasStatus := rowInt64(common, "status"); hasStatus && status != 1 {
			continue
		}
		id := commentStringField(row, "reply_id")
		contentObj := mapObj(common, "content")
		text := commentStringField(contentObj, "text")
		images := parseFQCommentImages(contentObj)
		if id == "" || len(id) > 120 || (text == "" && len(images) == 0) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		userInfo := mapObj(common, "user_info")
		base := mapObj(userInfo, "base_info")
		userTag := mapObj(userInfo, "user_tag")
		author := truncateCommentRunes(commentStringField(base, "user_name"), 200)
		if author == "" {
			author = "番茄书友"
		}
		userID := firstNonEmpty(commentStringField(base, "user_id"), commentStringField(userInfo, "user_id"))
		avatar := firstNonEmpty(commentStringField(base, "user_avatar"), commentStringField(base, "expand_user_avatar"))
		if !isValidCommentImageURL(avatar) {
			avatar = ""
		}
		isAuthor := commentBoolField(userTag, "is_author")
		isVIP := commentBoolField(userTag, "is_vip") || commentBoolField(userTag, "is_blue_vip")

		stat := mapObj(row, "stat")
		likes, _ := rowInt64(stat, "digg_count")
		likes = max(0, likes)
		replyCount, _ := rowInt64(stat, "reply_count")
		replyCount = max(0, replyCount)
		createdTS, _ := rowInt64(common, "create_timestamp")

		userAction := mapObj(row, "user_action")
		userDigg := commentBoolField(userAction, "user_digg")

		var replyTo string
		toReplyID := commentStringField(row, "reply_to_reply_id")
		if toReplyID != "" && toReplyID != "0" {
			toBase := mapObj(mapObj(row, "reply_to_user_info"), "base_info")
			replyTo = truncateCommentRunes(commentStringField(toBase, "user_name"), 200)
		}

		items = append(items, Comment{
			ID:          id,
			BookID:      bookID,
			GroupID:     groupID,
			GroupType:   groupType,
			CommentType: commentType,
			Author:      author,
			UserID:      userID,
			AvatarURL:   avatar,
			IsAuthor:    isAuthor,
			IsVIP:       isVIP,
			Text:        truncateCommentRunes(text, 20000),
			Images:      images,
			CreatedAt:   cloudUnixTime(createdTS),
			Likes:       likes,
			UserDigg:    userDigg,
			ReplyCount:  replyCount,
			ReplyTo:     replyTo,
		})
	}

	total, _ := rowInt64(info, "total")
	total = max(0, total)
	return ReplyPage{
		Items:   items,
		Total:   total,
		Cursor:  nextCursor,
		HasMore: hasMore,
	}, nil
}
