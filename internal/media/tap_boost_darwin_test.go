//go:build darwin && !ios

package media

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// A progressive MP4 asked for 300% with 音量均衡 off takes a tap all the
// same: AVPlayer's own volume stops at 1 and the tap boosts the rest, as it
// plays; back at 100% the player keeps its full volume (#922). The tone is
// at -80 dBFS, boosted to -70: the test stays silent at a 100% volume.
func TestTapBoostsProgressiveMP4OverFullVolume(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow integration test in short mode")
	}
	dir := t.TempDir()
	makeTone(t, dir, "faint", 0.0001, false)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()

	l, err := OpenNativeWithOptions(t.Context(), srv.URL+"/faint.mp4", StreamOptions{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetVolume(3)
	l.SetMuted(false)
	l.Play()
	playerVolume := func() float32 {
		defer autorelease()()
		l.mu.Lock()
		defer l.mu.Unlock()
		return objc.Send[float32](l.player, sel("volume"))
	}
	var st *tapState
	for end := time.Now().Add(7 * time.Second); time.Now().Before(end); time.Sleep(33 * time.Millisecond) {
		if _, err := l.Frame(); err != nil {
			t.Fatal(err)
		}
		if st = tapOf(l); st != nil && st.active.Load() && st.callbacks.Load() > 10 {
			break
		}
	}
	if st == nil || !st.active.Load() {
		t.Fatalf("no tap with audio at 300%% (tap %v)", st != nil)
	}
	if st.enabled.Load() {
		t.Error("the tap levels with 音量均衡 off")
	}
	if got := st.boost.load(); got != 3 {
		t.Errorf("tap boost %v, want 3", got)
	}
	if v := playerVolume(); v != 1 {
		t.Errorf("AVPlayer volume %v at 300%%, want 1 with the tap doing the rest", v)
	}
	l.SetVolume(0.5)
	if got, v := st.boost.load(), playerVolume(); got != 1 || math.Abs(float64(v)-0.5) > 1e-6 {
		t.Errorf("at 50%%: tap boost %v, AVPlayer volume %v; want 1 and 0.5", got, v)
	}
}
