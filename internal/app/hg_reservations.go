package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

// hgReservationsFile is where the reservations are kept, in 红果's folder.
const hgReservationsFile = "hongguo-reservations.json"

// hgReleaseNotice starts the ID of a notification that a reserved series is
// out; the series ID follows it.
const hgReleaseNotice = "hg-release:"

// The reservations are checked hgReleaseFirstCheck after launch, then every
// hgReleaseCheckEvery while the app runs.
const (
	hgReleaseFirstCheck = 10 * time.Second
	hgReleaseCheckEvery = time.Hour
)

// hgLocalReserved tells whether seriesID is reserved on this device.
func (a *app) hgLocalReserved(seriesID string) bool {
	if a.hg == nil || a.hg.res == nil || seriesID == "" {
		return false
	}
	_, ok := a.hg.res.Get(seriesID)
	return ok
}

// hgCloudReserved tells whether seriesID is in the signed-in account's upcoming reservations.
func (a *app) hgCloudReserved(seriesID string) bool {
	if a.hg == nil || !a.hg.auth.signedIn || seriesID == "" {
		return false
	}
	return hgCloudReservedIn(&a.hg.auth, seriesID)
}

// hgReserved tells whether seriesID is reserved on this device or in the signed-in account.
func (a *app) hgReserved(seriesID string) bool {
	return a.hgLocalReserved(seriesID) || a.hgCloudReserved(seriesID)
}

// hgToggleReservation reserves s, a series to come, season of the series
// it is one of, or drops its reservation locally and in the signed-in account.
func (a *app) hgToggleReservation(s hg.Series, season string) {
	h := a.ensureHG()
	if h.res == nil || s.ID == "" {
		return
	}
	h.resRev++
	cloudRes := a.hgCloudReserved(s.ID)
	if e, ok := h.res.Get(s.ID); ok {
		if err := h.res.Unreserve(s.ID); err != nil {
			a.toast = "取消预约失败：" + err.Error()
			return
		}
		if h.auth.api != nil && h.auth.signedIn {
			online := e.Online()
			cloudItem, hasCloud := hgCloudReservationFor(&h.auth, s.ID, online)
			if !hasCloud {
				online = !online
				cloudItem, hasCloud = hgCloudReservationFor(&h.auth, s.ID, online)
			}
			if hasCloud {
				okToast := onOff(e.Online(), "已移除预约", "已取消预约")
				a.hgSyncDeleteReservations([]hgReservation{{
					Series:      s,
					CloudItemID: cloudItem.ItemID,
					InCloud:     true,
					CloudOnline: online,
					Online:      e.Online(),
				}}, online, okToast)
				return
			}
		}
		a.toast = onOff(e.Online(), "已移除预约", "已取消预约")
		return
	}
	expected := s.DisplayStatus()
	if expected == "暂未上线" || expected == "待上线" {
		expected = ""
	}
	err := h.res.Reserve(hg.ReservationEntry{
		SeriesID:          s.ID,
		Title:             s.Title,
		SeasonLabel:       season,
		CoverURL:          s.CoverURL,
		ExpectedPublishAt: s.PublishAt,
		ExpectedText:      expected,
	}, time.Now())
	if err != nil {
		a.toast = "预约失败：" + err.Error()
		return
	}
	if h.auth.api != nil && h.auth.signedIn && !cloudRes && !strings.HasPrefix(s.ID, "reservation:") {
		a.toast = "已开启本机上线提醒，正在同步红果账号…"
		a.hgReserve(s)
		return
	}
	if cloudRes {
		a.toast = "已开启本机上线提醒"
		return
	}
	a.toast = "已预约，上线后会提醒你"
}

// hgReservationWatched reports whether an online reservation has already been
// watched to the end on this device or in the signed-in account.
func hgReservationWatched(h *hgApp, it hgReservation) bool {
	if h == nil || !it.Online || !it.Playable || it.Series.ID == "" {
		return false
	}
	e, ok := hgMergedProgress(h, it.Series.ID)
	if !ok {
		return false
	}
	if e.EpisodeCount <= 0 {
		e.EpisodeCount = it.Series.EpisodeCount
	}
	return hgSeriesDone(e)
}

// hgDeleteReservation removes a reservation from this device and, when present
// in the signed-in Hongguo account, from the cloud reservation list as well.
func (a *app) hgDeleteReservation(it hgReservation) {
	h := a.hg
	if h == nil {
		return
	}
	if it.InLocal && h.res != nil && it.Series.ID != "" {
		if err := h.res.Unreserve(it.Series.ID); err != nil {
			if it.Online {
				a.toast = "移除预约失败：" + err.Error()
			} else {
				a.toast = "取消预约失败：" + err.Error()
			}
			return
		}
		h.resRev++
	}
	okToast := onOff(it.Online, "已移除预约", "已取消预约")
	if it.InCloud && h.auth.api != nil && h.auth.signedIn {
		a.hgSyncDeleteReservations([]hgReservation{it}, it.CloudOnline, okToast)
		return
	}
	if it.InLocal {
		a.toast = okToast
	}
}

// hgClearWatchedReservations batch-removes all finished online reservations
// from both local storage and the signed-in Hongguo account.
func (a *app) hgClearWatchedReservations(items []hgReservation) {
	h := a.hg
	if h == nil || len(items) == 0 {
		return
	}
	var localRemoved int
	var cloudOnline, cloudUpcoming []hgReservation
	for _, it := range items {
		if it.InLocal && h.res != nil && it.Series.ID != "" {
			if err := h.res.Unreserve(it.Series.ID); err == nil {
				localRemoved++
			}
		}
		if it.InCloud && h.auth.api != nil && h.auth.signedIn {
			if it.CloudOnline {
				cloudOnline = append(cloudOnline, it)
			} else {
				cloudUpcoming = append(cloudUpcoming, it)
			}
		}
	}
	if localRemoved > 0 {
		h.resRev++
	}
	okToast := fmt.Sprintf("已清理 %d 部已看完的预约", len(items))
	if len(cloudOnline) > 0 {
		a.hgSyncDeleteReservations(cloudOnline, true, okToast)
	}
	if len(cloudUpcoming) > 0 {
		a.hgSyncDeleteReservations(cloudUpcoming, false, okToast)
	}
	if len(cloudOnline) == 0 && len(cloudUpcoming) == 0 && localRemoved > 0 {
		a.toast = okToast
	}
}

// hgApplyCloudOnlineReservations reconciles locally tracked reservations
// against cloud reservations that have transitioned to online, firing the
// same idempotent toast and desktop notification as batch polling.
func (a *app) hgApplyCloudOnlineReservations(h *hgApp, online []hg.CloudReservation) {
	if h == nil || h.res == nil || len(online) == 0 {
		return
	}
	now := time.Now()
	var out []hg.ReservationEntry
	for _, r := range online {
		if !r.Playable || r.Series.ID == "" {
			continue
		}
		epCount := r.Series.EpisodeCount
		if epCount <= 0 {
			epCount = 1
		}
		e, newly, err := h.res.MarkOnline(r.Series.ID, epCount, now)
		h.resRev++
		if err != nil {
			log.Printf("hongguo: reservations: %v", err)
		}
		if newly {
			out = append(out, e)
		}
	}
	switch {
	case len(out) == 1:
		a.toast = "预约新剧已上线：《" + out[0].Title + "》"
	case len(out) > 1:
		a.toast = fmt.Sprintf("%d 部预约的剧已上线", len(out))
	}
	for _, e := range out {
		a.hgNotifyRelease(h.svc, e)
	}
}

func (a *app) hgOfferReservation(hp *hgPlayer, sn hg.Season) {
	if sn.SeriesID == "" || a.hg.player != hp {
		return
	}
	s := hg.Series{
		ID: sn.SeriesID, Title: hgFirstNonEmpty(sn.Title, hp.series.Title),
		CoverURL:      hgFirstNonEmpty(sn.CoverURL, hp.series.CoverURL),
		ReleaseStatus: sn.ReleaseStatus, StatusText: sn.DisplayStatus(),
	}
	if cached := a.hg.detailCache[s.ID]; cached != nil && cached.series.IsUpcoming() && time.Since(cached.savedAt) < hgDetailCacheTTL {
		s = mergeHGSeries(cached.series, s)
	}
	if !s.PublishAt.IsZero() && (s.StatusText == "待上线" || s.StatusText == "暂未上线") {
		s.StatusText = hgExpectedRelease(hg.ReservationEntry{ExpectedPublishAt: s.PublishAt})
	}
	hp.reservation = &s
}

func (a *app) hgReservationDialog(c *ui.Context, hp *hgPlayer) {
	s := *hp.reservation
	season := hgCurrentSeason(hp.seasons, s.ID)
	w, _ := a.roomSize(c)
	open := true
	ui.DialogBase(c.Key("hg-season-reservation"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(min(400, w-32)).Padding(20).Gap(16).Radius(16).AlignItems(ui.Stretch).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl("待上线"))
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).Children(func() {
				ui.Text(c, rawStr(hgFirstNonEmpty(s.Title, season))).FontSize(17).FontWeight(700).TextColor(pal.strong).MaxLines(2)
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if season != "" && season != s.Title {
						ui.Text(c, tl(season)).FontSize(13).TextColor(pal.muted)
					}
					ui.Text(c, tl(s.DisplayStatus())).FontSize(13).TextColor(pal.accent)
				})
			})
			if iconButton(c.Key("hg-reservation-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				open = false
			}
		})
		ui.Row(c).Justify(ui.End).Children(func() {
			a.hgReservationButton(c, "hg-season-reserve", s, season)
		})
	})
	if !open {
		hp.reservation = nil
	}
}

// hgSeasonLabel is a season's pill: its name and, for one to come, its
// status, or that it is reserved.
func (a *app) hgSeasonLabel(sn hg.Season, idx int) string {
	if sn.IsUpcoming() && a.hgReserved(sn.SeriesID) {
		return hgSeasonBaseLabel(sn, idx) + " · 已预约"
	}
	return hgSeasonPillLabel(sn, idx)
}

// hgCurrentSeason is the label of seriesID among seasons, when there are
// several.
func hgCurrentSeason(seasons []hg.Season, seriesID string) string {
	if len(seasons) < 2 {
		return ""
	}
	for i, sn := range seasons {
		if sn.SeriesID == seriesID {
			return hgSeasonBaseLabel(sn, i)
		}
	}
	return ""
}

// hgSeenRelease records that the user opened seriesID, which clears it from
// the unread count once it is out.
func (a *app) hgSeenRelease(seriesID string) {
	if a.hg == nil || a.hg.res == nil {
		return
	}
	a.hg.resRev++
	if err := a.hg.res.MarkSeenOnline(seriesID); err != nil {
		log.Printf("hongguo: reservations: %v", err)
	}
}

// hgCheckReleases asks whether the series still to come are out: on a
// timer, or at 检查上线 (manual), which also says when there is nothing new.
func (a *app) hgCheckReleases(manual bool) {
	h := a.hg
	if h == nil || h.res == nil || h.svc == nil || h.resChecking {
		return
	}
	ids := h.res.Upcoming()
	if len(ids) == 0 {
		if manual {
			a.toast = "没有待上线的预约"
		}
		return
	}
	h.resChecking = true
	svc := h.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		got, err := svc.GetSeriesBatch(ctx, ids)
		cancel()
		a.post(func() { a.hgApplyReleaseCheck(h, got, err, manual) })
	}()
}

// hgApplyReleaseCheck marks the series a check found out with episodes, and
// tells the user of each the first time: a toast, and a notification.
func (a *app) hgApplyReleaseCheck(h *hgApp, got []hg.Series, err error, manual bool) {
	h.resChecking = false
	if err != nil {
		h.resErr = hg.ClassifyError(err).Message
		if manual {
			a.toast = "检查上线失败：" + h.resErr
		}
		return
	}
	h.resErr, h.resCheckedAt = "", time.Now()
	var out []hg.ReservationEntry
	for _, s := range got {
		e, newly, err := h.res.MarkOnline(s.ID, s.EpisodeCount, h.resCheckedAt)
		h.resRev++
		if err != nil {
			log.Printf("hongguo: reservations: %v", err)
		}
		if newly {
			out = append(out, e)
		}
	}
	switch {
	case len(out) == 1:
		a.toast = "预约新剧已上线：《" + out[0].Title + "》"
	case len(out) > 1:
		a.toast = fmt.Sprintf("%d 部预约的剧已上线", len(out))
	case manual:
		a.toast = "预约的剧还没上线"
	}
	for _, e := range out {
		a.hgNotifyRelease(h.svc, e)
	}
}

// hgReleaseText says that e is out, and with how many episodes.
func hgReleaseText(e hg.ReservationEntry) string {
	return fmt.Sprintf("《%s》%s已上线，共 %d 集", e.Title, e.SeasonLabel, e.EpisodeCount)
}

// hgNotifyRelease shows the system's notification that e is out, its cover
// with it; clicking it opens e (hgOpenReleaseNotice).
func (a *app) hgNotifyRelease(svc hg.Service, e hg.ReservationEntry) {
	if a.win == nil || !mygo.NotificationsSupported() {
		return
	}
	go func() {
		var cover []byte
		if svc != nil && e.CoverURL != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			raw, _ := svc.Image(ctx, e.CoverURL)
			cancel()
			cover = hgNotificationImage(raw)
		}
		n := mygo.NewNotification(mygo.NotificationOptions{
			ID:    hgReleaseNotice + e.SeriesID,
			Title: tl("红果短剧：预约的剧上线了"),
			Body:  tl(hgReleaseText(e)),
			Image: cover,
		})
		if err := n.Show(); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
			log.Printf("hongguo: release notification: %v", err)
		}
	}()
}

// hgNotificationImage normalizes cover bytes into PNG/JPEG for OS desktop
// notifications (converting Hongguo's HEIC covers when needed).
func hgNotificationImage(raw []byte) []byte {
	if len(raw) < 4 {
		return nil
	}
	if bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'}) || bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}) {
		return raw
	}
	rgba, err := decodeNativeImage(raw, 256)
	if err != nil || rgba == nil {
		return nil
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 85}); err != nil {
		return nil
	}
	return buf.Bytes()
}

// hgOpenReleaseNotice opens in 红果 the series a release notification id is
// about, and tells whether id was one.
func (a *app) hgOpenReleaseNotice(id string) bool {
	seriesID, ok := strings.CutPrefix(id, hgReleaseNotice)
	if !ok || seriesID == "" {
		return false
	}
	a.switchMainMode(modeHongguo)
	h := a.ensureHG()
	seed := hg.Series{ID: seriesID}
	if e, ok := h.res.Get(seriesID); ok {
		seed.Title, seed.CoverURL, seed.EpisodeCount = e.Title, e.CoverURL, e.EpisodeCount
	}
	a.hgOpenDetail(seed)
	return true
}

// hgWatchReleases checks the reservations on a timer until stop.
func (a *app) hgWatchReleases() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		t := time.NewTimer(hgReleaseFirstCheck)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.post(a.hgReleaseTick)
				t.Reset(hgReleaseCheckEvery)
			}
		}
	}()
	return cancel
}

// hgReleaseTick is a timed check. Outside 红果 it starts 红果's service for
// it, but only once there are reservations still to come.
func (a *app) hgReleaseTick() {
	if a.hg == nil {
		dir := a.hgDir()
		if dir == "" {
			return
		}
		res, err := hg.NewReservationStore(filepath.Join(dir, hgReservationsFile))
		if err != nil || len(res.Upcoming()) == 0 {
			return
		}
		a.ensureHG()
	}
	a.hgCheckReleases(false)
}

// hgReservationsView is 追剧's 我的预约, this device's and the signed-in
// account's, split under 全部 / 待上线 / 已上线 pills (#344): what is out
// first, to watch, then what is to come, with 检查上线 to ask now.
func (a *app) hgReservationsView(c *ui.Context, h *hgApp, split [3][]hgReservation, groupSplit [3][]hgSeasonGroup[hgReservation]) {
	au := &h.auth
	cloud := au.api != nil && au.signedIn
	upcoming := len(split[1])
	checking := h.resChecking || (cloud && au.resvLoading)
	var watchedOnline []hgReservation
	if h.resFilter != 1 {
		for _, it := range split[2] {
			if hgReservationWatched(h, it) {
				watchedOnline = append(watchedOnline, it)
			}
		}
	}
	ui.Row(c.Key("hg-res-head")).Padding(4, 24+barGutter, 4, 24).Gap(8).AlignItems(ui.Center).Children(func() {
		if len(split[0]) > 0 {
			if f := hgSplitPills(a, c, "hg-res-filter", hgResPills, split[:], h.resFilter); f != h.resFilter {
				h.resFilter = f
				h.resList = ui.ListState{}
				h.resWaterfallList = ui.ListState{}
			}
		}
		status := ""
		switch {
		case checking:
			status = "正在检查…"
		case h.resErr != "":
			status = "检查失败：" + h.resErr
		case cloud && au.resvErr != "":
			status = "账号预约同步失败：" + au.resvErr
		case !h.resCheckedAt.IsZero():
			status = ago(h.resCheckedAt, time.Now()) + "检查过"
		}
		ui.Text(c, tl(status)).FontSize(12.5).TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0).PaddingX(4)
		a.hgTrackLayoutToggle(c, h)
		if len(watchedOnline) > 0 {
			clearBtn := ui.Button(c.Key("hg-res-clear-watched"), tl(fmt.Sprintf("清理已看完 (%d)", len(watchedOnline))))
			if clearBtn.Clicked() {
				a.hgClearWatchedReservations(watchedOnline)
			}
		}
		check := ui.Button(c.Key("hg-res-check"), tl(onOff(checking, "检查中…", "检查上线")))
		if checking || upcoming == 0 {
			check.Disabled(true)
		} else if check.Clicked() {
			if h.res != nil && len(h.res.Upcoming()) > 0 {
				a.hgCheckReleases(true)
			}
			a.hgRefreshCloud()
		}
	})
	groups := groupSplit[h.resFilter]
	if len(groups) == 0 {
		empty := "还没有预约，在待上线剧集的详情页点「预约上线提醒」即可加入"
		if len(split[0]) > 0 {
			empty = onOff(h.resFilter == 1, "没有待上线的预约", "还没有已上线的预约")
		}
		ui.Column(c.Key("hg-res-empty")).Grow(1).Center().Padding(24).Gap(8).Children(func() {
			ui.Icon(c, iconBell).Size(36, 36).TextColor(pal.faint)
			ui.Text(c, tl(empty)).FontSize(13.5).TextColor(pal.muted)
		})
		return
	}
	if a.hgTrackWaterfallValue() {
		a.hgResWaterfallView(c, h, groups)
		return
	}
	h.resList.Key = func(row int) any {
		if row < len(groups) {
			g := groups[row]
			return fmt.Sprintf("%s:%t", g.Key, h.isTrackGroupExpanded(2, g.Key))
		}
		return row
	}
	a.registerBackToTopList(&h.resList)
	ui.List(c.Key(fmt.Sprintf("hg-res-list:%d", h.resFilter)), &h.resList, len(groups), func(row int) {
		g := groups[row]
		if g.MultiSeason() {
			a.hgResGroupListCard(c, h, g)
			return
		}
		it := g.Primary.Item
		s := it.Series
		title := s.Title
		if it.SeasonLabel != "" {
			title = hgFirstNonEmpty(title, "未命名剧集") + " · " + it.SeasonLabel
		}
		meta := func() {
			if it.Online {
				hgTag(c, onOff(s.EpisodeCount > 0, fmt.Sprintf("已上线 · 共%d集", s.EpisodeCount), "已上线"), pal.accent)
				if hgReservationWatched(h, it) {
					hgTag(c, "已看完", tvOKColor)
				}
			} else {
				hgTag(c, "待上线", ui.Hex("#e08b36"))
			}
			if it.Unread {
				ui.Box(c).Size(8, 8).Radius(4).Background(pal.accent).Label(tl("新上线"))
			}
			if !it.Online && it.When != "" {
				ui.Text(c, tl(it.When)).FontSize(12).TextColor(pal.muted).SingleLine()
			}
		}
		actions := func() {
			switch {
			case !it.Playable:
			case it.Online:
				if ui.Button(c.Key("res-watch:"+s.ID), tl("立即观看")).Clicked() {
					a.hgSeenRelease(s.ID)
					a.hgOpenPlayer(s, nil, 0)
				}
			case !it.InLocal:
				if ui.Button(c.Key("res-local:"+s.ID), tl("开启本机提醒")).Clicked() {
					s.PublishAt, s.StatusText, s.ReleaseStatus = it.publish, it.When, hg.ReleaseUpcoming
					a.hgToggleReservation(s, it.SeasonLabel)
				}
			}
			if it.InLocal || (it.InCloud && au.signedIn) {
				dropBtn := ui.Button(c.Key("res-drop:"+s.ID), tl(onOff(it.Online, "移除", "取消预约")))
				if au.resvDeleting[hgReservationCloudID(it)] {
					dropBtn.Disabled(true)
				} else if dropBtn.Clicked() {
					a.hgDeleteReservation(it)
				}
			}
		}
		var open func()
		if it.Playable {
			open = func() { a.hgOpenDetail(s) }
		}
		a.hgListCard(c, h, "res", s, title, open, meta, time.Time{}, actions)
	}).Grow(1).Padding(4, 0, 12, 0)
}

// hgExpectedRelease is when e is to come out, as announced.
func hgExpectedRelease(e hg.ReservationEntry) string {
	switch {
	case e.ExpectedText != "":
		return e.ExpectedText
	case !e.ExpectedPublishAt.IsZero():
		return e.ExpectedPublishAt.Local().Format("1月2日上线")
	}
	return "上线时间待定"
}
