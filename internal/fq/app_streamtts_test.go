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

type streamTTSTestHandlers struct {
	register    http.HandlerFunc
	registerKey http.HandlerFunc
	streamTTS   http.HandlerFunc
	toneInfo    http.HandlerFunc
	userInfo    http.HandlerFunc
}

func newStreamTTSTestEnv(t *testing.T, h streamTTSTestHandlers, now func() time.Time) (*Service, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/service/2/device_register/", func(w http.ResponseWriter, r *http.Request) {
		if h.register != nil {
			h.register(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Set-Cookie", "ttreq=1%3Aguest-token; Path=/")
		w.Header().Add("Set-Cookie", "store-region=cn-bj; Path=/")
		fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321"}`)
	})
	if h.registerKey != nil {
		mux.HandleFunc("/reading/crypt/registerkey", h.registerKey)
	}
	if h.streamTTS != nil {
		mux.HandleFunc("/reading/media/streamtts/item/", h.streamTTS)
	}
	if h.toneInfo != nil {
		mux.HandleFunc("/reading/bookapi/audio/toneinfo/", h.toneInfo)
	}
	if h.userInfo != nil {
		mux.HandleFunc("/api/reader/user/info", h.userInfo)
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

func parseCookieHeaderMap(raw string) map[string]string {
	out := make(map[string]string)
	for _, seg := range strings.Split(raw, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, v, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func makeEncryptedRegisterKeyResponse(t *testing.T, keyHex string) map[string]any {
	t.Helper()
	ck := mustHexFQ(keyHex)
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = byte(i + 1)
	}
	ct, err := aesCBCCrypt(true, mustHexFQ(registerContentKeyStatic), iv, pkcs7Pad(ck))
	if err != nil {
		t.Fatalf("encrypt registerkey: %v", err)
	}
	return map[string]any{
		"code":    0,
		"message": "SUCCESS",
		"data": map[string]any{
			"key":    base64.StdEncoding.EncodeToString(append(iv, ct...)),
			"keyver": 1,
		},
	}
}

func decodeRegisterKeyIDs(t *testing.T, contentB64 string) (deviceID, userID int64) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(contentB64)
	if err != nil || len(raw) != 32 {
		t.Fatalf("registerkey content len=%d err=%v", len(raw), err)
	}
	plain, err := aesCBCCrypt(false, mustHexFQ(registerContentKeyStatic), raw[:16], raw[16:])
	if err != nil || len(plain) != 16 {
		t.Fatalf("registerkey decrypt len=%d err=%v", len(plain), err)
	}
	for i := 0; i < 8; i++ {
		deviceID |= int64(plain[i]) << uint(8*i)
		userID |= int64(plain[8+i]) << uint(8*i)
	}
	return deviceID, userID
}

func TestStreamTTSSignedOutGoesAnonymousAndPreservesTTReq(t *testing.T) {
	var upstreamCalls, sessionCalls atomic.Int32
	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			if _, ok := parseCookieHeaderMap(r.Header.Get("Cookie"))["sessionid"]; ok {
				sessionCalls.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"code": 102049, "message": "STREAM_TTS_ACCOUNT_GATE"}`)
		},
	}, nil)

	ctx := context.Background()
	req := StreamTTSRequest{BookID: testAudioBookID, ItemID: testAudioItemID, ToneID: 80}

	// Signed out -> asks anonymously; the account gate reads as ErrAuthRequired.
	if _, err := svc.StreamTTSItem(ctx, req); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("logged-out StreamTTSItem err = %v, want ErrAuthRequired", err)
	}
	if upstreamCalls.Load() != 1 || sessionCalls.Load() != 0 {
		t.Fatalf("logged-out upstream calls = %d (with session %d), want 1 anonymous", upstreamCalls.Load(), sessionCalls.Load())
	}

	// ttreq alone is preserved in allowlist but does NOT constitute an active login session.
	st, err := svc.SetAuthCookieString("ttreq=1%3Aonly-ttreq")
	if err != nil {
		t.Fatalf("SetAuthCookieString(ttreq): %v", err)
	}
	if st.Authenticated || len(st.CookieNames) != 1 || st.CookieNames[0] != "ttreq" {
		t.Fatalf("ttreq-only status = %+v, want unauthenticated with [ttreq]", st)
	}
	if _, err := svc.StreamTTSItem(ctx, req); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("ttreq-only StreamTTSItem err = %v, want ErrAuthRequired", err)
	}
	if upstreamCalls.Load() != 2 || sessionCalls.Load() != 0 {
		t.Fatalf("ttreq-only upstream calls = %d (with session %d), want 2 anonymous", upstreamCalls.Load(), sessionCalls.Load())
	}

	// sessionid + ttreq marks session authenticated and keeps both cookies.
	st, err = svc.SetAuthCookieString("sessionid=sess-123; ttreq=1%3Auser-tok; ignored=drop")
	if err != nil {
		t.Fatalf("SetAuthCookieString(sessionid+ttreq): %v", err)
	}
	if !st.Authenticated || st.CookieCount != 2 {
		t.Fatalf("logged-in status = %+v, want authenticated with 2 cookies", st)
	}

	// Boundary checks: invalid IDs and disabled app channel.
	if _, err := svc.StreamTTSItem(ctx, StreamTTSRequest{BookID: "../bad", ItemID: testAudioItemID}); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("bad book_id err = %v, want ErrInvalidID", err)
	}
	if _, err := svc.StreamTTSItem(ctx, StreamTTSRequest{BookID: testAudioBookID, ItemID: "abc_non_numeric"}); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("non-numeric item_id err = %v, want ErrInvalidID", err)
	}

	cfg := DefaultConfig("")
	cfg.DisableOHG = true
	cfg.DisableAppChannel = true
	disabledSvc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService(disabled): %v", err)
	}
	defer func() { _ = disabledSvc.Close() }()
	if _, err := disabledSvc.StreamTTSItem(ctx, req); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("disabled app StreamTTSItem err = %v, want ErrUnavailable", err)
	}
}

func TestStreamTTSPaginationCookiesAndParsing(t *testing.T) {
	var seenBodies []map[string]any
	var seenCookies []map[string]string
	var mu sync.Mutex

	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("method = %s, want POST", r.Method)
			}
			rawBody, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read body: %v", err)
				return
			}
			dec := json.NewDecoder(strings.NewReader(string(rawBody)))
			dec.UseNumber()
			var body map[string]any
			if err := dec.Decode(&body); err != nil {
				t.Errorf("decode request body: %v", err)
				return
			}
			cookies := parseCookieHeaderMap(r.Header.Get("Cookie"))

			mu.Lock()
			seenBodies = append(seenBodies, body)
			seenCookies = append(seenCookies, cookies)
			page := len(seenBodies)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			if page == 1 {
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"off_audio_info": null,
						"stream_audio_info": {
							"task_id": "task-abc-1",
							"domain": "stream-cdn.fqnovel.com/",
							"audio_datas": [
								{
									"part_no": 1,
									"sentence_index": 0,
									"duration_ms": 2150,
									"predict_duration_ms": 2200,
									"uri": "audio/part1.mp3?sig=1",
									"reader_sentence_part": {
										"is_title": false,
										"start_para": 0, "start_para_off": 4,
										"end_para": 0, "end_para_off": 12,
										"position_info_v2": {"start_container_index": 0, "start_element_index": 0, "start_element_offset": 4,
											"end_container_index": 0, "end_element_index": 0, "end_element_offset": 12, "order_info": null}
									}
								},
								{
									"part_no": 2,
									"sentence_index": 1,
									"duration_ms": 1800,
									"uri": "https://direct.cdn.example/part2.aac",
									"reader_sentence_part": [
										{"container_index": 3, "start": 5, "end": 19, "sentence_text": "第二句数组格式。"}
									]
								}
							],
							"is_end": false,
							"status": 1,
							"req_gap_ms": 500,
							"crypt_status": 0,
							"encryption_key": "0123456789abcdef0123456789abcdef",
							"content_md5": "deadbeef",
							"predict_audio_duration_ms": 9500
						},
						"user_select_point": {
							"tts_sentence_index": 4,
							"start_point": {"para_index": 2, "offset": 7}
						},
						"not_support_audio_sync": true
					}
				}`)
				return
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"stream_audio_info": {
						"task_id": "task-abc-1",
						"domain": "https://stream-cdn.fqnovel.com",
						"audio_datas": [
							{
								"part_no": 3,
								"sentence_index": 2,
								"duration_ms": 1600,
								"uri": "/audio/part3.mp3",
								"reader_sentence_part": {
									"is_title": false,
									"start_para": 10000, "start_para_off": 0,
									"end_para": 10000, "end_para_off": 10
								}
							}
						],
						"is_end": true,
						"status": 2,
						"req_gap_ms": 0,
						"crypt_status": 0,
						"encryption_key": "opaque-non-spade-token"
					}
				}
			}`)
		},
	}, nil)

	if _, err := svc.SetAuthCookieString("sessionid=sess-abc; ttreq=1%3Auser-ttreq"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	ctx := context.Background()
	page1, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 0, // defaults to DefaultAudioToneID (80)
		StartPoint: map[string]any{
			"para_index": 0,
		},
	})
	if err != nil {
		t.Fatalf("page1 StreamTTSItem: %v", err)
	}
	if page1.ToneID != DefaultAudioToneID || page1.ToneTitle != "多角色 · 升级版" {
		t.Fatalf("page1 tone = (%d, %q), want (80, 多角色 · 升级版)", page1.ToneID, page1.ToneTitle)
	}
	if !page1.NotSupportAudioSync {
		t.Fatal("expected NotSupportAudioSync=true")
	}
	if page1.UserSelectPoint == nil || page1.UserSelectPoint.TTSSentenceIndex != 4 {
		t.Fatalf("unexpected UserSelectPoint: %+v", page1.UserSelectPoint)
	}
	var startPt struct {
		ParaIndex int `json:"para_index"`
		Offset    int `json:"offset"`
	}
	if err := json.Unmarshal(page1.UserSelectPoint.StartPoint, &startPt); err != nil || startPt.ParaIndex != 2 || startPt.Offset != 7 {
		t.Fatalf("unexpected UserSelectPoint.StartPoint: raw=%s parsed=%+v err=%v", string(page1.UserSelectPoint.StartPoint), startPt, err)
	}
	if page1.StreamAudio == nil || page1.StreamAudio.TaskID != "task-abc-1" || page1.StreamAudio.IsEnd || page1.StreamAudio.ReqGapMS != 500 {
		t.Fatalf("unexpected page1 StreamAudio: %+v", page1.StreamAudio)
	}
	if gotHex := hex.EncodeToString(page1.StreamAudio.DecryptKey); gotHex != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("page1 DecryptKey = %q, want 32-char hex decoded", gotHex)
	}
	if len(page1.StreamAudio.Segments) != 2 {
		t.Fatalf("page1 segments len = %d, want 2", len(page1.StreamAudio.Segments))
	}
	s0 := page1.StreamAudio.Segments[0]
	if s0.URL != "https://stream-cdn.fqnovel.com/audio/part1.mp3?sig=1" || s0.PartNo != 1 || s0.DurationMS != 2150 || s0.PredictDurationMS != 2200 {
		t.Fatalf("unexpected seg[0]: %+v", s0)
	}
	if s0.SentencePart == nil || !s0.SentencePart.HasParaIndex || s0.SentencePart.ParaIndex != 0 || s0.SentencePart.StartOffset != 4 || s0.SentencePart.EndOffset != 12 {
		t.Fatalf("unexpected seg[0].SentencePart: %+v", s0.SentencePart)
	}
	s1 := page1.StreamAudio.Segments[1]
	if s1.URL != "https://direct.cdn.example/part2.aac" {
		t.Fatalf("absolute uri seg[1].URL = %q", s1.URL)
	}
	if s1.SentencePart == nil || !s1.SentencePart.HasParaIndex || s1.SentencePart.ParaIndex != 3 || s1.SentencePart.StartOffset != 5 || s1.SentencePart.EndOffset != 19 || s1.SentencePart.Text != "第二句数组格式。" {
		t.Fatalf("unexpected seg[1].SentencePart: %+v", s1.SentencePart)
	}

	// Page 2 passes task_id from page 1.
	page2, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: page1.ToneID,
		TaskID: page1.StreamAudio.TaskID,
	})
	if err != nil {
		t.Fatalf("page2 StreamTTSItem: %v", err)
	}
	if page2.StreamAudio == nil || !page2.StreamAudio.IsEnd || len(page2.StreamAudio.Segments) != 1 {
		t.Fatalf("unexpected page2 StreamAudio: %+v", page2.StreamAudio)
	}
	// Non-spade/non-hex encryption_key is preserved verbatim without failing unencrypted playback.
	if page2.StreamAudio.EncryptionKey != "opaque-non-spade-token" || len(page2.StreamAudio.DecryptKey) != 0 {
		t.Fatalf("unexpected opaque key handling: key=%q decrypt=%x", page2.StreamAudio.EncryptionKey, page2.StreamAudio.DecryptKey)
	}
	s2 := page2.StreamAudio.Segments[0]
	if s2.URL != "https://stream-cdn.fqnovel.com/audio/part3.mp3" {
		t.Fatalf("seg[2].URL = %q", s2.URL)
	}
	if s2.SentencePart == nil || s2.SentencePart.HasParaIndex || s2.SentencePart.EndOffset != 10 {
		t.Fatalf("title start_para should not set HasParaIndex: %+v", s2.SentencePart)
	}

	// Verify wire request bodies and merged cookies (user ttreq overrides guest ttreq while preserving install_id).
	mu.Lock()
	defer mu.Unlock()
	if len(seenBodies) != 2 || len(seenCookies) != 2 {
		t.Fatalf("expected 2 requests, got bodies=%d cookies=%d", len(seenBodies), len(seenCookies))
	}
	for i, c := range seenCookies {
		if c["sessionid"] != "sess-abc" || c["ttreq"] != "1%3Auser-ttreq" || c["install_id"] != "876543210987654321" {
			t.Fatalf("req[%d] cookies = %+v", i, c)
		}
	}
	checkInt64Field := func(body map[string]any, key, want string) {
		t.Helper()
		num, ok := body[key].(json.Number)
		if !ok || num.String() != want {
			t.Fatalf("body[%q] = %#v (%T), want json.Number(%s)", key, body[key], body[key], want)
		}
	}
	checkInt64Field(seenBodies[0], "book_id", testAudioBookID)
	checkInt64Field(seenBodies[0], "item_id", testAudioItemID)
	checkInt64Field(seenBodies[0], "tone_id", "80")
	if _, hasTask := seenBodies[0]["task_id"]; hasTask {
		t.Fatalf("page1 should omit empty task_id: %+v", seenBodies[0])
	}
	if seenBodies[1]["task_id"] != "task-abc-1" {
		t.Fatalf("page2 task_id = %#v, want task-abc-1", seenBodies[1]["task_id"])
	}
}

func TestStreamTTSCryptStatus2RegistersKeyWithUserCookieAndRetries(t *testing.T) {
	var regKeyCalls atomic.Int32
	var streamCalls atomic.Int32
	var mu sync.Mutex
	var regKeyCookies []map[string]string
	var regKeyUserIDs []int64

	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		userInfo: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.Header.Get("Cookie"), "sess-u2") {
				_, _ = io.WriteString(w, `{"code":0,"data":{"user_id":"2222222222","nickname":"u2"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"user_id":"1111111111","nickname":"u1"}}`)
		},
		registerKey: func(w http.ResponseWriter, r *http.Request) {
			regKeyCalls.Add(1)
			rawBody, _ := io.ReadAll(r.Body)
			var payload struct {
				Content string `json:"content"`
				Keyver  int64  `json:"keyver"`
			}
			if err := json.Unmarshal(rawBody, &payload); err != nil {
				t.Errorf("unmarshal registerkey body: %v", err)
				return
			}
			did, uid := decodeRegisterKeyIDs(t, payload.Content)
			if did != 987654321012345678 {
				t.Errorf("registerkey device_id = %d, want 987654321012345678", did)
			}
			mu.Lock()
			regKeyCookies = append(regKeyCookies, parseCookieHeaderMap(r.Header.Get("Cookie")))
			regKeyUserIDs = append(regKeyUserIDs, uid)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(makeEncryptedRegisterKeyResponse(t, "0123456789abcdeffedcba9876543210"))
		},
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			call := streamCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			// First call for each user returns crypt_status=2; retry returns ready segment with spade_a key.
			if call == 1 || call == 3 {
				_, _ = io.WriteString(w, `{
					"code": 0,
					"message": "SUCCESS",
					"data": {
						"stream_audio_info": {
							"task_id": "pending-key",
							"crypt_status": 2,
							"encryption_key_ver": 1,
							"is_end": false
						}
					}
				}`)
				return
			}
			fmt.Fprintf(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"stream_audio_info": {
						"task_id": "ready-task",
						"domain": "https://cdn.fq.example",
						"audio_datas": [
							{"part_no": 1, "sentence_index": 0, "duration_ms": 1500, "uri": "/seg/1.mp3"}
						],
						"is_end": true,
						"crypt_status": 0,
						"encryption_key": %q
					}
				}
			}`, testSpadeAVector)
		},
	}, nil)

	ctx := context.Background()

	// Pre-populate anonymous contentKey to confirm it does NOT suppress logged-in registerkey.
	if _, err := svc.app.ensureContentKey(ctx, 0); err != nil {
		t.Fatalf("anonymous ensureContentKey: %v", err)
	}
	if regKeyCalls.Load() != 1 {
		t.Fatalf("after anonymous ensureContentKey regKeyCalls = %d, want 1", regKeyCalls.Load())
	}

	// User 1 signs in and verifies session so UserID is populated.
	if _, err := svc.SetAuthCookieString("sessionid=sess-u1; ttreq=1%3Au1"); err != nil {
		t.Fatalf("SetAuthCookieString u1: %v", err)
	}
	if _, err := svc.VerifyWebSession(ctx); err != nil {
		t.Fatalf("VerifyWebSession u1: %v", err)
	}

	res, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 80,
	})
	if err != nil {
		t.Fatalf("u1 StreamTTSItem: %v", err)
	}
	if streamCalls.Load() != 2 || regKeyCalls.Load() != 2 {
		t.Fatalf("after u1: streamCalls=%d regKeyCalls=%d, want 2 and 2", streamCalls.Load(), regKeyCalls.Load())
	}
	if res.StreamAudio == nil || res.StreamAudio.CryptStatus != 0 || len(res.StreamAudio.Segments) != 1 {
		t.Fatalf("unexpected u1 result: %+v", res.StreamAudio)
	}
	if gotHex := hex.EncodeToString(res.StreamAudio.DecryptKey); gotHex != testSpadeAKeyHex {
		t.Fatalf("spade_a DecryptKey = %q, want %q", gotHex, testSpadeAKeyHex)
	}

	// Switching to User 2 must invalidate the auth key cache and call registerkey again with User 2's cookie & ID.
	if _, err := svc.SetAuthCookieString("sessionid=sess-u2; ttreq=1%3Au2"); err != nil {
		t.Fatalf("SetAuthCookieString u2: %v", err)
	}
	if _, err := svc.VerifyWebSession(ctx); err != nil {
		t.Fatalf("VerifyWebSession u2: %v", err)
	}
	if _, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 80,
	}); err != nil {
		t.Fatalf("u2 StreamTTSItem: %v", err)
	}
	if streamCalls.Load() != 4 || regKeyCalls.Load() != 3 {
		t.Fatalf("after u2: streamCalls=%d regKeyCalls=%d, want 4 and 3", streamCalls.Load(), regKeyCalls.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(regKeyUserIDs) != 3 || regKeyUserIDs[0] != 0 || regKeyUserIDs[1] != 1111111111 || regKeyUserIDs[2] != 2222222222 {
		t.Fatalf("regKeyUserIDs = %v, want [0 1111111111 2222222222]", regKeyUserIDs)
	}
	if regKeyCookies[0]["sessionid"] != "" {
		t.Fatalf("anonymous registerkey unexpectedly carried sessionid: %+v", regKeyCookies[0])
	}
	if regKeyCookies[1]["sessionid"] != "sess-u1" || regKeyCookies[1]["ttreq"] != "1%3Au1" {
		t.Fatalf("u1 registerkey cookies = %+v", regKeyCookies[1])
	}
	if regKeyCookies[2]["sessionid"] != "sess-u2" || regKeyCookies[2]["ttreq"] != "1%3Au2" {
		t.Fatalf("u2 registerkey cookies = %+v", regKeyCookies[2])
	}
}

func TestStreamTTSOffAudioInfoUsesPlayInfoParserAndUnwrapsSpadeA(t *testing.T) {
	mainFallbackURL := "https://v5.fqnovelvod.com/audio/off-main.mp4"
	videoModelJSON, err := json.Marshal(map[string]any{
		"video_duration": 310.25,
		"url_expire":     1766001234,
		"video_list": map[string]any{
			"video_1": map[string]any{
				"main_url":          base64.StdEncoding.EncodeToString([]byte(mainFallbackURL)),
				"bitrate":           48000,
				"codec_type":        "opus",
				"size":              1900000,
				"encrypt":           true,
				"spade_a":           testSpadeAVector,
				"audio_sample_rate": 24000,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal video_model: %v", err)
	}

	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": map[string]any{
					"off_audio_info": map[string]any{
						"item_id":     testAudioItemID,
						"is_encrypt":  true,
						"vid":         "vid_off_1",
						"video_model": string(videoModelJSON),
					},
					"stream_audio_info": nil,
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		},
	}, nil)

	if _, err := svc.SetAuthCookieString("sessionid=sess-off"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	res, err := svc.StreamTTSItem(context.Background(), StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 51,
	})
	if err != nil {
		t.Fatalf("StreamTTSItem(off_audio_info): %v", err)
	}
	if res.StreamAudio != nil {
		t.Fatalf("expected nil StreamAudio when server returns off_audio_info, got %+v", res.StreamAudio)
	}
	if res.OffAudio == nil {
		t.Fatal("expected non-nil OffAudio")
	}
	if res.OffAudio.MainURL != mainFallbackURL || !res.OffAudio.Encrypted || res.OffAudio.VID != "vid_off_1" {
		t.Fatalf("unexpected OffAudio: %+v", res.OffAudio)
	}
	if gotHex := hex.EncodeToString(res.OffAudio.DecryptKey); gotHex != testSpadeAKeyHex {
		t.Fatalf("OffAudio.DecryptKey = %q, want %q", gotHex, testSpadeAKeyHex)
	}
	if res.OffAudio.ToneID != 51 || res.OffAudio.ToneTitle != "多角色 · 经典版" {
		t.Fatalf("OffAudio tone = (%d, %q), want (51, 多角色 · 经典版)", res.OffAudio.ToneID, res.OffAudio.ToneTitle)
	}
}

func TestStreamTTSAccountGateAndUnauthPreserveSession(t *testing.T) {
	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ItemID int64 `json:"item_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Tt-Agw-Login", "0")
			if body.ItemID == 2000000001 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code": 401, "message": "unauthorized"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code": 102049, "message": "<UNSET>"}`)
		},
	}, nil)

	if _, err := svc.SetAuthCookieString("sessionid=web-only-session"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	ctx := context.Background()
	_, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 80,
	})
	if !errors.Is(err, ErrStreamTTSAccountGate) {
		t.Fatalf("code=102049 err = %v, want ErrStreamTTSAccountGate", err)
	}
	if st := svc.AuthStatus(); !st.Authenticated || st.Expired {
		t.Fatalf("code=102049 must not expire web auth session: %+v", st)
	}

	_, err = svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: "2000000001",
		ToneID: 80,
	})
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("HTTP 401 + x-tt-agw-login:0 err = %v, want ErrAuthRequired", err)
	}
	if st := svc.AuthStatus(); !st.Authenticated || st.Expired {
		t.Fatalf("streamtts 401 must not expire web auth session: %+v", st)
	}
}

func TestStreamTTSEmptyBodyThrottleResetsDeviceAndRetriesOnce(t *testing.T) {
	var regCalls atomic.Int32
	var streamCalls atomic.Int32

	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		register: func(w http.ResponseWriter, r *http.Request) {
			n := regCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"device_id_str":"9876543210123456%02d","install_id_str":"8765432109876543%02d"}`, n, n)
		},
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			call := streamCalls.Add(1)
			if call == 1 {
				// Simulate empty-body throttle even when gateway sets x-tt-agw-login: 0.
				w.Header().Set("X-Tt-Agw-Login", "0")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"stream_audio_info": {
						"task_id": "recovered-task",
						"domain": "https://cdn.fq.example",
						"audio_datas": [{"part_no": 1, "sentence_index": 0, "duration_ms": 900, "uri": "/ok.mp3"}],
						"is_end": true
					}
				}
			}`)
		},
	}, nil)

	if _, err := svc.SetAuthCookieString("sessionid=sess-retry"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	res, err := svc.StreamTTSItem(context.Background(), StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 80,
	})
	if err != nil {
		t.Fatalf("StreamTTSItem after empty-body retry: %v", err)
	}
	if regCalls.Load() != 2 || streamCalls.Load() != 2 {
		t.Fatalf("expected 1 device reset retry: regCalls=%d streamCalls=%d", regCalls.Load(), streamCalls.Load())
	}
	if res.StreamAudio == nil || res.StreamAudio.TaskID != "recovered-task" {
		t.Fatalf("unexpected recovered response: %+v", res.StreamAudio)
	}
}

func TestStreamTTSToneNotFoundRefreshesToneInfoAndFallsBack(t *testing.T) {
	var seenTones []int64
	var toneInfoCalls atomic.Int32

	svc, _ := newStreamTTSTestEnv(t, streamTTSTestHandlers{
		toneInfo: func(w http.ResponseWriter, r *http.Request) {
			toneInfoCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"tts_tones": [
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1},
						{"id": 1,  "title": "甜美少女音", "parent_tone_id": 1, "tone_gender": 2}
					]
				}
			}`)
		},
		streamTTS: func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ToneID int64  `json:"tone_id"`
				TaskID string `json:"task_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenTones = append(seenTones, body.ToneID)
			w.Header().Set("Content-Type", "application/json")
			if body.ToneID == 80 {
				_, _ = io.WriteString(w, `{"code": 101019, "message": "NO_THIS_TONE"}`)
				return
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"stream_audio_info": {
						"task_id": "fallback-task",
						"domain": "https://cdn.fq.example",
						"audio_datas": [{"part_no": 1, "sentence_index": 0, "duration_ms": 1100, "uri": "/fb.mp3"}],
						"is_end": true
					}
				}
			}`)
		},
	}, nil)

	if _, err := svc.SetAuthCookieString("sessionid=sess-tone"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	ctx := context.Background()
	res, err := svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: DefaultAudioToneID,
	})
	if err != nil {
		t.Fatalf("StreamTTSItem fallback: %v", err)
	}
	if len(seenTones) != 2 || seenTones[0] != 80 || seenTones[1] != 74 {
		t.Fatalf("seenTones = %v, want [80 74]", seenTones)
	}
	if toneInfoCalls.Load() != 1 {
		t.Fatalf("toneInfoCalls = %d, want 1", toneInfoCalls.Load())
	}
	if res.ToneID != 74 || res.ToneTitle != "成熟大叔音升级版" {
		t.Fatalf("fallback tone = (%d, %q), want (74, 成熟大叔音升级版)", res.ToneID, res.ToneTitle)
	}

	// Continuation poll (non-empty TaskID) must NOT rewrite ToneID or retry fallback on 101019.
	seenTones = nil
	_, err = svc.StreamTTSItem(ctx, StreamTTSRequest{
		BookID: testAudioBookID,
		ItemID: testAudioItemID,
		ToneID: 80,
		TaskID: "existing-task",
	})
	if !errors.Is(err, ErrToneNotFound) {
		t.Fatalf("continuation 101019 err = %v, want ErrToneNotFound", err)
	}
	if len(seenTones) != 1 || seenTones[0] != 80 {
		t.Fatalf("continuation seenTones = %v, want [80]", seenTones)
	}
}
