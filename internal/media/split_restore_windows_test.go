//go:build windows

package media

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func openTestMP4Live(t *testing.T) (l *Live, route *proxyRoute, proxyURL string, cleanup func()) {
	t.Helper()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}))
	proxyURL, rel, err := localProxy.registerOptions(t.Context(), cdn.URL+"/stream.mp4", StreamOptions{}, true)
	if err != nil {
		cdn.Close()
		t.Fatal(err)
	}
	route = localProxy.routeOf(proxyURL)
	if route == nil {
		rel()
		cdn.Close()
		t.Fatal("missing proxy route")
	}
	// The initial engine must not read the proxy while we install route.mp4.
	oldVP, err := openVideoFile(path)
	if err != nil {
		rel()
		cdn.Close()
		t.Fatal(err)
	}
	fixture, _ := mp4SplitFixture("mp4a", false, 2*vodHeadCacheSize)
	mp4 := newMP4Split(route, fixture[:vodHeadCacheSize], int64(len(fixture)), route.openMP4Range)
	if mp4 == nil {
		oldVP.Close()
		rel()
		cdn.Close()
		t.Fatal("newMP4Split returned nil")
	}
	mp4.active.Store(true)
	route.mp4 = mp4
	base := strings.TrimSuffix(proxyURL, "stream.mp4")
	route.setPlayerURL(base + mp4SplitVideo)

	l = newLive(oldVP, rel, true, StreamOptions{})
	l.diagRoute = route
	l.paused = false
	l.split = &splitAudio{
		mp4:    &mp4Sound{proxy: mp4},
		native: proxyURL,
	}
	cleanup = func() {
		l.Close()
		cdn.Close()
	}
	return l, route, proxyURL, cleanup
}

// Live.Sync must never block the UI thread while restoreNative opens the
// fallback native Media Foundation player, and mp4Split must be disabled
// before stream.mp4 is opened so Media Foundation gets the clean native route (#393).
func TestRestoreNativeDoesNotBlockSyncOnSlowUpstream(t *testing.T) {
	l, route, proxyURL, cleanup := openTestMP4Live(t)
	defer cleanup()

	oldVP := l.Player()
	var openCalls atomic.Int32
	origOpen := openNativeVideoURL
	openNativeVideoURL = func(pu string) (*ui.VideoPlayer, error) {
		openCalls.Add(1)
		time.Sleep(1500 * time.Millisecond)
		return origOpen(pu)
	}
	defer func() { openNativeVideoURL = origOpen }()

	// Trigger fallback with route.mp4.failed still false (as when audio stalls
	// or Source Reader fails): restoreNative must disable mp4Split before
	// opening proxyURL, otherwise stream.mp4 would serve the synthetic fixture.
	l.mu.Lock()
	l.split.stalled = true
	l.mu.Unlock()

	start := time.Now()
	l.Sync()
	firstSync := time.Since(start)
	t.Logf("first Sync() after restore trigger: %v", firstSync)
	if firstSync >= 50*time.Millisecond {
		t.Fatalf("first Sync() blocked for %v, want < 50ms", firstSync)
	}

	// Subsequent frames while restoring must also stay O(1) and not re-launch.
	secondStart := time.Now()
	l.Sync()
	secondSync := time.Since(secondStart)
	t.Logf("second Sync() while restoring: %v", secondSync)
	if secondSync >= 50*time.Millisecond {
		t.Fatalf("second Sync() blocked for %v, want < 50ms", secondSync)
	}

	// Poll Sync() until the background open finishes and UI-thread Sync swaps
	// in the real Media Foundation player.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		l.Sync()
		if vp := l.Player(); vp != nil && vp != oldVP {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	newVP := l.Player()
	if newVP == nil || newVP == oldVP {
		t.Fatal("Live.Player() did not switch to restored native VideoPlayer")
	}
	if calls := openCalls.Load(); calls != 1 {
		t.Fatalf("openNativeVideoURL called %d times, want 1", calls)
	}
	if route.mp4.active.Load() {
		t.Fatal("mp4Split remained active after restoreNative")
	}
	if route.mp4.playCtx.Err() == nil {
		t.Fatal("mp4Split playCtx was not canceled by restoreNative")
	}
	if got := route.loggedPlayerURL(); got != proxyURL {
		t.Fatalf("route playerURL = %q, want %q", got, proxyURL)
	}
	route.mp4.mu.Lock()
	blocks := len(route.mp4.blocks)
	route.mp4.mu.Unlock()
	if blocks != 0 {
		t.Fatalf("stream.mp4 hit mp4Split (%d blocks allocated), want 0", blocks)
	}
	l.mu.Lock()
	splitAfter := l.split
	l.mu.Unlock()
	if splitAfter != nil {
		t.Fatal("l.split was not cleared after native restore")
	}

	// Verify the swapped real Media Foundation player actually loads and plays
	// silent.mp4 through the bypassed native proxy route.
	playDeadline := time.Now().Add(6 * time.Second)
	var dur, pos time.Duration
	for time.Now().Before(playDeadline) {
		l.Sync()
		if err := newVP.Err(); err != nil {
			t.Fatalf("restored native VideoPlayer errored: %v", err)
		}
		dur = newVP.Duration()
		pos = newVP.Position()
		if dur > 0 && pos > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("restored native player dur=%v pos=%v err=%v", dur, pos, newVP.Err())
	if dur <= 0 || pos <= 0 {
		t.Fatalf("restored native player did not advance playback: dur=%v pos=%v ready=%v", dur, pos, newVP.Ready())
	}
}

// Closing Live while restoreNative is still opening in the background must
// neither block Close nor leak/crash when the background open finishes (#393).
func TestRestoreNativeCloseWhileOpeningInFlight(t *testing.T) {
	isolatePlayback(t)
	l, _, _, cleanup := openTestMP4Live(t)
	defer cleanup()

	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	origOpen := openNativeVideoURL
	openNativeVideoURL = func(pu string) (*ui.VideoPlayer, error) {
		close(entered)
		<-release
		defer close(finished)
		return origOpen(pu)
	}
	defer func() { openNativeVideoURL = origOpen }()

	l.mu.Lock()
	l.split.mp4.failed.Store(true)
	l.mu.Unlock()

	start := time.Now()
	l.Sync()
	if took := time.Since(start); took >= 50*time.Millisecond {
		t.Fatalf("Sync() blocked for %v, want < 50ms", took)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("background restore did not start")
	}

	closeStart := time.Now()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(closeStart); took >= 500*time.Millisecond {
		t.Fatalf("Close() blocked for %v while restore was in flight", took)
	}

	if ShutdownPlayback(20 * time.Millisecond) {
		t.Error("shutdown did not wait for the native open")
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("background restore did not finish after release")
	}
	if l.Player() != nil {
		t.Fatal("closed Live regained a player after background restore finished")
	}
}

// Closing Live after background open finished but before the next Sync swaps
// in restoredVP must close the staged player without leaking it (#393).
func TestRestoreNativeCloseBeforeSwapClosesRestoredPlayer(t *testing.T) {
	l, _, _, cleanup := openTestMP4Live(t)
	defer cleanup()

	l.mu.Lock()
	l.split.stalled = true
	l.mu.Unlock()

	l.Sync()
	deadline := time.Now().Add(5 * time.Second)
	var staged *ui.VideoPlayer
	for time.Now().Before(deadline) {
		l.mu.Lock()
		if l.split != nil {
			staged = l.split.restoredVP
		}
		l.mu.Unlock()
		if staged != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if staged == nil {
		t.Fatal("background restore did not stage restoredVP")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if l.Player() != nil {
		t.Fatal("closed Live still returned a player")
	}
}

func TestRestoreNativeFailureSurfacesAndStopsRetrying(t *testing.T) {
	l, _, _, cleanup := openTestMP4Live(t)
	defer cleanup()

	want := errors.New("simulated native open failure")
	var calls atomic.Int32
	done := make(chan struct{})
	origOpen := openNativeVideoURL
	openNativeVideoURL = func(string) (*ui.VideoPlayer, error) {
		calls.Add(1)
		defer close(done)
		return nil, want
	}
	defer func() { openNativeVideoURL = origOpen }()

	l.mu.Lock()
	l.split.stalled = true
	l.mu.Unlock()

	l.Sync()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("background restore did not run")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := l.Frame(); errors.Is(err, want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	l.Sync()
	l.Sync()
	if _, err := l.Frame(); !errors.Is(err, want) {
		t.Fatalf("Frame error = %v, want %v", err, want)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("openNativeVideoURL called %d times after failure, want 1", got)
	}
}
