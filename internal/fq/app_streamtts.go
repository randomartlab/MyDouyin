// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const streamTTSItemPath = "/reading/media/streamtts/item/"

// StreamTTSRequest configures one POST /reading/media/streamtts/item/ call.
type StreamTTSRequest struct {
	BookID                  string         `json:"book_id"`
	ItemID                  string         `json:"item_id"`
	ToneID                  int64          `json:"tone_id"`
	TaskID                  string         `json:"task_id,omitempty"`
	StartPoint              map[string]any `json:"user_select_start_point,omitempty"`
	StartPointV2            map[string]any `json:"user_select_start_point_v2,omitempty"`
	IsLocalBook             bool           `json:"is_local_book,omitempty"`
	BlockReaderSentencePart bool           `json:"block_reader_sentence_part,omitempty"`
}

// StreamSentencePart holds paragraph/text alignment metadata attached to one
// streaming TTS audio segment.
type StreamSentencePart struct {
	ParaIndex    int    `json:"para_index"`
	HasParaIndex bool   `json:"has_para_index,omitempty"`
	StartOffset  int    `json:"start_offset,omitempty"`
	EndOffset    int    `json:"end_offset,omitempty"`
	Text         string `json:"text,omitempty"`
}

// StreamAudioSegment describes one synthesized audio segment returned by
// streamtts.
type StreamAudioSegment struct {
	PartNo            int                 `json:"part_no"`
	SentenceIndex     int                 `json:"sentence_index"`
	DurationMS        int64               `json:"duration_ms"`
	PredictDurationMS int64               `json:"predict_duration_ms,omitempty"`
	URI               string              `json:"uri"`
	URL               string              `json:"url"`
	SentencePart      *StreamSentencePart `json:"reader_sentence_part,omitempty"`
}

// StreamAudioInfo holds one paginated batch of streaming TTS audio segments
// plus continuation and encryption metadata.
type StreamAudioInfo struct {
	TaskID                 string               `json:"task_id"`
	Domain                 string               `json:"domain,omitempty"`
	Segments               []StreamAudioSegment `json:"audio_datas,omitempty"`
	IsEnd                  bool                 `json:"is_end"`
	Status                 int                  `json:"status"`
	ReqGapMS               int                  `json:"req_gap_ms"`
	CryptStatus            int                  `json:"crypt_status"`
	EncryptionKey          string               `json:"encryption_key,omitempty"`
	EncryptionKeyVer       int64                `json:"encryption_key_ver,omitempty"`
	DecryptKey             []byte               `json:"decrypt_key,omitempty"`
	ContentMD5             string               `json:"content_md5,omitempty"`
	PredictAudioDurationMS int64                `json:"predict_audio_duration_ms,omitempty"`
}

// StreamUserSelectPoint carries the server-resolved starting sentence offset.
type StreamUserSelectPoint struct {
	TTSSentenceIndex int             `json:"tts_sentence_index"`
	StartPoint       json.RawMessage `json:"start_point,omitempty"`
}

// StreamTTSResponse holds the parsed response of POST /reading/media/streamtts/item/.
type StreamTTSResponse struct {
	BookID              string                 `json:"book_id"`
	ItemID              string                 `json:"item_id"`
	ToneID              int64                  `json:"tone_id"`
	ToneTitle           string                 `json:"tone_title,omitempty"`
	OffAudio            *AudioPlayInfo         `json:"off_audio_info,omitempty"`
	StreamAudio         *StreamAudioInfo       `json:"stream_audio_info,omitempty"`
	UserSelectPoint     *StreamUserSelectPoint `json:"user_select_point,omitempty"`
	NotSupportAudioSync bool                   `json:"not_support_audio_sync,omitempty"`
}

// --- wire types & pure parsers ---

type streamTTSRequestBody struct {
	BookID                  int64          `json:"book_id"`
	ItemID                  int64          `json:"item_id"`
	ToneID                  int64          `json:"tone_id"`
	TaskID                  string         `json:"task_id,omitempty"`
	StartPoint              map[string]any `json:"user_select_start_point,omitempty"`
	StartPointV2            map[string]any `json:"user_select_start_point_v2,omitempty"`
	IsLocalBook             bool           `json:"is_local_book"`
	BlockReaderSentencePart bool           `json:"block_reader_sentence_part"`
}

type appStreamAudioSegmentRaw struct {
	PartNo            flexInt         `json:"part_no"`
	SentenceIndex     flexInt         `json:"sentence_index"`
	DurationMS        flexInt64       `json:"duration_ms"`
	PredictDurationMS flexInt64       `json:"predict_duration_ms"`
	URI               string          `json:"uri"`
	URL               string          `json:"url"`
	SentencePart      json.RawMessage `json:"reader_sentence_part"`
}

type appStreamAudioInfoRaw struct {
	TaskID                 string                     `json:"task_id"`
	Domain                 string                     `json:"domain"`
	AudioDatas             []appStreamAudioSegmentRaw `json:"audio_datas"`
	IsEnd                  flexBool                   `json:"is_end"`
	Status                 flexInt                    `json:"status"`
	ReqGapMS               flexInt                    `json:"req_gap_ms"`
	CryptStatus            flexInt                    `json:"crypt_status"`
	EncryptionKey          string                     `json:"encryption_key"`
	EncryptionKeyVer       flexInt64                  `json:"encryption_key_ver"`
	ContentMD5             string                     `json:"content_md5"`
	PredictAudioDurationMS flexInt64                  `json:"predict_audio_duration_ms"`
}

type appStreamUserSelectPointRaw struct {
	TTSSentenceIndex flexInt         `json:"tts_sentence_index"`
	StartPoint       json.RawMessage `json:"start_point"`
}

type appStreamTTSDataRaw struct {
	OffAudioInfo        json.RawMessage              `json:"off_audio_info"`
	StreamAudioInfo     *appStreamAudioInfoRaw       `json:"stream_audio_info"`
	UserSelectPoint     *appStreamUserSelectPointRaw `json:"user_select_point"`
	NotSupportAudioSync flexBool                     `json:"not_support_audio_sync"`
}

func resolveStreamSegmentURL(domain, uri string) string {
	domain = strings.TrimSpace(domain)
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return ""
	}
	if strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
		return uri
	}
	if domain == "" {
		return ""
	}
	if !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
		domain = "https://" + strings.TrimPrefix(domain, "//")
	}
	domain = strings.TrimRight(domain, "/")
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri
	}
	return domain + uri
}

func parseStreamRawInt(raw json.RawMessage) (int, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) || bytes.Equal(b, []byte(`""`)) {
		return 0, false
	}
	var v flexInt
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, false
	}
	return v.Int(), true
}

func parseStreamRawString(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return ""
	}
	var s flexString
	if err := json.Unmarshal(b, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s.String())
}

func parseStreamSentencePart(raw json.RawMessage) *StreamSentencePart {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	if b[0] == '[' {
		var elems []json.RawMessage
		if err := json.Unmarshal(b, &elems); err != nil {
			return nil
		}
		var picked []byte
		for _, elem := range elems {
			trimmed := bytes.TrimSpace(elem)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && trimmed[0] == '{' {
				picked = trimmed
				break
			}
		}
		if len(picked) == 0 {
			return nil
		}
		b = picked
	}
	if b[0] != '{' {
		return nil
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil || len(obj) == 0 {
		return nil
	}

	out := &StreamSentencePart{}
	// Fanqie sends start_para/start_para_off/end_para_off, start_para being
	// TitleParaIndex on the chapter title.
	for _, key := range []string{"start_para", "para_index", "para_idx", "para", "paragraph_index", "container_index"} {
		if rawVal, ok := obj[key]; ok {
			if idx, valid := parseStreamRawInt(rawVal); valid && idx >= 0 && idx < TitleParaIndex {
				out.ParaIndex = idx
				out.HasParaIndex = true
				break
			}
		}
	}
	hasStart := false
	for _, key := range []string{"start_para_off", "start_offset", "start", "offset"} {
		if rawVal, ok := obj[key]; ok {
			if n, valid := parseStreamRawInt(rawVal); valid {
				out.StartOffset = n
				hasStart = true
				break
			}
		}
	}
	hasEnd := false
	for _, key := range []string{"end_para_off", "end_offset", "end"} {
		if rawVal, ok := obj[key]; ok {
			if n, valid := parseStreamRawInt(rawVal); valid {
				out.EndOffset = n
				hasEnd = true
				break
			}
		}
	}
	for _, key := range []string{"text", "sentence_text", "content"} {
		if rawVal, ok := obj[key]; ok {
			if txt := parseStreamRawString(rawVal); txt != "" {
				out.Text = txt
				break
			}
		}
	}

	if !out.HasParaIndex && !hasStart && !hasEnd && out.Text == "" {
		return nil
	}
	return out
}

func parseStreamTTSResponse(req StreamTTSRequest, data json.RawMessage, now time.Time) (*StreamTTSResponse, error) {
	var raw appStreamTTSDataRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("fq: parse streamtts/item: %w", err)
	}

	out := &StreamTTSResponse{
		BookID:              strings.TrimSpace(req.BookID),
		ItemID:              strings.TrimSpace(req.ItemID),
		ToneID:              req.ToneID,
		NotSupportAudioSync: raw.NotSupportAudioSync.Bool(),
	}

	if offRaw := bytes.TrimSpace(raw.OffAudioInfo); len(offRaw) > 0 && !bytes.Equal(offRaw, []byte("null")) && offRaw[0] == '{' {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(offRaw, &probe); err != nil {
			return nil, fmt.Errorf("fq: parse streamtts off_audio_info: %w", err)
		}
		if len(probe) > 0 {
			wrapped := make([]byte, 0, len(offRaw)+2)
			wrapped = append(wrapped, '[')
			wrapped = append(wrapped, offRaw...)
			wrapped = append(wrapped, ']')
			items, err := parseAppAudioPlayInfo(out.BookID, []string{out.ItemID}, out.ToneID, wrapped, now)
			if err != nil {
				return nil, err
			}
			if len(items) > 0 {
				item := items[0]
				out.OffAudio = &item
			}
		}
	}

	if sa := raw.StreamAudioInfo; sa != nil {
		domain := strings.TrimSpace(sa.Domain)
		reqGap := sa.ReqGapMS.Int()
		if reqGap < 0 {
			reqGap = 0
		}

		encKey := strings.TrimSpace(sa.EncryptionKey)
		var decryptKey []byte
		if encKey != "" {
			if unwrapped, err := UnwrapAudioKey(encKey); err == nil {
				decryptKey = unwrapped
			} else if len(encKey) == 32 {
				if rawHex, herr := hex.DecodeString(encKey); herr == nil && len(rawHex) == 16 {
					decryptKey = rawHex
				}
			}
		}

		info := &StreamAudioInfo{
			TaskID:                 strings.TrimSpace(sa.TaskID),
			Domain:                 domain,
			IsEnd:                  sa.IsEnd.Bool(),
			Status:                 sa.Status.Int(),
			ReqGapMS:               reqGap,
			CryptStatus:            sa.CryptStatus.Int(),
			EncryptionKey:          encKey,
			EncryptionKeyVer:       sa.EncryptionKeyVer.Int64(),
			DecryptKey:             decryptKey,
			ContentMD5:             strings.TrimSpace(sa.ContentMD5),
			PredictAudioDurationMS: sa.PredictAudioDurationMS.Int64(),
		}
		if len(sa.AudioDatas) > 0 {
			info.Segments = make([]StreamAudioSegment, 0, len(sa.AudioDatas))
			for _, seg := range sa.AudioDatas {
				uri := strings.TrimSpace(seg.URI)
				segURL := resolveStreamSegmentURL(domain, uri)
				if segURL == "" && strings.TrimSpace(seg.URL) != "" {
					segURL = resolveStreamSegmentURL(domain, seg.URL)
				}
				info.Segments = append(info.Segments, StreamAudioSegment{
					PartNo:            seg.PartNo.Int(),
					SentenceIndex:     seg.SentenceIndex.Int(),
					DurationMS:        seg.DurationMS.Int64(),
					PredictDurationMS: seg.PredictDurationMS.Int64(),
					URI:               uri,
					URL:               segURL,
					SentencePart:      parseStreamSentencePart(seg.SentencePart),
				})
			}
		}
		out.StreamAudio = info
	}

	if usp := raw.UserSelectPoint; usp != nil {
		var sp json.RawMessage
		if trimmed := bytes.TrimSpace(usp.StartPoint); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			sp = append(json.RawMessage(nil), trimmed...)
		}
		out.UserSelectPoint = &StreamUserSelectPoint{
			TTSSentenceIndex: usp.TTSSentenceIndex.Int(),
			StartPoint:       sp,
		}
	}

	return out, nil
}

// --- appClient streamtts endpoint ---

func isStreamTTSUnauthAPIError(apiErr *appAPIError) bool {
	if apiErr == nil {
		return false
	}
	if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden {
		return true
	}
	switch apiErr.Code {
	case http.StatusUnauthorized, cloudCodeShelfUnauth, cloudCodeNoUserInfo, commentCodeNotLoggedIn:
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(apiErr.Message))
	return strings.Contains(apiErr.Message, "未登录") ||
		strings.Contains(apiErr.Message, "请登录") ||
		strings.Contains(msg, "unauth") ||
		strings.Contains(msg, "not login") ||
		strings.Contains(msg, "login required")
}

func classifyStreamTTSError(resp *http.Response, userCookie string, err error) error {
	if err == nil {
		return nil
	}
	// Preserve retryable device errors and explicit 102049 account gate errors.
	if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) || errors.Is(err, ErrStreamTTSAccountGate) {
		return err
	}
	agwLoggedOut := resp != nil && strings.TrimSpace(resp.Header.Get("x-tt-agw-login")) == "0"
	var apiErr *appAPIError
	// A signed-out request always carries x-tt-agw-login: 0, so only an
	// answer without a code of its own (such as 102040 tone unavailable)
	// reads as the account gate.
	if agwLoggedOut && userCookie == "" && !(errors.As(err, &apiErr) && apiErr.Code != 0) {
		return fmt.Errorf("%w: %v", ErrStreamTTSAccountGate, err)
	}
	if userCookie != "" && errors.As(err, &apiErr) {
		if apiErr.Status == http.StatusUnauthorized || (agwLoggedOut && isStreamTTSUnauthAPIError(apiErr)) {
			return fmt.Errorf("%w: %v", ErrAuthRequired, err)
		}
	}
	return err
}

func (c *appClient) streamTTSItemOnce(ctx context.Context, payload streamTTSRequestBody, req StreamTTSRequest, userCookie, userID string) (*StreamTTSResponse, error) {
	resp, data, err := c.postWithCookie(ctx, streamTTSItemPath, nil, payload, userCookie)
	if err != nil {
		return nil, classifyStreamTTSError(resp, userCookie, err)
	}
	parsed, err := parseStreamTTSResponse(req, data, c.now())
	if err != nil {
		return nil, err
	}
	if parsed.StreamAudio != nil && parsed.StreamAudio.CryptStatus == 2 {
		if _, err := c.ensureContentKeyWithAuth(ctx, userID, parsed.StreamAudio.EncryptionKeyVer, userCookie); err != nil {
			return nil, err
		}
		resp, data, err = c.postWithCookie(ctx, streamTTSItemPath, nil, payload, userCookie)
		if err != nil {
			return nil, classifyStreamTTSError(resp, userCookie, err)
		}
		parsed, err = parseStreamTTSResponse(req, data, c.now())
		if err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

// StreamTTSItem invokes POST /reading/media/streamtts/item/ with logged-in
// cookies, retrying once with a fresh device on empty-body throttle/rejection
// and once after /reading/crypt/registerkey when crypt_status=2.
func (c *appClient) StreamTTSItem(ctx context.Context, req StreamTTSRequest, userCookie, userID string) (*StreamTTSResponse, error) {
	bookIDStr := strings.TrimSpace(req.BookID)
	itemIDStr := strings.TrimSpace(req.ItemID)
	bookID, err := strconv.ParseInt(bookIDStr, 10, 64)
	if err != nil || bookID <= 0 {
		return nil, fmt.Errorf("%w: invalid book_id %q", ErrInvalidID, bookIDStr)
	}
	itemID, err := strconv.ParseInt(itemIDStr, 10, 64)
	if err != nil || itemID <= 0 {
		return nil, fmt.Errorf("%w: invalid item_id %q", ErrInvalidID, itemIDStr)
	}
	toneID := req.ToneID
	if toneID <= 0 {
		toneID = DefaultAudioToneID
	}

	reqCopy := req
	reqCopy.BookID = bookIDStr
	reqCopy.ItemID = itemIDStr
	reqCopy.ToneID = toneID
	reqCopy.TaskID = strings.TrimSpace(req.TaskID)

	payload := streamTTSRequestBody{
		BookID:                  bookID,
		ItemID:                  itemID,
		ToneID:                  toneID,
		TaskID:                  reqCopy.TaskID,
		StartPoint:              reqCopy.StartPoint,
		StartPointV2:            reqCopy.StartPointV2,
		IsLocalBook:             reqCopy.IsLocalBook,
		BlockReaderSentencePart: reqCopy.BlockReaderSentencePart,
	}

	res, err := c.streamTTSItemOnce(ctx, payload, reqCopy, userCookie, userID)
	if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) {
		c.resetDevice()
		res, err = c.streamTTSItemOnce(ctx, payload, reqCopy, userCookie, userID)
	}
	return res, err
}
