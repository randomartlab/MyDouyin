package app

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/rr"
)

// rrCDN serves a 人人 episode's stream and keeps the headers each request
// came with.
type rrCDN struct {
	*httptest.Server
	mu   sync.Mutex
	seen []http.Header
}

func newRRCDN(t *testing.T, h http.HandlerFunc) *rrCDN {
	t.Helper()
	c := &rrCDN{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.seen = append(c.seen, r.Header.Clone())
		c.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *rrCDN) headers() []http.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]http.Header(nil), c.seen...)
}

// rrDownloadPlayer opens drama "d1" titled title, of two episodes, playing
// the first, its downloads resolved to url(sid).
func rrDownloadPlayer(t *testing.T, title string, url func(sid string) string) (*app, *ui.Tester, *stubRRService) {
	t.Helper()
	svc := &stubRRService{
		dramaPageFn: func(_ context.Context, id, _ string, _ bool) (rr.DramaDetail, error) {
			first := rr.Playback{DramaID: id, EpisodeSID: "a", Quality: "HD", URL: "https://cdn.example/a.mp4", Duration: 45 * time.Minute}
			return rr.DramaDetail{Drama: rr.Drama{ID: id, Title: title}, InitialPlay: &first,
				Episodes: []rr.Episode{{SID: "a", EpisodeNo: 1}, {SID: "b", EpisodeNo: 2}}}, nil
		},
		resolvePlayFn: func(_ context.Context, id, sid, q string, _ bool) (rr.Playback, error) {
			return rr.Playback{DramaID: id, EpisodeSID: sid, Quality: q, URL: url(sid),
				Headers: map[string]string{"User-Agent": "rr-test-ua", "Cookie": "rr=1"}}, nil
		},
	}
	a, tt, _ := newRRTestApp(t, svc, nil)
	a.loadDyDownloads() // no history yet: names the file the list is kept in
	a.dl.gap = time.Millisecond
	a.switchMode(modeRenren)
	a.rrOpenDramaAt(rr.Drama{ID: "d1", Title: title}, "a", 1, 0)
	waitRRPost(t, a, tt, func() bool { return a.rr.player != nil && a.rr.player.pl.vp != nil })
	return a, tt, svc
}

// showRRBar brings the player bar up, as a pointer over the video does.
func showRRBar(t *testing.T, tt *ui.Tester) {
	t.Helper()
	bar, ok := tt.Find("进度")
	if !ok {
		t.Fatalf("no progress bar: %q", tt.Texts())
	}
	tt.Move(bar.X+10, bar.Y+bar.H/2)
	tt.Frame()
}

func rrWaitDownload(t *testing.T, a *app, tt *ui.Tester, sid string, cond func(j *dyDownloadJob) bool) *dyDownloadJob {
	t.Helper()
	var j *dyDownloadJob
	deadline := time.Now().Add(20 * time.Second)
	for {
		for drained := false; !drained; {
			select {
			case fn := <-a.posted:
				fn()
			default:
				drained = true
			}
		}
		tt.Frame()
		if j = a.dl.find(platformRenren, sid); j != nil && cond(j) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out; job %+v", j)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 下载这一集 on the player bar saves the episode playing, an MP4, with 人人's
// headers, to Downloads/<剧名>/<剧名> - 第1集.mp4: queued once however often
// it is pressed, lit while it saves, then saved and kept in 下载列表.
func TestRRDownloadMP4FromPlayerBar(t *testing.T) {
	downloads := t.TempDir()
	useDownloads(t, downloads)
	release := make(chan struct{})
	body := bytes.Repeat([]byte("mp4!"), 64<<10)
	cdn := newRRCDN(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/a.mp4" {
			http.NotFound(w, r)
			return
		}
		<-release
		http.ServeContent(w, r, "a.mp4", time.Time{}, bytes.NewReader(body))
	})
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	t.Cleanup(letGo) // before cdn.Close, which waits for the handler
	a, tt, svc := rrDownloadPlayer(t, `绝命:毒师/归来?`, func(sid string) string { return cdn.URL + "/" + sid + ".mp4" })
	resolvedBefore := len(svc.resolveSnapshot())

	showRRBar(t, tt)
	if err := tt.Click("下载这一集"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	j := a.dl.find(platformRenren, "a")
	if j == nil || j.cancel == nil || j.Series != "d1" || j.Title != "绝命_毒师_归来_ - 第1集" {
		t.Fatalf("pressed, the job is %+v", j)
	}
	showRRBar(t, tt)
	if err := tt.Click("这一集下载中"); err != nil {
		t.Fatalf("the button is not lit while saving: %v", err)
	}
	if !tt.HasText("已在下载列表中") || len(a.dl.jobs) != 1 {
		t.Fatalf("pressed again: %d jobs, texts %q", len(a.dl.jobs), tt.Texts())
	}
	letGo()
	j = rrWaitDownload(t, a, tt, "a", func(j *dyDownloadJob) bool { return j.cancel == nil })
	want := filepath.Join(downloads, "绝命_毒师_归来_", "绝命_毒师_归来_ - 第1集.mp4")
	if got, err := os.ReadFile(want); err != nil || !bytes.Equal(got, body) || !j.Completed || j.Dst != want || j.state() != "已完成" {
		t.Fatalf("saved %d bytes (%v), job %+v", len(got), err, j)
	}
	if es, _ := os.ReadDir(filepath.Dir(want)); len(es) != 1 {
		t.Fatalf("beside the episode: %v", es)
	}
	if len(cdn.headers()) == 0 {
		t.Fatal("the CDN was never asked")
	}
	for _, h := range cdn.headers() {
		if h.Get("Referer") != rr.DefaultWebReferer || h.Get("User-Agent") != "rr-test-ua" || h.Get("Cookie") != "rr=1" {
			t.Fatalf("the CDN was asked with %v", h)
		}
	}
	if calls := svc.resolveSnapshot()[resolvedBefore:]; len(calls) != 1 || calls[0].episodeSID != "a" || calls[0].dramaID != "d1" {
		t.Fatalf("the download resolved %+v", calls)
	}

	showRRBar(t, tt)
	if err := tt.Click("这一集已下载"); err != nil {
		t.Fatalf("saved, the button does not say so: %v", err)
	}
	if !tt.HasText("已下载过：下载/绝命_毒师_归来_/绝命_毒师_归来_ - 第1集.mp4") || len(a.dl.jobs) != 1 || len(svc.resolveSnapshot()) != resolvedBefore+1 {
		t.Fatalf("pressed once saved: %d jobs, texts %q", len(a.dl.jobs), tt.Texts())
	}

	a.dl.open = true
	tt.Frame()
	if !tt.HasText("绝命_毒师_归来_ - 第1集.mp4") || !tt.HasText("已完成") {
		t.Fatalf("下载列表 shows %q", tt.Texts())
	}
	if _, ok := tt.Access(revealLabel); !ok {
		t.Fatalf("no %s for the saved episode", revealLabel)
	}
	reloaded := &app{settingsFile: a.settingsFile}
	reloaded.loadDyDownloads()
	if rj := reloaded.dl.find(platformRenren, "a"); rj == nil || !rj.Completed || rj.Dst != want {
		t.Fatalf("download history after a restart: %+v", rj)
	}
}

// encryptHLS is AES-128-CBC with PKCS#7 padding, as an HLS segment.
func encryptHLS(t *testing.T, plain, key, iv []byte) []byte {
	t.Helper()
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	in := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(in))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, in)
	return out
}

// An HLS episode is saved as one .ts: the best variant's segments joined in
// order, the AES-128 ones decrypted, every request with 人人's headers.
func TestRRDownloadHLSJoinsSegments(t *testing.T) {
	downloads := t.TempDir()
	useDownloads(t, downloads)
	key := []byte("0123456789abcdef")
	segs := [][]byte{[]byte("seg-zero "), []byte("seg-one secret "), []byte("seg-two")}
	iv := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint64(iv[8:], 8) // the second segment's media sequence number, the playlist starting at 7
	enc := encryptHLS(t, segs[1], key, iv)
	cdn := newRRCDN(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/b/master.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=200000,RESOLUTION=640x360\nlow/index.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=1280x720\nhigh/index.m3u8\n")
		case "/b/high/index.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\n#EXT-X-MEDIA-SEQUENCE:7\n"+
				"#EXTINF:10,\n0.ts\n#EXT-X-KEY:METHOD=AES-128,URI=\"/keys/k1\"\n#EXTINF:10,\n1.ts\n#EXT-X-KEY:METHOD=NONE\n#EXTINF:5,\n2.ts\n#EXT-X-ENDLIST\n")
		case "/b/high/0.ts":
			w.Write(segs[0])
		case "/b/high/1.ts":
			w.Write(enc)
		case "/b/high/2.ts":
			w.Write(segs[2])
		case "/keys/k1":
			w.Write(key)
		default:
			http.NotFound(w, r)
		}
	})
	a, tt, _ := rrDownloadPlayer(t, "黑镜", func(sid string) string { return cdn.URL + "/" + sid + "/master.m3u8" })
	a.rrStepEpisode(1)
	waitRRPost(t, a, tt, func() bool { return a.rr.player.currentEpisodeSID() == "b" && a.rr.player.pl.vp != nil })

	a.rrDownload(a.rr.player)
	j := rrWaitDownload(t, a, tt, "b", func(j *dyDownloadJob) bool { return j.cancel == nil })
	want := filepath.Join(downloads, "黑镜", "黑镜 - 第2集.ts")
	got, err := os.ReadFile(want)
	if err != nil || string(got) != "seg-zero seg-one secret seg-two" || !j.Completed || j.Dst != want {
		t.Fatalf("saved %q (%v), job %+v", got, err, j)
	}
	for _, h := range cdn.headers() {
		if h.Get("Referer") != rr.DefaultWebReferer || h.Get("User-Agent") != "rr-test-ua" {
			t.Fatalf("the CDN was asked with %v", h)
		}
	}
	if n := len(cdn.headers()); n != 6 { // master, variant, 3 segments, key
		t.Fatalf("%d requests, want 6", n)
	}
	a.rrDownload(a.rr.player)
	if a.toast != "已下载过：下载/黑镜/黑镜 - 第2集.ts" || len(a.dl.jobs) != 1 {
		t.Fatalf("again: toast %q, %d jobs", a.toast, len(a.dl.jobs))
	}
}

// Cancelled from 下载列表, an episode leaves neither its file nor a .part,
// and comes back 已中断, to retry; an HLS one cancelled mid-way too.
func TestRRDownloadCancelLeavesNoFile(t *testing.T) {
	downloads := t.TempDir()
	useDownloads(t, downloads)
	started := make(chan struct{}, 8)
	cdn := newRRCDN(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a.mp4":
			w.Header().Set("Content-Length", "1000000")
			w.Write(bytes.Repeat([]byte("x"), 1000))
			w.(http.Flusher).Flush()
		case "/b.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:4,\ns0.ts\n#EXTINF:4,\ns1.ts\n#EXT-X-ENDLIST\n")
			return
		case "/s0.ts":
			w.Write([]byte("first"))
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	})
	a, tt, _ := rrDownloadPlayer(t, "怪奇物语", func(sid string) string {
		return cdn.URL + "/" + sid + onOff(sid == "a", ".mp4", ".m3u8")
	})
	a.rrDownload(a.rr.player)
	<-started
	rrWaitDownload(t, a, tt, "a", func(j *dyDownloadJob) bool { return strings.HasPrefix(j.status, "下载中") })
	a.dl.open = true
	tt.Frame()
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	j := rrWaitDownload(t, a, tt, "a", func(j *dyDownloadJob) bool { return j.cancel == nil })
	if j.Completed || j.Error != "" || j.state() != "已中断" {
		t.Fatalf("cancelled: %+v", j)
	}
	dir := filepath.Join(downloads, "怪奇物语")
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("left behind %v", es)
	}
	a.dl.open = false

	a.rrStepEpisode(1)
	waitRRPost(t, a, tt, func() bool { return a.rr.player.currentEpisodeSID() == "b" && a.rr.player.pl.vp != nil })
	for len(started) > 0 { // what the MP4's requests left
		<-started
	}
	a.rrDownload(a.rr.player)
	<-started
	j = a.dl.find(platformRenren, "b")
	if j == nil || j.cancel == nil {
		t.Fatalf("the HLS episode: %+v", j)
	}
	j.cancel()
	j = rrWaitDownload(t, a, tt, "b", func(j *dyDownloadJob) bool { return j.cancel == nil })
	if j.Completed || j.Error != "" {
		t.Fatalf("cancelled: %+v", j)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("left behind %v", es)
	}
}

// Episode files are named 剧名 - 第N集 without what Windows or macOS forbid;
// a drama of one episode by its title alone. A live or SAMPLE-AES playlist
// is refused, not saved half.
func TestRRDownloadNamesAndRefusals(t *testing.T) {
	for _, c := range []struct {
		title      string
		num, total int
		want       string
	}{
		{`绝命:毒师/归来?`, 2, 5, "绝命_毒师_归来_ - 第2集"},
		{"盗梦空间", 1, 1, "盗梦空间"},
		{"  ", 3, 10, "人人视频 - 第3集"},
		{"CON", 1, 2, "CON - 第1集"},
	} {
		if got := rrDownloadName(c.title, c.num, c.total); got != c.want {
			t.Errorf("rrDownloadName(%q, %d, %d) = %q, want %q", c.title, c.num, c.total, got, c.want)
		}
	}
	dir := t.TempDir()
	useDownloads(t, dir)
	if got, _ := rrEpisodeDst("剧/名", 4, 9); got != filepath.Join(dir, "剧_名", "剧_名 - 第4集.mp4") {
		t.Errorf("episode 4 goes to %s", got)
	}
	base, _ := url.Parse("https://cdn.example/v/index.m3u8")
	for body, want := range map[string]string{
		"#EXTM3U\n#EXTINF:4,\na.ts\n": "直播流不能下载",
		"#EXTM3U\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"k\"\n#EXTINF:4,\na.ts\n#EXT-X-ENDLIST\n": "不支持 SAMPLE-AES 加密的视频",
		"#EXTM3U\n#EXT-X-BYTERANGE:100@0\n#EXTINF:4,\na.ts\n#EXT-X-ENDLIST\n":                 "不支持按字节范围分段的视频",
	} {
		if _, err := hlsParseMedia([]byte(body), base); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %s", body, err, want)
		}
	}
	segs, err := hlsParseMedia([]byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4,\nseg/1.m4s\n#EXT-X-ENDLIST\n"), base)
	if err != nil || len(segs) != 1 || segs[0].init != "https://cdn.example/v/init.mp4" || segs[0].url != "https://cdn.example/v/seg/1.m4s" {
		t.Fatalf("fMP4 playlist: %+v %v", segs, err)
	}
}
