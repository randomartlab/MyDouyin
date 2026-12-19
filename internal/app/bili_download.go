package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

const platformBili = "哔哩哔哩"

type biliDownloadSourceKind uint8

const (
	biliDLSourcePages biliDownloadSourceKind = iota
	biliDLSourceSeason
	biliDLSourcePGC
)

type biliDownloadItem struct {
	jobID     string
	series    string
	author    string
	jobTitle  string
	rowLabel  string
	duration  time.Duration
	folder    string
	fileName  string
	coverURL  string
	bvid      string
	isCurrent bool
}

func (it biliDownloadItem) dstPath(baseDir string) string {
	if it.folder == "" {
		return filepath.Join(baseDir, it.fileName)
	}
	return filepath.Join(baseDir, it.folder, it.fileName)
}

func (it biliDownloadItem) coverDstPath(baseDir string) string {
	if it.folder != "" {
		return filepath.Join(baseDir, it.folder, "poster.jpg")
	}
	return videoSidecarBase(it.dstPath(baseDir)) + ".jpg"
}

// biliFileName sanitizes s as a cross-platform (Windows + macOS) file or folder
// name without forbidden characters, trailing dots/spaces, or Windows device names.
func biliFileName(s, fallback string) string {
	clean := func(raw string) string {
		name := strings.Map(func(r rune) rune {
			if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' || r == 0x7f {
				return '_'
			}
			return r
		}, strings.TrimSpace(raw))
		if r := []rune(name); len(r) > 80 {
			name = string(r[:80])
		}
		name = strings.TrimRight(name, ". ")
		device, _, _ := strings.Cut(strings.ToUpper(name), ".")
		switch device {
		case "CON", "PRN", "AUX", "NUL",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			name = "_" + name
		}
		return name
	}
	if name := clean(s); name != "" {
		return name
	}
	if name := clean(fallback); name != "" {
		return name
	}
	return "bilibili-video"
}

func biliEncodeUGCJobID(bvid string, cid int64) string {
	return fmt.Sprintf("ugc:%s:%d", strings.TrimSpace(bvid), cid)
}

func biliEncodePGCJobID(epID, cid int64) string {
	return fmt.Sprintf("pgc:%d:%d", epID, cid)
}

func biliParseJobID(raw string) (kind, bvid string, epID, cid int64, ok bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) < 2 {
		return "", "", 0, 0, false
	}
	switch parts[0] {
	case "ugc":
		bvid = strings.TrimSpace(parts[1])
		if bvid == "" {
			return "", "", 0, 0, false
		}
		if len(parts) >= 3 {
			cid, _ = strconv.ParseInt(parts[2], 10, 64)
		}
		return "ugc", bvid, 0, cid, true
	case "pgc":
		epID, _ = strconv.ParseInt(parts[1], 10, 64)
		if epID <= 0 {
			return "", "", 0, 0, false
		}
		if len(parts) >= 3 {
			cid, _ = strconv.ParseInt(parts[2], 10, 64)
		}
		return "pgc", "", epID, cid, true
	default:
		return "", "", 0, 0, false
	}
}

type biliDLQualityOption struct {
	qn    int // 0 = follow active playback quality
	label string
}

var biliDLQualityOptions = []biliDLQualityOption{
	{0, "跟随播放"},
	{120, "4K"},
	{112, "1080P高码"},
	{80, "1080P"},
	{64, "720P"},
	{32, "480P"},
	{16, "360P"},
}

var (
	biliDLPickerQNMu sync.Mutex
	biliDLPickerQN   = map[*biliApp]int{}
)

func biliGetPickerQN(b *biliApp) int {
	if b == nil {
		return 0
	}
	biliDLPickerQNMu.Lock()
	defer biliDLPickerQNMu.Unlock()
	return biliDLPickerQN[b]
}

func biliSetPickerQN(b *biliApp, qn int) {
	if b == nil {
		return
	}
	biliDLPickerQNMu.Lock()
	defer biliDLPickerQNMu.Unlock()
	biliDLPickerQN[b] = qn
}

func biliDownloadWantQN(b *biliApp, bp *biliPlayer) string {
	if qn := biliGetPickerQN(b); qn > 0 {
		return strconv.Itoa(qn)
	}
	qn := 0
	if bp != nil && bp.wantQN > 0 {
		qn = bp.wantQN
	} else if pref := biliPreferredQN(b); pref > 0 {
		qn = pref
	}
	if qn <= 0 {
		return ""
	}
	return strconv.Itoa(qn)
}

func biliDefaultDownloadSource(bp *biliPlayer) biliDownloadSourceKind {
	if bp == nil {
		return biliDLSourcePages
	}
	if bp.pgc != nil || bp.pgcSeasonID > 0 || bp.pgcWantEPID > 0 {
		return biliDLSourcePGC
	}
	if len(bp.detail.Pages) > 1 {
		return biliDLSourcePages
	}
	if bp.detail.Season != nil && len(bp.detail.Season.Episodes) > 1 {
		return biliDLSourceSeason
	}
	return biliDLSourcePages
}

func biliSingleDownloadItem(bp *biliPlayer) (biliDownloadItem, bool) {
	if bp == nil {
		return biliDownloadItem{}, false
	}
	if ep, ok := bp.currentPGCEpisode(); ok && ep.EPID > 0 {
		seasonTitle := biliFirstNonEmpty(bp.pgc.Title, bp.video.Title, fmt.Sprintf("ss%d", bp.pgc.SeasonID))
		folder := biliFileName(seasonTitle, fmt.Sprintf("ss%d", bp.pgc.SeasonID))
		total := max(1, len(bp.pgc.Episodes))
		width := max(2, len(strconv.Itoa(total)))
		sub := strings.TrimSpace(ep.LongTitle)
		if sub == "" {
			sub = strings.TrimSpace(ep.Title)
		}
		file := fmt.Sprintf("第%0*d集.mp4", width, bp.pgcEpIdx+1)
		if sub != "" {
			file = fmt.Sprintf("第%0*d集-%s.mp4", width, bp.pgcEpIdx+1, biliFileName(sub, ""))
		}
		return biliDownloadItem{
			jobID:     biliEncodePGCJobID(ep.EPID, ep.CID),
			series:    fmt.Sprintf("bili-pgc:%d", bp.pgc.SeasonID),
			author:    seasonTitle,
			jobTitle:  strings.TrimSpace(seasonTitle + " " + pgcEpisodeLabel(ep)),
			rowLabel:  pgcEpisodeLabel(ep),
			duration:  ep.Duration,
			folder:    folder,
			fileName:  file,
			coverURL:  biliFirstNonEmpty(bp.pgc.Cover, ep.Cover, bp.video.Cover),
			bvid:      strings.TrimSpace(ep.BVID),
			isCurrent: true,
		}, true
	}

	bvid := strings.TrimSpace(bp.video.BVID)
	if bvid == "" {
		return biliDownloadItem{}, false
	}
	mainTitle := biliFirstNonEmpty(bp.detail.Title, bp.video.Title, bvid)
	author := biliFirstNonEmpty(bp.detail.Owner.Name, bp.video.Owner.Name)
	cid := bp.currentCID()

	if len(bp.detail.Pages) > 1 {
		idx := max(0, min(bp.partIdx, len(bp.detail.Pages)-1))
		pg := bp.detail.Pages[idx]
		width := max(2, len(strconv.Itoa(len(bp.detail.Pages))))
		partTitle := biliFirstNonEmpty(pg.Part, fmt.Sprintf("P%d", pg.Index))
		file := fmt.Sprintf("P%0*d-%s.mp4", width, pg.Index, biliFileName(partTitle, fmt.Sprintf("P%d", pg.Index)))
		return biliDownloadItem{
			jobID:     biliEncodeUGCJobID(bvid, pg.CID),
			series:    "bili-pages:" + bvid,
			author:    biliFirstNonEmpty(author, mainTitle),
			jobTitle:  fmt.Sprintf("%s P%d %s", mainTitle, pg.Index, partTitle),
			rowLabel:  fmt.Sprintf("P%0*d %s", width, pg.Index, partTitle),
			duration:  pg.Duration,
			folder:    biliFileName(mainTitle, bvid),
			fileName:  file,
			coverURL:  biliFirstNonEmpty(bp.detail.Cover, bp.video.Cover),
			bvid:      bvid,
			isCurrent: true,
		}, true
	}

	return biliDownloadItem{
		jobID:     biliEncodeUGCJobID(bvid, cid),
		series:    "bili-single:" + bvid,
		author:    author,
		jobTitle:  mainTitle,
		rowLabel:  mainTitle,
		duration:  bp.duration(),
		folder:    "",
		fileName:  biliFileName(mainTitle, bvid) + ".mp4",
		coverURL:  biliFirstNonEmpty(bp.detail.Cover, bp.video.Cover),
		bvid:      bvid,
		isCurrent: true,
	}, true
}

func biliCollectionDownloadItems(bp *biliPlayer, src biliDownloadSourceKind) (seriesKey, displayTitle string, items []biliDownloadItem) {
	if bp == nil {
		return "", "", nil
	}
	mainTitle := biliFirstNonEmpty(bp.detail.Title, bp.video.Title, bp.video.BVID)

	switch src {
	case biliDLSourcePGC:
		if bp.pgc == nil || len(bp.pgc.Episodes) == 0 {
			return "", "", nil
		}
		seasonTitle := biliFirstNonEmpty(bp.pgc.Title, mainTitle, fmt.Sprintf("ss%d", bp.pgc.SeasonID))
		folder := biliFileName(seasonTitle, fmt.Sprintf("ss%d", bp.pgc.SeasonID))
		seriesKey = fmt.Sprintf("bili-pgc:%d", bp.pgc.SeasonID)
		eps := bp.pgc.Episodes
		width := max(2, len(strconv.Itoa(len(eps))))
		items = make([]biliDownloadItem, 0, len(eps))
		for i, ep := range eps {
			if ep.EPID <= 0 {
				continue
			}
			sub := strings.TrimSpace(ep.LongTitle)
			if sub == "" {
				sub = strings.TrimSpace(ep.Title)
			}
			file := fmt.Sprintf("第%0*d集.mp4", width, i+1)
			if sub != "" {
				file = fmt.Sprintf("第%0*d集-%s.mp4", width, i+1, biliFileName(sub, ""))
			}
			lbl := pgcEpisodeLabel(ep)
			items = append(items, biliDownloadItem{
				jobID:     biliEncodePGCJobID(ep.EPID, ep.CID),
				series:    seriesKey,
				author:    seasonTitle,
				jobTitle:  strings.TrimSpace(seasonTitle + " " + lbl),
				rowLabel:  fmt.Sprintf("第%0*d集  %s", width, i+1, lbl),
				duration:  ep.Duration,
				folder:    folder,
				fileName:  file,
				coverURL:  biliFirstNonEmpty(bp.pgc.Cover, ep.Cover, bp.video.Cover),
				bvid:      strings.TrimSpace(ep.BVID),
				isCurrent: i == bp.pgcEpIdx,
			})
		}
		return seriesKey, seasonTitle, items

	case biliDLSourceSeason:
		sn := bp.detail.Season
		if sn == nil || len(sn.Episodes) == 0 {
			return "", "", nil
		}
		snTitle := biliFirstNonEmpty(sn.Title, mainTitle)
		folder := biliFileName(snTitle, bp.video.BVID)
		seriesKey = fmt.Sprintf("bili-season:%d:%s", sn.ID, bp.video.BVID)
		eps := sn.Episodes
		width := max(2, len(strconv.Itoa(len(eps))))
		activeIdx := bp.seasonEpIndex()
		items = make([]biliDownloadItem, 0, len(eps))
		for i, ep := range eps {
			if strings.TrimSpace(ep.BVID) == "" {
				continue
			}
			epTitle := biliFirstNonEmpty(ep.Title, ep.BVID)
			file := fmt.Sprintf("P%0*d-%s.mp4", width, i+1, biliFileName(epTitle, ep.BVID))
			items = append(items, biliDownloadItem{
				jobID:     biliEncodeUGCJobID(ep.BVID, ep.CID),
				series:    seriesKey,
				author:    snTitle,
				jobTitle:  fmt.Sprintf("%s · %s", snTitle, epTitle),
				rowLabel:  fmt.Sprintf("P%0*d  %s", width, i+1, epTitle),
				duration:  ep.Duration,
				folder:    folder,
				fileName:  file,
				coverURL:  biliFirstNonEmpty(ep.Cover, bp.detail.Cover, bp.video.Cover),
				bvid:      strings.TrimSpace(ep.BVID),
				isCurrent: i == activeIdx,
			})
		}
		return seriesKey, snTitle, items

	default:
		pages := bp.detail.Pages
		bvid := strings.TrimSpace(bp.video.BVID)
		if bvid == "" || len(pages) == 0 {
			return "", "", nil
		}
		folder := biliFileName(mainTitle, bvid)
		seriesKey = "bili-pages:" + bvid
		width := max(2, len(strconv.Itoa(len(pages))))
		items = make([]biliDownloadItem, 0, len(pages))
		for i, pg := range pages {
			idx := pg.Index
			if idx <= 0 {
				idx = i + 1
			}
			partTitle := biliFirstNonEmpty(pg.Part, fmt.Sprintf("P%d", idx))
			file := fmt.Sprintf("P%0*d-%s.mp4", width, idx, biliFileName(partTitle, fmt.Sprintf("P%d", idx)))
			items = append(items, biliDownloadItem{
				jobID:     biliEncodeUGCJobID(bvid, pg.CID),
				series:    seriesKey,
				author:    mainTitle,
				jobTitle:  fmt.Sprintf("%s P%d %s", mainTitle, idx, partTitle),
				rowLabel:  fmt.Sprintf("P%0*d  %s", width, idx, partTitle),
				duration:  pg.Duration,
				folder:    folder,
				fileName:  file,
				coverURL:  biliFirstNonEmpty(bp.detail.Cover, bp.video.Cover),
				bvid:      bvid,
				isCurrent: i == bp.partIdx,
			})
		}
		return seriesKey, mainTitle, items
	}
}

func (d *dyDownloads) addBili(it biliDownloadItem, baseDir, dst, quality string) *dyDownloadJob {
	d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return j.Platform == platformBili && j.ID == it.jobID })
	j := &dyDownloadJob{
		Platform: platformBili,
		ID:       it.jobID,
		Series:   it.series,
		Author:   it.author,
		Title:    it.jobTitle,
		Dst:      dst,
		CoverURL: it.coverURL,
		CoverDst: it.coverDstPath(baseDir),
		BVID:     it.bvid,
		quality:  quality,
	}
	d.jobs = append(d.jobs, j)
	return j
}

func (d *dyDownloads) biliBatch(series string) (done, n int, running bool) {
	if series == "" {
		return 0, 0, false
	}
	for _, j := range d.jobs {
		if j.Platform != platformBili || j.Series != series || !j.batch {
			continue
		}
		n++
		if j.cancel != nil || j.queued {
			running = true
		} else {
			done++
		}
	}
	return done, n, running
}

func (a *app) biliCancelBatch(series string) {
	for _, j := range a.dl.jobs {
		if j.Platform != platformBili || j.Series != series || !j.batch {
			continue
		}
		j.queued = false
		if j.cancel != nil {
			j.cancel()
		}
	}
	a.persistDownloads()
}

func biliShownRelPath(baseDir, dst string) string {
	if baseDir != "" {
		if rel, err := filepath.Rel(baseDir, dst); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Base(dst)
}

func (a *app) biliTriggerDownload(bp *biliPlayer) {
	if bp == nil {
		return
	}
	if bp.hasCollection() {
		a.biliOpenDownloadPicker(bp, biliDefaultDownloadSource(bp))
		return
	}
	a.biliDownloadCurrentPart(bp)
}

func (a *app) biliDownloadCurrentPart(bp *biliPlayer) {
	b := a.ensureBili()
	if b == nil || bp == nil {
		return
	}
	it, ok := biliSingleDownloadItem(bp)
	if !ok {
		a.indicate("视频还没加载好", "")
		return
	}
	if j := a.dl.find(platformBili, it.jobID); j != nil && (j.cancel != nil || j.queued) {
		a.toast = "已在下载列表中"
		return
	}
	dir, err := downloadsDir()
	if err != nil {
		a.toast = fmt.Sprintf("下载失败：%s", err.Error())
		return
	}
	dst := it.dstPath(dir)
	if onDiskFile(dst) {
		a.toast = fmt.Sprintf("已下载过：%s", "下载/"+biliShownRelPath(dir, dst))
		return
	}
	j := a.dl.addBili(it, dir, dst, biliDownloadWantQN(b, bp))
	j.toasts = true
	a.runDownload(j)
}

func (a *app) biliQueueDownloadItems(bp *biliPlayer, displayTitle string, items []biliDownloadItem) {
	b := a.ensureBili()
	if b == nil || bp == nil || len(items) == 0 {
		return
	}
	dir, err := downloadsDir()
	if err != nil {
		a.toast = fmt.Sprintf("下载失败：%s", err.Error())
		return
	}
	quality := biliDownloadWantQN(b, bp)
	added, skipped := 0, 0
	for _, it := range items {
		dst := it.dstPath(dir)
		if j := a.dl.find(platformBili, it.jobID); (j != nil && (j.cancel != nil || j.queued)) || onDiskFile(dst) {
			skipped++
			continue
		}
		j := a.dl.addBili(it, dir, dst, quality)
		j.batch, j.queued = true, true
		added++
	}
	a.persistDownloads()
	if added == 0 {
		a.toast = fmt.Sprintf("「%s」的 %d 个分 P 都已下载过", displayTitle, skipped)
		return
	}
	a.toast = fmt.Sprintf("「%s」已加入 %d 个下载任务，跳过 %d 个已下载", displayTitle, added, skipped)
	a.pumpBatch()
}

func (a *app) biliDownloadAllForSource(bp *biliPlayer, src biliDownloadSourceKind) {
	_, title, items := biliCollectionDownloadItems(bp, src)
	if len(items) == 0 {
		a.indicate("视频还没加载好", "")
		return
	}
	a.biliQueueDownloadItems(bp, title, items)
}

func biliDownloadPickerRefs(b *biliApp, bp *biliPlayer) (*bool, *biliDownloadSourceKind, *map[string]bool) {
	if bp != nil && bp.owner != nil {
		return &bp.owner.dlPickerOpen, &bp.owner.dlPickerSource, &bp.owner.dlPickerSelected
	}
	return &b.dlPickerOpen, &b.dlPickerSource, &b.dlPickerSelected
}

func (a *app) biliOpenDownloadPicker(bp *biliPlayer, src biliDownloadSourceKind) {
	b := a.ensureBili()
	if b == nil || bp == nil {
		return
	}
	_, _, items := biliCollectionDownloadItems(bp, src)
	if len(items) == 0 {
		src = biliDefaultDownloadSource(bp)
		_, _, items = biliCollectionDownloadItems(bp, src)
	}
	if len(items) == 0 {
		if it, ok := biliSingleDownloadItem(bp); ok {
			items = []biliDownloadItem{it}
		} else {
			a.biliIndicate(bp.owner, "视频还没加载好", "")
			return
		}
	}
	openPtr, srcPtr, selPtr := biliDownloadPickerRefs(b, bp)
	*srcPtr = src
	sel := make(map[string]bool, len(items))
	for _, it := range items {
		if it.isCurrent {
			sel[it.jobID] = true
		}
	}
	if len(sel) == 0 && len(items) > 0 {
		sel[items[0].jobID] = true
	}
	*selPtr = sel
	*openPtr = true
}

func (a *app) biliControlDownloadButton(c *ui.Context, bp *biliPlayer) {
	saving := false
	if it, ok := biliSingleDownloadItem(bp); ok {
		if j := a.dl.find(platformBili, it.jobID); j != nil && (j.cancel != nil || j.queued) {
			saving = true
		}
	}
	if !saving && bp != nil && bp.hasCollection() {
		series, _, _ := biliCollectionDownloadItems(bp, biliDefaultDownloadSource(bp))
		_, _, saving = a.dl.biliBatch(series)
	}
	label := "下载"
	if bp != nil && bp.hasCollection() {
		label = "分 P 下载"
	} else if saving {
		label = "当前视频下载中"
	}
	btn := iconButton(c.Key("bili-download"), iconDownload, 16, onOff(saving, vid.accent, white), label)
	btn.ContextMenu(func(m *ui.Menu) {
		if m.Item(tl("选择画质与选项下载…")).Chosen() {
			a.biliOpenDownloadPicker(bp, biliDefaultDownloadSource(bp))
		}
		if m.Item(tl("打开下载列表")).Chosen() {
			a.dl.open = true
			if bp != nil && bp.owner != nil {
				a.biliFocusMainForBrowse()
			}
		}
	})
	if btn.Clicked() {
		if a.biliTheater(bp.owner) || (bp != nil && bp.hasCollection()) {
			a.biliOpenDownloadPicker(bp, biliDefaultDownloadSource(bp))
		} else {
			a.biliTriggerDownload(bp)
		}
	}
}

func (a *app) biliWatchDownloadButton(c *ui.Context, bp *biliPlayer, compact bool) {
	if bp == nil {
		return
	}
	label := "下载"
	if bp.hasCollection() {
		label = "分 P 下载"
	}
	var btn ui.Element
	if compact {
		b := ui.ButtonBase(c.Key("bili-act-download")).Height(28).PaddingX(8).Gap(4).Radius(14).
			AlignItems(ui.Center).FocusRing(false).Label(tl(label)).Tooltip(tl(label))
		b.Background(onOff(b.Hovered(), pal.hover, pal.pillBg))
		b.Children(func() {
			ui.Icon(c, iconDownload).Size(14, 14).TextColor(onOff(b.Hovered(), pal.accent, pal.muted))
		})
		btn = b
	} else {
		btn = watchQuiet(c, "bili-act-download", iconDownload, label).Tooltip(tl(label))
	}
	if btn.Clicked() {
		a.biliOpenDownloadPicker(bp, biliDefaultDownloadSource(bp))
	}
	if len(a.dl.jobs) > 0 {
		listBtn := watchQuiet(c, "bili-act-download-list", iconDownload, "下载列表").Tooltip(tl("打开下载列表"))
		if listBtn.Clicked() {
			a.dl.open = true
			if bp != nil && bp.owner != nil {
				a.biliFocusMainForBrowse()
			}
		}
	}
}

func (a *app) biliDrawerDownloadPills(c *ui.Context, bp *biliPlayer, src biliDownloadSourceKind) {
	series, _, items := biliCollectionDownloadItems(bp, src)
	if len(items) == 0 {
		return
	}
	keySuffix := fmt.Sprint(src)
	pickBtn := ui.ButtonBase(c.Key("bili-drawer-dl-pick:" + keySuffix)).Height(22).PaddingX(8).Gap(4).Radius(11).
		AlignItems(ui.Center).FocusRing(false).Label(tl("分 P 下载"))
	pickBtn.Background(onOff(pickBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
		ui.Text(c, tl("分 P 下载")).FontSize(11).FontWeight(500).TextColor(onOff(pickBtn.Hovered(), pal.accent, pal.muted)).SingleLine()
	})
	if pickBtn.Clicked() {
		a.biliOpenDownloadPicker(bp, src)
	}

	done, total, running := a.dl.biliBatch(series)
	allLabel := "下载全部"
	if running {
		allLabel = fmt.Sprintf("下载中 %d/%d · 取消", done, total)
	}
	allBtn := ui.ButtonBase(c.Key("bili-drawer-dl-all:" + keySuffix)).Height(22).PaddingX(8).Gap(4).Radius(11).
		AlignItems(ui.Center).FocusRing(false).Label(tl(allLabel))
	if running {
		allBtn.Background(pal.accent.Alpha(0.14)).Border(1, pal.accent.Alpha(0.45))
	} else {
		allBtn.Background(onOff(allBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
	}
	allBtn.Children(func() {
		ui.Icon(c, iconDownload).Size(11, 11).TextColor(onOff(running, pal.accent, pal.muted))
		ui.Text(c, tl(allLabel)).FontSize(11).FontWeight(600).TextColor(onOff(running, pal.accent, pal.text)).SingleLine()
	})
	if allBtn.Clicked() {
		if running {
			a.biliCancelBatch(series)
			a.biliNotify(bp, "已取消下载全部")
		} else {
			a.biliDownloadAllForSource(bp, src)
		}
	}
}

func (a *app) biliDownloadPickerDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil {
		return
	}
	a.biliDownloadPickerDialogFor(c, b, b.player)
}

func (a *app) biliDownloadPickerDialogFor(c *ui.Context, b *biliApp, bp *biliPlayer) {
	if b == nil || bp == nil {
		return
	}
	openPtr, srcPtr, selPtr := biliDownloadPickerRefs(b, bp)
	if !*openPtr {
		return
	}
	hasPages := len(bp.detail.Pages) > 1
	hasSeason := bp.detail.Season != nil && len(bp.detail.Season.Episodes) > 1
	_, title, items := biliCollectionDownloadItems(bp, *srcPtr)
	if len(items) == 0 {
		*srcPtr = biliDefaultDownloadSource(bp)
		_, title, items = biliCollectionDownloadItems(bp, *srcPtr)
	}
	isSingle := !bp.hasCollection()
	if len(items) == 0 {
		if it, ok := biliSingleDownloadItem(bp); ok {
			items = []biliDownloadItem{it}
			title = it.jobTitle
			isSingle = true
		}
	}
	if *selPtr == nil {
		*selPtr = map[string]bool{}
	}
	selMap := *selPtr
	baseDir, _ := downloadsDir()

	selectedCount := 0
	for _, it := range items {
		if selMap[it.jobID] {
			selectedCount++
		}
	}

	heading := "选择下载分 P / 剧集"
	if isSingle {
		heading = "下载视频"
	}
	w, h := c.Size()
	panelH := min(540, h-32)
	if isSingle {
		panelH = min(340, h-32)
	}
	ui.DialogBase(c.Key("bili-dl-picker"), openPtr, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(min(580, w-32)).Height(panelH).Padding(20, 22).Gap(10).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label(tl(heading))

		ui.Row(c.Key("bili-dl-picker-head")).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, tl(heading)).FontSize(16).FontWeight(700).TextColor(pal.strong)
				if title != "" {
					ui.Text(c, tl(title)).FontSize(12).TextColor(pal.muted).SingleLine()
				}
			})
			if ui.Button(c.Key("bili-dl-open-queue"), tl("打开下载列表")).Clicked() {
				*openPtr = false
				a.dl.open = true
				if bp.owner != nil {
					a.biliFocusMainForBrowse()
				}
			}
			if iconButton(c.Key("bili-dl-picker-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				*openPtr = false
			}
		})

		curQN := biliGetPickerQN(b)
		ui.Row(c.Key("bili-dl-picker-quality")).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, tl("画质")).FontSize(12).FontWeight(600).TextColor(pal.muted).Shrink(0)
			for _, opt := range biliDLQualityOptions {
				if a.biliPill(c, fmt.Sprintf("bili-dl-qn:%d", opt.qn), opt.label, curQN == opt.qn) {
					biliSetPickerQN(b, opt.qn)
				}
			}
		})

		ui.Row(c.Key("bili-dl-picker-tools")).Gap(8).AlignItems(ui.Center).Children(func() {
			if hasPages && hasSeason {
				for _, tab := range []struct {
					src   biliDownloadSourceKind
					key   string
					label string
				}{
					{biliDLSourcePages, "pages", "当前视频分 P"},
					{biliDLSourceSeason, "season", "合集剧集"},
				} {
					if a.biliPill(c, "bdl-src:"+tab.key, tab.label, *srcPtr == tab.src) && *srcPtr != tab.src {
						a.biliOpenDownloadPicker(bp, tab.src)
					}
				}
			}
			ui.Spacer(c)
			if a.biliPill(c, "bili-dl-opt-cover", "保存封面", a.dl.saveCover) {
				a.dl.saveCover = !a.dl.saveCover
			}
			if a.biliPill(c, "bili-dl-opt-dmsub", "字幕与弹幕", a.dl.saveDanmakuSub) {
				a.dl.saveDanmakuSub = !a.dl.saveDanmakuSub
			}
			if !isSingle {
				if ui.Button(c.Key("bili-dl-sel-all"), tl("全选")).Clicked() {
					for _, it := range items {
						selMap[it.jobID] = true
					}
				}
				if ui.Button(c.Key("bili-dl-sel-inv"), tl("反选")).Clicked() {
					for _, it := range items {
						selMap[it.jobID] = !selMap[it.jobID]
					}
				}
			}
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		ui.Scroll(c.Key("bili-dl-picker-list")).Grow(1).MinHeight(0).Gap(4).Children(func() {
			for i, it := range items {
				item := it
				checked := selMap[item.jobID]
				dst := ""
				if baseDir != "" {
					dst = item.dstPath(baseDir)
				}
				stateTag := ""
				if j := a.dl.find(platformBili, item.jobID); j != nil && (j.cancel != nil || j.queued) {
					stateTag = j.state()
				} else if dst != "" && onDiskFile(dst) {
					stateTag = "已下载"
				}

				row := ui.ButtonBase(c.Key(fmt.Sprintf("bdl-row:%d:%s", i, item.jobID))).Row().FillWidth().
					Padding(8, 10).Gap(10).Radius(8).AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(item.rowLabel))
				switch {
				case checked:
					row.Background(pal.accent.Alpha(0.11)).Border(1, pal.accent.Alpha(0.32))
				case row.Hovered():
					row.Background(pal.hover).Border(1, pal.cardHoverBd)
				default:
					row.Background(pal.raised).Border(1, pal.cardBorder)
				}
				row.Children(func() {
					box := ui.Box(c).Size(18, 18).Radius(5).Center().Shrink(0)
					if checked {
						box.Background(pal.accent)
						box.Children(func() {
							ui.Icon(c, iconCheck).Size(12, 12).TextColor(white)
						})
					} else {
						box.Border(1.5, pal.faint)
					}
					ui.Text(c, tl(item.rowLabel)).FontSize(13).FontWeight(onOff(checked || item.isCurrent, 600, 500)).
						TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					if item.isCurrent {
						ui.Row(c).Height(19).PaddingX(6).Radius(4).AlignItems(ui.Center).Shrink(0).
							Background(pal.accent.Alpha(0.16)).Children(func() {
							ui.Text(c, tl("当前播放")).FontSize(10.5).FontWeight(600).TextColor(pal.accent).SingleLine()
						})
					}
					if stateTag != "" {
						ui.Text(c, tl(stateTag)).FontSize(11).TextColor(pal.accent).SingleLine().Shrink(0)
					}
					if item.duration > 0 {
						ui.Text(c, tl(biliClock(item.duration))).FontSize(11.5).TextColor(pal.faint).SingleLine().Shrink(0)
					}
				})
				if row.Clicked() {
					selMap[item.jobID] = !checked
				}
			}
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		ui.Row(c.Key("bili-dl-picker-foot")).Gap(8).AlignItems(ui.Center).Children(func() {
			if isSingle {
				ui.Spacer(c)
				if ui.Button(c.Key("bili-dl-now"), tl("立即下载")).Clicked() {
					*openPtr = false
					a.biliDownloadCurrentPart(bp)
				}
				return
			}
			if ui.Button(c.Key("bili-dl-cur-p"), tl("下载当前 P")).Clicked() {
				*openPtr = false
				a.biliDownloadCurrentPart(bp)
			}
			ui.Spacer(c)
			if ui.Button(c.Key("bili-dl-all-btn"), tl("下载全部")).Clicked() {
				*openPtr = false
				a.biliQueueDownloadItems(bp, title, items)
			}
			selLabel := fmt.Sprintf("下载所选 (%d)", selectedCount)
			selBtn := ui.Button(c.Key("bili-dl-sel-btn"), tl(selLabel)).Disabled(selectedCount == 0)
			if selBtn.Clicked() && selectedCount > 0 {
				var picked []biliDownloadItem
				for _, it := range items {
					if selMap[it.jobID] {
						picked = append(picked, it)
					}
				}
				*openPtr = false
				a.biliQueueDownloadItems(bp, title, picked)
			}
		})
	})
}

func (a *app) biliRunDownload(j *dyDownloadJob) {
	if j == nil || j.cancel != nil {
		return
	}
	b := a.ensureBili()
	var svc bili.Service
	if b != nil {
		svc = b.svc
	}
	wantQN := 0
	if j.quality != "" {
		wantQN, _ = strconv.Atoi(j.quality)
	} else if pref := biliPreferredQN(b); pref > 0 {
		wantQN = pref
	}

	ctx, cancel := context.WithCancel(context.Background())
	j.cancel, j.queued, j.status, j.Completed, j.Error = cancel, false, "正在解析播放地址…", false, ""
	id, dst, toasts, seriesKey, seriesTitle := j.ID, j.Dst, j.toasts, j.Series, j.Author
	coverURL, coverDst, bvidHint := j.CoverURL, j.CoverDst, j.BVID
	sidecarOpts := a.downloadSidecarOpts()
	toastID := "save:" + dst
	if toasts {
		a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl("下载中…"), Timeout: -1})
	}
	a.persistDownloads()

	show := func(status string) {
		a.post(func() {
			if j.cancel != nil {
				j.status = status
			}
			if toasts && j.cancel != nil {
				a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(status), Timeout: -1})
			}
		})
	}

	go func() {
		defer cancel()
		err := biliExecuteDownload(ctx, svc, id, wantQN, dst, coverURL, coverDst, bvidHint, sidecarOpts, show)
		cancelled := err != nil && ctx.Err() != nil
		if err != nil && !cancelled {
			log.Printf("bilibili: download %s: %v", id, err)
		}
		baseDir, _ := downloadsDir()
		a.post(func() {
			j.cancel, j.status = nil, ""
			j.Completed = err == nil
			if err != nil && !cancelled {
				j.Error = err.Error()
			}
			if toasts {
				said := "已存到 下载/" + biliShownRelPath(baseDir, dst)
				switch {
				case cancelled:
					said = "已取消下载"
				case err != nil:
					said = "下载失败：" + err.Error()
				}
				a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(said)})
			}
			if j.batch && !cancelled {
				if _, _, running := a.dl.biliBatch(seriesKey); !running {
					saved, failed := 0, 0
					for _, o := range a.dl.jobs {
						if o.Platform == platformBili && o.Series == seriesKey && o.batch {
							saved += onOff(o.Completed, 1, 0)
							failed += onOff(o.Error != "", 1, 0)
						}
					}
					a.toast = fmt.Sprintf("「%s」下载完成：成功 %d 个，失败 %d 个", biliFirstNonEmpty(seriesTitle, "哔哩哔哩"), saved, failed)
				}
			}
			a.persistDownloads()
			a.pumpBatch()
		})
	}()
}

func biliExecuteDownload(ctx context.Context, svc bili.Service, jobID string, wantQN int, dst, coverURL, coverDst, bvidHint string, sidecarOpts downloadSidecarOpts, show func(string)) error {
	if svc == nil {
		return errors.New("B 站服务尚未就绪")
	}
	kind, bvid, epID, cid, ok := biliParseJobID(jobID)
	if !ok {
		return errors.New("无效的 B 站下载任务")
	}

	rctx, rcancel := context.WithTimeout(ctx, biliRequestTimeout)
	var (
		pb  bili.Playback
		err error
	)
	switch kind {
	case "pgc":
		if cid <= 0 || (sidecarOpts.SaveCover && coverURL == "") || ((sidecarOpts.SaveDanmakuSub || sidecarOpts.SaveSubs) && bvidHint == "") {
			if sn, derr := svc.PGCSeasonDetail(rctx, 0, epID); derr == nil {
				if coverURL == "" {
					coverURL = strings.TrimSpace(sn.Cover)
				}
				for _, ep := range sn.Episodes {
					if ep.EPID == epID {
						if cid <= 0 && ep.CID > 0 {
							cid = ep.CID
						}
						if bvidHint == "" && strings.TrimSpace(ep.BVID) != "" {
							bvidHint = strings.TrimSpace(ep.BVID)
						}
						if coverURL == "" {
							coverURL = strings.TrimSpace(ep.Cover)
						}
						break
					}
				}
			} else if cid <= 0 {
				rcancel()
				return derr
			}
		}
		pb, err = svc.PGCPlayURL(rctx, epID, cid, wantQN)
	default:
		if cid <= 0 || (sidecarOpts.SaveCover && coverURL == "") {
			if det, derr := svc.VideoDetail(rctx, bvid); derr == nil {
				if coverURL == "" {
					coverURL = strings.TrimSpace(det.Cover)
				}
				if cid <= 0 {
					cid = det.CID
					if cid <= 0 && len(det.Pages) > 0 {
						cid = det.Pages[0].CID
					}
				}
			} else if cid <= 0 {
				rcancel()
				return derr
			}
		}
		pb, err = svc.PlayURL(rctx, bvid, cid, wantQN)
	}
	rcancel()
	if err != nil {
		return err
	}
	if cid <= 0 && pb.CID > 0 {
		cid = pb.CID
	}

	client := cmp.Or(svc.MediaClient(), http.DefaultClient)
	if pb.DASH != nil {
		cands := make([]*bili.DASHStream, 0, 1+len(pb.FallbackDASH))
		cands = append(cands, pb.DASH)
		cands = append(cands, pb.FallbackDASH...)
		var lastErr error
		for i, cand := range cands {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			dashSrc := toMediaDASH(cand)
			if dashSrc == nil {
				continue
			}
			dashSrc.Duration = pb.Duration
			shown := ""
			report := func(done, total time.Duration) {
				status := "下载中…"
				if total > 0 {
					pct := max(0, min(100, int(done*100/total)))
					status = fmt.Sprintf("下载中 %d%%", pct)
				}
				if status != shown {
					shown = status
					show(status)
				}
			}
			derr := media.DownloadDASH(ctx, client, pb.MediaHeaders, *dashSrc, dst, report)
			if derr != nil && i > 0 && ctx.Err() == nil && strings.Contains(derr.Error(), "不一致") {
				_ = os.Remove(dst + ".part")
				derr = media.DownloadDASH(ctx, client, pb.MediaHeaders, *dashSrc, dst, report)
			}
			if derr == nil {
				biliSaveDownloadSidecars(ctx, svc, biliFirstNonEmpty(bvid, bvidHint), cid, pb.Duration, dst, coverURL, coverDst, sidecarOpts)
				return nil
			}
			lastErr = derr
		}
		if pb.DurlURL == "" || ctx.Err() != nil {
			if lastErr != nil {
				return lastErr
			}
			return errors.New("没有可下载的 B 站视频流")
		}
		_ = os.Remove(dst + ".part")
	}

	primary, backups := pb.URL, pb.BackupURLs
	if pb.DASH != nil && pb.DurlURL != "" {
		primary, backups = pb.DurlURL, pb.DurlBackupURLs
	}
	urls := biliOrderedMediaURLs(primary, backups)
	if len(urls) == 0 {
		return errors.New("没有可下载的 B 站视频流")
	}
	var lastErr error
	for _, u := range urls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		shown := ""
		derr := biliSaveDirectStream(ctx, client, pb.MediaHeaders, u, dst, func(done, total int64) {
			if title := downloadProgress(done, total); title != shown {
				shown = title
				show(title)
			}
		})
		if derr == nil {
			biliSaveDownloadSidecars(ctx, svc, biliFirstNonEmpty(bvid, bvidHint), cid, pb.Duration, dst, coverURL, coverDst, sidecarOpts)
			return nil
		}
		lastErr = derr
	}
	return lastErr
}

// biliSaveDownloadSidecars writes optional cover (poster.jpg or <basename>.jpg),
// Bilibili danmaku (<basename>.ass / <basename>.xml), and SubRip subtitles
// (<basename>.<lang>.srt) beside a completed Bili video download. Best-effort:
// failures are logged and never fail the video download (#473).
func biliSaveDownloadSidecars(ctx context.Context, svc bili.Service, bvid string, cid int64, dur time.Duration, dst, coverURL, coverDst string, opts downloadSidecarOpts) {
	if svc == nil || ctx.Err() != nil {
		return
	}
	if opts.SaveCover {
		target := coverDst
		if target == "" {
			target = videoSidecarBase(dst) + ".jpg"
		}
		if norm := bili.NormalizeImageURL(coverURL); norm != "" {
			saveCoverSidecar(ctx, target, norm, svc.FetchImage)
		}
	}
	if !opts.SaveDanmakuSub && !opts.SaveSubs || ctx.Err() != nil {
		return
	}
	if cid > 0 && opts.SaveDanmakuSub {
		dctx, dcancel := context.WithTimeout(ctx, biliRequestTimeout)
		dms, err := svc.Danmaku(dctx, cid, dur)
		dcancel()
		if err != nil {
			log.Printf("bilibili: danmaku sidecar cid=%d: %v", cid, err)
		} else if len(dms) > 0 {
			entries := make([]danmakuXMLEntry, 0, len(dms))
			for _, d := range dms {
				idStr := ""
				if d.ID > 0 {
					idStr = strconv.FormatInt(d.ID, 10)
				}
				entries = append(entries, danmakuXMLEntry{
					At:    d.At,
					Mode:  d.Mode,
					Color: d.Color,
					ID:    idStr,
					Text:  d.Text,
				})
			}
			writeDanmakuSidecars(dst, cid, entries, opts.DanmakuFormat, false)
		}
	}
	if bvid != "" && cid > 0 && ctx.Err() == nil {
		pctx, pcancel := context.WithTimeout(ctx, biliRequestTimeout)
		info, err := svc.PlayerInfo(pctx, bvid, cid)
		pcancel()
		if err != nil {
			log.Printf("bilibili: subtitle list %s/%d: %v", bvid, cid, err)
			return
		}
		usedLang := map[string]int{}
		for _, tr := range info.Subtitles {
			if strings.TrimSpace(tr.URL) == "" || ctx.Err() != nil {
				continue
			}
			sctx, scancel := context.WithTimeout(ctx, biliRequestTimeout)
			cues, serr := svc.FetchSubtitle(sctx, tr.URL)
			scancel()
			if serr != nil {
				log.Printf("bilibili: subtitle fetch %s: %v", tr.URL, serr)
				continue
			}
			if len(cues) == 0 {
				continue
			}
			srtCues := make([]subtitleSRTCue, len(cues))
			for i, cue := range cues {
				srtCues[i] = subtitleSRTCue{From: cue.From, To: cue.To, Text: cue.Text}
			}
			lang := sanitizeLangCode(tr.Lang)
			usedLang[lang]++
			if usedLang[lang] > 1 {
				lang = fmt.Sprintf("%s-%d", lang, usedLang[lang])
			}
			writeSRTSidecar(dst, lang, srtCues)
		}
	}
}

func biliSaveDirectStream(ctx context.Context, client *http.Client, headers map[string]string, rawURL, dst string, progress func(done, total int64)) (err error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := cmp.Or(client, http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			_ = os.Remove(part)
		}
	}()
	total := resp.ContentLength
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err = f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return rerr
		}
	}
	if total > 0 && done != total {
		return io.ErrUnexpectedEOF
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(part, dst)
}

// biliPlayDownloadedJob opens a completed downloaded video inside the built-in
// Bilibili player and automatically loads adjacent local .xml danmaku and
// .srt subtitle sidecars so downloaded videos play fully offline (#479).
func (a *app) biliPlayDownloadedJob(j *dyDownloadJob) {
	if j == nil {
		return
	}
	a.biliPlayLocalFile(j.Dst, ytFirstNonEmpty(j.Title, filepath.Base(j.Dst)), j.Author, j.BVID)
}

// biliPlayLocalFile plays a local video file inside the built-in 16:9 player
// with automatic local .xml danmaku and .srt subtitle sidecar loading (#479).
func (a *app) biliPlayLocalFile(dst, title, author, bvid string) {
	if dst == "" || !onDiskFile(dst) {
		a.toast = "本地文件不存在，可能已被移动或删除"
		return
	}
	a.dl.open = false
	if a.yt != nil {
		a.yt.downloadsOpen = false
	}
	a.switchMainMode(modeBili)
	b := a.ensureBili()
	a.biliReleasePlayer()
	a.biliReleaseLive()
	a.biliResetSpeedToDefault(nil)

	displayTitle := strings.TrimSpace(title)
	if displayTitle == "" {
		displayTitle = strings.TrimSuffix(filepath.Base(dst), filepath.Ext(dst))
	}
	v := bili.Video{
		BVID:  cmp.Or(strings.TrimSpace(bvid), "local:"+filepath.Base(dst)),
		Title: displayTitle,
		Owner: bili.Author{Name: strings.TrimSpace(author)},
	}
	bp := &biliPlayer{
		video:        v,
		detail:       bili.VideoDetail{Video: v},
		detailLoaded: true,
		infoLoaded:   true,
		relLoaded:    true,
		dmLoaded:     true,
		activeSubIdx: -1,
		drawerTab:    biliDrawerTabDanmaku,
	}

	// Load local danmaku sidecar (<basename>.xml or <basename>.ass) if present.
	if dmEntries := loadLocalDanmakuSidecar(dst); len(dmEntries) > 0 {
		items := make([]bili.Danmaku, 0, len(dmEntries))
		for i, e := range dmEntries {
			id, _ := strconv.ParseInt(e.ID, 10, 64)
			if id == 0 {
				id = int64(i + 1)
			}
			items = append(items, bili.Danmaku{
				ID:    id,
				At:    e.At,
				Mode:  e.Mode,
				Color: e.Color,
				Text:  e.Text,
			})
		}
		bp.danmaku = items
	}

	// Load local subtitle sidecars (<basename>.*.srt / <basename>.srt) if present.
	if subFiles := loadLocalSubtitleSidecars(dst); len(subFiles) > 0 {
		tracks := make([]bili.SubtitleTrack, 0, len(subFiles))
		for i, sf := range subFiles {
			tracks = append(tracks, bili.SubtitleTrack{
				ID:    int64(i + 1),
				Lang:  sf.Lang,
				Label: sf.Label,
				URL:   "local://" + sf.Path,
			})
		}
		bp.subtitles = tracks
		bp.activeSubIdx = 0
		cues := make([]bili.SubtitleCue, 0, len(subFiles[0].Cues))
		for _, cue := range subFiles[0].Cues {
			cues = append(cues, bili.SubtitleCue{
				From: cue.From,
				To:   cue.To,
				Text: cue.Text,
			})
		}
		bp.subCues = cues
	}

	p := &biliPage{
		kind:  biliPagePlayer,
		title: displayTitle,
		video: v,
	}
	if top := b.top(); top != nil && top.kind == biliPagePlayer {
		b.stack[len(b.stack)-1] = p
	} else {
		b.stack = append(b.stack, p)
	}
	b.player = bp
	bp.localPath = dst
	a.biliOpenLocalStream(b, bp)
}

func (a *app) biliOpenLocalStream(b *biliApp, bp *biliPlayer) {
	ctx, cancel := context.WithCancel(context.Background())
	bp.cancel = cancel
	bp.loading = true
	bp.loadGen++
	gen := bp.loadGen
	playURL := a.lv.files.playURL(bp.localPath)
	native := a.win != nil && media.NativeAvailable
	openFn := a.biliStreamOpener("")
	pauseOnOpen := a.pauseOnOpen()

	go func() {
		pl, err := openFn(ctx, playURL, media.StreamOptions{SplitMP4Audio: true}, native)
		a.post(func() {
			if a.bili != b || b.player != bp || bp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			bp.loading = false
			bp.cancel = nil
			cancel()
			if err != nil {
				pl.close()
				bp.errMsg = err.Error()
				return
			}
			bp.pl = pl
			bp.errMsg = ""
			bp.finished = false
			speed := a.speedOf(modeBili)
			if speed <= 0 {
				speed = 1
			}
			bp.applySpeed(speed)
			if bp.resume > 0 {
				bp.seekMedia(bp.resume)
			}
			bp.paused = pauseOnOpen()
			if bp.paused {
				bp.pauseMedia()
			} else {
				bp.playMedia(a.sound(modeBili))
			}
		})
	}()
}
