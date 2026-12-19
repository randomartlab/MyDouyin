package app

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"douyin/internal/aisub"
	"douyin/internal/bili"
	"douyin/internal/digest"
	"douyin/internal/yt"
)

type digestTrack struct {
	label string
	lang  string
	load  func(context.Context) ([]digest.Cue, error)
}

type digestSource struct {
	ref                 digest.VideoRef
	authorText          string
	duration            time.Duration
	tracks              []digestTrack
	defaultTrack        int
	nativeUnavailable   string
	discover            func(context.Context) ([]digestTrack, bool, error)
	nativeLogin         func()
	nativeRequiresLogin bool
	audio               func() aisub.StreamSource
	playhead            func() time.Duration
	isCurrent           func() bool
	seek                func(time.Duration)
}

type advertisedYTSubtitleReader interface {
	FetchAdvertisedSubtitles(context.Context, yt.SubtitleTrack) ([]yt.SubtitleCue, error)
}

func (a *app) openYTDigest(extensionID string, yp *ytPlayer) {
	y := a.yt
	if a.mode != modeYouTube || y == nil || yp == nil || y.player != yp || yp.session == nil || yp.isLive() || yp.video.ID == "" {
		return
	}
	id := yp.video.ID
	sourceTracks := append([]yt.SubtitleTrack(nil), yp.subtitles...)
	index := yp.activeSubIdx
	if index < 0 || index >= len(sourceTracks) {
		index = pickYTSubtitleTrack(sourceTracks)
	}
	if index < 0 || index >= len(sourceTracks) {
		index = -1
	}
	reader, canRead := y.svc.(advertisedYTSubtitleReader)
	unavailable := "未找到平台字幕"
	if len(sourceTracks) > 0 && !canRead {
		unavailable = "当前会话不能读取指定字幕轨"
	}
	tracks := make([]digestTrack, 0, len(sourceTracks))
	for _, advertised := range sourceTracks {
		track := advertised
		label := track.Name
		if track.Auto {
			label += " (自动)"
		}
		var load func(context.Context) ([]digest.Cue, error)
		if canRead && strings.TrimSpace(track.BaseURL) != "" {
			load = func(ctx context.Context) ([]digest.Cue, error) {
				cues, err := reader.FetchAdvertisedSubtitles(ctx, track)
				if err != nil {
					return nil, err
				}
				result := make([]digest.Cue, 0, len(cues))
				for _, cue := range cues {
					result = append(result, digest.CueFromTimes(cue.Start, cue.End, cue.Text))
				}
				return result, nil
			}
		}
		tracks = append(tracks, digestTrack{label: digestFirstNonEmpty(label, track.Lang), lang: track.Lang, load: load})
	}
	if len(tracks) > 0 && firstUsableDigestTrack(tracks) < 0 {
		unavailable = "当前会话不能读取指定字幕轨"
	}
	if index < 0 || index >= len(tracks) || tracks[index].load == nil {
		index = firstUsableDigestTrack(tracks)
	}
	ref := digest.VideoRef{
		Platform: "youtube", ID: id,
		URL:   "https://www.youtube.com/watch?v=" + url.QueryEscape(id),
		Title: ytFirstNonEmpty(yp.detail.Title, yp.video.Title),
	}
	a.openTranscriptExtension(extensionID, digestSource{
		ref: ref, authorText: yp.detail.FullDescription, duration: yp.duration(), tracks: tracks, defaultTrack: index,
		nativeUnavailable: unavailable,
		audio:             func() aisub.StreamSource { return yp.aiSubSource() }, playhead: yp.at,
		isCurrent: func() bool {
			return a.mode == modeYouTube && a.yt == y && y.player == yp && yp.video.ID == id
		},
		seek: func(t time.Duration) {
			if a.mode == modeYouTube && a.yt == y && y.player == yp && yp.video.ID == id {
				yp.seekMedia(t)
			}
		},
	})
}

func (a *app) openBiliDigest(extensionID string, bp *biliPlayer) {
	b := a.bili
	if a.mode != modeBili || b == nil || b.svc == nil || bp == nil || bp.owner != nil || bp.currentCID() <= 0 {
		return
	}
	bvid, cid := bp.video.BVID, bp.currentCID()
	link := bp.shareLink()
	if bili.ExtractBVID(bvid) != bvid || !strings.HasPrefix(link, "https://www.bilibili.com/video/") {
		return
	}
	tracks := biliDigestTracks(b.svc, bp.subtitles)
	index := bp.activeSubIdx
	if index < 0 || index >= len(tracks) || tracks[index].load == nil {
		index = firstUsableDigestTrack(tracks)
	}
	cidText := strconv.FormatInt(cid, 10)
	source := digestSource{
		ref: digest.VideoRef{
			Platform: "bilibili", ID: bvid, PartID: cidText, URL: link,
			Title: biliFirstNonEmpty(bp.detail.Title, bp.video.Title),
		},
		authorText: biliFirstNonEmpty(bp.detail.Desc, bp.video.Desc), duration: bp.duration(),
		tracks: tracks, defaultTrack: index,
		audio:    func() aisub.StreamSource { return bp.aiSubSource() },
		playhead: bp.currentPos,
		isCurrent: func() bool {
			return a.mode == modeBili && a.bili == b && b.ownsPlayer(bp) && bp.owner == nil &&
				bp.currentCID() == cid && bp.video.BVID == bvid
		},
		seek: func(t time.Duration) {
			if a.mode == modeBili && a.bili == b && b.ownsPlayer(bp) && bp.owner == nil && bp.currentCID() == cid && bp.video.BVID == bvid {
				a.biliSeek(bp, t)
			}
		},
	}
	if !bp.infoLoaded && firstUsableDigestTrack(tracks) < 0 {
		source.discover = func(ctx context.Context) ([]digestTrack, bool, error) {
			info, err := b.svc.PlayerInfo(ctx, bvid, cid)
			if err != nil {
				return nil, false, err
			}
			return biliDigestTracks(b.svc, info.Subtitles), info.NeedLoginSubtitle, nil
		}
	}
	source.nativeRequiresLogin = bp.needLoginSubtitle
	source.nativeUnavailable = onOff(bp.needLoginSubtitle, "字幕暂不可访问", "未找到平台字幕")
	source.nativeLogin = func() {
	if a.mode == modeBili && a.bili == b && b.ownsPlayer(bp) && bp.owner == nil && bp.currentCID() == cid && bp.video.BVID == bvid {
			a.biliFocusMainForBrowse()
			a.biliOpenLogin()
		}
	}
	a.openTranscriptExtension(extensionID, source)
}

func biliDigestTracks(svc bili.Service, tracks []bili.SubtitleTrack) []digestTrack {
	out := make([]digestTrack, 0, len(tracks))
	for _, track := range tracks {
		item := track
		var load func(context.Context) ([]digest.Cue, error)
		if strings.TrimSpace(item.URL) != "" {
			load = func(ctx context.Context) ([]digest.Cue, error) {
				cues, err := svc.FetchSubtitle(ctx, item.URL)
				if err != nil {
					return nil, err
				}
				result := make([]digest.Cue, 0, len(cues))
				for _, cue := range cues {
					result = append(result, digest.CueFromTimes(cue.From, cue.To, cue.Text))
				}
				return result, nil
			}
		}
		out = append(out, digestTrack{label: biliFirstNonEmpty(item.Label, item.Lang), lang: item.Lang, load: load})
	}
	return out
}

func firstUsableDigestTrack(tracks []digestTrack) int {
	for i, track := range tracks {
		if track.load != nil {
			return i
		}
	}
	return -1
}

func (a *app) openDouyinDigest(extensionID string, s *slot) {
	if a.mode != modeDouyin || a.isTikTok() || s == nil || s.v.ID == "" || s.v.Live != nil || s.v.IsAlbum() {
		return
	}
	id, video := s.v.ID, s.v
	tracks := make([]digestTrack, 0, len(video.Subtitles))
	index := -1
	for _, advertised := range video.Subtitles {
		track := advertised
		trackIndex := len(tracks)
		if strings.TrimSpace(track.URL) != "" && (index < 0 || track.Original && !video.Subtitles[index].Original) {
			index = trackIndex
		}
		var load func(context.Context) ([]digest.Cue, error)
		if strings.TrimSpace(track.URL) != "" {
			load = func(ctx context.Context) ([]digest.Cue, error) {
				cues, err := fetchDySubtitleTrack(ctx, track.URL)
				if err != nil {
					return nil, err
				}
				result := make([]digest.Cue, 0, len(cues))
				for _, cue := range cues {
					result = append(result, digest.CueFromTimes(cue.From, cue.To, cue.Text))
				}
				return result, nil
			}
		}
		tracks = append(tracks, digestTrack{label: digestFirstNonEmpty(track.Label, track.Lang), lang: track.Lang, load: load})
	}
	a.openTranscriptExtension(extensionID, digestSource{
		ref: digest.VideoRef{
			Platform: "douyin", ID: id, URL: "https://www.douyin.com/video/" + url.PathEscape(id),
			Title: strings.TrimSpace(video.Desc),
		},
		authorText: video.Desc, duration: video.Duration, tracks: tracks, defaultTrack: index,
		nativeUnavailable: "未找到平台字幕",
		audio:             func() aisub.StreamSource { return a.slotAISubSource(s) }, playhead: s.at,
		isCurrent: func() bool {
			return a.mode == modeDouyin && a.shownVideo() == s && s.v.ID == id && !a.isTikTok()
		},
		seek: func(t time.Duration) {
			if a.mode == modeDouyin && a.shownVideo() == s && s.v.ID == id && !a.isTikTok() {
				a.seek(s, t)
			}
		},
	})
}

func (a *app) digestOpenStillCurrent() bool {
	return a.digest.open && a.digest.source.isCurrent != nil && a.digest.source.isCurrent()
}

func validateDigestSource(src digestSource) error {
	if strings.TrimSpace(src.ref.ID) == "" {
		return errors.New("missing video identity")
	}
	switch src.ref.Platform {
	case "youtube", "douyin":
	case "bilibili":
		if bili.ExtractBVID(src.ref.ID) != src.ref.ID {
			return errors.New("missing Bilibili video identity")
		}
		cid, err := strconv.ParseInt(src.ref.PartID, 10, 64)
		if err != nil || cid <= 0 {
			return errors.New("missing Bilibili part identity")
		}
	default:
		return errors.New("unsupported video platform")
	}
	return nil
}

func digestFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return "未命名"
}
