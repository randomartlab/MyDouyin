package core

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Offline downloads: a job plays its item the way the TV would, with split
// DASH and SABR tracks muxed into one fMP4 stream (PlayScope.muxed), and
// saves what the loopback proxy serves. A progressive stream or a one-init
// fMP4 playlist becomes <jobId>.mp4 (.m4a/.mp3 for sound); any other HLS
// is mirrored to <jobId>/hls/ with relative playlists.
const (
	downloadSlots        = 2
	downloadEmitStep     = 0.02
	downloadEmitInterval = 400 * time.Millisecond
	downloadInterrupted  = "下载已中断，点击重试"
)

type downloads struct {
	c     *Core
	dir   string
	ctx   context.Context // Stop cancels every job
	stop  context.CancelFunc
	slots chan struct{}
	wg    sync.WaitGroup

	mu   sync.Mutex
	jobs []*dlJob // oldest first
}

// dlJob is a download as index.json keeps it. File is the saved file or
// entry playlist relative to the downloads dir, as the app container moves
// on iOS; the item's FilePath and FileURL are made from it when read.
type dlJob struct {
	Item DownloadItem    `json:"item"`
	Req  DownloadRequest `json:"request"`
	File string          `json:"file,omitempty"`

	cancel   context.CancelFunc
	done     chan struct{} // closed when the worker returns
	emitted  time.Time
	emittedP float64
}

func openDownloads(c *Core) *downloads {
	d := &downloads{c: c, dir: filepath.Join(c.env.dataDir, "downloads"), slots: make(chan struct{}, downloadSlots)}
	d.ctx, d.stop = context.WithCancel(context.Background())
	raw, err := os.ReadFile(filepath.Join(d.dir, "index.json"))
	if err == nil {
		_ = json.Unmarshal(raw, &d.jobs)
	}
	d.jobs = slices.DeleteFunc(d.jobs, func(j *dlJob) bool { return j == nil || j.Item.JobID == "" })
	dirty := false
	for _, j := range d.jobs {
		if j.Item.Status == DownloadQueued || j.Item.Status == DownloadDownloading {
			j.Item.Status, j.Item.Error, j.Item.UpdatedAt = DownloadFailed, downloadInterrupted, nowRFC3339()
			dirty = true
		}
		if j.Item.Status != DownloadCompleted {
			_ = os.RemoveAll(filepath.Join(d.dir, j.Item.JobID))
		}
	}
	parts, _ := filepath.Glob(filepath.Join(d.dir, "*.part"))
	for _, p := range parts {
		_ = os.Remove(p)
	}
	if dirty {
		d.mu.Lock()
		d.saveLocked()
		d.mu.Unlock()
	}
	return d
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

// close cancels every job and waits for the workers.
func (d *downloads) close() {
	d.stop()
	d.wg.Wait()
}

func (d *downloads) saveLocked() {
	raw, err := json.Marshal(d.jobs)
	if err != nil {
		return
	}
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return
	}
	_ = writeFileAtomic(filepath.Join(d.dir, "index.json"), raw)
}

// viewLocked is j's item with its file's path and URL for this run: the
// core's port and token change at every start.
func (d *downloads) viewLocked(j *dlJob) DownloadItem {
	it := j.Item
	it.FilePath, it.FileURL = "", ""
	if it.Status == DownloadCompleted && j.File != "" {
		it.FilePath = filepath.Join(d.dir, filepath.FromSlash(j.File))
		q := "?token=" + url.QueryEscape(d.c.env.token)
		if it.StreamType == "hls" {
			it.FileURL = d.c.env.apiBase + "/api/v1/downloads/" + it.JobID + "/hls/" + path.Base(j.File) + q
		} else {
			it.FileURL = d.c.env.apiBase + "/api/v1/downloads/" + it.JobID + "/file" + q
		}
	}
	return it
}

func (d *downloads) jobLocked(id string) *dlJob {
	for _, j := range d.jobs {
		if j.Item.JobID == id {
			return j
		}
	}
	return nil
}

func (d *downloads) list() DownloadList {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := DownloadList{Items: make([]DownloadItem, 0, len(d.jobs))}
	for i := len(d.jobs) - 1; i >= 0; i-- { // newest first
		out.Items = append(out.Items, d.viewLocked(d.jobs[i]))
	}
	return out
}

// changedLocked saves the index and tells the screens of j.
func (d *downloads) changedLocked(j *dlJob) DownloadItem {
	j.Item.UpdatedAt = nowRFC3339()
	j.emitted, j.emittedP = time.Now(), j.Item.Progress
	d.saveLocked()
	it := d.viewLocked(j)
	d.c.env.events.Emit(EvDownloadUpdated, it)
	return it
}

func (d *downloads) add(req DownloadRequest) (DownloadItem, error) {
	req.ID = strings.TrimSpace(req.ID)
	if _, ok := d.c.parseMode(string(req.Source)); !ok || req.ID == "" {
		return DownloadItem{}, errBadRequest("缺少 source 或 id")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		r := j.Req
		if r.Source == req.Source && r.ID == req.ID && r.EpisodeID == req.EpisodeID && r.EpisodeIndex == req.EpisodeIndex &&
			(j.Item.Status == DownloadQueued || j.Item.Status == DownloadDownloading || j.Item.Status == DownloadCompleted) {
			return d.viewLocked(j), nil
		}
	}
	now := nowRFC3339()
	media := "video"
	if req.Source == ModeXimalaya {
		media = "audio"
	}
	j := &dlJob{Req: req, Item: DownloadItem{
		JobID: "dl-" + randHex(8), Source: req.Source, ID: req.ID, Title: req.Title, Subtitle: req.Subtitle,
		Author: req.Author, Cover: req.Cover, Aspect: req.Aspect, EpisodeIndex: req.EpisodeIndex,
		EpisodeID: req.EpisodeID, Quality: req.Quality, MediaType: media, Status: DownloadQueued, CreatedAt: now,
	}}
	d.jobs = append(d.jobs, j)
	d.startLocked(j)
	return d.changedLocked(j), nil
}

func (d *downloads) cancel(id string) (DownloadItem, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j := d.jobLocked(id)
	if j == nil {
		return DownloadItem{}, errNotFound("没有这个下载")
	}
	if j.Item.Status != DownloadQueued && j.Item.Status != DownloadDownloading {
		return DownloadItem{}, errBadRequest("这个下载已经结束")
	}
	j.Item.Status, j.Item.Error = DownloadCanceled, ""
	j.cancel()
	return d.changedLocked(j), nil
}

func (d *downloads) retry(id string) (DownloadItem, error) {
	retryable := func() (*dlJob, error) {
		j := d.jobLocked(id)
		if j == nil {
			return nil, errNotFound("没有这个下载")
		}
		if j.Item.Status != DownloadFailed && j.Item.Status != DownloadCanceled {
			return nil, errBadRequest("只有失败或取消的下载能重试")
		}
		return j, nil
	}
	d.mu.Lock()
	j, err := retryable()
	var done chan struct{}
	if j != nil {
		done = j.done
	}
	d.mu.Unlock()
	if err != nil {
		return DownloadItem{}, err
	}
	if done != nil {
		<-done // a canceled worker on its way out still records its end
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if j, err = retryable(); err != nil {
		return DownloadItem{}, err
	}
	j.Item.Status, j.Item.Error, j.Item.Progress, j.Item.BytesDone, j.Item.BytesTotal = DownloadQueued, "", 0, 0, 0
	d.startLocked(j)
	return d.changedLocked(j), nil
}

func (d *downloads) remove(id string) error {
	d.mu.Lock()
	j := d.jobLocked(id)
	if j == nil {
		d.mu.Unlock()
		return errNotFound("没有这个下载")
	}
	d.jobs = slices.DeleteFunc(d.jobs, func(x *dlJob) bool { return x == j })
	if j.cancel != nil {
		j.cancel()
	}
	d.saveLocked()
	done := j.done
	d.mu.Unlock()
	if done != nil {
		<-done
	}
	d.removeFiles(j)
	return nil
}

func (d *downloads) removeFiles(j *dlJob) {
	_ = os.RemoveAll(filepath.Join(d.dir, j.Item.JobID))
	_ = os.Remove(filepath.Join(d.dir, j.Item.JobID+".part"))
	if j.File != "" && !strings.Contains(j.File, "/") {
		_ = os.Remove(filepath.Join(d.dir, j.File))
	}
}

// startLocked runs j in a worker that waits for one of the slots.
func (d *downloads) startLocked(j *dlJob) {
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	j.cancel, j.done = cancel, done
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(done)
		defer cancel()
		select {
		case d.slots <- struct{}{}:
			defer func() { <-d.slots }()
		case <-ctx.Done():
			d.finish(j, dlResult{}, ctx.Err())
			return
		}
		d.mu.Lock()
		if ctx.Err() == nil {
			j.Item.Status = DownloadDownloading
			d.changedLocked(j)
		}
		d.mu.Unlock()
		res, err := d.run(ctx, j)
		d.finish(j, res, err)
	}()
}

type dlResult struct {
	file       string // relative to the downloads dir
	streamType string
	mediaType  string
}

// finish records how j's run ended, unless it was canceled or deleted
// meanwhile; a run that stopped short leaves no files.
func (d *downloads) finish(j *dlJob, res dlResult, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.jobLocked(j.Item.JobID) == nil {
		return // deleted: remove cleans up once this worker is done
	}
	switch {
	case j.Item.Status == DownloadCanceled: // the client was told so; a run that just finished goes too
		if err == nil {
			err = context.Canceled
		}
	case err == nil:
		j.File, j.Item.StreamType, j.Item.Status, j.Item.Progress = res.file, res.streamType, DownloadCompleted, 1
		if res.mediaType != "" {
			j.Item.MediaType = res.mediaType
		}
	case errors.Is(err, context.Canceled): // Stop: the next start offers a retry
		j.Item.Status, j.Item.Error = DownloadFailed, downloadInterrupted
	default:
		j.Item.Status, j.Item.Error = DownloadFailed, asError(err).Message
	}
	if err != nil {
		d.removeFiles(j)
		j.File = ""
	}
	d.changedLocked(j)
}

// progress records bytes and the share done, telling the screens at most
// every downloadEmitStep or downloadEmitInterval.
func (d *downloads) progress(j *dlJob, done, total int64, share float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if j.Item.Status != DownloadDownloading {
		return
	}
	j.Item.BytesDone, j.Item.BytesTotal, j.Item.Progress = done, total, min(max(share, 0), 1)
	if j.Item.Progress-j.emittedP >= downloadEmitStep || time.Since(j.emitted) >= downloadEmitInterval {
		j.Item.UpdatedAt = nowRFC3339()
		j.emitted, j.emittedP = time.Now(), j.Item.Progress
		d.c.env.events.Emit(EvDownloadUpdated, d.viewLocked(j))
	}
}

// run plays j's item in a scope of its own and saves its stream.
func (d *downloads) run(ctx context.Context, j *dlJob) (dlResult, error) {
	r := j.Req
	scope := newScope(d.c.env)
	scope.muxed = true
	defer scope.release()
	d.c.profileMu.RLock()
	a, err := d.c.modeLocked(r.Source)
	var s PlaySession
	if err == nil {
		s, err = a.Play(ctx, scope, PlayRequest{
			Source: r.Source, ID: r.ID, RouteID: r.RouteID, EpisodeIndex: r.EpisodeIndex, EpisodeID: r.EpisodeID,
			Quality: r.Quality, AudioQuality: r.AudioQuality, Extra: map[string]any{},
		})
	}
	d.c.profileMu.RUnlock()
	if err != nil {
		return dlResult{}, err
	}
	if s.IsLive || scope.isLive() {
		return dlResult{}, errBadRequest("直播不支持离线下载")
	}
	if s.StreamURL == "" {
		return dlResult{}, ErrUpstream(errors.New("没有可下载的地址"))
	}
	dl := &dlRun{d: d, j: j, ctx: ctx, headers: s.Headers}
	resp, err := dl.get(s.StreamURL, 0, 0)
	if err != nil {
		return dlResult{}, err
	}
	defer resp.Body.Close()
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if s.StreamType == "hls" || strings.Contains(ct, "mpegurl") || strings.HasSuffix(resp.Request.URL.Path, ".m3u8") {
		text, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return dlResult{}, err
		}
		return dl.hls(resp.Request.URL, string(text))
	}
	return dl.progressive(resp, ct)
}

// dlRun is one run of a job: its stream's headers and the bytes so far.
type dlRun struct {
	d       *downloads
	j       *dlJob
	ctx     context.Context
	headers map[string]string
	bytes   int64
}

var downloadClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: 60 * time.Second,
	IdleConnTimeout:       30 * time.Second,
}}

// get fetches u, or its n bytes from off when n > 0.
func (r *dlRun) get(u string, off, n int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	if n > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, ErrUpstream(fmt.Errorf("下载失败：HTTP %d", resp.StatusCode))
	}
	return resp, nil
}

// copy writes body to w, counting bytes; share turns the count into the
// progress to report.
func (r *dlRun) copy(w io.Writer, body io.Reader, total int64, share func(done int64) float64) error {
	buf := make([]byte, 64<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			r.bytes += int64(n)
			r.d.progress(r.j, r.bytes, total, share(r.bytes))
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (r *dlRun) progressive(resp *http.Response, ct string) (dlResult, error) {
	id := r.j.Item.JobID
	part := filepath.Join(r.d.dir, id+".part")
	if err := os.MkdirAll(r.d.dir, 0o700); err != nil {
		return dlResult{}, err
	}
	f, err := os.Create(part)
	if err != nil {
		return dlResult{}, err
	}
	total := max(resp.ContentLength, 0)
	err = r.copy(f, resp.Body, total, func(done int64) float64 {
		if total <= 0 {
			return 0
		}
		return float64(done) / float64(total)
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return dlResult{}, err
	}
	media, ext := "video", ".mp4"
	low := strings.ToLower(resp.Request.URL.Path)
	if r.j.Req.Source == ModeXimalaya || strings.HasPrefix(ct, "audio/") {
		media, ext = "audio", ".m4a"
		if strings.Contains(ct, "mpeg") || strings.HasSuffix(low, ".mp3") {
			ext = ".mp3"
		}
	}
	if err := os.Rename(part, filepath.Join(r.d.dir, id+ext)); err != nil {
		return dlResult{}, err
	}
	return dlResult{file: id + ext, streamType: "progressive", mediaType: media}, nil
}

// hlsRef is a file a playlist names: n > 0 is a byte range of it.
type hlsRef struct {
	url    string
	off, n int64
}

// hlsFile is a file to save under name.
type hlsFile struct {
	hlsRef
	name string
}

// mediaPlaylist is a media playlist rewritten to name its files locally.
type mediaPlaylist struct {
	text  string
	files []hlsFile // in playlist order, an #EXT-X-MAP before its segments
	maps  int
	keyed bool
}

func (r *dlRun) hls(base *url.URL, text string) (dlResult, error) {
	if !strings.Contains(text, "#EXT-X-STREAM-INF") {
		pl, err := parseMediaPlaylist(base, text, "s")
		if err != nil {
			return dlResult{}, err
		}
		if pl.maps == 1 && !pl.keyed {
			return r.concat(pl)
		}
		return r.mirror(map[string]mediaPlaylist{"index.m3u8": pl}, "index.m3u8", "")
	}
	m, err := parseMaster(base, text)
	if err != nil {
		return dlResult{}, err
	}
	pls := map[string]mediaPlaylist{}
	for name, u := range map[string]string{"video.m3u8": m.video, "audio.m3u8": m.audio} {
		if u == "" {
			continue
		}
		resp, err := r.get(u, 0, 0)
		if err != nil {
			return dlResult{}, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if err != nil {
			return dlResult{}, err
		}
		pl, err := parseMediaPlaylist(resp.Request.URL, string(raw), strings.TrimSuffix(name, ".m3u8")[:1])
		if err != nil {
			return dlResult{}, err
		}
		pls[name] = pl
	}
	return r.mirror(pls, "master.m3u8", m.text)
}

// concat saves a one-init fMP4 playlist as a single MP4: the init, then
// every segment.
func (r *dlRun) concat(pl mediaPlaylist) (dlResult, error) {
	id := r.j.Item.JobID
	part := filepath.Join(r.d.dir, id+".part")
	if err := os.MkdirAll(r.d.dir, 0o700); err != nil {
		return dlResult{}, err
	}
	f, err := os.Create(part)
	if err != nil {
		return dlResult{}, err
	}
	w := bufio.NewWriterSize(f, 256<<10)
	err = r.fetchAll(pl.files, func(hlsFile) (io.Writer, func() error, error) { return w, func() error { return nil }, nil })
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return dlResult{}, err
	}
	if err := os.Rename(part, filepath.Join(r.d.dir, id+".mp4")); err != nil {
		return dlResult{}, err
	}
	return dlResult{file: id + ".mp4", streamType: "progressive"}, nil
}

// mirror saves every playlist and file under <jobId>/hls, built in
// hls.part and renamed when complete.
func (r *dlRun) mirror(pls map[string]mediaPlaylist, entry, master string) (dlResult, error) {
	root := filepath.Join(r.d.dir, r.j.Item.JobID)
	tmp := filepath.Join(root, "hls.part")
	_ = os.RemoveAll(root)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return dlResult{}, err
	}
	var files []hlsFile
	for _, name := range slices.Sorted(maps.Keys(pls)) {
		files = append(files, pls[name].files...)
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(pls[name].text), 0o600); err != nil {
			return dlResult{}, err
		}
	}
	if master != "" {
		if err := os.WriteFile(filepath.Join(tmp, entry), []byte(master), 0o600); err != nil {
			return dlResult{}, err
		}
	}
	err := r.fetchAll(files, func(f hlsFile) (io.Writer, func() error, error) {
		out, err := os.Create(filepath.Join(tmp, f.name))
		if err != nil {
			return nil, nil, err
		}
		return out, out.Close, nil
	})
	if err != nil {
		return dlResult{}, err
	}
	if err := os.Rename(tmp, filepath.Join(root, "hls")); err != nil {
		return dlResult{}, err
	}
	return dlResult{file: r.j.Item.JobID + "/hls/" + entry, streamType: "hls"}, nil
}

// fetchAll saves files one after another into what open gives for each,
// the share done counted by files.
func (r *dlRun) fetchAll(files []hlsFile, open func(hlsFile) (io.Writer, func() error, error)) error {
	for i, f := range files {
		resp, err := r.get(f.url, f.off, f.n)
		if err != nil {
			return err
		}
		w, closeFn, err := open(f)
		if err == nil {
			err = r.copy(w, resp.Body, 0, func(int64) float64 { return float64(i) / float64(len(files)) })
			if cerr := closeFn(); err == nil {
				err = cerr
			}
		}
		resp.Body.Close()
		if err != nil {
			return err
		}
		r.d.progress(r.j, r.bytes, 0, float64(i+1)/float64(len(files)))
	}
	return nil
}

// parseMediaPlaylist names every file text refers to prefix_00001.ext and
// drops byte ranges, each range becoming a file of its own.
func parseMediaPlaylist(base *url.URL, text, prefix string) (mediaPlaylist, error) {
	var (
		pl      mediaPlaylist
		b       strings.Builder
		pending *hlsRef // the next segment's #EXT-X-BYTERANGE
		ends    = map[string]int64{}
	)
	if !strings.Contains(text, "#EXT-X-ENDLIST") { // a live or event stream
		return pl, errBadRequest("直播不支持离线下载")
	}
	add := func(raw string, rng *hlsRef, ext string) (string, error) {
		u, err := base.Parse(strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf("播放列表地址无效：%w", err)
		}
		ref := hlsRef{url: u.String()}
		if rng != nil {
			ref.off, ref.n = rng.off, rng.n
			if ref.off < 0 {
				ref.off = ends[ref.url]
			}
			ends[ref.url] = ref.off + ref.n
		}
		if e := path.Ext(u.Path); e != "" && len(e) <= 5 {
			ext = e
		}
		name := fmt.Sprintf("%s_%05d%s", prefix, len(pl.files)+1, ext)
		pl.files = append(pl.files, hlsFile{hlsRef: ref, name: name})
		return name, nil
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			rng := parseByteRange(strings.TrimPrefix(line, "#EXT-X-BYTERANGE:"))
			pending = &rng
			continue
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			attrs := parseAttrs(strings.TrimPrefix(line, "#EXT-X-MAP:"))
			var rng *hlsRef
			if br, ok := attrs["BYTERANGE"]; ok {
				r := parseByteRange(br)
				rng = &r
			}
			name, err := add(attrs["URI"], rng, ".mp4")
			if err != nil {
				return pl, err
			}
			pl.maps++
			line = fmt.Sprintf("#EXT-X-MAP:URI=%q", name)
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			attrs := parseAttrs(strings.TrimPrefix(line, "#EXT-X-KEY:"))
			if attrs["METHOD"] == "NONE" {
				break
			}
			pl.keyed = true
			if u := attrs["URI"]; strings.HasPrefix(u, "http") || !strings.Contains(u, "://") {
				name, err := add(u, nil, ".key")
				if err != nil {
					return pl, err
				}
				line = replaceAttr(line, "URI", name)
			}
		case strings.HasPrefix(line, "#"):
		default:
			name, err := add(line, pending, ".ts")
			if err != nil {
				return pl, err
			}
			pending, line = nil, name
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if len(pl.files) == 0 {
		return pl, ErrUpstream(errors.New("播放列表是空的"))
	}
	pl.text = b.String()
	return pl, nil
}

// parseByteRange reads "n[@o]"; off is -1 when the range follows the last.
func parseByteRange(s string) hlsRef {
	n, o, ok := strings.Cut(strings.Trim(s, `"`), "@")
	r := hlsRef{off: -1}
	r.n, _ = strconv.ParseInt(n, 10, 64)
	if ok {
		r.off, _ = strconv.ParseInt(o, 10, 64)
	}
	return r
}

// masterPlaylist is a master playlist cut to its best variant and that
// variant's audio, which it names video.m3u8 and audio.m3u8.
type masterPlaylist struct {
	text, video, audio string
}

func parseMaster(base *url.URL, text string) (masterPlaylist, error) {
	type variant struct {
		inf string
		bw  int64
		uri string
	}
	var (
		vs      []variant
		audios  []map[string]string
		head    []string
		lastInf string
	)
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			lastInf = line
		case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			if a := parseAttrs(strings.TrimPrefix(line, "#EXT-X-MEDIA:")); a["TYPE"] == "AUDIO" && a["URI"] != "" {
				a["_line"] = line
				audios = append(audios, a)
			}
		case strings.HasPrefix(line, "#EXT-X-I-FRAME-STREAM-INF"), strings.HasPrefix(line, "#EXT-X-SESSION-"):
		case strings.HasPrefix(line, "#"):
			head = append(head, line)
		case lastInf != "":
			bw, _ := strconv.ParseInt(parseAttrs(strings.TrimPrefix(lastInf, "#EXT-X-STREAM-INF:"))["BANDWIDTH"], 10, 64)
			vs = append(vs, variant{inf: lastInf, bw: bw, uri: line})
			lastInf = ""
		}
	}
	if len(vs) == 0 {
		return masterPlaylist{}, ErrUpstream(errors.New("播放列表没有可下载的画质"))
	}
	best := slices.MaxFunc(vs, func(a, b variant) int { return cmp.Compare(a.bw, b.bw) })
	resolve := func(raw string) (string, error) {
		u, err := base.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("播放列表地址无效：%w", err)
		}
		return u.String(), nil
	}
	var m masterPlaylist
	var err error
	if m.video, err = resolve(best.uri); err != nil {
		return m, err
	}
	inf := removeAttr(removeAttr(best.inf, "SUBTITLES"), "CLOSED-CAPTIONS")
	group := parseAttrs(strings.TrimPrefix(best.inf, "#EXT-X-STREAM-INF:"))["AUDIO"]
	var audio map[string]string
	for _, a := range audios {
		if a["GROUP-ID"] == group && (audio == nil || a["DEFAULT"] == "YES") {
			audio = a
		}
	}
	var b strings.Builder
	for _, h := range head {
		b.WriteString(h + "\n")
	}
	if audio != nil {
		if m.audio, err = resolve(audio["URI"]); err != nil {
			return m, err
		}
		b.WriteString(replaceAttr(audio["_line"], "URI", "audio.m3u8") + "\n")
	} else {
		inf = removeAttr(inf, "AUDIO")
	}
	b.WriteString(inf + "\nvideo.m3u8\n")
	m.text = b.String()
	return m, nil
}

// parseAttrs reads an HLS attribute list, unquoting quoted values.
func parseAttrs(s string) map[string]string {
	out := map[string]string{}
	for len(s) > 0 {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				v, rest = rest[1:], ""
			} else {
				v, rest = rest[1:end+1], rest[end+2:]
			}
		} else {
			v, rest, _ = strings.Cut(rest, ",")
			rest = "," + rest
		}
		out[strings.TrimSpace(k)] = v
		s = strings.TrimPrefix(rest, ",")
	}
	return out
}

// replaceAttr sets key's quoted value in a tag line.
func replaceAttr(line, key, val string) string {
	i := attrIndex(line, key)
	if i < 0 {
		return line
	}
	start := i + len(key) + 1
	end := attrEnd(line, start)
	return line[:start] + strconv.Quote(val) + line[end:]
}

// removeAttr drops key and its value from a tag line.
func removeAttr(line, key string) string {
	i := attrIndex(line, key)
	if i < 0 {
		return line
	}
	end := attrEnd(line, i+len(key)+1)
	if end < len(line) && line[end] == ',' {
		end++
	} else if i > 0 && line[i-1] == ',' {
		i--
	}
	return line[:i] + line[end:]
}

// attrIndex finds key= at an attribute's start (after ':' or ',').
func attrIndex(line, key string) int {
	for from := 0; ; {
		i := strings.Index(line[from:], key+"=")
		if i < 0 {
			return -1
		}
		i += from
		if i > 0 && (line[i-1] == ':' || line[i-1] == ',') {
			return i
		}
		from = i + 1
	}
}

func attrEnd(line string, start int) int {
	if start < len(line) && line[start] == '"' {
		if j := strings.IndexByte(line[start+1:], '"'); j >= 0 {
			return start + j + 2
		}
		return len(line)
	}
	if j := strings.IndexByte(line[start:], ','); j >= 0 {
		return start + j
	}
	return len(line)
}

// --- HTTP ---

func (c *Core) listDownloads(*http.Request) (any, error) { return c.downloads.list(), nil }

func (c *Core) addDownload(r *http.Request) (any, error) {
	var req DownloadRequest
	if err := decodeBody(r, &req); err != nil {
		return nil, err
	}
	return c.downloads.add(req)
}

func (c *Core) cancelDownloadJob(r *http.Request) (any, error) {
	return c.downloads.cancel(r.PathValue("jobId"))
}

func (c *Core) retryDownload(r *http.Request) (any, error) {
	return c.downloads.retry(r.PathValue("jobId"))
}

func (c *Core) deleteDownload(r *http.Request) (any, error) {
	if err := c.downloads.remove(r.PathValue("jobId")); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// completedFile is the saved file of a completed job of streamType.
func (d *downloads) completedFile(id, streamType string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j := d.jobLocked(id)
	if j == nil || j.Item.Status != DownloadCompleted || j.Item.StreamType != streamType || j.File == "" {
		return "", false
	}
	return filepath.Join(d.dir, filepath.FromSlash(j.File)), true
}

func (c *Core) downloadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := c.downloads.completedFile(r.PathValue("jobId"), "progressive")
	if !ok {
		writeError(w, errNotFound("没有这个已完成的下载"))
		return
	}
	http.ServeFile(w, r, p)
}

// downloadHLS serves a mirrored download's playlists and segments. A
// playlist fetched with ?token= gets the token on every file it names, as
// AVPlayer sends no Authorization header.
func (c *Core) downloadHLS(w http.ResponseWriter, r *http.Request) {
	entry, ok := c.downloads.completedFile(r.PathValue("jobId"), "hls")
	if !ok {
		writeError(w, errNotFound("没有这个已完成的下载"))
		return
	}
	dir := filepath.Dir(entry)
	p := filepath.Join(dir, filepath.FromSlash(path.Clean("/"+r.PathValue("path"))))
	if p == dir || !strings.HasPrefix(p, dir+string(filepath.Separator)) {
		writeError(w, errNotFound("没有这个文件"))
		return
	}
	tok := r.URL.Query().Get("token")
	if !strings.HasSuffix(p, ".m3u8") || tok == "" {
		http.ServeFile(w, r, p)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		writeError(w, errNotFound("没有这个文件"))
		return
	}
	q := "?token=" + url.QueryEscape(tok)
	var b strings.Builder
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
		case !strings.HasPrefix(line, "#"):
			line += q
		case attrIndex(line, "URI") >= 0:
			if a := parseAttrs(line[strings.IndexByte(line, ':')+1:]); !strings.Contains(a["URI"], "://") {
				line = replaceAttr(line, "URI", a["URI"]+q)
			}
		}
		b.WriteString(line + "\n")
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = io.WriteString(w, b.String())
}
