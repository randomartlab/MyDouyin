// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

func TestFQReaderCommentsDrawerBubblesRepliesLikesAndDetailReviews(t *testing.T) {
	const (
		bookID      = "7143038691944959011"
		ch1ID       = "7173216089122439711"
		paraCmID    = "7270028228298801972"
		bookRevCmID = "7336081969782539032"
	)
	paras := []string{
		"一个老旧的钨丝灯被黑色的电线悬在屋子中央，闪烁着昏暗的光芒。",
		"静谧的气氛犹如墨汁滴入清水，正在房间内晕染蔓延。",
		"房间的正中央放着一张大圆桌，此刻正滴答作响。",
	}

	var mu sync.Mutex
	var likeActions []int
	var likeCookies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reader/" + ch1ID:
			fmt.Fprint(w, fqReaderHTMLChapter(bookID, ch1ID, "十日终焉", "杀虫队队员", "第1章 空屋", "", "", paras, nil))
		case "/page/" + bookID:
			raw, _ := json.Marshal(map[string]any{
				"page": map[string]any{
					"bookId":       bookID,
					"bookName":     "十日终焉",
					"author":       "杀虫队队员",
					"abstract":     "当我以为这只是寻常的一天时，却发现自己被捉到了终焉之地。",
					"score":        "9.8",
					"chapterTotal": 1,
					"itemList": []map[string]any{
						{"itemId": ch1ID, "title": "第1章 空屋", "volumeName": "第一卷"},
					},
				},
			})
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__=%s;</script></html>`, raw)
		case "/novel/commentapi/idea/list/" + ch1ID + "/v1/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{
				"code": 0,
				"data": {
					"data": {
						"0": {"count": 128, "is_author_comment": true},
						"1": {"count": 15, "is_author_comment": false},
						"10000": {"count": 9, "is_author_comment": false}
					}
				}
			}`)
		case "/novel/commentapi/comment/list/" + ch1ID + "/v1/":
			w.Header().Set("Content-Type", "application/json")
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Sort          int    `json:"sort"`
				Cursor        string `json:"cursor"`
				BusinessParam struct {
					ParaIndex int `json:"para_index"`
				} `json:"business_param"`
			}
			_ = json.Unmarshal(body, &req)
			if req.BusinessParam.ParaIndex == fq.TitleParaIndex {
				fmt.Fprintf(w, `{
					"code": 0,
					"data": {
						"common_list_info": {"cursor": "", "has_more": false, "total": 1},
						"data_list": [{
							"comment": {
								"comment_id": "7602850760020738840",
								"common": {
									"status": 1,
									"group_id": %q,
									"create_timestamp": 1708066340,
									"content": {"text": "本章标题打卡：开始二刷！"},
									"user_info": {"base_info": {"user_name": "二刷书友"}}
								},
								"expand": {"book_id": %q},
								"stat": {"digg_count": 33, "reply_count": 0}
							}
						}]
					}
				}`, ch1ID, bookID)
				return
			}
			if req.Sort == 3 {
				fmt.Fprintf(w, `{
					"code": 0,
					"data": {
						"common_list_info": {"cursor": "", "has_more": false, "total": 1},
						"extra": {"para_content": %q},
						"data_list": [{
							"comment": {
								"comment_id": "7716401123515286296",
								"common": {
									"status": 1,
									"group_id": %q,
									"create_timestamp": 1708069000,
									"content": {"text": "最新段评：刚刚读到这里"},
									"user_info": {"base_info": {"user_name": "新晋读者"}}
								},
								"expand": {"book_id": %q},
								"stat": {"digg_count": 2, "reply_count": 0}
							}
						}]
					}
				}`, paras[req.BusinessParam.ParaIndex], ch1ID, bookID)
				return
			}
			fmt.Fprintf(w, `{
				"code": 0,
				"data": {
					"common_list_info": {"cursor": "", "has_more": false, "total": 128},
					"extra": {"para_content": %q},
					"data_list": [{
						"comment": {
							"comment_id": %q,
							"common": {
								"status": 1,
								"group_id": %q,
								"create_timestamp": 1692685435,
								"content": {"text": "梦始地，全书第一处伏笔！"},
								"user_info": {
									"base_info": {"user_name": "杀虫队队员"},
									"user_tag": {"is_author": true}
								}
							},
							"expand": {"book_id": %q},
							"stat": {"digg_count": 88, "reply_count": 2}
						}
					}]
				}
			}`, paras[req.BusinessParam.ParaIndex], paraCmID, ch1ID, bookID)
		case "/novel/commentapi/comment/list/" + bookID + "/v1/":
			w.Header().Set("Content-Type", "application/json")
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Sort   int    `json:"sort"`
				Cursor string `json:"cursor"`
			}
			_ = json.Unmarshal(body, &req)
			if req.Sort == 3 {
				fmt.Fprintf(w, `{
					"code": 0,
					"data": {
						"common_list_info": {"cursor": "", "has_more": false, "total": 2},
						"extra": {"book_info": {"score": "9.8"}},
						"data_list": [{
							"comment": {
								"comment_id": "7717227753951839038",
								"common": {
									"status": 1,
									"group_id": %q,
									"create_timestamp": 1708090000,
									"content": {"text": "最新书评：五刷依然震撼"},
									"user_info": {"base_info": {"user_name": "夜读人"}}
								},
								"expand": {"book_id": %q, "score": "10"},
								"stat": {"digg_count": 7, "reply_count": 0}
							}
						}]
					}
				}`, bookID, bookID)
				return
			}
			if req.Cursor != "" {
				fmt.Fprintf(w, `{
					"code": 0,
					"data": {
						"common_list_info": {"cursor": "", "has_more": false, "total": 2},
						"extra": {"book_info": {"score": "9.8"}},
						"data_list": [{
							"comment": {
								"comment_id": "7336081969782539099",
								"common": {
									"status": 1,
									"group_id": %q,
									"create_timestamp": 1708066400,
									"content": {"text": "加载更多的第二页书评内容"},
									"user_info": {"base_info": {"user_name": "追更人"}}
								},
								"expand": {"book_id": %q, "score": "10"},
								"stat": {"digg_count": 19, "reply_count": 0}
							}
						}]
					}
				}`, bookID, bookID)
				return
			}
			fmt.Fprintf(w, `{
				"code": 0,
				"data": {
					"common_list_info": {
						"cursor": "{\"session_id\":\"s1\",\"offset\":1}",
						"has_more": true,
						"total": 2
					},
					"extra": {"book_info": {"score": "9.8"}},
					"data_list": [{
						"comment": {
							"comment_id": %q,
							"common": {
								"status": 1,
								"group_id": %q,
								"create_timestamp": 1708066340,
								"content": {"text": "很喜欢这种一环扣一环的群像故事！"},
								"user_info": {"base_info": {"user_name": "雨中燃烧的火焰"}}
							},
							"expand": {"book_id": %q, "score": "10", "score_suffix_text": "观看56小时后点评"},
							"stat": {"digg_count": 78, "reply_count": 2}
						}
					}]
				}
			}`, bookRevCmID, bookID, bookID)
		case "/novel/commentapi/reply/list/" + paraCmID + "/v1/", "/novel/commentapi/reply/list/" + bookRevCmID + "/v1/":
			w.Header().Set("Content-Type", "application/json")
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Cursor string `json:"cursor"`
			}
			_ = json.Unmarshal(body, &req)
			if req.Cursor == "1" {
				fmt.Fprint(w, `{
					"code": 0,
					"data": {
						"comment_list_info": {"cursor": "2", "has_more": false, "total": 2},
						"reply_list": [{
							"reply_id": "8800000000000000002",
							"reply_to_reply_id": "8800000000000000001",
							"reply_to_user_info": {"base_info": {"user_name": "齐夏"}},
							"Common": {
								"status": 1,
								"create_timestamp": 1708067000,
								"content": {"text": "第二条楼中楼回复"},
								"user_info": {"base_info": {"user_name": "乔家劲"}}
							},
							"stat": {"digg_count": 4}
						}]
					}
				}`)
				return
			}
			fmt.Fprint(w, `{
				"code": 0,
				"data": {
					"comment_list_info": {"cursor": "1", "has_more": true, "total": 2},
					"reply_list": [{
						"reply_id": "8800000000000000001",
						"Common": {
							"status": 1,
							"create_timestamp": 1708066800,
							"content": {"text": "第一条楼中楼回复"},
							"user_info": {"base_info": {"user_name": "齐夏"}, "user_tag": {"is_author": false}}
						},
						"stat": {"digg_count": 9}
					}]
				}
			}`)
		case "/novel/commentapi/comment/do_action/v1/":
			w.Header().Set("Content-Type", "application/json")
			body, _ := io.ReadAll(r.Body)
			var req struct {
				ActionType int `json:"action_type"`
			}
			_ = json.Unmarshal(body, &req)
			mu.Lock()
			likeActions = append(likeActions, req.ActionType)
			likeCookies = append(likeCookies, r.Header.Get("Cookie"))
			mu.Unlock()
			fmt.Fprint(w, `{"code":0,"message":"请求成功"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)
	a.fqOpenChapter(fq.BuiltinSourceID, bookID, ch1ID, 1)
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.chapter != nil && a.fq.reader.comments.summary != nil
	}, "chapter and paragraph comment counts load")
	tt.Frame()

	// 1. Inline paragraph comment bubbles are visible by default and can be toggled off/on.
	if _, ok := tt.Find("段评 128"); !ok {
		t.Fatalf("expected inline paragraph comment bubble 0, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("段评 15"); !ok {
		t.Fatalf("expected inline paragraph comment bubble 1, texts=%q", tt.Texts())
	}
	tt.Click("段评 128")
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.comments.open && a.fq.reader.comments.paraThread.loaded
	}, "paragraph 0 comments load")
	if !tt.HasText("梦始地，全书第一处伏笔！") || !tt.HasText("作者") {
		t.Fatalf("missing paragraph comment text or author badge: %q", tt.Texts())
	}

	// Toggle inline bubbles off from drawer header -> bubble pills disappear; toggle back on -> restored.
	tt.Click("段评气泡")
	tt.Frame()
	if _, ok := tt.Find("段评 128"); ok {
		t.Fatal("expected paragraph comment bubbles hidden when toggled off")
	}
	tt.Click("段评气泡")
	tt.Frame()
	if _, ok := tt.Find("段评 128"); !ok {
		t.Fatal("expected paragraph comment bubbles restored when toggled on")
	}

	// 2. Switch paragraph comments sort from 最热 to 最新.
	tt.Click("最新")
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.comments.paraThread.loaded && !a.fq.reader.comments.paraThread.loading
	}, "paragraph latest sort load")
	if !tt.HasText("最新段评：刚刚读到这里") {
		t.Fatalf("expected latest paragraph comment, got %q", tt.Texts())
	}
	tt.Click("最热")
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.comments.paraThread.loaded && !a.fq.reader.comments.paraThread.loading
	}, "paragraph hot sort reload")

	// 3. Expand 楼中楼 replies and load more replies.
	tt.Click("展开 2 条回复")
	waitFQ(t, a, tt, func() bool {
		rt := a.fq.reader.comments.paraThread.replies[paraCmID]
		return rt != nil && rt.loaded && !rt.loading
	}, "first reply page load")
	if !tt.HasText("第一条楼中楼回复") {
		t.Fatalf("missing first reply: %q", tt.Texts())
	}
	tt.Click("加载更多回复")
	waitFQ(t, a, tt, func() bool {
		rt := a.fq.reader.comments.paraThread.replies[paraCmID]
		return rt != nil && len(rt.items) == 2
	}, "second reply page load")
	if !tt.HasText("第二条楼中楼回复") || !tt.HasText("@齐夏") {
		t.Fatalf("missing second reply or @mention: %q", tt.Texts())
	}

	// 4. Signed-out Like shows prompt without calling do_action; signed-in Like sends action_type=8.
	tt.Click("点赞")
	tt.Frame()
	if !tt.HasText("请先登录番茄账号后再点赞评论") || !tt.HasText("登录账号") {
		t.Fatalf("expected signed-out like prompt, texts=%q", tt.Texts())
	}
	mu.Lock()
	if len(likeActions) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 do_action calls while signed out, got %v", likeActions)
	}
	mu.Unlock()

	if _, err := a.fq.svc.SetAuthCookieString("sessionid=fanqie_login_ok; uid_tt=1001"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}
	a.fq.reloadLocal()
	tt.Frame()
	tt.Click("点赞")
	waitFQ(t, a, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(likeActions) == 1
	}, "signed-in like action")
	if _, ok := tt.Find("取消点赞"); !ok {
		t.Fatal("expected button state to flip to 取消点赞 after liking")
	}
	mu.Lock()
	if likeActions[0] != 8 || !strings.Contains(likeCookies[0], "sessionid=fanqie_login_ok") {
		mu.Unlock()
		t.Fatalf("unexpected like request: actions=%v cookies=%v", likeActions, likeCookies)
	}
	mu.Unlock()

	// 5. Switch to 本章 and 书评 tabs inside reader drawer + pagination.
	tt.Click("本章")
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.comments.chapThread.loaded
	}, "chapter comments load")
	if !tt.HasText("本章热评段落") || !tt.HasText("本章标题打卡：开始二刷！") {
		t.Fatalf("missing chapter scope content: %q", tt.Texts())
	}

	tt.Click("书评")
	waitFQ(t, a, tt, func() bool {
		return a.fq.reader.comments.bookThread.loaded
	}, "reader book reviews load")
	if !tt.HasText("很喜欢这种一环扣一环的群像故事！") || !tt.HasText("★ 9.8") {
		t.Fatalf("missing book review or score: %q", tt.Texts())
	}
	tt.Click("加载更多")
	waitFQ(t, a, tt, func() bool {
		return len(a.fq.reader.comments.bookThread.items) == 2
	}, "reader book reviews page 2")
	if !tt.HasText("加载更多的第二页书评内容") {
		t.Fatalf("missing page 2 book review: %q", tt.Texts())
	}

	// Keyboard shortcut C toggles comments drawer closed and open.
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if a.fq.reader.comments.open {
		t.Fatal("expected shortcut C to close comments drawer")
	}

	// 6. Narrow 500px reader top-bar non-overlap check with new 评论 button included!
	tt.SetSize(500, 620)
	tt.Frame()
	labels := []string{"返回", "目录", "查找", "书签", "评论", "排版"}
	var prevRight float32
	for i, lbl := range labels {
		r, ok := tt.Find(lbl)
		if !ok {
			t.Fatalf("narrow 500px top bar missing %q", lbl)
		}
		if r.X < 0 || r.X+r.W > 500.5 {
			t.Fatalf("narrow 500px button %q out of [0, 500]: %+v", lbl, r)
		}
		if i > 0 && r.X < prevRight-0.5 {
			t.Fatalf("narrow 500px button %q overlaps previous control (X=%.1f < prevRight=%.1f)", lbl, r.X, prevRight)
		}
		prevRight = r.X + r.W
	}

	// 7. Book detail page "书评" entry opens App reviews sheet directly.
	tt.SetSize(1024, 700)
	a.fqPop()
	tt.Frame()
	a.fqOpenBook(fq.BookSummary{SourceID: fq.BuiltinSourceID, BookID: bookID, Title: "十日终焉", Score: "9.8"})
	waitFQ(t, a, tt, func() bool {
		top := a.fq.top()
		return top != nil && top.detail != nil && !top.detail.loading
	}, "book detail load")
	tt.Click("书评")
	waitFQ(t, a, tt, func() bool {
		top := a.fq.top()
		return top != nil && top.detail != nil && top.detail.reviewsOpen && top.detail.reviews.loaded
	}, "detail reviews load")
	if !tt.HasText("很喜欢这种一环扣一环的群像故事！") {
		t.Fatalf("missing detail reviews text: %q", tt.Texts())
	}
}

func TestFQCustomBookSourceGracefullyDisablesAppComments(t *testing.T) {
	a, tt := newFQTestApp(t, nil)
	tt.SetSize(960, 640)
	a.switchMode(modeFanqie)

	// Simulate an open chapter from a custom third-party book source.
	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	f.reader.sourceID = "custom-biquge"
	f.reader.bookID = "custom-book-1"
	f.reader.itemID = "custom-ch-1"
	f.reader.chapter = &fq.ChapterContent{
		SourceID:   "custom-biquge",
		BookID:     "custom-book-1",
		ItemID:     "custom-ch-1",
		Title:      "第一章 异界",
		Paragraphs: []string{"第三方书源正文段落一。"},
	}
	tt.Frame()

	tt.Click("评论")
	tt.Frame()
	if !tt.HasText("仅内置番茄小说书源支持同步 App 评论") {
		t.Fatalf("expected custom source notice in reader comments drawer, got %q", tt.Texts())
	}
}

func TestFQReaderCommentSummaryDoesNotMutateParagraphTextOrLayout(t *testing.T) {
	a, tt := newFQTestApp(t, nil)
	tt.SetSize(1080, 640)
	a.switchMode(modeFanqie)

	const (
		bookID = "7143038691944959099"
		itemID = "7173216089122439099"
	)
	paras := make([]string, 40)
	for i := range paras {
		paras[i] = fmt.Sprintf("第%d段测试正文内容，用于验证段评汇总异步到达时不会改写段落文本或触发整章重排。", i+1)
	}

	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &f.reader
	rd.sourceID = fq.BuiltinSourceID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = 1
	rd.chapter = &fq.ChapterContent{
		SourceID:   fq.BuiltinSourceID,
		BookID:     bookID,
		ItemID:     itemID,
		Title:      "第一章 稳定排版测试",
		Paragraphs: paras,
	}
	tt.Frame()
	tt.Frame()

	p0Shown := "\u3000\u3000" + paras[0]
	p1Shown := "\u3000\u3000" + paras[1]
	p0Before, ok := tt.Find(p0Shown)
	if !ok {
		t.Fatalf("missing paragraph 0 before summary: %q", tt.Texts())
	}
	p1Before, ok := tt.Find(p1Shown)
	if !ok {
		t.Fatalf("missing paragraph 1 before summary")
	}

	// Simulate async ChapterCommentSummary arriving mid-scroll for all 40 paragraphs.
	sum := &fq.ChapterCommentSummary{
		ItemID:     itemID,
		Paragraphs: make(map[int]fq.ParagraphCommentMeta, len(paras)),
	}
	for i := range paras {
		sum.Paragraphs[i] = fq.ParagraphCommentMeta{Count: 100 + i, IsAuthorComment: i == 0}
	}
	rd.comments.summary = sum
	rd.comments.summaryItemID = itemID
	tt.Frame()

	// Paragraph text must never be mutated with trailing NBSP padding, and bounds must stay identical.
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "\u00a0") {
			t.Fatalf("rendered text unexpectedly contains NBSP trailing reserve: %q", txt)
		}
	}
	p0After, ok := tt.Find(p0Shown)
	if !ok {
		t.Fatalf("paragraph 0 text mutated after summary loaded")
	}
	p1After, ok := tt.Find(p1Shown)
	if !ok {
		t.Fatalf("paragraph 1 text mutated after summary loaded")
	}
	if p0After != p0Before || p1After != p1Before {
		t.Fatalf("paragraph bounds shifted after summary loaded: p0 %+v->%+v, p1 %+v->%+v", p0Before, p0After, p1Before, p1After)
	}

	// Visible paragraph bubble follows its last glyph without overlapping text (#1014) and is clickable.
	b0, ok := tt.Find("段评 100")
	if !ok {
		t.Fatalf("missing visible paragraph 0 comment bubble: %q", tt.Texts())
	}
	if right, _, _ := fqLastGlyph(t, a, p0Shown, p0After); b0.X < right {
		t.Fatalf("paragraph 0 bubble overlaps text: bubble=%+v last glyph ends at %.1f", b0, right)
	}
	if b0.X+b0.W > 1080.5 {
		t.Fatalf("paragraph 0 bubble overflows viewport: %+v", b0)
	}
	tt.Click("段评 100")
	tt.Frame()
	if !rd.comments.open || rd.comments.scope != fqCommentScopePara || rd.comments.paraIdx != 0 {
		t.Fatalf("clicking paragraph 0 bubble did not open para 0 comments: open=%v scope=%v paraIdx=%d",
			rd.comments.open, rd.comments.scope, rd.comments.paraIdx)
	}
	rd.comments.open = false
	tt.Frame()

	// Far off-screen paragraph bubble should stay unmounted while at top of chapter,
	// and appear once scrolled into range.
	lastIdx := len(paras) - 1
	lastBubble := fmt.Sprintf("段评 %d", 100+lastIdx)
	if rd.paraMeasured && rd.paraY[lastIdx] > rd.scroll.Y+2*rd.viewportH {
		if _, ok := tt.Find(lastBubble); ok {
			t.Fatalf("off-screen bubble %q should not be mounted while scrolled at top", lastBubble)
		}
		rd.scroll.Y = rd.scroll.MaxY
		tt.Frame()
		if _, ok := tt.Find(lastBubble); !ok {
			t.Fatalf("bubble %q did not appear after scrolling to bottom", lastBubble)
		}
	}
}

func TestFQCommentsCenteredModalBackdropCloseAndNoBodyShift(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const (
		bookID = "7143038691944959101"
		itemID = "7173216089122439101"
	)
	paras := []string{
		"第一段正文用于验证居中弹窗模式打开与关闭评论窗口时，不会挤压或重排正文排版。",
		"第二段正文继续保持居中版心宽度不变。",
	}

	a, tt := newFQTestApp(t, nil)
	a.loadSettings(filepath.Join(t.TempDir(), "settings.json"))
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)

	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &f.reader
	rd.sourceID = fq.BuiltinSourceID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = 1
	rd.chapter = &fq.ChapterContent{
		SourceID:   fq.BuiltinSourceID,
		BookID:     bookID,
		ItemID:     itemID,
		Title:      "第一章 居中弹窗测试",
		Paragraphs: paras,
	}
	rd.comments.summary = &fq.ChapterCommentSummary{
		ItemID:     itemID,
		TotalCount: 24,
		Paragraphs: map[int]fq.ParagraphCommentMeta{
			0: {Count: 24},
		},
	}
	rd.comments.summaryItemID = itemID
	tt.Frame()

	if got := a.fqCommentsLayoutValue(); got != fqCommentsLayoutModal {
		t.Fatalf("default fqCommentsLayout = %q, want %q", got, fqCommentsLayoutModal)
	}

	p0Shown := "\u3000\u3000" + paras[0]
	p1Shown := "\u3000\u3000" + paras[1]
	p0Before, ok := tt.Find(p0Shown)
	if !ok {
		t.Fatalf("missing paragraph 0 before opening modal: %q", tt.Texts())
	}
	p1Before, ok := tt.Find(p1Shown)
	if !ok {
		t.Fatalf("missing paragraph 1 before opening modal: %q", tt.Texts())
	}

	// Open comments modal on book scope first: zero pixel shift on any paragraph behind it.
	rd.comments.scope = fqCommentScopeBook
	rd.comments.scopeSet = true
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if !rd.comments.open {
		t.Fatal("expected shortcut C to open comments modal")
	}
	if p0Book, ok := tt.Find(p0Shown); !ok || p0Book != p0Before {
		t.Fatalf("opening modal shifted paragraph 0: before=%+v after=%+v", p0Before, p0Book)
	}
	if p1Book, ok := tt.Find(p1Shown); !ok || p1Book != p1Before {
		t.Fatalf("opening modal shifted paragraph 1: before=%+v after=%+v", p1Before, p1Book)
	}
	a.fqReaderCloseComments()
	tt.Frame()

	// Open paragraph comments via inline bubble -> centered modal appears without shrinking reading column.
	if err := tt.Click("段评 24"); err != nil {
		t.Fatalf("click bubble: %v", err)
	}
	tt.Frame()
	if !rd.comments.open {
		t.Fatal("expected comments modal to open")
	}

	modalRect, ok := tt.Find("评论窗口")
	if !ok {
		t.Fatalf("expected centered modal dialog '评论窗口', texts=%q", tt.Texts())
	}
	if math.Abs(float64(modalRect.W-560)) > 2 || math.Abs(float64(modalRect.H-640)) > 2 {
		t.Fatalf("modal size = %.1fx%.1f, want ~560x640", modalRect.W, modalRect.H)
	}
	centerX := modalRect.X + modalRect.W/2
	centerY := modalRect.Y + modalRect.H/2
	if math.Abs(float64(centerX-540)) > 4 || math.Abs(float64(centerY-360)) > 4 {
		t.Fatalf("modal center = (%.1f, %.1f), want ~(540, 360)", centerX, centerY)
	}

	p1After, ok := tt.Find(p1Shown)
	if !ok {
		t.Fatal("missing paragraph 1 while modal is open")
	}
	if p1After.X != p1Before.X || p1After.W != p1Before.W {
		t.Fatalf("modal changed reading column horizontal layout: before=%+v after=%+v", p1Before, p1After)
	}

	// Clicking blank area inside the modal card must NOT close it.
	tt.ClickAt(modalRect.X+modalRect.W/2, modalRect.Y+modalRect.H-20)
	tt.Frame()
	if !rd.comments.open {
		t.Fatal("clicking inside modal card unexpectedly closed comments")
	}

	// Clicking an interactive tab inside the modal keeps it open and switches scope.
	if err := tt.Click("书评"); err != nil {
		t.Fatalf("click 书评 tab inside modal: %v", err)
	}
	tt.Frame()
	if !rd.comments.open || rd.comments.scope != fqCommentScopeBook {
		t.Fatalf("expected modal open on book scope, open=%v scope=%v", rd.comments.open, rd.comments.scope)
	}

	// Clicking the blank backdrop outside the centered modal immediately closes it.
	tt.ClickAt(12, 12)
	tt.Frame()
	if rd.comments.open {
		t.Fatal("clicking backdrop scrim outside modal did not close comments")
	}

	// Re-open and verify Escape also closes the centered modal.
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if !rd.comments.open {
		t.Fatal("shortcut C did not reopen comments modal")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if rd.comments.open {
		t.Fatal("Escape did not close comments modal")
	}
}

func TestFQCommentsLayoutModeSwitchAndPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	const (
		bookID = "7143038691944959102"
		itemID = "7173216089122439102"
	)
	paras := []string{"一段足够长的小说正文内容，用于观察切换到右侧停靠栏时正文版心位置的变化。"}

	a, tt := newFQTestApp(t, nil)
	a.loadSettings(settingsPath)
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)

	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &f.reader
	rd.sourceID = fq.BuiltinSourceID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = 1
	rd.chapter = &fq.ChapterContent{
		SourceID:   fq.BuiltinSourceID,
		BookID:     bookID,
		ItemID:     itemID,
		Title:      "第二章 布局切换测试",
		Paragraphs: paras,
	}
	tt.Frame()

	p0Shown := "\u3000\u3000" + paras[0]
	p0Modal, ok := tt.Find(p0Shown)
	if !ok {
		t.Fatalf("missing paragraph 0: %q", tt.Texts())
	}

	// Open comments in default modal mode, then switch to right-docked mode via header button.
	a.fqReaderToggleComments()
	tt.Frame()
	if _, ok := tt.Find("评论窗口"); !ok {
		t.Fatal("expected centered modal before switching to docked")
	}
	if err := tt.Click("切换为右侧栏"); err != nil {
		t.Fatalf("click header switch to docked: %v", err)
	}
	tt.Frame()
	if a.fqCommentsLayoutValue() != fqCommentsLayoutDocked {
		t.Fatalf("layout = %q, want %q", a.fqCommentsLayoutValue(), fqCommentsLayoutDocked)
	}
	if _, ok := tt.Find("评论窗口"); ok {
		t.Fatal("centered modal should not be shown after switching to docked mode")
	}
	if _, ok := tt.Find("切换为居中弹窗"); !ok {
		t.Fatalf("expected docked header toggle '切换为居中弹窗', texts=%q", tt.Texts())
	}
	p0Docked, ok := tt.Find(p0Shown)
	if !ok {
		t.Fatal("missing paragraph 0 in docked mode")
	}
	if p0Docked.X >= p0Modal.X-1 {
		t.Fatalf("expected docked sidebar to shrink reading stage width: modalX=%.1f dockedX=%.1f", p0Modal.X, p0Docked.X)
	}

	// Verify persistence of docked layout across saveSettings / loadSettings.
	flushTestSettings(t, a)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fqCommentsLayout": "docked"`) {
		t.Fatalf("settings.json missing fqCommentsLayout=docked:\n%s", raw)
	}
	reloaded := &app{}
	reloaded.loadSettings(settingsPath)
	if reloaded.fqCommentsLayoutValue() != fqCommentsLayoutDocked {
		t.Fatalf("reloaded layout = %q, want %q", reloaded.fqCommentsLayoutValue(), fqCommentsLayoutDocked)
	}

	// Switch back to centered modal via the docked header button, then toggle via 排版设置 popover.
	if err := tt.Click("切换为居中弹窗"); err != nil {
		t.Fatalf("click header switch to modal: %v", err)
	}
	tt.Frame()
	if a.fqCommentsLayoutValue() != fqCommentsLayoutModal {
		t.Fatalf("layout after header toggle back = %q, want %q", a.fqCommentsLayoutValue(), fqCommentsLayoutModal)
	}
	if _, ok := tt.Find("评论窗口"); !ok {
		t.Fatal("expected centered modal to reappear after switching back")
	}

	// Close modal, open 排版 popover, and switch layout using 评论位置 segmented row.
	a.fqReaderCloseComments()
	tt.Frame()
	if err := tt.Click("排版"); err != nil {
		t.Fatalf("click 排版: %v", err)
	}
	tt.Frame()
	if !tt.HasText("评论位置") || !tt.HasText("居中弹窗") || !tt.HasText("右侧栏") {
		t.Fatalf("排版 popover missing 评论位置 controls, texts=%q", tt.Texts())
	}
	if err := tt.Click("右侧栏"); err != nil {
		t.Fatalf("click 右侧栏 in 排版 popover: %v", err)
	}
	tt.Frame()
	if a.fqCommentsLayoutValue() != fqCommentsLayoutDocked {
		t.Fatalf("layout after clicking 右侧栏 = %q, want docked", a.fqCommentsLayoutValue())
	}
	if err := tt.Click("居中弹窗"); err != nil {
		t.Fatalf("click 居中弹窗 in 排版 popover: %v", err)
	}
	tt.Frame()
	if a.fqCommentsLayoutValue() != fqCommentsLayoutModal {
		t.Fatalf("layout after clicking 居中弹窗 = %q, want modal", a.fqCommentsLayoutValue())
	}

	flushTestSettings(t, a)
	reloadedDefault := &app{}
	reloadedDefault.loadSettings(settingsPath)
	if reloadedDefault.fqCommentsLayoutValue() != fqCommentsLayoutModal {
		t.Fatalf("reloaded default layout = %q, want modal", reloadedDefault.fqCommentsLayoutValue())
	}
}
