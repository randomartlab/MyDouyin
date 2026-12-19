package core

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"douyin/internal/live"
	"douyin/internal/plugin"
)

// The phone's web remote: the TV shows remoteWebUrl as a QR code, and the
// phone's browser pushes searches, links, sources, a proxy, cookies and
// remote keys to the TV without an app or typing on the TV.

//go:embed remote.html
var remoteHTML []byte

func (c *Core) remoteRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /remote", func(w http.ResponseWriter, r *http.Request) {
		if !c.remoteAuthorized(r) {
			http.Error(w, "二维码已失效，请在电视上重新打开手机助手", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(remoteHTML)
		// The TV shows that the scan reached it (#306).
		c.env.events.Emit(EvToast, map[string]string{"message": "手机已连接扫码助手", "level": "info"})
	})
	mux.HandleFunc("GET /remote/diagnostics", c.serveRemoteDiagnosticsHTML)
	h := func(pattern string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !c.remoteAuthorized(r) {
				writeError(w, &Error{Status: http.StatusForbidden, Code: "unauthorized", Message: "二维码已失效", Action: ActionNone})
				return
			}
			c.handle(fn)(w, r)
		})
	}
	h("GET /remote/api/diagnostics", c.remoteDiagnostics)
	h("GET /remote/api/modes", c.usingModes(c.listModes))
	h("GET /api/v1/modes", c.usingModes(c.listModes))
	h("POST /remote/api/search", c.remoteSearch)
	h("POST /remote/api/open", c.remoteOpen)
	h("POST /remote/api/live", c.usingModes(c.remoteLive))
	h("POST /remote/api/source", c.usingModes(c.remoteSource))
	h("POST /remote/api/proxy", c.usingModes(c.remoteProxy))
	h("POST /remote/api/cookie", c.usingModes(c.remoteCookie))
	h("POST /remote/api/key", c.remotePressKey)
	// The page checks the TV is still there, for its connection line.
	h("POST /remote/api/ping", func(*http.Request) (any, error) {
		return map[string]any{"ok": true, "name": c.cfg.DeviceName}, nil
	})
	return mux
}

// remoteAuthorized checks the remote's key, which the QR code's URL holds
// and the page sends back with each request.
func (c *Core) remoteAuthorized(r *http.Request) bool {
	k := r.URL.Query().Get("k")
	if h := r.Header.Get("X-Remote-Key"); h != "" {
		k = h
	}
	return k != "" && subtle.ConstantTimeCompare([]byte(k), []byte(c.remoteKey)) == 1
}

func (c *Core) remoteSearch(r *http.Request) (any, error) {
	var body struct {
		Query string `json:"query"`
		Mode  string `json:"mode"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	body.Query = strings.TrimSpace(body.Query)
	if body.Query == "" {
		return nil, errBadRequest("搜索词是空的")
	}
	if _, ok := c.parseMode(body.Mode); !ok {
		body.Mode = "all"
	}
	c.env.events.Emit(EvRemoteSearch, map[string]string{"query": body.Query, "mode": body.Mode})
	return map[string]bool{"ok": true}, nil
}

func (c *Core) remoteOpen(r *http.Request) (any, error) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	target, ok := c.parseOpen(body.Text)
	if !ok {
		q, mode := c.parseOpenSearchFallback(body.Text)
		if q == "" {
			return nil, errBadRequest("内容是空的")
		}
		c.env.events.Emit(EvRemoteSearch, map[string]string{"query": q, "mode": mode})
		return map[string]any{"ok": true, "searched": true, "mode": mode}, nil
	}
	c.env.events.Emit(EvRemoteOpen, target)
	return map[string]any{"ok": true, "source": target.Source, "id": target.ID}, nil
}

// openTarget is remote.open's payload.
type openTarget struct {
	Source Mode   `json:"source"`
	ID     string `json:"id"`
	URL    string `json:"url,omitempty"`
}

var (
	reBV      = regexp.MustCompile(`\b(BV[0-9A-Za-z]{10})\b`)
	reURL     = regexp.MustCompile(`https?://[^\s<>"'，。]+`)
	reYTID    = regexp.MustCompile(`^[0-9A-Za-z_-]{11}$`)
	reDigits  = regexp.MustCompile(`^\d{8,}$`)
	reXMNum   = regexp.MustCompile(`^\d+$`)
	reAVID    = regexp.MustCompile(`(?i)\bav(\d+)\b`)
	reDYVideo = regexp.MustCompile(`/(?:video|note)/(\d+)`)
)

func (c *Core) parseOpen(text string) (openTarget, bool) {
	return parseOpenWithPlugins(text, c.plugins)
}

func (c *Core) parseOpenSearchFallback(text string) (query, mode string) {
	return parseOpenSearchFallbackWithPlugins(text, c.plugins)
}

// parseOpen reads what a phone shared: a BV or av number, or a link to a
// video on one of the modes' sites (a share text with words around it is
// fine). Short links (b23.tv, v.douyin.com, vm.tiktok.com) go as url, for
// the mode to resolve.
func parseOpen(text string) (openTarget, bool) {
	return parseOpenWithPlugins(text, nil)
}

func parseOpenWithPlugins(text string, reg *plugin.Registry) (openTarget, bool) {
	text = strings.TrimSpace(text)
	if m := reBV.FindStringSubmatch(text); m != nil {
		return openTarget{Source: ModeBili, ID: m[1]}, true
	}
	raw := reURL.FindString(text)
	if raw == "" {
		if reg != nil {
			if pid, itemID, _, _, ok := reg.MatchOpen(text); ok && itemID != "" {
				return openTarget{Source: Mode(pid), ID: itemID}, true
			}
		}
		if m := reAVID.FindStringSubmatch(text); m != nil {
			return openTarget{Source: ModeBili, ID: "av" + m[1]}, true
		}
		if parsed := live.ParseInput(text, ""); isPlayableParsedLive(parsed) {
			return openTarget{Source: ModeLive, ID: encodeLiveRoomID(parsed.Platform, parsed.RoomID)}, true
		}
		return openTarget{}, false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return openTarget{}, false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case host == "huya.com" || strings.HasSuffix(host, ".huya.com") ||
		host == "douyu.com" || strings.HasSuffix(host, ".douyu.com") ||
		host == "live.bilibili.com" || host == "live.douyin.com":
		parsed := live.ParseInput(raw, "")
		if isPlayableParsedLive(parsed) {
			return openTarget{Source: ModeLive, ID: encodeLiveRoomID(parsed.Platform, parsed.RoomID), URL: raw}, true
		}
		if parsed.NeedsShortResolve {
			return openTarget{Source: ModeLive, URL: raw}, true
		}
	case host == "youtu.be" && reYTID.MatchString(segs[0]):
		return openTarget{Source: ModeYouTube, ID: segs[0]}, true
	case host == "youtube.com" || host == "music.youtube.com":
		if v := u.Query().Get("v"); reYTID.MatchString(v) {
			return openTarget{Source: ModeYouTube, ID: v}, true
		}
		if len(segs) == 2 && (segs[0] == "shorts" || segs[0] == "live") && reYTID.MatchString(segs[1]) {
			return openTarget{Source: ModeYouTube, ID: segs[1]}, true
		}
	case host == "b23.tv" || host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com"):
		return openTarget{Source: ModeBili, URL: raw}, true
	case host == "douyin.com" || strings.HasSuffix(host, ".douyin.com") || host == "iesdouyin.com" || strings.HasSuffix(host, ".iesdouyin.com"):
		if m := reDYVideo.FindStringSubmatch(u.Path); m != nil {
			return openTarget{Source: ModeDouyin, ID: m[1], URL: raw}, true
		}
		if id := u.Query().Get("modal_id"); reDigits.MatchString(id) {
			return openTarget{Source: ModeDouyin, ID: id, URL: raw}, true
		}
		return openTarget{Source: ModeDouyin, URL: raw}, true
	case host == "tiktok.com" || strings.HasSuffix(host, ".tiktok.com"):
		if m := reDYVideo.FindStringSubmatch(u.Path); m != nil {
			return openTarget{Source: ModeTikTok, ID: m[1], URL: raw}, true
		}
		return openTarget{Source: ModeTikTok, URL: raw}, true
	case host == "fanqienovel.com" || strings.HasSuffix(host, ".fanqienovel.com"):
		if len(segs) >= 2 && segs[0] == "page" && reXMNum.MatchString(segs[1]) {
			return openTarget{Source: ModeFanqie, ID: segs[1], URL: raw}, true
		}
	case host == "ximalaya.com" || strings.HasSuffix(host, ".ximalaya.com") || host == "xmly.com" || strings.HasSuffix(host, ".xmly.com"):
		return parseXimalayaOpen(u, segs, raw), true
	}
	if reg != nil {
		for _, m := range reg.ContentManifests() {
			if m.MatchesHost(u.Hostname()) {
				if itemID, _, _, matched := m.MatchOpen(raw); matched && itemID != "" {
					return openTarget{Source: Mode(m.ID), ID: itemID, URL: raw}, true
				}
				return openTarget{}, false
			}
		}
	}
	// Any other link: a stream or page MyTV may play.
	return openTarget{Source: ModeTVBox, URL: raw}, true
}

func parseXimalayaOpen(u *url.URL, segs []string, raw string) openTarget {
	var albumID, soundID string
	for i := 0; i < len(segs); i++ {
		switch strings.ToLower(segs[i]) {
		case "album":
			if i+1 < len(segs) && reXMNum.MatchString(segs[i+1]) {
				albumID = segs[i+1]
				if i+2 < len(segs) && reXMNum.MatchString(segs[i+2]) {
					soundID = segs[i+2]
				}
			}
		case "sound":
			if i+1 < len(segs) && reXMNum.MatchString(segs[i+1]) {
				soundID = segs[i+1]
			}
		}
	}
	// Category path style: /{categoryPinyin}/{albumId}[/{soundId}]
	if albumID == "" && soundID == "" && len(segs) >= 2 && !reXMNum.MatchString(segs[0]) && reXMNum.MatchString(segs[1]) {
		albumID = segs[1]
		if len(segs) >= 3 && reXMNum.MatchString(segs[2]) {
			soundID = segs[2]
		}
	}
	q := u.Query()
	if albumID == "" {
		if v := q.Get("albumId"); reXMNum.MatchString(v) {
			albumID = v
		} else if v := q.Get("album_id"); reXMNum.MatchString(v) {
			albumID = v
		}
	}
	if soundID == "" {
		if v := q.Get("trackId"); reXMNum.MatchString(v) {
			soundID = v
		} else if v := q.Get("soundId"); reXMNum.MatchString(v) {
			soundID = v
		}
	}
	switch {
	case albumID != "" && soundID != "":
		return openTarget{Source: ModeXimalaya, ID: albumID + ":" + soundID, URL: raw}
	case albumID != "":
		return openTarget{Source: ModeXimalaya, ID: albumID, URL: raw}
	case soundID != "":
		return openTarget{Source: ModeXimalaya, ID: "sound:" + soundID, URL: raw}
	default:
		return openTarget{Source: ModeXimalaya, URL: raw}
	}
}

func parseOpenSearchFallbackWithPlugins(text string, reg *plugin.Registry) (query, mode string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "all"
	}
	if reg != nil {
		if raw := reURL.FindString(trimmed); raw != "" {
			if u, err := url.Parse(raw); err == nil {
				for _, m := range reg.ContentManifests() {
					if !m.MatchesHost(u.Hostname()) {
						continue
					}
					if _, _, sq, matched := m.MatchOpen(raw); matched && sq != "" {
						return sq, m.ID
					}
					if around := strings.TrimSpace(strings.Replace(trimmed, raw, "", 1)); around != "" {
						return around, m.ID
					}
				}
			}
		}
	}
	return trimmed, "all"
}

func (c *Core) remoteSource(r *http.Request) (any, error) {
	var in TVSourceInput
	if err := decodeBody(r, &in); err != nil {
		return nil, err
	}
	return c.addTVSource(r.Context(), in)
}

func (c *Core) remoteProxy(r *http.Request) (any, error) {
	var body struct {
		ProxyURL string `json:"proxyUrl"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	patch, _ := json.Marshal(map[string]string{"proxyUrl": strings.TrimSpace(body.ProxyURL)})
	s, err := c.applySettings(patch)
	if err != nil {
		return nil, err
	}
	c.env.events.Emit(EvRemoteProxy, map[string]string{"proxyUrl": s.ProxyURL})
	return map[string]bool{"ok": true}, nil
}

func (c *Core) remoteLive(r *http.Request) (any, error) {
	var body struct {
		Text   string `json:"text"`
		Action string `json:"action"` // "play", "follow", or "both" (default "play")
		Name   string `json:"name"`
		Group  string `json:"group"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(body.Text)
	if raw == "" {
		return nil, errBadRequest("请先粘贴直播间链接、分享口令或房间号")
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "" {
		action = "play"
	}
	if action != "play" && action != "follow" && action != "both" {
		return nil, errBadRequest("未知操作：" + body.Action)
	}

	a, err := c.modeLocked(ModeLive)
	if err != nil {
		return nil, err
	}
	lm := a.(*liveMode)

	var (
		platform      live.Platform
		roomID        string
		suggestedName string
		suggestedCat  string
	)
	if p, rid, perr := parseLiveRoomID(raw); perr == nil {
		platform, roomID = p, rid
	} else {
		parsed, rerr := lm.hub.ResolveInput(r.Context(), raw, "")
		if rerr != nil || !isPlayableParsedLive(parsed) {
			msg := parsed.Reason
			if msg == "" {
				msg = "未能识别虎牙 / 斗鱼 / B站 / 抖音直播间"
			}
			return nil, errBadRequest(msg)
		}
		platform, roomID = parsed.Platform, parsed.RoomID
		suggestedName, suggestedCat = parsed.SuggestedName, parsed.SuggestedCategory
	}

	sctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	st, serr := lm.hub.CheckStatus(sctx, platform, roomID)
	cancel()
	if serr != nil {
		st = live.RoomStatus{
			Platform: platform,
			RoomID:   roomID,
			Title:    suggestedName,
			Anchor:   suggestedName,
			Category: suggestedCat,
			State:    live.StateUnknown,
		}
	}

	name := firstNonEmptyString(
		strings.TrimSpace(body.Name),
		st.Anchor,
		suggestedName,
		st.Title,
		livePlatformLabel(platform)+" "+roomID,
	)
	group := strings.TrimSpace(body.Group)
	var savedCh *live.Channel
	added := false

	if action == "follow" || action == "both" {
		fs := lm.hub.Follows()
		if fs == nil {
			return nil, ErrUnsupported("关注存储未初始化")
		}
		if group == "" {
			groups := fs.Groups()
			group = live.MatchGroup(firstNonEmptyString(st.Category, suggestedCat), st.Title, name, groups)
			if group == "" {
				group = live.FallbackGroup(groups)
			}
		}
		ch, wasAdded, aerr := fs.Add(live.Channel{
			Platform:     platform,
			RoomID:       roomID,
			Name:         name,
			Group:        group,
			URL:          live.CanonicalURL(platform, roomID),
			RemarkLocked: strings.TrimSpace(body.Name) != "",
			GroupLocked:  strings.TrimSpace(body.Group) != "",
		})
		if aerr != nil {
			return nil, aerr
		}
		savedCh = &ch
		added = wasAdded
		name, group = ch.Name, ch.Group
		if action == "follow" {
			toastMsg := "已添加直播关注：" + ch.Name
			if !wasAdded {
				toastMsg = "直播间已在关注列表：" + ch.Name
			}
			c.env.events.Emit(EvToast, map[string]string{"message": toastMsg, "level": "info"})
		}
	} else {
		_, savedCh = lm.findFollowed(platform, roomID)
	}

	playNow := action == "play" || action == "both"
	card := lm.statusCard(platform, roomID, st, savedCh)
	if strings.TrimSpace(body.Name) != "" {
		card.Author = strings.TrimSpace(body.Name)
		if st.Title == "" {
			card.Title = card.Author
		}
	}
	if playNow {
		c.env.events.Emit(EvHandoff, map[string]any{
			"card":        card,
			"positionSec": 0,
			"episode":     0,
		})
	}

	return map[string]any{
		"ok":       true,
		"id":       card.ID,
		"platform": platform,
		"roomId":   roomID,
		"name":     name,
		"group":    group,
		"added":    added,
		"playing":  playNow,
	}, nil
}

func (c *Core) remoteCookie(r *http.Request) (any, error) {
	var body struct {
		Mode string          `json:"mode"`
		Data json.RawMessage `json:"data"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	modeRaw, subPlatform, hasSub := strings.Cut(strings.TrimSpace(body.Mode), ":")
	m, ok := c.parseMode(modeRaw)
	if !ok {
		return nil, errBadRequest("请选择要登录的模式")
	}
	a, err := c.modeLocked(m)
	if err != nil {
		return nil, err
	}
	data := []byte(body.Data)
	var s string // pasted text arrives as a JSON string
	if json.Unmarshal(body.Data, &s) == nil {
		data = []byte(s)
	}
	if m == ModeLive && hasSub && subPlatform != "" {
		trimmed := strings.TrimSpace(string(data))
		var wrapped map[string]any
		if strings.HasPrefix(trimmed, "[") {
			wrapped = map[string]any{"platform": subPlatform, "cookies": json.RawMessage(trimmed)}
		} else {
			wrapped = map[string]any{"platform": subPlatform, "cookie": trimmed}
		}
		if b, merr := json.Marshal(wrapped); merr == nil {
			data = b
		}
	}
	st, err := c.importAuth(r.Context(), m, a, data)
	if err != nil {
		return nil, err
	}
	c.env.events.Emit(EvToast, map[string]string{"message": c.modeMetaOf(m).Label + " 已导入登录", "level": "info"})
	return st, nil
}

var remoteKeys = map[string]bool{"up": true, "down": true, "left": true, "right": true, "ok": true, "back": true, "menu": true, "play_pause": true}

func (c *Core) remotePressKey(r *http.Request) (any, error) {
	var body struct {
		Key string `json:"key"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if !remoteKeys[body.Key] {
		return nil, errBadRequest("未知按键：" + body.Key)
	}
	c.env.events.Emit(EvRemoteKey, map[string]string{"key": body.Key})
	return map[string]bool{"ok": true}, nil
}
