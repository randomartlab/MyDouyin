package app

// stageWheel is what the plain wheel does over 抖音's and TikTok's
// picture (#972): step to another video, turn the sound up or down, or
// one on each half of the picture. Held Alt does the other of the two
// where the pointer is. Ctrl/⌘ + wheel still zooms (#484, #965), and
// what lies outside the picture, as the comments, scrolls as it did.
type stageWheel string

const (
	stageWheelVideo      stageWheel = "" // the default, as before #972
	stageWheelVolume     stageWheel = "volume"
	stageWheelLeftVideo  stageWheel = "leftVideo"  // left half steps, right half the sound
	stageWheelLeftVolume stageWheel = "leftVolume" // left half the sound, right half steps
)

// stageWheels are the choices in 设置, each with which half of the
// picture it has turn the sound.
var stageWheels = []struct {
	wheel             stageWheel
	label             string
	leftVol, rightVol bool
}{
	{stageWheelVideo, "切换视频", false, false},
	{stageWheelVolume, "调节音量", true, true},
	{stageWheelLeftVideo, "左切视频 / 右调音量", false, true},
	{stageWheelLeftVolume, "左调音量 / 右切视频", true, false},
}

// parseStageWheel reads a saved choice; anything else is the default.
func parseStageWheel(s string) stageWheel {
	for _, w := range stageWheels {
		if string(w.wheel) == s {
			return w.wheel
		}
	}
	return stageWheelVideo
}

func (w stageWheel) label() string {
	for _, sw := range stageWheels {
		if sw.wheel == w {
			return sw.label
		}
	}
	return stageWheels[0].label
}

// volumeAt reports whether a wheel turn at x across a picture width wide
// turns the sound rather than stepping videos, alt held or not.
func (w stageWheel) volumeAt(x, width float32, alt bool) bool {
	for _, sw := range stageWheels {
		if sw.wheel == w {
			return (x < width/2 && sw.leftVol || x >= width/2 && sw.rightVol) != alt
		}
	}
	return alt
}
