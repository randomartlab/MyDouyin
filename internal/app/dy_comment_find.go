package app

import (
	"cmp"
	"fmt"
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// Each hit is one occurrence of the query in a rendered comment's or
// expanded reply's author or text, in list order, as a browser's find
// counts them (#1049).
type commentFind struct {
	box                ui.Handle
	query, indexed     string
	rows               []findRow
	hits               []findHit
	current            int
	jump, shortcutDown bool
	pageStart          int // first new top-level index requested by the find bar, or -1

	moreBtn, autoBtn ui.Handle        // 加载更多评论继续查找 and 自动加载更多评论 (#1048)
	auto             *commentAutoLoad // the run of 自动加载更多评论, nil while none
	notice           string           // why the last run stopped by itself
}

type findRow struct{ id, author, text string }

type findField uint8

const (
	findAuthor findField = iota // shown above the text, so found first
	findText
)

// findHit is an occurrence: bytes start to end of row's field.
type findHit struct {
	row        int
	field      findField
	start, end int
}

// findMark is an occurrence as a row draws it, current if it is the one
// Enter moved to.
type findMark struct {
	start, end int
	current    bool
}

// The current occurrence stands out in amber, the others in a soft yellow,
// both under dark text in either theme.
var (
	findCurrentBg = ui.RGB(255, 150, 0)
	findOtherBg   = ui.RGB(255, 222, 110)
	findInk       = ui.RGB(28, 20, 0)
)

// foldMatches are the byte ranges of s where q occurs, letter case aside,
// each after the last.
func foldMatches(s, q string) [][2]int {
	if q == "" {
		return nil
	}
	var out [][2]int
	for i := 0; i < len(s); {
		if n := foldPrefix(s[i:], q); n > 0 {
			out = append(out, [2]int{i, i + n})
			i += n
			continue
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return out
}

// foldPrefix is how many bytes of s's start match q, letter case aside, or 0.
func foldPrefix(s, q string) int {
	i := 0
	for _, qr := range q {
		if i >= len(s) {
			return 0
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if !foldEqual(r, qr) {
			return 0
		}
		i += w
	}
	return i
}

func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

func (a *app) commentFindKeys(c *ui.Context, textFocused bool) {
	s := a.shownVideo()
	if s == nil || s.v.Live != nil || isLocalVideo(s.v) || !a.tabShows(sheetTabComments, s.v) {
		return
	}
	for _, k := range a.bound(actCommentFind).combos {
		if textFocused && k.mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
			continue
		}
		c.OnShortcut(k.mods, k.key, func() {
			if c.ShortcutRepeated() {
				return
			}
			if a.sheet == nil || a.sheet.tab != sheetTabComments || a.sheet.fading {
				a.comments(s)
			}
			a.sheet.openCommentFind(c)
		})
	}
}

func (sh *sheet) openCommentFind(c *ui.Context) {
	if sh.findBar == nil {
		sh.focus = nil
		sh.findBar = &commentFind{pageStart: -1}
	}
	sh.findBar.box.SelectAll(c)
}

func (f *commentFind) move(delta int) {
	if n := len(f.hits); n > 0 {
		f.current = (f.current + n + delta) % n
		f.jump = true
		f.pageStart = -1
	}
}

// Compare the visible row data before folding text. Video frames usually
// have the same comments, but expanding a thread can move every later hit.
func (f *commentFind) update(sh *sheet) {
	changed := f.query != f.indexed
	if changed {
		f.indexed, f.pageStart = f.query, -1
	}
	if f.query == "" {
		f.rows, f.hits, f.current = nil, nil, 0
		return
	}
	old, oldID := findHit{row: -1}, ""
	if !changed && len(f.hits) > 0 {
		old = f.hits[f.current]
		oldID = f.rows[old.row].id
	}
	dirty := changed || len(f.rows) != len(sh.rows)
	f.rows = slices.Grow(f.rows[:0], len(sh.rows))[:len(sh.rows)]
	for i, r := range sh.rows {
		var row findRow
		if r.kind == rowComment || r.kind == rowReply {
			cm := &sh.items[r.ci]
			if r.kind == rowReply {
				cm = &sh.threads[cm.ID].items[r.ri]
			}
			row = findRow{cm.ID, cm.Author, cm.Text}
		}
		if f.rows[i] != row {
			f.rows[i], dirty = row, true
		}
	}
	if dirty {
		f.hits, f.current = f.hits[:0], 0
		same, kept := -1, false
		for i, row := range f.rows {
			for _, in := range [...]struct {
				field findField
				s     string
			}{{findAuthor, row.author}, {findText, row.text}} {
				for _, m := range foldMatches(in.s, f.query) {
					h := findHit{i, in.field, m[0], m[1]}
					if oldID != "" && row.id == oldID {
						if same < 0 {
							same = len(f.hits)
						}
						if !kept && h.field == old.field && h.start == old.start {
							f.current, kept = len(f.hits), true
						}
					}
					f.hits = append(f.hits, h)
				}
			}
		}
		if !kept && same >= 0 {
			f.current = same
		}
	}
	if f.pageStart >= 0 && !sh.fetching && !sh.verifying {
		for j, h := range f.hits {
			if sh.rows[h.row].ci >= f.pageStart {
				f.current, f.jump = j, true
				break
			}
		}
		f.pageStart = -1
	}
	if len(f.hits) > 0 && (f.jump || f.hits[f.current].row != old.row) {
		sh.list.ScrollTo(f.hits[f.current].row, ui.Center)
	}
	f.jump = false
}

// commentRowColor tints the rows with occurrences faintly, the current
// one's a little more: the occurrences themselves are marked in the text.
func (sh *sheet) commentRowColor(i int, id string) ui.Color {
	if f := sh.findBar; f != nil {
		if _, ok := slices.BinarySearchFunc(f.hits, i, func(h findHit, row int) int { return cmp.Compare(h.row, row) }); ok {
			return pal.accent.Alpha(onOff[float32](f.hits[f.current].row == i, 0.12, 0.05))
		}
	}
	return sh.commentHighlight(id)
}

// findMarks are the occurrences in field of comment id, shown as text: none
// where text is not what was searched, as a translation shown in its place.
func (sh *sheet) findMarks(id string, field findField, text string) []findMark {
	f := sh.findBar
	if f == nil || id == "" {
		return nil
	}
	var marks []findMark
	for j, h := range f.hits {
		row := f.rows[h.row]
		if row.id != id || h.field != field {
			continue
		}
		if text != onOff(field == findAuthor, row.author, row.text) {
			return nil
		}
		marks = append(marks, findMark{h.start, h.end, j == f.current})
	}
	return marks
}

// markSpans are the spans of text, which starts base bytes into the field
// marks are in, with the marked pieces highlighted. spans makes a piece's
// spans, as emojiSpans does; a mark that splits an emoji's name shows it as
// text, the match in it marked.
func markSpans(text string, base int, marks []findMark, spans func(string) []ui.Span) []ui.Span {
	if len(marks) == 0 {
		return spans(text)
	}
	var out []ui.Span
	at := 0
	for _, m := range marks {
		s, e := max(m.start-base, at), min(m.end-base, len(text))
		if s >= e {
			continue
		}
		if at < s {
			out = append(out, spans(text[at:s])...)
		}
		for _, sp := range spans(text[s:e]) {
			sp.Background, sp.Color, sp.Radius = onOff(m.current, findCurrentBg, findOtherBg), findInk, 3
			out = append(out, sp)
		}
		at = e
	}
	if at < len(text) {
		out = append(out, spans(text[at:])...)
	}
	return out
}

// plainSpans are text as one span.
func plainSpans(text string) []ui.Span { return []ui.Span{{Text: text}} }

func (a *app) commentFindBar(c *ui.Context, sh *sheet, f *commentFind) {
	closeBar := func() { sh.findBar = nil }
	ui.Row(c.Key("comment-find")).Padding(4, 8).AlignItems(ui.Center).Gap(4).Children(func() {
		query := f.query
		ui.TextInput(c.Key("query"), &query).Bind(&f.box).Grow(1).MinWidth(0).Height(30).
			Label(tl("评论区查找")).Placeholder(tl("查找评论或用户名")).
			OnShortcut(0, ui.KeyEscape, closeBar).
			// macOS reserves Option+letter for text entry ahead of window shortcuts.
			ObserveInput(func(ev ui.InputEvent) {
				switch ev.Kind {
				case ui.InputKeyDown:
					f.shortcutDown = ev.Mods&ui.Alt != 0 && slices.Contains(a.bound(actCommentFind).combos, keyCombo{ev.Mods, ev.Key})
				case ui.InputKeyUp:
					if f.shortcutDown {
						f.box.SelectAll()
					}
					f.shortcutDown = false
				}
			}).
			OnChange(func() {
				if !f.shortcutDown {
					f.query = query
				}
			}).
			OnTextKey(func(k ui.TextKey) bool {
				if a.findTab(c, sh, f, k) {
					return true
				}
				if k.Key != ui.KeyEnter || k.Mods != 0 && k.Mods != ui.Shift {
					return false
				}
				f.move(onOff(k.Mods == ui.Shift, -1, 1))
				return true
			})
		f.update(sh)
		a.stepAutoLoad(c, sh, f)
		if f.query != "" {
			ui.Text(c, fmt.Sprintf("%d/%d", min(f.current+1, len(f.hits)), len(f.hits))).FontSize(12).TextColor(pal.muted)
		}
		if iconButton(c.Key("prev"), iconChevronUp, 14, pal.muted, "上一个匹配").Clicked() {
			f.move(-1)
			f.box.Focus(c)
		}
		if iconButton(c.Key("next"), iconChevronDown, 14, pal.muted, "下一个匹配").Clicked() {
			f.move(1)
			f.box.Focus(c)
		}
		if iconButton(c.Key("close"), iconClose, 14, pal.muted, "关闭评论查找").Clicked() {
			closeBar()
		}
	})
	a.findActionRow(c, sh, f)
}
