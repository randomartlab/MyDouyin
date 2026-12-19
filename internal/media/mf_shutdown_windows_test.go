package media

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsShutdownWaitsForThumbnailReader(t *testing.T) {
	isolatePlayback(t)
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := v.Next(); err != nil {
		t.Fatal(err)
	}
	if ShutdownPlayback(20 * time.Millisecond) {
		t.Error("shutdown passed a live thumbnail reader")
	}
	v.Close()
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown timed out after thumbnail reader closed")
	}
	if _, err := Open(path); err != context.Canceled {
		t.Errorf("metadata read after shutdown: %v", err)
	}
	if _, err := f.Video(); err != context.Canceled {
		t.Errorf("new thumbnail reader after shutdown: %v", err)
	}
}

func TestWindowsShutdownWaitsForStandaloneAudio(t *testing.T) {
	isolatePlayback(t)
	d, err := openFLVReader(bytes.NewReader(readFLVFixture(t, "avc_aac.flv")))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "audio.mp4")
	if err := os.WriteFile(path, muxFramesToFMP4(t, d), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	a, err := f.Audio()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Read(make([]float32, a.Channels())); err != nil {
		t.Fatal(err)
	}
	if ShutdownPlayback(20 * time.Millisecond) {
		t.Error("shutdown passed a live audio reader")
	}
	a.Close()
	if !ShutdownPlayback(5 * time.Second) {
		t.Fatal("shutdown timed out after audio reader closed")
	}
	if _, err := f.Audio(); err != context.Canceled {
		t.Errorf("new audio reader after shutdown: %v", err)
	}
}
