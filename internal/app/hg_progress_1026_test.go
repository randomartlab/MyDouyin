package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/hg"
)

// #1026: the desktop was at episode 60, the phone went on to 90. 继续播放 on
// the desktop resumes 90, its stale 60 never reaches the account, and only
// an episode picked by hand takes the series back.
func TestHGDesktopKeepsThePhonesFurtherEpisode(t *testing.T) {
	t.Parallel()
	series := hg.Series{ID: "7300000000001026", Title: "多端进度", EpisodeCount: 100}
	eps := []hg.Episode{
		{ID: "ep-10", Index: 10, Duration: 90 * time.Second},
		{ID: "ep-60", Index: 60, Duration: 90 * time.Second},
		{ID: "ep-90", Index: 90, Duration: 90 * time.Second},
	}
	svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
		return hg.Playback{EpisodeID: id, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
			Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + id + ".mp4", Height: 720}}}, nil
	}}
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{{
		Series: series, EpisodeID: "ep-90", EpisodeIndex: 90, Position: 20 * time.Second, Duration: 90 * time.Second,
		UpdatedAt: time.Now().Add(-time.Hour), EpisodeCount: 100,
	}}}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "account history", func() bool { return a.hg.auth.histLoaded && !a.hg.auth.histLoading })

	// The desktop's own record is at 60, and newer than the phone's 90.
	if err := a.hg.hist.RecordProgress(series, eps[1], 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if e, _ := hgMergedProgress(a.hg, series.ID); e.EpisodeIndex != 90 || e.Position != 20*time.Second {
		t.Fatalf("继续播放 resumes ep %d @ %v, want ep 90 @ 20s", e.EpisodeIndex, e.Position)
	}
	// A checkpoint of the stale 60 (a 继续播放 opened before the account's
	// record came in) is not reported.
	a.hgSyncProgress(series, eps[1], 30*time.Second, 90*time.Second, true)
	if ups, _, _ := acct.snapshot(); len(ups) != 0 || a.hg.auth.upBusy {
		t.Fatalf("stale ep 60 reported to the account: %+v", ups)
	}

	// Episode 10 picked from the list goes back, here and in the account.
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep 10 playing", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
	a.hg.player.pl.vp.(*fakeHGVideoPlayer).setPos(7 * time.Second)
	a.hgCheckpoint(true)
	waitUntil(t, a, tt, "ep 10 reported", func() bool {
		ups, _, _ := acct.snapshot()
		return len(ups) == 1 && ups[0].EpisodeIndex == 10 && !a.hg.auth.upBusy
	})
	if e, _ := hgMergedProgress(a.hg, series.ID); e.EpisodeIndex != 10 {
		t.Fatalf("after picking ep 10 继续播放 resumes ep %d, want 10", e.EpisodeIndex)
	}
}
