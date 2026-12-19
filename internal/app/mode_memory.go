package app

// Page stacks, positions and pause state belong to the players. Only the
// main window's presentation is shared. Each plugin ID has its own appMode.
type modeStage uint8

const (
	modeStageNormal modeStage = iota
	modeStageTheater
	modeStageFullScreen
)

type modeMemory struct {
	stage       modeStage
	theaterPrev bool // layout to return to on a second fullscreen toggle (#24)
}

// A suspended player has no decoder. Check its page and retained player
// instead, both when leaving and after the destination has swapped in.
func (a *app) canRestoreModeStage() bool {
	if !a.showsPlayer() {
		return false
	}
	switch a.mode {
	case modeDouyin, modeTikTok:
		p := a.cur()
		return p.idx >= 0 && p.idx < len(p.list) && p.list[p.idx] != nil
	case modeHongguo:
		return a.hg.player != nil
	case modeBili:
		return a.biliPlaying() && a.bili.player != nil || a.biliLivePlaying() && a.bili.live != nil
	case modeYouTube:
		return a.yt.player != nil
	case modeRenren:
		return a.rr.player != nil
	case modeTVBox:
		return a.tv.player != nil && a.tv.player.ext != tvExtHanded
	case modeLive:
		return true
	default:
		p := a.activePlugin()
		return p != nil && p.player != nil && !p.player.isAudioStage()
	}
}

func (a *app) rememberModeStage() {
	if a.split.on {
		return
	}
	var m modeMemory
	switch {
	case a.fullScreen():
		m.stage, m.theaterPrev = modeStageFullScreen, a.theaterPrev
	case a.theater && !a.autoTheater:
		m.stage = modeStageTheater
	}
	if m.stage == modeStageNormal || !a.canRestoreModeStage() {
		delete(a.modeMemory, a.mode)
		return
	}
	if a.modeMemory == nil {
		a.modeMemory = make(map[appMode]modeMemory)
	}
	a.modeMemory[a.mode] = m
}

func (a *app) resumeMainMode(next appMode, returning bool) {
	// Stream openers capture pauseOnOpen synchronously, before launching
	// their workers. Limit the retained pause to this reopen so a new video
	// or episode still starts normally. Short feeds and live cells own pause.
	if !a.isShortVideo() && next != modeLive && a.showsPlayer() {
		_, playing := a.mainPlayControl()
		a.reopeningPaused = !playing
	}
	a.enterMode(next)
	a.reopeningPaused = false

	var m modeMemory
	if returning && !a.split.on && a.canRestoreModeStage() {
		m = a.modeMemory[a.mode]
	}
	a.applyModeStage(m)
}

func (a *app) applyModeStage(m modeMemory) {
	// Avoid an OS exit/enter animation between two fullscreen players.
	if full := m.stage == modeStageFullScreen; full != a.fullScreen() {
		a.setFullScreen(full)
	}
	a.theater = m.stage != modeStageNormal
	a.theaterPrev, a.autoTheater = m.theaterPrev, false
}
