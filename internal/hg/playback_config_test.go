package hg

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func generateTestEd25519Keypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv, base64.StdEncoding.EncodeToString(pub)
}

func signRawPayloadForTest(t *testing.T, priv ed25519.PrivateKey, payloadJSON string) []byte {
	t.Helper()
	payload := []byte(payloadJSON)
	sig := ed25519.Sign(priv, payload)
	env := SignedPlaybackConfig{
		Payload:   base64.StdEncoding.EncodeToString(payload),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("Marshal signed envelope: %v", err)
	}
	return raw
}

func TestPlaybackConfigKeys(t *testing.T) {
	pub, err := ParseEd25519PublicKey(DefaultPlaybackConfigPublicKey)
	if err != nil {
		t.Fatalf("ParseEd25519PublicKey(default): %v", err)
	}
	if len(pub) != ed25519.PublicKeySize {
		t.Fatalf("default public key size = %d, want %d", len(pub), ed25519.PublicKeySize)
	}

	genPub, genPriv, pubB64 := generateTestEd25519Keypair(t)
	privB64 := base64.StdEncoding.EncodeToString(genPriv)

	parsedPub, err := ParseEd25519PublicKey("  " + pubB64 + "\n")
	if err != nil || !slices.Equal(parsedPub, genPub) {
		t.Fatalf("ParseEd25519PublicKey round-trip failed: err=%v", err)
	}
	parsedPriv, err := ParseEd25519PrivateKey("  " + privB64 + "\n")
	if err != nil || !slices.Equal(parsedPriv, genPriv) {
		t.Fatalf("ParseEd25519PrivateKey round-trip failed: err=%v", err)
	}

	if _, err := ParseEd25519PublicKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("expected error for short public key")
	}
	if _, err := ParseEd25519PrivateKey(base64.StdEncoding.EncodeToString(genPub)); err == nil {
		t.Fatal("expected error for 32-byte private key")
	}
}

func TestPlaybackConfigSignVerifyRoundTripAndDefaults(t *testing.T) {
	pub, priv, _ := generateTestEd25519Keypair(t)

	partial := PlaybackConfig{
		SchemaVersion: 1,
		Revision:      2,
		UpdatedAt:     "2026-12-02T08:00:00Z",
		Routes:        []PlaybackRoute{RouteVideoTab, RouteLegacy},
		FlagsHex:      "0405",
	}
	signed, err := SignPlaybackConfig(partial, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig: %v", err)
	}

	got, err := VerifyPlaybackConfig(signed, pub)
	if err != nil {
		t.Fatalf("VerifyPlaybackConfig: %v", err)
	}

	def := DefaultPlaybackConfig()
	if got.SchemaVersion != 1 || got.Revision != 2 {
		t.Fatalf("schema/revision = %d/%d, want 1/2", got.SchemaVersion, got.Revision)
	}
	if !slices.Equal(got.Routes, []PlaybackRoute{RouteVideoTab, RouteLegacy}) {
		t.Fatalf("routes = %v, want [video_tab legacy]", got.Routes)
	}
	wantFlags := [8]byte{0x04, 0x05, 0, 0, 0, 0, 0, 0}
	if got.Flags() != wantFlags {
		t.Fatalf("Flags() = %x, want %x", got.Flags(), wantFlags)
	}
	if got.PathFor(RouteV5Player) != def.V5PlayerPath ||
		got.PathFor(RouteV5) != def.V5Path ||
		got.PathFor(RouteVideoTab) != def.VideoTabPath ||
		got.PathFor(RouteLegacy) != def.LegacyPath {
		t.Fatalf("default paths not merged: %+v", got)
	}
	if got.StatusValue() != 369 {
		t.Fatalf("StatusValue() = %d, want 369", got.StatusValue())
	}
	if got.DeviceLevelValue() != 1 {
		t.Fatalf("DeviceLevelValue() = %d, want 1", got.DeviceLevelValue())
	}
	if got.VersionCode != "74332" || got.VersionName != "7.4.3.32" {
		t.Fatalf("default version not merged: code=%q name=%q", got.VersionCode, got.VersionName)
	}

	zeroStatus := int64(0)
	zeroDevice := 0
	explicit := PlaybackConfig{
		SchemaVersion: 1,
		Revision:      3,
		Routes:        []PlaybackRoute{RouteV5},
		V5Path:        "/novel/player/multi_video_model/v2/",
		FlagsHex:      "0102030405060708",
		Status:        &zeroStatus,
		DeviceLevel:   &zeroDevice,
		VersionCode:   "74532",
		VersionName:   "7.4.5.32",
	}
	signedExplicit, err := SignPlaybackConfig(explicit, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig(explicit): %v", err)
	}
	gotExplicit, err := VerifyPlaybackConfig(signedExplicit, pub)
	if err != nil {
		t.Fatalf("VerifyPlaybackConfig(explicit): %v", err)
	}
	if gotExplicit.StatusValue() != 0 {
		t.Fatalf("explicit StatusValue() = %d, want 0", gotExplicit.StatusValue())
	}
	if gotExplicit.DeviceLevelValue() != 0 {
		t.Fatalf("explicit DeviceLevelValue() = %d, want 0", gotExplicit.DeviceLevelValue())
	}
	if gotExplicit.Flags() != ([8]byte{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatalf("explicit 8-byte Flags() = %x", gotExplicit.Flags())
	}
	if gotExplicit.PathFor(RouteV5) != "/novel/player/multi_video_model/v2/" {
		t.Fatalf("explicit V5Path = %q", gotExplicit.PathFor(RouteV5))
	}

	sameEffective := clonePlaybackConfig(got)
	sameEffective.Revision = 99
	sameEffective.UpdatedAt = "2027-01-01T00:00:00Z"
	sameEffective.FlagsHex = "0405000000000000"
	if !got.Equal(sameEffective) {
		t.Fatal("Equal should be true when effective playback fields match")
	}
	diffEffective := clonePlaybackConfig(got)
	diffEffective.VersionCode = "74532"
	if got.Equal(diffEffective) {
		t.Fatal("Equal should be false when VersionCode differs")
	}
}

func TestPlaybackConfigRejectsTamperedOrWrongKey(t *testing.T) {
	pub, priv, _ := generateTestEd25519Keypair(t)
	otherPub, _, _ := generateTestEd25519Keypair(t)

	signed, err := SignPlaybackConfig(DefaultPlaybackConfig(), priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig: %v", err)
	}

	if _, err := VerifyPlaybackConfig(signed, otherPub); err == nil {
		t.Fatal("expected VerifyPlaybackConfig to reject wrong public key")
	}

	var env SignedPlaybackConfig
	if err := json.Unmarshal(signed, &env); err != nil {
		t.Fatalf("Unmarshal envelope: %v", err)
	}
	payloadBytes, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		t.Fatalf("DecodeString payload: %v", err)
	}
	tamperedEnv := SignedPlaybackConfig{
		Payload:   base64.StdEncoding.EncodeToString(append(payloadBytes, ' ')),
		Signature: env.Signature,
	}
	tamperedRaw, err := json.Marshal(tamperedEnv)
	if err != nil {
		t.Fatalf("Marshal tampered: %v", err)
	}
	if _, err := VerifyPlaybackConfig(tamperedRaw, pub); err == nil {
		t.Fatal("expected VerifyPlaybackConfig to reject tampered payload")
	}

	sigBytes, _ := base64.StdEncoding.DecodeString(env.Signature)
	sigBytes[0] ^= 0xff
	badSigEnv := SignedPlaybackConfig{
		Payload:   env.Payload,
		Signature: base64.StdEncoding.EncodeToString(sigBytes),
	}
	badSigRaw, _ := json.Marshal(badSigEnv)
	if _, err := VerifyPlaybackConfig(badSigRaw, pub); err == nil {
		t.Fatal("expected VerifyPlaybackConfig to reject corrupted signature")
	}
}

func TestPlaybackConfigBoundaryRejections(t *testing.T) {
	pub, priv, _ := generateTestEd25519Keypair(t)

	cases := []struct {
		name    string
		payload string
	}{
		{
			name:    "schema_version_zero",
			payload: `{"schema_version":0,"revision":1,"routes":["v5_player"]}`,
		},
		{
			name:    "schema_version_two",
			payload: `{"schema_version":2,"revision":1,"routes":["v5_player"]}`,
		},
		{
			name:    "negative_revision",
			payload: `{"schema_version":1,"revision":-1,"routes":["v5_player"]}`,
		},
		{
			name:    "empty_routes",
			payload: `{"schema_version":1,"revision":1,"routes":[]}`,
		},
		{
			name:    "unknown_route",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player","magic"]}`,
		},
		{
			name:    "duplicate_route",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player","v5_player"]}`,
		},
		{
			name:    "external_url_path",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"v5_player_path":"https://evil.test/novel/player/v1"}`,
		},
		{
			name:    "path_traversal",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"v5_player_path":"/novel/player/../x"}`,
		},
		{
			name:    "query_string_in_path",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"legacy_path":"/novel/player/video_model/v1/?a=1"}`,
		},
		{
			name:    "fragment_in_path",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"video_tab_path":"/reading/bookapi/video_tab#frag"}`,
		},
		{
			name:    "scheme_embedded_in_path",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"v5_path":"/novel/player/http://evil.test"}`,
		},
		{
			name:    "whitespace_in_path",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"v5_path":"/novel/player/v1 bad"}`,
		},
		{
			name:    "path_too_long",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"v5_path":"/novel/player/` + strings.Repeat("a", 150) + `"}`,
		},
		{
			name:    "flags_hex_1_byte",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"flags_hex":"00"}`,
		},
		{
			name:    "flags_hex_3_bytes",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"flags_hex":"040506"}`,
		},
		{
			name:    "flags_hex_non_hex",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"flags_hex":"zzzz"}`,
		},
		{
			name:    "status_negative",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"status":-1}`,
		},
		{
			name:    "status_too_large",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"status":100001}`,
		},
		{
			name:    "device_level_negative",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"device_level":-1}`,
		},
		{
			name:    "device_level_too_large",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"device_level":11}`,
		},
		{
			name:    "version_code_non_digit",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"version_code":"7.4.3"}`,
		},
		{
			name:    "version_code_too_long",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"version_code":"12345678901"}`,
		},
		{
			name:    "version_name_invalid_chars",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"version_name":"7.4.3-beta"}`,
		},
		{
			name:    "version_name_too_long",
			payload: `{"schema_version":1,"revision":1,"routes":["v5_player"],"version_name":"1.2.3.4.5.6.7.8.9.100"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signed := signRawPayloadForTest(t, priv, tc.payload)
			if _, err := VerifyPlaybackConfig(signed, pub); err == nil {
				t.Fatalf("expected VerifyPlaybackConfig to reject %s", tc.name)
			}
		})
	}

	bad := DefaultPlaybackConfig()
	bad.V5PlayerPath = "https://evil.test/novel/player/v1"
	if _, err := SignPlaybackConfig(bad, priv); err == nil {
		t.Fatal("expected SignPlaybackConfig to reject disallowed path")
	}

	oversized := make([]byte, playbackConfigMaxBytes+1)
	if _, err := VerifyPlaybackConfig(oversized, pub); err == nil {
		t.Fatal("expected VerifyPlaybackConfig to reject oversized payload")
	}
}

func TestPlaybackConfigStoreUpgradesOnlyRevisionOneDefaults(t *testing.T) {
	pub, priv, pubB64 := generateTestEd25519Keypair(t)
	old := PlaybackConfig{SchemaVersion: 1, Revision: 1, Routes: []PlaybackRoute{RouteV5Player, RouteVideoTab, RouteLegacy}}
	custom := old
	custom.FlagsHex = "0400"
	later := old
	later.Revision = 3
	current := PlaybackConfig{SchemaVersion: 1, Revision: 2, Routes: []PlaybackRoute{RouteV5Player, RouteV5, RouteVideoTab, RouteLegacy}}
	for _, tc := range []struct {
		name         string
		signed, want PlaybackConfig
	}{
		{"original", old, current},
		{"custom", custom, custom},
		{"later", later, later},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := SignPlaybackConfig(tc.signed, priv)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(raw)
			}))
			defer srv.Close()
			path := filepath.Join(t.TempDir(), playbackConfigFile)
			store := newPlaybackConfigStore(srv.URL, pubB64, path, srv.Client())
			got, err := store.RefreshNow(t.Context())
			if err != nil || got.Revision != tc.want.Revision || !got.Equal(tc.want) {
				t.Errorf("refresh = %+v, %v, want %+v", got, err, tc.want)
			}
			cached, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			verified, err := VerifyPlaybackConfig(cached, pub)
			if err != nil || verified.Revision != tc.signed.Revision || !verified.Equal(tc.signed) {
				t.Fatalf("signed cache = %+v, %v, want %+v", verified, err, tc.signed)
			}
			got = newPlaybackConfigStore("-", pubB64, path, nil).Current()
			if got.Revision != tc.want.Revision || !got.Equal(tc.want) {
				t.Errorf("restart = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPlaybackConfigStoreStartupDiskCache(t *testing.T) {
	_, priv, pubB64 := generateTestEd25519Keypair(t)

	cached := DefaultPlaybackConfig()
	cached.Revision = 5
	cached.Routes = []PlaybackRoute{RouteVideoTab, RouteV5Player}
	cached.FlagsHex = "0400"
	signed, err := SignPlaybackConfig(cached, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig: %v", err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	diskPath := filepath.Join(t.TempDir(), playbackConfigFile)
	if err := os.WriteFile(diskPath, signed, 0o600); err != nil {
		t.Fatalf("WriteFile cache: %v", err)
	}

	store := newPlaybackConfigStore(srv.URL, pubB64, diskPath, srv.Client())
	if hits.Load() != 0 {
		t.Fatalf("newPlaybackConfigStore made %d network requests, want 0", hits.Load())
	}
	got := store.Current()
	if !got.Equal(cached) || got.Revision != 5 {
		t.Fatalf("startup Current() = %+v, want cached rev 5", got)
	}

	got.Routes[0] = RouteLegacy
	if store.Current().Routes[0] != RouteVideoTab {
		t.Fatal("Current() returned aliased Routes slice")
	}

	tamperedPath := filepath.Join(t.TempDir(), playbackConfigFile)
	tampered := append([]byte(nil), signed...)
	tampered[len(tampered)-4] ^= 0x01
	if err := os.WriteFile(tamperedPath, tampered, 0o600); err != nil {
		t.Fatalf("WriteFile tampered: %v", err)
	}
	tamperedStore := newPlaybackConfigStore("-", pubB64, tamperedPath, nil)
	if !tamperedStore.Current().Equal(DefaultPlaybackConfig()) {
		t.Fatalf("tampered cache replaced defaults: %+v", tamperedStore.Current())
	}
}

func TestPlaybackConfigStoreRefreshCooldownAndFallback(t *testing.T) {
	_, priv, pubB64 := generateTestEd25519Keypair(t)
	_, wrongPriv, _ := generateTestEd25519Keypair(t)

	rev2 := DefaultPlaybackConfig()
	rev2.Revision = 2
	rev2.Routes = []PlaybackRoute{RouteVideoTab, RouteLegacy}
	rev2.FlagsHex = "0400"
	rev2Raw, err := SignPlaybackConfig(rev2, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig(rev2): %v", err)
	}

	rev3 := DefaultPlaybackConfig()
	rev3.Revision = 3
	rev3.Routes = []PlaybackRoute{RouteV5, RouteLegacy}
	rev3.VersionCode = "74532"
	rev3.VersionName = "7.4.5.32"
	rev3Raw, err := SignPlaybackConfig(rev3, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig(rev3): %v", err)
	}

	wrongKeyRaw, err := SignPlaybackConfig(DefaultPlaybackConfig(), wrongPriv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig(wrong): %v", err)
	}

	var (
		mu         sync.Mutex
		statusCode = http.StatusOK
		body       = rev2Raw
		hits       int
		sawNoCache bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		if r.Header.Get("Cache-Control") == "no-cache" {
			sawNoCache = true
		}
		code := statusCode
		respBody := body
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = w.Write(respBody)
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	diskPath := filepath.Join(t.TempDir(), playbackConfigFile)
	store := newPlaybackConfigStore(srv.URL, pubB64, diskPath, srv.Client())
	store.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	cfg, changed := store.RefreshOnFailure(context.Background())
	if !changed || !cfg.Equal(rev2) || cfg.Revision != 2 {
		t.Fatalf("first RefreshOnFailure = (rev=%d, changed=%v), want (rev=2, true)", cfg.Revision, changed)
	}
	mu.Lock()
	if hits != 1 || !sawNoCache {
		t.Fatalf("hits=%d sawNoCache=%v, want 1 and true", hits, sawNoCache)
	}
	body = rev3Raw
	mu.Unlock()

	reloaded := newPlaybackConfigStore("-", pubB64, diskPath, nil)
	if !reloaded.Current().Equal(rev2) || reloaded.Current().Revision != 2 {
		t.Fatalf("reloaded cache = %+v, want rev2", reloaded.Current())
	}

	advance(30 * time.Second)
	cfg, changed = store.RefreshOnFailure(context.Background())
	if changed || !cfg.Equal(rev2) {
		t.Fatalf("cooldown RefreshOnFailure = (rev=%d, changed=%v), want (rev=2, false)", cfg.Revision, changed)
	}
	mu.Lock()
	if hits != 1 {
		t.Fatalf("cooldown hit server: hits=%d, want 1", hits)
	}
	mu.Unlock()

	advance(playbackConfigForceCooldown)
	cfg, changed = store.RefreshOnFailure(context.Background())
	if !changed || !cfg.Equal(rev3) || cfg.Revision != 3 {
		t.Fatalf("post-cooldown RefreshOnFailure = (rev=%d, changed=%v), want (rev=3, true)", cfg.Revision, changed)
	}

	rev4Same := clonePlaybackConfig(rev3)
	rev4Same.Revision = 4
	rev4SameRaw, err := SignPlaybackConfig(rev4Same, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig(rev4Same): %v", err)
	}
	mu.Lock()
	body = rev4SameRaw
	mu.Unlock()
	advance(playbackConfigForceCooldown)
	cfg, changed = store.RefreshOnFailure(context.Background())
	if changed || !cfg.Equal(rev3) || cfg.Revision != 4 {
		t.Fatalf("metadata-only RefreshOnFailure = (rev=%d, changed=%v), want (rev=4, false)", cfg.Revision, changed)
	}

	mu.Lock()
	statusCode = http.StatusInternalServerError
	body = []byte("boom")
	mu.Unlock()
	advance(playbackConfigForceCooldown)
	cfg, changed = store.RefreshOnFailure(context.Background())
	if changed || !cfg.Equal(rev3) {
		t.Fatalf("HTTP 500 RefreshOnFailure = (rev=%d, changed=%v), want (rev=3, false)", cfg.Revision, changed)
	}
	if _, err := store.RefreshNow(context.Background()); err == nil {
		t.Fatal("expected RefreshNow to return error on HTTP 500")
	}
	if !store.Current().Equal(rev3) {
		t.Fatal("HTTP 500 clobbered last-known-good config")
	}

	mu.Lock()
	statusCode = http.StatusOK
	body = wrongKeyRaw
	mu.Unlock()
	advance(playbackConfigForceCooldown)
	cfg, changed = store.RefreshOnFailure(context.Background())
	if changed || !cfg.Equal(rev3) {
		t.Fatalf("bad-sig RefreshOnFailure = (rev=%d, changed=%v), want (rev=3, false)", cfg.Revision, changed)
	}
	if _, err := store.RefreshNow(context.Background()); err == nil {
		t.Fatal("expected RefreshNow to return error on bad signature")
	}
	reloadedAfterBad := newPlaybackConfigStore("-", pubB64, diskPath, nil)
	if !reloadedAfterBad.Current().Equal(rev3) {
		t.Fatalf("bad-sig response corrupted disk cache: %+v", reloadedAfterBad.Current())
	}
}

func TestPlaybackConfigStoreMaybeRefreshAsync(t *testing.T) {
	_, priv, pubB64 := generateTestEd25519Keypair(t)

	updated := DefaultPlaybackConfig()
	updated.Revision = 4
	updated.Routes = []PlaybackRoute{RouteLegacy}
	raw, err := SignPlaybackConfig(updated, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig: %v", err)
	}

	var hits atomic.Int32
	fetched := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		select {
		case fetched <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	diskPath := filepath.Join(t.TempDir(), playbackConfigFile)
	store := newPlaybackConfigStore(srv.URL, pubB64, diskPath, srv.Client())
	store.MaybeRefreshAsync()
	store.MaybeRefreshAsync()

	select {
	case <-fetched:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async refresh")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.Current().Equal(updated) {
			if _, err := os.Stat(diskPath); err == nil {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !store.Current().Equal(updated) {
		t.Fatalf("Current() after MaybeRefreshAsync = %+v, want rev 4", store.Current())
	}
	if _, err := os.Stat(diskPath); err != nil {
		t.Fatalf("disk cache not written after MaybeRefreshAsync: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("MaybeRefreshAsync hits = %d, want 1", hits.Load())
	}
}
