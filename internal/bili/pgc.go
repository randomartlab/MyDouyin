package bili

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PGCIndex fetches Bilibili's Bangumi / Guochuang / Documentary / Movie / TV
// season catalog (/pgc/season/index/result).
func (c *Client) PGCIndex(ctx context.Context, seasonType int, page int) ([]PGCSeason, bool, error) {
	return c.PGCIndexFiltered(ctx, PGCIndexQuery{SeasonType: seasonType, Page: page})
}

func (c *Client) PGCIndexFiltered(ctx context.Context, q PGCIndexQuery) ([]PGCSeason, bool, error) {
	seasonType, page := max(1, q.SeasonType), max(1, q.Page)
	params := map[string]string{
		"season_type": itoa(seasonType),
		"st":          itoa(seasonType),
		"type":        "1",
		"pagesize":    "20",
		"page":        itoa(page),
	}
	if q.Order != "" {
		params["order"], params["sort"] = q.Order, "0"
		if q.Sort != "" {
			params["sort"] = q.Sort
		}
	}
	for key, value := range map[string]string{"is_finish": q.IsFinish, "season_status": q.SeasonStatus, "area": q.Area, "year": q.Year, "style_id": q.StyleID} {
		if value != "" {
			// Film, documentary and TV conditions use timestamp ranges for release_date.
			if key == "year" && strings.Contains(value, ":") {
				key = "release_date"
			}
			params[key] = value
		}
	}
	data, _, err := c.getAPI(ctx, "/pgc/season/index/result", params, false, defaultReferer)
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		HasNext flexInt64 `json:"has_next"`
		List    []struct {
			SeasonID  flexInt64  `json:"season_id"`
			MediaID   flexInt64  `json:"media_id"`
			Title     string     `json:"title"`
			Cover     string     `json:"cover"`
			Badge     string     `json:"badge"`
			IndexShow string     `json:"index_show"`
			Score     flexString `json:"score"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]PGCSeason, 0, len(payload.List))
	for _, it := range payload.List {
		if it.SeasonID <= 0 {
			continue
		}
		out = append(out, PGCSeason{
			SeasonID:  int64(it.SeasonID),
			MediaID:   int64(it.MediaID),
			Title:     cleanHTMLText(it.Title),
			Cover:     NormalizeImageURL(it.Cover),
			Badge:     strings.TrimSpace(it.Badge),
			IndexShow: strings.TrimSpace(it.IndexShow),
			Score:     strings.TrimSpace(string(it.Score)),
			Kind:      seasonType,
		})
	}
	return out, payload.HasNext == 1 && len(out) > 0, nil
}

func DefaultPGCConditions(seasonType int) []PGCFilterGroup {
	return []PGCFilterGroup{
		{"order", "排序", []PGCFilterOption{{"3", "追番人数"}, {"0", "更新时间"}, {"5", "开播时间"}, {"4", "最高评分"}, {"2", "播放数量"}}},
		{"is_finish", "状态", []PGCFilterOption{{"", "全部"}, {"1", "完结"}, {"0", "连载"}}},
		{"season_status", "付费", []PGCFilterOption{{"", "全部"}, {"1", "免费"}, {"2,6", "付费"}, {"6", "大会员"}}},
		{"year", "年份", []PGCFilterOption{
			{"", "全部"}, {"[2026,2027)", "2026"}, {"[2025,2026)", "2025"}, {"[2024,2025)", "2024"},
			{"[2023,2024)", "2023"}, {"[2022,2023)", "2022"}, {"[2021,2022)", "2021"}, {"[2020,2021)", "2020"},
			{"[2015,2020)", "2019-2015"}, {"[2010,2015)", "2014-2010"}, {"[2000,2010)", "2009-2000"},
			{"[1990,2000)", "90年代"}, {"[,1990)", "更早"},
		}},
	}
}

// PGCConditions returns read-only options. Only cache successful responses so a
// transient failure doesn't hide region and style filters for the entire session.
func (c *Client) PGCConditions(ctx context.Context, seasonType int) ([]PGCFilterGroup, error) {
	st := max(1, seasonType)
	c.mu.RLock()
	cached := c.pgcConds[st]
	c.mu.RUnlock()
	if len(cached) != 0 {
		return cached, nil
	}
	data, _, err := c.getAPI(ctx, "/pgc/season/index/condition", map[string]string{"season_type": itoa(st), "type": "1"}, false, defaultReferer)
	var payload struct {
		Order []struct {
			Field flexString
			Name  string
		}
		Filter []struct {
			Field, Name string
			Values      []struct {
				Keyword flexString
				Name    string
			}
		}
	}
	defaults := DefaultPGCConditions(st)
	if err != nil || json.Unmarshal(data, &payload) != nil {
		return defaults, nil
	}
	order := PGCFilterGroup{Key: "order", Label: "排序"}
	for _, o := range payload.Order {
		if o.Field != "" && o.Name != "" {
			order.Options = append(order.Options, PGCFilterOption{string(o.Field), o.Name})
		}
	}
	groups := map[string]PGCFilterGroup{}
	for _, f := range payload.Filter {
		key := f.Field
		switch key {
		case "release_date":
			key = "year"
		case "is_finish", "season_status", "area", "year", "style_id":
		default:
			continue
		}
		g := PGCFilterGroup{Key: key, Label: f.Name, Options: []PGCFilterOption{{"", "全部"}}}
		for _, v := range f.Values {
			if v.Keyword != "-1" && v.Keyword != "" && v.Name != "" {
				g.Options = append(g.Options, PGCFilterOption{string(v.Keyword), v.Name})
			}
		}
		if len(g.Options) > 1 {
			groups[key] = g
		}
	}
	if len(order.Options) == 0 {
		if len(groups) == 0 {
			return defaults, nil
		}
		order = defaults[0]
	}
	out := []PGCFilterGroup{order}
	for _, key := range []string{"is_finish", "season_status", "area", "year", "style_id"} {
		if g, ok := groups[key]; ok {
			out = append(out, g)
		}
	}
	c.mu.Lock()
	if c.pgcConds == nil {
		c.pgcConds = make(map[int][]PGCFilterGroup)
	}
	c.pgcConds[st] = out
	c.mu.Unlock()
	return out, nil
}

// SearchPGC concurrently searches both media_bangumi (anime/guochuang) and
// media_ft (movies/documentaries/TV) and merges results deduplicated by SeasonID.
func (c *Client) SearchPGC(ctx context.Context, keyword string, page int) ([]PGCSeason, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, false, nil
	}
	if page < 1 {
		page = 1
	}

	searchOne := func(st string) ([]PGCSeason, bool, error) {
		params := map[string]string{
			"search_type": st,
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
				SeasonID       flexInt64 `json:"season_id"`
				MediaID        flexInt64 `json:"media_id"`
				Title          string    `json:"title"`
				Cover          string    `json:"cover"`
				IndexShow      string    `json:"index_show"`
				SeasonTypeName string    `json:"season_type_name"`
				SeasonType     flexInt64 `json:"season_type"`
				Areas          string    `json:"areas"`
				Desc           string    `json:"desc"`
				MediaScore     *struct {
					Score float64 `json:"score"`
				} `json:"media_score"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, false, err
		}
		items := make([]PGCSeason, 0, len(payload.Result))
		for _, r := range payload.Result {
			if r.SeasonID <= 0 {
				continue
			}
			score := ""
			if r.MediaScore != nil && r.MediaScore.Score > 0 {
				score = strconv.FormatFloat(r.MediaScore.Score, 'f', 1, 64)
			}
			items = append(items, PGCSeason{
				SeasonID:   int64(r.SeasonID),
				MediaID:    int64(r.MediaID),
				Title:      cleanHTMLText(r.Title),
				Cover:      NormalizeImageURL(r.Cover),
				IndexShow:  strings.TrimSpace(r.IndexShow),
				SeasonType: strings.TrimSpace(r.SeasonTypeName),
				Kind:       int(r.SeasonType),
				Areas:      strings.TrimSpace(r.Areas),
				Evaluate:   strings.TrimSpace(r.Desc),
				Score:      score,
			})
		}
		return items, len(items) > 0 && page < int(payload.NumPages), nil
	}

	var (
		wg               sync.WaitGroup
		bgItems, ftItems []PGCSeason
		bgMore, ftMore   bool
		bgErr, ftErr     error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		bgItems, bgMore, bgErr = searchOne("media_bangumi")
	}()
	go func() {
		defer wg.Done()
		ftItems, ftMore, ftErr = searchOne("media_ft")
	}()
	wg.Wait()

	if bgErr != nil && ftErr != nil {
		return nil, false, bgErr
	}
	seen := map[int64]bool{}
	merged := make([]PGCSeason, 0, len(bgItems)+len(ftItems))
	for _, list := range [][]PGCSeason{bgItems, ftItems} {
		for _, it := range list {
			if seen[it.SeasonID] {
				continue
			}
			seen[it.SeasonID] = true
			merged = append(merged, it)
		}
	}
	return merged, bgMore || ftMore, nil
}

// PGCSeasonDetail fetches full PGC season metadata and episode list via
// /pgc/view/web/season (accepting either seasonID or epID).
func (c *Client) PGCSeasonDetail(ctx context.Context, seasonID, epID int64) (PGCSeason, error) {
	params := map[string]string{}
	if seasonID > 0 {
		params["season_id"] = strconv.FormatInt(seasonID, 10)
	} else if epID > 0 {
		params["ep_id"] = strconv.FormatInt(epID, 10)
	} else {
		return PGCSeason{}, errors.New("bili: missing season_id or ep_id")
	}

	cookie := c.cookieHeader(ctx)
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Result  json.RawMessage `json:"result"`
	}
	if err := c.doRawJSON(ctx, c.baseURL+"/pgc/view/web/season", params, defaultReferer, cookie, &env); err != nil {
		return PGCSeason{}, err
	}
	if env.Code == -404 && seasonID > 0 && epID > 0 {
		// A stale season (older history saved the episode's aid there): the
		// episode still names its season.
		return c.PGCSeasonDetail(ctx, 0, epID)
	}
	if env.Code != 0 {
		return PGCSeason{}, &apiError{Code: env.Code, Message: env.Message}
	}

	type rawPGCEpisode struct {
		ID        flexInt64 `json:"id"`
		AID       flexInt64 `json:"aid"`
		CID       flexInt64 `json:"cid"`
		BVID      string    `json:"bvid"`
		Title     string    `json:"title"`
		LongTitle string    `json:"long_title"`
		Cover     string    `json:"cover"`
		Badge     string    `json:"badge"`
		Duration  flexInt64 `json:"duration"` // ms
	}
	var res struct {
		SeasonID flexInt64 `json:"season_id"`
		MediaID  flexInt64 `json:"media_id"`
		Type     flexInt64 `json:"type"`
		Title    string    `json:"title"`
		Cover    string    `json:"cover"`
		Evaluate string    `json:"evaluate"`
		NewEp    struct {
			Desc string `json:"desc"`
		} `json:"new_ep"`
		Rating *struct {
			Score float64 `json:"score"`
		} `json:"rating"`
		Areas []struct {
			Name string `json:"name"`
		} `json:"areas"`
		Episodes []rawPGCEpisode `json:"episodes"`
		Section  []struct {
			Title    string          `json:"title"`
			Episodes []rawPGCEpisode `json:"episodes"`
		} `json:"section"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		return PGCSeason{}, err
	}
	var areaNames []string
	for _, a := range res.Areas {
		if s := strings.TrimSpace(a.Name); s != "" {
			areaNames = append(areaNames, s)
		}
	}
	score := ""
	if res.Rating != nil && res.Rating.Score > 0 {
		score = strconv.FormatFloat(res.Rating.Score, 'f', 1, 64)
	}
	season := PGCSeason{
		SeasonID:  int64(res.SeasonID),
		MediaID:   int64(res.MediaID),
		Title:     cleanHTMLText(res.Title),
		Cover:     NormalizeImageURL(res.Cover),
		IndexShow: strings.TrimSpace(res.NewEp.Desc),
		Evaluate:  strings.TrimSpace(res.Evaluate),
		Score:     score,
		Areas:     strings.Join(areaNames, " / "),
		Kind:      int(res.Type),
	}
	rawEps := res.Episodes
	if len(rawEps) == 0 {
		for _, sec := range res.Section {
			if len(sec.Episodes) > 0 {
				rawEps = sec.Episodes
				break
			}
		}
	}
	for _, ep := range rawEps {
		if ep.ID <= 0 || ep.CID <= 0 {
			continue
		}
		dur := time.Duration(int64(ep.Duration)) * time.Millisecond
		season.Episodes = append(season.Episodes, PGCEpisode{
			EPID:      int64(ep.ID),
			AID:       int64(ep.AID),
			CID:       int64(ep.CID),
			BVID:      strings.TrimSpace(ep.BVID),
			Title:     strings.TrimSpace(ep.Title),
			LongTitle: strings.TrimSpace(ep.LongTitle),
			Cover:     NormalizeImageURL(ep.Cover),
			Badge:     strings.TrimSpace(ep.Badge),
			Duration:  dur,
		})
	}
	return season, nil
}

// PGCUserStatus reads what Bilibili keeps of the signed-in viewer and a
// season (/pgc/view/web/season/user/status): whether they follow it, and the
// episode and second they last stopped at.
func (c *Client) PGCUserStatus(ctx context.Context, seasonID int64) (PGCUserStatus, error) {
	if seasonID <= 0 {
		return PGCUserStatus{}, errors.New("bili: missing season_id")
	}
	if err := c.requireLogin(); err != nil {
		return PGCUserStatus{}, err
	}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Result  struct {
			Follow   flexInt64       `json:"follow"`
			Progress json.RawMessage `json:"progress"` // absent for a season never played
		} `json:"result"`
	}
	params := map[string]string{"season_id": strconv.FormatInt(seasonID, 10)}
	ref := "https://www.bilibili.com/bangumi/play/ss" + strconv.FormatInt(seasonID, 10)
	if err := c.doRawJSON(ctx, c.baseURL+"/pgc/view/web/season/user/status", params, ref, c.cookieHeader(ctx), &env); err != nil {
		return PGCUserStatus{}, err
	}
	if env.Code != 0 {
		return PGCUserStatus{}, &apiError{Code: env.Code, Message: env.Message}
	}
	st := PGCUserStatus{Follow: env.Result.Follow == 1}
	var p struct {
		LastEPID flexInt64 `json:"last_ep_id"`
		LastTime flexInt64 `json:"last_time"` // seconds; -1 watched through
	}
	if json.Unmarshal(env.Result.Progress, &p) == nil && p.LastEPID > 0 {
		st.LastEPID = int64(p.LastEPID)
		st.LastTime = time.Duration(int64(p.LastTime)) * time.Second
	}
	return st, nil
}

// PGCFollowAnime and PGCFollowShows are the two lists /x/space/bangumi/follow/list
// keeps a viewer's follows in: 追番 (番剧, 国创) and 追剧 (电影, 电视剧, 纪录片, 综艺).
const (
	PGCFollowAnime = 1
	PGCFollowShows = 2
)

// PGCFollowListOf is the follow list a season of kind (season_type) goes in.
func PGCFollowListOf(kind int) int {
	if kind == 0 || kind == 1 || kind == 4 {
		return PGCFollowAnime
	}
	return PGCFollowShows
}

const pgcFollowPageSize = 30

// PGCFollows is a page of the signed-in viewer's 追番 or 追剧 (list, one of
// PGCFollowAnime and PGCFollowShows), newest followed first, and whether more
// pages follow.
func (c *Client) PGCFollows(ctx context.Context, list, page int) ([]PGCSeason, bool, error) {
	if err := c.requireLogin(); err != nil {
		return nil, false, err
	}
	mid := c.viewerMID()
	if mid <= 0 {
		return nil, false, errors.New("bili: 没有读到当前账号的 UID，请重新登录")
	}
	page = max(1, page)
	params := map[string]string{
		"vmid": strconv.FormatInt(mid, 10),
		"type": itoa(list),
		"pn":   itoa(page),
		"ps":   itoa(pgcFollowPageSize),
	}
	ref := "https://space.bilibili.com/" + strconv.FormatInt(mid, 10) + "/bangumi"
	data, _, err := c.getAPI(ctx, "/x/space/bangumi/follow/list", params, false, ref)
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		Total flexInt64 `json:"total"`
		List  []struct {
			SeasonID       flexInt64 `json:"season_id"`
			MediaID        flexInt64 `json:"media_id"`
			SeasonType     flexInt64 `json:"season_type"`
			SeasonTypeName string    `json:"season_type_name"`
			Title          string    `json:"title"`
			Cover          string    `json:"cover"`
			Badge          string    `json:"badge"`
			Progress       string    `json:"progress"`
			Evaluate       string    `json:"evaluate"`
			NewEp          struct {
				IndexShow string `json:"index_show"`
			} `json:"new_ep"`
			Rating *struct {
				Score float64 `json:"score"`
			} `json:"rating"`
			Areas []struct {
				Name string `json:"name"`
			} `json:"areas"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]PGCSeason, 0, len(payload.List))
	for _, it := range payload.List {
		if it.SeasonID <= 0 {
			continue
		}
		score := ""
		if it.Rating != nil && it.Rating.Score > 0 {
			score = strconv.FormatFloat(it.Rating.Score, 'f', 1, 64)
		}
		var areas []string
		for _, a := range it.Areas {
			if s := strings.TrimSpace(a.Name); s != "" {
				areas = append(areas, s)
			}
		}
		out = append(out, PGCSeason{
			SeasonID:   int64(it.SeasonID),
			MediaID:    int64(it.MediaID),
			Title:      cleanHTMLText(it.Title),
			Cover:      NormalizeImageURL(it.Cover),
			Badge:      strings.TrimSpace(it.Badge),
			IndexShow:  strings.TrimSpace(it.NewEp.IndexShow),
			Score:      score,
			Evaluate:   strings.TrimSpace(it.Evaluate),
			Areas:      strings.Join(areas, " / "),
			SeasonType: strings.TrimSpace(it.SeasonTypeName),
			Kind:       int(it.SeasonType),
			Progress:   strings.TrimSpace(it.Progress),
		})
	}
	return out, int64(page*pgcFollowPageSize) < int64(payload.Total), nil
}

// FollowPGC follows (追番 / 追剧) or unfollows a season for the signed-in
// viewer (/pgc/web/follow/add, /pgc/web/follow/del).
func (c *Client) FollowPGC(ctx context.Context, seasonID int64, follow bool) error {
	if err := c.requireLogin(); err != nil {
		return err
	}
	if seasonID <= 0 {
		return errors.New("bili: missing season_id")
	}
	path := "/pgc/web/follow/del"
	if follow {
		path = "/pgc/web/follow/add"
	}
	form := url.Values{"season_id": {strconv.FormatInt(seasonID, 10)}}
	ref := "https://www.bilibili.com/bangumi/play/ss" + strconv.FormatInt(seasonID, 10)
	_, _, err := c.postAPI(ctx, path, form, ref)
	return err
}

// viewerMID is the signed-in viewer's mid: the account's, or the session
// cookie's before the account was read.
func (c *Client) viewerMID() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.session.Account.MID > 0 {
		return c.session.Account.MID
	}
	n, _ := strconv.ParseInt(c.session.DedeUserID, 10, 64)
	return n
}

// PGCPlayURL resolves playable DASH or durl media streams for a Bangumi / PGC
// episode using /pgc/player/web/v2/playurl (normal user credentials only;
// respects Bilibili's VIP / region authorization).
func (c *Client) PGCPlayURL(ctx context.Context, epID, cid int64, qn int) (Playback, error) {
	return c.pgcPlayURL(ctx, epID, cid, qn, c.cfg.SDROnly)
}

func (c *Client) pgcPlayURL(ctx context.Context, epID, cid int64, qn int, sdrOnly bool) (Playback, error) {
	if epID <= 0 || cid <= 0 {
		return Playback{}, errors.New("bili: missing ep_id or cid")
	}
	for _, vip := range c.vipStreamCandidates() {
		pb, err := c.pgcPlayURLWithSession(ctx, epID, cid, qn, sdrOnly, vip.Session, true, true)
		if err == nil && (pb.DASH != nil || strings.TrimSpace(pb.URL) != "") && !vipStreamLooksUnauthed(pb, qn) {
			pb.VIPProviderName = vip.DisplayName()
			pb.VIPProviderMID = parseMIDInt64(vip.MID)
			return pb, nil
		}
	}
	c.mu.RLock()
	sess := c.session
	loggedIn := sessionValid(sess)
	isVIP := c.isActiveVIPLocked()
	c.mu.RUnlock()
	return c.pgcPlayURLWithSession(ctx, epID, cid, qn, sdrOnly, sess, loggedIn, isVIP)
}

func (c *Client) pgcPlayURLWithSession(ctx context.Context, epID, cid int64, qn int, sdrOnly bool, sess Session, loggedIn, isVIP bool) (Playback, error) {
	wantDASH := loggedIn || qn == -1
	reqQN := qn
	if reqQN <= 0 {
		if wantDASH {
			reqQN = 120
		} else {
			reqQN = 64
		}
	}
	fnval := "1"
	if wantDASH {
		fnval = "4048"
	}
	ref := "https://www.bilibili.com/bangumi/play/ep" + strconv.FormatInt(epID, 10)
	params := map[string]string{
		"ep_id": strconv.FormatInt(epID, 10),
		"cid":   strconv.FormatInt(cid, 10),
		"qn":    itoa(reqQN),
		"fnval": fnval,
		"fnver": "0",
		"fourk": "1",
	}

	cookie := c.cookieHeaderForSession(ctx, sess)
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Result  json.RawMessage `json:"result"`
	}
	if err := c.doRawJSON(ctx, c.baseURL+"/pgc/player/web/v2/playurl", params, ref, cookie, &env); err != nil {
		return Playback{}, err
	}
	if env.Code != 0 {
		return Playback{}, &apiError{Code: env.Code, Message: env.Message}
	}

	// /pgc/player/web/v2/playurl wraps stream info inside result.video_info.
	var wrapper struct {
		VideoInfo json.RawMessage `json:"video_info"`
	}
	streamData := env.Result
	if json.Unmarshal(env.Result, &wrapper) == nil && len(wrapper.VideoInfo) > 2 && string(wrapper.VideoInfo) != "null" {
		streamData = wrapper.VideoInfo
	}
	return c.parsePlayURLPayload(streamData, "ep"+strconv.FormatInt(epID, 10), cid, qn, ref, loggedIn, isVIP, sdrOnly)
}
