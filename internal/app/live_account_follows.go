package app

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	livepkg "douyin/internal/live"
	"douyin/internal/yt"
)

// liveAccountFollows is what the signed-in platform accounts last said they
// follow (#767). Their rooms on air are listed beside the subscriptions but
// never saved with them, so a sync cannot undo a room the user added or
// removed by hand.
type liveAccountFollows struct {
	synced   bool                     // an answer came back at least once
	results  []livepkg.AccountFollows // one per platform
	channels []livepkg.Channel        // the rooms on air, as list rows
}

const liveAccountIDPrefix = "acct:"

// update keeps the accounts' answers and turns their rooms into list rows,
// each filed under the group its category matches, its status recorded
// under the row's ID in statuses.
func (s *liveAccountFollows) update(res []livepkg.AccountFollows, groups []string, statuses map[string]livepkg.RoomStatus) {
	for k := range statuses {
		if strings.HasPrefix(k, liveAccountIDPrefix) {
			delete(statuses, k)
		}
	}
	s.synced, s.results, s.channels = true, res, nil
	for _, f := range res {
		if f.Sync == livepkg.FollowFailed {
			// The request URL is left out: Douyin's carries its msToken.
			err := f.Err
			if uerr := (*url.Error)(nil); errors.As(err, &uerr) {
				err = uerr.Err
			}
			log.Printf("mylive: %s follow list failed: %v", f.Platform, err)
		}
		for _, st := range f.Rooms {
			roomID := strings.TrimSpace(st.RoomID)
			if roomID == "" {
				continue
			}
			ch := livepkg.Channel{
				FromAccount: true,
				ID:          liveAccountIDPrefix + string(st.Platform) + ":" + roomID,
				Platform:    st.Platform,
				RoomID:      roomID,
				Name:        firstNonEmptyStr(st.Anchor, st.Title, livePlatformLabel(st.Platform)+" "+roomID),
				Group:       firstNonEmptyStr(livepkg.MatchGroup(st.Category, st.Title, st.Anchor, groups), "综合"),
				URL:         livepkg.CanonicalURL(st.Platform, roomID),
			}
			s.channels = append(s.channels, ch)
			statuses[ch.ID] = st
		}
	}
}

// accountChannels are the accounts' rooms on air that no subscription
// already lists, by its room ID or the real one its last check found.
func (l *liveApp) accountChannels() []livepkg.Channel {
	if len(l.account.channels) == 0 {
		return nil
	}
	have := map[string]bool{}
	key := func(p livepkg.Platform, roomID string) string {
		return livepkg.ChannelDedupKey(livepkg.Channel{Platform: p, RoomID: roomID})
	}
	if l.follows != nil {
		for _, ch := range l.follows.List() {
			have[key(ch.Platform, ch.RoomID)] = true
			if st, ok := l.roomStatus(ch); ok && st.RealRoomID != "" {
				have[key(ch.Platform, st.RealRoomID)] = true
			}
		}
	}
	var out []livepkg.Channel
	for _, ch := range l.account.channels {
		st := l.statuses[ch.ID]
		if have[key(ch.Platform, ch.RoomID)] || st.RealRoomID != "" && have[key(ch.Platform, st.RealRoomID)] {
			continue
		}
		have[key(ch.Platform, ch.RoomID)] = true
		out = append(out, ch)
	}
	return out
}

// accountNotes are the lines the sidebar shows about accounts whose
// followed rooms are missing from the list: a failed request, so it does
// not pass for an account following nobody, or a platform whose follow
// list cannot be read.
func (l *liveApp) accountNotes() []liveAccountNote {
	var notes []liveAccountNote
	for _, f := range l.account.results {
		switch f.Sync {
		case livepkg.FollowSynced:
			if f.Platform == livepkg.PlatformYouTube && f.Partial {
				notes = append(notes, liveAccountNote{f.Platform, false, "YouTube 订阅已达到本次读取上限，仅显示部分直播"})
			}
		case livepkg.FollowFailed:
			notes = append(notes, liveAccountNote{f.Platform, true,
				fmt.Sprintf("%s关注读取失败：%s", livePlatformLabel(f.Platform), liveFollowErrText(f.Err))})
		case livepkg.FollowUnsupported:
			notes = append(notes, liveAccountNote{f.Platform, false,
				fmt.Sprintf("%s账号的关注暂不能自动读取，请搜索主播或粘贴直播间链接添加订阅", livePlatformLabel(f.Platform))})
		}
	}
	return notes
}

type liveAccountNote struct {
	platform livepkg.Platform
	failed   bool
	text     string
}

// liveFollowErrText says why a follow list did not load in words a user can
// act on. A request that never reached the site is most often a system
// proxy that is on but not working.
func liveFollowErrText(err error) string {
	var uerr *url.Error
	var nerr net.Error
	switch {
	case err == nil:
		return "未知错误"
	case errors.Is(err, dy.ErrVerify), errors.Is(err, dy.ErrVerifyPassport):
		return "抖音要求先完成安全验证，请在抖音里刷一下再试"
	case errors.Is(err, dy.ErrNeedLogin), errors.Is(err, yt.ErrNeedLogin), strings.Contains(err.Error(), "未登陆"), strings.Contains(err.Error(), "未登录"), strings.Contains(err.Error(), "过期"):
		return "登录已失效，请点「账号」重新登录"
	case errors.As(err, &uerr), errors.As(err, &nerr):
		return "网络请求失败，如开着系统代理，请检查代理是否可用后点刷新"
	}
	return err.Error()
}

// liveResyncAccounts asks the accounts again after one signs in or out,
// dropping a check already under way that asked the old ones.
func (a *app) liveResyncAccounts() {
	if l := a.ml; l != nil {
		if l.checkCancel != nil {
			l.checkCancel()
			l.checkCancel = nil
		}
		l.checkGen++
		l.checking = false
		a.liveRefreshStatuses()
	}
}

// Keep the selected account's sync state visible instead of describing a
// failed request as a filter with no matching subscriptions.
func (a *app) liveYouTubeEmptyFollowsText(l *liveApp, keyword string) (title, sub string, ok bool) {
	if l.platformFilter != livepkg.PlatformYouTube || keyword != "" || l.groupFilter != "" && l.groupFilter != "全部" {
		return "", "", false
	}
	if !a.livePlatformLoggedIn(l, livepkg.PlatformYouTube) {
		return "登录 YouTube 后自动读取订阅", "点击「账号」登录 YouTube；也可以搜索主播或粘贴频道链接添加本地订阅", true
	}
	if l.checking {
		return "正在读取 YouTube 订阅…", "正在检查账号订阅中正在直播的频道", true
	}
	for _, f := range l.account.results {
		if f.Platform != livepkg.PlatformYouTube {
			continue
		}
		switch f.Sync {
		case livepkg.FollowSynced:
			return "YouTube 订阅列表暂无直播", "已读取账号订阅；点击刷新可重新检查，也可以粘贴直播链接", true
		case livepkg.FollowFailed:
			return "没能读取 YouTube 订阅", liveFollowErrText(f.Err), true
		case livepkg.FollowSignedOut:
			return "登录 YouTube 后自动读取订阅", "点击「账号」登录 YouTube；也可以搜索主播或粘贴频道链接添加本地订阅", true
		}
	}
	return "尚未读取 YouTube 订阅", "点击刷新读取账号订阅中正在直播的频道", true
}

func (a *app) liveAccountNotices(c *ui.Context, l *liveApp) {
	notes := l.accountNotes()
	if len(notes) == 0 {
		return
	}
	ui.Column(c.Key("live-acct-notes")).Margin(6, 8, 0, 8).Gap(4).Children(func() {
		for _, n := range notes {
			ui.Row(c.Key("live-acct-note:"+string(n.platform))).Padding(6, 8).Gap(7).Radius(8).
				AlignItems(ui.Center).Background(onOff(n.failed, ui.Hex("#ef4444").Alpha(0.10), pal.bg.Alpha(0.55))).
				Border(1, onOff(n.failed, ui.Hex("#ef4444").Alpha(0.35), pal.cardBorder)).Children(func() {
				livePlatformBadge(c, n.platform, 16)
				ui.Text(c, tl(n.text)).FontSize(11).TextColor(onOff(n.failed, ui.Hex("#ef4444"), pal.muted)).
					MaxLines(3).Grow(1).Shrink(1).MinWidth(0)
			})
		}
	})
}

// liveEmptyFollowsText is the empty list's title and hint when no filter
// hides anything: what the signed-in accounts said, or how to add rooms.
func (a *app) liveEmptyFollowsText(l *liveApp) (title, sub string) {
	synced := slices.ContainsFunc(l.account.results, func(f livepkg.AccountFollows) bool { return f.Sync == livepkg.FollowSynced })
	switch {
	case a.liveLoggedInCount(l) == 0:
		return "还没有关注主播", "登录平台账号后，账号里关注的开播主播会自动显示在这里；也可以在上方输入主播/游戏名搜索全网直播，或粘贴直播间链接"
	case !l.account.synced:
		return "正在读取账号关注的主播…", "已登录的平台账号里关注的开播主播会自动显示在这里"
	case synced:
		return "账号关注的主播都还没开播", "已读取登录账号的关注，有人开播会显示在这里；也可以在上方搜索主播或粘贴直播间链接添加订阅"
	default:
		return "没能读取账号关注的主播", "原因见上方提示；也可以在上方搜索主播或粘贴直播间链接添加订阅"
	}
}
