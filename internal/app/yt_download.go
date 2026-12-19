package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"douyin/internal/dy"
	"douyin/internal/media"
	"douyin/internal/yt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type ytDownloadJob struct {
	VideoID   string
	Title     string
	Dst       string
	Video     media.SABRTrack
	Audio     media.SABRTrack
	Cover     bool
	Caption   string
	Auto      bool
	Completed bool
	Error     string

	cancel context.CancelFunc
	status string
}

type ytDownloadOptions struct {
	player    *ytPlayer
	session   *yt.WatchSession
	heights   []int
	quality   string
	cover     bool
	subtitles []string
	subtitle  string
}

func (y *ytApp) loadDownloads() {
	if y.cfg.ProfileDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(y.cfg.ProfileDir, "youtube-downloads.json"))
	if err == nil {
		var jobs []*ytDownloadJob
		if err := json.Unmarshal(raw, &jobs); err != nil {
			log.Printf("youtube: read download history: %v", err)
			return
		}
		for _, job := range jobs {
			if job != nil && yt.ExtractVideoID(job.VideoID) == job.VideoID && job.VideoID != "" && filepath.IsAbs(job.Dst) {
				y.downloads = append(y.downloads, job)
			}
		}
	}
}

func (y *ytApp) saveDownloads() error {
	if y.cfg.ProfileDir == "" {
		return nil
	}
	raw, err := json.Marshal(y.downloads)
	if err != nil {
		return err
	}
	return writeFileAtomic(y.cfg.ProfileDir, filepath.Join(y.cfg.ProfileDir, "youtube-downloads.json"), raw)
}

// ytForgetDownloads drops from 下载列表 the records drop picks, never a
// running one (#887). The files they saved stay on disk.
func (a *app) ytForgetDownloads(drop func(*ytDownloadJob) bool) {
	y := a.yt
	old := y.downloads
	y.downloads = slices.DeleteFunc(slices.Clone(old), func(j *ytDownloadJob) bool { return j.cancel == nil && drop(j) })
	if err := y.saveDownloads(); err != nil {
		y.downloads = old
		a.toast = "无法保存下载任务：" + err.Error()
	}
}

func (y *ytApp) downloading(videoID string) bool {
	return slices.ContainsFunc(y.downloads, func(job *ytDownloadJob) bool {
		return job.VideoID == videoID && job.cancel != nil
	})
}

func (a *app) ytChooseDownload(yp *ytPlayer) {
	y := a.yt
	ws := yp.session
	if y.downloading(yp.video.ID) {
		y.downloadsOpen = true
		return
	}
	if ws == nil {
		a.toast = "请等待视频加载完成"
		return
	}
	if ws.IsLive || ws.ServerABRURL == "" || len(ws.UstreamerConfig) == 0 {
		a.toast = "这个视频没有可下载的媒体流"
		return
	}
	heights := yt.AvailableHeights(ws.Formats, true)
	if len(heights) == 0 {
		a.toast = "这个视频没有可下载的画质"
		return
	}
	options := &ytDownloadOptions{player: yp, session: ws, heights: heights, subtitles: []string{"不下载字幕"}, subtitle: "不下载字幕"}
	for i, sub := range ws.Subtitles {
		label := ytFirstNonEmpty(sub.Name, sub.Lang)
		if sub.Auto {
			label += "（自动生成）"
		}
		options.subtitles = append(options.subtitles, fmt.Sprintf("%d. %s", i+1, label))
	}
	want := yp.curHeight
	if want <= 0 {
		want = 1080
	}
	best := heights[0]
	for _, h := range heights {
		if h <= want {
			best = h
			break
		}
	}
	options.quality = fmt.Sprintf("%dp", best)
	y.downloadOptions, y.downloadOptionsOpen = options, true
}

func (a *app) ytQueueDownload(o *ytDownloadOptions) {
	y := a.yt
	yp, ws := o.player, o.session
	if ws == nil || y.downloading(yp.video.ID) {
		return
	}
	i := slices.IndexFunc(o.heights, func(h int) bool { return fmt.Sprintf("%dp", h) == o.quality })
	if i < 0 {
		return
	}
	h := o.heights[i]
	wantAudio := ""
	if yp != nil {
		wantAudio = yp.wantAudioTrackID
	}
	v, audio := yt.PickFormatsWithAudio(ws.Formats, h, wantAudio, h <= 1080, true)
	if v == nil || v.Res() != h {
		a.toast = "这个视频没有可下载的画质"
		return
	}
	job := &ytDownloadJob{VideoID: ws.VideoID, Title: ytFirstNonEmpty(ws.Detail.Title, yp.video.Title, ws.VideoID), Video: ytFormatToSABR(*v), Cover: o.cover}
	if audio != nil {
		job.Audio = ytFormatToSABR(*audio)
	}
	if i := slices.Index(o.subtitles, o.subtitle) - 1; i >= 0 && i < len(ws.Subtitles) {
		job.Caption, job.Auto = ws.Subtitles[i].Lang, ws.Subtitles[i].Auto
	}
	for _, old := range y.downloads {
		if old.VideoID == job.VideoID && old.Video == job.Video && old.Audio == job.Audio &&
			old.Cover == job.Cover && old.Caption == job.Caption && old.Auto == job.Auto && !old.Completed {
			y.downloadsOpen = true
			a.ytRunDownload(old, ws)
			return
		}
	}
	dir, err := downloadsDir()
	if err != nil {
		a.toast = "下载失败：" + err.Error()
		return
	}
	name := fileName("YouTube", dy.Video{Author: ytFirstNonEmpty(ws.Detail.Author, yp.video.Author), ID: ws.VideoID})
	stem := strings.TrimSuffix(name, ".mp4") + fmt.Sprintf("-%dp", h)
	for n := 1; ; n++ {
		leaf := stem
		if n > 1 {
			leaf += fmt.Sprintf(" (%d)", n)
		}
		job.Dst = filepath.Join(dir, leaf+".mp4")
		if slices.ContainsFunc(y.downloads, func(old *ytDownloadJob) bool { return old.Dst == job.Dst }) {
			continue
		}
		_, finalErr := os.Lstat(job.Dst)
		_, partErr := os.Lstat(job.Dst + ".part")
		if finalErr == nil || partErr == nil {
			continue
		}
		if err := errors.Join(finalErr, partErr); !errors.Is(finalErr, os.ErrNotExist) || !errors.Is(partErr, os.ErrNotExist) {
			a.toast = "下载失败：" + err.Error()
			return
		}
		break
	}
	y.downloads = append(y.downloads, job)
	if err := y.saveDownloads(); err != nil {
		y.downloads = y.downloads[:len(y.downloads)-1]
		a.toast = "无法保存下载任务：" + err.Error()
		return
	}
	y.downloadsOpen = true
	a.ytRunDownload(job, ws)
}

func (a *app) ytRunDownload(job *ytDownloadJob, ws *yt.WatchSession) {
	y := a.yt
	if y == nil || y.svc == nil || job.Completed || job.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.cancel, job.status = cancel, "正在准备下载…"
	task := *job
	prep := a.prepareYTSABR
	if prep == nil {
		prep = a.ytWeb.PrepareSABR
	}
	save := a.saveYTSABR
	if save == nil {
		save = media.DownloadSABR
	}
	go func() {
		defer cancel()
		svc := y.svc
		start := time.Now()
		show := func(s string) { a.post(func() { job.status = s }) }
		err := func() error {
			file, err := os.Stat(task.Dst)
			switch {
			case err == nil && !file.Mode().IsRegular():
				return errors.New("下载目标不是文件")
			case err == nil && !task.Cover && task.Caption == "":
				return nil
			case err != nil && !errors.Is(err, os.ErrNotExist):
				return err
			}
			needVideo := err != nil
			if ws == nil {
				ws, err = svc.Watch(ctx, task.VideoID)
				if err != nil {
					return err
				}
			}
			if ws.PlayabilityErr != "" {
				return errors.New(ws.PlayabilityErr)
			}
			if needVideo {
				v := ytDownloadFormat(ws.Formats, task.Video)
				audio := ytDownloadFormat(ws.Formats, task.Audio)
				if v == nil || (task.Audio.Itag != 0 && audio == nil) {
					return errors.New("原画质已不可用，请重新选择画质下载")
				}
				solved, po, err := prep(ctx, svc, ws)
				if err != nil {
					return err
				}
				src := a.ytSABRSource(svc, ws, v, audio, solved, po, prep, func(wait time.Duration) {
					show(fmt.Sprintf("YouTube 要求等待 %.0f 秒…", wait.Seconds()))
				})
				last := -1
				if err := save(ctx, svc.MediaClient(), svc.MediaHeaders(), *src, task.Dst, func(done, total time.Duration) {
					if total > 0 {
						pct := int(done * 100 / total)
						if pct != last {
							last = pct
							show(fmt.Sprintf("下载中 %d%%", pct))
						}
					}
				}); err != nil {
					return err
				}
			}
			show("正在保存下载文件…")
			return task.saveExtras(ctx, svc, ws)
		}()
		log.Printf("youtube download: %s itag %d %v: %v", task.VideoID, task.Video.Itag, time.Since(start).Round(time.Millisecond), err)
		a.post(func() {
			job.cancel, job.status = nil, ""
			job.Completed = err == nil
			job.Error = ""
			if err != nil && !errors.Is(err, context.Canceled) {
				job.Error = err.Error()
			}
			if err := y.saveDownloads(); err != nil {
				a.toast = "无法保存下载任务：" + err.Error()
			}
		})
	}()
}

func ytDownloadFormat(formats []yt.Format, track media.SABRTrack) *yt.Format {
	for _, f := range formats {
		if track.Itag == f.Itag && track.LastModified == f.LastModified && track.Xtags == f.Xtags && track.AudioTrackID == f.AudioTrackID {
			return &f
		}
	}
	return nil
}

func (j ytDownloadJob) saveExtras(ctx context.Context, svc yt.Service, ws *yt.WatchSession) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, dir := strings.TrimSuffix(j.Dst, ".mp4"), filepath.Dir(j.Dst)
	if j.Cover {
		data, err := svc.Image(ctx, ws.Detail.Cover)
		if err != nil {
			return fmt.Errorf("封面下载：%w", err)
		}
		ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif"}[http.DetectContentType(data)]
		if ext == "" {
			return errors.New("封面返回了不支持的图片格式")
		}
		if err := writeFileAtomic(dir, base+ext, data); err != nil {
			return fmt.Errorf("封面保存：%w", err)
		}
	}
	if j.Caption == "" {
		return nil
	}
	i := slices.IndexFunc(ws.Subtitles, func(s yt.SubtitleTrack) bool { return s.Lang == j.Caption && s.Auto == j.Auto })
	if i < 0 {
		return errors.New("原字幕轨道已不可用")
	}
	cues, err := svc.FetchSubtitles(ctx, ws.Subtitles[i])
	if err != nil {
		return fmt.Errorf("字幕下载：%w", err)
	}
	if len(cues) == 0 {
		return errors.New("字幕没有内容")
	}
	var text strings.Builder
	for i, cue := range cues {
		fmt.Fprintf(&text, "%d\n%s --> %s\n%s\n\n", i+1, ytSRTTime(cue.Start), ytSRTTime(cue.End), cue.Text)
	}
	return writeFileAtomic(dir, base+".srt", []byte(text.String()))
}

func ytSRTTime(t time.Duration) string {
	ms := max(0, t.Milliseconds())
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func (a *app) ytDownloadDialogs(c *ui.Context) {
	y := a.yt
	if y == nil {
		return
	}
	w, h := c.Size()
	if o := y.downloadOptions; y.downloadOptionsOpen && o != nil {
		labels := make([]string, len(o.heights))
		for i, height := range o.heights {
			labels[i] = fmt.Sprintf("%dp", height)
		}
		ui.DialogBase(c.Key("yt-download-options"), &y.downloadOptionsOpen, func(back, panel ui.Element) {
			back.Background(ui.RGBA(0, 0, 0, 0.5))
			panel.Width(min(400, w-32)).Radius(16).Padding(20).Background(pal.popover).Gap(12).Label(tl("下载选项"))
			ui.Text(c, tl("下载选项")).FontSize(17).FontWeight(700).TextColor(pal.strong)
			ui.Text(c, tl(ytFirstNonEmpty(o.player.detail.Title, o.player.video.Title))).TextColor(pal.text).MaxLines(2)
			trSelect(c.Key("yt-download-quality"), &o.quality, labels).Label(tl("画质"))
			ui.Checkbox(c, &o.cover, tl("同时下载封面"))
			if len(o.subtitles) > 1 {
				trSelect(c.Key("yt-download-subtitle"), &o.subtitle, o.subtitles).Label(tl("字幕"))
			}
			ui.Row(c.Key("yt-download-options-actions")).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c.Key("yt-download-cancel"), tl("取消")).Clicked() {
					y.downloadOptionsOpen = false
				}
				if ui.Button(c.Key("yt-download-start"), tl("开始下载")).Clicked() {
					y.downloadOptionsOpen = false
					a.ytQueueDownload(o)
				}
			})
		})
	}
	if !y.downloadsOpen {
		return
	}
	ui.DialogBase(c.Key("yt-downloads"), &y.downloadsOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(min(660, w-32)).Height(min(540, h-32)).Radius(16).Padding(20).Gap(10).Background(pal.popover).Label(tl("下载列表"))
		ui.Row(c.Key("yt-downloads-head")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl("下载列表")).FontSize(17).FontWeight(700).TextColor(pal.strong).Grow(1)
			if slices.ContainsFunc(y.downloads, func(j *ytDownloadJob) bool { return j.cancel == nil }) &&
				ui.Button(c.Key("yt-downloads-clear"), tl("清除记录")).Tooltip(tl("清除已结束的下载记录，已下载的文件仍保留在磁盘上")).Clicked() {
				a.ytForgetDownloads(func(*ytDownloadJob) bool { return true })
			}
			if iconButton(c.Key("yt-downloads-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				y.downloadsOpen = false
			}
		})
		if len(y.downloads) == 0 {
			ui.Text(c, tl("还没有下载任务")).TextColor(pal.muted)
		}
		ui.Scroll(c.Key("yt-downloads-list")).Grow(1).MinHeight(0).Children(func() {
			for i := len(y.downloads) - 1; i >= 0; i-- {
				j := y.downloads[i]
				ui.Row(c.Key(j.Dst)).Gap(10).Padding(10, 0).AlignItems(ui.Center).Children(func() {
					ui.Column(c.Key("info")).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, tl(j.Title)).TextColor(pal.strong).SingleLine()
						ui.Text(c, tl(filepath.Base(j.Dst))).TextColor(pal.muted).FontSize(12).SingleLine()
						status := ytFirstNonEmpty(j.status, onOff(j.Completed, "已完成", "待续传"))
						if j.cancel == nil && j.Error != "" {
							status = "下载失败：" + j.Error
						}
						ui.Text(c, tl(status)).TextColor(pal.muted).FontSize(12).MaxLines(2)
					})
					if j.cancel != nil {
						if ui.Button(c.Key(j.Dst+":pause"), tl("暂停")).Clicked() {
							j.cancel()
						}
					} else if j.Completed {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if onDiskFile(j.Dst) && ui.Button(c.Key(j.Dst+":play"), tl("播放")).Clicked() {
								y.downloadsOpen = false
								a.biliPlayLocalFile(j.Dst, j.Title, "", "")
							}
							if ui.Button(c.Key(j.Dst+":reveal"), tl(revealLabel)).Clicked() {
								mygo.Shell.ShowItemInFolder(j.Dst)
							}
						})
					} else if ui.Button(c.Key(j.Dst+":resume"), tl("继续下载")).Clicked() {
						a.ytRunDownload(j, nil)
					}
					if j.cancel == nil && iconButton(c.Key(j.Dst+":forget"), iconTrash, 15, pal.muted, "删除记录").Tooltip(tl("删除这条下载记录，已下载的文件仍保留在磁盘上")).Clicked() {
						a.ytForgetDownloads(func(o *ytDownloadJob) bool { return o == j })
					}
				})
			}
		})
	})
}
