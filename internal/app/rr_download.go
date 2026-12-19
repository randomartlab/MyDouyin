package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"douyin/internal/media"
	"douyin/internal/rr"
	"github.com/egoist/mygo/ui"
)

// A 人人视频 episode saved to Downloads (#1082) is a job of 下载列表 as a
// 红果 episode is, its platform platformRenren: Downloads/<剧名>/<剧名> - 第N集.mp4.
// Its address is resolved again when it starts, as it expires. A single MP4
// goes through the loopback proxy as 红果's does; an HLS playlist has its
// segments joined into one file, .ts, or .mp4 where they are fragmented MP4.

const platformRenren = "人人"

// rrDownloadName is episode num of title as its file is named, without its
// extension: 剧名 - 第N集, or the title alone for a drama of one episode.
func rrDownloadName(title string, num, total int) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "人人视频"
	}
	if total > 1 || num > 1 {
		title = fmt.Sprintf("%s - 第%d集", title, num)
	}
	return hgFileName(title)
}

// rrEpisodeDst is where episode num of a drama of total goes: a folder of
// the drama's title in Downloads, the episode's file in it.
func rrEpisodeDst(title string, num, total int) (string, error) {
	dir, err := downloadsDir()
	if err != nil {
		return "", err
	}
	folder := strings.TrimSpace(title)
	if folder == "" {
		folder = "人人视频"
	}
	return filepath.Join(dir, hgFileName(folder), rrDownloadName(title, num, total)+".mp4"), nil
}

// rrSavedFile is the episode at dst on disk already, as .mp4 or, from an
// HLS stream of TS segments, .ts: its path, "" when neither is.
func rrSavedFile(dst string) string {
	for _, p := range []string{dst, strings.TrimSuffix(dst, filepath.Ext(dst)) + ".ts"} {
		if onDiskFile(p) {
			return p
		}
	}
	return ""
}

// rrDownloadJob is the job of episode epSID, and whether it waits or saves.
func (a *app) rrDownloadJob(epSID string) (*dyDownloadJob, bool) {
	j := a.dl.find(platformRenren, epSID)
	return j, j != nil && (j.cancel != nil || j.queued)
}

// rrDownload is 下载这一集 of the 人人 player: the episode playing saved to
// Downloads at the definition it plays in, a toast telling how far it is.
// One saving or saved already is not queued again.
func (a *app) rrDownload(rp *rrPlayer) {
	r := a.rr
	if r == nil || r.svc == nil || rp == nil || rp.playingTrailer {
		return
	}
	epSID := rp.currentEpisodeSID()
	dramaID := strings.TrimSpace(rp.drama.ID)
	if epSID == "" || dramaID == "" {
		a.indicate("这一集还没加载好", "")
		return
	}
	if _, saving := a.rrDownloadJob(epSID); saving {
		a.toast = "已在下载列表中"
		return
	}
	title := rrFirstNonEmpty(rp.drama.Title, rp.detail.Drama.Title)
	num := max(rp.currentEpisodeNo(), 1)
	dst, err := rrEpisodeDst(title, num, len(rp.detail.Episodes))
	if err != nil {
		a.toast = "下载失败：" + err.Error()
		return
	}
	if saved := rrSavedFile(dst); saved != "" {
		a.toast = "已下载过：" + hgShownPath(saved)
		return
	}
	a.dl.jobs = slices.DeleteFunc(a.dl.jobs, func(j *dyDownloadJob) bool { return j.Platform == platformRenren && j.ID == epSID })
	j := &dyDownloadJob{
		Platform: platformRenren,
		ID:       epSID,
		Series:   dramaID,
		Author:   title,
		Title:    rrDownloadName(title, num, len(rp.detail.Episodes)),
		Dst:      dst,
		CoverURL: rrFirstNonEmpty(rp.drama.CoverURL, rp.detail.Drama.CoverURL),
		CoverDst: filepath.Join(filepath.Dir(dst), "poster.jpg"),
		quality:  rrFirstNonEmpty(rp.wantQuality, rp.pb.Quality),
		toasts:   true,
	}
	a.dl.jobs = append(a.dl.jobs, j)
	a.runDownload(j)
}

// rrDownloadButton is the player bar's 下载这一集: lit while it saves, and
// telling so once saved.
func (a *app) rrDownloadButton(c *ui.Context, rp *rrPlayer) {
	j, saving := a.rrDownloadJob(rp.currentEpisodeSID())
	done := !saving && j != nil && j.Completed && rrSavedFile(j.Dst) != ""
	label := "下载这一集"
	switch {
	case saving:
		label = "这一集下载中"
	case done:
		label = "这一集已下载"
	}
	btn := iconButton(c.Key("rr-download"), iconDownload, 16, onOff(saving || done, vid.accent, white), label)
	btn.ContextMenu(func(m *ui.Menu) {
		if m.Item(tl("打开下载列表")).Chosen() {
			a.dl.open = true
		}
	})
	if btn.Clicked() {
		a.rrDownload(rp)
	}
}

// rrRunDownload starts j, a 人人 episode: its address resolved again, then
// the stream saved, the backup CDN tried once where the first fails.
func (a *app) rrRunDownload(j *dyDownloadJob) {
	if j.cancel != nil {
		return
	}
	var svc rr.Service
	if a.rr != nil {
		svc = a.rr.svc
	}
	expose := a.exposeStream
	if expose == nil {
		expose = media.ExposeProxy
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel, j.queued, j.status, j.Completed, j.Error = cancel, false, "正在解析播放地址…", false, ""
	epSID, dramaID, dst, quality, toasts := j.ID, j.Series, j.Dst, j.quality, j.toasts
	coverURL, coverDst := j.CoverURL, j.CoverDst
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
		saved, err := rrSaveEpisode(ctx, svc, expose, dramaID, epSID, quality, dst, show)
		if err == nil && ctx.Err() == nil {
			rrSaveEpisodeSidecars(ctx, svc, epSID, saved, coverURL, coverDst, sidecarOpts)
		}
		cancelled := err != nil && ctx.Err() != nil
		if err != nil && !cancelled {
			log.Printf("renren: download %s/%s: %v", dramaID, epSID, err)
		}
		a.post(func() {
			j.cancel, j.status = nil, ""
			j.Completed = err == nil
			if err == nil {
				j.Dst = saved
			} else if !cancelled {
				j.Error = err.Error()
			}
			if toasts {
				said := "已存到 下载/" + filepath.Base(filepath.Dir(j.Dst)) + "/" + filepath.Base(j.Dst)
				switch {
				case cancelled:
					said = "已取消下载"
				case err != nil:
					said = "下载失败：" + err.Error()
				}
				a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(said)})
			}
			a.persistDownloads()
			a.pumpBatch()
		})
	}()
}

// rrSaveEpisode saves episode epSID of drama dramaID to dst as the player
// gets it, and says where it went: dst, or beside it as .ts for an HLS
// stream of TS segments.
func rrSaveEpisode(ctx context.Context, svc rr.Service, expose func(context.Context, string, media.StreamOptions, bool) (string, func(), error), dramaID, epSID, quality, dst string, show func(string)) (string, error) {
	if svc == nil {
		return "", errors.New("人人视频还没准备好，切到人人视频后再重试")
	}
	var err error
	for _, backup := range []bool{false, true} {
		var pb rr.Playback
		rctx, rcancel := context.WithTimeout(ctx, rrRequestTimeout)
		pb, err = svc.ResolvePlay(rctx, dramaID, epSID, quality, backup)
		rcancel()
		switch {
		case err != nil:
		case pb.PlayRestricted > 1:
			return "", rr.ErrPlayRestricted
		case pb.FiveMinutePreview:
			return "", errors.New("这一集只能试看，登录有权限的账号后再下载")
		case strings.TrimSpace(pb.URL) == "":
			err = errors.New("未返回可下载的视频地址")
		default:
			var saved string
			saved, err = rrSaveStream(ctx, svc, expose, pb, dst, show)
			if err == nil {
				return saved, nil
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !backup {
			show("主线路失败，正在切换备用 CDN 重试…")
		}
	}
	return "", err
}

// rrSaveStream saves pb's stream, with the headers 人人's CDN asks for.
func rrSaveStream(ctx context.Context, svc rr.Service, expose func(context.Context, string, media.StreamOptions, bool) (string, func(), error), pb rr.Playback, dst string, show func(string)) (string, error) {
	headers := rrPlayerMergeHeaders(svc.MediaHeaders(), pb.Headers)
	client := svc.MediaClient()
	if client == nil {
		client = http.DefaultClient
	}
	if isHLSURL(pb.URL) {
		return saveHLS(ctx, client, headers, pb.URL, dst, show)
	}
	u, release, err := expose(ctx, pb.URL, media.StreamOptions{Headers: headers, Client: svc.MediaClient()}, true)
	if err != nil {
		return "", err
	}
	shown := ""
	err = saveStream(ctx, u, dst, func(done, total int64) {
		if title := downloadProgress(done, total); title != shown {
			shown = title
			show(title)
		}
	})
	release()
	if err != nil {
		return "", err
	}
	// An address without .m3u8 may still serve a playlist: saved, it would
	// be a text file named .mp4, so it is fetched again as the playlist it is.
	if isPlaylistFile(dst) {
		os.Remove(dst)
		return saveHLS(ctx, client, headers, pb.URL, dst, show)
	}
	return dst, nil
}

// rrSaveEpisodeSidecars saves, as 设置 asks, the drama's poster.jpg and the
// episode's bullet comments beside a saved episode. Best-effort.
func rrSaveEpisodeSidecars(ctx context.Context, svc rr.Service, epSID, dst, coverURL, coverDst string, opts downloadSidecarOpts) {
	if svc == nil || ctx.Err() != nil {
		return
	}
	if opts.SaveCover && coverURL != "" && !onDiskFile(coverDst) {
		saveCoverSidecar(ctx, coverDst, coverURL, svc.Image)
	}
	if !opts.SaveDanmakuSub || ctx.Err() != nil {
		return
	}
	rctx, rcancel := context.WithTimeout(ctx, rrRequestTimeout)
	items, err := svc.Danmaku(rctx, epSID, false)
	rcancel()
	if err != nil {
		log.Printf("renren: danmaku sidecar %s: %v", epSID, err)
		return
	}
	entries := make([]danmakuXMLEntry, 0, len(items))
	for _, d := range rrPlayerNormalizeDanmaku(items) {
		entries = append(entries, danmakuXMLEntry{At: d.At, Mode: max(d.Mode, 1), Color: d.Color, ID: d.ID, Text: d.Text})
	}
	writeDanmakuSidecars(dst, 0, entries, opts.DanmakuFormat, false)
}

// isHLSURL reports whether u names an HLS playlist.
func isHLSURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && strings.HasSuffix(strings.ToLower(p.Path), ".m3u8")
}

// isPlaylistFile reports whether the file at p is an HLS playlist.
func isPlaylistFile(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	return bytes.HasPrefix(bytes.TrimLeft(head[:n], "\uFEFF \r\n\t"), []byte("#EXTM3U"))
}

// hlsMaxPlaylist bounds a playlist read, hlsMaxDepth the master playlists
// followed to a media one.
const (
	hlsMaxPlaylist = 8 << 20
	hlsMaxDepth    = 3
)

// hlsSegment is one segment of a media playlist, with the key it is
// encrypted under, if any.
type hlsSegment struct {
	url  string
	key  string // AES-128 key URI, "" for clear
	iv   []byte // nil: the segment's media sequence number
	seq  int64
	init string // its EXT-X-MAP, "" for TS
}

// saveHLS saves the HLS VOD at u to dst: the media playlist's segments (of
// the highest-bandwidth variant of a master playlist), decrypted where
// AES-128, joined in order through a .part file. TS segments go to dst as
// .ts; fragmented MP4 ones, after their init section, to dst. It says the
// file it wrote.
func saveHLS(ctx context.Context, client *http.Client, headers map[string]string, u, dst string, show func(string)) (string, error) {
	segs, err := hlsMediaSegments(ctx, client, headers, u)
	if err != nil {
		return "", err
	}
	if len(segs) == 0 {
		return "", errors.New("播放列表里没有视频分片")
	}
	if segs[0].init == "" {
		dst = strings.TrimSuffix(dst, filepath.Ext(dst)) + ".ts"
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		f.Close()
		os.Remove(part)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	keys := map[string][]byte{}
	lastInit := ""
	for i, s := range segs {
		if s.init != "" && s.init != lastInit {
			body, err := hlsFetch(ctx, client, headers, s.init, 0)
			if err != nil {
				return fail(fmt.Errorf("初始化分片：%w", err))
			}
			if _, err := f.Write(body); err != nil {
				return fail(err)
			}
			lastInit = s.init
		}
		body, err := hlsFetch(ctx, client, headers, s.url, 0)
		if err != nil {
			return fail(fmt.Errorf("第 %d/%d 个分片：%w", i+1, len(segs), err))
		}
		if s.key != "" {
			key, ok := keys[s.key]
			if !ok {
				if key, err = hlsFetch(ctx, client, headers, s.key, 64); err != nil {
					return fail(fmt.Errorf("解密密钥：%w", err))
				}
				keys[s.key] = key
			}
			if body, err = hlsDecrypt(body, key, s.iv, s.seq); err != nil {
				return fail(fmt.Errorf("第 %d/%d 个分片：%w", i+1, len(segs), err))
			}
		}
		if _, err := f.Write(body); err != nil {
			return fail(err)
		}
		show(fmt.Sprintf("下载中 %d%%（%d/%d 段）", (i+1)*100/len(segs), i+1, len(segs)))
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return "", err
	}
	if err := os.Rename(part, dst); err != nil {
		os.Remove(part)
		return "", err
	}
	return dst, nil
}

// hlsMediaSegments reads the playlist at u, following a master playlist to
// its highest-bandwidth variant, into its segments.
func hlsMediaSegments(ctx context.Context, client *http.Client, headers map[string]string, u string) ([]hlsSegment, error) {
	for range hlsMaxDepth {
		body, err := hlsFetch(ctx, client, headers, u, hlsMaxPlaylist)
		if err != nil {
			return nil, fmt.Errorf("播放列表：%w", err)
		}
		if !bytes.HasPrefix(bytes.TrimLeft(body, "\uFEFF \r\n\t"), []byte("#EXTM3U")) {
			return nil, errors.New("播放地址返回的不是 HLS 播放列表")
		}
		base, err := url.Parse(u)
		if err != nil {
			return nil, err
		}
		if variant := hlsBestVariant(body, base); variant != "" {
			u = variant
			continue
		}
		return hlsParseMedia(body, base)
	}
	return nil, errors.New("播放列表嵌套过深")
}

// hlsBestVariant is the URL of a master playlist's highest-bandwidth
// variant, "" for a media playlist.
func hlsBestVariant(body []byte, base *url.URL) string {
	best, bestBW := "", int64(-1)
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64<<10), hlsMaxPlaylist)
	bw := int64(-1)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			bw, _ = strconv.ParseInt(hlsAttrs(line)["BANDWIDTH"], 10, 64)
		case line == "" || strings.HasPrefix(line, "#"):
		case bw >= 0:
			if bw > bestBW {
				best, bestBW = hlsResolve(base, line), bw
			}
			bw = -1
		}
	}
	return best
}

// hlsParseMedia reads a media playlist's segments, refusing what cannot be
// saved as one file: a live playlist, byte ranges, or encryption other
// than AES-128.
func hlsParseMedia(body []byte, base *url.URL) ([]hlsSegment, error) {
	var (
		segs   []hlsSegment
		seq    int64
		key    string
		iv     []byte
		init   string
		ended  bool
		sc     = bufio.NewScanner(bytes.NewReader(body))
		inSegs bool
	)
	sc.Buffer(make([]byte, 64<<10), hlsMaxPlaylist)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:") && !inSegs:
			seq, _ = strconv.ParseInt(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 64)
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			attrs := hlsAttrs(line)
			switch method := strings.ToUpper(attrs["METHOD"]); method {
			case "NONE":
				key, iv = "", nil
			case "AES-128":
				if attrs["URI"] == "" {
					return nil, errors.New("加密分片缺少密钥地址")
				}
				key, iv = hlsResolve(base, attrs["URI"]), nil
				if s := attrs["IV"]; s != "" {
					b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"))
					if err != nil || len(b) != aes.BlockSize {
						return nil, fmt.Errorf("加密分片的 IV 无效：%s", s)
					}
					iv = b
				}
			default:
				return nil, fmt.Errorf("不支持 %s 加密的视频", method)
			}
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			attrs := hlsAttrs(line)
			if attrs["BYTERANGE"] != "" {
				return nil, errors.New("不支持按字节范围分段的视频")
			}
			init = hlsResolve(base, attrs["URI"])
		case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			return nil, errors.New("不支持按字节范围分段的视频")
		case line == "#EXT-X-ENDLIST":
			ended = true
		case strings.HasPrefix(line, "#"):
		default:
			inSegs = true
			segs = append(segs, hlsSegment{url: hlsResolve(base, line), key: key, iv: iv, seq: seq, init: init})
			seq++
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !ended {
		return nil, errors.New("直播流不能下载")
	}
	return segs, nil
}

// hlsAttrs is the attribute list of a playlist tag.
func hlsAttrs(line string) map[string]string {
	_, list, _ := strings.Cut(line, ":")
	out := map[string]string{}
	for list != "" {
		name, rest, ok := strings.Cut(list, "=")
		if !ok {
			break
		}
		var val string
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				val, rest = rest[1:], ""
			} else {
				val, rest = rest[1:1+end], rest[2+end:]
			}
			rest = strings.TrimPrefix(rest, ",")
		} else {
			val, rest, _ = strings.Cut(rest, ",")
		}
		out[strings.ToUpper(strings.TrimSpace(name))] = val
		list = rest
	}
	return out
}

func hlsResolve(base *url.URL, ref string) string {
	r, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	return base.ResolveReference(r).String()
}

// hlsFetch GETs u with headers, the body at most limit bytes when limit > 0.
func hlsFetch(ctx context.Context, client *http.Client, headers map[string]string, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body io.Reader = resp.Body
	if limit > 0 {
		body = io.LimitReader(resp.Body, limit+1)
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if limit > 0 && int64(len(b)) > limit {
		return nil, errors.New("响应过大")
	}
	if resp.ContentLength > 0 && int64(len(b)) != resp.ContentLength {
		return nil, fmt.Errorf("只收到 %d / %d 字节: %w", len(b), resp.ContentLength, io.ErrUnexpectedEOF)
	}
	return b, nil
}

// hlsDecrypt undoes a segment's AES-128-CBC with PKCS#7 padding, its IV the
// playlist's or else its media sequence number.
func hlsDecrypt(body, key, iv []byte, seq int64) ([]byte, error) {
	if len(key) != aes.BlockSize {
		return nil, fmt.Errorf("密钥长度 %d 字节，应为 16", len(key))
	}
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return nil, errors.New("加密分片长度不是 16 的倍数")
	}
	if iv == nil {
		iv = make([]byte, aes.BlockSize)
		binary.BigEndian.PutUint64(iv[8:], uint64(seq))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, body)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errors.New("解密失败：填充无效")
	}
	return out[:len(out)-pad], nil
}
