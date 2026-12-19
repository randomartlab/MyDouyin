package yt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrLiveChatUnavailable = errors.New("yt: live chat unavailable")
	ErrLiveChatRequest     = errors.New("yt: live chat request failed")
)

// LiveChatMessage is a public message received from a live stream's chat.
type LiveChatMessage struct {
	ID     string
	User   string
	Text   string
	At     time.Time
	Paid   bool
	Amount string
}

type liveChatSession struct{ version, visitor, cookie string }

// LiveChat polls YouTube's read-only WEB live chat endpoint until cancellation,
// chat termination, or repeated request failures. Callbacks run synchronously;
// callers should keep them short. No messages are sent to the stream.
func (c *Client) LiveChat(ctx context.Context, videoID string, onMessage func(LiveChatMessage), onStatus func(bool, error)) error {
	status := func(connected bool, err error) {
		if onStatus != nil {
			onStatus(connected, err)
		}
	}
	fail := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status(false, err)
		return err
	}
	if !videoIDRe.MatchString(videoID) {
		return fail(ErrLiveChatUnavailable)
	}
	c.mu.RLock()
	s := liveChatSession{version: c.clientVersion, visitor: c.visitorData}
	c.mu.RUnlock()
	if s.version == "" {
		s.version = defaultClientVersion
	}
	if c.cfg.WebCookies != nil {
		s.cookie = c.cfg.WebCookies()
	}
	var page string
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		page, err = c.fetchPageAs(ctx, "/live_chat?v="+url.QueryEscape(videoID)+"&is_popout=1", s.cookie)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status(false, ErrLiveChatRequest)
		if attempt == 3 {
			return ErrLiveChatRequest
		}
		if err = liveChatWait(ctx, time.Second*time.Duration(1<<attempt)); err != nil {
			return err
		}
	}
	cfg, _ := extractYTCfg(page)
	if v := asString(cfg["INNERTUBE_CLIENT_VERSION"]); v != "" {
		s.version = v
	}
	if v := asString(cfg["VISITOR_DATA"]); v != "" {
		s.visitor = v
	}
	var doc map[string]any
	for _, marker := range []string{"ytInitialData = ", "ytInitialData=", "ytInitialData =", "window[\"ytInitialData\"] = "} {
		if raw := extractJSONObject(page, marker); raw != nil && json.Unmarshal(raw, &doc) == nil {
			break
		}
	}
	renderer := liveChatFindRenderer(doc)
	if renderer == nil || renderer["isReplay"] == true {
		return fail(ErrLiveChatUnavailable)
	}
	token, delay := liveChatContinuation(renderer)
	// The second entry of this fixed WEB selector is unfiltered live chat;
	// matching localized labels would otherwise leave users in Top chat.
	menu := asSlice(getPath(renderer, "header", "liveChatHeaderRenderer", "viewSelector", "sortFilterSubMenuRenderer", "subMenuItems"))
	if len(menu) == 2 {
		if live := asMap(getPath(menu[1], "continuation")); live != nil {
			if next, _ := liveChatContinuation(map[string]any{"continuations": []any{live}}); next != "" {
				token = next
			}
		}
	}
	if token == "" {
		return fail(ErrLiveChatUnavailable)
	}
	connected := false
	seen := make(map[string]bool)
	var ids []string
	emit := func(r map[string]any) {
		for _, m := range liveChatMessages(r, c.now()) {
			if ctx.Err() != nil {
				return
			}
			if m.ID == "" || seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			ids = append(ids, m.ID)
			if len(ids) > 2048 {
				delete(seen, ids[0])
				ids = ids[1:]
			}
			if onMessage != nil {
				onMessage(m)
			}
		}
	}
	failures := 0
	for {
		if err := liveChatWait(ctx, delay); err != nil {
			return err
		}
		result, err := c.liveChatPoll(ctx, s, token)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			status(false, ErrLiveChatRequest)
			failures++
			if failures >= 4 {
				return ErrLiveChatRequest
			}
			delay = time.Second * time.Duration(1<<(failures-1))
			continue
		}
		r := asMap(getPath(result, "continuationContents", "liveChatContinuation"))
		if r == nil {
			return fail(ErrLiveChatUnavailable)
		}
		next, wait := liveChatContinuation(r)
		if next == "" {
			return fail(ErrLiveChatUnavailable)
		}
		if !connected || failures > 0 {
			status(true, nil)
		}
		if !connected {
			emit(renderer)
			connected = true
		}
		failures = 0
		if v := asString(getPath(result, "responseContext", "visitorData")); v != "" {
			s.visitor = v
		}
		emit(r)
		token, delay = next, wait
	}
}

func liveChatWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) liveChatPoll(ctx context.Context, s liveChatSession, token string) (map[string]any, error) {
	client := map[string]any{"clientName": "WEB", "clientVersion": s.version, "hl": "zh-CN", "gl": "US"}
	if s.visitor != "" {
		client["visitorData"] = s.visitor
	}
	raw, _ := json.Marshal(map[string]any{"context": map[string]any{"client": client}, "continuation": token})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/youtubei/v1/live_chat/get_live_chat?prettyPrint=false", bytes.NewReader(raw))
	if err != nil {
		return nil, ErrLiveChatRequest
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Origin", defaultBaseURL)
	req.Header.Set("Referer", defaultBaseURL+"/live_chat")
	req.Header.Set("X-YouTube-Client-Name", "1")
	req.Header.Set("X-YouTube-Client-Version", s.version)
	if s.visitor != "" {
		req.Header.Set("X-Goog-Visitor-Id", s.visitor)
	}
	if s.cookie != "" {
		req.Header.Set("Cookie", s.cookie)
	}
	resp, err := c.doSensitive(req)
	if err != nil {
		return nil, ErrLiveChatRequest
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, ErrLiveChatRequest
	}
	raw, err = io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		return nil, ErrLiveChatRequest
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil || out["error"] != nil {
		return nil, ErrLiveChatRequest
	}
	return out, nil
}

func liveChatFindRenderer(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		if r := asMap(x["liveChatRenderer"]); r != nil {
			return r
		}
		for _, child := range x {
			if r := liveChatFindRenderer(child); r != nil {
				return r
			}
		}
	case []any:
		for _, child := range x {
			if r := liveChatFindRenderer(child); r != nil {
				return r
			}
		}
	}
	return nil
}

func liveChatContinuation(r map[string]any) (string, time.Duration) {
	for _, entry := range asSlice(r["continuations"]) {
		for _, key := range []string{"invalidationContinuationData", "timedContinuationData", "reloadContinuationData"} {
			data := asMap(getPath(entry, key))
			token := asString(data["continuation"])
			if token != "" {
				delay := time.Duration(asInt(data["timeoutMs"])) * time.Millisecond
				if delay < time.Second {
					delay = time.Second
				}
				if delay > 15*time.Second {
					delay = 15 * time.Second
				}
				return token, delay
			}
		}
	}
	return "", time.Second
}

func liveChatMessages(r map[string]any, now time.Time) []LiveChatMessage {
	var result []LiveChatMessage
	add := func(item any) {
		for _, kind := range []string{"liveChatTextMessageRenderer", "liveChatPaidMessageRenderer", "liveChatPaidStickerRenderer", "liveChatMembershipItemRenderer", "liveChatSponsorshipsGiftPurchaseAnnouncementRenderer", "liveChatSponsorshipsGiftRedemptionAnnouncementRenderer"} {
			m := asMap(getPath(item, kind))
			if m == nil {
				continue
			}
			text := liveChatText(m["message"])
			if text == "" {
				text = liveChatText(m["headerSubtext"])
			}
			if text == "" {
				text = liveChatText(m["headerPrimaryText"])
			}
			if text == "" {
				text = asString(getPath(m, "sticker", "accessibility", "accessibilityData", "label"))
			}
			if text == "" {
				continue
			}
			at := now
			if micros, err := strconv.ParseInt(asString(m["timestampUsec"]), 10, 64); err == nil && micros > 0 {
				at = time.UnixMicro(micros)
			}
			amount := liveChatText(m["purchaseAmountText"])
			result = append(result, LiveChatMessage{ID: asString(m["id"]), User: liveChatText(m["authorName"]), Text: text, At: at, Paid: kind == "liveChatPaidMessageRenderer" || kind == "liveChatPaidStickerRenderer", Amount: amount})
		}
	}
	for _, item := range asSlice(r["items"]) {
		add(item)
	}
	for _, action := range asSlice(r["actions"]) {
		if item := getPath(action, "addChatItemAction", "item"); item != nil {
			add(item)
		}
		if item := getPath(action, "replaceChatItemAction", "replacementItem"); item != nil {
			add(item)
		}
	}
	return result
}

func liveChatText(v any) string {
	m := asMap(v)
	if runs := asSlice(m["runs"]); len(runs) > 0 {
		var b strings.Builder
		for _, run := range runs {
			if text := asString(getPath(run, "text")); text != "" {
				b.WriteString(text)
				continue
			}
			emoji := getPath(run, "emoji")
			shortcuts := asSlice(getPath(emoji, "shortcuts"))
			if len(shortcuts) > 0 {
				b.WriteString(asString(shortcuts[0]))
				continue
			}
			if label := asString(getPath(emoji, "image", "accessibility", "accessibilityData", "label")); label != "" {
				b.WriteString(label)
				continue
			}
			b.WriteString(asString(getPath(emoji, "emojiId")))
		}
		return strings.TrimSpace(b.String())
	}
	return textOf(v)
}
