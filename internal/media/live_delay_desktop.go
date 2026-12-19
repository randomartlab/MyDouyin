//go:build (darwin && !ios) || windows || (linux && !android && !mydouyin_web)

package media

// DelayBuffering reports whether the live stream is still accumulating its
// configured playback delay buffer behind the live edge.
func (l *Live) DelayBuffering() bool {
	if l == nil {
		return false
	}
	return l.loopbackRoute().delayBuffering()
}
