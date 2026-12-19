package app

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"douyin/internal/plugin"
)

// A video plugin with no bullet-comment API of its own but a comment list,
// 小红书 among them, flies its video's hot comments over the picture as
// bullet comments, as 抖音's player shows them. A plugin with CapDanmaku keeps
// its own (pluginLoadDanmaku).
const (
	commentDMLead     = 1500 * time.Millisecond // the first sets off this far in
	commentDMTail     = 3 * time.Second         // none sets off this near the end
	commentDMGap      = 1500 * time.Millisecond // at least this far apart
	commentDMMax      = 100                     // at most this many over a video
	commentDMMaxRunes = 40                      // a longer comment stays in the list alone
)

var commentDMSpaceRe = regexp.MustCompile(`\s+`)

// pluginCommentDanmaku reports whether pl's bullet comments are p's
// comments: a video, not a live stream or a sound, of a plugin with
// comments and no bullet comments of its own.
func pluginCommentDanmaku(p *pluginApp, pl *pluginPlayer) bool {
	if p == nil || pl == nil || p.hasCap(plugin.CapDanmaku) || pl.isLive() || pl.isAudioStage() {
		return false
	}
	_, ok := p.commentsCapable()
	return ok
}

// pluginHasDanmaku reports whether pl's player has bullet comments to show,
// and so the 弹 switch.
func pluginHasDanmaku(p *pluginApp, pl *pluginPlayer) bool {
	return p != nil && p.hasCap(plugin.CapDanmaku) || pluginCommentDanmaku(p, pl)
}

// pluginFeedCommentDanmaku turns the comments of the video playing into its
// bullet comments, once its length is known. It shares pl.comments with the
// comment pane, so the comments are asked for once, and only once the video
// has opened. Resetting pl.dmLoaded, as a new episode does, makes it again.
func (a *app) pluginFeedCommentDanmaku(p *pluginApp, pl *pluginPlayer, dur time.Duration) {
	if pl.dmLoaded || pl.pl.vp == nil || !pluginCommentDanmaku(p, pl) {
		return
	}
	if pl.comments == nil {
		pl.comments = newPluginComments(pl.card.ID)
	}
	cm := pl.comments
	if !cm.loaded && !cm.loading && cm.err == "" {
		a.pluginLoadComments(p, cm, true)
	}
	pl.dmLoading = cm.loading
	if !cm.loaded || dur <= 0 {
		return
	}
	pl.danmaku = commentBullets(cm.items, dur)
	pl.dm = dmField{}
	pl.dmLoaded, pl.dmLoading, pl.dmErr = true, false, ""
}

// pluginToggleDanmakuKey is the 弹幕 key over a plugin's player.
func (a *app) pluginToggleDanmakuKey() {
	p := a.activePlugin()
	if p == nil || !pluginHasDanmaku(p, p.player) {
		return
	}
	a.toggleDanmaku(p.mode())
	a.pluginEnsureDanmakuFor(p, p.player)
	a.toast = onOff(a.dmHidden(p.mode()), "已关闭弹幕", "已开启弹幕")
}

// pluginDanmakuKeyActive reports whether the 弹幕 key goes to a plugin's player.
func (a *app) pluginDanmakuKeyActive() bool {
	p := a.activePlugin()
	return a.pluginPlaying() && p != nil && pluginHasDanmaku(p, p.player)
}

// commentBullets are the bullet comments of a video dur long made of its
// comments and the replies shown under them: the pinned and the most liked
// first, a repeat or one too long left out, spread evenly from commentDMLead
// in to commentDMTail before the end, commentDMGap apart at least. The blocked words leave them as they fly.
func commentBullets(items []plugin.CommentItem, dur time.Duration) []dmBullet {
	type cand struct {
		text   string
		likes  int64
		pinned bool
	}
	var cands []cand
	seen := map[string]bool{}
	add := func(it plugin.CommentItem) {
		text := commentDanmakuText(it.Text)
		if text == "" || seen[dmFoldKey(text)] {
			return
		}
		seen[dmFoldKey(text)] = true
		cands = append(cands, cand{text, it.LikeCount, it.Pinned})
	}
	for _, it := range items {
		add(it)
		for _, r := range it.Replies {
			add(r.CommentItem)
		}
	}
	slices.SortStableFunc(cands, func(x, y cand) int {
		if x.pinned != y.pinned {
			return onOff(x.pinned, -1, 1)
		}
		return cmp.Compare(y.likes, x.likes)
	})
	lead := min(commentDMLead, dur/2)
	span := max(0, dur-lead-commentDMTail)
	n := min(len(cands), commentDMMax, 1+int(span/commentDMGap))
	if dur <= 0 || n <= 0 {
		return nil
	}
	out := make([]dmBullet, n)
	for i, c := range cands[:n] {
		out[i] = dmBullet{
			At:   lead + span*time.Duration(i)/time.Duration(max(1, n-1)),
			Text: c.text,
			Seq:  uint64(i + 1),
		}
	}
	return out
}

// commentDanmakuText is a comment as a bullet comment: one line, its topics
// as #话题 and its emoji names, "[微笑R]", left out; "" for one with nothing
// left to read or too long to fly.
func commentDanmakuText(s string) string {
	s = pluginNoteTopicRe.ReplaceAllString(s, "#$1")
	s = pluginNoteEmojiRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(commentDMSpaceRe.ReplaceAllString(s, " "))
	if len([]rune(s)) > commentDMMaxRunes || !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return ""
	}
	return s
}
