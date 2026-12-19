package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// A save to Downloads of a 抖音 or TikTok post is a job of 下载列表 (#272):
// a video's file, or a 图文 post's folder of pictures. The list is kept in
// douyin-downloads.json beside the settings; a job that was running as the
// app quit comes back 已中断, to retry.

const (
	platformDouyin = "抖音"
	platformTikTok = "TikTok"
)

type dyDownloadJob struct {
	Platform       string // platformDouyin, platformTikTok, platformHongguo, platformBili or platformRenren: whose client fetches it
	ID             string // the post's, or the 红果 or 人人 episode's
	Series         string // a 红果 episode's series (hg_download.go), a 人人 one's drama (rr_download.go)
	Author         string // the author, or the 红果 series' or 人人 drama's title
	Title          string
	Album          bool
	Dst            string // the file, or a 图文 post's folder
	CoverURL       string `json:"coverUrl,omitempty"`       // video or season cover URL (#473)
	CoverDst       string `json:"coverDst,omitempty"`       // target path for poster.jpg or <basename>.jpg
	ParentCoverURL string `json:"parentCoverUrl,omitempty"` // whole-series cover URL for multi-season drama
	ParentCoverDst string `json:"parentCoverDst,omitempty"` // target path for <系列名>/poster.jpg
	BVID           string `json:"bvid,omitempty"`           // Bili BVID hint for PGC subtitle lookup
	Group          string `json:"group,omitempty"`          // batch group key (e.g. whole-series download)
	Completed      bool
	Error          string

	v      *dy.Video // the post as its page loaded it, nil to read it again
	s      *slot     // the post on screen, whose s.saved tells how it went
	cancel context.CancelFunc
	status string
	batch  bool // 下载全部's, saved one after another
	queued bool // a batch's, waiting its turn

	quality string // a 红果 episode's definition, "" for 智能
	toasts  bool   // a 红果 episode saved alone, whose toasts tell how it goes
}

type dyDownloads struct {
	jobs []*dyDownloadJob
	open bool
	file string // "" without a settings file, as in tests

	batch    *dyBatch
	stepping bool          // a batch's next step waits out its gap
	gap      time.Duration // between a batch's steps, batchGap when 0
	fails    int           // a batch's posts failed in a row
	note     string        // how the last batch ended

	pickingDir bool // 更改目录's folder picker is open (#366)

	saveCover          bool            // persisted: 下载时保存封面 (#473)
	saveDanmakuSub     bool            // persisted: 下载时保存字幕与弹幕 (#473)
	danmakuFormat      string          // persisted: 弹幕保存格式 "", "both", "ass", "xml" (#473)
	convertingASS      bool            // batch XML -> ASS conversion running in background (#473)
	hgDetailPickSeries string          // 红果 detail page single-episode download pick mode
	hgWholeLoading     map[string]bool // 红果 seriesIDs currently resolving multi-season episodes
}

// hasActiveDownloads reports whether any download job is currently running or
// queued across Douyin/TikTok/Hongguo/Bili or YouTube (#479).
func (a *app) hasActiveDownloads() bool {
	if a.dl.batch != nil {
		return true
	}
	for _, j := range a.dl.jobs {
		if j.cancel != nil || j.queued {
			return true
		}
	}
	if a.yt != nil {
		for _, j := range a.yt.downloads {
			if j.cancel != nil {
				return true
			}
		}
	}
	return false
}

// openDownloadsList opens the download manager dialog for the current mode (#479).
func (a *app) openDownloadsList() {
	if a.mode == modeYouTube && a.yt != nil {
		a.yt.downloadsOpen = true
		return
	}
	a.dl.open = true
}

// playDownloadedFile plays a completed downloaded video inside MyDouyin's
// built-in player (#479): Bilibili's in the Bili 16:9 player, the others in
// Douyin's, each with the bullet comments and subtitles saved beside it.
func (a *app) playDownloadedFile(j *dyDownloadJob) {
	if j == nil || j.Album {
		return
	}
	if !onDiskFile(j.Dst) {
		a.toast = "本地文件不存在，可能已被移动或删除"
		return
	}
	if j.Platform == platformBili {
		a.biliPlayDownloadedJob(j)
		return
	}
	a.playLocalDownloadedVideo(j.Dst, ytFirstNonEmpty(j.Title, filepath.Base(j.Dst)), j.Author)
}

// playLocalDownloadedVideo plays a downloaded video file in Douyin's built-in
// local video stage (#479).
func (a *app) playLocalDownloadedVideo(dst, title, author string) {
	if !onDiskFile(dst) {
		a.toast = "本地文件不存在，可能已被移动或删除"
		return
	}
	a.dl.open = false
	if a.yt != nil {
		a.yt.downloadsOpen = false
	}
	if !a.isShortVideo() {
		a.switchMainMode(modeDouyin)
	}
	info, _ := os.Stat(dst)
	var size int64
	var mod time.Time
	if info != nil {
		size = info.Size()
		mod = info.ModTime()
	}
	v := dy.Video{
		ID:      localIDPrefix + dst,
		Desc:    ytFirstNonEmpty(title, strings.TrimSuffix(filepath.Base(dst), filepath.Ext(dst))),
		Author:  author,
		PlayURL: a.lv.files.playURL(dst),
		Size:    size,
		Created: mod,
	}
	s := &slot{v: v}
	p := &page{
		title:   v.Desc,
		list:    []*slot{s},
		playing: true,
		done:    true,
	}
	a.open(p)
}

func (a *app) downloadSidecarOpts() downloadSidecarOpts {
	return downloadSidecarOpts{
		SaveCover:      a.dl.saveCover,
		SaveDanmakuSub: a.dl.saveDanmakuSub,
		SaveSubs:       a.subPanel.dlSubs,
		DanmakuFormat:  normalizeDanmakuFormat(a.dl.danmakuFormat),
	}
}

// startBatchConvertDanmakuASS converts existing .xml danmaku files under the
// current download directory into .ass files in a background goroutine (#473).
func (a *app) startBatchConvertDanmakuASS() {
	if a.dl.convertingASS {
		return
	}
	a.dl.convertingASS = true
	go func() {
		dir, err := downloadsDir()
		var converted, skipped int
		if err == nil {
			converted, skipped, err = convertDirDanmakuXMLToASS(dir)
		}
		a.post(func() {
			a.dl.convertingASS = false
			switch {
			case err != nil && converted == 0:
				a.toast = fmt.Sprintf("弹幕转换失败：%s", err.Error())
			case converted > 0 && skipped > 0:
				a.toast = fmt.Sprintf("已将 %d 个 XML 弹幕转换为 ASS（跳过 %d 个已存在）", converted, skipped)
			case converted > 0:
				a.toast = fmt.Sprintf("已将 %d 个 XML 弹幕转换为 ASS", converted)
			case skipped > 0:
				a.toast = fmt.Sprintf("当前下载目录的 %d 个 XML 弹幕均已有对应 ASS", skipped)
			default:
				a.toast = "当前下载目录没有待转换的 XML 弹幕"
			}
		})
	}()
}

// A batch is 我的喜欢 or 我的收藏 downloaded whole (下载全部): one step
// at a time, batchGap apart, a post saved or the next page read once those
// before are saved, so that Douyin sees a person's pace. A page that fails,
// as to a verification, or batchMaxFails posts failing in a row stop it.
type dyBatch struct {
	platform, from string
	next           dy.Pager[dy.Video]
	fetching       bool
	added, skipped int
}

const (
	batchGap      = 1500 * time.Millisecond
	batchMaxFails = 3
)

func (a *app) loadDyDownloads() {
	d := &a.dl
	if a.settingsFile == "" {
		return
	}
	d.file = filepath.Join(filepath.Dir(a.settingsFile), "douyin-downloads.json")
	raw, err := os.ReadFile(d.file)
	if err != nil {
		return
	}
	var jobs []*dyDownloadJob
	if err := json.Unmarshal(raw, &jobs); err != nil {
		log.Printf("douyin: read download history: %v", err)
		return
	}
	for _, j := range jobs {
		if j != nil && j.ID != "" && filepath.IsAbs(j.Dst) && (j.Platform == platformDouyin || j.Platform == platformTikTok || j.Platform == platformHongguo || j.Platform == platformBili || j.Platform == platformRenren) {
			d.jobs = append(d.jobs, j)
		}
	}
}

func (a *app) persistDownloads() {
	d := &a.dl
	if d.file == "" {
		return
	}
	raw, err := json.Marshal(d.jobs)
	if err == nil {
		err = writeFileAtomic(filepath.Dir(d.file), d.file, raw)
	}
	if err != nil {
		a.toast = "无法保存下载任务：" + err.Error()
	}
}

func (d *dyDownloads) find(platform, id string) *dyDownloadJob {
	i := slices.IndexFunc(d.jobs, func(j *dyDownloadJob) bool { return j.Platform == platform && j.ID == id })
	if i < 0 {
		return nil
	}
	return d.jobs[i]
}

// downloadDst is where v goes in Downloads: its file, or a 图文 post's folder.
func downloadDst(platform string, v dy.Video) (string, error) {
	dir, err := downloadsDir()
	if err != nil {
		return "", err
	}
	if v.IsAlbum() {
		return filepath.Join(dir, albumDir(platform, v)), nil
	}
	return filepath.Join(dir, fileName(platform, v)), nil
}

// onDisk reports whether v is at dst already: its file, or a folder with
// as many pictures as it has.
func onDisk(dst string, v dy.Video) bool {
	if !v.IsAlbum() {
		_, err := os.Stat(dst)
		return err == nil
	}
	es, err := os.ReadDir(dst)
	return err == nil && len(es) >= len(v.Album.Photos)
}

// add puts v at the top of the list, as a new job or its old one again.
func (d *dyDownloads) add(platform string, v dy.Video, dst string) *dyDownloadJob {
	d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return j.Platform == platform && j.ID == v.ID })
	j := &dyDownloadJob{Platform: platform, ID: v.ID, Author: v.Author, Title: v.Desc, Album: v.IsAlbum(), Dst: dst, v: &v}
	d.jobs = append(d.jobs, j)
	return j
}

// save downloads s to Downloads at the quality chosen, as a job of 下载列表,
// from 更多's 下载 and the 下载 key. A toast tells how far it is, then what it
// came to. A post already downloading is left to go on.
func (a *app) save(s *slot) {
	if s.v.Live != nil {
		return
	}
	platform := onOff(a.isTikTok(), platformTikTok, platformDouyin)
	if j := a.dl.find(platform, s.v.ID); j != nil && (j.cancel != nil || j.queued) {
		a.toast = "已在下载列表中"
		return
	}
	dst, err := downloadDst(platform, s.v)
	if err != nil {
		s.saved = "下载失败：" + err.Error()
		return
	}
	j := a.dl.add(platform, s.v, dst)
	j.s = s
	a.runDownload(j)
}

// downloadKey is the 下载 key: the post showing saved, once its video has
// loaded.
func (a *app) downloadKey(s *slot) {
	switch {
	case s.v.Live != nil:
		a.indicate("直播不能下载", "")
	case s.saved == "保存中…":
		a.toast = "已在下载列表中"
	case !canSave(s):
		a.indicate("视频还没加载好", "")
	default:
		a.save(s)
	}
}

// dyClient is what a job fetches through: its platform's client.
type dyClient struct {
	video    func(id string) (dy.Video, error)
	download func(ctx context.Context, u, dst string, progress func(done, total int64)) error
	image    func(u string) ([]byte, error)
	danmaku  func(videoID string, length, from, to time.Duration) ([]dy.Danmaku, error)
}

func (a *app) dyClient(platform string) (dyClient, error) {
	if platform == platformTikTok {
		c := a.tt
		if c == nil {
			return dyClient{}, errors.New("TikTok 还没打开，切到 TikTok 后再重试")
		}
		return dyClient{video: c.Video, download: c.DownloadContext, image: c.Image}, nil
	}
	if a.c == nil {
		return dyClient{}, errors.New("抖音还没准备好")
	}
	return dyClient{video: a.c.Video, download: a.c.DownloadContext, image: a.c.Image, danmaku: a.c.Danmaku}, nil
}

// runDownload starts j: the post read again if its page's copy is gone,
// then its video or pictures saved.
func (a *app) runDownload(j *dyDownloadJob) {
	if j.Platform == platformHongguo {
		a.hgRunDownload(j)
		return
	}
	if j.Platform == platformBili {
		a.biliRunDownload(j)
		return
	}
	if j.Platform == platformRenren {
		a.rrRunDownload(j)
		return
	}
	if j.cancel != nil {
		return
	}
	client, clientErr := a.dyClient(j.Platform)
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel, j.queued, j.status, j.Completed, j.Error = cancel, false, "正在准备下载…", false, ""
	s, v, quality, dst, id, album := j.s, j.v, a.quality, j.Dst, j.ID, j.Album
	sidecarOpts := a.downloadSidecarOpts()
	toastID := "save:" + dst
	if s != nil {
		s.saved = "保存中…"
		if !album {
			a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl("下载中…"), Timeout: -1})
		}
	}
	a.persistDownloads()
	show := func(status string, toast bool) {
		a.post(func() {
			if j.cancel != nil {
				j.status = status
			}
			if toast && s != nil && s.saved == "保存中…" {
				a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(status), Timeout: -1})
			}
		})
	}
	go func() {
		defer cancel()
		saved := 0
		err := func() error {
			if clientErr != nil {
				return clientErr
			}
			if v == nil {
				got, err := client.video(id)
				if err != nil {
					return err
				}
				v = &got
			}
			if album {
				if !v.IsAlbum() {
					return errors.New("这个图文已经没有图片了")
				}
				ps := v.Album.Photos
				var err error
				saved, err = savePhotoFiles(ctx, client.image, dst, ps, len(ps), 0, func(n int) {
					show(fmt.Sprintf("已存 %d/%d 张", n, len(ps)), false)
				})
				if err == nil && sidecarOpts.SaveCover && v != nil {
					coverURL := cmp.Or(v.Poster, v.Cover)
					saveCoverSidecar(ctx, filepath.Join(dst, "poster.jpg"), coverURL, func(_ context.Context, u string) ([]byte, error) {
						return client.image(u)
					})
				}
				return err
			}
			shown := ""
			err := client.download(ctx, videoQuality(*v, quality).URL, dst, func(done, total int64) {
				if title := downloadProgress(done, total); title != shown {
					shown = title
					show(title, true)
				}
			})
			if err == nil && ctx.Err() != nil {
				os.Remove(dst)
				return ctx.Err()
			}
			if err == nil && v != nil {
				saveDySidecars(ctx, client, *v, dst, sidecarOpts)
			}
			return err
		}()
		cancelled := err != nil && ctx.Err() != nil
		if err != nil {
			log.Printf("douyin: download %s %s: %v", j.Platform, id, err)
		}
		a.post(func() {
			j.cancel, j.status, j.v, j.s = nil, "", nil, nil
			j.Completed = err == nil
			if err != nil && !cancelled {
				j.Error = err.Error()
			}
			if s != nil {
				switch {
				case err == nil && album:
					s.saved = fmt.Sprintf("已存到 下载/%s（%d 张）", filepath.Base(dst), saved)
				case err == nil:
					s.saved = "已存到 下载/" + filepath.Base(dst)
				case cancelled:
					s.saved = ""
				default:
					s.saved = "下载失败：" + err.Error()
				}
				said := onOff(cancelled, "已取消下载", s.saved)
				if album {
					a.toast = said
				} else {
					a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(said)})
				}
			}
			if d := &a.dl; j.batch && d.batch != nil && !cancelled {
				d.fails = onOff(err == nil, 0, d.fails+1)
				if d.fails >= batchMaxFails {
					a.stopBatch(fmt.Sprintf("连续 %d 个下载失败，批量下载已暂停", d.fails))
				}
			}
			a.persistDownloads()
			a.pumpBatch()
		})
	}()
}

// downloadAll is 下载全部 of 我的 from (喜欢 or 收藏): every post of it
// not in Downloads yet saved, one after another.
func (a *app) downloadAll(from string) {
	p := a.mine[from]
	if p == nil || p.restart == nil {
		a.dl.open = true
		return
	}
	a.startDownloadBatch(from, p.restart())
}

func (a *app) startDownloadBatch(from string, next dy.Pager[dy.Video]) {
	d := &a.dl
	d.open = true
	if d.batch != nil {
		return
	}
	d.batch = &dyBatch{platform: onOff(a.isTikTok(), platformTikTok, platformDouyin), from: from, next: next}
	d.note, d.fails = "", 0
	a.pumpBatch()
}

// pumpBatch takes the batch's next step a gap on, unless a post of it is
// saving or a step is already on its way: the next post waiting, else the
// next page.
func (a *app) pumpBatch() {
	d := &a.dl
	saving := slices.ContainsFunc(d.jobs, func(j *dyDownloadJob) bool { return j.batch && j.cancel != nil })
	waiting := slices.ContainsFunc(d.jobs, func(j *dyDownloadJob) bool { return j.queued })
	if d.stepping || saving || !waiting && (d.batch == nil || d.batch.fetching) {
		return
	}
	d.stepping = true
	gap := cmp.Or(d.gap, batchGap)
	go func() {
		time.Sleep(gap)
		a.post(func() {
			d.stepping = false
			a.batchStep()
		})
	}()
}

func (a *app) batchStep() {
	d := &a.dl
	if i := slices.IndexFunc(d.jobs, func(j *dyDownloadJob) bool { return j.queued }); i >= 0 {
		a.runDownload(d.jobs[i])
		return
	}
	b := d.batch
	if b == nil || b.fetching {
		return
	}
	b.fetching = true
	go func() {
		vs, err := b.next()
		a.post(func() {
			b.fetching = false
			if d.batch != b { // 全部取消
				return
			}
			if err != nil {
				a.stopBatch("批量下载已暂停：" + err.Error())
				return
			}
			if len(vs) == 0 {
				d.batch = nil
				d.note = fmt.Sprintf("「%s」已全部加入：新下载 %d 个，跳过 %d 个已下载的", b.from, b.added, b.skipped)
			}
			for _, v := range vs {
				if v.Live != nil {
					continue
				}
				dst, err := downloadDst(b.platform, v)
				if err != nil {
					a.stopBatch("批量下载已暂停：" + err.Error())
					return
				}
				if j := d.find(b.platform, v.ID); j != nil && (j.Completed || j.cancel != nil || j.queued) || onDisk(dst, v) {
					b.skipped++
					continue
				}
				j := d.add(b.platform, v, dst)
				j.batch, j.queued = true, true
				b.added++
			}
			a.persistDownloads()
			a.pumpBatch()
		})
	}()
}

// stopBatch ends the batch with note: its posts waiting leave the list,
// the one saving goes on.
func (a *app) stopBatch(note string) {
	d := &a.dl
	d.batch, d.note, d.fails = nil, note, 0
	d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return j.queued })
	if note != "" {
		a.toast = note
	}
	a.persistDownloads()
}

// jobState is what 下载列表 says of j.
func (j *dyDownloadJob) state() string {
	switch {
	case j.cancel != nil:
		return j.status
	case j.queued:
		return "等待中"
	case j.Completed:
		return "已完成"
	case j.Error != "":
		return "下载失败：" + j.Error
	}
	return "已中断"
}

var revealLabel = onOff(runtime.GOOS == "darwin", "在访达中显示", "在资源管理器中显示")

// downloadsDialog is 下载列表: the jobs, the latest first, each to cancel,
// retry or show in its folder.
func (a *app) downloadsDialog(c *ui.Context) {
	d := &a.dl
	if !d.open {
		return
	}
	w, h := c.Size()
	ui.DialogBase(c.Key("dy-downloads"), &d.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(min(660, w-32)).Height(min(540, h-32)).Radius(16).Padding(20).Gap(10).Background(pal.popover).Label(tl("下载列表"))
		ui.Row(c.Key("dy-downloads-head")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl("下载列表")).FontSize(17).FontWeight(700).TextColor(pal.strong).Grow(1)
			active := func(j *dyDownloadJob) bool { return j.cancel != nil || j.queued }
			if (d.batch != nil || slices.ContainsFunc(d.jobs, active)) && ui.Button(c.Key("dy-downloads-stop"), tl("全部取消")).Clicked() {
				a.stopBatch("")
				for _, j := range d.jobs {
					if j.cancel != nil {
						j.cancel()
					}
				}
			}
			if slices.ContainsFunc(d.jobs, func(j *dyDownloadJob) bool { return !active(j) }) &&
				ui.Button(c.Key("dy-downloads-clear"), tl("清除记录")).Clicked() {
				d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return !active(j) })
				a.persistDownloads()
			}
			if iconButton(c.Key("dy-downloads-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				d.open = false
			}
		})
		ui.Row(c.Key("dy-downloads-dir")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl(fmt.Sprintf("保存到 %s", shownDownloadDir()))).TextColor(pal.muted).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
			if ui.Button(c.Key("dy-downloads-dir-pick"), tl("更改目录")).Disabled(d.pickingDir).Clicked() {
				a.pickDownloadDir()
			}
		})
		if b := d.batch; b != nil {
			ui.Text(c, tl(fmt.Sprintf("正在批量下载「%s」：已加入 %d 个，跳过 %d 个已下载的", b.from, b.added, b.skipped))).TextColor(pal.muted).FontSize(13)
		} else if d.note != "" {
			ui.Text(c, tl(d.note)).TextColor(pal.muted).FontSize(13).MaxLines(2)
		}
		if len(d.jobs) == 0 {
			ui.Text(c, tl("还没有下载任务")).TextColor(pal.muted)
		}
		ui.Scroll(c.Key("dy-downloads-list")).Grow(1).MinHeight(0).Children(func() {
			for i := len(d.jobs) - 1; i >= 0; i-- {
				j := d.jobs[i]
				key := j.Platform + ":" + j.ID
				ui.Row(c.Key(key)).Gap(10).Padding(10, 0).AlignItems(ui.Center).Children(func() {
					ui.Column(c.Key("info")).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, tl(ytFirstNonEmpty(j.Title, j.Author, j.ID))).TextColor(pal.strong).SingleLine()
						ui.Text(c, tl(filepath.Base(j.Dst))).TextColor(pal.muted).FontSize(12).SingleLine()
						ui.Text(c, tl(j.state())).TextColor(pal.muted).FontSize(12).MaxLines(2)
					})
					switch {
					case j.cancel != nil:
						if ui.Button(c.Key(key+":cancel"), tl("取消")).Clicked() {
							j.cancel()
						}
					case j.queued:
						if ui.Button(c.Key(key+":cancel"), tl("取消")).Clicked() {
							j.queued = false
							a.persistDownloads()
						}
					case j.Completed:
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if !j.Album && onDiskFile(j.Dst) && ui.Button(c.Key(key+":play"), tl("播放")).Clicked() {
								a.playDownloadedFile(j)
							}
							if ui.Button(c.Key(key+":reveal"), tl(revealLabel)).Clicked() {
								mygo.Shell.ShowItemInFolder(j.Dst)
							}
						})
					default:
						if ui.Button(c.Key(key+":retry"), tl("重试")).Clicked() {
							j.batch = false
							a.runDownload(j)
						}
					}
				})
			}
		})
	})
}

// dySubtitleHTTPError retains the response status so the digest panel can
// distinguish rate limiting without inspecting an error string.
type dySubtitleHTTPError struct {
	status int
}

func (e dySubtitleHTTPError) Error() string {
	return fmt.Sprintf("subtitle request returned HTTP %d", e.status)
}

// fetchDySubtitleTrack reads a single advertised public subtitle URL. It
// never forwards the app's account cookies or any player request headers.
func fetchDySubtitleTrack(ctx context.Context, rawURL string) ([]subtitleSRTCue, error) {
	return fetchDySubtitleTrackWithClient(ctx, rawURL, http.DefaultClient)
}

func fetchDySubtitleTrackWithClient(ctx context.Context, rawURL string, client *http.Client) ([]subtitleSRTCue, error) {
	if client == nil {
		return nil, errors.New("missing subtitle HTTP client")
	}
	if strings.TrimSpace(rawURL) == "" {
		return nil, errors.New("empty subtitle URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("invalid subtitle URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("invalid subtitle URL")
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := clientCopy.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 4<<20 {
		return nil, errors.New("subtitle response exceeds size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, dySubtitleHTTPError{status: resp.StatusCode}
	}
	cues := parseWebVTTToSRT(raw)
	if len(cues) == 0 {
		return nil, errors.New("subtitle response contains no readable cues")
	}
	return cues, nil
}

// saveDySidecars writes optional cover (<basename>.jpg), subtitles
// (<basename>.<lang>.srt), and Douyin danmaku (<basename>.ass / .xml) beside a
// downloaded Douyin/TikTok video. Best-effort: errors are logged only.
func saveDySidecars(ctx context.Context, client dyClient, v dy.Video, dst string, opts downloadSidecarOpts) {
	if opts.SaveCover {
		coverURL := cmp.Or(v.Poster, v.Cover)
		if coverURL != "" && client.image != nil {
			saveCoverSidecar(ctx, videoSidecarBase(dst)+".jpg", coverURL, func(_ context.Context, u string) ([]byte, error) {
				return client.image(u)
			})
		}
	}
	if !opts.SaveDanmakuSub && !opts.SaveSubs || ctx.Err() != nil {
		return
	}
	if len(v.Subtitles) > 0 {
		usedLang := map[string]int{}
		for _, tr := range v.Subtitles {
			if tr.URL == "" || ctx.Err() != nil {
				continue
			}
			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			cues, err := fetchDySubtitleTrack(sctx, tr.URL)
			cancel()
			if err != nil {
				continue
			}
			if len(cues) == 0 {
				continue
			}
			lang := sanitizeLangCode(tr.Lang)
			usedLang[lang]++
			if usedLang[lang] > 1 {
				lang = fmt.Sprintf("%s-%d", lang, usedLang[lang])
			}
			writeSRTSidecar(dst, lang, cues)
		}
	}
	if opts.SaveDanmakuSub && client.danmaku != nil && v.ID != "" && v.Duration > 0 && ctx.Err() == nil {
		dms, err := client.danmaku(v.ID, v.Duration, 0, v.Duration)
		if err != nil {
			log.Printf("douyin: danmaku fetch %s: %v", v.ID, err)
			return
		}
		if len(dms) > 0 {
			entries := make([]danmakuXMLEntry, 0, len(dms))
			for _, d := range dms {
				entries = append(entries, danmakuXMLEntry{
					At:    d.At,
					Mode:  1,
					Color: 0xFFFFFF,
					Text:  d.Text,
				})
			}
			writeDanmakuSidecars(dst, 0, entries, opts.DanmakuFormat, v.H > v.W)
		}
	}
}
