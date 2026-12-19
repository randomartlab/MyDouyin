// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MoeForge/moejs"
)

// compileWeRead compiles the embedded mywxread bundle against mux.
func compileWeRead(t *testing.T, mux http.Handler) *scriptInstance {
	t.Helper()
	sub, err := fs.Sub(builtinFS, "builtin/weread")
	if err != nil {
		t.Fatalf("fs.Sub builtin/weread: %v", err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if !m.HasCapability(CapReader) {
		t.Fatalf("reader capability missing: %v", m.Capabilities)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: srv.URL}, nil, cp)
	if err != nil {
		t.Fatalf("newScriptInstance: %v", err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

func TestWeReadCompilesAndReadsChapter(t *testing.T) {
	// 端到端 mock：正链路加密由插件内 encryptDT 测试镜像覆盖，这里验证
	// 编译、hook 解析、空书架与未登录通路不 panic。
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/web/user":
			json.NewEncoder(w).Encode(map[string]any{"errCode": -2012, "errMsg": "登录超时"})
		case strings.HasPrefix(r.URL.Path, "/web/book/chapter/"):
			w.Write([]byte("{}"))
		case r.URL.Path == "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{
				"errCode": 0, "bookId": "b1", "title": "书", "format": "epub", "cover": "",
			})
		case r.URL.Path == "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{
				"errCode": 0,
				"data": []map[string]any{{
					"bookId": "b1",
					"updated": []map[string]any{
						{"chapterUid": 1, "title": "第一章"},
						{"chapterUid": 2, "title": "第二章"},
					},
				}},
			})
		default:
			json.NewEncoder(w).Encode(map[string]any{"errCode": 0})
		}
	})
	inst := compileWeRead(t, mux)

	// detail：目录映射
	d, err := inst.Detail(context.Background(), "b1")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.Card.Title != "书" || d.TotalEpisodeCount != 2 {
		t.Fatalf("detail = %+v", d.Card)
	}

	// episodes
	eps, err := inst.Episodes(context.Background(), "b1", 0, 10)
	if err != nil {
		t.Fatalf("episodes: %v", err)
	}
	if len(eps.Episodes) != 2 || eps.Episodes[0].ID != "1" {
		t.Fatalf("episodes = %+v", eps)
	}

	// readChapter：空 {} 碎片 → locked（scriptInstance 直接实现 ChapterReader）
	ch, err := inst.ReadChapter(context.Background(), "b1", "1")
	if err != nil {
		t.Fatalf("readChapter: %v", err)
	}
	if !ch.Locked || ch.ItemID != "1" || ch.NextID != "2" {
		t.Fatalf("chapter = %+v", ch)
	}
}

// --- wire-level encrypted fixture ---

// wxrEncryptDT is the inverse permutation of the reader's dT scramble, used
// to build server-side fixtures.
func wxrEncryptDT(plain string) string {
	b64 := wxrB64Encode([]byte(plain))
	s := []byte(b64)
	pos := wxrDTPositions(string(s))
	for i := 1; i < len(pos); i += 2 {
		for j := 1; j >= 0; j-- {
			a, b := pos[i]+j, pos[i-1]+j
			if a < len(s) && b < len(s) {
				s[a], s[b] = s[b], s[a]
			}
		}
	}
	return "P" + string(s)
}

func wxrB64Encode(b []byte) string {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	out := make([]byte, 0, (len(b)+2)/3*4)
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		n = uint32(b[i]) << 16
		if rem > 1 {
			n |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(b[i+2])
		}
		out = append(out, alpha[(n>>18)&63], alpha[(n>>12)&63])
		if rem > 1 {
			out = append(out, alpha[(n>>6)&63])
		} else {
			out = append(out, '=')
		}
		if rem > 2 {
			out = append(out, alpha[n&63])
		} else {
			out = append(out, '=')
		}
	}
	return string(out)
}

// wxrDTPositions mirrors webcrypto.go dtPositions exactly.
func wxrDTPositions(s string) []int {
	n := len(s)
	if n < 4 {
		return nil
	}
	if n < 11 {
		return []int{0, 2}
	}
	cnt := (n + 9) / 10
	if cnt > 4 {
		cnt = 4
	}
	var digits strings.Builder
	for i := n - 1; i > n-1-cnt; i-- {
		bin := strconv.FormatInt(int64(s[i]), 2)
		v, err := strconv.ParseInt(bin, 4, 32)
		if err != nil {
			v = 0
		}
		digits.WriteString(strconv.FormatInt(v, 10))
	}
	limit := n - cnt - 2
	if limit <= 0 {
		return nil
	}
	w := len(strconv.Itoa(limit))
	ds := digits.String()
	out := make([]int, 0, 10)
	for off := 0; len(out) < 10 && off+w < len(ds); off += w {
		v, err := strconv.Atoi(ds[off : off+w])
		if err != nil {
			v = 0
		}
		out = append(out, v%limit)
		end := off + 1 + w
		if end > len(ds) {
			end = len(ds)
		}
		if off+1 < len(ds) {
			v2, err := strconv.Atoi(ds[off+1 : end])
			if err != nil {
				v2 = 0
			}
			out = append(out, v2%limit)
		}
	}
	return out
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	d := ""
	for v > 0 {
		d = string(rune('0'+v%10)) + d
		v /= 10
	}
	return d
}

func atoiSafe(s string) int {
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		v = v*10 + int(c-'0')
	}
	return v
}

func wxrMakeFrag(ciphertext string) string {
	sum := md5hexUpper(ciphertext)
	return sum + ciphertext
}

func md5hexUpper(s string) string {
	h := md5SumHex(s)
	out := make([]byte, len(h))
	for i, c := range []byte(h) {
		if c >= 'a' && c <= 'f' {
			out[i] = c - 32
		} else {
			out[i] = c
		}
	}
	return string(out)
}

func md5SumHex(s string) string {
	sum := md5sum([]byte(s))
	const hexd = "0123456789abcdef"
	out := make([]byte, 32)
	for i, b := range sum {
		out[i*2] = hexd[b>>4]
		out[i*2+1] = hexd[b&15]
	}
	return string(out)
}

func md5sum(b []byte) [16]byte {
	return md5.Sum(b)
}

// TestWeReadWireDecryptsEncryptedFragments serves real-shaped encrypted
// fragments and requires the sandboxed plugin to decrypt them into text.
func TestWeReadWireDecryptsEncryptedFragments(t *testing.T) {
	// The chapter-head page is drawn on a basemap: its white-on-clear texture is
	// decoration, its titles are text. Inline footnote marks are not pictures.
	inst := weReadChapterServer(t, `<html><body class="copyright-basemap"><p class="bleed-pic">`+
		`<img src="https://res.weread.qq.com/wrepub/icon1.png" data-w="720px" data-ratio="0.606"/></p>`+
		`<h1 class="thirdTitle">标题一</h1></body></html>`+
		`<html><body><p>第一段正文内容。<img class="qqreader-footnote" alt="注" src="../Images/note.png"/></p>`+
		`<div class="bodyPic"><img src="https://res.weread.qq.com/wrepub/p1" data-w="800px" data-ratio="0.5"/></div>`+
		`<p>来自山乡圪<img alt="" class="s-pic" src="https://res.weread.qq.com/wrepub/leng.png" data-w="175px" data-ratio="1.143"/>，第二段。</p></body></html>`)
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatalf("readChapter: %v", err)
	}
	if ch.Locked {
		t.Fatalf("chapter locked unexpectedly: %+v", ch)
	}
	// A rare character the book sets as a picture stays in its sentence (U+FFFC), inline.
	if want := []string{"标题一", "第一段正文内容。", "", "来自山乡圪\uFFFC，第二段。"}; !slices.Equal(ch.Paragraphs, want) {
		t.Fatalf("paragraphs = %q, want %q", ch.Paragraphs, want)
	}
	if want := []ChapterImage{
		{Index: 2, URL: "https://res.weread.qq.com/wrepub/p1", Ratio: 0.5},
		{Index: 3, URL: "https://res.weread.qq.com/wrepub/leng.png", Ratio: 1.143, Inline: true},
	}; !slices.Equal(ch.Images, want) {
		t.Fatalf("images = %+v", ch.Images)
	}
}

// An unbought chapter of an epub book comes back as a short plain-text trial
// (no tags, ending in "..."): the trial is shown, then the buy notice.
func TestWeReadTrialChapterShowsTrialThenLocks(t *testing.T) {
	inst := weReadChapterServer(t, "你们不要论断人，免得你们被论断。\n《圣经·马太福音7:1》\n道德评判是其中的一种...")
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatalf("readChapter: %v", err)
	}
	if want := []string{"你们不要论断人，免得你们被论断。", "《圣经·马太福音7:1》", "道德评判是其中的一种..."}; !slices.Equal(ch.Paragraphs, want) {
		t.Fatalf("paragraphs = %q, want %q", ch.Paragraphs, want)
	}
	if !ch.Locked || ch.Notice == "" {
		t.Fatalf("trial chapter not locked: %+v", ch)
	}
}

// weReadOneChapter serves book "b1" in format, whose chapter 7 has wordCount
// in the table of contents; serve answers the n-th (from 1) request for a
// fragment ("e_0", "t_1", …).
func weReadOneChapter(t *testing.T, format string, wordCount int, serve func(frag string, n int) string) *scriptInstance {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	return compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/web/book/chapter/"):
			frag := strings.TrimPrefix(r.URL.Path, "/web/book/chapter/")
			mu.Lock()
			asked[frag]++
			n := asked[frag]
			mu.Unlock()
			w.Write([]byte(serve(frag, n)))
		case r.URL.Path == "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{"bookId": "b1", "format": format})
		case r.URL.Path == "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"bookId": "b1",
				"updated": []map[string]any{{"chapterUid": 7, "title": "第1章 是非对错", "wordCount": wordCount}}}}})
		default:
			w.Write([]byte("{}"))
		}
	}))
}

// About a quarter of weread.qq.com's answers for a chapter come back empty,
// free chapters too, and a moment later it is there: an answer missing any
// part of the text is asked for again rather than read as a locked chapter
// or half of one.
func TestWeReadChapterAsksAgainForEmptyAnswers(t *testing.T) {
	frags := wxrEpubFrags("<html><body><p>第一段。</p><p>第二段。</p></body></html>")
	inst := weReadOneChapter(t, "epub", 6, func(frag string, n int) string {
		if n == 1 || n == 2 && frag == "e_3" { // all empty, then the last part missing
			return "{}"
		}
		return cmp.Or(frags[frag], "{}")
	})
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Locked || !slices.Equal(ch.Paragraphs, []string{"第一段。", "第二段。"}) {
		t.Fatalf("chapter = %+v", ch)
	}
}

// An unbought chapter of a txt book is a few lines ending in "...", a small
// part of its words: the trial is shown, then the buy notice, as for epub.
func TestWeReadTxtTrialLocks(t *testing.T) {
	full := wxrEncryptDT("韩立表面上还是露出恭敬之色的称谢。\n里面肯定有一点猫腻的。...")
	inst := weReadOneChapter(t, "txt", 3059, func(frag string, _ int) string {
		return map[string]string{"t_0": wxrMakeFrag(full[:len(full)/2]), "t_1": wxrMakeFrag(full[len(full)/2:])}[frag]
	})
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Locked || ch.Notice == "" || len(ch.Paragraphs) != 2 {
		t.Fatalf("txt trial = %+v", ch)
	}
}

// A book taken off sale (蛊真人) gives a paying member only the trial of a
// chapter they never bought: the notice says so instead of asking them to
// buy a membership they have.
func TestWeReadSoldOutBookSaysMembersCannotRead(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{"bookId": "b1", "format": "epub", "soldout": 1})
		case "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"bookId": "b1",
				"updated": []map[string]any{{"chapterUid": 7, "title": "无上真传", "wordCount": 3149}}}}})
		default:
			w.Write([]byte("{}"))
		}
	}))
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Locked || !strings.Contains(ch.Notice, "下架") || strings.Contains(ch.Notice, "开通会员") {
		t.Fatalf("sold-out chapter = %+v", ch)
	}
}

// A part's title page (two words in the table of contents) has no text: it
// shows the part's title, not that the chapter has none.
func TestWeReadPartTitlePage(t *testing.T) {
	frags := wxrEpubFrags(`<html><body><div class="part"></div></body></html>`)
	inst := weReadOneChapter(t, "epub", 2, func(frag string, _ int) string { return cmp.Or(frags[frag], "{}") })
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Locked || !slices.Equal(ch.Paragraphs, []string{"第1章 是非对错"}) {
		t.Fatalf("title page = %+v", ch)
	}
}

// wxrEpubFrags encrypts an epub chapter's XHTML into the fragments that carry
// it, e_0, e_1 and e_3, as weread.qq.com splits it.
func wxrEpubFrags(plain string) map[string]string {
	full := wxrEncryptDT(plain)
	a, b := len(full)/3, 2*len(full)/3
	return map[string]string{"e_0": wxrMakeFrag(full[:a]), "e_1": wxrMakeFrag(full[a:b]), "e_3": wxrMakeFrag(full[b:])}
}

// weReadChapterServer serves one epub book "b1" whose chapter 7 decrypts to plain.
func weReadChapterServer(t *testing.T, plain string) *scriptInstance {
	t.Helper()
	frags := wxrEpubFrags(plain)
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/web/book/chapter/e_0", "/web/book/chapter/e_1", "/web/book/chapter/e_3":
			w.Write([]byte(frags[strings.TrimPrefix(r.URL.Path, "/web/book/chapter/")]))
		case "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{
				"errCode": 0, "bookId": "b1", "title": "书", "format": "epub",
			})
		case "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{
				"errCode": 0,
				"data": []map[string]any{{
					"bookId":  "b1",
					"updated": []map[string]any{{"chapterUid": 7, "title": "第七章"}},
				}},
			})
		default:
			w.Write([]byte("{}"))
		}
	})
	return compileWeRead(t, mux)
}

// weread.qq.com answers every chapter empty, free and imported ones too, when
// the signed time is even a few seconds ahead of its own (#1051). The plugin
// signs with the server's time from the Date header, so a computer whose
// clock is an hour fast still reads.
func TestWeReadChapterSignsWithServerTime(t *testing.T) {
	serverNow := time.Now().Add(-time.Hour)
	frags := wxrEpubFrags("<html><body><p>第一段。</p></body></html>")
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", serverNow.UTC().Format(http.TimeFormat))
		switch {
		case strings.HasPrefix(r.URL.Path, "/web/book/chapter/"):
			var p struct{ Ct string }
			json.NewDecoder(r.Body).Decode(&p)
			if ct, _ := strconv.ParseInt(p.Ct, 10, 64); ct > serverNow.Unix() {
				w.Write([]byte("{}"))
				return
			}
			w.Write([]byte(cmp.Or(frags[strings.TrimPrefix(r.URL.Path, "/web/book/chapter/")], "{}")))
		case r.URL.Path == "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{"bookId": "b1", "format": "epub"})
		case r.URL.Path == "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"bookId": "b1",
				"updated": []map[string]any{{"chapterUid": 7, "title": "第七章", "wordCount": 4}}}}})
		default:
			w.Write([]byte("{}"))
		}
	}))
	ch, err := inst.ReadChapter(context.Background(), "b1", "7")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Locked || !slices.Equal(ch.Paragraphs, []string{"第一段。"}) {
		t.Fatalf("chapter = %+v", ch)
	}
}

// An imported session reads as signed in: the host decodes authStatus by
// AuthInfo's JSON keys (signed_in), which the settings row, the shelf's
// sign-in prompt and TV all show.
func TestWeReadImportedCookieSignsIn(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/web/user" && r.URL.Query().Get("userVid") == "77" {
			json.NewEncoder(w).Encode(map[string]any{"userVid": 77, "name": "读者"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"errCode": -2012})
	}))
	ctx := context.Background()
	if a, err := inst.AuthStatus(ctx); err != nil || a.SignedIn {
		t.Fatalf("before import: %+v, %v", a, err)
	}
	if err := inst.ImportCookie("wr_vid=77; wr_skey=abc"); err != nil {
		t.Fatal(err)
	}
	a, err := inst.AuthStatus(ctx)
	if err != nil || !a.SignedIn || a.Nickname != "读者" || a.UserID != "77" {
		t.Fatalf("after import: %+v, %v", a, err)
	}
}

// Search works signed out and takes its words as keyword: weread answers a
// query= search 200 with no books, which showed every search as empty.
func TestWeReadSearchSendsKeyword(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/web/search/global" || r.URL.Query().Get("keyword") != "三体" {
			json.NewEncoder(w).Encode(map[string]any{"books": []any{}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"books": []any{
			map[string]any{"bookInfo": map[string]any{"bookId": "695233", "title": "三体全集（全三册）", "author": "刘慈欣",
				"cover": "https://cdn.weread.qq.com/weread/cover/80/yuewen_695233/s_yuewen_1.jpg"}},
		}})
	}))
	pg, err := inst.BrowseCatalog(context.Background(), BrowseQuery{Query: "三体", Page: 1, Limit: 20})
	if err != nil || len(pg.Cards) != 1 || pg.Cards[0].ID != "695233" {
		t.Fatalf("search = %+v, %v", pg, err)
	}
	// The API's small s_ cover, as its sharp t6_ size (once broken to httpt6://).
	if got, want := pg.Cards[0].PosterURL, "https://cdn.weread.qq.com/weread/cover/80/yuewen_695233/t6_yuewen_1.jpg"; got != want {
		t.Fatalf("cover = %q, want %q", got, want)
	}
}

// 我的书架 is its own section, the books in progress first: 继续阅读 is the
// desktop's, from the books read there.
func TestWeReadShelfSection(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/web/shelf/sync" {
			w.Write([]byte("{}"))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"books": []any{
				map[string]any{"bookId": "s2", "title": "没读的书", "author": "乙"},
				map[string]any{"bookId": "s1", "title": "在读的书", "author": "甲"},
			},
			"bookProgress": []any{map[string]any{"bookId": "s1", "progress": 30, "updateTime": 1000}},
		})
	}))
	if err := inst.ImportCookie("wr_vid=1; wr_skey=k"); err != nil {
		t.Fatal(err)
	}
	hf, err := inst.HomeFeed(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var shelf []string
	for _, s := range hf.Sections {
		if s.Title == "继续阅读" {
			t.Fatalf("the plugin sends 继续阅读: %+v", s)
		}
		if s.Title == "我的书架" && s.More == "shelf" {
			for _, c := range s.Cards {
				shelf = append(shelf, fmt.Sprintf("%s|%s|%d", c.Title, c.Remarks, c.ReadAt))
			}
		}
	}
	// The book in progress says when it was last read (any device), for the desktop's 继续阅读.
	if want := []string{"在读的书|已读 30%|1000000", "没读的书||0"}; !slices.Equal(shelf, want) {
		t.Fatalf("我的书架 = %q, want %q", shelf, want)
	}
}

// The "reading" list is the reading on any device: the shelf's books in
// progress, the book the web's 继续阅读 says was read lately (a phone's,
// off the shelf), and the books read here, each at its latest progress.
// The web's filler recommendations stay out.
func TestWeReadReadingList(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/web/shelf/sync":
			json.NewEncoder(w).Encode(map[string]any{
				"books":        []any{map[string]any{"bookId": "s1", "title": "书架上的书", "author": "甲"}},
				"bookProgress": []any{map[string]any{"bookId": "s1", "progress": 30, "updateTime": 1000}},
			})
		case "/api/storyfeed/getRecentBooks":
			json.NewEncoder(w).Encode(map[string]any{"items": []any{
				map[string]any{"reason": "最近阅读", "book": map[string]any{"bookId": "p1", "title": "手机读的", "author": "乙"}},
				map[string]any{"reason": "书架", "book": map[string]any{"bookId": "s1", "title": "书架上的书"}},
				map[string]any{"reason": "", "book": map[string]any{"bookId": "x1", "title": "推荐的书"}},
			}})
		case "/web/book/getProgress":
			id := r.URL.Query().Get("bookId")
			if id == "x1" || id == "s1" {
				t.Errorf("progress asked for %s", id)
			}
			pr := map[string]int{"p1": 12, "h1": 50}[id]
			json.NewEncoder(w).Encode(map[string]any{"book": map[string]any{"chapterUid": 3, "progress": pr, "updateTime": 2000}})
		default:
			w.Write([]byte("{}"))
		}
	}))
	if err := inst.ImportCookie("wr_vid=1; wr_skey=k"); err != nil {
		t.Fatal(err)
	}
	pg, err := inst.BrowseCatalog(context.Background(), BrowseQuery{Page: 1, Filters: map[string]string{"list": "reading", "books": "h1,s1"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range pg.Cards {
		got = append(got, fmt.Sprintf("%s|%s|%s|%d", c.ID, c.Title, c.Remarks, c.ReadAt))
	}
	want := []string{"s1|书架上的书|已读 30%|1000000", "p1|手机读的|已读 12%|2000000", "h1||已读 50%|2000000"}
	if !slices.Equal(got, want) {
		t.Fatalf("reading = %q, want %q", got, want)
	}
}

// 书评 come in pages of 20: /web/review/list answers the first maxIdx+count
// reviews, so a page is what follows the ones already shown.
func TestWeReadReviewsPage(t *testing.T) {
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/web/review/list" {
			w.Write([]byte("{}"))
			return
		}
		n := atoiSafe(r.URL.Query().Get("maxIdx")) + atoiSafe(r.URL.Query().Get("count"))
		var reviews []any
		for i := 0; i < min(n, 25); i++ {
			reviews = append(reviews, map[string]any{"reviewId": "r" + itoa(i), "likesCount": 3, "review": map[string]any{
				"content": "书评" + itoa(i), "newRatingLevel": 1, "createTime": 1796446533,
				"author": map[string]any{"name": "读者" + itoa(i), "avatar": "https://wx.qlogo.cn/a"},
			}})
		}
		json.NewEncoder(w).Encode(map[string]any{"reviews": reviews, "hasMore": 0, "totalCount": 25})
	}))
	ctx := context.Background()
	first, err := inst.Comments(ctx, "b1", "", "", "")
	if err != nil || len(first.Comments) != 20 || !first.HasMore || first.Cursor != "20" {
		t.Fatalf("first page = %d comments, more %v, cursor %q, %v", len(first.Comments), first.HasMore, first.Cursor, err)
	}
	if c := first.Comments[0]; c.Author != "读者0" || c.Text != "书评0" || c.TimeText != "推荐 · 2026-12-05" || c.LikeCount != 3 {
		t.Fatalf("review = %+v", c)
	}
	rest, err := inst.Comments(ctx, "b1", first.Cursor, "", "")
	if err != nil || len(rest.Comments) != 5 || rest.Comments[0].Text != "书评20" || rest.HasMore {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
}

// The home reads like weread.qq.com's: hot searches, then (signed in) the
// shelf, then 大家都在看 and the rankings, each from the public endpoints.
func TestWeReadHomeMirrorsWebIndex(t *testing.T) {
	book := func(id, title string, n int) map[string]any {
		return map[string]any{"bookInfo": map[string]any{"bookId": id, "title": title, "author": "作者",
			"cover": "https://cdn.weread.qq.com/weread/cover/1/x/s_" + id + ".jpg"}, "readingCount": n}
	}
	var lists []string
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/rank/indexPage":
			json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"categories": []any{
					map[string]any{"CategoryId": "rising", "title": "飙升·出版", "lectureBooks": []any{book("1", "飙升一", 23000)}},
					map[string]any{"CategoryId": "hot_search", "title": "热搜榜", "lectureBooks": []any{book("9", "热搜一", 0), book("8", "热搜二", 0)}},
				}},
				map[string]any{"categories": []any{
					map[string]any{"CategoryId": "100000", "title": "精品小说", "rank": 0, "totalCount": 43235, "covers": []any{"https://cdn.weread.qq.com/x/s_c.jpg"}},
					map[string]any{"CategoryId": "6100", "title": "签约讲书榜", "rank": 1, "totalCount": 500},
				}},
				map[string]any{"CategoryId": "1900000", "title": "男生小说", "rank": 0, "totalCount": 350295},
			}})
		case "/web/bookListInCategory/100000":
			lists = append(lists, r.URL.RawQuery)
			b := book("31", "剑来", 0)
			b["bookInfo"].(map[string]any)["newRating"] = 861
			json.NewEncoder(w).Encode(map[string]any{"books": []any{b}, "hasMore": 1})
		case "/api/promo/list":
			json.NewEncoder(w).Encode(map[string]any{"books": []any{map[string]any{"bookId": "5", "title": "在看一", "author": "甲", "lPushName": "一本书让你爱上历史。"}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"errCode": -2012})
		}
	}))
	hf, err := inst.HomeFeed(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range hf.Sections {
		got = append(got, s.ID+"/"+s.Type)
	}
	if want := "hot/chips promo/batch rank_rising/ranking categories/tiles"; strings.Join(got, " ") != want {
		t.Fatalf("sections = %q, want %q", got, want)
	}
	rising := hf.Sections[2]
	if rising.Title != "飙升榜" || rising.More != "rank:rising" || rising.Cards[0].Remarks != "2.3 万人在读" || !strings.Contains(rising.Cards[0].PosterURL, "/t6_1.jpg") {
		t.Fatalf("rising = %+v", rising)
	}
	if hf.Sections[0].Cards[1].Title != "热搜二" || hf.Sections[1].Cards[0].Remarks != "一本书让你爱上历史。" {
		t.Fatalf("hot/promo = %+v", hf.Sections[:2])
	}
	// 分类: the index's categories (not its rank-type lists), each opening its books.
	cats := hf.Sections[3].Cards
	if len(cats) != 2 || cats[0].Title != "精品小说" || cats[0].Remarks != "43235 本书籍" || cats[0].ContentKind != ContentKindList || cats[1].Title != "男生小说" {
		t.Fatalf("categories = %+v", cats)
	}
	page, err := inst.BrowseCatalog(context.Background(), BrowseQuery{Page: 2, Filters: map[string]string{"list": cats[0].ID}})
	if err != nil || len(page.Cards) != 1 || page.Cards[0].Title != "剑来" || page.Cards[0].Remarks != "推荐值 86.1%" || !page.HasMore {
		t.Fatalf("category page = %+v, %v", page, err)
	}
	if len(lists) != 1 || lists[0] != "maxIndex=20" {
		t.Fatalf("category requests = %q, want page 2 from maxIndex=20", lists)
	}
}

// 扫码登录 as the web page does it: a confirm?uid= QR, then getLoginInfo hands
// back wr_vid/wr_skey, which sign the plugin in; LOGIN_TIMEOUT expires it.
func TestWeReadQRLogin(t *testing.T) {
	var confirm bool
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/getLoginUid":
			json.NewEncoder(w).Encode(map[string]any{"uid": "u-1"})
		case "/api/auth/getLoginInfo":
			if !confirm {
				json.NewEncoder(w).Encode(map[string]any{"succeed": false, "logicCode": "LOGIN_TIMEOUT"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"succeed": true, "webLoginVid": 88, "accessToken": "sk"})
		case "/web/user":
			if r.Header.Get("Cookie") == "" || !strings.Contains(r.Header.Get("Cookie"), "wr_skey=sk") {
				json.NewEncoder(w).Encode(map[string]any{"errCode": -2012})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"userVid": 88, "name": "读者"})
		}
	}))
	ctx := context.Background()
	s, err := inst.QRSessionStart(ctx)
	if err != nil || s.SessionID != "u-1" || s.QRURL != "https://weread.qq.com/web/confirm?uid=u-1" {
		t.Fatalf("start = %+v, %v", s, err)
	}
	if p, err := inst.QRSessionPoll(ctx, s.SessionID); err != nil || p.Status != "expired" {
		t.Fatalf("unscanned poll = %+v, %v", p, err)
	}
	confirm = true
	p, err := inst.QRSessionPoll(ctx, s.SessionID)
	if err != nil || p.Status != "confirmed" || p.Account != "读者" {
		t.Fatalf("confirmed poll = %+v, %v", p, err)
	}
	if a, err := inst.AuthStatus(ctx); err != nil || !a.SignedIn || a.UserID != "88" {
		t.Fatalf("after QR: %+v, %v", a, err)
	}
}

// Opening a book with no chapter picked resumes where weread.qq.com last
// recorded (any device), and progress goes up as the web reader sends it:
// signed fields the server checks, renewing an expired wr_skey on the way.
func TestWeReadResumeAndProgressUpload(t *testing.T) {
	plain := "<html><body><p>标题一</p><p>第一段正文内容。</p><p>第二段正文内容。</p></body></html>"
	frags := wxrEpubFrags(plain)
	// Offsets count characters of the decrypted XHTML, as weread.qq.com's do.
	paraAt := utf8.RuneCountInString(plain[:strings.Index(plain, "第一段")])
	var (
		reads   []map[string]any
		renewed bool
	)
	inst := compileWeRead(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/web/book/chapter/e_0", "/web/book/chapter/e_1", "/web/book/chapter/e_3":
			w.Write([]byte(frags[strings.TrimPrefix(r.URL.Path, "/web/book/chapter/")]))
		case "/web/book/info":
			json.NewEncoder(w).Encode(map[string]any{"bookId": "b1", "format": "epub"})
		case "/web/book/chapterInfos":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"bookId": "b1",
				"updated": []map[string]any{{"chapterUid": 7, "chapterIdx": 1, "title": "第七章"}}}}})
		case "/web/book/getProgress":
			json.NewEncoder(w).Encode(map[string]any{"book": map[string]any{"chapterUid": 7, "chapterOffset": paraAt + 2, "updateTime": 1797492077}})
		case "/web/getConfig":
			json.NewEncoder(w).Encode(map[string]any{"token": "tok", "timestamp": 1})
		case "/web/login/renewal":
			// As weread.qq.com answers: ql must be wr_ql == "1", or the session is
			// cleared; renewed, it says -12013 (buying needs WeChat again) with new Cookies.
			var body struct {
				QL bool `json:"ql"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			if c, _ := r.Cookie("wr_ql"); body.QL != (c != nil && c.Value == "1") {
				for _, name := range []string{"wr_vid", "wr_skey", "wr_rt"} {
					http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1})
				}
				json.NewEncoder(w).Encode(map[string]any{"errCode": -2013, "errMsg": "鉴权失败"})
				return
			}
			renewed = true
			http.SetCookie(w, &http.Cookie{Name: "wr_skey", Value: "fresh", Path: "/"})
			json.NewEncoder(w).Encode(map[string]any{"errCode": -12013, "errMsg": "微信登录授权已过期，继续购买需跳转到微信重新登录"})
		case "/web/book/read":
			if !strings.Contains(r.Header.Get("Cookie"), "wr_skey=fresh") {
				json.NewEncoder(w).Encode(map[string]any{"errCode": -2012, "errMsg": "登录超时"})
				return
			}
			var body map[string]any
			dec := json.NewDecoder(r.Body)
			dec.UseNumber()
			dec.Decode(&body)
			reads = append(reads, body)
			json.NewEncoder(w).Encode(map[string]any{"succ": 1, "synckey": 1})
		default:
			w.Write([]byte("{}"))
		}
	}))
	if err := inst.ImportCookie("wr_vid=1; wr_skey=stale; wr_rt=rt; wr_ql=0"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ch, err := inst.ReadChapter(ctx, "b1", "")
	if err != nil || ch.ItemID != "7" || ch.Paragraph != 1 || ch.ProgressAt != 1797492077000 {
		t.Fatalf("resume = item %q paragraph %d at %d, %v; want item 7 at paragraph 1, written 1797492077000", ch.ItemID, ch.Paragraph, ch.ProgressAt, err)
	}
	if err := inst.SaveChapterProgress(ctx, ChapterProgress{BookID: "b1", ItemID: "7", Paragraph: 1}); err != nil {
		t.Fatalf("SaveChapterProgress: %v", err)
	}
	if !renewed || len(reads) != 1 {
		t.Fatalf("renewed %v, accepted reads %d", renewed, len(reads))
	}
	got := reads[0]
	var b, c string
	callWXR(t, inst, "encodeE", &b, moejs.String("b1"))
	callWXR(t, inst, "encodeE", &c, moejs.String("7"))
	sum := sha256.Sum256([]byte(fmt.Sprint(got["ts"], got["rn"], "tok")))
	want := map[string]string{"b": b, "c": c, "ci": "1", "co": strconv.Itoa(paraAt), "sm": "第一段正文内容。第二段正文内容。", "pr": "50",
		"sg": hex.EncodeToString(sum[:])}
	for k, v := range want {
		if fmt.Sprint(got[k]) != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if app, _ := got["appId"].(string); !strings.HasPrefix(app, "wb") || !strings.Contains(app, "h") {
		t.Errorf("appId = %q", got["appId"])
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		if k != "s" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + strings.ReplaceAll(url.QueryEscape(fmt.Sprint(got[k])), "+", "%20")
	}
	var sig string
	callWXR(t, inst, "chapterSign", &sig, moejs.String(strings.Join(parts, "&")))
	if got["s"] != sig {
		t.Errorf("s = %v, want chapterSign(sortedQS) = %s", got["s"], sig)
	}
}

// The web reader's appId for the UA it runs under: the digits are the first
// 12 UA words' lengths mod 10, as on a real account's recorded progress.
func TestWeReadAppIDDigits(t *testing.T) {
	inst := compileWeRead(t, http.NotFoundHandler())
	var id string
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36"
	callWXR(t, inst, "appIdFor", &id, moejs.String(ua))
	if !strings.HasPrefix(id, "wb115321887466h") {
		t.Fatalf("appIdFor = %q, want prefix wb115321887466h", id)
	}
}
