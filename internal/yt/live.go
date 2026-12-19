package yt

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

var errLiveData = errors.New("无法读取 YouTube 直播信息")

// ErrLivePlayerRequest distinguishes a failed account lookup from a player
// response that explicitly requests further verification.
var ErrLivePlayerRequest = errors.New("yt: live account player request failed")

// LiveChannel uses the public Streams tab, which accepts both /@handle and
// /channel/UC... and carries the stable channel ID even when nobody is live.
// Channel's Videos tab excludes streams on channels that separate the two.
func (c *Client) LiveChannel(ctx context.Context, id string) (ChannelInfo, error) {
	path := "/channel/" + url.PathEscape(id)
	if strings.HasPrefix(id, "@") {
		path = "/" + url.PathEscape(id)
	}
	page, err := c.fetchPage(ctx, path+"/streams")
	if err != nil {
		return ChannelInfo{}, err
	}
	var doc map[string]any
	raw := extractJSONObject(page, "ytInitialData = ")
	if raw == nil {
		raw = extractJSONObject(page, "ytInitialData=")
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ChannelInfo{}, errLiveData
	}
	for _, alert := range asSlice(doc["alerts"]) {
		if getPath(alert, "alertRenderer", "type") == "ERROR" {
			return ChannelInfo{}, errLiveData
		}
	}
	md := asMap(getPath(doc, "metadata", "channelMetadataRenderer"))
	header := asMap(getPath(doc, "header", "c4TabbedHeaderRenderer"))
	pageHeader := getPath(doc, "header", "pageHeaderRenderer", "content", "pageHeaderViewModel")
	info := ChannelInfo{
		ID:     cmp.Or(asString(md["externalId"]), asString(header["channelId"])),
		Name:   cmp.Or(asString(md["title"]), asString(header["title"]), textOf(getPath(pageHeader, "title", "dynamicTextViewModel", "text"))),
		Avatar: cmp.Or(bestThumbnail(md["avatar"]), bestThumbnail(header["avatar"]), bestThumbnail(getPath(pageHeader, "image", "decoratedAvatarViewModel", "avatar", "avatarViewModel", "image"))),
	}
	if info.ID == "" {
		canonical := cmp.Or(asString(md["channelUrl"]), asString(getPath(doc, "microformat", "microformatDataRenderer", "urlCanonical")))
		if u, err := url.Parse(canonical); err == nil && strings.HasPrefix(u.Path, "/channel/UC") {
			info.ID, _, _ = strings.Cut(strings.TrimPrefix(u.Path, "/channel/"), "/")
		}
	}
	if info.ID == "" && info.Name == "" {
		return ChannelInfo{}, errLiveData
	}
	// Ignore recommendations outside the selected tab. For channels without
	// a Streams tab YouTube can return the channel home page instead.
	tabs := asSlice(getPath(doc, "contents", "twoColumnBrowseResultsRenderer", "tabs"))
	hasStreamsTab := false
	for _, tab := range tabs {
		tabURL := asString(getPath(tab, "tabRenderer", "endpoint", "commandMetadata", "webCommandMetadata", "url"))
		hasStreamsTab = hasStreamsTab || strings.HasSuffix(strings.TrimRight(tabURL, "/"), "/streams")
	}
	for _, tab := range tabs {
		r := asMap(getPath(tab, "tabRenderer"))
		if r["selected"] != true {
			continue
		}
		tabURL := asString(getPath(r, "endpoint", "commandMetadata", "webCommandMetadata", "url"))
		if tabURL == "" || strings.HasSuffix(strings.TrimRight(tabURL, "/"), "/streams") {
			if r["content"] == nil {
				return ChannelInfo{}, errLiveData
			}
			var known bool
			info.Videos, known = collectLiveCards(r["content"])
			if !known {
				return ChannelInfo{}, errLiveData
			}
		} else if hasStreamsTab {
			// A redirect/partial response selected Home despite advertising a
			// Streams tab. That is not evidence that every stream is offline.
			return ChannelInfo{}, errLiveData
		}
		return info, nil
	}
	return ChannelInfo{}, errLiveData
}

// SearchLive applies YouTube's Live filter and still checks badges because
// recommendations and scheduled premieres can appear among search results.
func (c *Client) SearchLive(ctx context.Context, keyword string) ([]Video, error) {
	doc, err := c.postInnerTube(ctx, "search", map[string]any{
		"query": strings.TrimSpace(keyword), "params": "EgJAAQ==",
	})
	if err != nil {
		return nil, err
	}
	if doc["contents"] == nil {
		return nil, errLiveData
	}
	return liveCards(doc["contents"]), nil
}

func liveCards(root any) []Video {
	items, _ := collectLiveCards(root)
	return items
}

// A valid channel header says nothing about whether the video grid loaded.
// Keep unsupported/partial content distinguishable from a known empty grid.
func collectLiveCards(root any) ([]Video, bool) {
	var items []Video
	known := false
	seen := make(map[string]bool)
	var walk func(any)
	walk = func(node any) {
		switch x := node.(type) {
		case []any:
			for _, child := range x {
				walk(child)
			}
		case map[string]any:
			for _, key := range []string{"videoRenderer", "compactVideoRenderer", "gridVideoRenderer", "playlistVideoRenderer", "lockupViewModel", "tileRenderer"} {
				if card := asMap(x[key]); card != nil {
					var v Video
					var ok bool
					switch key {
					case "lockupViewModel":
						v, ok = parseLockupViewModel(card)
					case "tileRenderer":
						v, ok = parseTileRenderer(card)
					default:
						v, ok = parseLegacyVideoRenderer(card)
					}
					known = known || ok
					if ok && v.PlaylistID == "" && liveCardNow(card) && !seen[v.ID] {
						v.IsLive = true
						seen[v.ID] = true
						items = append(items, v)
					}
					return // Do not collect another video's embedded recommendations.
				}
			}
			if grid := asMap(x["richGridRenderer"]); grid != nil {
				if contents, ok := grid["contents"].([]any); ok && len(contents) == 0 {
					known = true
				}
			}
			if textOf(getPath(x, "messageRenderer", "text")) != "" {
				known = true
			}
			for key, child := range x {
				if key != "comments" && key != "liveChat" && key != "frameworkUpdates" {
					walk(child)
				}
			}
		}
	}
	walk(root)
	return items, known
}

func liveCardNow(card map[string]any) bool {
	live, scheduled := false, false
	var walk func(any)
	walk = func(node any) {
		switch x := node.(type) {
		case []any:
			for _, child := range x {
				walk(child)
			}
		case map[string]any:
			if x["isUpcoming"] == true || x["upcomingEventData"] != nil {
				scheduled = true
			}
			for _, key := range []string{"metadataBadgeRenderer", "thumbnailOverlayTimeStatusRenderer", "thumbnailBadgeViewModel"} {
				badge := asMap(x[key])
				if badge == nil {
					continue
				}
				style := cmp.Or(asString(badge["badgeStyle"]), asString(badge["style"]))
				if strings.Contains(style, "UPCOMING") {
					scheduled = true
				}
				switch style {
				case "LIVE", "BADGE_STYLE_TYPE_LIVE_NOW", "BADGE_STYLE_TYPE_LIVE", "THUMBNAIL_OVERLAY_BADGE_STYLE_LIVE":
					live = true
				case "":
					label := cmp.Or(asString(badge["label"]), textOf(badge["text"]))
					live = live || strings.EqualFold(label, "LIVE") || label == "直播"
				}
			}
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(card)
	return live && !scheduled
}

// LiveWatch preserves the machine playability status (Watch exposes its
// localized reason) and uses isLiveNow when YouTube supplies it. Replays and
// scheduled streams both have isLiveContent, which is not an on-air signal.
func (c *Client) LiveWatch(ctx context.Context, id string) (*WatchSession, error) {
	if !videoIDRe.MatchString(id) {
		return nil, errLiveData
	}
	wp, err := c.loadWatchPage(ctx, "/watch?v="+id+"&hl=zh-CN")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Device OAuth authorizes the TV client; it does not sign the browser's
	// anonymous watch page in. Try that same authenticated TV client when the
	// page is incomplete or still asks for sign-in after its web-cookie retry.
	// An OK public page needs no additional account request.
	account := false
	if (err != nil || playability(wp.player) == "" || wantsSignIn(wp.player)) && c.hasOAuth() {
		player, authErr := c.liveAccountPlayer(ctx, id, asInt(wp.ytCfg["STS"]))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(authErr, ErrNeedLogin) {
			return nil, authErr
		}
		if authErr == nil && playability(player) != "" {
			wp.player, err = player, nil
			account = true
		} else if err == nil {
			// An anonymous login prompt does not describe the result of a
			// failed authenticated request. Never display its raw transport error.
			return nil, ErrLivePlayerRequest
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Channel pages can work while /watch is rate limited or serves an
		// incomplete shell. The player API can still provide playback data,
		// or an explicit sign-in/restriction instead of a false offline state.
		player, apiErr := c.postInnerTube(ctx, "player", map[string]any{"videoId": id})
		if apiErr != nil || playability(player) == "" {
			return nil, err
		}
		wp.player = player
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	status := playability(wp.player)
	if status == "" {
		return nil, errLiveData
	}
	sess := &WatchSession{VideoID: id, LiveTV: account}
	populateWatchFromPlayer(sess, wp.player)
	// TV player responses omit presentation fields such as title and author.
	// The same video's watch page supplies them; never replace the player ID
	// or channel binding with a recommendation from the page.
	if account && sess.Detail.Title == "" {
		var initial map[string]any
		if raw := extractJSONObject(wp.html, "var ytInitialData = "); raw != nil && json.Unmarshal(raw, &initial) == nil {
			detail := VideoDetail{}
			parseWatchInitialData(initial, &detail)
			sess.Detail.Title, sess.Detail.Author = detail.Title, detail.Author
		}
		if sess.Detail.Title == "" {
			sess.Detail.Title = id
		}
	}
	if status != "OK" {
		sess.PlayabilityErr = status
	}
	vd := asMap(wp.player["videoDetails"])
	if returnedID := asString(vd["videoId"]); returnedID != "" && returnedID != id {
		return nil, errLiveData
	}
	if status == "OK" && (asString(vd["channelId"]) == "" || sess.Detail.Title == "") {
		return nil, errLiveData
	}
	if now, ok := getPath(wp.player, "microformat", "playerMicroformatRenderer", "liveBroadcastDetails", "isLiveNow").(bool); ok {
		sess.IsLive = now
	}
	if vd["isUpcoming"] == true || status != "OK" {
		sess.IsLive = false
	}
	sess.Detail.IsLive = sess.IsLive
	if sess.IsLive && sess.ServerABRURL != "" {
		signing := c.pageSigning(wp.html, wp.ytCfg, wp.ytCfgRaw)
		sess.PlayerJSURL = signing.PlayerJSURL
		if account {
			sess.ClientVersion = asString(getPath(c.tvContext(), "client", "clientVersion"))
		} else {
			sess.ClientVersion = cmp.Or(asString(wp.ytCfg["INNERTUBE_CLIENT_VERSION"]), defaultClientVersion)
			sess.VisitorData = asString(wp.ytCfg["VISITOR_DATA"])
			sess.YTCfgRaw, sess.BgChallenge = signing.YTCfgRaw, signing.BgChallenge
		}
	}
	return sess, nil
}

// liveAccountPlayer pins the account generation for the whole player lookup.
// An OAuth refresh may replace the token within that generation, but Logout or
// account switching must invalidate both pending retries and their responses.
func (c *Client) liveAccountPlayer(ctx context.Context, id string, sts int) (map[string]any, error) {
	tok, gen := c.oauthSession()
	current := func() bool {
		c.mu.RLock()
		defer c.mu.RUnlock()
		return c.sessionGen == gen && hasOAuthSession(c.session.OAuth)
	}
	access := func(ctx context.Context, force bool) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !current() {
			return "", ErrNeedLogin
		}
		token, err := c.accessTokenForSession(ctx, force, tok, gen)
		if !current() {
			return "", ErrNeedLogin
		}
		return token, err
	}
	// The same broadcast can return UNPLAYABLE (reload required) without
	// the watch page's current playback timestamp.
	if sts <= 0 {
		c.mu.RLock()
		sts = c.sts
		c.mu.RUnlock()
	}
	body := map[string]any{"videoId": id}
	if sts > 0 {
		body["playbackContext"] = map[string]any{"contentPlaybackContext": map[string]any{"signatureTimestamp": sts}}
	}
	player, err := c.postTVWithToken(ctx, "player", body, access)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !current() {
		return nil, ErrNeedLogin
	}
	return player, err
}
