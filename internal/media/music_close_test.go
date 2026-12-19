//go:build (darwin && !ios) || (linux && !android && !mydouyin_web) || windows

package media

import "testing"

// #940: a Music that never opened closes as a no-op instead of panicking.
func TestNilMusicCloseIsNoop(t *testing.T) {
	var m *Music
	m.Close()
}
