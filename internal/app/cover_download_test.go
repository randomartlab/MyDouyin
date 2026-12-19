package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gen2brain/h265/heic"

	"douyin/internal/bili"
)

func coverTestDir(t *testing.T) string {
	t.Helper()
	old := customDownloadDir()
	t.Cleanup(func() { setDownloadDir(old) })
	dir := filepath.Join(t.TempDir(), "covers")
	setDownloadDir(dir)
	return dir
}

func TestCoverDownloadFormatsAndCollisions(t *testing.T) {
	dir := coverTestDir(t)
	webp, err := hex.DecodeString("524946461c000000574542505650384c0f0000002f03c000000710e58ffe0722a2ff0100")
	if err != nil {
		t.Fatal(err)
	}
	for ext, data := range map[string][]byte{".png": pngBytes(3, 2), ".jpg": makeJPEG(4, 3), ".webp": webp} {
		path, err := saveCover("test/封面:1", data)
		if err != nil || path != filepath.Join(dir, "test_封面_1"+ext) {
			t.Fatalf("%s: %q, %v", ext, path, err)
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s: changed bytes, %v", ext, err)
		}
	}
	results := make(chan error, 6)
	for i := range cap(results) {
		go func() {
			data := pngBytes(i+10, 5)
			path, err := saveCover("test/封面:1", data)
			if err == nil {
				got, readErr := os.ReadFile(path)
				if readErr != nil || !bytes.Equal(got, data) {
					err = errors.New("missing or replaced cover")
				}
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 9 {
		t.Fatalf("files after simultaneous downloads: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "test_封面_1.png")); err != nil || !bytes.Equal(got, pngBytes(3, 2)) {
		t.Fatal("original file overwritten")
	}
	if path, err := saveCover("x"+strings.Repeat("🎬", 120), webp); err != nil || !utf8.ValidString(path) {
		t.Fatalf("long title: %q, %v", path, err)
	}
}

func TestCoverDownloadHEIC(t *testing.T) {
	coverTestDir(t)
	var raw bytes.Buffer
	if err := heic.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 64, 96)), heic.EncodeOptions{}); err != nil {
		t.Fatal(err)
	}
	path, err := saveCover("红果", raw.Bytes())
	if err != nil || filepath.Ext(path) != ".jpg" {
		t.Fatalf("HEIC conversion: %q, %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Size() != image.Pt(64, 96) {
		t.Fatalf("invalid converted JPEG: %v", err)
	}
}

func TestCoverDownloadErrors(t *testing.T) {
	dir := coverTestDir(t)
	a := &app{posted: make(chan func(), 1)}
	for _, tc := range []struct {
		data []byte
		err  error
		want string
	}{
		{nil, errors.New("HTTP 403"), "下载封面失败：HTTP 403"},
		{[]byte("<html>blocked</html>"), nil, "保存封面失败："},
		{nil, nil, "保存封面失败："},
	} {
		a.downloadCover("https://cdn.invalid/a.png", "test", "video", "1", func(string) ([]byte, error) { return tc.data, tc.err })
		select {
		case update := <-a.posted:
			update()
		case <-time.After(3 * time.Second):
			t.Fatal("no failure toast")
		}
		if !strings.HasPrefix(a.toast, tc.want) {
			t.Fatalf("toast = %q, want %q", a.toast, tc.want)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("invalid responses should not create files")
	}
	if err := os.WriteFile(dir, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := saveCover("video", makeJPEG(2, 2)); err == nil {
		t.Fatal("ignored download directory error")
	}
}

func TestCoverDownloadBiliCard(t *testing.T) {
	dir := coverTestDir(t)
	const cover = "https://i0.hdslb.com/bfs/archive/full.jpg"
	data := pngBytes(5, 4)
	a, tt, _ := newBiliTestApp(t, &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{BVID: "BV123", Title: "封面测试", Cover: cover}}, nil
		},
		fetchImageFn: func(u string) ([]byte, error) {
			if u == cover {
				return data, nil
			}
			return nil, errors.New("thumbnail")
		},
	})
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home", func() bool { return a.bili.homeList(0).loaded })
	if err := tt.RightClick("封面测试"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("下载封面"); err != nil {
		t.Fatalf("%v, menu %q", err, tt.Menu())
	}
	tt.Frame()
	path := filepath.Join(dir, "哔哩哔哩-封面测试-BV123.png")
	waitUntil(t, a, tt, "saved cover toast", func() bool { return tt.HasText("已保存封面：" + path) })
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) || a.bili.player != nil {
		t.Fatalf("did not save original independently: %v", err)
	}
}

func TestCoverDownloadPlayerMore(t *testing.T) {
	dir := coverTestDir(t)
	data := makeJPEG(6, 7)
	client, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "https://www.douyin.com/" || r.URL.Path != "/poster.png" {
			http.Error(w, "wrong image or referer", http.StatusForbidden)
			return
		}
		_, _ = w.Write(data)
	})
	p := stub("推荐", 1)
	v := &p.list[0].v
	v.ID, v.Desc, v.Poster = "42", "测试", "https://cdn.invalid/poster.png"
	a := withRoots(&app{pages: []*page{p}, c: client, posted: make(chan func(), 16)})
	tt := newTester(a)
	for _, label := range []string{"更多", "下载封面"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	path := filepath.Join(dir, "抖音-测试-42.jpg")
	waitUntil(t, a, tt, "saved poster", func() bool { return tt.HasText("已保存封面：" + path) })
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) || a.moreOpen || len(a.dl.jobs) != 0 {
		t.Fatalf("unexpected poster, open menu or video download: %v", err)
	}
}
