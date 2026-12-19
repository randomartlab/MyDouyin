package app

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"douyin/internal/aisub"
	"douyin/internal/digest"
)

func TestWriteDigestExportDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "digest.txt")
	original := []byte("first export\n")
	if err := writeDigestExport(path, original); err != nil {
		t.Fatalf("first export: %v", err)
	}
	if err := writeDigestExport(path, []byte("replacement\n")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second export error = %v, want os.ErrExist", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("existing export changed: got %q, want %q", got, original)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("temporary export was not cleaned up: %#v", entries)
	}
}

func TestWriteDigestExportConcurrentSameTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "digest.json")
	const writers = 8
	var wg sync.WaitGroup
	wg.Add(writers)
	errs := make(chan error, writers)
	for i := range writers {
		data := []byte{byte('a' + i)}
		go func() {
			defer wg.Done()
			errs <- writeDigestExport(path, data)
		}()
	}
	wg.Wait()
	close(errs)
	var succeeded int
	for err := range errs {
		if err == nil {
			succeeded++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatalf("unexpected write error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful writers = %d, want exactly one", succeeded)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] < 'a' || got[0] >= 'a'+writers {
		t.Fatalf("unexpected published data: %q", got)
	}
}

func TestFetchDySubtitleTrackUsesPublicTrackAndClassifiesRateLimit(t *testing.T) {
	var authHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		if r.Method != http.MethodGet || r.URL.Path != "/track.vtt" {
			t.Errorf("unexpected subtitle request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("WEBVTT\n\n00:00:01.250 --> 00:00:02.700\nhello\n"))
	}))
	defer server.Close()
	cues, err := fetchDySubtitleTrackWithClient(context.Background(), server.URL+"/track.vtt", server.Client())
	if err != nil || len(cues) != 1 || cues[0].From.Milliseconds() != 1250 || cues[0].To.Milliseconds() != 2700 || cues[0].Text != "hello" {
		t.Fatalf("subtitle parse = %#v, %v", cues, err)
	}
	if authHeader != "" {
		t.Fatalf("public subtitle request sent Authorization: %q", authHeader)
	}

	rateLimited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer rateLimited.Close()
	_, err = fetchDySubtitleTrackWithClient(context.Background(), rateLimited.URL+"/track.vtt", rateLimited.Client())
	var statusErr dySubtitleHTTPError
	if !errors.As(err, &statusErr) || statusErr.status != http.StatusTooManyRequests {
		t.Fatalf("429 error = %v", err)
	}
}

func TestFetchDySubtitleTrackDoesNotFollowRedirect(t *testing.T) {
	targetRequests := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetRequests++
		_, _ = w.Write([]byte("WEBVTT\n"))
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/track.vtt", http.StatusFound)
	}))
	defer redirect.Close()
	_, err := fetchDySubtitleTrackWithClient(context.Background(), redirect.URL+"/track.vtt", redirect.Client())
	var statusErr dySubtitleHTTPError
	if !errors.As(err, &statusErr) || statusErr.status != http.StatusFound || targetRequests != 0 {
		t.Fatalf("redirect result: err=%v target requests=%d", err, targetRequests)
	}
}

func TestVideoDigestSRTRequiresCompleteValidTranscript(t *testing.T) {
	partial := digest.Document{Transcript: &digest.Transcript{Complete: false, Cues: []digest.Cue{{StartMs: 1250, EndMs: 2700, Original: "line"}}}}
	if _, err := videoDigestSRT(partial); err == nil {
		t.Fatal("partial transcript was allowed as SRT")
	}
	complete := digest.Document{Transcript: &digest.Transcript{Complete: true, Cues: []digest.Cue{
		{StartMs: -1, EndMs: 1, Original: "invalid"},
		{StartMs: 1250, EndMs: 2700, Original: "source line"},
	}}}
	got, err := videoDigestSRT(complete)
	if err != nil || !bytes.Contains(got, []byte("00:00:01,250 --> 00:00:02,700\nsource line")) || bytes.Contains(got, []byte("invalid")) {
		t.Fatalf("SRT = %q, %v", got, err)
	}
}

func TestValidateDigestSourceRequiresExactPlatformIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  digestSource
		want bool
	}{
		{name: "youtube", src: digestSource{ref: digestVideoRef("youtube", "video", "")}},
		{name: "douyin", src: digestSource{ref: digestVideoRef("douyin", "video", "")}},
		{name: "bilibili with part", src: digestSource{ref: digestVideoRef("bilibili", "BV1abcdefghi", "123")}},
		{name: "bilibili missing part", src: digestSource{ref: digestVideoRef("bilibili", "BV1abcdefghi", "")}, want: true},
		{name: "bilibili malformed video", src: digestSource{ref: digestVideoRef("bilibili", "BV1", "123")}, want: true},
		{name: "missing id", src: digestSource{ref: digestVideoRef("youtube", "", "")}, want: true},
		{name: "unsupported platform", src: digestSource{ref: digestVideoRef("tiktok", "video", "")}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDigestSource(tc.src)
			if (err != nil) != tc.want {
				t.Fatalf("validateDigestSource() error = %v, want error %t", err, tc.want)
			}
		})
	}
}

func TestVideoDigestRejectsStaleResult(t *testing.T) {
	a := &app{posted: make(chan func(), 4)}
	currentVideo := "A"
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	startedB := make(chan struct{})
	seeked := map[string]time.Duration{}
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseA) })

	newSource := func(id string, load func(context.Context) ([]digest.Cue, error)) digestSource {
		return digestSource{
			ref:          digest.VideoRef{Platform: "youtube", ID: id, URL: "https://youtube.test/watch?v=" + id, Title: "title-" + id},
			duration:     5 * time.Second,
			tracks:       []digestTrack{{label: "English", lang: "en", load: load}},
			defaultTrack: 0,
			isCurrent:    func() bool { return currentVideo == id },
			seek:         func(t time.Duration) { seeked[id] = t },
		}
	}

	a.openVideoDigest(newSource("A", func(context.Context) ([]digest.Cue, error) {
		close(startedA)
		<-releaseA
		return []digest.Cue{digest.CueFromTimes(0, time.Second, "stale A")}, nil
	}))
	waitDigestSignal(t, startedA)

	currentVideo = "B"
	a.openVideoDigest(newSource("B", func(context.Context) ([]digest.Cue, error) {
		close(startedB)
		return []digest.Cue{digest.CueFromTimes(1250*time.Millisecond, 2700*time.Millisecond, "current B")}, nil
	}))
	waitDigestSignal(t, startedB)
	receiveDigestPost(t, a.posted)()

	releaseOnce.Do(func() { close(releaseA) })
	receiveDigestPost(t, a.posted)()

	if !a.digest.open || a.digest.doc.Video.ID != "B" || a.digest.doc.Transcript == nil || len(a.digest.doc.Transcript.Cues) != 1 || a.digest.doc.Transcript.Cues[0].Original != "current B" {
		t.Fatalf("stale response replaced the current digest: %#v", a.digest.doc)
	}
	a.digest.source.seek(1250 * time.Millisecond)
	if seeked["A"] != 0 || seeked["B"] != 1250*time.Millisecond {
		t.Fatalf("seek was sent to wrong source: %#v", seeked)
	}
	data, err := digest.Export(a.digest.doc, "txt")
	if err != nil || !bytes.Contains(data, []byte("current B")) || bytes.Contains(data, []byte("stale A")) {
		t.Fatalf("export does not match current video: %q, err=%v", data, err)
	}
}

func TestVideoDigestCloseInvalidatesPendingResult(t *testing.T) {
	a := &app{posted: make(chan func(), 2)}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	a.openVideoDigest(digestSource{
		ref: digest.VideoRef{Platform: "youtube", ID: "video"},
		tracks: []digestTrack{{label: "English", lang: "en", load: func(context.Context) ([]digest.Cue, error) {
			close(started)
			<-release
			return []digest.Cue{digest.CueFromTimes(time.Second, 2*time.Second, "closed response")}, nil
		}}},
		defaultTrack: 0,
		isCurrent:    func() bool { return true },
	})
	waitDigestSignal(t, started)
	a.closeVideoDigest()
	releaseOnce.Do(func() { close(release) })
	receiveDigestPost(t, a.posted)()
	if a.digest.open || a.digest.doc.Transcript != nil {
		t.Fatalf("closed digest accepted a pending response: %#v", a.digest)
	}
}

func TestVideoDigestRejectsSameVideoDifferentPartResult(t *testing.T) {
	a := &app{posted: make(chan func(), 2)}
	currentCID := "100"
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	a.openVideoDigest(digestSource{
		ref: digest.VideoRef{Platform: "bilibili", ID: "BV1abcdefghi", PartID: "100"},
		tracks: []digestTrack{{label: "中文", lang: "zh", load: func(context.Context) ([]digest.Cue, error) {
			close(started)
			<-release
			return []digest.Cue{digest.CueFromTimes(time.Second, 2*time.Second, "wrong part")}, nil
		}}},
		defaultTrack: 0,
		isCurrent:    func() bool { return currentCID == "100" },
	})
	waitDigestSignal(t, started)
	currentCID = "200"
	releaseOnce.Do(func() { close(release) })
	receiveDigestPost(t, a.posted)()
	if a.digest.doc.Transcript != nil {
		t.Fatalf("different Bilibili part populated transcript: %#v", a.digest.doc.Transcript)
	}
}

func newDigestASRConfirmationApp(audio *aisub.StreamSource) *app {
	return &app{
		digestModels: aisub.DigestModels{ASRProfileID: "test-asr", ASRProfiles: []aisub.DigestASRProfile{{ID: "test-asr", Endpoint: aisub.DigestEndpoint{
			BaseURL: "https://asr.example/v1", Model: "test-asr", Auth: "none", ASRFormat: "segments",
		}}}},
		digest: digestState{
			open: true,
			source: digestSource{
				ref:       digest.VideoRef{Platform: "youtube", ID: "video", Title: "A video"},
				duration:  60 * time.Second,
				audio:     func() aisub.StreamSource { return *audio },
				isCurrent: func() bool { return true },
			},
		},
	}
}

func TestDigestASRRequiresExplicitConfirmation(t *testing.T) {
	audio := &aisub.StreamSource{Key: "video-audio", URL: "https://media.example/audio", Duration: 60 * time.Second}
	a := newDigestASRConfirmationApp(audio)
	a.startDigestASR()
	if !a.digest.confirmASR || a.digest.processing || a.digest.processCancel != nil {
		t.Fatalf("first action should only open confirmation: %+v", a.digest)
	}
	if got := a.digest.asrConfirmEstimate; got.MaxRequests != 3 || got.MaxInputMs != 64_000 {
		t.Fatalf("unexpected estimate: %+v", got)
	}
}

func TestDigestASRConfirmationExpiresOnSourceOrSettingsChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*app, *aisub.StreamSource)
	}{
		{name: "source URL", change: func(_ *app, src *aisub.StreamSource) { src.URL += "?quality=2" }},
		{name: "generation", change: func(a *app, _ *aisub.StreamSource) { a.digest.generation++ }},
		{name: "model", change: func(a *app, _ *aisub.StreamSource) { a.digestModels.ASRProfiles[0].Endpoint.Model = "other-model" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audio := &aisub.StreamSource{Key: "video-audio", URL: "https://media.example/audio", Duration: 60 * time.Second}
			a := newDigestASRConfirmationApp(audio)
			a.startDigestASR()
			tc.change(a, audio)
			a.startDigestASR()
			if a.digest.confirmASR || a.digest.processing || a.toast != "视频音轨或识别设置已变化，请重新确认" {
				t.Fatalf("stale confirmation was not rejected: state=%+v toast=%q", a.digest, a.toast)
			}
		})
	}
}

func waitDigestSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for digest loader")
	}
}

func receiveDigestPost(t *testing.T, ch <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-ch:
		return fn
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for posted digest update")
		return nil
	}
}
func digestVideoRef(platform, id, partID string) (ref digest.VideoRef) {
	ref.Platform, ref.ID, ref.PartID = platform, id, partID
	return ref
}
