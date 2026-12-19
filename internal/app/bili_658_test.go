package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"douyin/internal/bili"
)

type biliCatalogService struct{ *stubBiliService }

func (s *biliCatalogService) PGCConditions(_ context.Context, st int) ([]bili.PGCFilterGroup, error) {
	groups := bili.DefaultPGCConditions(st)
	if st == 1 {
		groups = append(groups, bili.PGCFilterGroup{Key: "area", Label: "地区", Options: []bili.PGCFilterOption{{Label: "全部"}, {Value: "2", Label: "日本"}}})
	}
	return groups, nil
}

func (s *biliCatalogService) PGCIndexFiltered(_ context.Context, q bili.PGCIndexQuery) ([]bili.PGCSeason, bool, error) {
	title := fmt.Sprintf("分类%d/排序%s/地区%s/页%d", q.SeasonType, q.Order, q.Area, q.Page)
	return []bili.PGCSeason{{SeasonID: 1, Title: title}}, false, nil
}

func TestBiliCatalogFilters(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, &biliCatalogService{&stubBiliService{}})
	a.switchMode(modeBili)
	a.biliSelectRoot(biliRootPGC)
	waitUntil(t, a, tt, "catalog", func() bool { return tt.HasText("分类1/排序/地区/页1") && tt.HasText("更新时间") })
	if tt.HasText("连载") {
		t.Fatal("filters started expanded")
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("更新时间")
	waitUntil(t, a, tt, "sorted", func() bool { return tt.HasText("分类1/排序0/地区/页1") })
	click("筛选")
	waitUntil(t, a, tt, "filters", func() bool { return tt.HasText("连载") && tt.HasText("日本") })
	click("日本")
	waitUntil(t, a, tt, "filtered", func() bool { return tt.HasText("分类1/排序0/地区2/页1") })
	click("收起筛选")
	if tt.HasText("日本") {
		t.Fatal("region still visible after collapse")
	}
	click("国创")
	waitUntil(t, a, tt, "drop unavailable region", func() bool { return tt.HasText("分类4/排序0/地区/页1") })
	click("番剧")
	waitUntil(t, a, tt, "discard cached Japanese results", func() bool { return tt.HasText("分类1/排序0/地区/页1") })
	click("我的追番")
	if tt.HasText("更新时间") || tt.HasText("筛选") {
		t.Fatal("catalog filters leaked into follows")
	}
}

func TestBiliAudioMenuResumesVideo(t *testing.T) {
	track := func(id int, path string) bili.DASHMedia {
		return bili.DASHMedia{ID: id, URLs: []string{"https://cdn.example/" + path}, InitRange: "0-99", IndexRange: "100-199", Codecs: "mp4a.40.2"}
	}
	svc := &stubBiliService{playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
		v := track(80, "v.m4s")
		v.Codecs = "avc1.640032"
		return bili.Playback{BVID: bvid, CID: cid, Quality: 80, Duration: 3 * time.Minute, DASH: &bili.DASHStream{Video: v},
			AudioTracks:          []bili.DASHMedia{track(30280, "192.m4s"), track(30232, "132.m4s")},
			AcceptAudioQualities: []bili.QualityOption{{QN: 30280, Label: "高音质 192K"}, {QN: 30232, Label: "标准 132K"}},
		}, nil
	}}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliAudioQuality = "132k"
	a.biliOpenVideo(bili.Video{BVID: "BV1MFCgzKEcs", CID: 1, Title: "音轨测试"})
	waitUntil(t, a, tt, "default audio", func() bool { return opened.len() == 1 && !a.bili.player.loading && tt.HasText("标准 132K") })
	if got := opened.at(0).opts.DASH.Audio.URLs[0]; got != "https://cdn.example/132.m4s" {
		t.Fatal(got)
	}
	opened.at(0).setPos(37 * time.Second)
	if err := tt.Click("音质：标准 132K"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("高音质 192K"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "changed audio", func() bool { return opened.len() == 2 && !a.bili.player.loading && tt.HasText("高音质 192K") })
	p := opened.at(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.opts.DASH.Audio.URLs[0] != "https://cdn.example/192.m4s" || len(p.seeks) == 0 || p.seeks[0] != 37*time.Second || a.current().BiliAudioQuality != "132k" {
		t.Fatalf("audio %v seeks %v default %q", p.opts.DASH.Audio, p.seeks, a.biliAudioQuality)
	}
}

func TestBiliAudioSettingsPersist(t *testing.T) {
	a, tt, _ := newBiliTestApp(t, &stubBiliService{})
	a.switchMode(modeBili)
	tt.Frame()
	a.openModeSettings(modeBili)
	tt.Frame()
	before := a.current()
	if err := tt.Click("无损"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if before.equal(a.current()) || a.biliAudioQuality != "flac" {
		t.Fatal("changing the audio ceiling did not trigger saving")
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	b, _, _ := newBiliTestApp(t, &stubBiliService{})
	b.loadSettings(a.settingsFile)
	if b.biliAudioQuality != "flac" {
		t.Fatalf("reloaded %q", b.biliAudioQuality)
	}
}
