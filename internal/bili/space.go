package bili

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type rawEpisodeLink struct {
	EPID        flexInt64 `json:"ep_id"`
	RedirectURL string    `json:"redirect_url"`
	JumpURL     string    `json:"jump_url"`
}

func (l rawEpisodeLink) episodeID() int64 {
	if l.EPID > 0 {
		return int64(l.EPID)
	}
	return cmp.Or(bangumiIDFromURI(l.RedirectURL, "ep"), bangumiIDFromURI(l.JumpURL, "ep"))
}

type rawDynamicArchive struct {
	rawEpisodeLink
	AID          flexInt64 `json:"aid"`
	BVID         string    `json:"bvid"`
	Title        string    `json:"title"`
	Cover        string    `json:"cover"`
	Desc         string    `json:"desc"`
	DurationText string    `json:"duration_text"`
	Stat         struct {
		Play    flexString `json:"play"`
		Danmaku flexString `json:"danmaku"`
	} `json:"stat"`
}

// rawDynamicItem is one post of /x/polymer/web-dynamic/v1/feed/all; a
// forward holds the post it forwards in Orig.
type rawDynamicItem struct {
	IDStr string `json:"id_str"`
	Type  string `json:"type"`
	Basic struct {
		CommentID   flexInt64 `json:"comment_id_str"`
		CommentType int       `json:"comment_type"`
		RID         flexInt64 `json:"rid_str"`
	} `json:"basic"`
	Modules struct {
		Author struct {
			MID     flexInt64 `json:"mid"`
			Name    string    `json:"name"`
			Face    string    `json:"face"`
			PubTS   flexInt64 `json:"pub_ts"`
			PubTime string    `json:"pub_time"`
		} `json:"module_author"`
		Dynamic struct {
			Desc *struct {
				Text          string            `json:"text"`
				RichTextNodes []rawRichTextNode `json:"rich_text_nodes"`
			} `json:"desc"` // null for picture posts in the feed
			Topic *struct {
				Name string `json:"name"`
			} `json:"topic"`
			Major *struct {
				Type      string             `json:"type"`
				Archive   *rawDynamicArchive `json:"archive"`
				UGCSeason *rawDynamicArchive `json:"ugc_season"`
				PGC       *struct {
					EPID    flexInt64 `json:"epid"`
					Cover   string    `json:"cover"`
					Title   string    `json:"title"`
					SubType flexInt64 `json:"sub_type"`
				} `json:"pgc"`
				Opus *struct {
					Title   string `json:"title"`
					Summary *struct {
						Text          string            `json:"text"`
						RichTextNodes []rawRichTextNode `json:"rich_text_nodes"`
					} `json:"summary"`
					Pics []struct {
						URL string `json:"url"`
					} `json:"pics"`
				} `json:"opus"`
				// Legacy draw cards can omit both the title and the description.
				Draw *struct {
					ID    flexInt64 `json:"id"`
					RID   flexInt64 `json:"rid"`
					Items []struct {
						Src string `json:"src"`
					} `json:"items"`
				} `json:"draw"`
				Article *struct {
					ID     flexInt64 `json:"id"`
					CVID   flexInt64 `json:"cvid"`
					Title  string    `json:"title"`
					Desc   string    `json:"desc"`
					Covers []string  `json:"covers"`
				} `json:"article"`
			} `json:"major"`
		} `json:"module_dynamic"`
	} `json:"modules"`
	Orig *rawDynamicItem `json:"orig"`
}

type rawRichTextNode struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	OrigText string `json:"orig_text"`
	JumpURL  string `json:"jump_url"`
	Emoji    *struct {
		IconURL string `json:"icon_url"`
	} `json:"emoji"`
}

func flattenDynamicTitle(s string) string {
	return strings.Join(strings.Fields(cleanHTMLText(s)), " ")
}

func appendUniqueImageURLs(dst []string, urls ...string) []string {
	for _, raw := range urls {
		u := NormalizeImageURL(raw)
		if u == "" {
			continue
		}
		dup := false
		for _, existing := range dst {
			if existing == u {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, u)
		}
	}
	return dst
}

// A forward has its own thread. Never substitute the original video's aid
// or the feed id for a missing album/article id.
func (it *rawDynamicItem) setCommentTarget(p *DynamicPost) {
	p.CommentType, p.CommentOID = it.Basic.CommentType, int64(it.Basic.CommentID)
	major := it.Modules.Dynamic.Major
	if p.CommentType == 0 {
		switch {
		case p.Kind == "forward" || it.Type == "DYNAMIC_TYPE_WORD":
			p.CommentType = 17
		case p.Kind == "article":
			p.CommentType = 12
		case p.Kind == "draw" || it.Type == "DYNAMIC_TYPE_DRAW":
			p.CommentType = 11
		default:
			p.CommentType = 17
		}
	}
	if p.CommentOID > 0 {
		return
	}
	switch p.CommentType {
	case 11:
		p.CommentOID = int64(it.Basic.RID)
		if major != nil && major.Draw != nil {
			p.CommentOID = int64(cmp.Or(major.Draw.ID, major.Draw.RID, it.Basic.RID))
		}
	case 12:
		p.CommentOID = int64(it.Basic.RID)
		if major != nil && major.Article != nil {
			p.CommentOID = int64(cmp.Or(major.Article.ID, major.Article.CVID, it.Basic.RID))
		}
	case 17:
		if id, err := strconv.ParseInt(strings.TrimSpace(it.IDStr), 10, 64); err == nil {
			p.CommentOID = id
		}
	}
}

// card is the post as a grid card: a video plays, a picture or text post opens
// its detail/page; false for unsupported items (live room cards, empty posts).
func (it *rawDynamicItem) card(includeText bool) (Video, bool) {
	if strings.Contains(it.Type, "LIVE") {
		return Video{}, false
	}
	au := it.Modules.Author
	v := Video{
		PubText: strings.TrimSpace(au.PubTime),
		Owner:   Author{MID: int64(au.MID), Name: strings.TrimSpace(au.Name), Avatar: NormalizeImageURL(au.Face)},
	}
	if au.PubTS > 0 {
		v.PubDate = time.Unix(int64(au.PubTS), 0)
	}
	var topic string
	if tp := it.Modules.Dynamic.Topic; tp != nil {
		topic = strings.TrimSpace(tp.Name)
	}
	var descText string
	if d := it.Modules.Dynamic.Desc; d != nil {
		descText = cleanHTMLText(d.Text)
	}
	idStr := strings.TrimSpace(it.IDStr)
	if it.Orig != nil {
		orig, ok := it.Orig.card(includeText)
		if !ok {
			return Video{}, false
		}
		origAuthor := orig.Owner
		origTitle := orig.Title
		origText := orig.Desc
		var origPics []string
		var ref PostRef
		if orig.Dynamic != nil {
			ref = orig.Dynamic.BodyRef
			origTitle = orig.Dynamic.Title
			if orig.Dynamic.Text != "" {
				origText = orig.Dynamic.Text
			}
			origPics = append(origPics, orig.Dynamic.Pictures...)
		} else if orig.Cover != "" && orig.BVID == "" && orig.EPID == 0 {
			origPics = []string{orig.Cover}
		}
		origBVID := orig.BVID
		origCover := orig.Cover
		origLink := orig.Link
		// The forwarder's post, about the video, pictures, or text it forwards.
		orig.PubDate, orig.PubText, orig.Owner, orig.TName = v.PubDate, v.PubText, v.Owner, "转发"
		orig.Dynamic = &DynamicPost{
			ID:           cmp.Or(idStr, strings.TrimPrefix(origLink, "https://t.bilibili.com/")),
			Kind:         "forward",
			BodyRef:      ref,
			Topic:        topic,
			ForwardText:  descText,
			OrigAuthor:   origAuthor,
			OrigTitle:    origTitle,
			OrigText:     origText,
			OrigPictures: origPics,
			OrigBVID:     origBVID,
			OrigCover:    origCover,
			OrigLink:     origLink,
		}
		it.setCommentTarget(orig.Dynamic)
		if orig.BVID == "" && orig.EPID == 0 {
			if idStr != "" {
				orig.Link = "https://t.bilibili.com/" + idStr
			}
			if descText != "" {
				orig.Title = flattenDynamicTitle(descText)
			} else if orig.Title == "" {
				orig.Title = "转发动态"
			}
			orig.Desc = descText
		}
		return orig, true
	}
	major := it.Modules.Dynamic.Major
	if major != nil {
		if strings.Contains(major.Type, "LIVE") {
			return Video{}, false
		}
		if ep := major.PGC; ep != nil && ep.EPID > 0 {
			v.EPID = int64(ep.EPID)
			v.Title = cmp.Or(cleanHTMLText(ep.Title), v.Owner.Name)
			v.Cover = NormalizeImageURL(ep.Cover)
			for _, category := range PGCCategories {
				if category.ID == int(ep.SubType) {
					v.TName = category.Name
					break
				}
			}
			return v, true
		}
		if arc := cmp.Or(major.Archive, major.UGCSeason); arc != nil && strings.TrimSpace(arc.BVID) != "" {
			v.EPID = arc.episodeID()
			v.AID = int64(arc.AID)
			v.BVID = strings.TrimSpace(arc.BVID)
			v.Title = cleanHTMLText(arc.Title)
			v.Cover = NormalizeImageURL(arc.Cover)
			v.Desc = strings.TrimSpace(arc.Desc)
			v.Duration = parseClockDuration(arc.DurationText)
			v.Stat = Stat{View: ParseCount(string(arc.Stat.Play)), Danmaku: ParseCount(string(arc.Stat.Danmaku))}
			return v, true
		}
	}
	if idStr == "" {
		return Video{}, false
	}
	var (
		pics      []string
		opusTitle string
		body      string
	)
	if major != nil {
		if op := major.Opus; op != nil {
			for _, p := range op.Pics {
				pics = appendUniqueImageURLs(pics, p.URL)
			}
			opusTitle = cleanHTMLText(op.Title)
			if op.Summary != nil {
				body = cleanHTMLText(op.Summary.Text)
			}
		}
		if dr := major.Draw; dr != nil {
			for _, item := range dr.Items {
				pics = appendUniqueImageURLs(pics, item.Src)
			}
		}
		if art := major.Article; art != nil {
			pics = appendUniqueImageURLs(pics, art.Covers...)
			opusTitle = cmp.Or(opusTitle, cleanHTMLText(art.Title))
			body = cmp.Or(body, cleanHTMLText(art.Desc))
		}
	}
	body = cmp.Or(body, descText)
	if len(pics) == 0 {
		if !includeText {
			return Video{}, false
		}
		if major != nil && major.Opus == nil && major.Draw == nil && major.Article == nil && it.Type != "DYNAMIC_TYPE_WORD" {
			return Video{}, false
		}
		if opusTitle == "" && body == "" && topic == "" {
			return Video{}, false
		}
	}
	summary := cmp.Or(opusTitle, body)
	if summary == "" && topic != "" {
		summary = "#" + topic + "#"
	}
	fallbackTitle := "文字动态"
	kind := "word"
	v.TName = "动态"
	if len(pics) > 0 {
		fallbackTitle = "图文动态"
		kind = "draw"
		v.Cover = pics[0]
		v.TName = "图文"
	}
	if it.Type == "DYNAMIC_TYPE_ARTICLE" || (major != nil && major.Article != nil) {
		kind, v.TName = "article", "专栏"
	}
	v.Title = cmp.Or(flattenDynamicTitle(summary), fallbackTitle)
	v.Desc = body
	v.Link = "https://t.bilibili.com/" + idStr
	var textSegs []CommentSegment
	var richNodes []rawRichTextNode
	if major != nil && major.Opus != nil && major.Opus.Summary != nil && len(major.Opus.Summary.RichTextNodes) > 0 {
		richNodes = major.Opus.Summary.RichTextNodes
	} else if it.Modules.Dynamic.Desc != nil {
		richNodes = it.Modules.Dynamic.Desc.RichTextNodes
	}
	for _, nd := range richNodes {
		switch {
		case nd.Emoji != nil && strings.TrimSpace(nd.Emoji.IconURL) != "":
			textSegs = append(textSegs, CommentSegment{Kind: SegmentEmote, Text: nd.Text, URL: NormalizeImageURL(nd.Emoji.IconURL)})
		case nd.Text != "":
			textSegs = append(textSegs, CommentSegment{Kind: SegmentText, Text: nd.Text})
		}
	}
	v.Dynamic = &DynamicPost{
		ID:           idStr,
		Kind:         kind,
		Title:        opusTitle,
		Text:         body,
		Topic:        topic,
		Pictures:     pics,
		TextSegments: textSegs,
	}
	it.setCommentTarget(v.Dynamic)
	if kind == "article" || kind == "draw" || (major != nil && major.Opus != nil) {
		v.Dynamic.BodyRef.OpusID = idStr
		if major != nil && major.Article != nil {
			if id := cmp.Or(major.Article.CVID, major.Article.ID, it.Basic.RID); id > 0 {
				v.Dynamic.BodyRef.CVID = strconv.FormatInt(int64(id), 10)
			}
		}
	}
	return v, true
}

// DynamicVideos fetches the signed-in following feed or a public UP space.
// Both use the same post model, video filtering and offset pagination.
func (c *Client) DynamicVideos(ctx context.Context, q DynamicQuery) (DynamicPage, error) {
	if !q.Space {
		if err := c.requireLogin(); err != nil {
			return DynamicPage{}, err
		}
	}
	// A mixed feed page can contain only posts hidden by the 视频 filter.
	seen := make(map[string]bool)
	for {
		seen[q.Offset] = true
		page, err := c.dynamicPage(ctx, q)
		if err != nil || q.All || len(page.Items) > 0 || !page.HasMore {
			return page, err
		}
		if seen[page.NextOffset] {
			page.HasMore = false
			return page, nil
		}
		q.Offset = page.NextOffset
	}
}

func (c *Client) dynamicPage(ctx context.Context, q DynamicQuery) (DynamicPage, error) {
	offset := strings.TrimSpace(q.Offset)
	// The server's video filter excludes followed series. Keep episodes and
	// UP videos in feed order and filter non-video cards locally (#589).
	params := map[string]string{
		"type":            "all",
		"timezone_offset": "-480",
	}
	if q.All {
		// Without itemOpusStyle, Bilibili sends some titled posts as images only.
		params["features"] = "itemOpusStyle"
	}
	if !q.All && q.MID > 0 {
		params["type"] = "video"
	}
	if q.MID > 0 {
		params["host_mid"] = strconv.FormatInt(q.MID, 10)
	}
	if offset != "" {
		params["offset"] = offset
	}
	path, ref := "/x/polymer/web-dynamic/v1/feed/all", "https://t.bilibili.com/"
	if q.Space {
		path, ref = "/x/polymer/web-dynamic/v1/feed/space", "https://space.bilibili.com/"+params["host_mid"]+"/dynamic"
	}
	data, code, err := c.getAPI(ctx, path, params, false, ref)
	if code == riskCodeBlocked {
		data, _, err = c.getAPI(ctx, path, params, true, ref)
	}
	if err != nil {
		return DynamicPage{}, err
	}
	var payload struct {
		HasMore bool             `json:"has_more"`
		Offset  string           `json:"offset"`
		Items   []rawDynamicItem `json:"items"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return DynamicPage{}, err
	}
	includeText := q.All && q.IncludeText
	out := make([]Video, 0, len(payload.Items))
	for i := range payload.Items {
		if v, ok := payload.Items[i].card(includeText); ok && (q.All || v.BVID != "" || v.EPID > 0) {
			out = append(out, v)
		}
	}
	return DynamicPage{
		Items:      out,
		NextOffset: strings.TrimSpace(payload.Offset),
		HasMore:    payload.HasMore && payload.Offset != "" && payload.Offset != offset,
	}, nil
}

// DynamicUps lists the followed uploaders of 动态's side panel, as the web's
// /x/polymer/web-dynamic/v1/portal orders them, those with new posts first.
func (c *Client) DynamicUps(ctx context.Context) ([]DynamicUp, error) {
	if err := c.requireLogin(); err != nil {
		return nil, err
	}
	data, _, err := c.getAPI(ctx, "/x/polymer/web-dynamic/v1/portal", map[string]string{"up_list_more": "0"}, false, "https://t.bilibili.com/")
	if err != nil {
		return nil, err
	}
	type rawUp struct {
		MID       flexInt64 `json:"mid"`
		Name      string    `json:"uname"`
		Face      string    `json:"face"`
		HasUpdate bool      `json:"has_update"`
	}
	var payload struct {
		UpList json.RawMessage `json:"up_list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	// up_list is a list, or an object holding it in items.
	var ups []rawUp
	if json.Unmarshal(payload.UpList, &ups) != nil {
		var wrapped struct {
			Items []rawUp `json:"items"`
		}
		if err := json.Unmarshal(payload.UpList, &wrapped); err != nil {
			return nil, err
		}
		ups = wrapped.Items
	}
	out := make([]DynamicUp, 0, len(ups))
	for _, u := range ups {
		if u.MID > 0 {
			out = append(out, DynamicUp{
				Author:  Author{MID: int64(u.MID), Name: strings.TrimSpace(u.Name), Avatar: NormalizeImageURL(u.Face)},
				Updated: u.HasUpdate,
			})
		}
	}
	return out, nil
}

// History fetches cloud watch history via /x/web-interface/history/cursor
// (supporting both UGC archive videos and Bangumi/PGC episodes).
func (c *Client) History(ctx context.Context, cursor HistoryCursor) (HistoryPage, error) {
	if err := c.requireLogin(); err != nil {
		return HistoryPage{}, err
	}
	params := map[string]string{
		"ps": "20",
	}
	if cursor.Business != "" {
		params["business"] = cursor.Business
	}
	if cursor.Max > 0 {
		params["max"] = strconv.FormatInt(cursor.Max, 10)
	}
	if cursor.ViewAt > 0 {
		params["view_at"] = strconv.FormatInt(cursor.ViewAt, 10)
	}
	data, _, err := c.getAPI(ctx, "/x/web-interface/history/cursor", params, false, defaultReferer)
	if err != nil {
		return HistoryPage{}, err
	}
	var payload struct {
		Cursor struct {
			Max      flexInt64 `json:"max"`
			ViewAt   flexInt64 `json:"view_at"`
			Business string    `json:"business"`
			PS       flexInt64 `json:"ps"`
		} `json:"cursor"`
		List []struct {
			Title       string    `json:"title"`
			ShowTitle   string    `json:"show_title"`
			Cover       string    `json:"cover"`
			Kid         flexInt64 `json:"kid"`
			Duration    flexInt64 `json:"duration"`
			Progress    flexInt64 `json:"progress"`
			ViewAt      flexInt64 `json:"view_at"`
			AuthorName  string    `json:"author_name"`
			AuthorFace  string    `json:"author_face"`
			AuthorMID   flexInt64 `json:"author_mid"`
			TagName     string    `json:"tag_name"`
			Badge       string    `json:"badge"`
			URI         string    `json:"uri"`
			HistoryInfo struct {
				OID      flexInt64 `json:"oid"`
				EPID     flexInt64 `json:"epid"`
				BVID     string    `json:"bvid"`
				CID      flexInt64 `json:"cid"`
				Part     string    `json:"part"`
				Business string    `json:"business"`
			} `json:"history"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return HistoryPage{}, err
	}
	items := make([]HistoryItem, 0, len(payload.List))
	for _, it := range payload.List {
		biz := strings.TrimSpace(it.HistoryInfo.Business)
		bvid := strings.TrimSpace(it.HistoryInfo.BVID)
		isPGC := biz == "pgc" && (it.HistoryInfo.EPID > 0 || it.HistoryInfo.OID > 0 || it.Kid > 0)
		if !isPGC && bvid == "" {
			continue
		}
		var prog time.Duration
		if it.Progress < 0 {
			prog = -time.Second // finished watching sentinel
		} else {
			prog = time.Duration(int64(it.Progress)) * time.Second
		}
		var viewAt time.Time
		if it.ViewAt > 0 {
			viewAt = time.Unix(int64(it.ViewAt), 0)
		}
		partTitle := strings.TrimSpace(it.HistoryInfo.Part)
		if partTitle == "" {
			partTitle = strings.TrimSpace(it.ShowTitle)
		}
		var seasonID, epID int64
		if isPGC {
			// For pgc, kid is the season and history.oid the episode's aid.
			seasonID = int64(it.Kid)
			if seasonID == 0 {
				seasonID = bangumiIDFromURI(it.URI, "ss")
			}
			epID = int64(it.HistoryInfo.EPID)
			if bvid == "" {
				bvid = "ep" + strconv.FormatInt(epID, 10)
			}
		}
		ownerName := strings.TrimSpace(it.AuthorName)
		if ownerName == "" && isPGC {
			ownerName = strings.TrimSpace(it.Badge)
		}
		items = append(items, HistoryItem{
			Video: Video{
				AID:      int64(it.HistoryInfo.OID),
				BVID:     bvid,
				CID:      int64(it.HistoryInfo.CID),
				Title:    cleanHTMLText(it.Title),
				Cover:    NormalizeImageURL(it.Cover),
				Duration: time.Duration(int64(it.Duration)) * time.Second,
				TName:    strings.TrimSpace(it.TagName),
				Owner: Author{
					MID:    int64(it.AuthorMID),
					Name:   ownerName,
					Avatar: NormalizeImageURL(it.AuthorFace),
				},
			},
			Progress:  prog,
			ViewAt:    viewAt,
			PartTitle: partTitle,
			Business:  biz,
			SeasonID:  seasonID,
			EPID:      epID,
		})
	}
	next := HistoryCursor{
		Max:      int64(payload.Cursor.Max),
		ViewAt:   int64(payload.Cursor.ViewAt),
		Business: strings.TrimSpace(payload.Cursor.Business),
	}
	hasMore := len(payload.List) > 0 && (next.Max > 0 || next.ViewAt > 0) && next != cursor
	return HistoryPage{Items: items, Next: next, HasMore: hasMore}, nil
}

func bangumiIDFromURI(uri, prefix string) int64 {
	_, rest, ok := strings.Cut(uri, "/bangumi/play/"+prefix)
	if !ok {
		return 0
	}
	if i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		rest = rest[:i]
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// FavResources fetches videos inside favorite folder folderID.
func (c *Client) FavResources(ctx context.Context, folderID int64, page int) ([]Video, bool, error) {
	if err := c.requireLogin(); err != nil {
		return nil, false, err
	}
	if folderID <= 0 {
		return nil, false, errors.New("bili: missing folder id")
	}
	if page < 1 {
		page = 1
	}
	p, err := c.collectionPage(ctx, Collection{ID: folderID}, 0, page)
	if err != nil {
		return nil, false, err
	}
	return p.videos(), p.more((page-1)*20 + len(p.Medias)), nil
}

type favPage struct {
	Info    rawCollection `json:"info"`
	HasMore *flexBool     `json:"has_more"`
	Medias  []struct {
		ID       flexInt64 `json:"id"`
		CID      flexInt64 `json:"cid"`
		BVID     string    `json:"bvid"`
		LegacyBV string    `json:"bv_id"`
		Title    string    `json:"title"`
		Cover    string    `json:"cover"`
		Intro    string    `json:"intro"`
		Duration flexInt64 `json:"duration"`
		PubTime  flexInt64 `json:"pubtime"`
		Attr     flexInt64 `json:"attr"` // non-zero bit 0/9 indicates invalid/deleted video
		Upper    struct {
			MID  flexInt64 `json:"mid"`
			Name string    `json:"name"`
			Face string    `json:"face"`
		} `json:"upper"`
		CntInfo struct {
			Play    flexInt64 `json:"play"`
			Danmaku flexInt64 `json:"danmaku"`
			Collect flexInt64 `json:"collect"`
		} `json:"cnt_info"`
	} `json:"medias"`
}

func (payload favPage) videos() []Video {
	out := make([]Video, 0, len(payload.Medias))
	for _, m := range payload.Medias {
		bvid := strings.TrimSpace(cmp.Or(m.BVID, m.LegacyBV))
		if m.ID <= 0 && bvid == "" {
			continue
		}
		title := cleanHTMLText(m.Title)
		invalid := int64(m.Attr) != 0 || title == "已失效视频" || bvid == ""
		if title == "" && invalid {
			title = "已失效视频"
		}
		var pub time.Time
		if m.PubTime > 0 {
			pub = time.Unix(int64(m.PubTime), 0)
		}
		out = append(out, Video{
			AID:      int64(m.ID),
			CID:      int64(m.CID),
			BVID:     bvid,
			Title:    title,
			Cover:    NormalizeImageURL(m.Cover),
			Desc:     strings.TrimSpace(m.Intro),
			Duration: time.Duration(int64(m.Duration)) * time.Second,
			PubDate:  pub,
			Invalid:  invalid,
			Owner: Author{
				MID:    int64(m.Upper.MID),
				Name:   strings.TrimSpace(m.Upper.Name),
				Avatar: NormalizeImageURL(m.Upper.Face),
			},
			Stat: Stat{
				View:     int64(m.CntInfo.Play),
				Danmaku:  int64(m.CntInfo.Danmaku),
				Favorite: int64(m.CntInfo.Collect),
			},
		})
	}
	return out
}

// WatchLater fetches the signed-in user's "稍后再看" queue (/x/v2/history/toview).
func (c *Client) WatchLater(ctx context.Context) ([]Video, error) {
	if err := c.requireLogin(); err != nil {
		return nil, err
	}
	data, _, err := c.getAPI(ctx, "/x/v2/history/toview", nil, false, defaultReferer)
	if err != nil {
		return nil, err
	}
	var payload struct {
		List []rawVideo `json:"list"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]Video, 0, len(payload.List))
	for _, it := range payload.List {
		v := it.toVideo()
		if v.BVID != "" {
			out = append(out, v)
		}
	}
	return out, nil
}

// AddWatchLater appends a video to the user's Watch Later list.
func (c *Client) AddWatchLater(ctx context.Context, bvid string) error {
	if err := c.requireLogin(); err != nil {
		return err
	}
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return errors.New("bili: empty bvid")
	}
	_, _, err := c.postAPI(ctx, "/x/v2/history/toview/add", url.Values{"bvid": {bvid}}, defaultReferer)
	return err
}

// RemoveWatchLater deletes a video from the user's Watch Later list.
func (c *Client) RemoveWatchLater(ctx context.Context, aid int64) error {
	if err := c.requireLogin(); err != nil {
		return err
	}
	if aid <= 0 {
		return errors.New("bili: invalid aid")
	}
	_, _, err := c.postAPI(ctx, "/x/v2/history/toview/del", url.Values{"aid": {strconv.FormatInt(aid, 10)}}, defaultReferer)
	return err
}

// SpaceProfile fetches an uploader's card, follower/like stats, and follow
// state via /x/web-interface/card (stable for both guests and signed-in users).
func (c *Client) SpaceProfile(ctx context.Context, mid int64) (SpaceProfile, error) {
	if mid <= 0 {
		return SpaceProfile{}, errors.New("bili: invalid uploader mid")
	}
	ref := "https://space.bilibili.com/" + strconv.FormatInt(mid, 10) + "/"
	var (
		wg        sync.WaitGroup
		cardData  json.RawMessage
		cardErr   error
		following bool
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		cardData, _, cardErr = c.getAPI(ctx, "/x/web-interface/card", map[string]string{
			"mid":   strconv.FormatInt(mid, 10),
			"photo": "true",
		}, false, ref)
	}()
	if c.LoggedIn() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := c.AuthorRelation(ctx, mid); err == nil {
				following = ok
			}
		}()
	}
	wg.Wait()
	if cardErr != nil {
		return SpaceProfile{}, cardErr
	}
	var payload struct {
		Card struct {
			MID       flexInt64 `json:"mid"`
			Name      string    `json:"name"`
			Face      string    `json:"face"`
			Sign      string    `json:"sign"`
			Attention flexInt64 `json:"attention"`
			Fans      flexInt64 `json:"fans"`
			LevelInfo struct {
				CurrentLevel flexInt64 `json:"current_level"`
			} `json:"level_info"`
			VIP struct {
				Status flexInt64 `json:"status"`
				Label  struct {
					Text string `json:"text"`
				} `json:"label"`
			} `json:"vip"`
			Official struct {
				Title string `json:"title"`
			} `json:"Official"`
		} `json:"card"`
		ArchiveCount flexInt64 `json:"archive_count"`
		Follower     flexInt64 `json:"follower"`
		LikeNum      flexInt64 `json:"like_num"`
		Following    bool      `json:"following"`
	}
	if err := json.Unmarshal(cardData, &payload); err != nil {
		return SpaceProfile{}, err
	}
	fans := int64(payload.Follower)
	if fans == 0 {
		fans = int64(payload.Card.Fans)
	}
	vipLabel := ""
	if payload.Card.VIP.Status == 1 {
		vipLabel = strings.TrimSpace(payload.Card.VIP.Label.Text)
	}
	return SpaceProfile{
		MID:          mid,
		Name:         strings.TrimSpace(payload.Card.Name),
		Avatar:       NormalizeImageURL(payload.Card.Face),
		Sign:         strings.TrimSpace(payload.Card.Sign),
		Level:        int(payload.Card.LevelInfo.CurrentLevel),
		VIPLabel:     vipLabel,
		Official:     strings.TrimSpace(payload.Card.Official.Title),
		Fans:         fans,
		Following:    int64(payload.Card.Attention),
		Likes:        int64(payload.LikeNum),
		ArchiveCount: int64(payload.ArchiveCount),
		IsFollowing:  following || payload.Following,
	}, nil
}

// SpaceVideos lists videos uploaded by mid via /x/space/wbi/arc/search.
// Because Bilibili frequently applies -412/-352 anti-bot limits on guest
// space archive requests, guest failures automatically fall back to public
// seasons_series + search results filtered by mid (guestFallback=true).
func (c *Client) SpaceVideos(ctx context.Context, mid int64, page int, order, fallbackAuthor string) ([]Video, bool, bool, error) {
	if mid <= 0 {
		return nil, false, false, errors.New("bili: invalid mid")
	}
	if page < 1 {
		page = 1
	}
	if order != "click" && order != "stow" {
		order = "pubdate"
	}
	ref := "https://space.bilibili.com/" + strconv.FormatInt(mid, 10) + "/"
	params := map[string]string{
		"mid":          strconv.FormatInt(mid, 10),
		"ps":           "20",
		"pn":           itoa(page),
		"order":        order,
		"tid":          "0",
		"platform":     "web",
		"web_location": "1550101",
	}
	data, code, err := c.getAPI(ctx, "/x/space/wbi/arc/search", params, true, ref)
	if err == nil {
		var payload struct {
			List struct {
				VList []struct {
					AID         flexInt64 `json:"aid"`
					BVID        string    `json:"bvid"`
					Title       string    `json:"title"`
					Pic         string    `json:"pic"`
					Author      string    `json:"author"`
					MID         flexInt64 `json:"mid"`
					Length      string    `json:"length"`
					Created     flexInt64 `json:"created"`
					Play        flexInt64 `json:"play"` // Bilibili returns "--" for charging/new videos
					VideoReview flexInt64 `json:"video_review"`
					Comment     flexInt64 `json:"comment"`
					Description string    `json:"description"`
					Charging    bool      `json:"is_charging_arc"`
					ElecBadge   string    `json:"elec_arc_badge"` // "充电专属"
				} `json:"vlist"`
			} `json:"list"`
			Page struct {
				PN    flexInt64 `json:"pn"`
				PS    flexInt64 `json:"ps"`
				Count flexInt64 `json:"count"`
			} `json:"page"`
		}
		if uerr := json.Unmarshal(data, &payload); uerr != nil {
			return nil, false, false, uerr
		}
		out := make([]Video, 0, len(payload.List.VList))
		for _, it := range payload.List.VList {
			if it.BVID == "" {
				continue
			}
			var pub time.Time
			if it.Created > 0 {
				pub = time.Unix(int64(it.Created), 0)
			}
			badge := strings.TrimSpace(it.ElecBadge)
			if badge == "" && it.Charging {
				badge = "充电专属"
			}
			out = append(out, Video{
				PayBadge: badge,
				AID:      int64(it.AID),
				BVID:     strings.TrimSpace(it.BVID),
				Title:    cleanHTMLText(it.Title),
				Cover:    NormalizeImageURL(it.Pic),
				Duration: parseClockDuration(it.Length),
				PubDate:  pub,
				Desc:     strings.TrimSpace(it.Description),
				Owner: Author{
					MID:  mid,
					Name: strings.TrimSpace(it.Author),
				},
				Stat: Stat{
					View:    int64(it.Play),
					Danmaku: int64(it.VideoReview),
					Reply:   int64(it.Comment),
				},
			})
		}
		hasMore := page*max(1, int(payload.Page.PS)) < int(payload.Page.Count) && len(out) > 0
		return out, hasMore, false, nil
	}

	// Guest anti-bot fallback when /x/space/wbi/arc/search returns -412 / -352.
	if !c.LoggedIn() && (code == riskCodeRateLimit || code == riskCodeBlocked || code == riskCodeForbidden) {
		items := c.spaceVideosGuestFallback(ctx, mid, page, fallbackAuthor, ref)
		return items, false, true, nil
	}
	return nil, false, false, err
}

func (c *Client) spaceVideosGuestFallback(ctx context.Context, mid int64, page int, authorName, ref string) []Video {
	if page > 1 {
		return nil
	}
	seen := map[string]bool{}
	var out []Video
	add := func(v Video) {
		if v.BVID == "" || seen[v.BVID] {
			return
		}
		seen[v.BVID] = true
		out = append(out, v)
	}

	// 1. Pinned / masterpiece video.
	if d, _, err := c.getAPI(ctx, "/x/space/top/arc", map[string]string{"vmid": strconv.FormatInt(mid, 10)}, false, ref); err == nil {
		var rv rawVideo
		if json.Unmarshal(d, &rv) == nil {
			add(rv.toVideo())
		}
	}

	// 2. Public seasons & series collections on the UP's homepage.
	if d, _, err := c.getAPI(ctx, "/x/polymer/web-space/home/seasons_series", map[string]string{
		"mid": strconv.FormatInt(mid, 10), "page_num": "1", "page_size": "20",
	}, false, ref); err == nil {
		var payload struct {
			ItemsLists struct {
				SeasonsList []struct {
					Archives []struct {
						AID      int64  `json:"aid"`
						BVID     string `json:"bvid"`
						Title    string `json:"title"`
						Pic      string `json:"pic"`
						Duration int64  `json:"duration"`
						PubDate  int64  `json:"pubdate"`
						Stat     struct {
							View int64 `json:"view"`
						} `json:"stat"`
					} `json:"archives"`
				} `json:"seasons_list"`
				SeriesList []struct {
					Archives []struct {
						AID      int64  `json:"aid"`
						BVID     string `json:"bvid"`
						Title    string `json:"title"`
						Pic      string `json:"pic"`
						Duration int64  `json:"duration"`
						PubDate  int64  `json:"pubdate"`
						Stat     struct {
							View int64 `json:"view"`
						} `json:"stat"`
					} `json:"archives"`
				} `json:"series_list"`
			} `json:"items_lists"`
		}
		if json.Unmarshal(d, &payload) == nil {
			for _, s := range payload.ItemsLists.SeasonsList {
				for _, a := range s.Archives {
					add(Video{
						AID: a.AID, BVID: a.BVID, Title: cleanHTMLText(a.Title),
						Cover: NormalizeImageURL(a.Pic), Duration: time.Duration(a.Duration) * time.Second,
						PubDate: time.Unix(a.PubDate, 0), Owner: Author{MID: mid, Name: authorName},
						Stat: Stat{View: a.Stat.View},
					})
				}
			}
			for _, s := range payload.ItemsLists.SeriesList {
				for _, a := range s.Archives {
					add(Video{
						AID: a.AID, BVID: a.BVID, Title: cleanHTMLText(a.Title),
						Cover: NormalizeImageURL(a.Pic), Duration: time.Duration(a.Duration) * time.Second,
						PubDate: time.Unix(a.PubDate, 0), Owner: Author{MID: mid, Name: authorName},
						Stat: Stat{View: a.Stat.View},
					})
				}
			}
		}
	}

	// 3. Supplement with video search filtered strictly to Owner.MID == mid.
	if strings.TrimSpace(authorName) != "" && len(out) < 12 {
		if sr, _, err := c.Search(ctx, authorName, 1); err == nil {
			for _, v := range sr {
				if v.Owner.MID == mid {
					add(v)
				}
			}
		}
	}
	return out
}

// SearchUsers searches Bilibili uploaders via search_type=bili_user.
func (c *Client) SearchUsers(ctx context.Context, keyword string, page int) ([]SearchUser, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, false, nil
	}
	if page < 1 {
		page = 1
	}
	params := map[string]string{
		"search_type": "bili_user",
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
			MID    flexInt64 `json:"mid"`
			Uname  string    `json:"uname"`
			UPic   string    `json:"upic"`
			USign  string    `json:"usign"`
			Fans   flexInt64 `json:"fans"`
			Videos flexInt64 `json:"videos"`
			Level  flexInt64 `json:"level"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, err
	}
	out := make([]SearchUser, 0, len(payload.Result))
	for _, u := range payload.Result {
		if u.MID <= 0 {
			continue
		}
		out = append(out, SearchUser{
			MID:    int64(u.MID),
			Name:   cleanHTMLText(u.Uname),
			Avatar: NormalizeImageURL(u.UPic),
			Sign:   strings.TrimSpace(u.USign),
			Fans:   int64(u.Fans),
			Videos: int64(u.Videos),
			Level:  int(u.Level),
		})
	}
	return out, len(out) > 0 && (payload.NumPages == 0 || page < int(payload.NumPages)), nil
}

// ParseCount converts Bilibili count words like "12.3万" or "456" to int64.
func ParseCount(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return 0
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		mult = 1e8
		s = strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		mult = 1e4
		s = strings.TrimSuffix(s, "万")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return int64(math.Round(v * mult))
}
