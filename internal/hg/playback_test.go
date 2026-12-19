package hg

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/beilunyang/openhongguo/sdk"
)

func newHermeticPlaybackClient(t *testing.T, cfg Config, apiURL string) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.fallbackBase = apiURL
	c.sdk, err = sdk.NewClient(sdk.Options{
		Transport:      newSDKTransport(true),
		ProfileStore:   c.profiles,
		APIOrigin:      apiURL,
		RegisterOrigin: apiURL,
		DeviceResets:   sdk.Int(0),
	})
	if err != nil {
		t.Fatalf("sdk.NewClient: %v", err)
	}
	return c
}

func simpleVideoModelJSON(t *testing.T, streamURL string) string {
	t.Helper()
	return videoModelJSON(t, streamURL, "h264")
}

func videoModelJSON(t *testing.T, streamURL, codec string) string {
	t.Helper()
	return mustJSON(t, map[string]any{
		"video_id":       "v-test",
		"video_duration": 60,
		"url_expire":     1999999999,
		"video_list": []any{
			map[string]any{
				"main_url": streamURL,
				"video_meta": map[string]any{
					"definition": "720p",
					"codec_type": codec,
					"vwidth":     720,
					"vheight":    1280,
					"bitrate":    1200000,
				},
			},
		},
	})
}

func TestResolvePlaybackFallsBackToVideoTabOnEmpty200(t *testing.T) {
	const epID = "7100000000000701"
	var (
		mu          sync.Mutex
		routeHits   []string
		vtQuery     string
		vtHeaders   http.Header
		vtMethod    string
		legacyCount atomic.Int32
	)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == defaultV5PlayerPath, r.URL.Path == defaultV5Path:
			mu.Lock()
			routeHits = append(routeHits, r.URL.Path)
			mu.Unlock()
			w.Header().Set("X-Tt-Logid", "log-v5-empty-200")
			w.Header().Set("Server-Timing", "inner;dur=12")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultVideoTabPath:
			mu.Lock()
			routeHits = append(routeHits, r.URL.Path)
			vtMethod = r.Method
			vtQuery = r.URL.RawQuery
			vtHeaders = r.Header.Clone()
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"code": 0,
				"data": map[string]any{
					"video_model_data": map[string]any{
						epID: map[string]any{
							"video_model": simpleVideoModelJSON(t, "https://cdn.example/video-tab-720.mp4"),
						},
					},
				},
			}
			_, _ = w.Write([]byte(mustJSON(t, resp)))
		case r.URL.Path == defaultLegacyPath:
			legacyCount.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()

	c := newHermeticPlaybackClient(t, Config{
		ProfileDir:        t.TempDir(),
		Direct:            true,
		PlaybackConfigURL: "-",
	}, apiSrv.URL)

	pb, err := c.ResolvePlayback(context.Background(), epID)
	if err != nil {
		t.Fatalf("ResolvePlayback error = %v", err)
	}
	if len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/video-tab-720.mp4" {
		t.Fatalf("unexpected playback streams: %+v", pb.Streams)
	}
	if legacyCount.Load() != 0 {
		t.Fatalf("legacy route was called %d times, want 0", legacyCount.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(routeHits, []string{defaultV5PlayerPath, defaultV5Path, defaultVideoTabPath}) {
		t.Fatalf("routeHits = %v, want [v5_player v5 video_tab]", routeHits)
	}
	if vtMethod != http.MethodGet {
		t.Fatalf("video_tab method = %s, want GET", vtMethod)
	}
	if strings.Contains(vtQuery, "ts=") || !strings.Contains(vtQuery, "_rticket=") {
		t.Fatalf("video_tab query must include _rticket and omit ts: %s", vtQuery)
	}
	for _, wantParam := range []string{
		"aid=8662",
		"app_name=novelread",
		"version_code=74332",
		"version_name=7.4.3.32",
		"device_platform=android",
		"video_id=" + epID,
		"video_id_type=0",
		"device_level=1",
		"need_all_video_definition=1",
		"need_mp4_align=0",
		"use_os_player=0",
		"video_platform=1024",
		"source=0",
		"from_video_id=",
	} {
		if !strings.Contains(vtQuery, wantParam) {
			t.Fatalf("video_tab query missing %q: %s", wantParam, vtQuery)
		}
	}
	if vtHeaders.Get("X-Medusa") == "" || vtHeaders.Get("X-Helios") == "" || vtHeaders.Get("X-Khronos") == "" {
		t.Fatalf("video_tab missing V5 signature headers: %v", vtHeaders)
	}
	for _, forbidden := range []string{"Content-Type", "X-Ss-Stub", "Content-Encoding", "Cookie", "X-Tt-Token"} {
		if v := vtHeaders.Get(forbidden); v != "" {
			t.Fatalf("video_tab GET sent forbidden header %s=%q", forbidden, v)
		}
	}
}

// #141: video_tab answers with bytevc2 only, which Windows cannot decode,
// where legacy answers the same episode with a codec it can. An empty codec
// stands for a route answering an empty 200, as for a device the gateway no
// longer accepts: that has to surface as the gateway error, whose reset-device
// button gets v5_player's bytevc1 back, not as the codec failure.
func TestPlaybackMissingOnPreferredRouteKeepsContentType(t *testing.T) {
	for _, path := range []string{defaultLegacyPath, defaultVideoTabPath} {
		t.Run(path, func(t *testing.T) {
			var calls atomic.Int32
			model := simpleVideoModelJSON(t, "https://cdn.example/episode.mp4")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.Contains(r.URL.Path, "device_register"):
					io.WriteString(w, `{"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
				case r.URL.Path == path:
					if calls.Add(1) > 1 {
						io.WriteString(w, `{"code":101000}`)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"video_model": model}})
				case r.URL.Path == defaultV5PlayerPath:
					if calls.Load() > 0 {
						json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"1004": map[string]any{"7100000000000702": map[string]any{"video_model": model}}}})
					}
				}
			}))
			defer srv.Close()
			c := newHermeticPlaybackClient(t, Config{Direct: true, PlaybackConfigURL: "-"}, srv.URL)
			for _, id := range []string{"7100000000000701", "7100000000000702"} {
				pb, err := c.ResolvePlayback(t.Context(), id)
				if err != nil || !HasDecodableStream(pb) || pb.EpisodeID != id {
					t.Fatalf("episode %s failed: %v", id, err)
				}
			}
			if calls.Load() != 2 {
				t.Fatalf("preferred route calls = %d, want 2", calls.Load())
			}
		})
	}
}

func TestPlaybackNegotiatesOnlyRoutesWithUnsupportedStreams(t *testing.T) {
	for _, tc := range []struct {
		path   string
		status int
	}{
		{defaultVideoTabPath, http.StatusOK},
		{defaultLegacyPath, http.StatusOK},
		{defaultVideoTabPath, http.StatusTooManyRequests},
	} {
		t.Run(tc.path+http.StatusText(tc.status), func(t *testing.T) {
			const id = "7100000000000703"
			var calls, empty atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.Contains(r.URL.Path, "device_register"):
					io.WriteString(w, `{"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
				case r.URL.Path == tc.path:
					calls.Add(1)
					osPlayer := r.URL.Query().Get("use_os_player") == "1"
					if tc.path == defaultLegacyPath {
						var body struct {
							Biz struct {
								OS bool `json:"use_os_player"`
							} `json:"biz_param"`
						}
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						osPlayer = body.Biz.OS
					}
					codec := "bytevc2"
					if osPlayer {
						if tc.status != http.StatusOK {
							w.WriteHeader(tc.status)
							return
						}
						codec = "bytevc1"
					}
					data := map[string]any{"video_model": videoModelJSON(t, "https://cdn.example/compatible.mp4", codec)}
					if tc.path == defaultVideoTabPath {
						data = map[string]any{"video_model_data": map[string]any{id: data}}
					}
					json.NewEncoder(w).Encode(map[string]any{"data": data})
				case r.URL.Path == defaultV5PlayerPath, r.URL.Path == defaultV5Path, r.URL.Path == defaultVideoTabPath, r.URL.Path == defaultLegacyPath:
					empty.Add(1)
				}
			}))
			defer srv.Close()
			c := newHermeticPlaybackClient(t, Config{Direct: true, PlaybackConfigURL: "-"}, srv.URL)
			pb, err := c.ResolvePlayback(t.Context(), id)
			if tc.status == http.StatusTooManyRequests {
				if !errors.Is(err, sdk.ErrRateLimited) {
					t.Fatalf("expected rate limit, got %v", err)
				}
			} else if err != nil || !HasDecodableStream(pb) || pb.EpisodeID != id {
				t.Fatalf("no playable stream: %v", err)
			}
			if calls.Load() != 2 || empty.Load() != 3 {
				t.Fatalf("calls=%d empty=%d", calls.Load(), empty.Load())
			}
		})
	}
}

func TestResolvePlaybackSkipsRouteWithOnlyUndecodableStreams(t *testing.T) {
	for _, tc := range []struct {
		name        string
		v5Codec     string
		legacyCodec string
		wantURL     string
	}{
		{"later route decodable", "", "bytevc1", "https://cdn.example/legacy-720.mp4"},
		{"no route decodable", "bytevc2", "bytevc2", "https://cdn.example/v5-720.mp4"},
		{"device rejected by the gateway", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const epID = "7100000000000703"
			apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "device_register"):
					_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
				case r.URL.Path == defaultV5PlayerPath, r.URL.Path == defaultV5Path:
					if tc.v5Codec == "" {
						w.WriteHeader(http.StatusOK)
						return
					}
					_, _ = w.Write([]byte(mustJSON(t, map[string]any{"code": 0, "data": map[string]any{"video_model_data": map[string]any{
						epID: map[string]any{"video_model": videoModelJSON(t, "https://cdn.example/v5-720.mp4", tc.v5Codec)},
					}}})))
				case r.URL.Path == defaultVideoTabPath:
					_, _ = w.Write([]byte(mustJSON(t, map[string]any{"code": 0, "data": map[string]any{"video_model_data": map[string]any{
						epID: map[string]any{"video_model": videoModelJSON(t, "https://cdn.example/video-tab-720.mp4", "bytevc2")},
					}}})))
				case r.URL.Path == defaultLegacyPath:
					if tc.legacyCodec == "" {
						w.WriteHeader(http.StatusOK)
						return
					}
					_, _ = w.Write([]byte(mustJSON(t, map[string]any{"code": 0, "data": map[string]any{
						"video_model": videoModelJSON(t, "https://cdn.example/legacy-720.mp4", tc.legacyCodec),
					}})))
				default:
					_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
				}
			}))
			defer apiSrv.Close()

			c := newHermeticPlaybackClient(t, Config{ProfileDir: t.TempDir(), Direct: true, PlaybackConfigURL: "-"}, apiSrv.URL)
			pb, err := c.ResolvePlayback(context.Background(), epID)
			if tc.wantURL == "" {
				if info := ClassifyError(err); !info.CanResetDevice {
					t.Fatalf("ResolvePlayback = %+v, %v; want the gateway error offering a device reset", pb.Streams, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolvePlayback error = %v", err)
			}
			if len(pb.Streams) != 1 || pb.Streams[0].URL != tc.wantURL {
				t.Fatalf("streams = %+v, want only %s", pb.Streams, tc.wantURL)
			}
		})
	}
}

func TestResolvePlaybackFallsBackToLegacyWithArgusOnEmpty200(t *testing.T) {
	const epID = "7100000000000702"
	var (
		mu          sync.Mutex
		routeHits   []string
		legacyHdrs  http.Header
		legacyBody  []byte
		legacyQuery string
	)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == defaultV5PlayerPath, r.URL.Path == defaultV5Path:
			mu.Lock()
			routeHits = append(routeHits, r.URL.Path)
			mu.Unlock()
			w.Header().Set("X-Tt-Logid", "log-v5-empty")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultVideoTabPath:
			mu.Lock()
			routeHits = append(routeHits, r.URL.Path)
			mu.Unlock()
			w.Header().Set("X-Tt-Logid", "log-vt-empty")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultLegacyPath:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			routeHits = append(routeHits, r.URL.Path)
			legacyHdrs = r.Header.Clone()
			legacyBody = body
			legacyQuery = r.URL.RawQuery
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"code": 0,
				"data": map[string]any{
					"video_model": simpleVideoModelJSON(t, "https://cdn.example/legacy-720.mp4"),
				},
			}
			_, _ = w.Write([]byte(mustJSON(t, resp)))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()

	c := newHermeticPlaybackClient(t, Config{
		ProfileDir:        t.TempDir(),
		Direct:            true,
		PlaybackConfigURL: "-",
	}, apiSrv.URL)

	pb, err := c.ResolvePlayback(context.Background(), epID)
	if err != nil {
		t.Fatalf("ResolvePlayback error = %v", err)
	}
	if len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/legacy-720.mp4" {
		t.Fatalf("unexpected playback streams: %+v", pb.Streams)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(routeHits, []string{defaultV5PlayerPath, defaultV5Path, defaultVideoTabPath, defaultLegacyPath}) {
		t.Fatalf("routeHits = %v, want [v5_player v5 video_tab legacy]", routeHits)
	}
	if !strings.Contains(legacyQuery, "ts=") || !strings.Contains(legacyQuery, "_rticket=") {
		t.Fatalf("legacy query missing ts/_rticket: %s", legacyQuery)
	}
	if legacyHdrs.Get("Content-Encoding") != "" {
		t.Fatalf("legacy request should send plain JSON, got Content-Encoding=%q", legacyHdrs.Get("Content-Encoding"))
	}
	if legacyHdrs.Get("Cookie") != "" || legacyHdrs.Get("X-Tt-Token") != "" {
		t.Fatalf("legacy request leaked credentials: cookie=%q token=%q", legacyHdrs.Get("Cookie"), legacyHdrs.Get("X-Tt-Token"))
	}

	var reqBody struct {
		VideoID  string `json:"video_id"`
		BizParam struct {
			VideoIDType   int  `json:"video_id_type"`
			NeedAll       bool `json:"need_all_video_definition"`
			VideoPlatform int  `json:"video_platform"`
		} `json:"biz_param"`
	}
	if err := json.Unmarshal(legacyBody, &reqBody); err != nil {
		t.Fatalf("legacy body is not valid JSON: %v (%q)", err, string(legacyBody))
	}
	if reqBody.VideoID != epID || reqBody.BizParam.VideoIDType != 0 || !reqBody.BizParam.NeedAll || reqBody.BizParam.VideoPlatform != 3 {
		t.Fatalf("unexpected legacy body: %+v", reqBody)
	}

	argusRaw, err := base64.StdEncoding.DecodeString(legacyHdrs.Get("X-Argus"))
	if err != nil || len(argusRaw) < 64 || argusRaw[0] != 0xf2 || argusRaw[1] != 0x81 {
		t.Fatalf("invalid x-argus header (err=%v len=%d prefix=%x)", err, len(argusRaw), argusRaw[:min(2, len(argusRaw))])
	}
	ladonRaw, err := base64.StdEncoding.DecodeString(legacyHdrs.Get("X-Ladon"))
	if err != nil || len(ladonRaw) < 20 || (len(ladonRaw)-4)%16 != 0 {
		t.Fatalf("invalid x-ladon header (err=%v len=%d)", err, len(ladonRaw))
	}
	for _, hdr := range []string{"X-Medusa", "X-Helios", "X-Gorgon", "X-Khronos", "X-Ss-Stub"} {
		if legacyHdrs.Get(hdr) == "" {
			t.Fatalf("legacy request missing %s header", hdr)
		}
	}
}

func TestResolvePlaybackRefreshesSignedR2ConfigOnEmpty200(t *testing.T) {
	const epID = "7100000000000703"
	_, priv, pubB64 := generateTestEd25519Keypair(t)

	refreshedCfg := DefaultPlaybackConfig()
	refreshedCfg.Revision = 7
	refreshedCfg.Routes = []PlaybackRoute{RouteV5}
	refreshedCfg.FlagsHex = "0400"
	refreshedCfg.VersionCode = "74532"
	refreshedCfg.VersionName = "7.4.5.32"
	signedRaw, err := SignPlaybackConfig(refreshedCfg, priv)
	if err != nil {
		t.Fatalf("SignPlaybackConfig: %v", err)
	}

	var r2Hits atomic.Int32
	r2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2Hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(signedRaw)
	}))
	defer r2Srv.Close()

	var (
		mu        sync.Mutex
		pathsHit  []string
		v5Query   string
		v5Headers http.Header
		v5Body    []byte
	)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == defaultV5PlayerPath, r.URL.Path == defaultVideoTabPath, r.URL.Path == defaultLegacyPath,
			r.URL.Path == defaultV5Path && r.URL.Query().Get("version_code") != refreshedCfg.VersionCode:
			mu.Lock()
			pathsHit = append(pathsHit, r.URL.Path)
			mu.Unlock()
			w.Header().Set("X-Tt-Logid", "log-default-blocked")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultV5Path:
			zr, zerr := gzip.NewReader(r.Body)
			if zerr != nil {
				t.Errorf("v5 gzip reader: %v", zerr)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(zr)
			_ = zr.Close()
			mu.Lock()
			pathsHit = append(pathsHit, r.URL.Path)
			v5Query = r.URL.RawQuery
			v5Headers = r.Header.Clone()
			v5Body = body
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"code": 0,
				"data": map[string]any{
					"1004": map[string]any{
						epID: map[string]any{
							"video_model": simpleVideoModelJSON(t, "https://cdn.example/r2-refreshed-720.mp4"),
						},
					},
				},
			}
			_, _ = w.Write([]byte(mustJSON(t, resp)))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()

	dir := t.TempDir()
	c := newHermeticPlaybackClient(t, Config{
		ProfileDir:              dir,
		Direct:                  true,
		PlaybackConfigURL:       r2Srv.URL,
		PlaybackConfigPublicKey: pubB64,
	}, apiSrv.URL)

	pb, err := c.ResolvePlayback(context.Background(), epID)
	if err != nil {
		t.Fatalf("ResolvePlayback after R2 config refresh error = %v", err)
	}
	if len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/r2-refreshed-720.mp4" {
		t.Fatalf("unexpected playback streams: %+v", pb.Streams)
	}
	if r2Hits.Load() != 1 {
		t.Fatalf("r2Hits = %d, want 1", r2Hits.Load())
	}

	gotCfg := c.CurrentPlaybackConfig()
	if gotCfg.Revision != 7 || !gotCfg.Equal(refreshedCfg) {
		t.Fatalf("CurrentPlaybackConfig() = %+v, want rev 7 matching refreshedCfg", gotCfg)
	}

	mu.Lock()
	wantPaths := []string{defaultV5PlayerPath, defaultV5Path, defaultVideoTabPath, defaultLegacyPath, defaultV5Path}
	if !slices.Equal(pathsHit, wantPaths) {
		t.Fatalf("pathsHit = %v, want %v", pathsHit, wantPaths)
	}
	if !strings.Contains(v5Query, "version_code=74532") || !strings.Contains(v5Query, "version_name=7.4.5.32") {
		t.Fatalf("retried V5 query did not use refreshed version: %s", v5Query)
	}
	if v5Headers.Get("X-Medusa") == "" || v5Headers.Get("Content-Encoding") != "gzip" {
		t.Fatalf("retried V5 missing headers: %v", v5Headers)
	}
	if !strings.Contains(string(v5Body), epID) {
		t.Fatalf("retried V5 body missing episode id: %s", string(v5Body))
	}
	mu.Unlock()

	explicitCfg, err := c.RefreshPlaybackConfig(context.Background())
	if err != nil || explicitCfg.Revision != 7 {
		t.Fatalf("RefreshPlaybackConfig() = (rev=%d, err=%v), want (7, nil)", explicitCfg.Revision, err)
	}
	if r2Hits.Load() != 2 {
		t.Fatalf("r2Hits after explicit refresh = %d, want 2", r2Hits.Load())
	}
	reloaded := newPlaybackConfigStore("-", pubB64, filepath.Join(dir, playbackConfigFile), nil)
	if !reloaded.Current().Equal(refreshedCfg) {
		t.Fatalf("disk cache not persisted after refresh: %+v", reloaded.Current())
	}
}

func TestResolvePlaybackGatewayErrorAndClassify(t *testing.T) {
	const epID = "7100000000000704"
	var registerHits atomic.Int32

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			registerHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == defaultV5PlayerPath:
			w.Header().Set("X-Tt-Logid", "log-v5-gw")
			w.Header().Set("Server-Timing", "gw;dur=5")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultV5Path:
			w.Header().Set("X-Tt-Logid", "log-standard-v5-gw")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultVideoTabPath:
			w.Header().Set("X-Tt-Logid", "log-vt-gw")
			w.Header().Set("Server-Timing", "gw;dur=6")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultLegacyPath:
			w.Header().Set("X-Tt-Logid", "log-legacy-gw")
			w.Header().Set("Server-Timing", "gw;dur=7")
			w.WriteHeader(http.StatusOK)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()

	c := newHermeticPlaybackClient(t, Config{
		ProfileDir:        t.TempDir(),
		Direct:            true,
		PlaybackConfigURL: "-",
	}, apiSrv.URL)

	_, err := c.ResolvePlayback(context.Background(), epID)
	if err == nil {
		t.Fatal("ResolvePlayback succeeded on empty 200 responses, want *PlaybackGatewayError")
	}
	var gw *PlaybackGatewayError
	if !errors.As(err, &gw) {
		t.Fatalf("error type = %T (%v), want *PlaybackGatewayError", err, err)
	}
	if !errors.Is(err, sdk.ErrAnonymousLimited) {
		t.Fatalf("errors.Is(err, sdk.ErrAnonymousLimited) = false, want true")
	}
	if gw.EpisodeID != epID || len(gw.Attempts) != 4 {
		t.Fatalf("gateway error = %+v, want 4 attempts for %s", gw, epID)
	}
	if gw.Attempts[0].Route != RouteV5Player || gw.Attempts[0].LogID != "log-v5-gw" || gw.Attempts[0].ServerTiming != "gw;dur=5" ||
		gw.Attempts[1].Route != RouteV5 || gw.Attempts[1].LogID != "log-standard-v5-gw" ||
		gw.Attempts[2].Route != RouteVideoTab || gw.Attempts[2].LogID != "log-vt-gw" ||
		gw.Attempts[3].Route != RouteLegacy || gw.Attempts[3].LogID != "log-legacy-gw" || gw.Attempts[3].BodyLen != 0 || gw.Attempts[3].HTTPStatus != http.StatusOK {
		t.Fatalf("unexpected gateway attempts: %+v", gw.Attempts)
	}
	if gw.LastLogID() != "log-legacy-gw" {
		t.Fatalf("LastLogID() = %q, want log-legacy-gw", gw.LastLogID())
	}

	if _, err2 := c.ResolvePlayback(context.Background(), epID); !errors.Is(err2, sdk.ErrAnonymousLimited) {
		t.Fatalf("second ResolvePlayback err = %v, want ErrAnonymousLimited", err2)
	}
	if got := registerHits.Load(); got != 2 {
		t.Fatalf("device_register hit %d times across empty 200s, want initial registration and one recovery", got)
	}

	info := ClassifyError(err)
	wantMsg := "匿名访问受限（播放网关返回空响应，logid: log-legacy-gw），可尝试重置设备或配置签名服务"
	if info.Kind != ErrKindAnonymousLimited || !info.Retryable || !info.CanResetDevice || !info.CanOpenSettings || info.Message != wantMsg {
		t.Fatalf("ClassifyError(gw) = %+v, want Kind=AnonymousLimited msg=%q", info, wantMsg)
	}

	noLogInfo := ClassifyError(&PlaybackGatewayError{EpisodeID: epID})
	const plainMsg = "匿名访问受限，可尝试重置设备或配置签名服务"
	if noLogInfo.Kind != ErrKindAnonymousLimited || noLogInfo.Message != plainMsg {
		t.Fatalf("ClassifyError(gw without logid) = %+v, want msg=%q", noLogInfo, plainMsg)
	}
	plainInfo := ClassifyError(sdk.ErrAnonymousLimited)
	if plainInfo.Kind != ErrKindAnonymousLimited || plainInfo.Message != plainMsg {
		t.Fatalf("ClassifyError(sdk.ErrAnonymousLimited) = %+v, want unchanged msg=%q", plainInfo, plainMsg)
	}
}

func TestPlaybackConfigSignProfile(t *testing.T) {
	def := DefaultPlaybackConfig()
	defProf := def.SignProfile()
	if defProf.Flags != ([8]byte{}) || defProf.Status == nil || *defProf.Status != 369 || defProf.EnvOverride != nil {
		t.Fatalf("default SignProfile() = %+v, want zero flags, status 369, nil override", defProf)
	}

	zeroStatus := int64(0)
	zeroCfg := PlaybackConfig{
		FlagsHex: "0405",
		Status:   &zeroStatus,
	}
	zeroProf := zeroCfg.SignProfile()
	if zeroProf.Flags != ([8]byte{0x04, 0x05}) || zeroProf.Status == nil || *zeroProf.Status != 0 || zeroProf.EnvOverride != nil {
		t.Fatalf("zero-status SignProfile() = %+v, want flags 0405, status 0, nil override", zeroProf)
	}
}
