// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

// Live probe for the official audio/TTS endpoints discovered in the
// com.dragon.read APK. Skipped under -short; requires FQ_LIVE_TEST=1.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

func liveAppClient(t *testing.T) *appClient {
	t.Helper()
	if testing.Short() {
		t.Skip("short mode")
	}
	if os.Getenv("FQ_LIVE_TEST") == "" {
		t.Skip("set FQ_LIVE_TEST=1 to run the live fanqie api test")
	}
	dir := t.TempDir()
	return newAppClient(appClientOptions{
		ProfilePath: dir + "/dev.json",
		HTTPClient:  NewHTTPClient(nil, 30*time.Second),
	})
}

// Tone list: GET /reading/bookapi/audio/toneinfo/
func TestLiveToneInfo(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const bookID = "7143038691944959011"
	data, err := c.get(ctx, "/reading/bookapi/audio/toneinfo/", [][2]string{
		{"book_id", bookID},
	})
	if err != nil {
		t.Fatalf("toneinfo: %v", err)
	}
	t.Logf("toneinfo raw: %s", truncate(string(data), 4000))
}

// Play info (音频书籍章节播放信息): GET /reading/reader/audio/playinfo/
func TestLiveAudioPlayInfo(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const bookID = "7143038691944959011"
	itemID := firstChapterItemID(t, c, ctx, bookID)
	t.Logf("first item_id=%s", itemID)

	out, err := c.get(ctx, "/reading/reader/audio/playinfo/", [][2]string{
		{"book_id", bookID},
		{"item_ids", itemID},
		{"tone_id", "1"},
		{"req_type", "play"},
	})
	if err != nil {
		t.Fatalf("playinfo: %v", err)
	}
	t.Logf("playinfo raw: %s", truncate(string(out), 6000))
}

func firstChapterItemID(t *testing.T, c *appClient, ctx context.Context, bookID string) string {
	t.Helper()
	data, err := c.get(ctx, "/reading/bookapi/directory/all_items/v", [][2]string{
		{"book_id", bookID},
		{"need_book_info", "1"},
		{"tab_type", "0"},
	})
	if err != nil {
		t.Fatalf("directory: %v", err)
	}
	var dir appDirectoryRaw
	if err := json.Unmarshal(data, &dir); err != nil {
		t.Fatalf("parse directory: %v raw=%s", err, truncate(string(data), 1500))
	}
	for _, it := range dir.ItemDataList {
		if id := it.ItemID.String(); id != "" {
			return id
		}
	}
	// fallback: toneinfo exposes first_chapter_item_id
	data2, err := c.get(ctx, "/reading/bookapi/audio/toneinfo/", [][2]string{{"book_id", bookID}})
	if err == nil {
		var ti struct {
			BookInfos []struct {
				FirstChapterItemID string `json:"first_chapter_item_id"`
			} `json:"book_infos"`
		}
		if json.Unmarshal(data2, &ti) == nil && len(ti.BookInfos) > 0 {
			return ti.BookInfos[0].FirstChapterItemID
		}
	}
	t.Fatalf("no item id; raw=%s", truncate(string(data), 1500))
	return ""
}

// 智能朗读（含多角色升级版）: POST /reading/media/streamtts/item/
func TestLiveStreamTts(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const bookID = "7143038691944959011"
	itemID := firstChapterItemID(t, c, ctx, bookID)

	itemNum, _ := strconv.ParseInt(itemID, 10, 64)
	bookNum, _ := strconv.ParseInt(bookID, 10, 64)
	for _, toneID := range []int64{80, 51, 1, 5} {
		body := map[string]any{
			"book_id":                    bookNum,
			"item_id":                    itemNum,
			"tone_id":                    toneID,
			"is_local_book":              false,
			"block_reader_sentence_part": false,
		}
		out, err := c.post(ctx, "/reading/media/streamtts/item/", nil, body)
		if err != nil {
			if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) {
				t.Logf("streamtts tone=%d throttled, reset device", toneID)
				c.resetDevice()
				out, err = c.post(ctx, "/reading/media/streamtts/item/", nil, body)
			}
		}
		if err != nil {
			t.Logf("streamtts tone=%d err: %v", toneID, err)
			continue
		}
		t.Logf("streamtts tone=%d raw: %s", toneID, truncate(string(out), 4000))
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// 换书探测 streamtts：102049 是未收录的服务端错误码。
func TestLiveStreamTtsBooks(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	books := []string{
		"7143038691944959011", // 十日终焉
		"7030343697677525023", // 随便一本长书
		"7148908418816289822",
	}
	for _, bookID := range books {
		itemID := func() string {
			data, err := c.get(ctx, "/reading/bookapi/audio/toneinfo/", [][2]string{{"book_id", bookID}})
			if err != nil {
				t.Logf("book %s toneinfo err %v", bookID, err)
				return ""
			}
			var ti struct {
				BookInfos []struct {
					FirstChapterItemID string `json:"first_chapter_item_id"`
				} `json:"book_infos"`
			}
			_ = json.Unmarshal(data, &ti)
			if len(ti.BookInfos) > 0 {
				return ti.BookInfos[0].FirstChapterItemID
			}
			return ""
		}()
		if itemID == "" {
			continue
		}
		bookNum, _ := strconv.ParseInt(bookID, 10, 64)
		itemNum, _ := strconv.ParseInt(itemID, 10, 64)
		for _, toneID := range []int64{80, 51, 1} {
			body := map[string]any{
				"book_id": bookNum, "item_id": itemNum, "tone_id": toneID,
				"is_local_book": false, "block_reader_sentence_part": false,
			}
			out, err := c.post(ctx, "/reading/media/streamtts/item/", nil, body)
			if err != nil {
				t.Logf("book=%s tone=%d item=%s err: %v", bookID, toneID, itemID, err)
				continue
			}
			t.Logf("book=%s tone=%d item=%s OK: %s", bookID, toneID, itemID, truncate(string(out), 3000))
		}
	}
}

// playinfo 音色扫描：确认匿名可用的 TTS 音色 vs VIP 门。
func TestLivePlayInfoTones(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	bookID := "7143038691944959011"
	itemID := "7173216089122439711"
	for _, toneID := range []string{"1", "80", "51", "5", "2", "64", "74", "100", "6", "29"} {
		out, err := c.get(ctx, "/reading/reader/audio/playinfo/", [][2]string{
			{"book_id", bookID},
			{"item_ids", itemID},
			{"tone_id", toneID},
			{"req_type", "play"},
		})
		if err != nil {
			if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) {
				c.resetDevice()
				out, err = c.get(ctx, "/reading/reader/audio/playinfo/", [][2]string{
					{"book_id", bookID}, {"item_ids", itemID}, {"tone_id", toneID}, {"req_type", "play"},
				})
			}
		}
		if err != nil {
			t.Logf("tone=%s err: %v", toneID, err)
			continue
		}
		var arr []struct {
			MainURL       string `json:"main_url"`
			IsEncrypt     bool   `json:"is_encrypt"`
			EncryptionKey string `json:"encryption_key"`
			CanStreamTts  bool   `json:"can_stream_tts"`
			Vid           string `json:"vid"`
		}
		_ = json.Unmarshal(out, &arr)
		if len(arr) == 0 {
			t.Logf("tone=%s empty data: %s", toneID, truncate(string(out), 300))
			continue
		}
		t.Logf("tone=%s OK encrypt=%v canStreamTts=%v vid=%s url=%s", toneID, arr[0].IsEncrypt, arr[0].CanStreamTts, arr[0].Vid, truncate(arr[0].MainURL, 120))
	}
}

// 下载 playinfo 返回的加密音频片段并尝试 cenc-aes-ctr 解密。
func TestLiveAudioDownloadDecrypt(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	bookID := "7143038691944959011"
	itemID := "7173216089122439711"
	out, err := c.get(ctx, "/reading/reader/audio/playinfo/", [][2]string{
		{"book_id", bookID}, {"item_ids", itemID}, {"tone_id", "80"}, {"req_type", "play"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var arr []struct {
		MainURL       string `json:"main_url"`
		EncryptionKey string `json:"encryption_key"`
		IsEncrypt     bool   `json:"is_encrypt"`
	}
	if err := json.Unmarshal(out, &arr); err != nil || len(arr) == 0 {
		t.Fatalf("no audio url: %s", truncate(string(out), 500))
	}
	t.Logf("key=%s url=%s", arr[0].EncryptionKey, arr[0].MainURL)
	resp, err := c.http.Get(arr[0].MainURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	head := make([]byte, 64)
	n, _ := resp.Body.Read(head)
	t.Logf("status=%d bytes=%d head=%x", resp.StatusCode, n, head[:minInt(n, 64)])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// GET /reading/reader/audio/timepoint/：音频-文字对齐数据（跟读字幕）
func TestLiveAudioTimePoint(t *testing.T) {
	c := liveAppClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	bookID := "7143038691944959011"
	itemID := "7173216089122439711"
	for _, rt := range []string{"", "para_match_audio", "para_match_text"} {
		pairs := [][2]string{
			{"book_id", bookID}, {"item_id", itemID}, {"tone_id", "80"},
		}
		if rt != "" {
			pairs = append(pairs, [2]string{"req_type", rt})
		}
		out, err := c.get(ctx, "/reading/reader/audio/timepoint/", pairs)
		if err != nil {
			if errors.Is(err, errEmptyResponse) || isAppDeviceRejected(err) {
				c.resetDevice()
				out, err = c.get(ctx, "/reading/reader/audio/timepoint/", pairs)
			}
		}
		if err != nil {
			t.Logf("req_type=%q err: %v", rt, err)
			continue
		}
		t.Logf("req_type=%q OK: %s", rt, truncate(string(out), 2500))
	}
}
