package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/media"
	"douyin/internal/tvbox"
)

// 外部播放器 (#185) hands 红果's episode to a player that upscales and
// interpolates on its own: mpv with NVIDIA's RTX Video Super Resolution
// (d3d11vpp), Anime4K's shaders or SVP, PotPlayer, IINA, VLC. The built-in
// player can do neither: on Windows Media Foundation converts each decoded
// frame into a texture of its own size (TransferVideoFrame) that MyGo's
// renderer then scales, with no D3D11 video processor to turn NVIDIA's
// stream extension on; on macOS AVPlayerLayer draws the frames itself.
type extPlayback struct {
	id, path, args string // kept in the settings: the player chosen, one picked by hand, its options
	enhance        extEnhance
	players        []tvbox.ExternalPlayer
	scanned        bool
	argsBox        ui.Handle
	picking        bool
	release        func() // the loopback proxy the last episode handed over plays through
	handing        bool   // a handoff is getting its stream ready: another click waits for it
}

// extEnhance configures composable TV-style picture enhancements for external
// mpv playback (#546): super resolution, picture sharpening/color/HDR, and
// 60/90/120fps or SVP 4 frame interpolation. Values are persisted in settings
// and converted into conflict-free mpv CLI options only when launching mpv.
type extEnhance struct {
	Upscale string `json:"upscale,omitempty"` // "" (off), "hq", "rtx" (Windows), "anime4k"
	Picture string `json:"picture,omitempty"` // "" (off), "vivid", "cinema", "rtx_hdr" (Windows)
	Interp  string `json:"interp,omitempty"`  // "" (off), "60", "90", "120", "svp"
}

func (e extEnhance) isZero() bool {
	return e.Upscale == "" && e.Picture == "" && e.Interp == ""
}

func normalizeExtEnhance(e extEnhance) extEnhance {
	switch e.Upscale {
	case "hq", "rtx", "anime4k":
	default:
		e.Upscale = ""
	}
	switch e.Picture {
	case "vivid", "cinema", "rtx_hdr":
	default:
		e.Picture = ""
	}
	switch e.Interp {
	case "60", "90", "120", "svp":
	default:
		e.Interp = ""
	}
	return e
}

// composeExtEnhanceArgs builds deduplicated, conflict-free mpv arguments for
// the configured TV enhancement options on goos. Windows-only Direct3D 11 RTX
// filters are omitted on other operating systems, and RTX VSR + RTX HDR merge
// into one d3d11vpp filter chain.
func composeExtEnhanceArgs(goos string, cfg extEnhance) []string {
	cfg = normalizeExtEnhance(cfg)
	if cfg.isZero() {
		return nil
	}
	win := goos == "windows"
	upscale := cfg.Upscale
	if !win && upscale == "rtx" {
		upscale = ""
	}
	picture := cfg.Picture
	if !win && picture == "rtx_hdr" {
		picture = ""
	}
	interp := cfg.Interp

	useRTXUpscale := win && upscale == "rtx"
	useRTXHDR := win && picture == "rtx_hdr"
	useD3D11 := useRTXUpscale || useRTXHDR
	useDisplayInterp := interp == "60" || interp == "90" || interp == "120"

	var args []string
	if upscale == "hq" || useD3D11 || useDisplayInterp {
		args = append(args, "--vo=gpu-next")
	}
	if useD3D11 {
		if interp == "svp" {
			args = append(args, "--hwdec=d3d11va-copy")
		} else {
			args = append(args, "--hwdec=d3d11va")
		}
		args = append(args, "--gpu-api=d3d11")
		var vpp []string
		if useRTXUpscale {
			vpp = append(vpp, "scale=2", "scaling-mode=nvidia")
		}
		if useRTXHDR {
			vpp = append(vpp, "nvidia-true-hdr")
		}
		args = append(args, "--vf=d3d11vpp="+strings.Join(vpp, ":"))
	}
	switch upscale {
	case "hq":
		args = append(args, "--scale=ewa_lanczossharp", "--cscale=ewa_lanczossharp", "--dscale=mitchell")
	case "anime4k":
		args = append(args,
			"--glsl-shaders-append=~~/shaders/Anime4K_Clamp_Highlights.glsl",
			"--glsl-shaders-append=~~/shaders/Anime4K_Restore_CNN_VL.glsl",
			"--glsl-shaders-append=~~/shaders/Anime4K_Upscale_CNN_x2_VL.glsl",
		)
	}
	switch picture {
	case "vivid":
		args = append(args, "--sharpen=0.25", "--contrast=4", "--saturation=8", "--deband=yes")
	case "cinema":
		args = append(args, "--sharpen=0.40", "--contrast=8", "--saturation=14", "--deband=yes")
	}
	if useDisplayInterp {
		args = append(args, "--video-sync=display-resample", "--interpolation", "--tscale=oversample", "--display-fps-override="+interp)
	} else if interp == "svp" {
		svp := "/tmp/mpvsocket"
		if win {
			svp = "mpvpipe"
		}
		args = append(args, "--input-ipc-server="+svp)
		if !useD3D11 {
			args = append(args, "--hwdec=auto-copy")
		}
		args = append(args, "--hwdec-codecs=all", "--hr-seek-framedrop=no")
	}
	return args
}

// extPreset is options for mpv that a click puts in 启动参数.
type extPreset struct {
	name, note, args string
}

// extPresets are mpv's 超分 and 插帧 on goos. RTX Video Super Resolution is
// Direct3D 11's, Windows alone (mpv's manual, vf d3d11vpp); SVP finds mpv
// through its IPC server (svp-team.com/wiki/SVP:mpv).
func extPresets(goos string) []extPreset {
	svp := "/tmp/mpvsocket"
	if goos == "windows" {
		svp = "mpvpipe"
	}
	var out []extPreset
	if goos == "windows" {
		out = append(out, extPreset{"RTX 超分", "RTX 显卡，NVIDIA 控制面板里打开「RTX 视频增强」",
			"--hwdec=d3d11va --gpu-api=d3d11 --vf=d3d11vpp=scale=2:scaling-mode=nvidia"})
	}
	return append(out,
		extPreset{"Anime4K", "先把 Anime4K 着色器放进 mpv 配置目录的 shaders 文件夹",
			"--glsl-shaders-append=~~/shaders/Anime4K_Clamp_Highlights.glsl --glsl-shaders-append=~~/shaders/Anime4K_Restore_CNN_VL.glsl --glsl-shaders-append=~~/shaders/Anime4K_Upscale_CNN_x2_VL.glsl"},
		extPreset{"SVP 插帧", "开着 SVP 4，用 SVP 带的 mpv",
			"--input-ipc-server=" + svp + " --hwdec=auto-copy --hwdec-codecs=all --hr-seek-framedrop=no"},
	)
}

// splitArgs splits options as a shell would at spaces, keeping what double
// quotes hold together.
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	quoted, has := false, false
	for _, r := range s {
		switch {
		case r == '"':
			quoted, has = !quoted, true
		case (r == ' ' || r == '\t' || r == '\n') && !quoted:
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has {
		out = append(out, cur.String())
	}
	return out
}

// extPlayers are the players found on this computer, looked for once.
func (a *app) extPlayers() []tvbox.ExternalPlayer {
	if !a.ext.scanned {
		a.ext.players, a.ext.scanned = tvbox.DetectExternalPlayers(a.ext.path), true
	}
	return a.ext.players
}

func (a *app) hasExternalPlayer() bool { return len(a.extPlayers()) > 0 }

// extPlayer is the player 外部播放 opens, with its options: the one chosen,
// else the first found.
func (a *app) extPlayer() (tvbox.ExternalPlayer, bool) {
	ps := a.extPlayers()
	if len(ps) == 0 {
		return tvbox.ExternalPlayer{}, false
	}
	p := ps[0]
	for _, q := range ps {
		if q.ID == a.ext.id {
			p = q
		}
	}
	var args []string
	if p.Kind() == "mpv" {
		args = append(args, composeExtEnhanceArgs(runtime.GOOS, a.ext.enhance)...)
	}
	p.Args = append(args, splitArgs(a.ext.args)...)
	return p, true
}

// extStartAt has a player of kind start at, where the built-in one was.
func extStartAt(kind string, at time.Duration) []string {
	s := int(at / time.Second)
	if s < 3 {
		return nil
	}
	switch kind {
	case "mpv":
		return []string{fmt.Sprintf("--start=%d", s)}
	case "vlc":
		return []string{fmt.Sprintf("--start-time=%d", s)}
	case "potplayer":
		return []string{fmt.Sprintf("/seek=%02d:%02d:%02d", s/3600, s/60%60, s%60)}
	}
	return nil
}

// extStream is what a built-in player plays, as 外部播放 hands it over: the
// address and how the loopback proxy fetches it, as the built-in player's,
// and where the built-in one got to. A live room's player joins it at its
// head, at nothing.
type extStream struct {
	url    string
	opts   media.StreamOptions
	live   bool
	direct bool // local file path: hand directly to the external player without HTTP proxy
	title  string
	at     time.Duration
	// upgrade, when set, is a better stream for the player than url and
	// opts, fetched off the UI thread first: false hands over url and opts.
	upgrade  func(context.Context) (string, media.StreamOptions, bool)
	playlist *extPlaylist
}

type extPlaylist struct {
	titles  []string
	start   int
	resolve func(context.Context, int) (extStream, error)
}

// extHandoffTimeout bounds getting the stream ready for the player: YouTube
// may hold a SABR stream back as long as the ad it would have shown, 24 s
// and more (ytLoadPlayback).
const extHandoffTimeout = 60 * time.Second

// extHandoff, 外部播放, opens s in the external player where the built-in one
// got to, pausing it with pause. The stream reaches the player through the
// loopback proxy as the built-in one gets it: its headers, the app's proxy,
// 红果's decryption, DASH and SABR tracks put together. The route of the
// stream handed over before is let go once this one opens.
func (a *app) extHandoff(s extStream, pause func()) {
	if a.ext.handing {
		return
	}
	player, ok := a.extPlayer()
	if !ok {
		a.toast = "没找到 mpv、PotPlayer、IINA 或 VLC：在 设置 → 通用 里点「选择程序」指定"
		return
	}
	if !s.live && (s.playlist == nil || player.Kind() == "potplayer") {
		player.Args = append(extStartAt(player.Kind(), s.at), player.Args...)
	}
	pause()
	launch := a.launchExternalPlayer
	if launch == nil {
		launch = tvbox.LaunchExternalPlayer
	}
	expose := a.exposeStream
	if expose == nil {
		expose = media.ExposeProxy
	}
	a.toast = "正在交给 " + player.Name + "…"
	a.ext.handing = true
	go func() {
		var (
			u       string
			release func()
			err     error
		)
		if list := s.playlist; list != nil {
			var urls media.PlaylistURLs
			urls, release, err = media.ExposePlaylist(list.titles, list.start, s.at, func(ctx context.Context, i int) (string, func(), error) {
				ctx, cancel := context.WithTimeout(ctx, extHandoffTimeout)
				defer cancel()
				ep, err := list.resolve(ctx, i)
				if err != nil {
					return "", nil, err
				}
				return expose(ctx, ep.url, ep.opts, true)
			})
			if player.Kind() == "mpv" {
				u = urls.Current
				player.MPVPlaylist = &tvbox.MPVPlaylist{Before: urls.Before, After: urls.After, Index: list.start, StartSec: int(s.at / time.Second)}
			} else {
				u, s.title = urls.FromCurrent, ""
			}
		} else if s.direct {
			u = s.url
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), extHandoffTimeout)
			if s.upgrade != nil {
				if up, opts, ok := s.upgrade(ctx); ok {
					s.url, s.opts = up, opts
				}
			}
			u, release, err = expose(ctx, s.url, s.opts, !s.live)
			cancel()
		}
		if err == nil {
			if err = launch(player, u, s.title, nil); err != nil && release != nil {
				release()
			}
		}
		a.post(func() {
			a.ext.handing = false
			if err != nil {
				a.toast = player.Name + " 没打开：" + err.Error()
				return
			}
			if a.ext.release != nil {
				a.ext.release()
			}
			a.ext.release = release
			a.toast = "已用 " + player.Name + " 打开"
		})
	}()
}

func dyHandoffTitle(v dy.Video) string {
	if isLocalVideo(v) {
		if name := strings.TrimSpace(filepath.Base(localVideoPath(v))); name != "" {
			return name
		}
	}
	if v.Live != nil {
		if name := strings.TrimSpace(v.Author); name != "" {
			return name + " 直播"
		}
	}
	if desc := strings.TrimSpace(v.Desc); desc != "" {
		if i := strings.IndexAny(desc, "\r\n"); i >= 0 {
			desc = strings.TrimSpace(desc[:i])
		}
		if desc != "" {
			return desc
		}
	}
	if author := strings.TrimSpace(v.Author); author != "" {
		return "@" + author
	}
	return v.ID
}

// dyHandoff hands the current Douyin / TikTok short video, local video, or
// live room stream over to the configured external player (#546), pausing the
// built-in player at the current timestamp.
func (a *app) dyHandoff() {
	if len(a.pages) == 0 {
		return
	}
	p := a.cur()
	if !p.plays() || p.idx >= len(p.list) {
		return
	}
	s := p.list[p.idx]
	if s.v.IsAlbum() {
		return
	}
	if s.vp == nil {
		if s.v.Live != nil {
			a.toast = "直播还没开始播放，等它开始播放后再试"
		} else {
			a.toast = "视频还没开始播放，等它开始播放后再试"
		}
		return
	}
	title := dyHandoffTitle(s.v)
	var st extStream
	switch {
	case isLocalVideo(s.v):
		localURL := strings.TrimSpace(s.v.PlayURL)
		if localURL == "" {
			a.toast = "视频还没开始播放，等它开始播放后再试"
			return
		}
		st = extStream{url: localURL, direct: true, title: title, at: s.at()}
	case s.v.Live != nil:
		cands := liveCandidates(s.v, a.liveQuality, media.PreferH264)
		if len(cands) == 0 {
			a.toast = "直播还没开始播放，等它开始播放后再试"
			return
		}
		idx := s.liveFrom
		if idx < 0 || idx >= len(cands) {
			idx = 0
		}
		st = extStream{url: cands[idx], opts: a.liveOptions(), live: true, title: title}
	default:
		vq := videoQuality(s.v, a.quality)
		if strings.TrimSpace(vq.URL) == "" {
			a.toast = "视频还没开始播放，等它开始播放后再试"
			return
		}
		opts := a.videoOptions(s.v)
		opts.FallbackSources = vq.BackupURLs
		st = extStream{url: vq.URL, opts: opts, title: title, at: s.at()}
	}
	a.extHandoff(st, func() {
		if !a.paused {
			a.toggle()
		}
	})
}

func hgExternalStream(pb hg.Playback, quality string, client *http.Client) (extStream, error) {
	var key []byte
	if pb.Protected {
		var err error
		if key, err = hg.DecodeKeyHex(pb.KeyHex); err != nil {
			return extStream{}, fmt.Errorf("这一集的密钥读不出来：%s", err)
		}
	}
	cands := hgCandidates(pb, quality, key)
	if len(cands) == 0 {
		return extStream{}, fmt.Errorf("这一集还没有播放地址，等它开始播放后再试")
	}
	cand := cands[0]
	s := extStream{url: cand.url, opts: media.StreamOptions{Client: client, DASH: cand.dash}}
	if cand.dash == nil {
		s.opts.DecryptKey = key
	}
	return s, nil
}

func (a *app) hgHandoff() {
	h := a.hg
	if h == nil || h.svc == nil || h.player == nil {
		return
	}
	hp, svc := h.player, h.svc
	pb, quality, start := hp.pb, hp.quality, hp.epIdx
	s, err := hgExternalStream(pb, quality, svc.MediaClient())
	if err != nil {
		a.toast = err.Error()
		return
	}
	s.title, s.at = hp.series.Title, hp.at()
	if _, ok := hp.currentEpisode(); ok {
		s.title += fmt.Sprintf(" 第%d集", hp.episodeNumber(start))
		if len(hp.episodes) > 1 {
			// The external player can keep running after the built-in one changes series.
			eps := slices.Clone(hp.episodes)
			titles := make([]string, len(eps))
			for i := range eps {
				titles[i] = fmt.Sprintf("%s 第%d集", hp.series.Title, hp.episodeNumber(i))
			}
			s.playlist = &extPlaylist{titles: titles, start: start, resolve: func(ctx context.Context, i int) (extStream, error) {
				if i == start && !hg.IsExpired(pb, time.Now()) {
					return hgExternalStream(pb, quality, svc.MediaClient())
				}
				ep, err := svc.ResolvePlayback(ctx, eps[i].ID)
				if err != nil {
					return extStream{}, err
				}
				return hgExternalStream(ep, quality, svc.MediaClient())
			}}
		}
	}
	a.extHandoff(s, func() {
		if !hp.paused {
			a.hgTogglePlay() // pauses, keeping where it got to
		}
	})
}

// biliHDRSource is a B 站 service whose built-in player shows SDR only
// (Windows: MyGo draws video as 8-bit BGRA, so PQ HDR plays at half its
// brightness) and can still fetch the HDR tier for a player that shows it.
type biliHDRSource interface {
	SDROnly() bool
	HDRPlayURL(ctx context.Context, bvid string, epID, cid int64) (bili.Playback, error)
}

var _ biliHDRSource = (*bili.Client)(nil) // ensureBili's service: a signature drifting apart fails the build, not the upgrade

// biliHDRTimeout bounds 外部播放's request for the HDR tier: past it, the
// stream the built-in player plays goes over instead.
const biliHDRTimeout = 5 * time.Second

// biliExtSource is pb as 外部播放 hands it over: its DASH tracks, else its
// single file.
func biliExtSource(pb bili.Playback, client *http.Client) (string, media.StreamOptions) {
	u, opts := pb.URL, media.StreamOptions{Headers: pb.MediaHeaders, Client: client}
	if ds := toMediaDASH(pb.DASH); ds != nil {
		ds.Duration = pb.Duration
		u, opts.DASH = ds.Video.URLs[0], ds
	}
	return u, opts
}

// biliHandoff hands the B 站 video over in the quality it plays: its DASH
// tracks, else the single file it fell back to. Where the built-in player
// shows SDR only (#334), a 大会员 on 自动 or 4K gets 真彩 HDR instead
// when the video has it; a lower quality picked by hand stays as picked.
func (a *app) biliHandoff() {
	b := a.bili
	if b == nil || b.svc == nil || b.player == nil {
		return
	}
	bp := b.player
	if bp.pl.vp == nil {
		a.toast = "视频还没开始播放，等它开始播放后再试"
		return
	}
	pb, client := bp.pb, b.svc.MediaClient()
	s := extStream{title: bp.video.Title, at: bp.at()}
	s.url, s.opts = biliExtSource(pb, client)
	var epID int64
	if ep, ok := bp.currentPGCEpisode(); ok {
		epID = ep.EPID
		s.title = strings.TrimSpace(biliFirstNonEmpty(bp.pgc.Title, bp.video.Title) + " " + biliFirstNonEmpty(ep.LongTitle, ep.Title))
	} else if pg, ok := bp.currentPart(); ok && len(bp.detail.Pages) > 1 {
		s.title += " " + pg.Part
	}
	src, ok := b.svc.(biliHDRSource)
	if ok && src.SDROnly() && b.svc.LoggedIn() && b.svc.CurrentAccount().IsVIP() &&
		(bp.wantQN == 0 || bp.wantQN == 120) && pb.Quality != 125 && pb.Quality != 126 {
		bvid, cid := bp.video.BVID, pb.CID
		s.upgrade = func(ctx context.Context) (string, media.StreamOptions, bool) {
			ctx, cancel := context.WithTimeout(ctx, biliHDRTimeout)
			defer cancel()
			hdr, err := src.HDRPlayURL(ctx, bvid, epID, cid)
			if err != nil {
				log.Printf("bilibili: %s hands over qn=%d, no HDR: %v", bvid, pb.Quality, err)
				return "", media.StreamOptions{}, false
			}
			log.Printf("bilibili: %s hands over qn=%d %s", bvid, hdr.Quality, hdr.DASH.Video.Codecs)
			u, opts := biliExtSource(hdr, client)
			return u, opts, true
		}
	}
	a.extHandoff(s, func() {
		if !bp.paused {
			a.biliTogglePlay()
		}
	})
}

// biliLiveHandoff hands the B 站 live room over at the address it plays.
func (a *app) biliLiveHandoff() {
	b := a.bili
	if b == nil || b.svc == nil || b.live == nil {
		return
	}
	lp := b.live
	if lp.pl.vp == nil || lp.pl.stream >= len(lp.pb.URLs) {
		a.toast = "直播还没开始播放，等它开始播放后再试"
		return
	}
	s := extStream{
		url:   lp.pb.URLs[lp.pl.stream],
		opts:  media.StreamOptions{Headers: lp.pb.MediaHeaders, Client: b.svc.MediaClient()},
		live:  true,
		title: strings.TrimSpace(lp.room.Title + " - " + lp.room.UName),
	}
	a.extHandoff(s, func() {
		if !lp.paused {
			a.biliToggleLivePlay()
		}
	})
}

// ytHandoff hands the YouTube video over as the built-in player streams it:
// the SABR stream, signed and with its PO token, or a live stream's HLS.
func (a *app) ytHandoff() {
	y := a.yt
	if y == nil || y.player == nil {
		return
	}
	yp := y.player
	if yp.pl.vp == nil || (yp.stream.url == "" && yp.stream.opts.SABR == nil) {
		a.toast = "视频还没开始播放，等它开始播放后再试"
		return
	}
	s := yp.stream
	if s.opts.SABR != nil {
		sabr := *s.opts.SABR
		sabr.OnBackoff = nil // the built-in player's countdown, not this one's
		s.opts.SABR = &sabr
	}
	s.title, s.at = ytFirstNonEmpty(yp.video.Title, yp.video.ID), yp.at()
	a.extHandoff(s, func() {
		if !yp.paused {
			a.ytTogglePlay()
		}
	})
}

// rrHandoff hands the 人人 episode, or the trailer, over at the address it plays.
func (a *app) rrHandoff() {
	r := a.rr
	if r == nil || r.svc == nil || r.player == nil {
		return
	}
	rp := r.player
	if rp.pl.vp == nil || strings.TrimSpace(rp.pb.URL) == "" {
		a.toast = "视频还没开始播放，等它开始播放后再试"
		return
	}
	s := extStream{
		url:   rp.pb.URL,
		opts:  media.StreamOptions{Headers: rrPlayerMergeHeaders(r.svc.MediaHeaders(), rp.pb.Headers), Client: r.svc.MediaClient()},
		title: rp.drama.Title,
		at:    rp.at(),
	}
	switch {
	case rp.playingTrailer:
		s.title = strings.TrimSpace(s.title + " " + rp.trailerTitle)
	case rp.currentEpisodeNo() > 0 && len(rp.detail.Episodes) > 1:
		s.title += fmt.Sprintf(" 第%d集", rp.currentEpisodeNo())
	}
	a.extHandoff(s, func() {
		if !rp.paused {
			a.rrTogglePlay()
		}
	})
}

// extPlayerButton is a player bar's 外部播放, which handoff carries out.
func (a *app) extPlayerButton(c *ui.Context, key string, handoff func()) {
	label := "外部播放"
	if p, ok := a.extPlayer(); ok {
		label = "用 " + p.Name + " 打开"
	}
	if iconButton(c.Key(key), iconSpark, 16, white, label).Tooltip(tl(label + "（超分、插帧在 设置 → 通用）")).Clicked() {
		handoff()
	}
}

// extPlayerRow is the unified 外部播放器 row in 设置 → 通用, shared by 抖音, TikTok,
// 红果, B 站, YouTube, 人人 and MyTV. 清空 drops a program picked by hand (#332),
// back to the first player found.
func (a *app) extPlayerRow(c *ui.Context, row func(string, string, func())) {
	ps := a.extPlayers()
	note := "抖音、TikTok、红果、B 站、YouTube、人人与 MyTV 的「外部播放」共用"
	if len(ps) == 0 {
		note = "没找到 mpv、PotPlayer、IINA 或 VLC，点「选择程序」手动指定"
	}
	row("外部播放器", note, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("ext-pick"), tl("选择程序")).Disabled(a.ext.picking).Clicked() {
				a.extPick()
			}
			if a.ext.path != "" && ui.Button(c.Key("ext-clear"), tl("清空")).Clicked() {
				a.ext.id, a.ext.path, a.ext.scanned = "", "", false
				return
			}
			if len(ps) == 0 {
				if ui.Button(c.Key("ext-scan"), tl("重新检测")).Clicked() {
					a.ext.scanned = false
				}
				return
			}
			label, labels := ps[0].Name, make([]string, 0, len(ps))
			for _, p := range ps {
				labels = append(labels, p.Name)
				if p.ID == a.ext.id {
					label = p.Name
				}
			}
			if trSelect(c.Key("ext-player"), &label, labels).Width(132).Label(tl("外部播放器")).Changed() {
				for _, p := range ps {
					if p.Name == label {
						a.ext.id = p.ID
					}
				}
			}
		})
	})
}

type extEnhanceChoice struct {
	id, label string
}

func extUpscaleChoices(goos string) []extEnhanceChoice {
	out := []extEnhanceChoice{{"", "关闭"}, {"hq", "画质超分"}}
	if goos == "windows" {
		out = append(out, extEnhanceChoice{"rtx", "RTX 超分"})
	}
	return append(out, extEnhanceChoice{"anime4k", "Anime4K"})
}

func extPictureChoices(goos string) []extEnhanceChoice {
	out := []extEnhanceChoice{{"", "关闭"}, {"vivid", "清晰增强"}, {"cinema", "鲜艳影院"}}
	if goos == "windows" {
		out = append(out, extEnhanceChoice{"rtx_hdr", "RTX HDR"})
	}
	return out
}

func extInterpChoices() []extEnhanceChoice {
	return []extEnhanceChoice{
		{"", "关闭"},
		{"60", "60 帧"},
		{"90", "90 帧"},
		{"120", "120 帧"},
		{"svp", "SVP 4"},
	}
}

func extChoiceLabels(choices []extEnhanceChoice, cur string) (selected string, labels []string) {
	selected = choices[0].label
	labels = make([]string, len(choices))
	for i, ch := range choices {
		labels[i] = ch.label
		if ch.id == cur {
			selected = ch.label
		}
	}
	return selected, labels
}

func extChoiceID(choices []extEnhanceChoice, label string) string {
	for _, ch := range choices {
		if ch.label == label {
			return ch.id
		}
	}
	return ""
}

// extPlayerAdvRows renders the collapsible 外部播放器高级选项 rows in 设置 → 播放与弹幕:
// MyTV default-external toggle, composable mpv TV enhancements (super
// resolution, picture enhancement, 60/90/120fps / SVP 4 interpolation),
// launch arguments, and quick-fill mpv presets.
func (a *app) extPlayerAdvRows(c *ui.Context, row func(string, string, func()), seg func(key, label, cur string, opts []string, set func(string))) {
	if a.tv != nil {
		row("MyTV 默认使用外部播放器打开", "点播影片选集后直接交给外部播放器，直播频道不受影响", func() {
			on := a.tv.state.DefaultExternalPlayer
			if ui.Switch(c.Key("tv-set-ext-default"), &on).Label(tl("默认使用外部播放器打开开关")).Changed() {
				a.tvToggleDefaultExternal()
			}
		})
	}
	row("启动参数", "交给播放器的选项，对 mpv、VLC、PotPlayer 和自选的程序有效", func() {
		ui.Row(c.Key("ext-args-wrap")).Width(240).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(a.ext.argsBox), pal.focusBorder, pal.searchBorder)).Children(func() {
			ui.TextInputBase(c.Key("ext-args"), &a.ext.args).Bind(&a.ext.argsBox).Grow(1).Placeholder(tl("例如 --fullscreen")).FontSize(12.5).Label(tl("外部播放器启动参数"))
		})
	})
	for _, pr := range extPresets(runtime.GOOS) {
		row(pr.name+"（mpv）", pr.note, func() {
			on := strings.TrimSpace(a.ext.args) == pr.args
			if ui.Button(c.Key("ext-preset:"+pr.name), tl(onOff(on, "已填入", "填入"))).Disabled(on).Clicked() {
				a.ext.args = pr.args
			}
		})
	}
	upChoices := extUpscaleChoices(runtime.GOOS)
	row("超分（mpv）", "自动为外部 mpv 附加超分参数，支持内置画质超分、Windows RTX 超分与 Anime4K", func() {
		cur, labels := extChoiceLabels(upChoices, a.ext.enhance.Upscale)
		seg("extUpscale", "mpv 超分模式选择", cur, labels, func(v string) {
			a.ext.enhance.Upscale = extChoiceID(upChoices, v)
		})
	})
	picChoices := extPictureChoices(runtime.GOOS)
	row("画面增强（mpv）", "锐化、对比度、饱和度与去色带增强；Windows RTX 显卡可选 RTX HDR", func() {
		cur, labels := extChoiceLabels(picChoices, a.ext.enhance.Picture)
		seg("extPicture", "mpv 画面增强模式选择", cur, labels, func(v string) {
			a.ext.enhance.Picture = extChoiceID(picChoices, v)
		})
	})
	interpChoices := extInterpChoices()
	row("补帧（mpv）", "使用 mpv 时间插值将画面平滑至 60 / 90 / 120 帧，或接入 SVP 4 运动补帧", func() {
		cur, labels := extChoiceLabels(interpChoices, a.ext.enhance.Interp)
		seg("extInterp", "mpv 补帧模式选择", cur, labels, func(v string) {
			a.ext.enhance.Interp = extChoiceID(interpChoices, v)
		})
	})
}

// extPick lets the user point at a player detection does not find, as a
// portable mpv, and makes it the one used.
func (a *app) extPick() {
	a.ext.picking = true
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: tl("选择外部播放器")}
	if runtime.GOOS == "windows" {
		opts.Filters = []mygo.FileFilter{{Name: "播放器程序", Extensions: []string{"exe"}}}
	}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		a.post(func() {
			a.ext.picking = false
			if err != nil || len(paths) == 0 {
				return
			}
			a.ext.path, a.ext.id, a.ext.scanned = paths[0], tvbox.CustomPlayerID, false
		})
	}()
}
