package app

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// A paragraph's 段评 pill sits on its last line, just past its last glyph,
// in the single-column reader as on the two-page spread (#946, #1014).
func TestFQParaBubbleSitsOnTheLastLine(t *testing.T) {
	a, tt := newFQTestApp(t, nil)
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)
	const (
		bookID = "7143038691944959098"
		itemID = "7173216089122439098"
	)
	paras := []string{"短短一句。", strings.Repeat("这是一段会折成好几行的长正文，", 9) + "末尾。"}
	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &f.reader
	rd.sourceID, rd.bookID, rd.itemID, rd.order = fq.BuiltinSourceID, bookID, itemID, 1
	rd.chapter = &fq.ChapterContent{SourceID: fq.BuiltinSourceID, BookID: bookID, ItemID: itemID, Title: "第一章", Paragraphs: paras}
	rd.comments.summary = &fq.ChapterCommentSummary{ItemID: itemID, Paragraphs: map[int]fq.ParagraphCommentMeta{0: {Count: 3}, 1: {Count: 12}}}
	rd.comments.summaryItemID = itemID
	for range 3 {
		tt.Frame()
	}
	short, ok1 := tt.Find("\u3000\u3000" + paras[0])
	long, ok2 := tt.Find("\u3000\u3000" + paras[1])
	b0, ok3 := tt.Find("段评 3")
	b1, ok4 := tt.Find("段评 12")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("paragraphs or bubbles missing: %v %v %v %v; %q", ok1, ok2, ok3, ok4, tt.Texts())
	}
	line := short.H // one line's box
	if long.H < 2.5*line {
		t.Fatalf("the long paragraph is %v high, want three lines or more of %v", long.H, line)
	}
	for _, c := range []struct {
		name         string
		para, bubble ui.Rect
		shown        string
	}{{"short", short, b0, "　　" + paras[0]}, {"long", long, b1, "　　" + paras[1]}} {
		lastMid := c.para.Y + c.para.H - line/2
		if mid := c.bubble.Y + c.bubble.H/2; math.Abs(float64(mid-lastMid)) > 2 {
			t.Errorf("%s: pill middle at %.1f, the last line's at %.1f", c.name, mid, lastMid)
		}
		right, _, _ := fqLastGlyph(t, a, c.shown, c.para)
		if gap := c.bubble.X - right; gap < 4 || gap > 20 {
			t.Errorf("%s: pill %.1f past the last glyph, want 4 to 20", c.name, gap)
		}
	}
}

// A 段评's pictures open in the picture viewer at the one clicked, and the
// comment list's A+ / A− make its text larger or smaller, kept for the next
// launch (#946).
func TestFQCommentPicturesAndTextSize(t *testing.T) {
	const (
		bookID = "7143038691944959097"
		itemID = "7173216089122439097"
		full1  = "https://p.example/full-1.jpg"
		full2  = "https://p.example/full-2.jpg"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/novel/commentapi/comment/list/"+itemID+"/v1/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"code": 0, "data": {
			"common_list_info": {"cursor": "", "has_more": false, "total": 1},
			"data_list": [{"comment": {
				"comment_id": "7270028228298801977",
				"common": {"status": 1, "group_id": %q, "create_timestamp": 1692685435,
					"content": {"text": "配图段评", "image_data_list": {"image_data": [
						{"web_url": %q, "web_uri": "https://p.example/thumb-1.jpg"},
						{"web_url": %q, "web_uri": "https://p.example/thumb-2.jpg"}]}},
					"user_info": {"base_info": {"user_name": "读者"}}},
				"expand": {"book_id": %q},
				"stat": {"digg_count": 1, "reply_count": 0}}}]}}`, itemID, full1, full2, bookID)
	}))
	defer srv.Close()

	a, tt := newFQTestApp(t, srv)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	tt.SetSize(1080, 720)
	a.switchMode(modeFanqie)
	f := a.ensureFQ()
	f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	rd := &f.reader
	rd.sourceID, rd.bookID, rd.itemID, rd.order = fq.BuiltinSourceID, bookID, itemID, 1
	rd.chapter = &fq.ChapterContent{SourceID: fq.BuiltinSourceID, BookID: bookID, ItemID: itemID, Title: "第一章", Paragraphs: []string{"有图的一段。"}}
	rd.comments.summary = &fq.ChapterCommentSummary{ItemID: itemID, Paragraphs: map[int]fq.ParagraphCommentMeta{0: {Count: 1}}}
	rd.comments.summaryItemID = itemID
	tt.Frame()
	a.fqReaderOpenParagraphComments(0)
	waitFQ(t, a, tt, func() bool { return rd.comments.paraThread.loaded && tt.HasText("配图段评") }, "paragraph comments load")

	click(t, tt, "查看第 2 张评论图片")
	tt.Frame()
	v := &a.picViewer
	if !v.open || v.idx != 1 || len(v.pics) != 2 || v.pics[0].Full() != full1 || v.pics[1].Full() != full2 {
		t.Fatalf("viewer: open %v at %d of %+v", v.open, v.idx, v.pics)
	}
	a.picViewer = picViewer{}
	tt.Frame()

	before, _ := tt.Find("配图段评")
	click(t, tt, "放大评论字号")
	tt.Frame()
	after, _ := tt.Find("配图段评")
	if a.fqCommentScalePct != 115 || after.H <= before.H {
		t.Fatalf("A+: scale %d%%, text %v high (was %v)", a.fqCommentScalePct, after.H, before.H)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.fqCommentScale() != 1.15 {
		t.Fatalf("after restart: scale %v, want 1.15", next.fqCommentScale())
	}
	for range 5 {
		click(t, tt, "缩小评论字号")
		tt.Frame()
	}
	if a.fqCommentScalePct != fqCommentScales[0] {
		t.Fatalf("A− to the end: %d%%, want %d%%", a.fqCommentScalePct, fqCommentScales[0])
	}
	flushTestSettings(t, a)
}
