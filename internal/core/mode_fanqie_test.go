package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/companion"
	"douyin/internal/fq"
)

// fakeFanqie serves a two-chapter book the way fanqienovel.com's web pages
// do; the app channel finds nothing there and falls back to them.
func fakeFanqie(t *testing.T, book string, chapters map[string][]string, order []string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/reader/directory/detail" {
			var list []map[string]any
			for i, id := range order {
				list = append(list, map[string]any{"itemId": id, "title": fmt.Sprintf("第%d章", i+1), "needPay": 0})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"chapterListWithVolume": [][]map[string]any{list}}})
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/reader/")
		paras, ok := chapters[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		raw, _ := json.Marshal(map[string]any{"reader": map[string]any{"chapterData": map[string]any{
			"bookId": book, "itemId": id, "bookName": "四季", "title": id, "content": "<p>" + strings.Join(paras, "</p><p>") + "</p>",
		}}})
		fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__=%s;</script></html>`, raw)
	}))
	t.Cleanup(srv.Close)
	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.QPS, cfg.Burst = 100, 100
		cfg.WebBaseURL, cfg.SearchBaseURL, cfg.AppAPIOrigin, cfg.AppRegisterOrigin = srv.URL, srv.URL, srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })
}

func TestFanqieReaderResumesWhereItWasLeft(t *testing.T) {
	const book, ch1, ch2 = "7200000000000000001", "7200000000000000101", "7200000000000000102"
	fakeFanqie(t, book, map[string][]string{ch1: {"起风了。", "天黑了。"}, ch2: {"一", "二", "三", "四"}}, []string{ch1, ch2})
	c := startCore(t, Config{})

	var first ReadChapter
	if st := call(t, c, "GET", "/api/v1/fanqie/chapter?book="+book, nil, &first); st != http.StatusOK {
		t.Fatalf("first chapter: status %d", st)
	}
	if first.ItemID != ch1 || first.Index != 0 || first.Total != 2 || first.NextID != ch2 || first.PrevID != "" ||
		strings.Join(first.Paragraphs, "|") != "起风了。|天黑了。" || first.Paragraph != 0 {
		t.Fatalf("a new book opens at its first chapter, got %+v", first)
	}

	call(t, c, "POST", "/api/v1/fanqie/progress", ReadProgress{BookID: book, ItemID: ch2, Paragraph: 3}, nil)

	var again ReadChapter
	call(t, c, "GET", "/api/v1/fanqie/chapter?book="+book, nil, &again)
	if again.ItemID != ch2 || again.Index != 1 || again.PrevID != ch1 || again.Paragraph != 3 || len(again.Paragraphs) != 4 {
		t.Fatalf("reopening the book resumes at chapter 2, paragraph 3, got %+v", again)
	}
	var picked ReadChapter
	call(t, c, "GET", "/api/v1/fanqie/chapter?book="+book+"&item="+ch1, nil, &picked)
	if picked.ItemID != ch1 || picked.Paragraph != 0 {
		t.Fatalf("a chapter picked from the contents starts at its top, got %+v", picked)
	}

	var recent FeedPage
	call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=recent", nil, &recent)
	if len(recent.Items) != 1 || recent.Items[0].ID != book || recent.Items[0].Subtitle != "读到 第2章" {
		t.Fatalf("最近在读 = %+v", recent.Items)
	}
	var h struct{ Items []MediaCard }
	call(t, c, "GET", "/api/v1/hub/history", nil, &h)
	if len(h.Items) != 1 || h.Items[0].Source != ModeFanqie || h.Items[0].ID != book || h.Items[0].Subtitle != "读到第 2 章" {
		t.Fatalf("继续观看 = %+v", h.Items)
	}
}

func TestFanqieAuthImportCloudShelfProgressAndRemote(t *testing.T) {
	const (
		bookID = "7200000000000000001"
		ch1    = "7200000000000000101"
		ch2    = "7200000000000000102"
	)
	var progressUploads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		cookie := r.Header.Get("Cookie")
		switch r.URL.Path {
		case "/api/reader/user/info":
			if strings.Contains(cookie, "expired-sess") {
				_, _ = io.WriteString(w, `{"code":401,"message":"not logged in","data":{"is_login":false}}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"id":"889900","name":"番茄书友"}}`)
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[{"book_id":"`+bookID+`","book_type":0,"add_shelf_time":1796600000}]}}`)
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[{"book_id":"`+bookID+`","book_name":"云端好书","author":"测试作者","serial_count":"120"}]}}`)
		case "/api/book/simple/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			if r.URL.Query().Get("offset") == "0" {
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[{"book_id_str":"`+bookID+`","book_type":0,"item_id_str":"`+ch2+`","real_chapter_order":2,"chapter_name":"第二章 云端续读","progress_rate":"0.5","para_index":1,"read_timestamp_ms":1796601000000}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[]}}`)
		case "/reading/bookapi/read_history/update/v:version/", "/reading/bookapi/read_progress/upload/v1/":
			progressUploads.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{}}`)
		case "/api/reader/directory/detail":
			_, _ = io.WriteString(w, `{"code":0,"data":{"chapterListWithVolume":[[{"itemId":"`+ch1+`","title":"第一章","needPay":0},{"itemId":"`+ch2+`","title":"第二章 云端续读","needPay":0}]]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.DisableAppChannel = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL = srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	c := startCore(t, Config{EnableRemoteWeb: true})

	// 1. Signed-out initial status.
	var authResp struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/auth/status", nil, &authResp); st != http.StatusOK {
		t.Fatalf("initial auth/status: HTTP %d", st)
	}
	if authResp.Modes[ModeFanqie].SignedIn {
		t.Fatalf("expected signed out initially, got %+v", authResp.Modes[ModeFanqie])
	}

	// 2. Expired cookie is rejected and does not leave a session file behind.
	if st := call(t, c, "POST", "/api/v1/auth/fanqie/import", []map[string]string{{"name": "sessionid", "value": "expired-sess"}}, nil); st != http.StatusUnauthorized {
		t.Fatalf("expired cookie import = HTTP %d, want 401", st)
	}
	sessFile := filepath.Join(c.env.profileDir, "fanqie", "fanqie-session.json")
	if _, err := os.Stat(sessFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired import left session file behind: %v", err)
	}

	// 3. Valid WebLoginSite JSON cookie array logs in, persists 0600 file, and syncs cloud shelf.
	var imported AuthState
	if st := call(t, c, "POST", "/api/v1/auth/fanqie/import", []map[string]string{
		{"name": "ttwid", "value": "guest-ttwid"},
		{"name": "sessionid", "value": "valid-sess"},
	}, &imported); st != http.StatusOK {
		t.Fatalf("valid JSON array import: HTTP %d", st)
	}
	if !imported.SignedIn || imported.Account != "番茄书友" || imported.CanQR || !imported.CanImport {
		t.Fatalf("imported auth = %+v", imported)
	}
	info, err := os.Stat(sessFile)
	if err != nil {
		t.Fatalf("session file missing after import: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("session file perm = %04o, want 0600", info.Mode().Perm())
	}

	// 4. Both /api/v1/auth/status and /api/v1/modes report fanqie signedIn.
	call(t, c, "GET", "/api/v1/auth/status", nil, &authResp)
	if !authResp.Modes[ModeFanqie].SignedIn || authResp.Modes[ModeFanqie].Account != "番茄书友" {
		t.Fatalf("auth/status after import = %+v", authResp.Modes[ModeFanqie])
	}
	var modesResp struct {
		Modes []ModeInfo `json:"modes"`
	}
	call(t, c, "GET", "/api/v1/modes", nil, &modesResp)
	foundSignedIn := false
	for _, m := range modesResp.Modes {
		if m.ID == ModeFanqie {
			foundSignedIn = m.SignedIn
		}
	}
	if !foundSignedIn {
		t.Fatalf("/api/v1/modes did not mark fanqie signedIn: %+v", modesResp.Modes)
	}

	// 5. Shelf feed exposes cloud bookshelf & cloud reading progress.
	var shelf FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=shelf", nil, &shelf); st != http.StatusOK {
		t.Fatalf("shelf feed: HTTP %d", st)
	}
	if len(shelf.Items) != 1 || shelf.Items[0].ID != bookID || shelf.Items[0].Title != "云端好书" || shelf.Items[0].Subtitle != "读到 第二章 云端续读" {
		t.Fatalf("cloud shelf items = %+v", shelf.Items)
	}

	// 6. Saving progress while signed in uploads cloud progress asynchronously.
	if st := call(t, c, "POST", "/api/v1/fanqie/progress", ReadProgress{BookID: bookID, ItemID: ch2, Paragraph: 2}, nil); st != http.StatusOK {
		t.Fatalf("save progress: HTTP %d", st)
	}
	deadline := time.Now().Add(2 * time.Second)
	for progressUploads.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if progressUploads.Load() == 0 {
		t.Fatal("expected SaveProgress to trigger cloud progress upload while signed in")
	}

	// 7. Logout clears session and removes fanqie-session.json.
	if st := call(t, c, "POST", "/api/v1/auth/fanqie/logout", nil, nil); st != http.StatusOK {
		t.Fatalf("logout: HTTP %d", st)
	}
	call(t, c, "GET", "/api/v1/auth/status", nil, &authResp)
	if authResp.Modes[ModeFanqie].SignedIn {
		t.Fatalf("still signed in after logout: %+v", authResp.Modes[ModeFanqie])
	}
	if _, err := os.Stat(sessFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session file should be removed after logout, err=%v", err)
	}

	// 8. Phone remote /remote/api/cookie imports raw Cookie string for fanqie.
	remoteBase, remoteKey, ok := strings.Cut(c.Info().RemoteWebURL, "/remote?k=")
	if !ok || remoteBase == "" || remoteKey == "" {
		t.Fatalf("unexpected RemoteWebURL: %q", c.Info().RemoteWebURL)
	}
	reqBody, _ := json.Marshal(map[string]any{"mode": "fanqie", "data": "sessionid=remote-sess; ttwid=remote-ttwid"})
	req, _ := http.NewRequest("POST", remoteBase+"/remote/api/cookie", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Remote-Key", remoteKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /remote/api/cookie: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("/remote/api/cookie fanqie HTTP %d: %s", resp.StatusCode, b)
	}
	var remoteAuth AuthState
	if err := json.NewDecoder(resp.Body).Decode(&remoteAuth); err != nil {
		t.Fatalf("decode remote auth: %v", err)
	}
	if !remoteAuth.SignedIn || remoteAuth.Account != "番茄书友" {
		t.Fatalf("remote fanqie import = %+v", remoteAuth)
	}

	// 9. Remote page lists fanqie and parseOpen recognizes fanqienovel.com/page/<id>.
	if !strings.Contains(string(remoteHTML), `<option value="fanqie">番茄小说</option>`) ||
		!strings.Contains(string(remoteHTML), `['fanqie','番茄小说']`) {
		t.Fatal("remote.html missing fanqie cookie option or search chip")
	}
	if target, ok := parseOpen("https://fanqienovel.com/page/" + bookID); !ok || target.Source != ModeFanqie || target.ID != bookID {
		t.Fatalf("parseOpen fanqie page = %+v, %v", target, ok)
	}
}

func TestCompanionSyncFanqieSessionAndLosslessShelfMerge(t *testing.T) {
	tOlder := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	tNewer := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// Prepare desktop-exported Fanqie session and shelf files.
	deskSessionJSON, err := fq.EncodeFileSecret(
		fq.AuthSecretKey,
		`{"cookies":{"sessionid":"desk-sess"},"user_id":"1001","nickname":"电脑书友"}`,
	)
	if err != nil {
		t.Fatal(err)
	}
	deskStore, err := fq.NewStore("", func() time.Time { return tOlder })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deskStore.AddToShelf(fq.ShelfItem{BookID: "7300000001", SourceID: fq.BuiltinSourceID, Title: "共享书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := deskStore.SetProgress(fq.ShelfItem{
		BookID:     "7300000001",
		SourceID:   fq.BuiltinSourceID,
		Title:      "共享书",
		LastItemID: "item-old",
		LastTitle:  "第1章 桌面旧进度",
		LastOrder:  1,
		LastReadAt: tOlder,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := deskStore.AddToShelf(fq.ShelfItem{BookID: "7300000002", SourceID: fq.BuiltinSourceID, Title: "桌面独有书"}); err != nil {
		t.Fatal(err)
	}
	deskShelfJSON, err := deskStore.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}

	// Fake Fanqie backend fails cloud shelf so test strictly verifies local lossless merge.
	srvFQ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srvFQ.Close)
	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.DisableAppChannel = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL = srvFQ.URL, srvFQ.URL
		cfg.HTTPClient = srvFQ.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	compSrv := companion.NewServer(companion.ServerConfig{StateDir: t.TempDir(), Name: "Desktop"}, companion.Handlers{
		Export: func(context.Context, []string) (companion.Export, error) {
			return companion.Export{Files: []companion.File{
				{Path: "Douyin/fanqie/fanqie-session.json", Data: deskSessionJSON},
				{Path: "Douyin/fanqie/fanqie-shelf.json", Data: deskShelfJSON},
			}}, nil
		},
	})
	if err := compSrv.Start(); err != nil {
		t.Fatal(err)
	}
	defer compSrv.Close()

	c := startCore(t, Config{DeviceID: "tv-fq", DeviceName: "客厅电视"})

	// Seed TV-local shelf with newer progress on 7300000001 and a TV-only book 7300000003.
	tvStore, err := fq.NewStore(filepath.Join(c.env.profileDir, "fanqie"), func() time.Time { return tNewer })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tvStore.AddToShelf(fq.ShelfItem{BookID: "7300000001", SourceID: fq.BuiltinSourceID, Title: "共享书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tvStore.SetProgress(fq.ShelfItem{
		BookID:     "7300000001",
		SourceID:   fq.BuiltinSourceID,
		Title:      "共享书",
		LastItemID: "item-new",
		LastTitle:  "第8章 电视新进度",
		LastOrder:  8,
		LastReadAt: tNewer,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tvStore.AddToShelf(fq.ShelfItem{BookID: "7300000003", SourceID: fq.BuiltinSourceID, Title: "电视独有书"}); err != nil {
		t.Fatal(err)
	}

	code, _ := compSrv.NewCode()
	if st := call(t, c, "POST", "/api/v1/companion/pair", map[string]any{"host": "127.0.0.1", "port": compSrv.Port(), "code": code}, nil); st != http.StatusOK {
		t.Fatalf("pair: HTTP %d", st)
	}
	if st := call(t, c, "POST", "/api/v1/companion/sync", nil, nil); st != http.StatusOK {
		t.Fatalf("sync: HTTP %d", st)
	}

	// Verify TV immediately reports Fanqie signed in (without entering Fanqie first).
	var authResp struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	call(t, c, "GET", "/api/v1/auth/status", nil, &authResp)
	if !authResp.Modes[ModeFanqie].SignedIn || authResp.Modes[ModeFanqie].Account != "电脑书友" {
		t.Fatalf("fanqie auth after companion sync = %+v", authResp.Modes[ModeFanqie])
	}
	sessInfo, err := os.Stat(filepath.Join(c.env.profileDir, "fanqie", "fanqie-session.json"))
	if err != nil {
		t.Fatalf("synced fanqie-session.json missing: %v", err)
	}
	if runtime.GOOS != "windows" && sessInfo.Mode().Perm() != 0o600 {
		t.Fatalf("synced session perm = %04o, want 0600", sessInfo.Mode().Perm())
	}

	// Verify lossless shelf merge: desktop-only book added, TV-only book kept, TV newer progress preserved.
	var shelf FeedPage
	call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=shelf", nil, &shelf)
	byID := make(map[string]MediaCard, len(shelf.Items))
	for _, it := range shelf.Items {
		byID[it.ID] = it
	}
	if len(byID) != 3 {
		t.Fatalf("merged shelf count = %d, items = %+v", len(byID), shelf.Items)
	}
	if byID["7300000001"].Subtitle != "读到 第8章 电视新进度" {
		t.Fatalf("TV newer progress overwritten: %+v", byID["7300000001"])
	}
	if byID["7300000002"].Title != "桌面独有书" || byID["7300000003"].Title != "电视独有书" {
		t.Fatalf("missing merged books: %+v", byID)
	}
}

func TestFanqieShelfFeedLargeMultiBatchSync(t *testing.T) {
	const totalBooks = 110 // 3 batches: 50, 50, 10
	var multiCalls, simpleCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/api/reader/user/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"id":"889900","name":"番茄书友"}}`)
		case "/reading/bookapi/bookshelf/info/v:version/":
			rows := make([]string, totalBooks)
			for i := 0; i < totalBooks; i++ {
				rows[i] = fmt.Sprintf(`{"book_id":"%d","book_type":0,"add_shelf_time":%d}`, 7500000000+i, 1796600000+i)
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[`+strings.Join(rows, ",")+`]}}`)
		case "/api/bookshelf/multidetail":
			multiCalls.Add(1)
			var req struct {
				Books []struct {
					BookID string `json:"book_id"`
				} `json:"books"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			details := make([]string, len(req.Books))
			for i, b := range req.Books {
				details[i] = fmt.Sprintf(`{"book_id":%q,"book_name":"电视书%s","author":"作者","thumb_url":"https://img.example.com/%s.jpg"}`, b.BookID, b.BookID[len(b.BookID)-3:], b.BookID)
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[`+strings.Join(details, ",")+`]}}`)
		case "/api/book/simple/info":
			simpleCalls.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.DisableAppChannel = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL = srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	c := startCore(t, Config{})
	if st := call(t, c, "POST", "/api/v1/auth/fanqie/import", []map[string]string{{"name": "sessionid", "value": "valid-sess"}}, nil); st != http.StatusOK {
		t.Fatalf("import auth: HTTP %d", st)
	}
	var shelf FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=shelf", nil, &shelf); st != http.StatusOK {
		t.Fatalf("shelf feed: HTTP %d", st)
	}
	if len(shelf.Items) != totalBooks {
		t.Fatalf("shelf len = %d, want %d", len(shelf.Items), totalBooks)
	}
	if multiCalls.Load() != 3 || simpleCalls.Load() != 0 {
		t.Fatalf("calls = (multi=%d simple=%d), want (3, 0)", multiCalls.Load(), simpleCalls.Load())
	}
}

func TestFanqieTVScoresAcrossFeedSearchDetailAndShelf(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const bookID = "7200000000000000099"
	const chID = "7200000000000000901"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/service/2/device_register/":
			_, _ = io.WriteString(w, `{"device_id_str":"7100000000000001","install_id_str":"7100000000000002"}`)
		case "/api/rank/recommend/list":
			_, _ = io.WriteString(w, fmt.Sprintf(`{"code":0,"message":"success","data":{"book_list":[{"book_id":%q,"book_name":"山海纪","author":"阿甲","category":"玄幻","thumb_url":"https://img.example.com/1.jpg","rank_score":"2550万热度"}]}}`, bookID))
		case "/api/novel/channel/homepage/search/search/v1/":
			_, _ = io.WriteString(w, fmt.Sprintf(`{"code":0,"message":"success","data":{"has_more":false,"offset":1,"ret_data":[{"book_id":%q,"title":"山海纪","author":"阿甲","category":"玄幻","genre":"0","thumb_url":"https://img.example.com/1.jpg","score":""}]}}`, bookID))
		case "/page/" + bookID:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, fmt.Sprintf(`<html><script>window.__INITIAL_STATE__={"page":{"bookId":%q,"bookName":"山海纪","author":"阿甲","abstract":"简介","category":"玄幻","wordNumber":80000,"chapterTotal":1}};</script></html>`, bookID))
		case "/reading/bookapi/directory/all_items/v":
			_, _ = io.WriteString(w, fmt.Sprintf(`{"code":0,"data":{"book_info":{"book_id":%q,"book_name":"山海纪","author":"阿甲","score":"9.7"},"item_data_list":[{"item_id":%q,"title":"第一章","volume_name":"正文"}]}}`, bookID, chID))
		case "/reading/bookapi/multi-detail/v":
			_, _ = io.WriteString(w, fmt.Sprintf(`{"code":0,"message":"SUCCESS","data":[{"book_id":%q,"score":"9.7"}]}`, bookID))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL, cfg.AppAPIOrigin, cfg.AppRegisterOrigin = srv.URL, srv.URL, srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	c := startCore(t, Config{})

	// 1. Discover feed replaces heat rank_score with real 9.7 rating via multi-detail.
	var disc FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=discover", nil, &disc); st != http.StatusOK {
		t.Fatalf("discover feed: HTTP %d", st)
	}
	if len(disc.Items) != 1 || disc.Items[0].Score != "9.7" {
		t.Fatalf("discover card = %+v, want score 9.7", disc.Items)
	}

	// 2. Search returns 9.7 on MediaCard.
	var sr struct {
		Sections []SearchSection `json:"sections"`
	}
	if st := call(t, c, "GET", "/api/v1/search?mode=fanqie&q=%E5%B1%B1%E6%B5%B7", nil, &sr); st != http.StatusOK {
		t.Fatalf("search: HTTP %d", st)
	}
	if len(sr.Sections) == 0 || len(sr.Sections[0].Items) != 1 || sr.Sections[0].Items[0].Score != "9.7" {
		t.Fatalf("search sections = %+v, want score 9.7", sr.Sections)
	}

	// 3. Detail returns Card.Score = "9.7".
	var det Detail
	if st := call(t, c, "GET", "/api/v1/modes/fanqie/detail?id="+bookID, nil, &det); st != http.StatusOK {
		t.Fatalf("detail: HTTP %d", st)
	}
	if det.Card.Score != "9.7" {
		t.Fatalf("detail Card.Score = %q, want 9.7", det.Card.Score)
	}

	// 4. Collecting book persists score onto bookshelf feed.
	if st := call(t, c, "POST", "/api/v1/play/interact", Interaction{Source: ModeFanqie, ID: bookID, Action: "collect", On: true}, nil); st != http.StatusOK {
		t.Fatalf("collect: HTTP %d", st)
	}
	var shelf FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/fanqie/feed?channel=shelf", nil, &shelf); st != http.StatusOK {
		t.Fatalf("shelf feed: HTTP %d", st)
	}
	if len(shelf.Items) != 1 || shelf.Items[0].Score != "9.7" {
		t.Fatalf("shelf card = %+v, want score 9.7", shelf.Items)
	}
}

func TestFanqieOfficialAudioTonesAndPlay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const (
		bookMulti    = "7200000000000000201"
		bookFallback = "7200000000000000202"
		bookNoAudio  = "7200000000000000299"
		ch1          = "7200000000000000211"
		ch2          = "7200000000000000212"
		chUnrendered = "7200000000000000213"
		expireUnix   = int64(1799000000)
	)
	audioBytes80 := []byte("FAKE-FANQIE-OFFICIAL-AUDIO-TONE-80-PAYLOAD")
	audioBytes74 := []byte("FAKE-FANQIE-OFFICIAL-AUDIO-TONE-74-FALLBACK")

	var (
		mu                sync.Mutex
		seenFallbackTones []string
	)

	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	baseURL := "http://" + srv.Listener.Addr().String()

	mux.HandleFunc("/service/2/device_register/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"device_id_str":"7100000000000011","install_id_str":"7100000000000012"}`)
	})
	mux.HandleFunc("/reading/bookapi/audio/toneinfo/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("book_id") {
		case bookMulti:
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"relate_novel_bookid": "`+bookMulti+`",
					"tts_tones": [
						{"id": 80, "title": "升级版", "is_multi_tone": true, "parent_tone_id": 51, "description": "自然流畅", "badge": "多角色", "tone_gender": 0},
						{"id": 51, "title": "经典版", "is_multi_tone": true, "parent_tone_id": 51, "description": "很多人听", "badge": "多角色", "tone_gender": 0},
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1}
					],
					"book_infos": [
						{"book_id": "`+bookMulti+`", "first_chapter_item_id": "`+ch1+`", "tts_status": "1"}
					]
				}
			}`)
		case bookFallback:
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"relate_novel_bookid": "`+bookFallback+`",
					"tts_tones": [
						{"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1}
					],
					"book_infos": [
						{"book_id": "`+bookFallback+`", "first_chapter_item_id": "`+ch2+`", "tts_status": "1"}
					]
				}
			}`)
		default:
			_, _ = io.WriteString(w, `{"code": 101049, "message": "NO_AUDIO_PRODUCT"}`)
		}
	})
	mux.HandleFunc("/reading/reader/audio/playinfo/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		bookID := q.Get("book_id")
		itemID := q.Get("item_ids")
		tone := q.Get("tone_id")

		if bookID == bookFallback {
			mu.Lock()
			seenFallbackTones = append(seenFallbackTones, tone)
			mu.Unlock()
			if tone == "80" || itemID == chUnrendered {
				_, _ = io.WriteString(w, `{"code": 101019, "message": "NO_THIS_TONE"}`)
				return
			}
			vm, _ := json.Marshal(map[string]any{
				"video_duration": 8.25,
				"url_expire":     expireUnix,
				"video_list": map[string]any{
					"video_1": map[string]any{
						"codec_type": "aac",
						"bitrate":    64000,
						"size":       len(audioBytes74),
					},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": []map[string]any{{
					"main_url":    baseURL + "/audio/ch2-74.mp4",
					"is_encrypt":  false,
					"item_id":     itemID,
					"video_model": string(vm),
				}},
			})
			return
		}

		vm, _ := json.Marshal(map[string]any{
			"video_duration": 12.5,
			"url_expire":     expireUnix,
			"volume": map[string]any{
				"loudness": -14.5,
				"peak":     0.91,
			},
			"video_list": map[string]any{
				"video_1": map[string]any{
					"codec_type": "opus",
					"bitrate":    50396,
					"size":       len(audioBytes80),
				},
			},
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":    0,
			"message": "SUCCESS",
			"data": []map[string]any{{
				"main_url":    baseURL + "/audio/ch1-80.mp4",
				"backup_url":  baseURL + "/audio/ch1-80-bak.mp4",
				"is_encrypt":  false,
				"item_id":     itemID,
				"video_model": string(vm),
			}},
		})
	})
	mux.HandleFunc("/audio/ch1-80.mp4", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "ch1-80.mp4", time.Time{}, bytes.NewReader(audioBytes80))
	})
	mux.HandleFunc("/audio/ch2-74.mp4", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "ch2-74.mp4", time.Time{}, bytes.NewReader(audioBytes74))
	})

	srv.Start()
	t.Cleanup(srv.Close)

	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL, cfg.AppAPIOrigin, cfg.AppRegisterOrigin = srv.URL, srv.URL, srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	c := startCore(t, Config{})

	// 1. Tone catalog returns ordered multi-role and standard tones with defaultToneId=80.
	var tonesResp FanqieAudioTones
	if st := call(t, c, "GET", "/api/v1/fanqie/audio/tones?book="+bookMulti, nil, &tonesResp); st != http.StatusOK {
		t.Fatalf("GET /api/v1/fanqie/audio/tones: HTTP %d", st)
	}
	if tonesResp.BookID != bookMulti || tonesResp.DefaultToneID != 80 || tonesResp.TTSStatus != "1" {
		t.Fatalf("tones header = %+v", tonesResp)
	}
	if len(tonesResp.Tones) != 3 ||
		tonesResp.Tones[0].ID != 80 || !tonesResp.Tones[0].MultiTone || tonesResp.Tones[0].DisplayName != "多角色 · 升级版" ||
		tonesResp.Tones[1].ID != 51 || !tonesResp.Tones[1].MultiTone || tonesResp.Tones[1].DisplayName != "多角色 · 经典版" ||
		tonesResp.Tones[2].ID != 74 || tonesResp.Tones[2].MultiTone || tonesResp.Tones[2].DisplayName != "成熟大叔音升级版" {
		t.Fatalf("unexpected tones = %+v", tonesResp.Tones)
	}

	// 2. Audio play returns loopback stream URL, metadata, and serves audio bytes cleanly.
	var play1 FanqieAudioPlay
	if st := call(t, c, "GET", "/api/v1/fanqie/audio/play?book="+bookMulti+"&item="+ch1+"&tone=80", nil, &play1); st != http.StatusOK {
		t.Fatalf("GET /api/v1/fanqie/audio/play tone=80: HTTP %d", st)
	}
	if play1.SessionID == "" || play1.BookID != bookMulti || play1.ItemID != ch1 ||
		play1.ToneID != 80 || play1.ToneTitle != "多角色 · 升级版" ||
		play1.DurationMS != 12500 || play1.Codec != "opus" || play1.Bitrate != 50396 ||
		play1.Size != int64(len(audioBytes80)) ||
		play1.ExpiresAt == nil || !play1.ExpiresAt.Equal(time.Unix(expireUnix, 0).UTC()) {
		t.Fatalf("unexpected play1 = %+v", play1)
	}
	if !strings.HasPrefix(play1.StreamURL, "http://127.0.0.1:") {
		t.Fatalf("play1.StreamURL = %q, want loopback proxy URL", play1.StreamURL)
	}
	if got := httpGet(t, play1.StreamURL); got != string(audioBytes80) {
		t.Fatalf("play1 stream bytes = %q, want %q", got, string(audioBytes80))
	}

	// 3. DELETE /api/v1/play/{sessionId} releases the proxy route cleanly.
	if st := call(t, c, "DELETE", "/api/v1/play/"+play1.SessionID, nil, nil); st != http.StatusOK {
		t.Fatalf("DELETE /api/v1/play/%s: HTTP %d", play1.SessionID, st)
	}
	closedResp, err := http.Get(play1.StreamURL)
	if err != nil {
		t.Fatalf("GET closed streamUrl: %v", err)
	}
	_ = closedResp.Body.Close()
	if closedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("closed streamUrl status = %d, want 404", closedResp.StatusCode)
	}

	// 4. Tone 80 returning code=101019 NO_THIS_TONE automatically falls back to tone 74.
	var play2 FanqieAudioPlay
	if st := call(t, c, "GET", "/api/v1/fanqie/audio/play?book="+bookFallback+"&item="+ch2+"&tone=80", nil, &play2); st != http.StatusOK {
		t.Fatalf("GET /api/v1/fanqie/audio/play fallback: HTTP %d", st)
	}
	if play2.SessionID == "" || play2.ToneID != 74 || play2.ToneTitle != "成熟大叔音升级版" ||
		play2.DurationMS != 8250 || play2.Codec != "aac" || play2.Bitrate != 64000 {
		t.Fatalf("unexpected fallback play2 = %+v", play2)
	}
	mu.Lock()
	gotTones := append([]string(nil), seenFallbackTones...)
	mu.Unlock()
	if len(gotTones) != 2 || gotTones[0] != "80" || gotTones[1] != "74" {
		t.Fatalf("fallback playinfo tones = %v, want [80 74]", gotTones)
	}
	if got := httpGet(t, play2.StreamURL); got != string(audioBytes74) {
		t.Fatalf("play2 stream bytes = %q, want %q", got, string(audioBytes74))
	}
	if st := call(t, c, "DELETE", "/api/v1/play/"+play2.SessionID, nil, nil); st != http.StatusOK {
		t.Fatalf("DELETE /api/v1/play/%s: HTTP %d", play2.SessionID, st)
	}

	// 5. A listed tone with no audio for the chapter answers no_chapter_audio, so the
	// client streams it.
	var noAudio struct {
		Error Error `json:"error"`
	}
	if st := call(t, c, "GET", "/api/v1/fanqie/audio/play?book="+bookFallback+"&item="+chUnrendered+"&tone=74", nil, &noAudio); st != http.StatusNotFound || noAudio.Error.Code != "no_chapter_audio" {
		t.Fatalf("unrendered chapter = HTTP %d %+v, want 404 no_chapter_audio", st, noAudio)
	}

	// 6. Input validation and not-found error mapping.
	for _, tc := range []struct {
		name string
		path string
		want int
	}{
		{"tones_missing_book", "/api/v1/fanqie/audio/tones", http.StatusBadRequest},
		{"tones_invalid_book", "/api/v1/fanqie/audio/tones?book=bad-id!", http.StatusBadRequest},
		{"tones_no_audio_product", "/api/v1/fanqie/audio/tones?book=" + bookNoAudio, http.StatusNotFound},
		{"play_missing_book", "/api/v1/fanqie/audio/play?item=" + ch1, http.StatusBadRequest},
		{"play_missing_item", "/api/v1/fanqie/audio/play?book=" + bookMulti, http.StatusBadRequest},
		{"play_invalid_tone_str", "/api/v1/fanqie/audio/play?book=" + bookMulti + "&item=" + ch1 + "&tone=abc", http.StatusBadRequest},
		{"play_negative_tone", "/api/v1/fanqie/audio/play?book=" + bookMulti + "&item=" + ch1 + "&tone=-1", http.StatusBadRequest},
	} {
		if st := call(t, c, "GET", tc.path, nil, nil); st != tc.want {
			t.Errorf("%s (%s): HTTP %d, want %d", tc.name, tc.path, st, tc.want)
		}
	}
}

func TestFanqieOfficialAudioStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const (
		bookID       = "7200000000000000301"
		itemStream   = "7200000000000000311"
		itemOffAudio = "7200000000000000312"
		itemGate     = "7200000000000000313"
		expireUnix   = int64(1799000500)
	)
	seg1Bytes := []byte("FAKE-STREAMTTS-SEGMENT-1-BYTES")
	seg2Bytes := []byte("FAKE-STREAMTTS-SEGMENT-2-BYTES")
	offBytes := []byte("FAKE-STREAMTTS-OFF-AUDIO-BYTES")

	type errEnvelope struct {
		Error Error `json:"error"`
	}

	var (
		streamCalls atomic.Int32
		mu          sync.Mutex
		seenTaskIDs []string
	)

	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	baseURL := "http://" + srv.Listener.Addr().String()

	mux.HandleFunc("/service/2/device_register/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"device_id_str":"7100000000000021","install_id_str":"7100000000000022"}`)
	})
	mux.HandleFunc("/api/reader/user/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"id":"889900","name":"番茄书友"}}`)
	})
	mux.HandleFunc("/reading/bookapi/bookshelf/info/v:version/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
	})
	mux.HandleFunc("/reading/bookapi/read_history/list/v:version/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[]}}`)
	})
	mux.HandleFunc("/reading/media/streamtts/item/", func(w http.ResponseWriter, r *http.Request) {
		streamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if _, err := r.Cookie("sessionid"); err != nil {
			// What Fanqie answers a signed-out reader for a chapter with prebuilt audio.
			fmt.Fprint(w, `{"code": 102049, "message": "STREAM_TTS_ACCOUNT_GATE"}`)
			return
		}
		var body struct {
			BookID int64  `json:"book_id"`
			ItemID int64  `json:"item_id"`
			ToneID int64  `json:"tone_id"`
			TaskID string `json:"task_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch fmt.Sprintf("%d", body.ItemID) {
		case itemStream:
			mu.Lock()
			seenTaskIDs = append(seenTaskIDs, body.TaskID)
			mu.Unlock()
			if body.TaskID == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":    0,
					"message": "SUCCESS",
					"data": map[string]any{
						"stream_audio_info": map[string]any{
							"task_id":                   "stream-task-1",
							"domain":                    baseURL,
							"is_end":                    false,
							"status":                    1,
							"req_gap_ms":                400,
							"predict_audio_duration_ms": 5200,
							"audio_datas": []map[string]any{{
								"part_no":             1,
								"sentence_index":      0,
								"duration_ms":         2100,
								"predict_duration_ms": 2150,
								"uri":                 "/stream/seg1.mp3",
								"reader_sentence_part": map[string]any{
									"para_index":   0,
									"start_offset": 0,
									"end_offset":   8,
									"text":         "第一句正文。",
								},
							}},
						},
						"user_select_point": map[string]any{
							"tts_sentence_index": 3,
						},
						"not_support_audio_sync": true,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": map[string]any{
					"stream_audio_info": map[string]any{
						"task_id":    body.TaskID,
						"domain":     baseURL,
						"is_end":     true,
						"status":     2,
						"req_gap_ms": 0,
						"audio_datas": []map[string]any{
							{
								"part_no":        1,
								"sentence_index": 0,
								"duration_ms":    2100,
								"uri":            "/stream/seg1.mp3",
								"reader_sentence_part": map[string]any{
									"para_index":   0,
									"start_offset": 0,
									"end_offset":   8,
									"text":         "第一句正文。",
								},
							},
							{
								"part_no":        2,
								"sentence_index": 1,
								"duration_ms":    1850,
								"uri":            "/stream/seg2.mp3",
								"reader_sentence_part": map[string]any{
									"para_index":   2,
									"start_offset": 3,
									"end_offset":   11,
									"text":         "第二句正文。",
								},
							},
						},
					},
				},
			})
		case itemOffAudio:
			vm, _ := json.Marshal(map[string]any{
				"video_duration": 15.5,
				"url_expire":     expireUnix,
				"volume": map[string]any{
					"loudness": -14.0,
					"peak":     0.88,
				},
				"video_list": map[string]any{
					"video_1": map[string]any{
						"codec_type": "opus",
						"bitrate":    50396,
						"size":       len(offBytes),
					},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "SUCCESS",
				"data": map[string]any{
					"off_audio_info": map[string]any{
						"main_url":    baseURL + "/stream/off-chapter.mp4",
						"is_encrypt":  false,
						"item_id":     itemOffAudio,
						"video_model": string(vm),
					},
					"stream_audio_info": nil,
				},
			})
		case itemGate:
			w.Header().Set("X-Tt-Agw-Login", "0")
			_, _ = io.WriteString(w, `{"code": 102049, "message": "<UNSET>"}`)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/stream/seg1.mp3", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "seg1.mp3", time.Time{}, bytes.NewReader(seg1Bytes))
	})
	mux.HandleFunc("/stream/seg2.mp3", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "seg2.mp3", time.Time{}, bytes.NewReader(seg2Bytes))
	})
	mux.HandleFunc("/stream/off-chapter.mp4", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "off-chapter.mp4", time.Time{}, bytes.NewReader(offBytes))
	})

	srv.Start()
	t.Cleanup(srv.Close)

	old := newFQService
	newFQService = func(cfg fq.Config) (*fq.Service, error) {
		cfg.DisableOHG = true
		cfg.QPS, cfg.Burst = 1000, 1000
		cfg.WebBaseURL, cfg.SearchBaseURL, cfg.AppAPIOrigin, cfg.AppRegisterOrigin = srv.URL, srv.URL, srv.URL, srv.URL
		cfg.HTTPClient = srv.Client()
		return fq.NewService(cfg)
	}
	t.Cleanup(func() { newFQService = old })

	c := startCore(t, Config{})

	// 1. Unsigned request goes upstream anonymously; the account gate returns HTTP 401 need_login.
	var unauthErr errEnvelope
	if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", FanqieAudioStreamRequest{
		BookID: bookID,
		ItemID: itemStream,
		ToneID: 80,
	}, &unauthErr); st != http.StatusUnauthorized || unauthErr.Error.Code != "need_login" || unauthErr.Error.Action != ActionLogin {
		t.Fatalf("unsigned stream = HTTP %d %+v, want 401 need_login", st, unauthErr)
	}
	if streamCalls.Load() != 1 {
		t.Fatalf("unsigned stream hit upstream %d times, want 1 anonymous request", streamCalls.Load())
	}

	// Sign in via cookie import.
	if st := call(t, c, "POST", "/api/v1/auth/fanqie/import", []map[string]string{
		{"name": "sessionid", "value": "stream-sess"},
		{"name": "ttreq", "value": "1%3Astream-ttreq"},
	}, nil); st != http.StatusOK {
		t.Fatalf("import fanqie auth: HTTP %d", st)
	}

	// 2. Signed-in 2-page taskId polling reuses sessionId; both pages serve audio
	// and DELETE /api/v1/play/{sessionId} releases both pages' proxy URLs.
	var page1 FanqieAudioStream
	if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", FanqieAudioStreamRequest{
		BookID: bookID,
		ItemID: itemStream,
		ToneID: 80,
	}, &page1); st != http.StatusOK {
		t.Fatalf("page1 stream: HTTP %d", st)
	}
	if page1.SessionID == "" || page1.BookID != bookID || page1.ItemID != itemStream ||
		page1.ToneID != 80 || page1.TaskID != "stream-task-1" || page1.IsEnd ||
		page1.Status != 1 || page1.ReqGapMS != 400 || page1.PredictDurationMS != 5200 ||
		page1.StartSentenceIndex != 3 || !page1.NotSupportAudioSync || page1.OffAudio != nil {
		t.Fatalf("unexpected page1 = %+v", page1)
	}
	if len(page1.Segments) != 1 {
		t.Fatalf("page1 segments len = %d, want 1", len(page1.Segments))
	}
	seg1 := page1.Segments[0]
	if seg1.PartNo != 1 || seg1.SentenceIndex != 0 || seg1.DurationMS != 2100 || seg1.PredictDurationMS != 2150 ||
		!seg1.HasParaIndex || seg1.ParaIndex != 0 || seg1.StartOffset != 0 || seg1.EndOffset != 8 || seg1.Text != "第一句正文。" {
		t.Fatalf("unexpected page1 seg[0] = %+v", seg1)
	}
	if !strings.HasPrefix(seg1.StreamURL, "http://127.0.0.1:") {
		t.Fatalf("page1 seg[0].StreamURL = %q, want loopback proxy URL", seg1.StreamURL)
	}
	if got := httpGet(t, seg1.StreamURL); got != string(seg1Bytes) {
		t.Fatalf("page1 seg[0] bytes = %q, want %q", got, string(seg1Bytes))
	}

	var page2 FanqieAudioStream
	if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", FanqieAudioStreamRequest{
		SessionID: page1.SessionID,
		BookID:    bookID,
		ItemID:    itemStream,
		ToneID:    80,
		TaskID:    page1.TaskID,
	}, &page2); st != http.StatusOK {
		t.Fatalf("page2 stream: HTTP %d", st)
	}
	if page2.SessionID != page1.SessionID || page2.TaskID != "stream-task-1" || !page2.IsEnd || page2.Status != 2 {
		t.Fatalf("unexpected page2 = %+v (want sessionId=%q)", page2, page1.SessionID)
	}
	if len(page2.Segments) != 2 {
		t.Fatalf("page2 segments len = %d, want 2", len(page2.Segments))
	}
	if page2.Segments[0].StreamURL != seg1.StreamURL {
		t.Fatalf("page2 overlapping seg[0].StreamURL = %q, want reused %q", page2.Segments[0].StreamURL, seg1.StreamURL)
	}
	seg2 := page2.Segments[1]
	if seg2.PartNo != 2 || seg2.SentenceIndex != 1 || seg2.DurationMS != 1850 ||
		!seg2.HasParaIndex || seg2.ParaIndex != 2 || seg2.StartOffset != 3 || seg2.EndOffset != 11 || seg2.Text != "第二句正文。" {
		t.Fatalf("unexpected page2 seg[1] = %+v", seg2)
	}
	if !strings.HasPrefix(seg2.StreamURL, "http://127.0.0.1:") {
		t.Fatalf("page2 seg[0].StreamURL = %q, want loopback proxy URL", seg2.StreamURL)
	}
	if got := httpGet(t, seg1.StreamURL); got != string(seg1Bytes) {
		t.Fatalf("page1 seg[0] bytes after page2 = %q, want %q", got, string(seg1Bytes))
	}
	if got := httpGet(t, seg2.StreamURL); got != string(seg2Bytes) {
		t.Fatalf("page2 seg[0] bytes = %q, want %q", got, string(seg2Bytes))
	}
	mu.Lock()
	gotTasks := append([]string(nil), seenTaskIDs...)
	mu.Unlock()
	if len(gotTasks) != 2 || gotTasks[0] != "" || gotTasks[1] != "stream-task-1" {
		t.Fatalf("upstream taskIds = %v, want [\"\" \"stream-task-1\"]", gotTasks)
	}

	if st := call(t, c, "DELETE", "/api/v1/play/"+page1.SessionID, nil, nil); st != http.StatusOK {
		t.Fatalf("DELETE /api/v1/play/%s: HTTP %d", page1.SessionID, st)
	}
	for name, u := range map[string]string{"page1": seg1.StreamURL, "page2": seg2.StreamURL} {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET closed %s streamUrl: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("closed %s streamUrl status = %d, want 404", name, resp.StatusCode)
		}
	}

	// 3. off_audio_info response returns proxied offAudio.streamUrl and non-nil empty segments.
	var offResp FanqieAudioStream
	if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", FanqieAudioStreamRequest{
		BookID: bookID,
		ItemID: itemOffAudio,
		ToneID: 80,
	}, &offResp); st != http.StatusOK {
		t.Fatalf("off_audio stream: HTTP %d", st)
	}
	if offResp.SessionID == "" || offResp.Segments == nil || len(offResp.Segments) != 0 || offResp.OffAudio == nil {
		t.Fatalf("unexpected off_audio response = %+v", offResp)
	}
	if offResp.OffAudio.SessionID != offResp.SessionID || offResp.OffAudio.BookID != bookID || offResp.OffAudio.ItemID != itemOffAudio ||
		offResp.OffAudio.DurationMS != 15500 || offResp.OffAudio.Codec != "opus" || offResp.OffAudio.Bitrate != 50396 ||
		offResp.OffAudio.Size != int64(len(offBytes)) ||
		offResp.OffAudio.ExpiresAt == nil || !offResp.OffAudio.ExpiresAt.Equal(time.Unix(expireUnix, 0).UTC()) {
		t.Fatalf("unexpected offAudio = %+v", offResp.OffAudio)
	}
	if !strings.HasPrefix(offResp.OffAudio.StreamURL, "http://127.0.0.1:") {
		t.Fatalf("offAudio.StreamURL = %q, want loopback proxy URL", offResp.OffAudio.StreamURL)
	}
	if got := httpGet(t, offResp.OffAudio.StreamURL); got != string(offBytes) {
		t.Fatalf("offAudio bytes = %q, want %q", got, string(offBytes))
	}
	if st := call(t, c, "DELETE", "/api/v1/play/"+offResp.SessionID, nil, nil); st != http.StatusOK {
		t.Fatalf("DELETE offAudio session %s: HTTP %d", offResp.SessionID, st)
	}
	if resp, err := http.Get(offResp.OffAudio.StreamURL); err != nil {
		t.Fatalf("GET closed offAudio streamUrl: %v", err)
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("closed offAudio streamUrl status = %d, want 404", resp.StatusCode)
		}
	}

	// 4. code=102049 returns HTTP 401 need_login without clearing user's Auth state.
	var gateErr errEnvelope
	if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", FanqieAudioStreamRequest{
		BookID: bookID,
		ItemID: itemGate,
		ToneID: 80,
	}, &gateErr); st != http.StatusUnauthorized || gateErr.Error.Code != "need_login" || gateErr.Error.Action != ActionLogin {
		t.Fatalf("code=102049 stream = HTTP %d %+v, want 401 need_login", st, gateErr)
	}
	var authResp struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/auth/status", nil, &authResp); st != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/status: HTTP %d", st)
	}
	if !authResp.Modes[ModeFanqie].SignedIn || authResp.Modes[ModeFanqie].Account != "番茄书友" {
		t.Fatalf("code=102049 cleared Auth state: %+v", authResp.Modes[ModeFanqie])
	}

	// 5. Request validation.
	for _, tc := range []struct {
		name string
		req  FanqieAudioStreamRequest
	}{
		{"missing_book_id", FanqieAudioStreamRequest{ItemID: itemStream}},
		{"missing_item_id", FanqieAudioStreamRequest{BookID: bookID}},
		{"negative_tone_id", FanqieAudioStreamRequest{BookID: bookID, ItemID: itemStream, ToneID: -1}},
	} {
		if st := call(t, c, "POST", "/api/v1/fanqie/audio/stream", tc.req, nil); st != http.StatusBadRequest {
			t.Errorf("%s: HTTP %d, want 400", tc.name, st)
		}
	}
}
