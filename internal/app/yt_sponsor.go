package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/yt"
)

// YouTube's 空降助手: the SponsorBlock community's segments of the video
// playing, skipped, offered or colored by the policies the categories have
// in B站's 空降助手, whose machinery (biliSponsor) runs them.

// ytSegmenter is SponsorBlock's segments of a video, as *yt.Client asks.
type ytSegmenter interface {
	SkipSegments(ctx context.Context, videoID string) ([]yt.Segment, error)
}

func (a *app) ytSponsorOn() bool { return a.yt != nil && a.yt.prefs.Sponsor }

// ytLoadSponsor asks once a video, and quietly, for the segments of the
// video yp plays: playback never waits for them, and a server that does not
// answer leaves the video unmarked.
func (a *app) ytLoadSponsor(yp *ytPlayer) {
	sp := &yp.sponsor
	id := yp.video.ID
	sg, ok := a.yt.svc.(ytSegmenter)
	if !ok || !a.ytSponsorOn() || yp.isLive() || id == "" || id == sp.bvid {
		return
	}
	sp.gen++
	sp.bvid, sp.segs, sp.loading, sp.err = id, nil, true, ""
	sp.done, sp.muted, sp.offer, sp.undo = nil, false, "", sponsorUndo{}
	gen, y := sp.gen, a.yt
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		segs, err := sg.SkipSegments(ctx, id)
		cancel()
		a.post(func() {
			if a.yt != y || sp.gen != gen {
				return
			}
			sp.loading = false
			if err != nil {
				sp.err = err.Error()
				return
			}
			sp.segs = make([]bili.SponsorSegment, len(segs))
			for i, g := range segs {
				sp.segs[i] = bili.SponsorSegment{UUID: g.UUID, Category: g.Category, Action: g.Action, Start: g.Start, End: g.End}
			}
		})
	}()
}

// ytSponsorTick does what the segment playing asks; true when it moved the
// playhead.
func (a *app) ytSponsorTick(yp *ytPlayer, at time.Duration) bool {
	a.ytLoadSponsor(yp)
	sp := &yp.sponsor
	var st sponsorStep
	if a.ytSponsorOn() {
		st = sp.step(sp.segs, at, a.sponsor.policyOf)
	}
	if st.mute != sp.muted {
		sp.muted = st.mute
		gain, muted := a.sound(modeYouTube)
		yp.applyVolume(gain, muted || sp.muted)
	}
	sp.offer = st.offer
	if st.skipTo <= 0 {
		return false
	}
	a.ytSponsorSkip(yp, st, at)
	return true
}

// ytSponsorSkip goes past the segments st skips, keeping where it was for
// 撤销; a skip to the end ends the video, as playing it through does.
func (a *app) ytSponsorSkip(yp *ytPlayer, st sponsorStep, at time.Duration) {
	sp := &yp.sponsor
	for _, id := range st.skipIDs {
		sp.mark(id)
	}
	sp.offer = ""
	sp.undo = sponsorUndo{back: at, name: st.name, until: time.Now().Add(sponsorUndoFor)}
	to := st.skipTo
	if dur := yp.duration(); dur > 0 {
		to = min(to, dur)
	}
	yp.jump(to)
	a.ytCheckpoint()
}

// ytSponsorUndo goes back to before the last skip, which stays done.
func (a *app) ytSponsorUndo(yp *ytPlayer) {
	back := yp.sponsor.undo.back
	yp.sponsor.undo = sponsorUndo{}
	if yp.finished || yp.paused {
		yp.paused = false
		yp.playMedia(a.sound(modeYouTube))
	}
	yp.jump(back)
	a.ytCheckpoint()
}

// ytSponsorOverlay is the stage's prompts: 撤销 for a skip just made, 跳过
// for a segment offered, 空降 to the highlight.
func (a *app) ytSponsorOverlay(c *ui.Context, yp *ytPlayer, at time.Duration, controls bool) {
	sp := &yp.sponsor
	if !a.ytSponsorOn() {
		return
	}
	now := time.Now()
	var offer, poi *bili.SponsorSegment
	for i, sg := range sp.segs {
		switch {
		case sg.UUID == sp.offer:
			offer = &sp.segs[i]
		case poi == nil && controls && sg.Action == "poi" && a.sponsor.policyOf(sg.Category) == sponsorManual && at < sg.Start-time.Second && !sp.done[sg.UUID]:
			poi = &sp.segs[i]
		}
	}
	undo := sp.undo.until.After(now)
	if undo {
		c.After(sp.undo.until.Sub(now))
	}
	if !undo && offer == nil && poi == nil {
		return
	}
	ui.Column(c.Key("yt-sponsor-pop")).Absolute().Right(16).Bottom(onOff(controls, float32(84), 24)).Gap(8).AlignItems(ui.End).ZIndex(17).Children(func() {
		if undo {
			ui.Row(c).Height(32).PaddingStart(12).Gap(4).Radius(8).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.7)).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("已跳过「%s」", tl(sp.undo.name)))).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
				if biliStagePill(c, "yt-sponsor-undo", "撤销", true) {
					a.ytSponsorUndo(yp)
				}
			})
		}
		if offer != nil {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				name := sponsorName(offer.Category)
				if biliStagePill(c, "yt-sponsor-skip", fmt.Sprintf("跳过「%s」", tl(name)), true) {
					a.ytSponsorSkip(yp, sponsorStep{skipTo: offer.End, skipIDs: []string{offer.UUID}, name: name}, at)
				}
				if biliStagePill(c, "yt-sponsor-dismiss", "不跳过", false) {
					sp.mark(offer.UUID)
					sp.offer = ""
				}
			})
		}
		if poi != nil && biliStagePill(c, "yt-sponsor-poi", "空降到精彩时刻", true) {
			sp.mark(poi.UUID)
			yp.jump(poi.Start)
			a.ytCheckpoint()
		}
	})
}

// ytSponsorMarks are the colors yp's progress bar shows.
func (a *app) ytSponsorMarks(yp *ytPlayer, dur time.Duration) []biliSponsorMark {
	if !a.ytSponsorOn() || dur <= 0 {
		return nil
	}
	var out []biliSponsorMark
	for _, sg := range yp.sponsor.segs {
		cat, ok := sponsorCategoryOf(sg.Category)
		if !ok || sg.Action == "full" || a.sponsor.policyOf(sg.Category) == sponsorOff {
			continue
		}
		out = append(out, biliSponsorMark{
			from: min(1, float32(sg.Start)/float32(dur)), to: min(1, float32(sg.End)/float32(dur)),
			color: cat.color, poi: sg.Action == "poi", name: cat.name,
		})
	}
	return out
}

// ytDrawSponsorMarks colors the marks on a bar w wide, its track from y.
func ytDrawSponsorMarks(c *ui.Context, marks []biliSponsorMark, w, y, h float32) {
	for _, m := range marks {
		if m.poi {
			ui.Box(c).Absolute().Left(w*m.from - 2).Top(y - 2).Width(4).Height(h + 4).Radius(2).Background(m.color).PassThrough()
			continue
		}
		ui.Box(c).Absolute().Left(w * m.from).Top(y).Width(max(2, w*(m.to-m.from))).Height(h).Background(m.color.Alpha(0.9)).PassThrough()
	}
}
