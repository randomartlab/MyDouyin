package bili

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	appFeedKey = "1d8b6e7d45233436"
	appFeedSec = "560c52ccd288fed045859ed18bffd973"
	appFeedUA  = "Mozilla/5.0 BiliDroid/8.0.0 (bbcallen@gmail.com) os/android model/Pixel 7 mobi_app/android build/8000300 channel/master innerVer/8000310 osVer/14 network/2"

	bvXORCode  = int64(23442827791579)
	bvMaxAID   = int64(1) << 51
	bvAlphabet = "FcwAPNKTMug3GV5Lj7EJnHpWsx4tb8haYeviqBz6rkCy12mUSDQX9RdoZf"
)

// AVToBV converts a numeric Bilibili archive ID (aid) to its canonical BV1... ID
// using Bilibili's 64-bit XOR base-58 algorithm.
func AVToBV(aid int64) string {
	if aid <= 0 {
		return ""
	}
	b := []byte("BV1000000000")
	tmp := (bvMaxAID | aid) ^ bvXORCode
	for i := 11; i >= 3 && tmp > 0; i-- {
		b[i] = bvAlphabet[tmp%58]
		tmp /= 58
	}
	b[3], b[9] = b[9], b[3]
	b[4], b[7] = b[7], b[4]
	return string(b)
}

func signAppParams(params map[string]string, appKey, appSec string) string {
	keys := make([]string, 0, len(params)+1)
	cp := make(map[string]string, len(params)+1)
	for k, v := range params {
		if k == "sign" {
			continue
		}
		cp[k] = v
	}
	if appKey != "" {
		cp["appkey"] = appKey
	}
	for k := range cp {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(strings.ReplaceAll(url.QueryEscape(k), "+", "%20"))
		sb.WriteByte('=')
		sb.WriteString(strings.ReplaceAll(url.QueryEscape(cp[k]), "+", "%20"))
	}
	q := sb.String()
	sum := md5.Sum([]byte(q + appSec))
	return q + "&sign=" + hex.EncodeToString(sum[:])
}

func isAppTokenInvalidCode(code int) bool {
	switch code {
	case -101, -2, -658, -663:
		return true
	default:
		return false
	}
}

// AppRecommend fetches Bilibili's mobile App personalized homepage recommendation
// feed (GET /x/v2/feed/index), attaching the active access_key (derived from the
// Web login when missing) and account/device cookies. If an attached access_key
// is rejected as expired or invalid, only the App token is cleared (Web cookies
// remain intact) and the request retries once with a newly derived token, or
// without one, so feed/fallback stays unbroken.
func (c *Client) AppRecommend(ctx context.Context, idx int, pull bool) ([]Video, error) {
	cookie := c.cookieHeader(ctx)
	accessKey := c.ensureAppToken(ctx)
	nowSec := c.now().Unix()
	idxVal := int64(idx)
	if idxVal <= 0 {
		idxVal = nowSec
	}
	flush := "0"
	if idx > 0 && idx < 1000 {
		flush = itoa(idx)
	} else if pull {
		flush = "1"
	}
	pullStr := "false"
	if pull {
		pullStr = "true"
	}
	buildEndpoint := func(ak string) string {
		params := map[string]string{
			"appkey":   appFeedKey,
			"build":    "8000300",
			"c_locale": "zh_CN",
			"column":   "1", // single-column large cards carry the UP avatar; two-column small ones don't
			"flush":    flush,
			"fnval":    "464",
			"fnver":    "0",
			"fourk":    "1",
			"guidance": "0",
			"idx":      strconv.FormatInt(idxVal, 10),
			"mobi_app": "android",
			"network":  "wifi",
			"platform": "android",
			"pull":     pullStr,
			"qn":       "32",
			"s_locale": "zh_CN",
			"ts":       strconv.FormatInt(nowSec, 10),
		}
		if ak != "" {
			params["access_key"] = ak
		}
		return c.appBaseURL + "/x/v2/feed/index?" + signAppParams(params, appFeedKey, appFeedSec)
	}
	endpoint := buildEndpoint(accessKey)

	var (
		data         json.RawMessage
		tokenRetried bool
	)
	for attempt := 0; attempt <= 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", appFeedUA)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxJSONBodyBytes))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if resp.StatusCode == http.StatusPreconditionFailed {
			if attempt < 2 {
				if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
					return nil, serr
				}
				continue
			}
			return nil, &apiError{Code: riskCodeRateLimit}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		trimmed := strings.TrimSpace(string(body))
		if strings.HasPrefix(trimmed, "<") {
			return nil, &apiError{Code: riskCodeBlocked, Message: "返回了验证页面"}
		}
		var env apiEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("解析响应失败：%w", err)
		}
		if env.Code == riskCodeRateLimit && attempt < 2 {
			if serr := c.sleepBackoff(ctx, attempt+1); serr != nil {
				return nil, serr
			}
			continue
		}
		if env.Code != 0 && accessKey != "" && !tokenRetried && isAppTokenInvalidCode(env.Code) {
			c.clearAppToken(accessKey)
			accessKey = c.ensureAppToken(ctx)
			tokenRetried = true
			endpoint = buildEndpoint(accessKey)
			attempt--
			continue
		}
		if env.Code != 0 {
			return nil, &apiError{Code: env.Code, Message: env.errText()}
		}
		data = env.Data
		break
	}

	var payload struct {
		Items []rawAppFeedItem `json:"items"`
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]Video, 0, len(payload.Items))
	for _, it := range payload.Items {
		v, ok := it.toVideo()
		if !ok {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

type rawAppFeedItem struct {
	CardGoto        string        `json:"card_goto"`
	Goto            string        `json:"goto"`
	Param           flexInt64     `json:"param"`
	BVID            string        `json:"bvid"`
	Title           string        `json:"title"`
	Cover           string        `json:"cover"`
	CTime           flexInt64     `json:"ctime"`
	Desc            string        `json:"desc"`
	CoverLeftText1  string        `json:"cover_left_text_1"`
	CoverLeftText2  string        `json:"cover_left_text_2"`
	CoverRightText  string        `json:"cover_right_text"`
	RcmdReason      rawRcmdReason `json:"rcmd_reason"`
	RcmdReasonStyle struct {
		Text string `json:"text"`
	} `json:"rcmd_reason_style"`
	DescButton struct {
		Text string `json:"text"`
	} `json:"desc_button"`
	Args struct {
		AID    flexInt64 `json:"aid"`
		UpID   flexInt64 `json:"up_id"`
		UpName string    `json:"up_name"`
		TID    flexInt64 `json:"tid"`
		TName  string    `json:"tname"`
	} `json:"args"`
	PlayerArgs struct {
		AID      flexInt64 `json:"aid"`
		BVID     string    `json:"bvid"`
		CID      flexInt64 `json:"cid"`
		Duration flexInt64 `json:"duration"`
	} `json:"player_args"`
	Avatar struct {
		Cover string `json:"cover"`
	} `json:"avatar"`
	Mask struct {
		Avatar struct {
			Cover string `json:"cover"`
		} `json:"avatar"`
	} `json:"mask"`
	ThreePointV2 []struct {
		Type    string `json:"type"`
		Title   string `json:"title"`
		Reasons []struct {
			ID    int    `json:"id"`
			Name  string `json:"name"`
			Toast string `json:"toast"`
		} `json:"reasons"`
	} `json:"three_point_v2"`
}

func (it rawAppFeedItem) toVideo() (Video, bool) {
	cg := strings.ToLower(strings.TrimSpace(it.CardGoto))
	gt := strings.ToLower(strings.TrimSpace(it.Goto))
	if strings.HasPrefix(cg, "ad") || strings.HasPrefix(gt, "ad") {
		return Video{}, false
	}
	if cg != "av" && gt != "av" {
		return Video{}, false
	}

	aid := int64(it.Args.AID)
	if aid <= 0 {
		aid = int64(it.PlayerArgs.AID)
	}
	if aid <= 0 {
		aid = int64(it.Param)
	}
	bvid := strings.TrimSpace(it.BVID)
	if bvid == "" {
		bvid = strings.TrimSpace(it.PlayerArgs.BVID)
	}
	if bvid == "" && aid > 0 {
		bvid = AVToBV(aid)
	}
	title := cleanHTMLText(it.Title)
	if bvid == "" || title == "" {
		return Video{}, false
	}

	dur := time.Duration(int64(it.PlayerArgs.Duration)) * time.Second
	if dur <= 0 && it.CoverRightText != "" {
		dur = parseClockDuration(it.CoverRightText)
	}

	author := strings.TrimSpace(it.Args.UpName)
	if author == "" {
		author = strings.TrimSpace(it.DescButton.Text)
	}
	avatar := it.Avatar.Cover
	if avatar == "" {
		avatar = it.Mask.Avatar.Cover
	}

	reason := strings.TrimSpace(it.RcmdReason.Content)
	if reason == "" {
		reason = strings.TrimSpace(it.RcmdReasonStyle.Text)
	}

	var pub time.Time
	if it.CTime > 0 {
		pub = time.Unix(int64(it.CTime), 0)
	}

	var reasons []DislikeReason
	for _, tp := range it.ThreePointV2 {
		if !strings.EqualFold(strings.TrimSpace(tp.Type), "dislike") {
			continue
		}
		for _, r := range tp.Reasons {
			name := strings.TrimSpace(r.Name)
			if name == "" {
				continue
			}
			reasons = append(reasons, DislikeReason{
				ID:    r.ID,
				Name:  name,
				Toast: strings.TrimSpace(r.Toast),
			})
		}
	}

	return Video{
		AID:      aid,
		BVID:     bvid,
		CID:      int64(it.PlayerArgs.CID),
		Title:    title,
		Cover:    NormalizeImageURL(it.Cover),
		Duration: dur,
		PubDate:  pub,
		Owner: Author{
			MID:    int64(it.Args.UpID),
			Name:   author,
			Avatar: NormalizeImageURL(avatar),
		},
		Stat: Stat{
			View:    parseAppStatCount(it.CoverLeftText1),
			Danmaku: parseAppStatCount(it.CoverLeftText2),
		},
		Desc:           strings.TrimSpace(it.Desc),
		TID:            int(it.Args.TID),
		TName:          strings.TrimSpace(it.Args.TName),
		RcmdReason:     reason,
		DislikeReasons: reasons,
	}, true
}

func parseAppStatCount(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" || s == "-" || s == "--" {
		return 0
	}
	for _, suf := range []string{"次观看", "次播放", "观看", "播放", "弹幕", "点赞"} {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSpace(strings.TrimSuffix(s, suf))
			break
		}
	}
	return ParseCount(s)
}

// NormalizeTopicKey normalizes a Bilibili partition, channel, or tag label from
// web cards or App three_point_v2 dislike reasons for case-insensitive matching.
func NormalizeTopicKey(raw string) string {
	s := strings.TrimSpace(raw)
	for _, p := range []string{"减少此类内容：", "减少此类内容:", "减少：", "减少:", "频道：", "频道:", "标签：", "标签:", "分区：", "分区:"} {
		if after, ok := strings.CutPrefix(s, p); ok {
			s = strings.TrimSpace(after)
		}
	}
	return strings.ToLower(s)
}

// CleanTopicDisplay strips action prefixes from a muted topic label while
// preserving any "频道:xxx" / "标签:xxx" qualifier for display.
func CleanTopicDisplay(raw string) string {
	s := strings.TrimSpace(raw)
	for _, p := range []string{"减少此类内容：", "减少此类内容:", "减少：", "减少:"} {
		if after, ok := strings.CutPrefix(s, p); ok {
			s = strings.TrimSpace(after)
		}
	}
	return s
}

// DislikeReasonTopic extracts a channel/tag/partition target from an App
// three_point_v2 dislike reason name (e.g. "频道:单机游戏").
func DislikeReasonTopic(name string) (string, bool) {
	s := strings.TrimSpace(name)
	for _, prefix := range []string{"频道:", "频道：", "标签:", "标签：", "分区:", "分区："} {
		if after, ok := strings.CutPrefix(s, prefix); ok {
			if strings.TrimSpace(after) != "" {
				return s, true
			}
		}
	}
	return "", false
}

// DislikeReasonAuthor extracts an uploader name from an App three_point_v2
// dislike reason when it targets an UP author (e.g. "UP主:老番茄" or ID 4).
func DislikeReasonAuthor(r DislikeReason) (string, bool) {
	s := strings.TrimSpace(r.Name)
	for _, prefix := range []string{"UP主:", "UP主：", "UP:", "UP：", "不看UP主:", "不看UP主："} {
		if after, ok := strings.CutPrefix(s, prefix); ok {
			return strings.TrimSpace(after), true
		}
	}
	if r.ID == 4 && s != "" {
		return s, true
	}
	return "", false
}
