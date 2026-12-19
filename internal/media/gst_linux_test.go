//go:build linux && !android

package media

import (
	"image"
	"io"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestEnvTruthy(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"1", "true", "TRUE", "yes", "on", " 1 "} {
		if !envTruthy(v) {
			t.Fatalf("envTruthy(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"", "0", "false", "no", "off"} {
		if envTruthy(v) {
			t.Fatalf("envTruthy(%q) = true, want false", v)
		}
	}
}

func TestLinuxHWCodecProbe(t *testing.T) {
	t.Logf("detected: PreferH264=%v HEVC=%v AV1=%v SABR_AV1=%v",
		PreferH264, SupportsHEVCHardware(), SupportsAV1Hardware(), SABRSupportsAV1())
	if PreferH264 != !SupportsHEVCHardware() {
		t.Fatalf("PreferH264=%v does not match !SupportsHEVCHardware()=%v", PreferH264, !SupportsHEVCHardware())
	}
}

type oneFrameDecoder struct {
	sent bool
}

func (d *oneFrameDecoder) Next() (ui.VideoFrame, error) {
	if d.sent {
		return ui.VideoFrame{}, io.EOF
	}
	d.sent = true
	return ui.VideoFrame{
		Image:    image.NewRGBA(image.Rect(0, 0, 2, 2)),
		Duration: 33 * time.Millisecond,
	}, nil
}

func (d *oneFrameDecoder) Rewind() error {
	d.sent = false
	return nil
}

func TestLiveSyncReappliesMuteAndVolumeOnReady(t *testing.T) {
	vp, err := ui.NewVideoPlayer(&oneFrameDecoder{})
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	defer vp.Close()
	vp.Pause()

	l := newLive(vp, nil, true, StreamOptions{})
	defer l.Close()

	l.SetMuted(false)
	l.SetVolume(0.75)
	l.Play()

	// Simulate GStreamer latching muted/zero volume while prerolling before
	// Ready() is observed by Sync().
	vp.SetMuted(true)
	vp.SetVolume(0)

	l.Sync()

	if vp.Muted() {
		t.Fatal("expected Live.Sync to re-apply unmuted state when player becomes ready")
	}
	if got := vp.Volume(); got != 0.75 {
		t.Fatalf("vp.Volume() = %v, want 0.75", got)
	}
}
