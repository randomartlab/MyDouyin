package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoudnessNormDefaultsOnAndPersistsOptOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tv-settings.json")
	if !openSettings(path).Get().LoudnessNorm {
		t.Fatal("new installs should normalize loudness")
	}
	if err := os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openSettings(path)
	if !store.Get().LoudnessNorm {
		t.Fatal("upgrades should normalize loudness")
	}
	if _, _, err := store.Patch([]byte(`{"loudnessNorm":false}`)); err != nil {
		t.Fatal(err)
	}
	if openSettings(path).Get().LoudnessNorm {
		t.Fatal("explicit opt-out lost on restart")
	}
}

func TestDefaultSpeedMigrationAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tv-settings.json")
	if got := openSettings(path).Get().DefaultSpeed; got != 1 {
		t.Fatalf("new install speed = %v", got)
	}
	for _, raw := range []string{`{}`, `{"defaultSpeed":0}`, `{"defaultSpeed":1.75}`} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := openSettings(path).Get().DefaultSpeed; got != 1 {
			t.Errorf("loaded %s with speed %v, want 1", raw, got)
		}
	}
	store := openSettings(path)
	for _, speed := range []float64{0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3} {
		patch, err := json.Marshal(map[string]float64{"defaultSpeed": speed})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Patch(patch); err != nil {
			t.Fatal(err)
		}
		if got := openSettings(path).Get().DefaultSpeed; got != speed {
			t.Errorf("saved speed = %v, want %v", got, speed)
		}
	}
	if _, _, err := store.Patch([]byte(`{"defaultSpeed":1.75}`)); err == nil || asError(err).Code != "bad_request" {
		t.Errorf("unsupported speed error = %v", err)
	}
	if got := openSettings(path).Get().DefaultSpeed; got != 3 {
		t.Errorf("invalid patch changed saved speed to %v", got)
	}
	if _, _, err := store.Patch([]byte(`{"defaultSpeed":0}`)); err != nil || openSettings(path).Get().DefaultSpeed != 1 {
		t.Errorf("zero should reset speed to 1, err = %v", err)
	}
}

func TestYouTubeQualityPersistsAndRejectsUnknownHeights(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tv-settings.json")
	store := openSettings(path)
	if got := store.Get().YouTubeQuality; got != 0 {
		t.Fatalf("new install YouTube quality = %d, want 自动", got)
	}
	if _, _, err := store.Patch([]byte(`{"youtubeQuality":1440}`)); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(path).Get().YouTubeQuality; got != 1440 {
		t.Fatalf("saved YouTube quality = %d", got)
	}
	if _, _, err := store.Patch([]byte(`{"youtubeQuality":1000}`)); err == nil || asError(err).Code != "bad_request" {
		t.Errorf("unknown height error = %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"youtubeQuality":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(path).Get().YouTubeQuality; got != 0 {
		t.Errorf("damaged YouTube quality loaded as %d, want 自动", got)
	}
}

func TestOpenSettingsLegacyAndFreshPopulateKnownModesWithoutHiding(t *testing.T) {
	// Fresh install (no file on disk).
	fresh := openSettings(filepath.Join(t.TempDir(), "tv-settings.json")).Get()
	if len(fresh.HiddenModes) != 0 {
		t.Fatalf("fresh HiddenModes = %v, want empty", fresh.HiddenModes)
	}
	if fresh.NewModesDisabled {
		t.Fatal("fresh NewModesDisabled = true, want false")
	}
	if fresh.TVBoxUseProxy {
		t.Fatal("fresh TVBoxUseProxy = true, want false")
	}
	if !slices.Equal(fresh.KnownModes, AllModes) {
		t.Fatalf("fresh KnownModes = %v, want %v", fresh.KnownModes, AllModes)
	}

	// Pre-#414 settings.json without hiddenModes / knownModes / newModesDisabled.
	legacyPath := filepath.Join(t.TempDir(), "tv-settings.json")
	if err := os.WriteFile(legacyPath, []byte(`{"theme":"dark","defaultMode":"bili","tiktokRegion":"JP"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy := openSettings(legacyPath).Get()
	if legacy.DefaultMode != ModeBili || legacy.TikTokRegion != "JP" {
		t.Fatalf("legacy fields lost: %+v", legacy)
	}
	if legacy.TVBoxUseProxy {
		t.Fatal("legacy TVBoxUseProxy = true, want false")
	}
	if len(legacy.HiddenModes) != 0 {
		t.Fatalf("legacy upgrade hid modes unexpectedly: %v", legacy.HiddenModes)
	}
	if !slices.Equal(legacy.KnownModes, AllModes) {
		t.Fatalf("legacy KnownModes = %v, want %v", legacy.KnownModes, AllModes)
	}
}

func TestOpenSettingsNewModesDisabledReconcilesUnseenModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tv-settings.json")

	// Simulate an installation that previously knew 8 modes and enabled NewModesDisabled.
	previousKnown := AllModes[:8]
	unseen := AllModes[8:] // ModeFanqie, ModeXimalaya
	raw, err := json.Marshal(Settings{
		DefaultMode:      ModeBili,
		HiddenModes:      []Mode{ModeTikTok},
		NewModesDisabled: true,
		KnownModes:       previousKnown,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	got := openSettings(path).Get()
	for _, m := range unseen {
		if !slices.Contains(got.HiddenModes, m) {
			t.Errorf("unseen mode %s should be auto-hidden when NewModesDisabled=true, got %v", m, got.HiddenModes)
		}
		if !slices.Contains(got.KnownModes, m) {
			t.Errorf("unseen mode %s should be recorded in KnownModes, got %v", m, got.KnownModes)
		}
	}
	if !slices.Contains(got.HiddenModes, ModeTikTok) {
		t.Errorf("existing hidden mode tiktok lost: %v", got.HiddenModes)
	}
	if got.DefaultMode != ModeBili {
		t.Errorf("DefaultMode = %s, want bili", got.DefaultMode)
	}

	// When NewModesDisabled=false, unseen modes are added to KnownModes but remain enabled.
	rawEnabled, err := json.Marshal(Settings{
		DefaultMode:      ModeBili,
		HiddenModes:      []Mode{ModeTikTok},
		NewModesDisabled: false,
		KnownModes:       previousKnown,
	})
	if err != nil {
		t.Fatal(err)
	}
	pathEnabled := filepath.Join(dir, "tv-settings-enabled.json")
	if err := os.WriteFile(pathEnabled, rawEnabled, 0o600); err != nil {
		t.Fatal(err)
	}
	gotEnabled := openSettings(pathEnabled).Get()
	for _, m := range unseen {
		if slices.Contains(gotEnabled.HiddenModes, m) {
			t.Errorf("unseen mode %s should stay enabled when NewModesDisabled=false, got %v", m, gotEnabled.HiddenModes)
		}
		if !slices.Contains(gotEnabled.KnownModes, m) {
			t.Errorf("unseen mode %s should be recorded in KnownModes, got %v", m, gotEnabled.KnownModes)
		}
	}

	// Never auto-hide the last remaining visible mode even if every previously known mode was hidden.
	allPrevHidden := make([]Mode, len(previousKnown))
	copy(allPrevHidden, previousKnown)
	rawAllPrev, err := json.Marshal(Settings{
		DefaultMode:      ModeTVBox,
		HiddenModes:      allPrevHidden,
		NewModesDisabled: true,
		KnownModes:       previousKnown,
	})
	if err != nil {
		t.Fatal(err)
	}
	pathGuard := filepath.Join(dir, "tv-settings-guard.json")
	if err := os.WriteFile(pathGuard, rawAllPrev, 0o600); err != nil {
		t.Fatal(err)
	}
	gotGuard := openSettings(pathGuard).Get()
	if len(gotGuard.HiddenModes) >= len(AllModes) {
		t.Fatalf("all modes hidden after reconciliation: %v", gotGuard.HiddenModes)
	}
	if slices.Contains(gotGuard.HiddenModes, gotGuard.DefaultMode) {
		t.Fatalf("DefaultMode %s is hidden in %v", gotGuard.DefaultMode, gotGuard.HiddenModes)
	}
}

func TestSettingsPatchHiddenModesValidationAndDefaultFallback(t *testing.T) {
	c := startCore(t, Config{})

	// Deduplicates HiddenModes and falls back DefaultMode when DefaultMode is hidden.
	var s Settings
	st := call(t, c, "PUT", "/api/v1/settings", map[string]any{
		"hiddenModes":      []string{"tvbox", "tiktok", "tvbox"},
		"newModesDisabled": true,
	}, &s)
	if st != 200 {
		t.Fatalf("status = %d, want 200", st)
	}
	wantHidden := []Mode{ModeTVBox, ModeTikTok}
	if !slices.Equal(s.HiddenModes, wantHidden) {
		t.Fatalf("HiddenModes = %v, want %v", s.HiddenModes, wantHidden)
	}
	if !s.NewModesDisabled {
		t.Fatal("NewModesDisabled = false, want true")
	}
	if s.DefaultMode == ModeTVBox || slices.Contains(s.HiddenModes, s.DefaultMode) {
		t.Fatalf("DefaultMode %s should have moved to first visible mode, hidden=%v", s.DefaultMode, s.HiddenModes)
	}
	if s.DefaultMode != ModeBili {
		t.Fatalf("DefaultMode = %s, want bili", s.DefaultMode)
	}

	// A mode no longer there (a removed plugin, still in a client's whole
	// settings) is dropped from hiddenModes, and the rest still saves (#879).
	var stale Settings
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{
		"hiddenModes":  []string{"tvbox", "bogus", "tiktok"},
		"defaultSpeed": 1.5,
	}, &stale); st != 200 {
		t.Fatalf("stale hidden mode: status=%d", st)
	}
	if !slices.Equal(stale.HiddenModes, wantHidden) || stale.DefaultSpeed != 1.5 {
		t.Fatalf("stale hidden mode: hidden=%v speed=%v", stale.HiddenModes, stale.DefaultSpeed)
	}

	// A default mode that is not there is still refused.
	var env struct{ Error Error }
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{
		"defaultMode": "bogus",
	}, &env); st != 400 || env.Error.Code != "bad_request" {
		t.Fatalf("unknown default mode: status=%d err=%+v", st, env.Error)
	}

	// Rejects hiding all 10 modes.
	allIDs := make([]string, len(AllModes))
	for i, m := range AllModes {
		allIDs[i] = string(m)
	}
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{
		"hiddenModes": allIDs,
	}, &env); st != 400 || env.Error.Code != "bad_request" {
		t.Fatalf("hiding all modes: status=%d err=%+v", st, env.Error)
	}

	// Stored settings remain untouched after rejected patches.
	var afterReject Settings
	call(t, c, "GET", "/api/v1/settings", nil, &afterReject)
	if !slices.Equal(afterReject.HiddenModes, wantHidden) {
		t.Fatalf("HiddenModes mutated after rejected patch: %v", afterReject.HiddenModes)
	}

	// Clearing hiddenModes re-enables all platforms.
	var cleared Settings
	if st := call(t, c, "PUT", "/api/v1/settings", map[string]any{
		"hiddenModes": []string{},
	}, &cleared); st != 200 || len(cleared.HiddenModes) != 0 {
		t.Fatalf("clearing hiddenModes: status=%d hidden=%v", st, cleared.HiddenModes)
	}
	var fetched Settings
	call(t, c, "GET", "/api/v1/settings", nil, &fetched)
	if len(fetched.HiddenModes) != 0 {
		t.Fatalf("GET after clearing hiddenModes: %v", fetched.HiddenModes)
	}
}

func TestShortVideoScaleDefaultsPersistenceAndValidation(t *testing.T) {
	// Fresh install defaults to fit_center.
	freshPath := filepath.Join(t.TempDir(), "tv-settings.json")
	if got := openSettings(freshPath).Get().ShortVideoScale; got != VideoScaleFitCenter {
		t.Fatalf("fresh ShortVideoScale = %q, want %q", got, VideoScaleFitCenter)
	}

	// Legacy file without shortVideoScale normalizes to fit_center.
	legacyPath := filepath.Join(t.TempDir(), "legacy-settings.json")
	if err := os.WriteFile(legacyPath, []byte(`{"theme":"dark","defaultMode":"hongguo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(legacyPath).Get().ShortVideoScale; got != VideoScaleFitCenter {
		t.Fatalf("legacy ShortVideoScale = %q, want %q", got, VideoScaleFitCenter)
	}

	// Corrupted/unknown persisted value normalizes to fit_center on open.
	corruptPath := filepath.Join(t.TempDir(), "corrupt-settings.json")
	if err := os.WriteFile(corruptPath, []byte(`{"shortVideoScale":"bogus_scale"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(corruptPath).Get().ShortVideoScale; got != VideoScaleFitCenter {
		t.Fatalf("unknown persisted ShortVideoScale = %q, want %q", got, VideoScaleFitCenter)
	}

	// Valid patch persists across openSettings for all 4 modes.
	storePath := filepath.Join(t.TempDir(), "persisted-settings.json")
	st := openSettings(storePath)
	allModes := []string{
		VideoScaleFitCenter,
		VideoScaleFitTop,
		VideoScaleCropZoom,
		VideoScaleStretchFill,
	}
	for _, mode := range allModes {
		patch, err := json.Marshal(map[string]any{"shortVideoScale": mode})
		if err != nil {
			t.Fatal(err)
		}
		_, cur, err := st.Patch(patch)
		if err != nil {
			t.Fatalf("Patch(%q) failed: %v", mode, err)
		}
		if cur.ShortVideoScale != mode {
			t.Fatalf("Patch(%q) returned %q", mode, cur.ShortVideoScale)
		}
		reloaded := openSettings(storePath).Get()
		if reloaded.ShortVideoScale != mode {
			t.Fatalf("reloaded ShortVideoScale = %q, want %q", reloaded.ShortVideoScale, mode)
		}
	}

	// Empty string normalizes to fit_center over HTTP PUT /api/v1/settings.
	c := startCore(t, Config{})
	var s Settings
	if status := call(t, c, "PUT", "/api/v1/settings", map[string]any{"shortVideoScale": VideoScaleFitTop}, &s); status != 200 || s.ShortVideoScale != VideoScaleFitTop {
		t.Fatalf("PUT fit_top: status=%d got=%q", status, s.ShortVideoScale)
	}
	if status := call(t, c, "PUT", "/api/v1/settings", map[string]any{"shortVideoScale": ""}, &s); status != 200 || s.ShortVideoScale != VideoScaleFitCenter {
		t.Fatalf("PUT empty shortVideoScale: status=%d got=%q, want %q", status, s.ShortVideoScale, VideoScaleFitCenter)
	}

	// Set to stretch_fill, then verify unknown value is rejected with 400 without mutating saved state.
	if status := call(t, c, "PUT", "/api/v1/settings", map[string]any{"shortVideoScale": VideoScaleStretchFill}, &s); status != 200 || s.ShortVideoScale != VideoScaleStretchFill {
		t.Fatalf("PUT stretch_fill: status=%d got=%q", status, s.ShortVideoScale)
	}
	var env struct{ Error Error }
	if status := call(t, c, "PUT", "/api/v1/settings", map[string]any{"shortVideoScale": "invalid_zoom"}, &env); status != 400 || env.Error.Code != "bad_request" {
		t.Fatalf("PUT unknown shortVideoScale: status=%d err=%+v", status, env.Error)
	}
	var after Settings
	call(t, c, "GET", "/api/v1/settings", nil, &after)
	if after.ShortVideoScale != VideoScaleStretchFill {
		t.Fatalf("ShortVideoScale mutated after rejected patch: got %q, want %q", after.ShortVideoScale, VideoScaleStretchFill)
	}
}

func TestPhonePlaybackSettingsDefaultsPersistenceAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tv-settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(path).Get(); got.TapToPause != TapToPauseDouble || got.BackgroundPlayback {
		t.Fatalf("legacy file: tapToPause=%q backgroundPlayback=%v, want double/false", got.TapToPause, got.BackgroundPlayback)
	}
	st := openSettings(path)
	if _, _, err := st.Patch([]byte(`{"tapToPause":"single","backgroundPlayback":true}`)); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(path).Get(); got.TapToPause != TapToPauseSingle || !got.BackgroundPlayback {
		t.Fatalf("reloaded: tapToPause=%q backgroundPlayback=%v, want single/true", got.TapToPause, got.BackgroundPlayback)
	}
	if _, cur, err := st.Patch([]byte(`{"tapToPause":"triple"}`)); err == nil || cur.TapToPause != TapToPauseSingle {
		t.Fatalf("unknown tapToPause: err=%v kept=%q", err, cur.TapToPause)
	}
	if _, cur, err := st.Patch([]byte(`{"tapToPause":""}`)); err != nil || cur.TapToPause != TapToPauseDouble {
		t.Fatalf("empty tapToPause: err=%v got=%q, want double", err, cur.TapToPause)
	}
	if err := os.WriteFile(path, []byte(`{"tapToPause":"bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := openSettings(path).Get().TapToPause; got != TapToPauseDouble {
		t.Fatalf("unknown persisted tapToPause = %q, want double", got)
	}
}
