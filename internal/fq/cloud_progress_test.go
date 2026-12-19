// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShelfMobileProgressSurvivesStaleHistory(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			io.WriteString(w, `{"code":0,"data":{"book_shelf_info":[{"book_id":"7100000584","book_type":0,"add_shelf_time":1796600000,"last_operate_time":1796609000}]}}`)
		case "/api/bookshelf/multidetail":
			io.WriteString(w, `{"code":0,"data":{"detail_list":[{"book_id":"7100000584","book_name":"跨端阅读"}]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			io.WriteString(w, `{"code":0,"data":{"data_list":[{"book_id":"7100000584","item_id":"3352","read_timestamp_ms":1796601000000}]}}`)
		case "/api/reader/book/progress":
			requests.Add(1)
			io.WriteString(w, `{"code":0,"message":"success","data":[
				{"book_id":"7100000422","item_id":"9000","read_timestamp":"1797008470","read_progress":10000},
				{"book_id":"7100000584","item_id":"3439","read_timestamp":"1797008469","read_progress":7777,"index":"0","genre_type":"0"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	svc := newTestCloudService(t, srv, time.Now)
	if _, err := svc.SetAuthCookieString("sessionid=test"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := svc.SyncCloudShelf(t.Context()); err != nil {
			t.Fatal(err)
		}
		it, _ := svc.GetShelfItem(BuiltinSourceID, "7100000584")
		if it.CloudProgress == nil || it.CloudProgress.ItemID != "3439" || it.CloudProgress.ProgressRate != 0.7777 || it.CloudProgress.UpdatedAt.Unix() != 1797008469 || it.LastItemID != "3439" || requests.Load() != 1 {
			t.Fatalf("progress=%+v last=%s requests=%d", it.CloudProgress, it.LastItemID, requests.Load())
		}
	}
}

func TestBookProgressUnitsAndIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		rate       float64
		missing    bool
	}{
		{"start", `[{"book_id":7100000584,"item_id":3439,"read_timestamp":1797008469,"read_progress":0}]`, 0, false},
		{"early", `[{"book_id_str":"7100000584","item_id":3439,"read_timestamp":1797008469,"read_progress":50}]`, .005, false},
		{"finished", `[{"series_id":"7100000584","item_id":3439,"read_timestamp":1797008469,"read_progress":10000}]`, 1, false},
		{"object", `{"item_id":"3439","read_timestamp":"1797008469","read_progress":5000}`, .5, false},
		{"legacy percent", `{"item_id":"3439","read_timestamp":"1797008469","progress_rate":50}`, .5, false},
		{"other book", `[{"book_id":"7100000422","item_id":3439,"read_timestamp":1797008469}]`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `{"code":0,"data":`+tc.data+`}`)
			}))
			defer srv.Close()
			svc := newTestCloudService(t, srv, time.Now)
			cp, err := svc.web.fetchBookProgress(t.Context(), "7100000584", "sessionid=test")
			if tc.missing {
				if err == nil {
					t.Fatalf("accepted unrelated book: %+v", cp)
				}
				return
			}
			if err != nil || cp.BookID != "7100000584" || cp.ItemID != "3439" || cp.UpdatedAt.Unix() != 1797008469 || cp.ProgressRate != tc.rate {
				t.Fatalf("got %+v, %v, want rate %v", cp, err, tc.rate)
			}
		})
	}
}

func TestSyncCloudShelfMergesCloudProgressAndIsolatesCustomSources(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	cloudUnreadTS := base.Add(-10 * time.Minute)
	cloudReadTS := base.Add(-2 * time.Minute)
	localReadTS := base.Add(-30 * time.Minute)
	fresherLocalTS := base.Add(-1 * time.Minute)

	var historyOffsets []string
	var historyFirstLoads []string
	var historyFullFields []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[`+
				`{"book_id":"7100000001","book_type":0,"add_shelf_time":1796600000},`+
				`{"book_id":"7100000002","book_type":0,"add_shelf_time":1796600001},`+
				`{"book_id":"7100000003","book_type":0,"add_shelf_time":1796600002}`+
				`]}}`)
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[`+
				`{"book_id":"7100000001","book_name":"未读新书","serial_count":"200"},`+
				`{"book_id":"7100000002","book_name":"在读老书","serial_count":"300"},`+
				`{"book_id":"7100000003","book_name":"本地较新书","serial_count":"400"}`+
				`]}}`)
		case "/api/book/simple/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			q := r.URL.Query()
			if q.Get("book_type") != "0" {
				t.Errorf("book_type = %q, want 0", q.Get("book_type"))
			}
			historyOffsets = append(historyOffsets, q.Get("offset"))
			historyFirstLoads = append(historyFirstLoads, q.Get("is_first_load"))
			historyFullFields = append(historyFullFields, q.Get("full_field"))
			switch q.Get("offset") {
			case "0":
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{`+
					`"has_more":true,"next_offset":50,"total":300,`+
					`"data_list":[`+
					`{"book_id_str":"7100000001","book_type":0,"item_id_str":"item-12","real_chapter_order":12,"chapter_name":"第十二章 迷雾","progress_rate":"0.45","para_index":8,"read_timestamp_ms":`+strconv.FormatInt(cloudUnreadTS.UnixMilli(), 10)+`},`+
					`{"book_id":"7100000099","book_type":2,"vid":"999","vid_index":5,"read_timestamp_ms":`+strconv.FormatInt(cloudUnreadTS.UnixMilli(), 10)+`}`+
					`]}}`)
			case "50":
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{`+
					`"has_more":true,"next_offset":100,"total":300,`+
					`"data_list":[`+
					`{"book_id":7100000002,"book_type":0,"last_chapter_item_id":"item-55","chapter_index":55,"item_title":"第五十五章 决战","read_progress":72.5,"read_timestamp_ms":`+strconv.FormatInt(cloudReadTS.UnixMilli(), 10)+`}`+
					`]}}`)
			case "100":
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{`+
					`"has_more":true,"next_offset":150,"total":300,`+
					`"data_list":[`+
					`{"book_id_str":"7100000003","book_type":0,"group_id_str":"item-30","serial_index":30,"read_chapter_title":"第三十章 旧云端","read_timestamp_ms":`+strconv.FormatInt(cloudUnreadTS.UnixMilli(), 10)+`}`+
					`]}}`)
			default:
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{`+
					`"has_more":true,"next_offset":200,"total":300,`+
					`"data_list":[{"book_id_str":"7100000088","book_type":0,"item_id_str":"item-1","real_chapter_order":1,"read_timestamp_ms":`+strconv.FormatInt(cloudUnreadTS.UnixMilli(), 10)+`}]}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, func() time.Time { return base })
	if _, err := svc.SetAuthCookieString("sessionid=sess-ok"); err != nil {
		t.Fatal(err)
	}
	// Pre-populate book 2 with older local progress, book 3 with fresher local progress,
	// and a third-party book with the same numeric ID.
	if _, err := svc.AddToShelf(ShelfItem{BookID: "7100000002", SourceID: BuiltinSourceID, Title: "在读老书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProgress(ShelfItem{
		BookID:         "7100000002",
		SourceID:       BuiltinSourceID,
		LastItemID:     "item-10",
		LastTitle:      "第十章 起程",
		LastOrder:      10,
		ParagraphIndex: 4,
		ScrollOffset:   0.2,
		LastReadAt:     localReadTS,
		LocalReadAt:    localReadTS,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddToShelf(ShelfItem{BookID: "7100000003", SourceID: BuiltinSourceID, Title: "本地较新书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProgress(ShelfItem{
		BookID:         "7100000003",
		SourceID:       BuiltinSourceID,
		LastItemID:     "item-80",
		LastTitle:      "第八十章 本地最新",
		LastOrder:      80,
		ParagraphIndex: 9,
		ScrollOffset:   0.6,
		LastReadAt:     fresherLocalTS,
		LocalReadAt:    fresherLocalTS,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddToShelf(ShelfItem{
		BookID:   "7100000001",
		SourceID: "custom-src",
		Title:    "第三方同ID书",
	}); err != nil {
		t.Fatal(err)
	}

	res, err := svc.SyncCloudShelf(context.Background())
	if err != nil {
		t.Fatalf("SyncCloudShelf: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
	// Must fetch at most cloudProgressMaxPages (4) pages with full_field=true even when server advertises has_more=true.
	if len(historyOffsets) != 4 || historyOffsets[0] != "0" || historyOffsets[1] != "50" || historyOffsets[2] != "100" || historyOffsets[3] != "150" {
		t.Fatalf("history offsets = %v, want [0 50 100 150]", historyOffsets)
	}
	if historyFirstLoads[0] != "true" || historyFirstLoads[1] != "false" || historyFirstLoads[2] != "false" || historyFirstLoads[3] != "false" {
		t.Fatalf("is_first_load = %v, want [true false false false]", historyFirstLoads)
	}
	for i, ff := range historyFullFields {
		if ff != "true" {
			t.Fatalf("page %d full_field = %q, want true", i, ff)
		}
	}

	// Book 1 was unread locally -> cloud progress lands directly as initial progress.
	b1, ok := svc.GetShelfItem(BuiltinSourceID, "7100000001")
	if !ok {
		t.Fatal("book 1 missing")
	}
	if b1.LastItemID != "item-12" || b1.LastOrder != 12 || b1.LastTitle != "第十二章 迷雾" || b1.ParagraphIndex != 8 || b1.ScrollOffset != 0.45 {
		t.Fatalf("unread book 1 did not adopt cloud progress: %+v", b1)
	}
	if b1.CloudProgress == nil || b1.CloudProgress.ItemID != "item-12" || !b1.CloudProgress.UpdatedAt.Equal(cloudUnreadTS) {
		t.Fatalf("book 1 CloudProgress = %+v", b1.CloudProgress)
	}

	// Book 2 had older local progress -> under default AutoSyncCloudProgress=true,
	// newer cloud progress advances the active reading position and shelf display.
	b2, ok := svc.GetShelfItem(BuiltinSourceID, "7100000002")
	if !ok {
		t.Fatal("book 2 missing")
	}
	if b2.LastItemID != "item-55" || b2.LastOrder != 55 || b2.LastTitle != "第五十五章 决战" || b2.ScrollOffset != 0.725 || !b2.LocalReadAt.Equal(cloudReadTS) {
		t.Fatalf("book 2 did not advance to newer cloud progress: %+v", b2)
	}
	if b2.CloudProgress == nil || b2.CloudProgress.ItemID != "item-55" || b2.CloudProgress.ChapterOrder != 55 || b2.CloudProgress.ProgressRate != 0.725 {
		t.Fatalf("book 2 CloudProgress = %+v", b2.CloudProgress)
	}

	// Book 3 had fresher local progress -> local progress stays intact, CloudProgress records snapshot.
	b3, ok := svc.GetShelfItem(BuiltinSourceID, "7100000003")
	if !ok {
		t.Fatal("book 3 missing")
	}
	if b3.LastItemID != "item-80" || b3.LastOrder != 80 || b3.ParagraphIndex != 9 || !b3.LocalReadAt.Equal(fresherLocalTS) {
		t.Fatalf("book 3 fresher local progress was overwritten: %+v", b3)
	}
	if b3.CloudProgress == nil || b3.CloudProgress.ItemID != "item-30" || b3.CloudProgress.ChapterOrder != 30 {
		t.Fatalf("book 3 CloudProgress = %+v", b3.CloudProgress)
	}

	// When AutoSyncCloudProgress is explicitly disabled, older local progress is preserved
	// and only CloudProgress is updated for reader-side prompting.
	if err := svc.SetAutoSyncCloudProgress(false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProgress(ShelfItem{
		BookID:      "7100000002",
		SourceID:    BuiltinSourceID,
		LastItemID:  "item-10",
		LastTitle:   "第十章 起程",
		LastOrder:   10,
		LastReadAt:  localReadTS,
		LocalReadAt: localReadTS,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncCloudProgress(context.Background()); err != nil {
		t.Fatalf("SyncCloudProgress opt-out: %v", err)
	}
	b2OptOut, ok := svc.GetShelfItem(BuiltinSourceID, "7100000002")
	if !ok || b2OptOut.LastItemID != "item-10" || b2OptOut.LastOrder != 10 {
		t.Fatalf("opt-out book 2 local progress should stay untouched: %+v", b2OptOut)
	}
	if b2OptOut.CloudProgress == nil || b2OptOut.CloudProgress.ItemID != "item-55" || b2OptOut.CloudProgress.ChapterOrder != 55 {
		t.Fatalf("opt-out book 2 CloudProgress = %+v", b2OptOut.CloudProgress)
	}

	// Custom source book with identical BookID must remain completely untouched.
	custom, ok := svc.GetShelfItem("custom-src", "7100000001")
	if !ok || custom.LastItemID != "" || custom.LastOrder != 0 || custom.CloudProgress != nil {
		t.Fatalf("custom source book was polluted: %+v", custom)
	}
}

func TestSyncCloudShelfExtractsShelfAndMultiDetailProgressAndHydratesTOC(t *testing.T) {
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	localTS := base.Add(-2 * time.Hour)
	mobileTS := base.Add(-5 * time.Minute)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[`+
				`{"book_id":"7100000011","book_type":0,"add_shelf_time":1796600000,"read_chapter_id":"ch-405","serial_index":405,"read_timestamp_ms":`+strconv.FormatInt(mobileTS.UnixMilli(), 10)+`},`+
				`{"book_id":"7100000012","book_type":0,"add_shelf_time":1796600001},`+
				`{"book_id":"7100000013","book_type":0,"add_shelf_time":1796600002}`+
				`]}}`)
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[`+
				`{"book_id":"7100000011","book_name":"书架自带进度书","serial_count":"500","item_id":"ch-1","order":"1","title":"第一章 预览不覆盖"},`+
				`{"book_id":"7100000012","book_name":"详情带进度书","serial_count":"600","item_id":"ch-1","order":"1","title":"第一章 预览不覆盖","last_read_item_id":"ch-412","read_chapter_order":412,"read_chapter_title":"第412章 突破","read_timestamp_ms":`+strconv.FormatInt(mobileTS.UnixMilli(), 10)+`},`+
				`{"book_id":"7100000013","book_name":"仅ItemID需目录回填","serial_count":"500"}`+
				`]}}`)
		case "/api/book/simple/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			// Only book 13 appears here and only with item_id (no chapter_order/title).
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[`+
				`{"book_id_str":"7100000013","book_type":0,"item_id_str":"ch-420","read_timestamp_ms":`+strconv.FormatInt(mobileTS.UnixMilli(), 10)+`}`+
				`]}}`)
		case "/api/reader/directory/detail":
			var chRows []string
			for i := 1; i <= 420; i++ {
				id := "ch-" + strconv.Itoa(i)
				title := "第" + strconv.Itoa(i) + "章"
				if i == 420 {
					title = "第420章 破局"
				}
				chRows = append(chRows, `{"itemId":"`+id+`","title":"`+title+`","needPay":0,"realChapterOrder":`+strconv.Itoa(i)+`}`)
			}
			_, _ = io.WriteString(w, `{"code":0,"data":{"chapterListWithVolume":[[`+strings.Join(chRows, ",")+`]]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, func() time.Time { return base })
	if _, err := svc.SetAuthCookieString("sessionid=sess-ok"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"7100000011", "7100000012", "7100000013"} {
		if _, err := svc.AddToShelf(ShelfItem{BookID: id, SourceID: BuiltinSourceID}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SetProgress(ShelfItem{
			BookID:      id,
			SourceID:    BuiltinSourceID,
			LastItemID:  "ch-298",
			LastTitle:   "第298章 旧章",
			LastOrder:   298,
			LastReadAt:  localTS,
			LocalReadAt: localTS,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := svc.SyncCloudShelf(context.Background()); err != nil {
		t.Fatalf("SyncCloudShelf: %v", err)
	}

	b11, _ := svc.GetShelfItem(BuiltinSourceID, "7100000011")
	if b11.LastItemID != "ch-405" || b11.LastOrder != 405 {
		t.Fatalf("book_shelf_info progress did not advance book 11: %+v", b11)
	}
	b12, _ := svc.GetShelfItem(BuiltinSourceID, "7100000012")
	if b12.LastItemID != "ch-412" || b12.LastOrder != 412 || b12.LastTitle != "第412章 突破" {
		t.Fatalf("multidetail explicit read progress did not advance book 12: %+v", b12)
	}
	b13, _ := svc.GetShelfItem(BuiltinSourceID, "7100000013")
	if b13.LastItemID != "ch-420" || b13.LastOrder != 0 {
		t.Fatalf("book 13 should adopt ch-420 and clear stale 298 order before TOC hydration: %+v", b13)
	}

	// Loading the book directory hydrates the missing ChapterOrder and ChapterTitle
	// without overwriting LocalReadAt.
	if _, err := svc.Directory(context.Background(), BuiltinSourceID, "7100000013", true); err != nil {
		t.Fatalf("Directory: %v", err)
	}
	b13Hydrated, _ := svc.GetShelfItem(BuiltinSourceID, "7100000013")
	if b13Hydrated.LastItemID != "ch-420" || b13Hydrated.LastOrder != 420 || b13Hydrated.LastTitle != "第420章 破局" {
		t.Fatalf("book 13 did not hydrate from Directory: %+v", b13Hydrated)
	}
	if !b13Hydrated.LocalReadAt.Equal(mobileTS) {
		t.Fatalf("Directory hydration altered LocalReadAt: got %v, want %v", b13Hydrated.LocalReadAt, mobileTS)
	}
}

func TestSyncCloudShelfProgressFailureBecomesWarningOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[{"book_id":"7100000001","book_type":0}]}}`)
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[{"book_id":"7100000001","book_name":"十日终焉"}]}}`)
		case "/api/book/simple/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, nil)
	if _, err := svc.SetAuthCookieString("sessionid=sess-ok"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.SyncCloudShelf(context.Background())
	if err != nil {
		t.Fatalf("shelf sync should not fail when read_history fails: %v", err)
	}
	if res.Added != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "read_history") {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestFetchCloudProgressUnauthMarksExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":101108,"message":"USER_NOT_LOGIN","data":null}`)
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, nil)
	if _, err := svc.SetAuthCookieString("sessionid=sess-stale"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchCloudProgress(context.Background()); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("err = %v, want ErrSessionExpired", err)
	}
	if !svc.AuthStatus().Expired {
		t.Fatal("expected AuthStatus().Expired = true after code 101108")
	}
}

func TestUploadCloudProgressPayloadCooldownAndCustomIsolation(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var historyBodies []map[string]any
	var progressBodies []map[string]any
	var mode atomic.Int32 // 0=ok, 1=code 100 ban

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/reading/bookapi/read_history/update/v:version/":
			mu.Lock()
			historyBodies = append(historyBodies, body)
			mu.Unlock()
			if mode.Load() == 1 {
				_, _ = io.WriteString(w, `{"code":100,"message":"rate limited","data":{"min_ban_time":45}}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"update_fail_datas":[]}}`)
		case "/reading/bookapi/read_progress/upload/v1/":
			mu.Lock()
			progressBodies = append(progressBodies, body)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, func() time.Time { return now })
	if _, err := svc.SetAuthCookieString("sessionid=sess-ok"); err != nil {
		t.Fatal(err)
	}

	// Custom source must make zero HTTP requests.
	if err := svc.UploadCloudProgress(context.Background(), CloudProgressUpload{
		SourceID:     "custom-src",
		BookID:       "7100000001",
		ItemID:       "item-1",
		ChapterOrder: 1,
	}); err != nil {
		t.Fatalf("custom source upload err = %v, want nil", err)
	}
	if len(historyBodies) != 0 || len(progressBodies) != 0 {
		t.Fatalf("custom source fired cloud requests: history=%d progress=%d", len(historyBodies), len(progressBodies))
	}

	// Built-in upload writes both read_history/update and read_progress/upload.
	err := svc.UploadCloudProgress(context.Background(), CloudProgressUpload{
		SourceID:       BuiltinSourceID,
		BookID:         "7100000001",
		BookTitle:      "十日终焉",
		ItemID:         "item-18",
		ChapterTitle:   "第十八章",
		ChapterOrder:   18,
		ProgressRate:   0.375,
		ParagraphIndex: 6,
		ReadAt:         now,
	})
	if err != nil {
		t.Fatalf("UploadCloudProgress: %v", err)
	}
	if len(historyBodies) != 1 || len(progressBodies) != 1 {
		t.Fatalf("got history=%d progress=%d, want 1 and 1", len(historyBodies), len(progressBodies))
	}
	ud := historyBodies[0]["update_datas"].([]any)[0].(map[string]any)
	if ud["book_id_str"] != "7100000001" || ud["item_id"] != "item-18" || ud["progress_rate"] != "0.3750" {
		t.Fatalf("unexpected history payload: %+v", ud)
	}
	pb := progressBodies[0]["books"].([]any)[0].(map[string]any)
	if pb["book_id"] != "7100000001" || pb["item_id"] != "item-18" || progressBodies[0]["write_mode"].(float64) != 1 {
		t.Fatalf("unexpected progress payload: %+v", progressBodies[0])
	}

	// Code 100 activates cooldown for 45s: subsequent upload inside cooldown returns ErrReportCooling with no HTTP call.
	mode.Store(1)
	if err := svc.UploadCloudProgress(context.Background(), CloudProgressUpload{
		SourceID:     BuiltinSourceID,
		BookID:       "7100000001",
		ItemID:       "item-19",
		ChapterOrder: 19,
	}); !errors.Is(err, ErrReportCooling) {
		t.Fatalf("expected ErrReportCooling on code 100, got %v", err)
	}
	callsAtBan := len(historyBodies)
	now = now.Add(20 * time.Second)
	if err := svc.UploadCloudProgress(context.Background(), CloudProgressUpload{
		SourceID:     BuiltinSourceID,
		BookID:       "7100000001",
		ItemID:       "item-19",
		ChapterOrder: 19,
	}); !errors.Is(err, ErrReportCooling) {
		t.Fatalf("expected ErrReportCooling during cooldown, got %v", err)
	}
	if len(historyBodies) != callsAtBan {
		t.Fatalf("cooldown leaked HTTP request: %d -> %d", callsAtBan, len(historyBodies))
	}

	// After 45s cooldown expires, upload resumes normally.
	mode.Store(0)
	now = now.Add(30 * time.Second)
	if err := svc.UploadCloudProgress(context.Background(), CloudProgressUpload{
		SourceID:     BuiltinSourceID,
		BookID:       "7100000001",
		ItemID:       "item-20",
		ChapterOrder: 20,
	}); err != nil {
		t.Fatalf("upload after cooldown failed: %v", err)
	}
	if len(historyBodies) != callsAtBan+1 {
		t.Fatalf("expected resumed upload, historyCalls=%d", len(historyBodies))
	}
}

func TestCompareCloudProgressRulesAndStorePersistence(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(15 * time.Minute)

	// 1. Cloud timestamp newer, different chapter -> prompts.
	cmp1 := CompareCloudProgress(
		LocalProgressSnapshot{ItemID: "c3", ChapterOrder: 3, ReadAt: t0},
		CloudProgress{ItemID: "c8", ChapterOrder: 8, UpdatedAt: t1},
		nil,
	)
	if !cmp1.ShouldPrompt || !cmp1.CloudNewer || !cmp1.Differs {
		t.Fatalf("case 1 = %+v, want ShouldPrompt=true", cmp1)
	}

	// 2. Local timestamp newer even if cloud order is higher -> does not prompt.
	cmp2 := CompareCloudProgress(
		LocalProgressSnapshot{ItemID: "c3", ChapterOrder: 3, ReadAt: t1},
		CloudProgress{ItemID: "c8", ChapterOrder: 8, UpdatedAt: t0},
		nil,
	)
	if cmp2.ShouldPrompt || cmp2.CloudNewer {
		t.Fatalf("case 2 = %+v, want ShouldPrompt=false", cmp2)
	}

	// 3. Equal timestamp -> breaks tie using TOC-calibrated chapter order.
	tocOrder := func(itemID string) int {
		switch itemID {
		case "c-a":
			return 4
		case "c-b":
			return 9
		default:
			return 0
		}
	}
	cmp3 := CompareCloudProgress(
		LocalProgressSnapshot{ItemID: "c-a", ChapterOrder: 0, ReadAt: t1},
		CloudProgress{ItemID: "c-b", ChapterOrder: 0, UpdatedAt: t1},
		tocOrder,
	)
	if !cmp3.ShouldPrompt || cmp3.ResolvedLocalOrder != 4 || cmp3.ResolvedCloudOrder != 9 {
		t.Fatalf("case 3 = %+v, want ShouldPrompt=true with orders 4->9", cmp3)
	}

	// 4. Same chapter with small drift (<8%) -> no prompt; large drift (>=8%) -> prompt.
	cmpSmall := CompareCloudProgress(
		LocalProgressSnapshot{ItemID: "c5", ChapterOrder: 5, ScrollRatio: 0.40, ReadAt: t0},
		CloudProgress{ItemID: "c5", ChapterOrder: 5, ProgressRate: 0.44, UpdatedAt: t1},
		nil,
	)
	if cmpSmall.ShouldPrompt {
		t.Fatalf("small in-chapter drift should not prompt: %+v", cmpSmall)
	}
	cmpLarge := CompareCloudProgress(
		LocalProgressSnapshot{ItemID: "c5", ChapterOrder: 5, ScrollRatio: 0.40, ReadAt: t0},
		CloudProgress{ItemID: "c5", ChapterOrder: 5, ProgressRate: 0.65, UpdatedAt: t1},
		nil,
	)
	if !cmpLarge.ShouldPrompt || !cmpLarge.SameChapter {
		t.Fatalf("large in-chapter drift should prompt: %+v", cmpLarge)
	}

	// 5. AutoSyncCloudProgress defaults to true and opt-out/opt-in & CloudProgress persist across Store reload.
	dir := t.TempDir()
	st, err := NewStore(dir, func() time.Time { return t1 })
	if err != nil {
		t.Fatal(err)
	}
	if !st.AutoSyncCloudProgress() {
		t.Fatal("AutoSyncCloudProgress should default to true")
	}
	if err := st.SetAutoSyncCloudProgress(false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddToShelf(ShelfItem{BookID: "7100000005", SourceID: BuiltinSourceID, Title: "持久化测试"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyCloudProgress("7100000005", CloudProgress{
		ItemID:         "c9",
		ChapterTitle:   "第九章",
		ChapterOrder:   9,
		ProgressRate:   0.52,
		ParagraphIndex: 7,
		UpdatedAt:      t1,
	}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir, func() time.Time { return t1 })
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AutoSyncCloudProgress() {
		t.Fatal("AutoSyncCloudProgress=false did not persist")
	}
	if err := reloaded.SetAutoSyncCloudProgress(true); err != nil {
		t.Fatal(err)
	}
	reloaded2, err := NewStore(dir, func() time.Time { return t1 })
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded2.AutoSyncCloudProgress() {
		t.Fatal("AutoSyncCloudProgress=true did not persist")
	}
	got, ok := reloaded2.GetShelfItem(BuiltinSourceID, "7100000005")
	if !ok || got.LastItemID != "c9" || got.LastOrder != 9 || got.ScrollOffset != 0.52 || got.CloudProgress == nil || got.CloudProgress.ItemID != "c9" {
		t.Fatalf("reloaded shelf item mismatch: ok=%v %+v", ok, got)
	}
}

func TestCloudShelfProgressIgnoresLatestChapterPreviewAndNonReadBookType(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[`+
				`{"book_id":"7100000021","book_type":0,"item_id":"preview-1","last_chapter_item_id":"latest-999","group_id":"grp-1","add_shelf_time":1796600000},`+
				`{"book_id":"7100000022","book_type":0,"read_chapter_id":"read-42","serial_index":42,"read_timestamp_ms":`+strconv.FormatInt(base.UnixMilli(), 10)+`}`+
				`]}}`)
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[`+
				`{"book_id":"7100000021","book_name":"书一","book_type":1,"read_chapter_id":"audio-10","read_chapter_order":10},`+
				`{"book_id":"7100000022","book_name":"书二","book_type":0}`+
				`]}}`)
		case "/api/book/simple/info":
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"bookList":[]}}`)
		case "/reading/bookapi/read_history/list/v:version/":
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"has_more":false,"data_list":[`+
				`{"book_id_str":"7100000021","book_type":0,"last_chapter_item_id":"latest-999","read_chapter_id":"hist-read-15","chapter_index":15,"read_timestamp_ms":`+strconv.FormatInt(base.UnixMilli(), 10)+`}`+
				`]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, func() time.Time { return base })
	if _, err := svc.SetAuthCookieString("sessionid=sess-ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncCloudShelf(context.Background()); err != nil {
		t.Fatalf("SyncCloudShelf: %v", err)
	}

	b21, ok := svc.GetShelfItem(BuiltinSourceID, "7100000021")
	if !ok {
		t.Fatal("book 21 missing")
	}
	if b21.LastItemID != "hist-read-15" || b21.LastOrder != 15 {
		t.Fatalf("book 21 should prefer read_chapter_id over last_chapter_item_id and ignore book_type=1 audio item: %+v", b21)
	}
	b22, ok := svc.GetShelfItem(BuiltinSourceID, "7100000022")
	if !ok || b22.LastItemID != "read-42" || b22.LastOrder != 42 {
		t.Fatalf("book 22 should adopt explicit book_shelf_info read_chapter_id: %+v", b22)
	}
}
