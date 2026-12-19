package bili

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LiveSuperChats fetches the currently active SuperChat messages for a Bilibili live room.
func (c *Client) LiveSuperChats(ctx context.Context, roomID int64) ([]LiveEvent, error) {
	if roomID <= 0 {
		return nil, errors.New("bili: invalid live room id")
	}
	data, _, err := c.getAPIAt(ctx, c.liveBaseURL, "/av/v1/SuperChat/getMessageList", map[string]string{
		"room_id": strconv.FormatInt(roomID, 10),
	}, false, liveReferer)
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]LiveEvent, 0, min(len(payload.List), 50))
	for _, rawItem := range payload.List {
		if len(out) >= 50 {
			break
		}
		var raw biliSuperChatPayload
		if err := json.Unmarshal(rawItem, &raw); err != nil {
			continue
		}
		if ev, ok := raw.toLiveEvent(now); ok {
			out = append(out, ev)
		}
	}
	return out, nil
}

// LiveRecommend fetches recommended live rooms from api.live.bilibili.com
// (page 1 uses webMain/getList, page > 1 uses webMain/getMoreRecList so both
// guests and signed-in users get crisp 2026 live feeds without -352 blocks).
func (c *Client) LiveRecommend(ctx context.Context, page int) ([]LiveRoom, bool, error) {
	if page < 1 {
		page = 1
	}
	endpoint := "/xlive/web-interface/v1/webMain/getList"
	if page > 1 {
		endpoint = "/xlive/web-interface/v1/webMain/getMoreRecList"
	}
	data, _, err := c.getAPIAt(ctx, c.liveBaseURL, endpoint, map[string]string{"platform": "web"}, false, liveReferer)
	if err != nil {
		return nil, false, err
	}
	type rawRoom struct {
		RoomID         flexInt64 `json:"roomid"`
		UID            flexInt64 `json:"uid"`
		Title          string    `json:"title"`
		UName          string    `json:"uname"`
		Face           string    `json:"face"`
		Cover          string    `json:"cover"`
		Keyframe       string    `json:"keyframe"`
		Online         flexInt64 `json:"online"`
		AreaV2Name     string    `json:"area_v2_name"`
		AreaV2Parent   string    `json:"area_v2_parent_name"`
		AreaName       string    `json:"area_name"`
		ParentAreaName string    `json:"parent_area_name"`
	}
	var payload struct {
		RecommendRoomList []rawRoom `json:"recommend_room_list"`
		RankingList       []rawRoom `json:"ranking_list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	seen := map[int64]bool{}
	var out []LiveRoom
	var missingCovers []int64
	add := func(r rawRoom) {
		rid := int64(r.RoomID)
		if rid <= 0 || seen[rid] {
			return
		}
		seen[rid] = true
		cover := NormalizeImageURL(cmp.Or(r.Cover, r.Keyframe))
		if cover == "" {
			missingCovers = append(missingCovers, rid)
		}
		area := r.AreaV2Name
		if area == "" {
			area = r.AreaName
		}
		parent := r.AreaV2Parent
		if parent == "" {
			parent = r.ParentAreaName
		}
		out = append(out, LiveRoom{
			RoomID:         rid,
			UID:            int64(r.UID),
			Title:          cleanHTMLText(r.Title),
			UName:          strings.TrimSpace(r.UName),
			Face:           NormalizeImageURL(r.Face),
			Cover:          cover,
			AreaName:       strings.TrimSpace(area),
			ParentAreaName: strings.TrimSpace(parent),
			Online:         int64(r.Online),
			LiveStatus:     1,
		})
	}
	for _, r := range payload.RecommendRoomList {
		add(r)
	}
	for _, r := range payload.RankingList {
		add(r)
	}
	// ranking_list omits covers and area names. Keep the lobby usable if the batch fails.
	if len(missingCovers) > 0 {
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		info, _ := c.LiveRoomStatusesBatch(lookupCtx, missingCovers)
		for i := range out {
			r := &out[i]
			if base, ok := info[r.RoomID]; ok && r.Cover == "" {
				r.Cover = base.Cover
				r.AreaName = cmp.Or(r.AreaName, base.AreaName)
				r.ParentAreaName = cmp.Or(r.ParentAreaName, base.ParentAreaName)
			}
		}
	}
	return out, len(out) > 0, nil
}

// LiveFollowing lists the signed-in user's followed channels that are live now.
func (c *Client) LiveFollowing(ctx context.Context, page int) ([]LiveRoom, bool, error) {
	const size = 20
	page = max(1, page)
	data, _, err := c.getAPIAt(ctx, c.liveBaseURL, "/xlive/web-ucenter/v1/xfetter/GetWebList", map[string]string{
		"page": itoa(page), "page_size": itoa(size),
	}, false, liveReferer)
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		Count flexInt64 `json:"count"`
		List  []struct {
			RoomID     flexInt64 `json:"roomid"`
			UID        flexInt64 `json:"uid"`
			LiveStatus flexInt64 `json:"live_status"`
			Title      string    `json:"title"`
			UName      string    `json:"uname"`
			Face       string    `json:"face"`
			Cover      string    `json:"cover_from_user"`
			Keyframe   string    `json:"keyframe"`
			Area       string    `json:"area_v2_name"`
			Parent     string    `json:"area_v2_parent_name"`
			Online     flexInt64 `json:"online"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	rooms := make([]LiveRoom, 0, len(payload.List))
	for _, r := range payload.List {
		if r.RoomID <= 0 || r.LiveStatus != 1 {
			continue
		}
		rooms = append(rooms, LiveRoom{
			RoomID: int64(r.RoomID), UID: int64(r.UID), LiveStatus: 1,
			Title: cleanHTMLText(r.Title), UName: strings.TrimSpace(r.UName),
			Face: NormalizeImageURL(r.Face), Cover: NormalizeImageURL(cmp.Or(r.Cover, r.Keyframe)),
			AreaName: r.Area, ParentAreaName: r.Parent, Online: int64(r.Online),
		})
	}
	return rooms, len(payload.List) > 0 && page*size < int(payload.Count), nil
}

// SearchLive queries live rooms by keyword via search_type=live_room.
func (c *Client) SearchLive(ctx context.Context, keyword string, page int) ([]LiveRoom, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, false, nil
	}
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"search_type": "live_room",
		"keyword":     keyword,
		"page":        itoa(page),
	}
	data, err := c.searchType(ctx, params)
	if err != nil || len(data) == 0 || string(data) == "null" {
		return nil, false, err
	}
	var payload struct {
		NumPages flexInt64 `json:"numPages"`
		Result   []struct {
			RoomID     flexInt64 `json:"roomid"`
			UID        flexInt64 `json:"uid"`
			Title      string    `json:"title"`
			UName      string    `json:"uname"`
			UFace      string    `json:"uface"`
			UserCover  string    `json:"user_cover"`
			Cover      string    `json:"cover"`
			CateName   string    `json:"cate_name"`
			Online     flexInt64 `json:"online"`
			LiveStatus flexInt64 `json:"live_status"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]LiveRoom, 0, len(payload.Result))
	for _, r := range payload.Result {
		if r.RoomID <= 0 {
			continue
		}
		cover := r.UserCover
		if cover == "" {
			cover = r.Cover
		}
		out = append(out, LiveRoom{
			RoomID:     int64(r.RoomID),
			UID:        int64(r.UID),
			Title:      cleanHTMLText(r.Title),
			UName:      cleanHTMLText(r.UName),
			Face:       NormalizeImageURL(r.UFace),
			Cover:      NormalizeImageURL(cover),
			AreaName:   strings.TrimSpace(r.CateName),
			Online:     int64(r.Online),
			LiveStatus: int(r.LiveStatus),
		})
	}
	return out, len(out) > 0 && (payload.NumPages == 0 || page < int(payload.NumPages)), nil
}

// LiveRoomInfo fetches room title, live status, viewer count, and area details.
func (c *Client) LiveRoomInfo(ctx context.Context, roomID int64) (LiveRoom, error) {
	if roomID <= 0 {
		return LiveRoom{}, errors.New("bili: invalid live room id")
	}
	ref := fmt.Sprintf("https://live.bilibili.com/%d", roomID)
	data, _, err := c.getAPIAt(ctx, c.liveBaseURL, "/room/v1/Room/get_info", map[string]string{
		"room_id": strconv.FormatInt(roomID, 10),
	}, false, ref)
	if err != nil {
		return LiveRoom{}, err
	}
	var payload struct {
		RoomID         flexInt64 `json:"room_id"`
		UID            flexInt64 `json:"uid"`
		Title          string    `json:"title"`
		UserCover      string    `json:"user_cover"`
		Keyframe       string    `json:"keyframe"`
		Online         flexInt64 `json:"online"`
		LiveStatus     flexInt64 `json:"live_status"`
		AreaName       string    `json:"area_name"`
		ParentAreaName string    `json:"parent_area_name"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return LiveRoom{}, err
	}
	cover := payload.UserCover
	if cover == "" {
		cover = payload.Keyframe
	}
	rid := int64(payload.RoomID)
	if rid == 0 {
		rid = roomID
	}
	return LiveRoom{
		RoomID:         rid,
		UID:            int64(payload.UID),
		Title:          cleanHTMLText(payload.Title),
		Cover:          NormalizeImageURL(cover),
		AreaName:       strings.TrimSpace(payload.AreaName),
		ParentAreaName: strings.TrimSpace(payload.ParentAreaName),
		Online:         int64(payload.Online),
		LiveStatus:     int(payload.LiveStatus),
	}, nil
}

// LiveRoomStatusesBatch queries up to 30 live room IDs per request via
// /xlive/web-room/v1/index/getRoomBaseInfo?req_biz=web_room_componet&room_ids=...
// and returns a map keyed by both real room_id and short_id.
func (c *Client) LiveRoomStatusesBatch(ctx context.Context, roomIDs []int64) (map[int64]LiveRoomBaseInfo, error) {
	out := make(map[int64]LiveRoomBaseInfo, len(roomIDs))
	var unique []int64
	seen := make(map[int64]bool, len(roomIDs))
	for _, id := range roomIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return out, nil
	}
	cookie := c.cookieHeader(ctx)

	const chunkSize = 30
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]

		var qs strings.Builder
		qs.WriteString("req_biz=web_room_componet")
		for _, id := range chunk {
			qs.WriteString("&room_ids=")
			qs.WriteString(strconv.FormatInt(id, 10))
		}
		endpoint := c.liveBaseURL + "/xlive/web-room/v1/index/getRoomBaseInfo?" + qs.String()

		var env apiEnvelope
		var chunkErr error
		for attempt := 0; attempt <= 2; attempt++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("User-Agent", DefaultUA)
			req.Header.Set("Accept", "application/json, text/plain, */*")
			req.Header.Set("Referer", liveReferer)
			if cookie != "" {
				req.Header.Set("Cookie", cookie)
			}
			resp, err := c.http.Do(req)
			if err != nil {
				chunkErr = err
				break
			}
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxJSONBodyBytes))
			resp.Body.Close()
			if rerr != nil {
				chunkErr = rerr
				break
			}
			if resp.StatusCode == http.StatusPreconditionFailed && attempt < 2 {
				if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
					return nil, serr
				}
				continue
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				chunkErr = fmt.Errorf("HTTP %d", resp.StatusCode)
				break
			}
			if uerr := json.Unmarshal(body, &env); uerr != nil {
				chunkErr = uerr
				break
			}
			if env.Code == riskCodeRateLimit && attempt < 2 {
				if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
					return nil, serr
				}
				continue
			}
			if env.Code != 0 {
				chunkErr = &apiError{Code: env.Code, Message: env.errText()}
			} else {
				chunkErr = nil
			}
			break
		}
		if chunkErr != nil {
			return nil, chunkErr
		}

		var payload struct {
			ByRoomIDs map[string]struct {
				RoomID         flexInt64 `json:"room_id"`
				ShortID        flexInt64 `json:"short_id"`
				UID            flexInt64 `json:"uid"`
				LiveStatus     flexInt64 `json:"live_status"`
				Title          string    `json:"title"`
				UName          string    `json:"uname"`
				Cover          string    `json:"cover"`
				Keyframe       string    `json:"keyframe"`
				AreaName       string    `json:"area_name"`
				ParentAreaName string    `json:"parent_area_name"`
				Online         flexInt64 `json:"online"`
			} `json:"by_room_ids"`
		}
		if err := json.Unmarshal(env.Data, &payload); err != nil {
			return nil, err
		}
		for key, r := range payload.ByRoomIDs {
			liveStatus := int(r.LiveStatus)
			status := "offline"
			switch liveStatus {
			case 1:
				status = "live"
			case 2:
				status = "replay"
			default:
				liveStatus = 0
			}
			cover := r.Cover
			if cover == "" {
				cover = r.Keyframe
			}
			info := LiveRoomBaseInfo{
				RoomID:         int64(r.RoomID),
				ShortID:        int64(r.ShortID),
				UID:            int64(r.UID),
				Title:          cleanHTMLText(r.Title),
				UName:          strings.TrimSpace(r.UName),
				Cover:          NormalizeImageURL(cover),
				AreaName:       strings.TrimSpace(r.AreaName),
				ParentAreaName: strings.TrimSpace(r.ParentAreaName),
				Online:         int64(r.Online),
				LiveStatus:     liveStatus,
				Status:         status,
			}
			if info.RoomID > 0 {
				out[info.RoomID] = info
			}
			if info.ShortID > 0 {
				out[info.ShortID] = info
			}
			if keyID, perr := strconv.ParseInt(strings.TrimSpace(key), 10, 64); perr == nil && keyID > 0 {
				if info.RoomID == 0 {
					info.RoomID = keyID
				}
				out[keyID] = info
			}
		}
	}
	return out, nil
}

func (c *Client) hasSessdata() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session.SESSDATA != ""
}

// scoreBiliLiveHost ranks Bilibili live CDN hosts (lower is better):
// commercial gotcha CDNs first, standard cn-* second, other standard hosts third,
// gotcha101 / ov-gotcha fourth, and P2P mcdn / pcdn last.
func scoreBiliLiveHost(host string) int {
	h := strings.ToLower(host)
	if strings.Contains(h, "mcdn") || strings.Contains(h, "pcdn") {
		return 4
	}
	if strings.Contains(h, "gotcha101") || strings.Contains(h, "ov-gotcha") {
		return 3
	}
	if strings.Contains(h, "gotcha") {
		return 0
	}
	if strings.Contains(h, "cn-") {
		return 1
	}
	return 2
}

type biliPlayInfoPayload struct {
	RoomID      int64 `json:"room_id"`
	LiveStatus  int   `json:"live_status"`
	PlayURLInfo *struct {
		PlayURL struct {
			GQnDesc []struct {
				QN   int    `json:"qn"`
				Desc string `json:"desc"`
				EOTF int    `json:"eotf"`
			} `json:"g_qn_desc"`
			Stream []struct {
				ProtocolName string `json:"protocol_name"`
				Format       []struct {
					FormatName string `json:"format_name"`
					Codec      []struct {
						CodecName string `json:"codec_name"`
						CurrentQN int    `json:"current_qn"`
						AcceptQN  []int  `json:"accept_qn"`
						BaseURL   string `json:"base_url"`
						URLInfo   []struct {
							Host  string `json:"host"`
							Extra string `json:"extra"`
						} `json:"url_info"`
					} `json:"codec"`
				} `json:"format"`
			} `json:"stream"`
		} `json:"playurl"`
	} `json:"playurl_info"`
}

type parsedBiliLivePlay struct {
	roomID     int64
	liveStatus int
	qnLabels   map[int]string
	curQN      int
	acceptQN   []int
	formats    map[string]LiveFormat
	urls       []string
}

var errNoCompatibleLiveStream = errors.New("未获取到兼容的直播流")

func parseBiliLivePlay(roomID int64, goos string, payload biliPlayInfoPayload, requested int, audioOnly bool) (parsedBiliLivePlay, error) {
	rid := payload.RoomID
	if rid == 0 {
		rid = roomID
	}
	res := parsedBiliLivePlay{
		roomID:     rid,
		liveStatus: payload.LiveStatus,
		qnLabels:   map[int]string{},
	}
	if payload.LiveStatus != 1 {
		return res, errors.New("主播暂未开播")
	}
	if payload.PlayURLInfo == nil {
		return res, errors.New("未获取到直播流地址")
	}
	for _, d := range payload.PlayURLInfo.PlayURL.GQnDesc {
		desc := strings.TrimSpace(d.Desc)
		if desc == "" {
			continue
		}
		if _, exists := res.qnLabels[d.QN]; !exists || d.EOTF == 0 {
			res.qnLabels[d.QN] = desc
		}
	}

	type candidate struct {
		score  int
		curQN  int
		format LiveFormat
		urls   []string
	}
	var candidates []candidate
	acceptSet := map[int]bool{}
	for _, st := range payload.PlayURLInfo.PlayURL.Stream {
		for _, fm := range st.Format {
			for _, cd := range fm.Codec {
				if cd.BaseURL == "" || len(cd.URLInfo) == 0 {
					continue
				}
				uis := slices.Clone(cd.URLInfo)
				sort.SliceStable(uis, func(i, j int) bool {
					return scoreBiliLiveHost(uis[i].Host) < scoreBiliLiveHost(uis[j].Host)
				})
				var urls []string
				for _, ui := range uis {
					if ui.Host == "" {
						continue
					}
					raw := ui.Host + cd.BaseURL + ui.Extra
					if audioOnly {
						u, err := url.Parse(raw)
						if err != nil || fm.FormatName != "flv" || u.Query().Get("ptype") != "1" {
							continue
						}
					}
					urls = append(urls, raw)
				}
				if len(urls) == 0 {
					continue
				}
				score := scoreLiveStream(goos, st.ProtocolName, fm.FormatName, cd.CodecName)
				if goos == "windows" && fm.FormatName == "ts" && cd.CodecName == "hevc" {
					continue // Media Foundation cannot demux HEVC in TS.
				}
				for _, aq := range cd.AcceptQN {
					if aq > 0 {
						acceptSet[aq] = true
					}
				}
				if cd.CurrentQN > 0 {
					acceptSet[cd.CurrentQN] = true
				}
				candidates = append(candidates, candidate{score, cd.CurrentQN, LiveFormat{fm.FormatName, cd.CodecName}, urls})
			}
		}
	}
	if len(candidates) == 0 {
		return res, errNoCompatibleLiveStream
	}
	// A manual quality is a ceiling. If the server only offers higher
	// streams, prefer the lowest of those instead of jumping to the top.
	qualityRank := func(qn int) int {
		if requested > 0 && qn > requested {
			return -qn
		}
		return qn
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(qualityRank(b.curQN), qualityRank(a.curQN)), cmp.Compare(b.score, a.score))
	})
	best := candidates[0]
	allAccept := make([]int, 0, len(acceptSet))
	for aq := range acceptSet {
		allAccept = append(allAccept, aq)
	}
	slices.SortFunc(allAccept, func(a, b int) int { return cmp.Compare(b, a) })

	res.curQN = best.curQN
	res.acceptQN = allAccept
	res.formats = make(map[string]LiveFormat)
	// A whole format can be unreachable across CDNs. Try each format at
	// the selected quality before retrying it on another host (#594).
	maxCDNs := 0
	for _, c := range candidates {
		maxCDNs = max(maxCDNs, len(c.urls))
	}
	for i := range maxCDNs {
		for _, c := range candidates {
			if c.curQN != best.curQN || i >= len(c.urls) {
				continue
			}
			u := c.urls[i]
			if _, seen := res.formats[u]; !seen {
				res.urls = append(res.urls, u)
				res.formats[u] = c.format
			}
		}
	}
	return res, nil
}

// LivePlayURL resolves the preferred live stream and its fallback URLs.
func (c *Client) LivePlayURL(ctx context.Context, roomID int64, qn int) (LivePlayback, error) {
	return c.livePlayURL(ctx, roomID, qn, false)
}

// LiveAudioURL requests a separate audio feed. The server still labels the
// codec avc and sets ptype=1 on HLS too, but HLS continues to carry video.
func (c *Client) LiveAudioURL(ctx context.Context, roomID int64) (LivePlayback, error) {
	return c.livePlayURL(ctx, roomID, 80, true)
}

func (c *Client) livePlayURL(ctx context.Context, roomID int64, qn int, audioOnly bool) (LivePlayback, error) {
	if roomID <= 0 {
		return LivePlayback{}, errors.New("bili: invalid live room id")
	}
	c.ensureBuvid(ctx)
	autoHighest := qn <= 0
	targetQN := qn
	if autoHighest {
		targetQN = 30000
	}
	ref := fmt.Sprintf("https://live.bilibili.com/%d", roomID)
	_, wbiErr := c.ensureWBI(ctx, false)
	signWBI := wbiErr == nil

	fetchPlayInfo := func(reqQN int) (biliPlayInfoPayload, error) {
		params := map[string]string{
			"room_id":    strconv.FormatInt(roomID, 10),
			"no_playurl": "0",
			"mask":       "1",
			"protocol":   "0,1",
			"format":     "0,1,2",
			"codec":      "0,1",
			"qn":         itoa(reqQN),
			"platform":   "web",
			"dolby":      "5",
			"panorama":   "1",
			"ptype":      "8",
		}
		if audioOnly {
			params["only_audio"] = "1"
			params["protocol"], params["format"], params["codec"] = "0", "0", "0"
		}
		data, _, err := c.getAPIAt(ctx, c.liveBaseURL, "/xlive/web-room/v2/index/getRoomPlayInfo", params, signWBI, ref)
		if err != nil {
			return biliPlayInfoPayload{}, err
		}
		var payload biliPlayInfoPayload
		if err := json.Unmarshal(data, &payload); err != nil {
			return biliPlayInfoPayload{}, err
		}
		return payload, nil
	}

	payload, err := fetchPlayInfo(targetQN)
	if err != nil {
		return LivePlayback{}, err
	}
	parsed, err := parseBiliLivePlay(roomID, runtime.GOOS, payload, qn, audioOnly)
	// An empty highest tier has no accept_qn to guide upgrades. Try one
	// standard tier, keeping manual selection and offline rooms untouched.
	emptyTier := autoHighest && errors.Is(err, errNoCompatibleLiveStream)
	if emptyTier {
		fallbackQN := 400
		if c.hasSessdata() {
			fallbackQN = 10000
		}
		payload, err = fetchPlayInfo(fallbackQN)
		if err == nil {
			parsed, err = parseBiliLivePlay(roomID, runtime.GOOS, payload, qn, audioOnly)
		}
	}
	if err != nil {
		return LivePlayback{RoomID: parsed.roomID, LiveStatus: parsed.liveStatus}, err
	}

	// Silent-downgrade retry guard: requesting qn=30000 on a room whose accept_qn
	// only reaches 10000/20000 (or <=400 when logged out) can silently drop to 150/250.
	if autoHighest && !emptyTier && len(parsed.acceptQN) > 0 {
		hasSess := c.hasSessdata()
		var candidates []int
		for _, aq := range parsed.acceptQN {
			if aq > parsed.curQN && aq != targetQN && (hasSess || aq <= 400) {
				candidates = append(candidates, aq)
				if len(candidates) == 2 {
					break
				}
			}
		}
		for _, candQN := range candidates {
			upPayload, uerr := fetchPlayInfo(candQN)
			if uerr != nil {
				continue
			}
			upgraded, uerr := parseBiliLivePlay(roomID, runtime.GOOS, upPayload, qn, audioOnly)
			if uerr != nil {
				continue
			}
			if upgraded.curQN > parsed.curQN {
				parsed = upgraded
				if parsed.curQN >= candQN {
					break
				}
			}
		}
	}

	labelFor := func(q int) string {
		if l := parsed.qnLabels[q]; l != "" {
			return l
		}
		switch q {
		case 30000:
			return "杜比"
		case 20000:
			return "4K"
		case 10000:
			return "原画"
		case 400:
			return "蓝光"
		case 250:
			return "超清"
		case 150:
			return "高清"
		case 80:
			return "流畅"
		default:
			return itoa(q)
		}
	}
	var opts []LiveQuality
	for _, aq := range parsed.acceptQN {
		opts = append(opts, LiveQuality{QN: aq, Label: labelFor(aq)})
	}
	return LivePlayback{
		RoomID:          parsed.roomID,
		LiveStatus:      parsed.liveStatus,
		Quality:         parsed.curQN,
		QualityLabel:    labelFor(parsed.curQN),
		AcceptQualities: opts,
		URLs:            parsed.urls,
		Formats:         parsed.formats,
		MediaHeaders: map[string]string{
			"User-Agent": DefaultUA,
			"Referer":    ref,
		},
	}, nil
}

func scoreLiveStream(goos, protocol, format, codec string) int {
	score := 0
	switch protocol {
	case "http_hls":
		score += 1000
	case "http_stream":
		score += 200
	}
	switch format {
	case "fmp4":
		if goos == "darwin" || goos == "windows" || goos == "android" {
			score += 600
		} else {
			score += 300
		}
	case "ts":
		if goos == "windows" && codec == "hevc" {
			// Media Foundation's MPEG-TS demuxer cannot decode HEVC.
			score -= 1000
		} else {
			score += 500
		}
	case "flv":
		if goos == "windows" && codec == "avc" {
			return 1800 // short local segments, ahead of HLS-fMP4 (1700) at equal quality
		}
		score += 50
	}
	switch codec {
	case "avc":
		score += 100
	case "hevc":
		score += 50
	}
	return score
}

// LiveDanmuInfo fetches the WBI-signed live danmaku WebSocket token & host list.
func (c *Client) LiveDanmuInfo(ctx context.Context, roomID int64) (LiveDanmuInfo, error) {
	if roomID <= 0 {
		return LiveDanmuInfo{}, errors.New("bili: invalid live room id")
	}
	c.ensureBuvid(ctx)
	ref := fmt.Sprintf("https://live.bilibili.com/%d", roomID)
	params := map[string]string{
		"id":           strconv.FormatInt(roomID, 10),
		"type":         "0",
		"web_location": "444.8",
	}
	data, _, err := c.getAPIAt(ctx, c.liveBaseURL, "/xlive/web-room/v1/index/getDanmuInfo", params, true, ref)
	if err != nil {
		return LiveDanmuInfo{}, err
	}
	var payload struct {
		Token    string `json:"token"`
		HostList []struct {
			Host    string `json:"host"`
			WSSPort int    `json:"wss_port"`
		} `json:"host_list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return LiveDanmuInfo{}, err
	}
	info := LiveDanmuInfo{Token: strings.TrimSpace(payload.Token)}
	for _, h := range payload.HostList {
		if strings.TrimSpace(h.Host) == "" {
			continue
		}
		port := h.WSSPort
		if port <= 0 {
			port = 443
		}
		info.Hosts = append(info.Hosts, LiveDanmuHost{Host: strings.TrimSpace(h.Host), WSSPort: port})
	}
	if len(info.Hosts) == 0 {
		info.Hosts = []LiveDanmuHost{{Host: "broadcastlv.chat.bilibili.com", WSSPort: 443}}
	}
	return info, nil
}

// SendLiveDanmaku sends a chat message to a Bilibili live room (requires login).
func (c *Client) SendLiveDanmaku(ctx context.Context, roomID int64, msg string) error {
	if err := c.requireLogin(); err != nil {
		return err
	}
	msg = strings.TrimSpace(msg)
	if roomID <= 0 || msg == "" {
		return errors.New("bili: 弹幕内容不能为空")
	}
	csrf := c.csrfToken()
	cookie := c.cookieHeader(ctx)
	ref := fmt.Sprintf("https://live.bilibili.com/%d", roomID)

	sendURL := c.liveBaseURL + "/msg/send"
	baseParams := map[string]string{"web_location": "444.8"}
	if mixin, werr := c.ensureWBI(ctx, false); werr == nil && mixin != "" {
		sendURL += "?" + wbiEncodeQuery(SignWBI(baseParams, mixin, c.now()))
	} else {
		sendURL += "?" + wbiEncodeQuery(baseParams)
	}

	form := url.Values{
		"bubble":     {"0"},
		"msg":        {msg},
		"color":      {"16777215"},
		"mode":       {"1"},
		"fontsize":   {"25"},
		"rnd":        {strconv.FormatInt(c.now().Unix(), 10)},
		"roomid":     {strconv.FormatInt(roomID, 10)},
		"csrf":       {csrf},
		"csrf_token": {csrf},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", ref)
	req.Header.Set("Origin", "https://live.bilibili.com")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxJSONBodyBytes))
	resp.Body.Close()
	if rerr != nil {
		return rerr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return err
	}
	if env.Code != 0 {
		return &apiError{Code: env.Code, Message: env.errText()}
	}
	for _, m := range []string{strings.TrimSpace(env.Msg), strings.TrimSpace(env.Message)} {
		switch m {
		case "f", "k", "fire":
			return errors.New("bili: 弹幕包含直播间屏蔽词，未能上屏")
		}
	}
	return nil
}
