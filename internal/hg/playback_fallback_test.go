package hg

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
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
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/adapters/memstore"
	"github.com/beilunyang/openhongguo/sdk"
)

// playbackCall is one playback request the test server saw: the content
// type key of a V5 request, or the video_id_type of a legacy one.
type playbackCall struct {
	Key    string
	IDType int
	Cookie string
	Token  string
}

func (p playbackCall) fallback() bool { return (p.Key != "" && p.Key != "1004") || p.IDType == 1 }

// newPlaybackTestClient serves the SDK and the fallback from one server.
// answer returns the body for a playback call; an empty body means 101000.
// An empty profileDir keeps the device in memory.
func newPlaybackTestClient(t *testing.T, profileDir string, answer func(playbackCall) string) (*Client, func() []playbackCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []playbackCall
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("gzip body: %v", err)
				return
			}
			body = zr
		}
		raw, _ := io.ReadAll(body)
		var req struct {
			Mixed    map[string][]string `json:"mixed_video_id_map"`
			BizParam struct {
				IDType int `json:"video_id_type"`
			} `json:"biz_param"`
		}
		_ = json.Unmarshal(raw, &req)
		call := playbackCall{Cookie: r.Header.Get("Cookie"), Token: r.Header.Get("x-tt-token")}
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			http.SetCookie(w, &http.Cookie{Name: "ttreq", Value: "ticket-ok"})
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
			return
		case strings.Contains(r.URL.Path, "video_detail"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"video_data":{"series_id_str":"7100000000000501","series_title":"漫剧解说","episode_cnt":1,"content_type":1001,"video_list":[{"vid":"7100000000000501","title":"解说","vid_index":1,"content_type":1001}]}}}`))
			return
		case strings.HasSuffix(r.URL.Path, pathPlaybackV5):
			for k := range req.Mixed {
				call.Key = k
			}
		case strings.HasSuffix(r.URL.Path, pathPlaybackLegacy):
			call.IDType = req.BizParam.IDType
		default:
			// The SDK registers its guest device with a search read.
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
			return
		}
		mu.Lock()
		calls = append(calls, call)
		mu.Unlock()
		out := answer(call)
		if out == "" {
			out = `{"code":101000,"message":"content_gone"}`
		}
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)

	c, err := New(Config{ProfileDir: profileDir, Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	var store sdk.ProfileStore = memstore.New()
	if profileDir != "" {
		store = newProfileStore(filepath.Join(profileDir, defaultProfileFile))
	}
	c.profiles = store
	c.fallbackBase = srv.URL
	c.sdk, err = sdk.NewClient(sdk.Options{
		Transport:      newSDKTransport(true),
		ProfileStore:   store,
		APIOrigin:      srv.URL,
		RegisterOrigin: srv.URL,
		DeviceResets:   sdk.Int(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []playbackCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]playbackCall(nil), calls...)
	}
}

// sealURL wraps a URL in the 0xa8 key_seed envelope the decoder opens.
func sealURL(t *testing.T, seed, plain string) string {
	t.Helper()
	seedBytes, err := decodeURLBase64(seed)
	if err != nil {
		t.Fatal(err)
	}
	first := sha512.Sum512(seedBytes)
	key := sha512.Sum512(append(first[:], urlSeedConstants...))
	block, err := aes.NewCipher(key[:16])
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	buf := append([]byte(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, key[16:32]).CryptBlocks(buf, buf)
	return base64.StdEncoding.EncodeToString(append([]byte{0xa8, 0, 1, 0}, buf...))
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	pugcEpisode = "7100000000000501"
	// spadeFixture derives spadeFixtureKey (openhongguo's DRM test vector).
	spadeFixture    = "nLwSxG6JI85zhT//c7AK4HauO+lzrg7TdZwO0XWrP+J0pDypqQ=="
	spadeFixtureKey = "1be760855c48a8c86000eeb8c5bb1010"
)

// pugcV5Answer is a V5 answer keyed by episode, its video_list an object
// whose addresses are plain, base64 and sealed. gear_des_key and check_info
// mark it without a key, as real PUGC answers do.
func pugcV5Answer(t *testing.T) string {
	seed := base64.StdEncoding.EncodeToString([]byte("fixture-seed-0123"))
	model := map[string]any{
		"video_id": "v-pugc", "video_duration": 332.9, "url_expire": 1999999999, "key_seed": seed,
		"video_list": map[string]any{
			"video_2": map[string]any{
				"main_url":     sealURL(t, seed, "https://cdn.example/pugc-1080.mp4"),
				"backup_url":   base64.StdEncoding.EncodeToString([]byte("https://cdn.example/pugc-1080-b.mp4")),
				"gear_des_key": "0:MP4", "check_info": "c:0-3",
				"video_meta": map[string]any{"definition": "1080p", "codec_type": "bytevc1", "vwidth": 1080, "vheight": 1920, "bitrate": 2000000},
			},
			"video_1": map[string]any{
				"main_url":   "https://cdn.example/pugc-360.mp4",
				"definition": "360p", "codec_type": "bytevc1", "vwidth": 360, "vheight": 640,
			},
		},
	}
	return mustJSON(t, map[string]any{"code": 0, "data": map[string]any{pugcEpisode: map[string]any{"video_model": mustJSON(t, model)}}})
}

// dynamicLegacyAnswer is a legacy answer whose model is an object with a
// segmented, key-wrapped video and a separate audio track.
func dynamicLegacyAnswer(t *testing.T) string {
	model := map[string]any{
		"video_id": "v-dash", "video_duration": 60, "video_list": []any{},
		"dynamic_video": map[string]any{
			"dynamic_video_list": []any{map[string]any{
				"main_url":        base64.RawURLEncoding.EncodeToString([]byte("https://cdn.example/v-720.mp4")),
				"encrypt_info":    map[string]any{"spade_a": spadeFixture, "encryption_method": "cenc-aes-ctr"},
				"base_range_info": map[string]any{"init_range": "0-799", "index_range": "800-1199"},
				"video_meta":      map[string]any{"definition": "720p", "codec_type": "bytevc1", "vheight": 1280, "vtype": "dash"},
			}},
			"dynamic_audio_list": []any{map[string]any{
				"main_url":        "https://cdn.example/a.m4a",
				"backup_url":      base64.StdEncoding.EncodeToString([]byte("https://cdn.example/a-b.m4a")),
				"base_range_info": map[string]any{"init_range": "0-599", "index_range": "600-899"},
			}},
		},
	}
	return mustJSON(t, map[string]any{"code": 0, "data": map[string]any{"video_model": model}})
}

func TestPlaybackMixedVideoLists(t *testing.T) {
	const regular = `{"main_url":"https://cdn.example/regular.mp4","codec_type":"bytevc1"}`
	const unsupported = `{"main_url":"https://cdn.example/unsupported.mp4","codec_type":"bytevc2"}`
	t.Run("broken alternative preserves codec negotiation", func(t *testing.T) {
		for _, dynamic := range []string{`"invalid"`, `{"dynamic_video_list":[{}]}`} {
			body := `{"video_list":[` + unsupported + `],"dynamic_video":` + dynamic + `,"fallback_api":"https://cdn.example/retry"}`
			pb, fallback, err := parseVideoModel([]byte(body), 0, pugcEpisode)
			if err != nil || UnsupportedCodec(pb) != "bytevc2" || fallback != "https://cdn.example/retry" {
				t.Fatalf("lost the regular stream or its fallback API, err=%v", err)
			}
		}
	})
	for _, tc := range []struct {
		name, list string
		wantDash   bool
	}{
		{"placeholder", `[{}]`, true},
		{"invalid URL", `[{"main_url":"invalid"}]`, true},
		{"unsupported codec", `[` + unsupported + `]`, true},
		{"playable regular stream", `[` + unsupported + `,` + regular + `]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(dynamicLegacyAnswer(t), `"video_list":[]`, `"video_list":`+tc.list, 1)
			pb, err := parseFallbackPlayback([]byte(raw), "", pugcEpisode)
			if err != nil {
				t.Fatal(err)
			}
			stream, _ := SelectStream(pb, "", false)
			if !tc.wantDash {
				if stream.URL != "https://cdn.example/regular.mp4" || stream.Dash || pb.AudioURL != "" || pb.Protected {
					t.Fatal("playable regular stream replaced or mixed with dynamic tracks")
				}
				return
			}
			if !HasDecodableStream(pb) || len(pb.Streams) != 1 || !stream.Dash || stream.URL != "https://cdn.example/v-720.mp4" || !pb.Protected {
				t.Fatal("expected the decodable dynamic video with its own protection metadata")
			}
			if pb.AudioURL != "https://cdn.example/a.m4a" || pb.AudioBackupURL != "https://cdn.example/a-b.m4a" || pb.AudioInitRange != "0-599" || pb.AudioIndexRange != "600-899" {
				t.Fatal("missing dynamic audio or segment ranges")
			}
		})
	}
}

func TestResolvePlaybackFallsBackForNonComicContent(t *testing.T) {
	ctx := context.Background()

	t.Run("V5 under 1001 after the SDK's 101000", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, t.TempDir(), func(p playbackCall) string {
			if p.Key == "1001" {
				return pugcV5Answer(t)
			}
			return ""
		})
		pb, err := c.ResolvePlayback(ctx, pugcEpisode)
		if err != nil {
			t.Fatal(err)
		}
		got := calls()
		if len(got) != 2 || got[0].Key != "1004" || got[1].Key != "1001" {
			t.Fatalf("calls = %+v", got)
		}
		if len(pb.Streams) != 2 || pb.Protected || pb.KeyHex != "" {
			t.Fatalf("playback = %+v", pb)
		}
		s360, s1080 := pb.Streams[0], pb.Streams[1]
		if s360.URL != "https://cdn.example/pugc-360.mp4" || s360.Height != 640 || s360.Definition != "360p" {
			t.Fatalf("360p = %+v", s360)
		}
		if s1080.URL != "https://cdn.example/pugc-1080.mp4" || s1080.BackupURL != "https://cdn.example/pugc-1080-b.mp4" || s1080.Codec != "bytevc1" {
			t.Fatalf("1080p = %+v", s1080)
		}
		// The type it answered under is kept: the next resolve skips 1004.
		if _, err := c.ResolvePlayback(ctx, pugcEpisode); err != nil {
			t.Fatal(err)
		}
		if got := calls(); len(got) != 3 || got[2].Key != "1001" {
			t.Fatalf("second resolve calls = %+v", got)
		}
	})

	t.Run("legacy video_id_type 1 when V5 fails", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, t.TempDir(), func(p playbackCall) string {
			if p.IDType == 1 {
				return dynamicLegacyAnswer(t)
			}
			return ""
		})
		pb, err := c.ResolvePlayback(ctx, pugcEpisode)
		if err != nil {
			t.Fatal(err)
		}
		if got := calls(); len(got) != 3 || got[1].Key != "1001" || got[2].IDType != 1 {
			t.Fatalf("calls = %+v", got)
		}
		if !pb.Protected || pb.KeyHex != spadeFixtureKey {
			t.Fatalf("protected=%v key=%q", pb.Protected, pb.KeyHex)
		}
		if len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/v-720.mp4" || !pb.Streams[0].Dash ||
			pb.Streams[0].InitRange != "0-799" || pb.Streams[0].IndexRange != "800-1199" {
			t.Fatalf("streams = %+v", pb.Streams)
		}
		if pb.AudioURL != "https://cdn.example/a.m4a" || pb.AudioBackupURL != "https://cdn.example/a-b.m4a" ||
			pb.AudioInitRange != "0-599" || pb.AudioIndexRange != "600-899" {
			t.Fatalf("audio = %q %q %q %q", pb.AudioURL, pb.AudioBackupURL, pb.AudioInitRange, pb.AudioIndexRange)
		}
	})

	t.Run("original error when every route fails", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, t.TempDir(), func(playbackCall) string { return "" })
		if _, err := c.ResolvePlayback(ctx, pugcEpisode); !errors.Is(err, sdk.ErrContentUnavailable) {
			t.Fatalf("err = %v, want ErrContentUnavailable", err)
		}
		if got := calls(); len(got) != 3 {
			t.Fatalf("calls = %+v", got)
		}
	})

	t.Run("a comic the SDK resolves costs no extra request", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, t.TempDir(), func(p playbackCall) string {
			if p.Key == "1004" {
				return `{"code":0,"data":{"video_model":"{\"video_id\":\"v1\",\"video_list\":[{\"main_url\":\"https://cdn.example/comic.mp4\",\"video_meta\":{\"definition\":\"720p\",\"codec_type\":\"bytevc1\"}}]}"}}`
			}
			return pugcV5Answer(t)
		})
		pb, err := c.ResolvePlayback(ctx, "7100000000000201")
		if err != nil || len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/comic.mp4" {
			t.Fatalf("pb=%+v err=%v", pb, err)
		}
		if got := calls(); len(got) != 1 {
			t.Fatalf("calls = %+v", got)
		}
	})

	t.Run("a PUGC episode listed earlier skips 1004", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, t.TempDir(), func(p playbackCall) string {
			if p.Key == "1001" {
				return pugcV5Answer(t)
			}
			return ""
		})
		eps, err := c.ListEpisodes(ctx, pugcEpisode)
		if err != nil || len(eps) != 1 || eps[0].ContentType != ContentTypePUGC {
			t.Fatalf("eps=%+v err=%v", eps, err)
		}
		if _, err := c.ResolvePlayback(ctx, eps[0].ID); err != nil {
			t.Fatal(err)
		}
		if got := calls(); len(got) != 1 || got[0].Key != "1001" {
			t.Fatalf("calls = %+v", got)
		}
	})

	t.Run("no profile directory, no credentials", func(t *testing.T) {
		c, calls := newPlaybackTestClient(t, "", func(p playbackCall) string {
			if p.Key == "1001" {
				return pugcV5Answer(t)
			}
			return ""
		})
		if _, err := c.ResolvePlayback(ctx, pugcEpisode); err != nil {
			t.Fatal(err)
		}
		for _, p := range calls() {
			if p.fallback() && (p.Cookie != "" || p.Token != "") {
				t.Fatalf("fallback sent credentials: %+v", p)
			}
		}
	})
}

func TestResolvePlaybackNegotiatesOSPlayerOnByteVC2Only(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const epID = "7703172116828408856"
	var (
		mu       sync.Mutex
		v5Bodies []map[string]any
		v5Query  []string
	)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == defaultV5PlayerPath:
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("gzip reader: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := io.ReadAll(zr)
			_ = zr.Close()
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			v5Bodies = append(v5Bodies, body)
			v5Query = append(v5Query, r.URL.RawQuery)
			mu.Unlock()

			biz, _ := body["biz_param"].(map[string]any)
			useOS, _ := biz["use_os_player"].(bool)
			dl, _ := biz["device_level"].(float64)
			codec, streamURL := "bytevc2", "https://cdn.example/v5-vvc.mp4"
			if useOS && dl == 0 && strings.Contains(r.URL.RawQuery, "player_so_load=0") {
				codec, streamURL = "bytevc1", "https://cdn.example/v5-hevc.mp4"
			}
			_, _ = w.Write([]byte(mustJSON(t, map[string]any{
				"code": 0,
				"data": map[string]any{
					epID: map[string]any{"video_model": videoModelJSON(t, streamURL, codec)},
				},
			})))
		case r.URL.Path == defaultVideoTabPath:
			_, _ = w.Write([]byte(mustJSON(t, map[string]any{
				"code": 0,
				"data": map[string]any{
					"video_model_data": map[string]any{
						epID: map[string]any{"video_model": videoModelJSON(t, "https://cdn.example/vt-vvc.mp4", "bytevc2")},
					},
				},
			})))
		case r.URL.Path == defaultLegacyPath:
			_, _ = w.Write([]byte(mustJSON(t, map[string]any{
				"code": 0,
				"data": map[string]any{"video_model": videoModelJSON(t, "https://cdn.example/legacy-vvc.mp4", "bytevc2")},
			})))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()

	c := newHermeticPlaybackClient(t, Config{ProfileDir: t.TempDir(), Direct: true, PlaybackConfigURL: "-"}, apiSrv.URL)
	pb, err := c.ResolvePlayback(context.Background(), epID)
	if err != nil {
		t.Fatalf("ResolvePlayback: %v", err)
	}
	if len(pb.Streams) != 1 || pb.Streams[0].Codec != "bytevc1" || pb.Streams[0].URL != "https://cdn.example/v5-hevc.mp4" {
		t.Fatalf("streams = %+v, want bytevc1 from OS-player retry", pb.Streams)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(v5Bodies) != 2 {
		t.Fatalf("v5_player calls = %d, want 2 (default + OS-player retry)", len(v5Bodies))
	}
	if !strings.Contains(v5Query[0], "player_so_load=1") || !strings.Contains(v5Query[1], "player_so_load=0") {
		t.Fatalf("v5 queries = %v, want player_so_load 1 then 0", v5Query)
	}
}

func TestResolvePlaybackNegotiatesFallbackAPIOnByteVC2Only(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const epID = "7703172116828408856"
	var (
		mu         sync.Mutex
		fbQuery    string
		fbCookie   string
		fbToken    string
		srvURL     string
	)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			_, _ = w.Write([]byte(`{"device_id":7100000000000001,"install_id":7200000000000001,"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`))
		case r.URL.Path == "/video/fplay/1/sig/v02test":
			mu.Lock()
			fbQuery = r.URL.RawQuery
			fbCookie = r.Header.Get("Cookie")
			fbToken = r.Header.Get("x-tt-token")
			mu.Unlock()
			if r.URL.Query().Get("codec_type") != "3" || r.URL.Query().Get("force_fids") != "keepme" {
				_, _ = w.Write([]byte(`{"video_info":{"message":"error check params","code":1}}`))
				return
			}
			_, _ = w.Write([]byte(mustJSON(t, map[string]any{
				"video_info": map[string]any{
					"data": map[string]any{
						"video_id":       "v02test",
						"video_duration": 50.8,
						"url_expire":     1999999999,
						"video_list": map[string]any{
							"video_1": map[string]any{
								"main_url": "https://cdn.example/fplay-1080-hevc.mp4",
								"video_meta": map[string]any{
									"definition": "1080p",
									"codec_type": "bytevc1",
									"vwidth":     1922,
									"vheight":    1080,
								},
							},
						},
					},
				},
			})))
		case r.URL.Path == defaultV5PlayerPath || r.URL.Path == defaultVideoTabPath || r.URL.Path == defaultLegacyPath:
			vvcModel := mustJSON(t, map[string]any{
				"video_id":       "v02test",
				"video_duration": 50.8,
				"url_expire":     1999999999,
				"fallback_api": map[string]any{
					"fallback_api": srvURL + "/video/fplay/1/sig/v02test?codec_type=4&force_fids=keepme&auth_policy=abc",
				},
				"video_list": []any{
					map[string]any{
						"main_url":     "https://cdn.example/only-vvc.mp4",
						"encrypt_info": map[string]any{"encrypt": true, "spade_a": spadeFixture, "encryption_method": "cenc-aes-ctr"},
						"video_meta":   map[string]any{"definition": "1080p", "codec_type": "bytevc2", "vwidth": 1922, "vheight": 1080},
					},
				},
			})
			switch r.URL.Path {
			case defaultVideoTabPath:
				_, _ = w.Write([]byte(mustJSON(t, map[string]any{
					"code": 0,
					"data": map[string]any{"video_model_data": map[string]any{epID: map[string]any{"video_model": vvcModel}}},
				})))
			case defaultLegacyPath:
				_, _ = w.Write([]byte(mustJSON(t, map[string]any{"code": 0, "data": map[string]any{"video_model": vvcModel}})))
			default:
				_, _ = w.Write([]byte(mustJSON(t, map[string]any{"code": 0, "data": map[string]any{epID: map[string]any{"video_model": vvcModel}}})))
			}
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer apiSrv.Close()
	srvURL = apiSrv.URL

	c := newHermeticPlaybackClient(t, Config{ProfileDir: t.TempDir(), Direct: true, PlaybackConfigURL: "-"}, apiSrv.URL)
	pb, err := c.ResolvePlayback(context.Background(), epID)
	if err != nil {
		t.Fatalf("ResolvePlayback: %v", err)
	}
	if len(pb.Streams) != 1 || pb.Streams[0].Codec != "bytevc1" || pb.Streams[0].URL != "https://cdn.example/fplay-1080-hevc.mp4" {
		t.Fatalf("streams = %+v, want bytevc1 from fallback_api", pb.Streams)
	}
	if pb.Protected {
		t.Fatalf("fallback_api clear stream marked protected: %+v", pb)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(fbQuery, "codec_type=3") || !strings.Contains(fbQuery, "force_fids=keepme") || !strings.Contains(fbQuery, "auth_policy=abc") {
		t.Fatalf("fallback_api query = %q, want codec_type=3 with signed params preserved", fbQuery)
	}
	if fbCookie != "" || fbToken != "" {
		t.Fatalf("fallback_api leaked credentials: cookie=%q token=%q", fbCookie, fbToken)
	}
}

func TestResolvePlaybackFallbackAPIRejectsDisallowedHost(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, err := New(Config{ProfileDir: t.TempDir(), Direct: true, PlaybackConfigURL: "-"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.resolveFallbackAPI(context.Background(), "https://evil.example/video/fplay?codec_type=4", "123"); err == nil {
		t.Fatal("resolveFallbackAPI accepted non-ByteDance host, want error")
	}
}

func TestClassifyUnsupportedCodecErrorNeverBlamesHEVC(t *testing.T) {
	mfErr := errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)")
	info := ClassifyError(&UnsupportedCodecError{Codec: "bytevc2", Code: 0xc00d5212, Cause: mfErr})
	if info.Kind != ErrKindCodecUnsupported || info.CanInstallCodec || info.UnsupportedCodec != "bytevc2" || info.Code != 0xc00d5212 {
		t.Fatalf("ClassifyError(bytevc2) = %+v", info)
	}
	if !strings.Contains(info.Message, "ByteVC2") || strings.Contains(info.Message, "HEVC") {
		t.Fatalf("ClassifyError(bytevc2) message = %q, want ByteVC2 and no HEVC", info.Message)
	}
}

func TestPlaybackRouteHealthPrefersHealthyAndCoolsDownFailed(t *testing.T) {
	var h playbackRouteHealth
	base := []PlaybackRoute{RouteV5Player, RouteV5, RouteVideoTab, RouteLegacy}
	t0 := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	// Initial order is unchanged.
	if got := h.order(base, t0); !slices.Equal(got, base) {
		t.Fatalf("initial order = %v, want %v", got, base)
	}

	// RouteV5Player fails with empty 200 (30s cooldown) and RouteLegacy succeeds:
	// RouteLegacy should be promoted first and RouteV5Player moved to the back.
	h.recordFailure(RouteV5Player, t0, true)
	h.recordSuccess(RouteLegacy, t0.Add(time.Second))
	got := h.order(base, t0.Add(2*time.Second))
	want := []PlaybackRoute{RouteLegacy, RouteV5, RouteVideoTab, RouteV5Player}
	if !slices.Equal(got, want) {
		t.Fatalf("after failure+success order = %v, want %v", got, want)
	}

	// After cooldown expires, RouteLegacy still stays first because it succeeded most recently,
	// while RouteV5Player returns ahead of never-tried routes' tail.
	gotAfter := h.order(base, t0.Add(35*time.Second))
	wantAfter := []PlaybackRoute{RouteLegacy, RouteV5Player, RouteV5, RouteVideoTab}
	if !slices.Equal(gotAfter, wantAfter) {
		t.Fatalf("after cooldown order = %v, want %v", gotAfter, wantAfter)
	}

	// Reset clears learned order.
	h.reset()
	if gotReset := h.order(base, t0.Add(40*time.Second)); !slices.Equal(gotReset, base) {
		t.Fatalf("after reset order = %v, want %v", gotReset, base)
	}
}
