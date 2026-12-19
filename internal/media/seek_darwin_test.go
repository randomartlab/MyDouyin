//go:build darwin && !ios

package media

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

func TestAVPlayerBoostWithMeasuredLoudness(t *testing.T) {
	dir := t.TempDir()
	makeTone(t, dir, "boost", 0.5, false)
	opts := StreamOptions{SplitMP4Audio: true, LoudnessNorm: true, Loudness: NewLoudnessMeta(-6, 0.5)}
	warm := PreloadStream(t.Context(), "file://"+filepath.Join(dir, "boost.mp4"), opts)
	if warm == nil {
		t.Fatal("could not preload video")
	}
	l, err := warm.OpenContext(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetVolume(testVolume)
	l.SetMuted(false)
	for _, speed := range []float64{1, 2, 3, 1} {
		l.SetSpeed(speed)
		if _, err := l.Next(); err != nil {
			t.Fatal(err)
		}
		if tapOf(l) != nil || playerGainDB(l) >= 0 {
			t.Fatalf("at %gx expected measured gain on AVPlayer without an audio tap", speed)
		}
	}
}

func TestAVPlayerSeekAndBoost(t *testing.T) {
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenVideo(t.Context(), "file://"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := l.Next(); err != nil {
		t.Fatal(err)
	}
	l.Pause()
	l.Seek(100 * time.Millisecond)
	for i := 2; i <= 10; i++ {
		l.Seek(l.Position() + 100*time.Millisecond)
		if got, want := l.Position(), time.Duration(i)*100*time.Millisecond; got < want-time.Millisecond || got > want+time.Millisecond {
			t.Errorf("tap %d: position %v, want %v", i, got, want)
			break
		}
	}
	l.SetSpeed(2)
	l.Play()
	for deadline := time.Now().Add(3 * time.Second); l.Seeking(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("seek never landed")
		}
	}
	if at := l.Position(); at < 990*time.Millisecond || at > 1200*time.Millisecond {
		t.Errorf("last tap landed at %v", at)
	}
	// Release between completion and the next Frame poll.
	l.SetSpeed(1)
	defer autorelease()()
	if got := objc.Send[float32](l.player, sel("rate")); got != 1 {
		t.Fatalf("rate after release = %v, want 1", got)
	}
}
