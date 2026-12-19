// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSpadeAVector = "nLwSxG6JI85zhT//c7AK4HauO+lzrg7TdZwO0XWrP+J0pDypqQ=="
	testSpadeAKeyHex = "1be760855c48a8c86000eeb8c5bb1010"
	testAudioBookID  = "7143038691944959011"
	testAudioItemID  = "7173216089122439711"
	testAudiobookID  = "7281195245084691518"
)

func newAudioTestEnv(t *testing.T, registerHandler, toneHandler, playHandler, tpHandler http.HandlerFunc, now func() time.Time) (*Service, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/service/2/device_register/", func(w http.ResponseWriter, r *http.Request) {
		if registerHandler != nil {
			registerHandler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Set-Cookie", "ttreq=1%3Aaudio-test; Path=/")
		fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
	})
	if toneHandler != nil {
		mux.HandleFunc("/reading/bookapi/audio/toneinfo/", toneHandler)
	}
	if playHandler != nil {
		mux.HandleFunc("/reading/reader/audio/playinfo/", playHandler)
	}
	if tpHandler != nil {
		mux.HandleFunc("/reading/reader/audio/timepoint/", tpHandler)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := DefaultConfig("")
	cfg.DisableOHG = true
	cfg.WebBaseURL = srv.URL
	cfg.SearchBaseURL = srv.URL
	cfg.AppAPIOrigin = srv.URL
	cfg.AppRegisterOrigin = srv.URL
	cfg.HTTPClient = srv.Client()
	cfg.QPS = 100
	cfg.Burst = 100
	cfg.Now = now

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, srv
}

func TestAudioToneInfoParsingRetryAndServiceCache(t *testing.T) {
	var regCalls atomic.Int32
	var toneCalls atomic.Int32
	var mu sync.Mutex
	curTime := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	svc, srv := newAudioTestEnv(t,
		func(w http.ResponseWriter, r *http.Request) {
			n := regCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"device_id_str":"9876543210123456%02d","install_id_str":"8765432109876543%02d"}`, n, n)
		},
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("book_id") != testAudioBookID {
				t.Errorf("toneinfo book_id = %q, want %q", r.URL.Query().Get("book_id"), testAudioBookID)
			}
			call := toneCalls.Add(1)
			if call == 1 {
				// Simulate empty-body anonymous device throttle on first try.
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"relate_novel_bookid": 7143038691944959011,
					"tts_tones": [
						{"id": 80, "title": "升级版", "is_multi_tone": true, "parent_tone_id": 51, "description": "自然流畅", "badge": "多角色", "tone_gender": 0},
						{"id": 51, "title": "经典版", "is_multi_tone": true, "parent_tone_id": 51, "description": "很多人听", "badge": "多角色", "tone_gender": 0},
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1}
					],
					"audio_tones": [
						{"abook_id": 7281195245084691518, "title": "主播：辰羽", "icon_url": "https://img.example/a.png"}
					],
					"book_infos": [
						{"book_id": "7143038691944959011", "first_chapter_item_id": "7173216089122439711", "tts_status": "1"}
					]
				}
			}`)
		},
		nil, nil, now,
	)

	if svc.MediaClient() != srv.Client() {
		t.Fatalf("MediaClient() did not return configured http.Client")
	}

	ctx := context.Background()
	info, err := svc.AudioToneInfo(ctx, testAudioBookID)
	if err != nil {
		t.Fatalf("AudioToneInfo: %v", err)
	}
	if regCalls.Load() != 2 || toneCalls.Load() != 2 {
		t.Fatalf("expected 1 empty-body retry with fresh device: regCalls=%d toneCalls=%d", regCalls.Load(), toneCalls.Load())
	}
	if info.BookID != testAudioBookID || info.FirstChapterItemID != testAudioItemID || info.TTSStatus != "1" {
		t.Fatalf("unexpected AudioToneInfo header: %+v", info)
	}
	if len(info.TTSTones) != 3 {
		t.Fatalf("got %d TTSTones, want 3", len(info.TTSTones))
	}
	if info.TTSTones[0].ID != 80 || !info.TTSTones[0].IsMultiTone || info.TTSTones[0].DisplayName() != "多角色 · 升级版" {
		t.Fatalf("unexpected tone[0]: %+v display=%q", info.TTSTones[0], info.TTSTones[0].DisplayName())
	}
	if info.TTSTones[1].DisplayName() != "多角色 · 经典版" {
		t.Fatalf("unexpected tone[1] display=%q", info.TTSTones[1].DisplayName())
	}
	if len(info.AudioTones) != 1 || info.AudioTones[0].ABookID != testAudiobookID || info.AudioTones[0].Title != "主播：辰羽" {
		t.Fatalf("unexpected AudioTones: %+v", info.AudioTones)
	}

	// Mutating the returned struct must not corrupt the cached copy.
	info.TTSTones[0].Title = "corrupted"

	// Second call within TTL must hit the cache and preserve clean data.
	cached, err := svc.AudioToneInfo(ctx, testAudioBookID)
	if err != nil {
		t.Fatalf("cached AudioToneInfo: %v", err)
	}
	if toneCalls.Load() != 2 {
		t.Fatalf("expected cache hit (toneCalls=%d, want 2)", toneCalls.Load())
	}
	if cached.TTSTones[0].Title != "升级版" {
		t.Fatalf("cache was mutated by caller: got %q, want %q", cached.TTSTones[0].Title, "升级版")
	}

	// Advancing past the 15-minute TTL forces a refresh.
	mu.Lock()
	curTime = curTime.Add(16 * time.Minute)
	mu.Unlock()
	if _, err := svc.AudioToneInfo(ctx, testAudioBookID); err != nil {
		t.Fatalf("post-TTL AudioToneInfo: %v", err)
	}
	if toneCalls.Load() != 3 {
		t.Fatalf("expected refresh after TTL expiry (toneCalls=%d, want 3)", toneCalls.Load())
	}
}

func TestAudioPlayInfoDecryptVideoModelBase64AndFallback(t *testing.T) {
	mainFallbackURL := "https://v5.fqnovelvod.com/audio/fallback-main.mp4"
	backupFallbackURL := "https://v11.fqnovelvod.com/audio/fallback-backup.mp4"
	videoModelObj := map[string]any{
		"video_duration": 482.5,
		"url_expire":     1766000000,
		"volume": map[string]any{
			"loudness": -18.0,
			"peak":     0.72,
		},
		"video_list": map[string]any{
			"video_1": map[string]any{
				"main_url":          base64.StdEncoding.EncodeToString([]byte(mainFallbackURL)),
				"backup_url_1":      base64.StdEncoding.EncodeToString([]byte(backupFallbackURL)),
				"bitrate":           50396,
				"codec_type":        "opus",
				"size":              3205510,
				"encrypt":           true,
				"encryption_method": "cenc-aes-ctr",
				"spade_a":           testSpadeAVector,
				"kid":               "6a7c263b000000000000000000000000",
				"audio_sample_rate": 24000,
				"volume": map[string]any{
					"loudness": -14.5,
					"peak":     0.91,
				},
			},
		},
	}
	videoModelJSON, err := json.Marshal(videoModelObj)
	if err != nil {
		t.Fatalf("marshal video_model: %v", err)
	}

	nowFixed := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var seenTones []string
	var toneInfoCalls atomic.Int32

	svc, _ := newAudioTestEnv(t, nil,
		func(w http.ResponseWriter, r *http.Request) {
			toneInfoCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			// Book without multi-role tones 80/51: only [74, 4, 1, 5, 2, 6].
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"tts_tones": [
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1},
						{"id": 4,  "title": "成熟大叔音", "parent_tone_id": 4, "tone_gender": 1},
						{"id": 1,  "title": "甜美少女音", "parent_tone_id": 1, "tone_gender": 2}
					]
				}
			}`)
		},
		func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("req_type") != "play" {
				t.Errorf("req_type = %q, want play", q.Get("req_type"))
			}
			tone := q.Get("tone_id")
			itemID := q.Get("item_ids")
			seenTones = append(seenTones, tone)
			w.Header().Set("Content-Type", "application/json")

			switch {
			case itemID == "plain_item":
				// Unencrypted passthrough + indate expiry fallback.
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": [{
						"main_url": "https://cdn.example/plain.mp4",
						"backup_url": "https://cdn2.example/plain.mp4",
						"is_encrypt": false,
						"item_id": "plain_item",
						"vid": "vid_plain",
						"can_stream_tts": true,
						"indate": 3600
					}]
				}`)
			case itemID == "bad_key_item":
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": [{
						"main_url": "https://cdn.example/bad.mp4",
						"is_encrypt": true,
						"encryption_key": "not-valid-spade-a",
						"item_id": "bad_key_item"
					}]
				}`)
			case tone == "80":
				_, _ = io.WriteString(w, `{"code": 101019, "message": "NO_THIS_TONE"}`)
			default:
				resp := map[string]any{
					"code":    0,
					"message": "SUCCESS",
					"data": []map[string]any{{
						"main_url":       "", // force base64 fallback from video_model.video_list.video_1
						"backup_url":     "",
						"is_encrypt":     true,
						"encryption_key": "", // force fallback to video_1.spade_a
						"item_id":        itemID,
						"vid":            "v02801g10000d0vbukfog65hsb8qdtig",
						"can_stream_tts": false,
						"indate":         86400,
						"video_model":    string(videoModelJSON),
					}},
				}
				_ = json.NewEncoder(w).Encode(resp)
			}
		},
		nil,
		func() time.Time { return nowFixed },
	)

	ctx := context.Background()

	// 1) Requesting tone 80 hits 101019, refreshes toneinfo, resolves to 74, and succeeds.
	play, err := svc.AudioPlayInfo(ctx, testAudioBookID, testAudioItemID, DefaultAudioToneID)
	if err != nil {
		t.Fatalf("AudioPlayInfo fallback: %v", err)
	}
	if len(seenTones) != 2 || seenTones[0] != "80" || seenTones[1] != "74" {
		t.Fatalf("seenTones = %v, want [80 74]", seenTones)
	}
	if toneInfoCalls.Load() != 1 {
		t.Fatalf("toneInfoCalls = %d, want 1", toneInfoCalls.Load())
	}
	if play.ToneID != 74 || play.ToneTitle != "成熟大叔音升级版" {
		t.Fatalf("tone = (%d, %q), want (74, 成熟大叔音升级版)", play.ToneID, play.ToneTitle)
	}
	if play.MainURL != mainFallbackURL || play.BackupURL != backupFallbackURL {
		t.Fatalf("base64 URL fallback failed: main=%q backup=%q", play.MainURL, play.BackupURL)
	}
	if !play.Encrypted || play.EncryptionKey != testSpadeAVector {
		t.Fatalf("encryption metadata wrong: encrypted=%v key=%q", play.Encrypted, play.EncryptionKey)
	}
	if gotHex := hex.EncodeToString(play.DecryptKey); gotHex != testSpadeAKeyHex {
		t.Fatalf("DecryptKey = %s, want %s", gotHex, testSpadeAKeyHex)
	}
	if play.Duration != 482500*time.Millisecond {
		t.Fatalf("Duration = %v, want 482.5s", play.Duration)
	}
	if play.Bitrate != 50396 || play.Size != 3205510 || play.Codec != "opus" || play.SampleRate != 24000 {
		t.Fatalf("track metadata mismatch: bitrate=%d size=%d codec=%q sr=%d", play.Bitrate, play.Size, play.Codec, play.SampleRate)
	}
	if play.Loudness != -14.5 || play.Peak != 0.91 {
		t.Fatalf("loudness/peak = (%v, %v), want (-14.5, 0.91) from video_1.volume", play.Loudness, play.Peak)
	}
	if wantExp := time.Unix(1766000000, 0).UTC(); !play.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", play.ExpiresAt, wantExp)
	}
	if play.VID != "v02801g10000d0vbukfog65hsb8qdtig" || play.CanStreamTTS {
		t.Fatalf("unexpected vid/canStreamTTS: %+v", play)
	}

	// 2) Subsequent call for the same book resolves 80 -> 74 from cache without another 101019 roundtrip.
	seenTones = nil
	if _, err := svc.AudioPlayInfo(ctx, testAudioBookID, testAudioItemID, 0); err != nil {
		t.Fatalf("cached fallback AudioPlayInfo: %v", err)
	}
	if len(seenTones) != 1 || seenTones[0] != "74" {
		t.Fatalf("expected direct cached resolution to 74, got seenTones=%v", seenTones)
	}

	// 3) Unencrypted stream passes through with indate-derived ExpiresAt.
	plain, err := svc.AudioPlayInfo(ctx, testAudioBookID, "plain_item", 1)
	if err != nil {
		t.Fatalf("unencrypted AudioPlayInfo: %v", err)
	}
	if plain.Encrypted || len(plain.DecryptKey) != 0 || plain.MainURL != "https://cdn.example/plain.mp4" || !plain.CanStreamTTS {
		t.Fatalf("unexpected unencrypted AudioPlayInfo: %+v", plain)
	}
	if wantExp := nowFixed.Add(time.Hour); !plain.ExpiresAt.Equal(wantExp) {
		t.Fatalf("indate ExpiresAt = %v, want %v", plain.ExpiresAt, wantExp)
	}
	if plain.ToneID != 1 || plain.ToneTitle != "甜美少女音" {
		t.Fatalf("plain tone = (%d, %q), want (1, 甜美少女音)", plain.ToneID, plain.ToneTitle)
	}

	// 4) Encrypted stream with invalid spade_a must return an error.
	if _, err := svc.AudioPlayInfo(ctx, testAudioBookID, "bad_key_item", 1); err == nil {
		t.Fatal("expected error for encrypted stream with invalid spade_a")
	}
}

func TestAudioTimePointsAndErrorClassification(t *testing.T) {
	svc, _ := newAudioTestEnv(t, nil, nil, nil,
		func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("req_type") != "para_match_text" {
				t.Errorf("req_type = %q, want para_match_text", q.Get("req_type"))
			}
			w.Header().Set("Content-Type", "application/json")
			switch q.Get("item_id") {
			case "top_level":
				// Real Fanqie shape: para_match_data sits at top level alongside code/message.
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"para_match_data": {
						"text_para_match_data": {
							"7281195245084691518": [
								{"para": 10000, "container_index": 0, "start_time": 0, "item_id": 7295592952154328116},
								{"para": 2, "container_index": 2, "start_time": 33520, "item_id": 7295592952154328116},
								{"para": -1, "container_index": -1, "start_time": 100, "item_id": 7295592952154328116},
								{"para": 0, "container_index": 0, "start_time": 0, "item_id": 7295592952154328116},
								{"para": 1, "container_index": 1, "start_time": 26500, "item_id": "7295592952154328116"}
							]
						}
					}
				}`)
			case "wrapped_book_key":
				// Nested under data.para_match_data and contains both bookID and an audiobook key.
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"para_match_data": {
							"text_para_match_data": {
								"111111111": [{"para": 0, "container_index": 0, "start_time": 999, "item_id": "x"}],
								"7143038691944959011": [{"para": 0, "container_index": 0, "start_time": 120, "item_id": "7173216089122439711"}]
							}
						}
					}
				}`)
			case "err_101048":
				_, _ = io.WriteString(w, `{"code": 101048, "message": "TTS_NO_AVAILABLE_TIMEPOINT_DATA"}`)
			case "err_101049":
				_, _ = io.WriteString(w, `{"code": 101049, "message": "TTS_MAY_HASNT_PRODUCT"}`)
			case "err_102049":
				_, _ = io.WriteString(w, `{"code": 102049, "message": "<UNSET>"}`)
			default:
				_, _ = io.WriteString(w, `{"code": 101019, "message": "NO_THIS_TONE"}`)
			}
		},
		nil,
	)

	ctx := context.Background()

	// Top-level para_match_data with sentinel para=10000 and para=-1 filtered and sorted ascending.
	tp, err := svc.AudioTimePoints(ctx, testAudioBookID, "top_level", 0)
	if err != nil {
		t.Fatalf("AudioTimePoints top_level: %v", err)
	}
	if tp.BookID != testAudioBookID || tp.ItemID != "top_level" || tp.ToneID != DefaultAudioToneID {
		t.Fatalf("unexpected header: %+v", tp)
	}
	if tp.AudioBookID != testAudiobookID {
		t.Fatalf("AudioBookID = %q, want %q", tp.AudioBookID, testAudiobookID)
	}
	if len(tp.Points) != 3 {
		t.Fatalf("got %d points (want 3 after filtering sentinels): %+v", len(tp.Points), tp.Points)
	}
	wantParas := []int{0, 1, 2}
	wantTimes := []int64{0, 26500, 33520}
	for i := range wantParas {
		if tp.Points[i].Para != wantParas[i] || tp.Points[i].StartTimeMS != wantTimes[i] || tp.Points[i].ItemID != "7295592952154328116" {
			t.Fatalf("point[%d] = %+v, want para=%d start=%d", i, tp.Points[i], wantParas[i], wantTimes[i])
		}
	}

	// Wrapped data.para_match_data prefers key matching bookID.
	tp2, err := svc.AudioTimePoints(ctx, testAudioBookID, "wrapped_book_key", 51)
	if err != nil {
		t.Fatalf("AudioTimePoints wrapped_book_key: %v", err)
	}
	if tp2.AudioBookID != testAudioBookID || len(tp2.Points) != 1 || tp2.Points[0].StartTimeMS != 120 {
		t.Fatalf("unexpected wrapped timepoints: %+v", tp2)
	}

	// Error code classification.
	cases := []struct {
		itemID      string
		wantErr     error
		wantContain string
	}{
		{"err_101048", ErrNoAudioTimePoint, ""},
		{"err_101049", ErrNoAudioProduct, ""},
		{"err_102049", ErrStreamTTSAccountGate, "STREAM_TTS_ACCOUNT_GATE"},
		{"err_101019", ErrToneNotFound, ""},
	}
	for _, tc := range cases {
		_, err := svc.AudioTimePoints(ctx, testAudioBookID, tc.itemID, 80)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("item=%s err=%v, want errors.Is(_, %v)", tc.itemID, err, tc.wantErr)
		}
		if tc.wantContain != "" && !strings.Contains(err.Error(), tc.wantContain) {
			t.Fatalf("item=%s err.Error()=%q, want substring %q", tc.itemID, err.Error(), tc.wantContain)
		}
	}

	// Empty message with 102049 also formats with STREAM_TTS_ACCOUNT_GATE.
	emptyGate := &appAPIError{Path: "/reading/media/streamtts/item/", Code: 102049}
	if !errors.Is(emptyGate, ErrStreamTTSAccountGate) || !strings.Contains(emptyGate.Error(), "STREAM_TTS_ACCOUNT_GATE") {
		t.Fatalf("empty-message 102049 error = %q", emptyGate.Error())
	}
}

func TestResolveAudioToneAndHelpers(t *testing.T) {
	if _, ok := ResolveAudioTone(nil, 80); ok {
		t.Fatal("ResolveAudioTone(nil, 80) must return false")
	}

	// DefaultAudioTones returns a fresh copy of the 10 documented tones.
	defaults := DefaultAudioTones()
	if len(defaults) != 10 {
		t.Fatalf("len(DefaultAudioTones()) = %d, want 10", len(defaults))
	}
	defaults[0].Title = "mutated"
	if DefaultAudioTones()[0].Title != "升级版" {
		t.Fatal("DefaultAudioTones() must return a fresh slice")
	}

	// Exact match.
	full := DefaultAudioTones()
	if got, ok := ResolveAudioTone(full, 5); !ok || got.ID != 5 {
		t.Fatalf("exact match: got (%+v, %v), want id=5", got, ok)
	}

	// 80 -> 51 fallback (both preferred=80 and preferred=0).
	classicOnly := []AudioTone{
		{ID: 74, Title: "成熟大叔音升级版", ParentToneID: 4},
		{ID: 51, Title: "经典版", Badge: "多角色", IsMultiTone: true, ParentToneID: 51},
	}
	for _, pref := range []int64{0, DefaultAudioToneID} {
		if got, ok := ResolveAudioTone(classicOnly, pref); !ok || got.ID != ClassicMultiAudioToneID {
			t.Fatalf("ResolveAudioTone(classicOnly, %d) = (%+v, %v), want id=51", pref, got, ok)
		}
	}

	// 64 -> 4 parent-tone fallback on a 6-tone book [74, 4, 1, 5, 2, 6].
	sixTones := []AudioTone{
		{ID: 74, Title: "成熟大叔音升级版", ParentToneID: 4},
		{ID: 4, Title: "成熟大叔音", ParentToneID: 4},
		{ID: 1, Title: "甜美少女音", ParentToneID: 1},
		{ID: 5, Title: "开朗青年音", ParentToneID: 2},
		{ID: 2, Title: "清亮青叔音", ParentToneID: 2},
		{ID: 6, Title: "温柔淑女音", ParentToneID: 6},
	}
	if got, ok := ResolveAudioTone(sixTones, 64); !ok || got.ID != 4 {
		t.Fatalf("ResolveAudioTone(sixTones, 64) = (%+v, %v), want id=4", got, ok)
	}

	// Parent-tone fallback when ID == parentID is absent, matching sibling with same ParentToneID.
	siblingOnly := []AudioTone{
		{ID: 1, Title: "甜美少女音", ParentToneID: 1},
		{ID: 74, Title: "成熟大叔音升级版", ParentToneID: 4},
	}
	if got, ok := ResolveAudioTone(siblingOnly, 64); !ok || got.ID != 74 {
		t.Fatalf("ResolveAudioTone(siblingOnly, 64) = (%+v, %v), want id=74", got, ok)
	}

	// Unknown tone falls back to first available.
	if got, ok := ResolveAudioTone(sixTones, 9999); !ok || got.ID != 74 {
		t.Fatalf("ResolveAudioTone(sixTones, 9999) = (%+v, %v), want first tone id=74", got, ok)
	}

	// UnwrapAudioKey direct vector check.
	key, err := UnwrapAudioKey(testSpadeAVector)
	if err != nil {
		t.Fatalf("UnwrapAudioKey: %v", err)
	}
	if hex.EncodeToString(key) != testSpadeAKeyHex {
		t.Fatalf("UnwrapAudioKey = %x, want %s", key, testSpadeAKeyHex)
	}
	if _, err := UnwrapAudioKey(""); err == nil {
		t.Fatal("UnwrapAudioKey(\"\") must error")
	}

	// DisplayName & AudioToneLabel.
	if got := (AudioTone{ID: 80, Title: "多角色升级版", Badge: "多角色"}).DisplayName(); got != "多角色升级版" {
		t.Fatalf("duplicate badge DisplayName = %q", got)
	}
	if got := (AudioTone{ID: 99}).DisplayName(); got != "音色 99" {
		t.Fatalf("empty title/badge DisplayName = %q", got)
	}
	if got := AudioToneLabel(nil, 80); got != "多角色 · 升级版" {
		t.Fatalf("AudioToneLabel(nil, 80) = %q", got)
	}
	if got := AudioToneLabel(nil, 9999); got != "音色 9999" {
		t.Fatalf("AudioToneLabel(nil, 9999) = %q", got)
	}
}

func TestServiceAudioBoundaryValidation(t *testing.T) {
	cfg := DefaultConfig("")
	cfg.DisableOHG = true
	cfg.DisableAppChannel = true
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()
	ctx := context.Background()

	if _, err := svc.AudioToneInfo(ctx, "../bad"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("AudioToneInfo bad id = %v, want ErrInvalidID", err)
	}
	if _, err := svc.AudioPlayInfo(ctx, testAudioBookID, "../bad", 80); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("AudioPlayInfo bad itemID = %v, want ErrInvalidID", err)
	}
	if _, err := svc.AudioTimePoints(ctx, "../bad", testAudioItemID, 80); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("AudioTimePoints bad bookID = %v, want ErrInvalidID", err)
	}

	if _, err := svc.AudioToneInfo(ctx, testAudioBookID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("AudioToneInfo disabled app = %v, want ErrUnavailable", err)
	}
	if _, err := svc.AudioPlayInfo(ctx, testAudioBookID, testAudioItemID, 80); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("AudioPlayInfo disabled app = %v, want ErrUnavailable", err)
	}
	if _, err := svc.AudioTimePoints(ctx, testAudioBookID, testAudioItemID, 80); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("AudioTimePoints disabled app = %v, want ErrUnavailable", err)
	}
}

// Fanqie lists its newer multi-role tones (97 升级版, 90 配乐版) only to app
// versions that know them; the reader must see them and default to one.
func TestAudioToneInfoListsNewerMultiRoleTones(t *testing.T) {
	svc, _ := newAudioTestEnv(t, nil,
		func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if got := q["version_code"]; len(got) != 1 || got[0] != toneInfoVersionCode {
				t.Errorf("toneinfo version_code = %v, want [%s]", got, toneInfoVersionCode)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"tts_tones":[
				{"id":90,"title":"配乐版","is_multi_tone":true,"parent_tone_id":51,"description":"声临其境","badge":"多角色"},
				{"id":97,"title":"升级版","is_multi_tone":true,"parent_tone_id":51,"description":"自然流畅","badge":"多角色"},
				{"id":74,"title":"成熟大叔音升级版","parent_tone_id":4,"tone_gender":1}]}}`)
		},
		nil, nil, nil,
	)
	info, err := svc.AudioToneInfo(context.Background(), testAudioBookID)
	if err != nil {
		t.Fatalf("AudioToneInfo: %v", err)
	}
	if len(info.TTSTones) != 3 || info.TTSTones[0].DisplayName() != "多角色 · 配乐版" {
		t.Fatalf("tones = %+v", info.TTSTones)
	}
	if def, _ := ResolveAudioTone(info.TTSTones, 0); def.ID != 97 {
		t.Fatalf("default tone = %d, want 97 (多角色 · 升级版)", def.ID)
	}
}
