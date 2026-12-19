package dy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// CommentImage describes an image already uploaded to ByteDance ImageX,
// ready to attach to a published comment.
type CommentImage struct {
	URI    string
	Width  int
	Height int
	Format string // "jpeg", "png", "webp", "gif"
}

// PublishMention identifies an account mentioned (@Nickname) in a comment
// draft. PublishComment resolves each mention against the trimmed comment text
// and encodes matching spans as Douyin's UTF-16 text_extra entries.
type PublishMention struct {
	UserID   string
	SecUID   string
	Nickname string
}

type publishTextExtra struct {
	Start  int    `json:"start"`
	End    int    `json:"end"`
	UserID string `json:"user_id,omitempty"`
	SecUID string `json:"sec_uid,omitempty"`
	Type   int    `json:"type"`
}

type resolvedMention struct {
	byteStart  int
	byteEnd    int
	utf16Start int
	utf16End   int
	userID     string
	secUID     string
}

func resolvePublishMentions(text string, mentions []PublishMention) []resolvedMention {
	if text == "" || len(mentions) == 0 {
		return nil
	}
	utf16Of := make([]int, len(text)+1)
	u := 0
	for i, r := range text {
		utf16Of[i] = u
		if r > 0xffff {
			u += 2
		} else {
			u++
		}
	}
	utf16Of[len(text)] = u

	order := make([]int, 0, len(mentions))
	for i, m := range mentions {
		if m.Nickname == "" || (m.UserID == "" && m.SecUID == "") {
			continue
		}
		order = append(order, i)
	}
	if len(order) == 0 {
		return nil
	}
	// Match longer nicknames before shorter prefixes so "@小明" claims its
	// span before "@小" can steal its prefix; stable sort keeps original order
	// for identical nicknames.
	slices.SortStableFunc(order, func(a, b int) int {
		return len(mentions[b].Nickname) - len(mentions[a].Nickname)
	})

	var out []resolvedMention
	overlaps := func(s, e int) bool {
		for _, r := range out {
			if s < r.byteEnd && r.byteStart < e {
				return true
			}
		}
		return false
	}
	for _, idx := range order {
		m := mentions[idx]
		token := "@" + m.Nickname
		for searchFrom := 0; searchFrom <= len(text)-len(token); {
			rel := strings.Index(text[searchFrom:], token)
			if rel < 0 {
				break
			}
			s := searchFrom + rel
			e := s + len(token)
			if (e == len(text) || utf8.RuneStart(text[e])) && !overlaps(s, e) {
				out = append(out, resolvedMention{
					byteStart:  s,
					byteEnd:    e,
					utf16Start: utf16Of[s],
					utf16End:   utf16Of[e],
					userID:     m.UserID,
					secUID:     m.SecUID,
				})
				break
			}
			searchFrom = s + 1
		}
	}
	slices.SortFunc(out, func(a, b resolvedMention) int { return a.byteStart - b.byteStart })
	return out
}

func encodePublishTextExtra(resolved []resolvedMention) string {
	if len(resolved) == 0 {
		return "[]"
	}
	extras := make([]publishTextExtra, len(resolved))
	for i, r := range resolved {
		extras[i] = publishTextExtra{
			Start:  r.utf16Start,
			End:    r.utf16End,
			UserID: r.userID,
			SecUID: r.secUID,
			Type:   0,
		}
	}
	b, err := json.Marshal(extras)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func commentLinksFromResolved(text string, resolved []resolvedMention) []CommentLink {
	if len(resolved) == 0 {
		return nil
	}
	extras := make([]commentExtra, 0, len(resolved))
	for _, r := range resolved {
		if r.secUID == "" {
			continue
		}
		extras = append(extras, commentExtra{
			Start:  r.utf16Start,
			End:    r.utf16End,
			Type:   0,
			SecUID: r.secUID,
		})
	}
	if len(extras) == 0 {
		return nil
	}
	return (comment{Text: text, Extra: extras}).links()
}

// CommentMentionLinks resolves mentions against text and returns CommentLink
// spans (preserving plain URLs too) for local rendering when a publish response
// omits text_extra.
func CommentMentionLinks(text string, mentions []PublishMention) []CommentLink {
	return commentLinksFromResolved(text, resolvePublishMentions(text, mentions))
}

// PublishCommentReq describes a new top-level comment or reply.
type PublishCommentReq struct {
	VideoID        string
	Text           string
	Mentions       []PublishMention
	ReplyID        string // parent top-level comment ID when replying
	ReplyToReplyID string // target nested reply ID when replying to a reply
	Image          *CommentImage
	Sticker        *DMSticker
	Pasted         bool // true when the image came from clipboard paste
}

// PublishComment posts a comment or reply on a video through the logged-in
// WebView page so Douyin's security SDKs sign it. It never retries automatically
// so a slow or ambiguous response cannot double-post a comment.
func (c *Client) PublishComment(req PublishCommentReq) (Comment, error) {
	if req.VideoID == "" {
		return Comment{}, errors.New("缺少视频 ID")
	}
	text := strings.TrimSpace(req.Text)
	if s := req.Sticker; s != nil {
		if req.Image != nil || s.stickerID() == "" && s.Animated.URI == "" {
			return Comment{}, errors.New("无法发送此表情")
		}
	} else if text == "" && (req.Image == nil || req.Image.URI == "") {
		return Comment{}, errors.New("请输入评论内容或添加图片")
	}
	writeGate.lock(true)
	defer writeGate.unlock()
	if c.web == nil {
		return Comment{}, errNoWeb
	}

	resolved := resolvePublishMentions(text, req.Mentions)
	body := url.Values{
		"aweme_id":               {req.VideoID},
		"text":                   {text},
		"text_extra":             {encodePublishTextExtra(resolved)},
		"comment_send_celltime":  {"0"},
		"comment_video_celltime": {"0"},
	}
	if req.ReplyID != "" && req.ReplyID != "0" {
		body.Set("reply_id", req.ReplyID)
		if req.ReplyToReplyID != "" && req.ReplyToReplyID != "0" {
			body.Set("reply_to_reply_id", req.ReplyToReplyID)
		} else {
			body.Set("reply_to_reply_id", "0")
		}
	}
	if s := req.Sticker; s != nil {
		for key, value := range map[string]string{
			"sticker_id": s.stickerID(), "sticker_uri": s.Animated.URI,
			"sticker_format": s.Type, "sticker_author_sec_uid": s.Author.SecUID,
		} {
			if value != "" {
				body.Set(key, value)
			}
		}
		body.Set("sticker_width", fmt.Sprint(s.Width))
		body.Set("sticker_height", fmt.Sprint(s.Height))
		body.Set("sticker_type", fmt.Sprint(s.StickerType))
		body.Set("paste_edit_method", "non_paste")
		body.Set("one_level_comment_rank", "-1")
	}
	if req.Image != nil && req.Image.URI != "" {
		body.Set("image_uri_list", req.Image.URI)
		body.Set("image_widths", fmt.Sprint(req.Image.Width))
		body.Set("image_heights", fmt.Sprint(req.Image.Height))
		body.Set("image_formats", req.Image.Format)
		if req.Pasted {
			body.Set("paste_edit_method", "paste")
		} else {
			body.Set("paste_edit_method", "non_paste")
		}
		body.Set("one_level_comment_rank", "-1")
	}

	args, _ := json.Marshal([]string{body.Encode()})
	reqPrefix := "const [bodyStr] = " + string(args) + `;
const ck = (n) => {
  const s = (typeof document !== "undefined" && document.cookie) || "";
  const m = s.match(new RegExp("(?:^|;\\s*)" + n + "=([^;]*)"));
  return m ? decodeURIComponent(m[1]) : "";
};
const fp = ck("s_v_web_id") || ck("verifyFp");
const q = new URLSearchParams({
  app_name: "aweme",
  enter_from: "video_detail",
  previous_page: "video_detail",
  device_platform: "webapp",
  aid: "6383",
  channel: "channel_pc_web",
  pc_client_type: "1",
  version_code: "170400",
  version_name: "17.4.0",
});
for (const [k, v] of [["msToken", ck("msToken")], ["webid", ck("webid")], ["verifyFp", fp], ["fp", fp]]) {
  if (v) q.set(k, v);
}
const u = "https://www.douyin.com/aweme/v1/web/comment/publish?" + q.toString();
const fetchInit = {
  method: "POST",
  credentials: "include",
  headers: {
    "content-type": "application/x-www-form-urlencoded; charset=UTF-8",
    "x-secsdk-csrf-token": "DOWNGRADE",
  },
  body: bodyStr,
};`
	js := reqPrefix + `
const capEl = document.getElementById("captcha_container");
const capBefore = capEl ? capEl.childElementCount : 0;
const bodyBefore = document.body ? document.body.childElementCount : 0;
const hasCaptcha = () => {
  if (capEl && capEl.childElementCount > capBefore) return true;
  if (window.__mdSignPage && document.body && document.body.childElementCount > bodyBefore) {
    for (let i = bodyBefore; i < document.body.children.length; i++) {
      const tag = document.body.children[i].tagName;
      if (tag !== "SCRIPT" && tag !== "STYLE" && tag !== "LINK") return true;
    }
  }
  return !!document.querySelector(".captcha_verify_container, .vc-captcha-verify-container, #secsdk-captcha-drag-wrapper, iframe[src*='/verifycenter/captcha/'], #vc_captcha_wrapper");
};
return await new Promise((resolve, reject) => {
  let done = false;
  const finish = (v) => {
    if (done) return;
    done = true;
    clearInterval(iv);
    clearTimeout(to);
    resolve(v);
  };
  const iv = setInterval(() => {
    if (hasCaptcha()) finish({ http: 200, text: "", verify: true });
  }, 200);
  const to = setTimeout(() => finish({ http: 200, text: "", verify: true }), 15000);
  fetch(u, fetchInit).then(async (r) => {
    const text = await r.text();
    let code = null;
    try { code = JSON.parse(text).status_code; } catch {}
    finish({ http: r.status, code, text, passport: r.headers.get("x-tt-verify-passport-decision") || "" });
  }).catch((e) => {
    if (!done) {
      done = true;
      clearInterval(iv);
      clearTimeout(to);
      reject(e);
    }
  });
});`
	resendJS := reqPrefix + `
const r = await fetch(u, fetchInit);
const t = await r.text();
let code = null;
try { code = JSON.parse(t).status_code; } catch {}
return { http: r.status, code, text: code === 0 ? t : t.slice(0, 300), passport: r.headers.get("x-tt-verify-passport-decision") || "" };`

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := c.web.Eval(ctx, js)
	if err != nil {
		return Comment{}, err
	}
	var resp struct {
		writeReply
		Verify bool
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return Comment{}, err
	}
	if resp.Verify {
		return Comment{}, ErrVerify
	}
	if _, err := resp.outcome(); err != nil {
		if pe, ok := err.(*PassportError); ok {
			pe.c, pe.js = c, resendJS
			return Comment{}, pe
		}
	}
	if resp.HTTP != 200 {
		return Comment{}, fmt.Errorf("评论发送失败（HTTP %d）", resp.HTTP)
	}
	if strings.TrimSpace(resp.Text) == "" {
		return Comment{}, errors.New("抖音返回空响应，请稍后刷新评论区确认")
	}
	cm, err := PublishedComment([]byte(resp.Text))
	if err != nil {
		return Comment{}, err
	}
	c.syncCookies()
	if cm.Text == "" && cm.ID == "" {
		cm.Text = text
	}
	if len(cm.Links) == 0 && len(resolved) > 0 && cm.Text == text {
		cm.Links = commentLinksFromResolved(text, resolved)
	}
	return cm, nil
}

// PublishedComment is the comment Douyin's answer to comment/publish
// holds, or why it did not take it. One Douyin took without saying what it
// made is a Comment of now only.
func PublishedComment(b []byte) (Comment, error) {
	var parsed struct {
		Code    *int     `json:"status_code"`
		Msg     string   `json:"status_msg"`
		Comment *comment `json:"comment"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return Comment{}, fmt.Errorf("评论返回数据解析失败：%w", err)
	}
	if parsed.Code != nil && *parsed.Code == 8 {
		return Comment{}, ErrNeedLogin
	}
	if parsed.Code == nil || *parsed.Code != 0 {
		if parsed.Msg != "" {
			return Comment{}, errors.New(parsed.Msg)
		}
		code := -1
		if parsed.Code != nil {
			code = *parsed.Code
		}
		return Comment{}, fmt.Errorf("抖音未接受评论（code %d）", code)
	}
	if parsed.Comment != nil {
		cm := parsed.Comment.comment()
		if cm.Time.Unix() <= 0 {
			cm.Time = time.Now()
		}
		return cm, nil
	}
	return Comment{Time: time.Now()}, nil
}
