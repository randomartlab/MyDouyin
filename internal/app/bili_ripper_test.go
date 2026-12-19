package app

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

const biliTestQuery = "e=ig8euxZM2rNcNbdlhoNvNC8BqJIzNbfq&uipk=5&deadline=1700000000&os=bcache&upsig=deadbeef&uparams=e,uipk,deadline,os"

// 大陆 CDN 节点扩展 adds B站's mirrors after the hosts B站 gave, the signed
// path and query untouched, and leaves PCDN edges last.
func TestBiliMirrorURLs(t *testing.T) {
	t.Parallel()
	base := "https://cn-hk-eq-01-09.bilivideo.com/upgcxcode/12/34/1234-1-30080.m4s?" + biliTestQuery
	backup := "https://upos-sz-mirrorali.bilivideo.com/upgcxcode/12/34/1234-1-30080.m4s?" + biliTestQuery
	edge := "https://xy1x2x3x4xy.mcdn.bilivideo.cn:4483/upgcxcode/12/34/1234-1-30080.m4s?" + biliTestQuery
	got := biliMirrorURLs([]string{edge, base, backup})

	want := []string{base, backup}
	for _, h := range []string{"upos-sz-mirrorcos.bilivideo.com", "upos-sz-mirrorhw.bilivideo.com", "upos-sz-mirror08c.bilivideo.com", "upos-sz-estgoss.bilivideo.com"} {
		want = append(want, "https://"+h+"/upgcxcode/12/34/1234-1-30080.m4s?"+biliTestQuery)
	}
	want = append(want, edge)
	if !slices.Equal(got, want) {
		t.Fatalf("biliMirrorURLs =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, raw := range got {
		if u, _ := url.Parse(raw); u.RawQuery != biliTestQuery {
			t.Fatalf("%s lost its signed query", raw)
		}
	}

	for _, urls := range [][]string{
		{"https://cdn.example/4k.m4s"},
		{"http://127.0.0.1:8080/upgcxcode/1.m4s"},
		{"https://upos-sz-mirrorcos.bilivideo.com/v1/resource/1.m4s?x=1", edge},
		{edge},
	} {
		if got := biliMirrorURLs(urls); !slices.Equal(got, urls) {
			t.Errorf("biliMirrorURLs(%v) = %v, want them untouched", urls, got)
		}
	}
}

func TestBiliAccelLines(t *testing.T) {
	t.Parallel()
	got := biliAccelLines(media.DASHAccelStats{
		Conns: 5, Mbps: 42.37, Prefetched: 2,
		Nodes: []media.DASHNodeStat{
			{Host: "upos-sz-mirrorcos.bilivideo.com", Mbps: 18.04},
			{Host: "upos-sz-mirrorhw.bilivideo.com", Cooling: true},
			{Host: "upos-sz-estgoss.bilivideo.com"},
		},
	})
	want := []string{
		"5 条连接 · 3 个节点 · 42.4 Mbps",
		"已预取 2 段",
		"upos-sz-mirrorcos.bilivideo.com  18.0 Mbps",
		"upos-sz-mirrorhw.bilivideo.com  冷却中",
		"upos-sz-estgoss.bilivideo.com  测速中",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("biliAccelLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if en := english(got[0]); en != "5 connections · 3 nodes · 42.4 Mbps" {
		t.Errorf("English of %q = %q", got[0], en)
	}
}

func TestBiliAccelOffBeforeFirstVideoCacheWrite(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "videos")
	if err := saveBiliAccelPrefs(dir, biliAccelPrefs{On: false}); err != nil {
		t.Fatal(err)
	}
	if loadBiliAccelPrefs(dir).On {
		t.Fatal("a new player enabled acceleration again")
	}
}

// A video opens accelerated, with the mirrors bili-accel.json asked for;
// switching 多线程加速 off in the bar's 加速 menu saves that and opens the
// video again without the accelerator.
func TestBiliAccelSwitchReopensStream(t *testing.T) {
	t.Parallel()
	base := "https://upos-sz-mirrorcos.bilivideo.com/upgcxcode/9/9/99-1-100026.m4s?" + biliTestQuery
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 900, BVID: "BV1accel0001", CID: 9001, Title: "海外加速测试片", Duration: 3 * time.Minute}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			v := bili.Video{AID: 900, BVID: bvid, CID: 9001, Title: "海外加速测试片", Duration: 3 * time.Minute}
			return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 9001, Index: 1, Part: "正片", Duration: 3 * time.Minute}}}, nil
		},
		playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
			return bili.Playback{
				BVID: bvid, CID: cid, Quality: 80, QualityLabel: "1080P", URL: base, Duration: 3 * time.Minute,
				AcceptQualities: []bili.QualityOption{{QN: 80, Label: "高清 1080P"}},
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: 80, URLs: []string{base}, InitRange: "0-99", IndexRange: "100-199", Codecs: "avc1.640032"},
					Audio: &bili.DASHMedia{ID: 30280, URLs: []string{strings.Replace(base, "100026", "30280", 1)}, InitRange: "0-99", IndexRange: "100-199", Codecs: "mp4a.40.2"},
				},
			}, nil
		},
	}
	a, tt, opened := newBiliTestApp(t, svc)
	a.dir = t.TempDir()
	prefsPath := filepath.Join(a.dir, biliAccelFile)
	if err := os.WriteFile(prefsPath, []byte(`{"on":true,"mirrors":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	if err := tt.Click("海外加速测试片"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "accelerated stream open", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && opened.len() == 1
	})
	first := opened.at(0).opts.DASH
	if first == nil || first.Accel == nil {
		t.Fatalf("the stream opened without the accelerator: %+v", first)
	}
	if first.Video.URLs[0] != base || !slices.Contains(first.Video.URLs, strings.Replace(base, "mirrorcos", "mirrorhw", 1)) ||
		!slices.Contains(first.Audio.URLs, strings.Replace(strings.Replace(base, "100026", "30280", 1), "mirrorcos", "mirror08c", 1)) {
		t.Fatalf("mirrors not added after the given host: video %v audio %v", first.Video.URLs, first.Audio.URLs)
	}

	a.bili.player.paused = true
	tt.Frame()
	if err := tt.Click("加速"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("已预取 0 段") {
		t.Error("the 加速 menu shows no live figures")
	}
	if err := tt.Click("多线程加速"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "stream opened again", func() bool { return opened.len() == 2 && a.bili.player.pl.vp != nil })
	if second := opened.at(1).opts.DASH; second == nil || second.Accel != nil || !slices.Equal(second.Video.URLs, []string{base}) {
		t.Fatalf("with 多线程加速 off the stream opened as %+v", second)
	}
	if b, _ := os.ReadFile(prefsPath); string(b) != `{"on":false,"mirrors":true}` {
		t.Fatalf("%s = %s", biliAccelFile, b)
	}
	if loadBiliAccelPrefs(t.TempDir()) != (biliAccelPrefs{On: true}) {
		t.Error("without bili-accel.json 多线程加速 is not on by default")
	}
}
