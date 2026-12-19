package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// fqLastGlyph is where the last line of shown, drawn in the reader's body
// font in r, ends: its last glyph's right, its middle and its foot.
func fqLastGlyph(t *testing.T, a *app, shown string, r ui.Rect) (right, mid, foot float32) {
	t.Helper()
	lines := ui.ShapeText(shown, ui.Font{Size: float32(a.fqFontSizeValue()), LineHeight: a.fqLineHeightFloat()}, r.W).Lines()
	if len(lines) == 0 {
		t.Fatalf("%q shapes to no lines", shown)
	}
	last := lines[len(lines)-1].Rect
	return r.X + last.X + last.W, r.Y + last.Y + last.H/2, r.Y + last.Y + last.H
}

// In 滚动 and 单页翻页 as on the two-page spread, a paragraph's 段评 pill
// follows the last glyph of its last line: a short one's, a long one's, and
// a full last line's in the gutter beside it; a pill too wide for what that
// line leaves goes under it at its start. None covers the text or runs past
// the row, and each opens its own paragraph's comments (#1014).
func TestFQParaBubbleFollowsLastGlyphInScrollAndPaged(t *testing.T) {
	for _, mode := range []string{fqPageModeScroll, fqPageModePaged} {
		t.Run(mode, func(t *testing.T) {
			a, tt := newFQTestApp(t, nil)
			tt.SetSize(1080, 760)
			a.fqPageMode = mode
			a.switchMode(modeFanqie)
			const (
				bookID = "7143038691944959114"
				itemID = "7173216089122439114"
			)
			f := a.ensureFQ()
			f.push(&fqPage{kind: fqPageReader, title: "阅读"})
			rd := &f.reader
			rd.sourceID, rd.bookID, rd.itemID, rd.order = fq.BuiltinSourceID, bookID, itemID, 1
			short := "短短一句。"
			long := strings.Repeat("这是一段会折成好几行的长正文，", 7) + "末尾。"
			show := func(paras []string, metas map[int]fq.ParagraphCommentMeta) {
				rd.chapter = &fq.ChapterContent{SourceID: fq.BuiltinSourceID, BookID: bookID, ItemID: itemID, Title: "第一章", Paragraphs: paras}
				rd.comments.summary = &fq.ChapterCommentSummary{ItemID: itemID, Paragraphs: metas}
				rd.comments.summaryItemID = itemID
				for range 3 {
					tt.Frame()
				}
			}
			show([]string{short, long}, map[int]fq.ParagraphCommentMeta{0: {Count: 3}})
			col, ok := tt.Find("　　" + long)
			if !ok {
				t.Fatalf("long paragraph missing: %q", tt.Texts())
			}
			// Two lines of han, then narrow i's up to the last that fits: a
			// last line with less room left than an i.
			font := ui.Font{Size: float32(a.fqFontSizeValue()), LineHeight: a.fqLineHeightFloat()}
			fill := func(han string) string {
				fits := func(s string) bool { return len(ui.ShapeText("　　"+s, font, col.W).Lines()) <= 2 }
				s := han
				for fits(s + han) {
					s += han
				}
				for fits(s + "i") {
					s += "i"
				}
				return s
			}
			full := fill("满")
			fullWide := fill("宽")
			paras := []string{short, long, full, fullWide, "收尾的一段。"}
			show(paras, map[int]fq.ParagraphCommentMeta{
				0: {Count: 3}, 1: {Count: 12}, 2: {Count: 5},
				3: {Count: 123456, IsAuthorComment: true},
			})

			rowRight := col.X + col.W + fqParaBubbleGutter
			winW, winH := float32(1080), float32(760)
			check := func(i int, label string, under bool) {
				t.Helper()
				shown := "　　" + paras[i]
				r, ok1 := tt.Find(shown)
				b, ok2 := tt.Access(label)
				if !ok1 || !ok2 {
					t.Fatalf("paragraph %d (%v) or %s (%v) missing: %q", i, ok1, label, ok2, tt.Texts())
				}
				pill := b.Bounds
				right, mid, foot := fqLastGlyph(t, a, shown, r)
				if pill.X+pill.W > rowRight+0.5 || pill.X+pill.W > winW || pill.Y+pill.H > winH || pill.W <= 0 {
					t.Errorf("%s runs past the row (%.1f) or window: %+v", label, rowRight, pill)
				}
				if under {
					if pill.Y < foot || pill.Y > foot+6 || pill.X < r.X-0.5 || pill.X > r.X+2 {
						t.Errorf("%s not at the start of a line under the text (foot %.1f, left %.1f): %+v", label, foot, r.X, pill)
					}
					next, _ := tt.Find("　　" + paras[i+1])
					if pill.Y+pill.H > next.Y {
						t.Errorf("%s (%+v) covers the next paragraph at %.1f", label, pill, next.Y)
					}
					return
				}
				if gap := pill.X - right; gap < 4 || gap > 20 {
					t.Errorf("%s %.1f past the last glyph (at %.1f), want 4 to 20: %+v", label, gap, right, pill)
				}
				if d := pill.Y + pill.H/2 - mid; d < -2 || d > 2 {
					t.Errorf("%s middle %.1f off the last line's %.1f", label, pill.Y+pill.H/2, mid)
				}
			}
			check(0, "段评 3", false)
			check(1, "段评 12", false)
			check(2, "段评 5", false)
			if b, _ := tt.Access("段评 5"); b.Bounds.X < col.X+col.W {
				t.Fatalf("the full line's pill at %.1f, inside the text column ending at %.1f", b.Bounds.X, col.X+col.W)
			}
			if _, _, foot := fqLastGlyph(t, a, "　　"+full, col); foot <= 1.5*font.Size*font.LineHeight {
				t.Fatalf("the full paragraph takes one line, want two")
			}
			check(3, "段评 123456", true)

			for _, c := range []struct {
				label string
				para  int
			}{{"段评 12", 1}, {"段评 3", 0}, {"段评 123456", 3}, {"段评 5", 2}} {
				click(t, tt, c.label)
				tt.Frame()
				cs := rd.comments
				if !cs.open || cs.scope != fqCommentScopePara || cs.paraIdx != c.para {
					t.Fatalf("%s opened comments %v, scope %v, paragraph %d; want paragraph %d", c.label, cs.open, cs.scope, cs.paraIdx, c.para)
				}
				if mode == fqPageModePaged && rd.pageIdx != 0 {
					t.Fatalf("%s turned the page to %d", c.label, rd.pageIdx)
				}
				if c.para != 2 {
					click(t, tt, "关闭")
					tt.Frame()
				}
			}
			// The selected paragraph's text sits inset in its highlight; its
			// pill still follows its last glyph.
			check(2, "段评 5", false)
		})
	}
}

// A pill fits beside a last line while there is room before the row's edge,
// and goes under the line at its start once there is not.
func TestFQParaBubbleSpotWrapsOnlyWhenFull(t *testing.T) {
	ll := fqParaLastLine{startX: 0, endX: 300, midY: 50, bottom: 64}
	if left, top, below := fqParaBubbleSpot(ll, 40, 348); left != 300+fqDualBubbleGapX || top != 50-fqDualBubbleHalfH || below != 0 {
		t.Fatalf("beside: %v %v %v", left, top, below)
	}
	if left, top, below := fqParaBubbleSpot(ll, 41, 348); left != 0 || top != 64+fqParaBubbleWrapGap || below != 2*fqDualBubbleHalfH+fqParaBubbleWrapGap {
		t.Fatalf("under: %v %v %v", left, top, below)
	}
}
