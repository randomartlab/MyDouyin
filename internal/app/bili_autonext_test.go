package app

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
)

func TestBiliAutoNext(t *testing.T) {
	t.Parallel()
	videos := makeBiliTestVideos("an", 2)
	first, next := videos[0], videos[1]
	for _, source := range []string{"season", "parts", "playlist", "pgc"} {
		for _, auto := range []bool{false, true} {
			t.Run(source+onOff(auto, "/on", "/off"), func(t *testing.T) {
				svc := newBiliPlaylistTestService(videos, nil, nil)
				a, tt, _ := newBiliTestApp(t, svc)
				a.switchMode(modeBili)
				a.autoNext = !auto
				a.biliAutoNext = !auto // B 站 has its own 连播 (#949)
				player := func() *biliPlayer { return a.bili.player }
				firstCID, nextCID := first.CID, next.CID
				switch source {
				case "season":
					detail := svc.detailFn
					svc.detailFn = func(ctx context.Context, bvid string) (bili.VideoDetail, error) {
						d, err := detail(ctx, bvid)
						d.Season = &bili.Season{Episodes: []bili.SeasonEpisode{
							{BVID: first.BVID, CID: first.CID}, {BVID: next.BVID, CID: next.CID},
						}}
						return d, err
					}
					a.biliOpenVideo(first)
				case "parts":
					svc.detailFn = func(context.Context, string) (bili.VideoDetail, error) {
						return bili.VideoDetail{Video: first, Pages: []bili.Page{
							{Index: 1, CID: firstCID}, {Index: 2, CID: nextCID},
						}}, nil
					}
					a.biliOpenVideo(first)
				case "playlist":
					a.biliOpenPlaylist(newBiliPlaylist(biliPlaylistWatchLater, 0, "", videos, 0, biliPlayOrderSeq, false, 1))
				case "pgc":
					season := pgcTestSeason()
					firstCID, nextCID = season.Episodes[0].CID, season.Episodes[1].CID
					svc.pgcDetailFn = func(context.Context, int64, int64) (bili.PGCSeason, error) { return season, nil }
					a.setBiliWindowMode(biliWindowModeMulti)
					a.biliOpenPGC(season.SeasonID, season.Episodes[0].EPID, season.Title, "")
					w := a.bili.windows[0]
					tt = newBiliWinTester(w, 1180, 720)
					player = func() *biliPlayer { return w.player }
				}
				waitPlaying := func(cid int64) {
					t.Helper()
					waitUntil(t, a, tt, "video playing", func() bool {
						bp := player()
						return bp != nil && (bp.pgc != nil || bp.detailLoaded) && bp.currentCID() == cid && bp.pl.vp != nil && bp.pl.vp.Playing()
					})
				}
				waitPlaying(firstCID)
				a.autoNext = auto
				a.biliAutoNext = auto // B 站 has its own 连播 (#949)
				bp := player()
				vp := bp.pl.vp.(*fakeHGVideoPlayer)
				finish := func() {
					t.Helper()
					vp.setPos(vp.Duration())
					tt.Frame()
					for len(a.posted) > 0 {
						(<-a.posted)()
					}
					tt.Frame()
					if !auto && (player().currentCID() != firstCID || !bp.finished || !bp.paused || vp.Playing() || vp.Position() != vp.Duration()) {
						t.Fatalf("expected pause at end of CID %d, got CID %d, finished=%v paused=%v playing=%v at=%v", firstCID, player().currentCID(), bp.finished, bp.paused, vp.Playing(), vp.Position())
					}
				}
				finish()
				if !auto {
					if source == "parts" {
						click(t, tt, "播放")
					} else {
						tt.Key(0, ui.KeySpace)
					}
					tt.Frame()
					if player() != bp || bp.currentCID() != firstCID || bp.finished || bp.paused || !vp.Playing() || vp.Position() != 0 {
						t.Fatalf("expected replay of CID %d, got CID %d, playing=%v at=%v", firstCID, player().currentCID(), vp.Playing(), vp.Position())
					}
					finish()
					if source == "season" {
						click(t, tt, "下一集")
					} else {
						tt.Key(0, ui.KeyN)
					}
				}
				waitPlaying(nextCID)
			})
		}
	}
}
