package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// cctvFixtureServer mirrors the layout plugin.ts uses when host.config().baseUrl
// is overridden:
//
//	EPG:     /epg/getEpgInfoByChannelNew?c=<slugs>&serviceId=tvcctv&d=yyyymmdd
//	master:  /cdn/<cdnid>/ldncctvwbcd/cdrmld<slug>_1/index.m3u8
//	variant: /cdn/<cdnid>/ldncctvwbcd/cdrmld<slug>_1_<q>.m3u8
//	audio:   /cdn/audio/<slug>_2.m3u8
//	poster:  /cdn/pic/<slug>_2.png
//
// cctv6 simulates a flaky primary CDN: its txy master returns an empty body
// while ks/ali serve valid playlists, proving CDN failover.
func cctvFixtureServer(t *testing.T, epgBroken *atomic.Bool) *httptest.Server {
	t.Helper()

	epgEntry := func(slug, liveTitle string) map[string]any {
		now := time.Now().Unix()
		return map[string]any{
			"isLive":      liveTitle,
			"liveSt":      now - 1800,
			"channelName": liveTitle,
			"lvUrl":       "https://tv.cctv.com/live/" + slug,
			"vip_flag":    0,
			"list": []map[string]any{
				{
					"title":     liveTitle,
					"startTime": now - 1800,
					"endTime":   now + 1800,
					"showTime":  "12:00",
					"length":    3600,
				},
				{
					"title":     "下一节目-" + slug,
					"startTime": now + 1800,
					"endTime":   now + 5400,
					"showTime":  "13:00",
					"length":    3600,
				},
			},
		}
	}

	writeMaster := func(w http.ResponseWriter, cdnid, slug string, variants [][2]string) {
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
		for _, v := range variants {
			fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%s,RESOLUTION=%s\n", v[0], v[1])
			fmt.Fprintf(&b, "/cdn/%s/ldncctvwbcd/cdrmld%s_1_%s.m3u8\n", cdnid, slug, qualitySuffix(v[1]))
		}
		w.Header().Set("Content-Type", "application/x-mpegURL")
		_, _ = w.Write([]byte(b.String()))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/epg/getEpgInfoByChannelNew":
			if epgBroken != nil && epgBroken.Load() {
				http.Error(w, "upstream boom", http.StatusInternalServerError)
				return
			}
			if r.URL.Query().Get("serviceId") != "tvcctv" {
				t.Errorf("epg missing serviceId=tvcctv: %s", r.URL.RawQuery)
			}
			data := map[string]any{}
			for _, slug := range strings.Split(r.URL.Query().Get("c"), ",") {
				switch slug {
				case "cctv13":
					data[slug] = epgEntry(slug, "新闻30分")
				case "cctv1":
					data[slug] = epgEntry(slug, "秘境之眼-2026-314")
				case "cctv5":
					data[slug] = epgEntry(slug, "体育新闻")
				default:
					if strings.HasPrefix(slug, "cctv") {
						data[slug] = epgEntry(slug, "测试节目-"+slug)
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return

		case strings.HasPrefix(path, "/cdn/audio/"):
			// 伴音 only exists for cctv1 and cctv13 in this fixture.
			if path == "/cdn/audio/cctv1_2.m3u8" || path == "/cdn/audio/cctv13_2.m3u8" {
				w.Header().Set("Content-Type", "application/x-mpegURL")
				_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.005,\nseg.ts\n"))
				return
			}
			http.NotFound(w, r)
			return

		case strings.HasPrefix(path, "/cdn/pic/"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG())
			return

		case strings.HasPrefix(path, "/cdn/"):
			rest := strings.TrimPrefix(path, "/cdn/")
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) != 2 {
				http.NotFound(w, r)
				return
			}
			cdnid := parts[0]
			file := strings.TrimPrefix(parts[1], "ldncctvwbcd/cdrmld")
			// Variant media playlists: cdrmld<slug>_1_<q>.m3u8
			if strings.HasSuffix(file, ".m3u8") && !strings.HasSuffix(file, "_1/index.m3u8") {
				w.Header().Set("Content-Type", "application/x-mpegURL")
				_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.0,\nseg0.ts\n"))
				return
			}
			if !strings.HasSuffix(file, "_1/index.m3u8") {
				http.NotFound(w, r)
				return
			}
			slug := strings.TrimSuffix(file, "_1/index.m3u8")
			full := [][2]string{
				{"1800000", "1280x720"},
				{"1350000", "1024x576"},
				{"900000", "854x480"},
				{"600000", "640x360"},
			}
			short := [][2]string{
				{"1800000", "1280x720"},
				{"900000", "854x480"},
			}
			switch slug {
			case "cctv1", "cctv13":
				writeMaster(w, cdnid, slug, full)
			case "cctv5":
				writeMaster(w, cdnid, slug, short)
			case "cctv6":
				if cdnid == "txy" {
					// Flaky primary CDN: HTTP 200 with an empty body.
					w.Header().Set("Content-Type", "application/x-mpegURL")
					return
				}
				writeMaster(w, cdnid, slug, short)
			default:
				writeMaster(w, cdnid, slug, short)
			}
			return

		default:
			http.NotFound(w, r)
		}
	}))
	return srv
}

func qualitySuffix(res string) string {
	switch res {
	case "1280x720":
		return "td"
	case "1024x576":
		return "ud"
	case "854x480":
		return "hd"
	default:
		return "md"
	}
}

func tinyPNG() []byte {
	// 1x1 transparent PNG.
	return []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4, 0x89, 0x00, 0x00, 0x00,
		0x0A, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00, 0x00, 0x00, 0x00, 0x49,
		0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
	}
}

func installCCTVPlugin(t *testing.T) (*Registry, Bundle) {
	t.Helper()
	reg, err := NewRegistry(RegistryOptions{
		PluginsDir: filepath.Join(t.TempDir(), "plugins"),
		ProfileDir: filepath.Join(t.TempDir(), "profile"),
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	bundle, ok := BuiltinBundle("cctv")
	if !ok {
		reg.Close()
		t.Fatal("BuiltinBundle(cctv) returned false")
	}
	// CCTV is a market seed bundle, not pre-mounted before install.
	if _, exists := reg.Manifest("cctv"); exists {
		reg.Close()
		t.Fatal("cctv should not be auto-mounted before install")
	}
	if _, err := reg.Install(bundle); err != nil {
		reg.Close()
		t.Fatalf("Install(cctv): %v", err)
	}
	return reg, bundle
}

func TestCCTVPluginSeedInstallBrowseAndResolve(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// 1. SeedMarketItems exposes the official cctv card with a decodable 128px PNG icon.
	var foundSeed *MarketItem
	for _, it := range SeedMarketItems() {
		if it.ID == "cctv" {
			cp := it
			foundSeed = &cp
			break
		}
	}
	if foundSeed == nil {
		t.Fatal("SeedMarketItems missing official cctv plugin")
	}
	if foundSeed.Group != GroupLiveHub || !foundSeed.Official || len(foundSeed.IconPNG) == 0 {
		t.Fatalf("unexpected cctv SeedMarketItem: %+v", *foundSeed)
	}
	img, _, err := image.Decode(bytes.NewReader(foundSeed.IconPNG))
	if err != nil {
		t.Fatalf("cctv icon PNG does not decode: %v", err)
	}
	if got := img.Bounds().Dx(); got != 128 || img.Bounds().Dy() != 128 {
		t.Fatalf("cctv icon size = %dx%d, want 128x128", got, img.Bounds().Dy())
	}

	srv := cctvFixtureServer(t, nil)
	defer srv.Close()

	reg, _ := installCCTVPlugin(t)
	defer reg.Close()

	m, ok := reg.Manifest("cctv")
	if !ok {
		t.Fatal("cctv manifest missing after install")
	}
	if m.ID != "cctv" || m.EffectiveGroup() != GroupLiveHub || !m.MatchesAlias("央视") || !m.MatchesAlias("cctv") {
		t.Fatalf("unexpected installed cctv manifest: %+v", m)
	}

	// 2. MatchOpen: live URLs and bare slugs.
	if itemID, _, _, matched := m.MatchOpen("https://tv.cctv.com/live/cctv13/"); !matched || itemID != "cctv13" {
		t.Fatalf("MatchOpen cctv13 URL = (%q, %v)", itemID, matched)
	}
	if itemID, _, _, matched := m.MatchOpen("https://tv.cctv.com/live/cctv5plus/"); !matched || itemID != "cctv5plus" {
		t.Fatalf("MatchOpen cctv5plus URL = (%q, %v)", itemID, matched)
	}
	if itemID, _, _, matched := m.MatchOpen("cctv1"); !matched || itemID != "cctv1" {
		t.Fatalf("MatchOpen bare cctv1 = (%q, %v)", itemID, matched)
	}

	inst, err := reg.NewInstance("cctv", RuntimeConfig{BaseURL: srv.URL, Direct: true})
	if err != nil {
		t.Fatalf("NewInstance(cctv): %v", err)
	}
	defer inst.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 4. HomeFeed shelves carry live EPG remarks on playable tv_live cards.
	hf, err := inst.HomeFeed(ctx, "")
	if err != nil {
		t.Fatalf("HomeFeed: %v", err)
	}
	if len(hf.Sections) == 0 {
		t.Fatal("HomeFeed returned no sections")
	}
	totalCards := 0
	sawLiveRemark := false
	for _, sec := range hf.Sections {
		for _, c := range sec.Cards {
			totalCards++
			if !c.Playable {
				t.Fatalf("card %s not playable", c.ID)
			}
			if c.ContentKind != "tv_live" {
				t.Fatalf("card %s content_kind = %q, want tv_live", c.ID, c.ContentKind)
			}
			if strings.Contains(c.Remarks, "正在播出") {
				sawLiveRemark = true
			}
		}
	}
	if totalCards < 15 {
		t.Fatalf("HomeFeed only %d cards, want near-full channel roster", totalCards)
	}
	if !sawLiveRemark {
		t.Fatal("no HomeFeed card carries 正在播出 remark from fixture EPG")
	}

	// 5a. Category filter narrows the catalog grid.
	bp, err := inst.BrowseCatalog(ctx, BrowseQuery{Kind: "all", Filters: map[string]string{"category": "sports"}, Page: 1, Limit: 24})
	if err != nil {
		t.Fatalf("BrowseCatalog(sports): %v", err)
	}
	if len(bp.Cards) == 0 {
		t.Fatal("BrowseCatalog(sports) returned no cards")
	}
	for _, c := range bp.Cards {
		if c.ID != "cctv5" && c.ID != "cctv5plus" && c.ID != "cctv16" {
			t.Fatalf("sports filter leaked non-sports channel %s", c.ID)
		}
	}

	// 5b. Program-name search: 新闻30分 is cctv13's current program in the fixture.
	bpNews, err := inst.BrowseCatalog(ctx, BrowseQuery{Query: "新闻30分", Page: 1, Limit: 10})
	if err != nil {
		t.Fatalf("BrowseCatalog(新闻30分): %v", err)
	}
	if len(bpNews.Cards) == 0 || bpNews.Cards[0].ID != "cctv13" {
		t.Fatalf("BrowseCatalog(新闻30分) = %+v, want cctv13 first", bpNews.Cards)
	}

	// 5c. Channel-number search finds CCTV-5.
	bp5, err := inst.BrowseCatalog(ctx, BrowseQuery{Query: "cctv5", Page: 1, Limit: 10})
	if err != nil {
		t.Fatalf("BrowseCatalog(cctv5): %v", err)
	}
	found5 := false
	for _, c := range bp5.Cards {
		if c.ID == "cctv5" {
			found5 = true
		}
	}
	if !found5 {
		t.Fatalf("BrowseCatalog(cctv5) missing cctv5: %+v", bp5.Cards)
	}

	// 6. Suggest: defaults on empty, playable matches on prefix.
	defSug, err := inst.Suggest(ctx, "")
	if err != nil || len(defSug) == 0 {
		t.Fatalf("Suggest('') = %v, %v", defSug, err)
	}
	spoSug, err := inst.Suggest(ctx, "体育")
	if err != nil || len(spoSug) == 0 {
		t.Fatalf("Suggest(体育) = %v, %v", spoSug, err)
	}
	sugOK := false
	for _, s := range spoSug {
		if s.Playable && (s.VariantID == "cctv5" || s.VariantID == "cctv5plus" || s.VariantID == "cctv16") {
			sugOK = true
		}
	}
	if !sugOK {
		t.Fatalf("Suggest(体育) missing playable sports channel: %+v", spoSug)
	}
	progSug, err := inst.Suggest(ctx, "新闻30分")
	if err != nil || len(progSug) == 0 || progSug[0].VariantID != "cctv13" {
		t.Fatalf("Suggest(新闻30分) = %+v, err=%v", progSug, err)
	}

	// 7. Detail carries the current program plus timed program-guide entries.
	det, err := inst.Detail(ctx, "cctv13")
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if det.EpisodeProgressText != "正在直播" {
		t.Fatalf("unexpected EpisodeProgressText: %q", det.EpisodeProgressText)
	}
	if !strings.Contains(det.Description, "新闻30分") || !strings.Contains(det.Description, "12:00") {
		t.Fatalf("Detail description missing program info:\n%s", det.Description)
	}
	if !strings.Contains(det.Card.Remarks, "正在播出") {
		t.Fatalf("Detail card remarks = %q, want 正在播出…", det.Card.Remarks)
	}

	eps, err := inst.AllEpisodes(ctx, "cctv13")
	if err != nil || len(eps) != 1 || eps[0].Title != "正在直播" || eps[0].Token != "cctv13" {
		t.Fatalf("AllEpisodes = %+v, err=%v", eps, err)
	}

	// 8. ResolvePlayable cctv1: multi-CDN lines, bitrate variants, audio伴音 line.
	stream, err := inst.ResolvePlayable(ctx, "cctv1", "")
	if err != nil {
		t.Fatalf("ResolvePlayable(cctv1): %v", err)
	}
	if !stream.IsLiveStream() || stream.URLKind != "live_hls" {
		t.Fatalf("unexpected stream flags: %+v", stream)
	}
	wantMaster := srv.URL + "/cdn/txy/ldncctvwbcd/cdrmldcctv1_1/index.m3u8"
	if stream.StreamURL != wantMaster {
		t.Fatalf("StreamURL = %q, want %q", stream.StreamURL, wantMaster)
	}
	if stream.Headers["Referer"] != "https://tv.cctv.com/" {
		t.Fatalf("missing Referer header: %+v", stream.Headers)
	}
	if len(stream.Lines) < 6 || len(stream.Lines) > 9 {
		t.Fatalf("lines count = %d, want 6..9: %+v", len(stream.Lines), stream.Lines)
	}
	var sawKS, sawAudio, saw720, sawVariantURL bool
	for _, ln := range stream.Lines {
		switch {
		case ln.ID == "cdn-ks":
			sawKS = true
		case ln.ID == "audio":
			sawAudio = true
			if ln.URLKind != "live_audio" {
				t.Fatalf("audio line kind = %q", ln.URLKind)
			}
		}
		if strings.Contains(ln.Label, "720P") {
			saw720 = true
		}
		if strings.Contains(ln.URL, "_td.m3u8") {
			sawVariantURL = true
		}
		if ln.URLKind == "live_hls" && !strings.Contains(ln.Label, " · ") {
			t.Fatalf("line label not human-readable: %+v", ln)
		}
	}
	if !sawKS || !sawAudio || !saw720 || !sawVariantURL {
		t.Fatalf("lines missing cdn-ks(%v) audio(%v) 720P(%v) variant(%v): %+v", sawKS, sawAudio, saw720, sawVariantURL, stream.Lines)
	}

	// 9. CDN failover: cctv6's txy master is an empty 200, ks must win.
	failStream, err := inst.ResolvePlayable(ctx, "cctv6", "")
	if err != nil {
		t.Fatalf("ResolvePlayable(cctv6): %v", err)
	}
	if !strings.Contains(failStream.StreamURL, "/cdn/ks/") {
		t.Fatalf("cctv6 failover StreamURL = %q, want /cdn/ks/", failStream.StreamURL)
	}

	// 10. Exact provider id selection; route-style fallback selects first backup.
	aliStream, err := inst.ResolvePlayable(ctx, "cctv1", "cdn-ali")
	if err != nil {
		t.Fatalf("ResolvePlayable(cdn-ali): %v", err)
	}
	if !strings.Contains(aliStream.StreamURL, "/cdn/ali/") {
		t.Fatalf("preferred cdn-ali StreamURL = %q", aliStream.StreamURL)
	}
	fbStream, err := inst.ResolvePlayable(ctx, "cctv1", "fallback")
	if err != nil {
		t.Fatalf("ResolvePlayable(fallback): %v", err)
	}
	if strings.Contains(fbStream.StreamURL, "/cdn/txy/") {
		t.Fatalf("fallback route should avoid primary CDN, got %q", fbStream.StreamURL)
	}

	// 11. cctv5 has no伴音 in the fixture: no audio line, no error.
	noAudio, err := inst.ResolvePlayable(ctx, "cctv5", "")
	if err != nil {
		t.Fatalf("ResolvePlayable(cctv5): %v", err)
	}
	for _, ln := range noAudio.Lines {
		if ln.ID == "audio" {
			t.Fatalf("cctv5 should have no audio line: %+v", noAudio.Lines)
		}
	}

	// 12. Unknown slug errors with a clear Chinese message.
	if _, err := inst.ResolvePlayable(ctx, "cctv99", ""); err == nil || !strings.Contains(err.Error(), "未找到频道") {
		t.Fatalf("ResolvePlayable(cctv99) err = %v, want 未找到频道…", err)
	}
}

func TestCCTVPluginEpgFailureDegradesGracefully(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var epgBroken atomic.Bool
	epgBroken.Store(true)
	srv := cctvFixtureServer(t, &epgBroken)
	defer srv.Close()

	reg, _ := installCCTVPlugin(t)
	defer reg.Close()

	inst, err := reg.NewInstance("cctv", RuntimeConfig{BaseURL: srv.URL, Direct: true})
	if err != nil {
		t.Fatalf("NewInstance(cctv): %v", err)
	}
	defer inst.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 13. With the EPG endpoint 500ing, homeFeed still returns static shelves.
	hf, err := inst.HomeFeed(ctx, "")
	if err != nil {
		t.Fatalf("HomeFeed with broken EPG: %v", err)
	}
	if len(hf.Sections) == 0 {
		t.Fatal("HomeFeed with broken EPG returned no sections")
	}
	for _, sec := range hf.Sections {
		for _, c := range sec.Cards {
			if c.Remarks != "直播" {
				t.Fatalf("degraded card %s remarks = %q, want static 直播", c.ID, c.Remarks)
			}
			if !c.Playable {
				t.Fatalf("degraded card %s not playable", c.ID)
			}
		}
	}

	// Playback never depends on EPG: stream resolution still works.
	stream, err := inst.ResolvePlayable(ctx, "cctv1", "")
	if err != nil {
		t.Fatalf("ResolvePlayable with broken EPG: %v", err)
	}
	if stream.DisplayName != "正在直播" {
		t.Fatalf("degraded display_name = %q, want 正在直播", stream.DisplayName)
	}
}
