// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqRequestTimeout   = 20 * time.Second
	fqShelfSyncTimeout = 90 * time.Second
	fqImageMaxBytes    = 8 << 20
	fqPageSize         = 20
	fqRecentLimit      = 100

	fqDefaultFontSize       = 18
	fqMinFontSize           = 13
	fqMaxFontSize           = 32
	fqDefaultLineHeightPct  = 175
	fqMinLineHeightPct      = 130
	fqMaxLineHeightPct      = 240
	fqDefaultPageWidth      = 760
	fqMinPageWidth          = 520
	fqMaxPageWidth          = 1800
	fqDefaultPaperTheme     = "follow"
	fqPageModeScroll        = "scroll"
	fqPageModePaged         = "paged"
	fqPageModeDouble        = "double"
	fqDefaultPageMode       = fqPageModeScroll
	fqSpineCrease           = "crease"
	fqSpineLine             = "line"
	fqSpineNone             = "none"
	fqDefaultSpineStyle     = fqSpineCrease
	fqTapTurnOff            = "off"
	fqTapTurnLR             = "lr"
	fqTapTurnLCR            = "lcr"
	fqDefaultTapTurn        = fqTapTurnOff
	fqCommentsLayoutModal   = "modal"
	fqCommentsLayoutDocked  = "docked"
	fqDefaultCommentsLayout = fqCommentsLayoutModal
	fqMaxCacheLimitMB       = 2048
)

type fqChoice struct{ value, label string }

var fqReaderFonts = []fqChoice{
	{"", "随界面"}, {"song", "宋体"}, {"kai", "楷体"}, {"hei", "黑体"},
}

var fqPageAnimations = []fqChoice{
	{"", "无动画"}, {"fade", "淡入淡出"}, {"slide", "滑动"},
}

func fqChoiceValue(choices []fqChoice, value string) string {
	for _, choice := range choices {
		if choice.value == value {
			return value
		}
	}
	return choices[0].value
}

func (a *app) fqBodyFont(rd *fqReaderState) string {
	// Some chapters require a downloaded font to decode their glyphs.
	if rd.fontFamily != "" {
		return rd.fontFamily
	}
	switch a.fqReaderFont {
	case "song":
		return "Songti SC, SimSun, Noto Serif CJK SC, Source Han Serif SC, serif"
	case "kai":
		return "Kaiti SC, STKaiti, KaiTi, LXGW WenKai, AR PL UKai CN, serif"
	case "hei":
		return "PingFang SC, Microsoft YaHei, Noto Sans CJK SC, Source Han Sans SC, sans-serif"
	}
	return ""
}

var fqPaperThemes = []fqChoice{
	{"follow", "跟随"},
	{"paper", "素纸"},
	{"sepia", "羊皮"},
	{"green", "护眼"},
	{"night", "夜间"},
}

var fqPageModes = []fqChoice{
	{fqPageModeScroll, "滚动"},
	{fqPageModePaged, "翻页"},
	{fqPageModeDouble, "双页"},
}

var fqSpineStyles = []fqChoice{
	{fqSpineCrease, "书脊"},
	{fqSpineLine, "细线"},
	{fqSpineNone, "无界"},
}

var fqTapTurnModes = []fqChoice{
	{fqTapTurnOff, "关闭"},
	{fqTapTurnLR, "左右"},
	{fqTapTurnLCR, "左中右"},
}

var fqCachePresetsMB = []int{0, 50, 100, 200, 500, 1024, 2048}

func clampFQFontSize(v int) int {
	if v == 0 {
		return fqDefaultFontSize
	}
	return max(fqMinFontSize, min(fqMaxFontSize, v))
}

func clampFQLineHeightPct(v int) int {
	if v == 0 {
		return fqDefaultLineHeightPct
	}
	return max(fqMinLineHeightPct, min(fqMaxLineHeightPct, v))
}

func clampFQPageWidth(v int) int {
	if v == 0 {
		return fqDefaultPageWidth
	}
	return max(fqMinPageWidth, min(fqMaxPageWidth, v))
}

func normalizeFQPaperTheme(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "paper", "sepia", "green", "night", "follow":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return fqDefaultPaperTheme
	}
}

func normalizeFQPageMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case fqPageModeScroll, fqPageModePaged, fqPageModeDouble:
		return strings.ToLower(strings.TrimSpace(s))
	case "single":
		return fqPageModePaged
	default:
		return fqDefaultPageMode
	}
}

func isFQPagedMode(mode string) bool {
	return mode == fqPageModePaged || mode == fqPageModeDouble
}

func normalizeFQSpineStyle(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case fqSpineLine:
		return fqSpineLine
	case fqSpineNone:
		return fqSpineNone
	case fqSpineCrease:
		return fqSpineCrease
	default:
		return fqDefaultSpineStyle
	}
}

func normalizeFQTapTurn(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case fqTapTurnLR:
		return fqTapTurnLR
	case fqTapTurnLCR:
		return fqTapTurnLCR
	case fqTapTurnOff:
		return fqTapTurnOff
	default:
		return fqDefaultTapTurn
	}
}

func normalizeFQCommentsLayout(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case fqCommentsLayoutDocked:
		return fqCommentsLayoutDocked
	case fqCommentsLayoutModal:
		return fqCommentsLayoutModal
	default:
		return fqDefaultCommentsLayout
	}
}

func clampFQCacheLimitMB(v int) int {
	return max(0, min(fqMaxCacheLimitMB, v))
}

func (a *app) fqFontSizeValue() int      { return clampFQFontSize(a.fqFontSize) }
func (a *app) fqLineHeightPctValue() int { return clampFQLineHeightPct(a.fqLineHeightPct) }
func (a *app) fqLineHeightFloat() float32 {
	return float32(a.fqLineHeightPctValue()) / 100
}
func (a *app) fqPageWidthValue() int     { return clampFQPageWidth(a.fqPageWidth) }
func (a *app) fqPaperThemeValue() string { return normalizeFQPaperTheme(a.fqPaperTheme) }
func (a *app) fqPageModeValue() string   { return normalizeFQPageMode(a.fqPageMode) }
func (a *app) fqIsPagedMode() bool       { return isFQPagedMode(a.fqPageModeValue()) }

// fqCommentScales are the 评论字号 steps, in percent of the comment lists'
// own sizes (#946).
var fqCommentScales = []int{85, 100, 115, 130, 150}

func normalizeFQCommentScale(pct int) int {
	if slices.Contains(fqCommentScales, pct) {
		return pct
	}
	return 100
}

// fqCommentScale is what the comment lists multiply their sizes by.
func (a *app) fqCommentScale() float32 {
	return float32(normalizeFQCommentScale(a.fqCommentScalePct)) / 100
}

// fqStepCommentScale moves 评论字号 a step larger (d > 0) or smaller.
func (a *app) fqStepCommentScale(d int) {
	i := slices.Index(fqCommentScales, normalizeFQCommentScale(a.fqCommentScalePct))
	a.fqCommentScalePct = fqCommentScales[max(0, min(len(fqCommentScales)-1, i+d))]
	a.saveSettings()
}

func (a *app) fqSpineStyleValue() string {
	return normalizeFQSpineStyle(a.fqSpineStyle)
}

func (a *app) fqSetSpineStyle(style string) {
	norm := normalizeFQSpineStyle(style)
	if a.fqSpineStyleValue() == norm {
		return
	}
	a.fqSpineStyle = norm
	a.saveSettings()
}

func (a *app) fqTapTurnValue() string {
	return normalizeFQTapTurn(a.fqTapTurn)
}

func (a *app) fqSetTapTurn(mode string) {
	norm := normalizeFQTapTurn(mode)
	if a.fq != nil && norm != fqTapTurnLCR {
		a.fq.reader.chromeHidden = false
	}
	if a.fqTapTurnValue() == norm {
		return
	}
	a.fqTapTurn = norm
	a.saveSettings()
}

func (a *app) fqCommentsLayoutValue() string {
	return normalizeFQCommentsLayout(a.settingsSave.fqCommentsLayout)
}

func (a *app) fqSetCommentsLayout(layout string) {
	norm := normalizeFQCommentsLayout(layout)
	if a.fqCommentsLayoutValue() == norm {
		return
	}
	a.settingsSave.fqCommentsLayout = norm
	a.saveSettings()
}

func (a *app) fqSyncParaBubbles(f *fqApp) {
	if f == nil || f.paraBubblesInit {
		return
	}
	f.paraBubblesOff = f.paraBubblesOff || a.settingsSave.fqParaBubblesOff
	f.paraBubblesInit = true
}

func (a *app) fqParaBubblesOffValue() bool {
	if a.fq != nil {
		a.fqSyncParaBubbles(a.fq)
		return a.fq.paraBubblesOff
	}
	return a.settingsSave.fqParaBubblesOff
}

func (a *app) fqSetParaBubblesOff(off bool) {
	a.settingsSave.fqParaBubblesOff = off
	if a.fq != nil {
		a.fq.paraBubblesOff = off
		a.fq.paraBubblesInit = true
	}
	a.saveSettings()
}

func (a *app) fqCacheLimitMBValue() int {
	if !a.fqCacheLimitSet {
		return fq.DefaultCacheLimitMB
	}
	return clampFQCacheLimitMB(a.fqCacheLimitMB)
}

func (a *app) fqSetCacheLimitMB(mb int) {
	mb = clampFQCacheLimitMB(mb)
	a.fqCacheLimitMB = mb
	a.fqCacheLimitSet = true
	if a.fq != nil && a.fq.svc != nil {
		if err := a.fq.svc.SetCacheLimitMB(mb); err != nil {
			a.toast = "更新缓存上限失败：" + err.Error()
			return
		}
		a.fq.cacheStats = a.fq.svc.CacheStats()
	}
}

func (a *app) fqClearCache() {
	f := a.ensureFQ()
	if f.svc == nil {
		a.toast = "番茄小说服务未就绪"
		return
	}
	if err := f.svc.ClearCache(); err != nil {
		a.toast = "清除缓存失败：" + err.Error()
		return
	}
	f.cacheStats = f.svc.CacheStats()
	a.toast = "已清除番茄小说离线缓存"
}

func (a *app) fqRecordHistoryEnabled() bool {
	return !a.fqRecordHistoryOff
}

func fqNormSource(sourceID string) string {
	s := strings.TrimSpace(sourceID)
	if s == "" {
		return fq.BuiltinSourceID
	}
	return s
}

func fqBookKey(sourceID, bookID string) string {
	return fqNormSource(sourceID) + ":" + strings.TrimSpace(bookID)
}

func fqFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// fqReadableCategory returns cat as-is when plain text, or extracts the first
// Name from Fanqie's JSON array CategoryV2 string without exposing raw JSON.
func fqReadableCategory(catV2 string) string {
	s := strings.TrimSpace(catV2)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "[") {
		var rows []struct {
			Name string `json:"Name"`
		}
		if json.Unmarshal([]byte(s), &rows) == nil {
			for _, r := range rows {
				if name := strings.TrimSpace(r.Name); name != "" {
					return name
				}
			}
		}
		return ""
	}
	if strings.HasPrefix(s, "{") {
		return ""
	}
	return s
}

func fqChapterOrder(order, realOrder, fallback int) int {
	if order > 0 {
		return order
	}
	if realOrder > 0 {
		return realOrder
	}
	return fallback
}

func fqStatusLabel(creationStatus, status string) string {
	s := fqFirstNonEmpty(creationStatus, status)
	switch s {
	case "0", "完结", "已完结", "完本":
		return "已完结"
	case "1", "连载", "连载中", "更新中":
		return "连载中"
	default:
		return ""
	}
}

func fqWordCountLabel(n int64) string {
	if n <= 0 {
		return ""
	}
	if uiEnglish.Load() {
		return countEnglish(n) + " chars"
	}
	if n >= 100_000_000 {
		s := strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.2f", float64(n)/1e8), "0"), ".")
		return s + " 亿字"
	}
	if n >= 10_000 {
		s := strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e4), ".0")
		return s + " 万字"
	}
	return fmt.Sprintf("%d 字", n)
}

func fqBytesLabel(n int64) string {
	if n <= 0 {
		return "0 MB"
	}
	mb := float64(n) / (1 << 20)
	if mb < 0.1 {
		kb := float64(n) / (1 << 10)
		return fmt.Sprintf("%.0f KB", max(1, kb))
	}
	return fmt.Sprintf("%.1f MB", mb)
}

// fqRootKind selects which top-level MyFanqie tab is active in the left dock.
type fqRootKind uint8

const (
	fqRootShelf fqRootKind = iota
	fqRootMall
	fqRootRank
	fqRootRecent
)

// fqShelfTab selects the active sub-tab inside 我的书架.
type fqShelfTab uint8

const (
	fqShelfNovels fqShelfTab = iota
	fqShelfComics
)

// fqMallTab selects the active sub-tab inside 书城.
type fqMallTab uint8

const (
	fqMallRecommend fqMallTab = iota
	fqMallTop
	fqMallPub
	fqMallCategory
)

// fqPageKind discriminates pushed sub-pages over a MyFanqie root.
type fqPageKind uint8

const (
	fqPageSearch fqPageKind = iota
	fqPageDetail
	fqPageReader
)

// fqBookList holds a paginated, (sourceID:bookID)-deduplicated slice of novels.
type fqBookList struct {
	items   []fq.BookSummary
	seen    map[string]bool
	offset  int
	page    int
	cursor  string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	list    ui.ListState
	gen     int
}

func newFQBookList() *fqBookList {
	return &fqBookList{seen: map[string]bool{}, hasMore: true}
}

func (l *fqBookList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[string]bool{}
	l.offset = 0
	l.page = 0
	l.cursor = ""
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *fqBookList) appendUnique(items []fq.BookSummary) int {
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	added := 0
	for _, b := range items {
		b.SourceID = fqNormSource(b.SourceID)
		if b.BookID != "" {
			k := fqBookKey(b.SourceID, b.BookID)
			if l.seen[k] {
				continue
			}
			l.seen[k] = true
		}
		l.items = append(l.items, b)
		added++
	}
	return added
}

// fqTOCRow is one flat row in the virtualized collapsible volume TOC.
type fqTOCRow struct {
	isVolume    bool
	volIdx      int
	volName     string
	volCount    int
	volExpanded bool
	chapter     fq.ChapterMeta
	order       int
	flatIndex   int
}

// fqDetailState holds metadata, volume TOC, and UI expansion state for one book.
type fqDetailState struct {
	sourceID     string
	bookID       string
	summary      fq.BookSummary
	detail       *fq.BookDetail
	dir          *fq.Directory
	volumes      []fq.Volume
	chapters     []fq.ChapterMeta
	collapsed    map[int]bool
	reverse      bool
	abstractOpen bool
	tocRows      []fqTOCRow
	tocList      ui.ListState
	loading      bool
	dirLoading   bool
	err          string
	dirErr       string
	gen          int
	reviewsOpen  bool
	reviews      fqCommentThread
}

func newFQDetailState(sum fq.BookSummary) *fqDetailState {
	srcID := fqNormSource(sum.SourceID)
	sum.SourceID = srcID
	return &fqDetailState{
		sourceID:  srcID,
		bookID:    strings.TrimSpace(sum.BookID),
		summary:   sum,
		collapsed: map[int]bool{},
	}
}

func (d *fqDetailState) currentSummary() fq.BookSummary {
	var s fq.BookSummary
	if d.detail != nil {
		s = d.detail.BookSummary
		s.SourceID = fqNormSource(fqFirstNonEmpty(s.SourceID, d.sourceID))
		if s.BookID == "" {
			s.BookID = d.bookID
		}
		if s.Title == "" {
			s.Title = d.summary.Title
		}
		if s.Author == "" {
			s.Author = d.summary.Author
		}
		if s.CoverURL == "" {
			s.CoverURL = d.summary.CoverURL
		}
		if s.Category == "" {
			s.Category = fqFirstNonEmpty(fqReadableCategory(d.detail.CategoryV2), d.summary.Category)
		}
	} else {
		s = d.summary
	}
	s.Score = fqFirstNonEmpty(
		fq.NormalizeBookScore(s.Score),
		fq.NormalizeBookScore(d.summary.Score),
		fq.NormalizeBookScore(d.reviews.score),
	)
	return s
}

func (d *fqDetailState) chapterTotal() int {
	if len(d.chapters) > 0 {
		return len(d.chapters)
	}
	if d.detail != nil && d.detail.ChapterCount > 0 {
		return d.detail.ChapterCount
	}
	return d.summary.ChapterCount
}

// applyVolumes normalizes volumes + canonical ascending chapters and rebuilds
// the flat virtualized tocRows projection.
func (d *fqDetailState) applyVolumes(vols []fq.Volume, chapters []fq.ChapterMeta) {
	var normVols []fq.Volume
	var flat []fq.ChapterMeta

	if len(vols) > 0 {
		normVols = make([]fq.Volume, 0, len(vols))
		for _, v := range vols {
			if len(v.Chapters) == 0 {
				continue
			}
			chs := make([]fq.ChapterMeta, len(v.Chapters))
			for i, ch := range v.Chapters {
				if ch.SourceID == "" {
					ch.SourceID = d.sourceID
				}
				if ch.BookID == "" {
					ch.BookID = d.bookID
				}
				if ch.VolumeName == "" {
					ch.VolumeName = v.Name
				}
				ch.Order = fqChapterOrder(ch.Order, ch.RealOrder, len(flat)+1)
				chs[i] = ch
				flat = append(flat, ch)
			}
			normVols = append(normVols, fq.Volume{Name: strings.TrimSpace(v.Name), Chapters: chs})
		}
	}
	if len(normVols) == 0 && len(chapters) > 0 {
		for _, ch := range chapters {
			if ch.SourceID == "" {
				ch.SourceID = d.sourceID
			}
			if ch.BookID == "" {
				ch.BookID = d.bookID
			}
			vName := strings.TrimSpace(ch.VolumeName)
			ch.Order = fqChapterOrder(ch.Order, ch.RealOrder, len(flat)+1)
			flat = append(flat, ch)
			if len(normVols) == 0 || normVols[len(normVols)-1].Name != vName {
				normVols = append(normVols, fq.Volume{Name: vName})
			}
			last := &normVols[len(normVols)-1]
			last.Chapters = append(last.Chapters, ch)
		}
	}

	d.volumes = normVols
	d.chapters = flat
	if d.collapsed == nil {
		d.collapsed = map[int]bool{}
	}
	d.rebuildTOCRows()
}

// rebuildTOCRows projects d.volumes into a flat slice of volume headers and
// expanded chapter rows so ui.List virtualizes 1,500+ chapter books in O(1).
func (d *fqDetailState) rebuildTOCRows() {
	if len(d.volumes) == 0 {
		d.tocRows = nil
		return
	}
	// Precompute starting flat index of each volume.
	starts := make([]int, len(d.volumes))
	total := 0
	for i, v := range d.volumes {
		starts[i] = total
		total += len(v.Chapters)
	}
	rows := make([]fqTOCRow, 0, len(d.volumes)+total)
	if !d.reverse {
		for vi, v := range d.volumes {
			expanded := !d.collapsed[vi]
			rows = append(rows, fqTOCRow{
				isVolume:    true,
				volIdx:      vi,
				volName:     v.Name,
				volCount:    len(v.Chapters),
				volExpanded: expanded,
			})
			if !expanded {
				continue
			}
			base := starts[vi]
			for ci, ch := range v.Chapters {
				rows = append(rows, fqTOCRow{
					volIdx:    vi,
					chapter:   ch,
					order:     fqChapterOrder(ch.Order, ch.RealOrder, base+ci+1),
					flatIndex: base + ci,
				})
			}
		}
	} else {
		for vi := len(d.volumes) - 1; vi >= 0; vi-- {
			v := d.volumes[vi]
			expanded := !d.collapsed[vi]
			rows = append(rows, fqTOCRow{
				isVolume:    true,
				volIdx:      vi,
				volName:     v.Name,
				volCount:    len(v.Chapters),
				volExpanded: expanded,
			})
			if !expanded {
				continue
			}
			base := starts[vi]
			for ci := len(v.Chapters) - 1; ci >= 0; ci-- {
				ch := v.Chapters[ci]
				rows = append(rows, fqTOCRow{
					volIdx:    vi,
					chapter:   ch,
					order:     fqChapterOrder(ch.Order, ch.RealOrder, base+ci+1),
					flatIndex: base + ci,
				})
			}
		}
	}
	d.tocRows = rows
}

func (d *fqDetailState) toggleVolume(volIdx int) {
	if d.collapsed == nil {
		d.collapsed = map[int]bool{}
	}
	d.collapsed[volIdx] = !d.collapsed[volIdx]
	d.rebuildTOCRows()
}

func (d *fqDetailState) allCollapsed() bool {
	if len(d.volumes) == 0 {
		return false
	}
	for i := range d.volumes {
		if !d.collapsed[i] {
			return false
		}
	}
	return true
}

func (d *fqDetailState) setAllCollapsed(collapsed bool) {
	if d.collapsed == nil {
		d.collapsed = map[int]bool{}
	}
	for i := range d.volumes {
		d.collapsed[i] = collapsed
	}
	d.rebuildTOCRows()
}

func (d *fqDetailState) toggleReverse() {
	d.reverse = !d.reverse
	d.rebuildTOCRows()
}

// fqSearchState holds one search page's query, source filter, and results.
type fqSearchState struct {
	query         string
	sourceFilter  string // "" = all enabled sources, "fanqie" = built-in only, else custom source ID
	list          *fqBookList
	perSourceErrs []string
}

// fqRankState holds leaderboards from Ranks and optional openhongguo RankGroups/RankRows.
type fqRankState struct {
	boards      []fq.RankBoard
	categories  []fq.RankCategory
	ohgLists    map[string]*fqBookList
	activeBoard int    // >= 0 selects boards[activeBoard]; -1 selects activeCatID
	activeCatID string // openhongguo RankCategory.ID when activeBoard == -1
	loaded      bool
	loading     bool
	err         string
	list        ui.ListState
	gen         int
}

func newFQRankState() *fqRankState {
	return &fqRankState{ohgLists: map[string]*fqBookList{}}
}

// fqCategoryState holds the 书城 → 分类 page state and filter selections.
type fqCategoryState struct {
	tabs       []fq.FilterOption
	categories []fq.FilterOption
	catsByTab  map[string][]fq.FilterOption
	page       *fq.CategoryPage
	catID      string
	activeTab  string
	filters    map[string]string
	list       *fqBookList
	loaded     bool
	loading    bool
	err        string
	gen        int
}

func newFQCategoryState() *fqCategoryState {
	return &fqCategoryState{
		catsByTab: map[string][]fq.FilterOption{},
		filters:   map[string]string{},
		list:      newFQBookList(),
	}
}

func fqHasFilterOption(opts []fq.FilterOption, val string) bool {
	for _, o := range opts {
		if o.Value == val {
			return true
		}
	}
	return false
}

// fqPage is one pushed sub-page in MyFanqie.
type fqPage struct {
	kind   fqPageKind
	title  string
	search *fqSearchState
	detail *fqDetailState
}

// fqApp holds lazily initialized MyFanqie state.
type fqApp struct {
	cfg     fq.Config
	svc     *fq.Service
	err     string
	img     *images
	imgHTTP *http.Client

	root          fqRootKind
	stack         []*fqPage
	searchBox     ui.Handle
	searchFieldEl ui.Element

	// Local store snapshots (refreshed synchronously via reloadLocal)
	shelfTab          fqShelfTab
	shelf             []fq.ShelfItem
	shelfList         ui.ListState
	videoFavs         []fq.CloudVideoFavorite
	videoShelfList    ui.ListState
	videoRev          uint64
	videoHydrating    bool
	videoHydrateTried map[string]bool
	recent            []fq.ShelfItem
	recentList        ui.ListState
	sources           []fq.BookSource
	authStatus        fq.AuthStatus
	cacheStats        fq.CacheStats

	// Bookmall (书城)
	mallTab fqMallTab
	mallRec *fqBookList
	mallTop *fqBookList
	mallPub *fqBookList
	mallCat *fqCategoryState

	// Ranks (榜单)
	rank *fqRankState

	// Wave 3 sub-states (types defined in fq_seams.go and owned by fq_reader.go / fq_auth.go / fq_hg_link.go)
	reader                fqReaderState
	authUI                fqAuthUIState
	hgLink                fqHGLinkState
	tts                   fqTTSState
	shelfSync             fqShelfSyncState
	progressSync          fqProgressSyncState
	batch                 fqBatchState
	paraBubblesOff        bool
	paraBubblesInit       bool
	shelfScoreEnriching   bool
	shelfScoreEnrichTried map[string]bool
}

func newFQApp(cfg fq.Config) *fqApp {
	return &fqApp{
		cfg:     cfg,
		root:    fqRootShelf,
		mallTab: fqMallRecommend,
		mallRec: newFQBookList(),
		mallTop: newFQBookList(),
		mallPub: newFQBookList(),
		mallCat: newFQCategoryState(),
		rank:    newFQRankState(),
	}
}

func (f *fqApp) initImages(a *app) {
	if f == nil {
		return
	}
	client := f.cfg.HTTPClient
	if client == nil {
		client = fq.NewHTTPClient(f.cfg.ProxyFunc, 15*time.Second)
		f.imgHTTP = client
	}
	ua := fqFirstNonEmpty(f.cfg.UserAgent, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	im := newImages(func(rawURL string) ([]byte, error) {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil || u.Host == "" || u.User != nil {
			return nil, fq.ErrInvalidURL
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, fq.ErrInvalidURL
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fq cover http %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, fqImageMaxBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > fqImageMaxBytes {
			return nil, fq.ErrPayloadTooLarge
		}
		return data, nil
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "fq-covers")
	}
	im.releasePixels = a.win != nil
	f.img = im
}

func (f *fqApp) reloadLocal() {
	if f == nil || f.svc == nil {
		return
	}
	f.shelf = f.svc.ListShelf()
	f.videoFavs = f.svc.ListVideoFavorites()
	f.videoRev++
	f.recent = f.svc.ListRecent(fqRecentLimit)
	f.sources = f.svc.ListSources()
	f.authStatus = f.svc.AuthStatus()
	f.cacheStats = f.svc.CacheStats()
}

func (f *fqApp) shelfLookup(sourceID, bookID string) (fq.ShelfItem, bool) {
	if f == nil || f.svc == nil || bookID == "" {
		return fq.ShelfItem{}, false
	}
	return f.svc.GetShelfItem(fqNormSource(sourceID), bookID)
}

func (f *fqApp) enabledCustomSources() []fq.BookSource {
	if f == nil {
		return nil
	}
	var out []fq.BookSource
	for _, src := range f.sources {
		if src.Enabled {
			out = append(out, src)
		}
	}
	return out
}

func (f *fqApp) sourceLabel(sourceID string) string {
	srcID := fqNormSource(sourceID)
	if srcID == fq.BuiltinSourceID {
		return "番茄"
	}
	if f != nil {
		for _, s := range f.sources {
			if s.ID == srcID && strings.TrimSpace(s.Name) != "" {
				return s.Name
			}
		}
	}
	return srcID
}

func (f *fqApp) top() *fqPage {
	if f == nil || len(f.stack) == 0 {
		return nil
	}
	return f.stack[len(f.stack)-1]
}

func (f *fqApp) push(p *fqPage) {
	if f == nil || p == nil {
		return
	}
	f.stack = append(f.stack, p)
}

func (f *fqApp) inputFocused(c *ui.Context) bool {
	if f == nil {
		return false
	}
	return c.Focused(f.searchBox) || f.fqReaderInputFocused(c) || f.fqAuthInputFocused(c)
}

func (f *fqApp) detailFor(sourceID, bookID string) *fqDetailState {
	if f == nil || bookID == "" {
		return nil
	}
	srcID := fqNormSource(sourceID)
	for i := len(f.stack) - 1; i >= 0; i-- {
		if d := f.stack[i].detail; d != nil && d.sourceID == srcID && d.bookID == bookID {
			return d
		}
	}
	return nil
}

// fqNeighborChapters finds previous/next chapter IDs and orders from the
// chapter response itself or from any open book detail page's canonical TOC.
func (f *fqApp) fqNeighborChapters(sourceID, bookID, itemID string, ch *fq.ChapterContent) (prevID string, prevOrder int, nextID string, nextOrder int) {
	if ch != nil {
		prevID = strings.TrimSpace(ch.PrevItemID)
		nextID = strings.TrimSpace(ch.NextItemID)
		if ch.Order > 1 && prevID != "" {
			prevOrder = ch.Order - 1
		}
		if ch.Order > 0 && nextID != "" {
			nextOrder = ch.Order + 1
		}
	}
	if d := f.detailFor(sourceID, bookID); d != nil && len(d.chapters) > 0 {
		for i, c := range d.chapters {
			if c.ItemID != itemID {
				continue
			}
			if i > 0 && prevID == "" {
				prevID = d.chapters[i-1].ItemID
				prevOrder = fqChapterOrder(d.chapters[i-1].Order, d.chapters[i-1].RealOrder, i)
			}
			if i+1 < len(d.chapters) && nextID == "" {
				nextID = d.chapters[i+1].ItemID
				nextOrder = fqChapterOrder(d.chapters[i+1].Order, d.chapters[i+1].RealOrder, i+2)
			}
			break
		}
	}
	return prevID, prevOrder, nextID, nextOrder
}

// --- Navigation & lifecycle ---

func (a *app) fqSelectRoot(root fqRootKind) {
	f := a.ensureFQ()
	if top := f.top(); top != nil && top.kind == fqPageReader {
		a.fqAutoReadStop()
		a.fqTTSStop()
		a.fqReaderCheckpoint()
	}
	sameRoot := len(f.stack) == 0 && f.root == root
	f.stack = nil
	f.root = root
	switch root {
	case fqRootShelf:
		f.reloadLocal()
		a.fqMaybeAutoSyncShelf(true)
		a.fqMaybeEnrichShelfScores(f)
		if f.shelfTab == fqShelfComics {
			a.fqMaybeHydrateVideoFavorites(f)
		}
	case fqRootRecent:
		f.reloadLocal()
		a.fqMaybeEnrichShelfScores(f)
	case fqRootMall:
		if sameRoot {
			a.fqReloadMallTab()
		} else {
			a.fqEnsureMallLoaded()
		}
	case fqRootRank:
		if sameRoot {
			a.fqLoadRanks(true)
		} else if !f.rank.loaded && !f.rank.loading {
			a.fqLoadRanks(false)
		}
	}
}

func (a *app) fqPop() {
	f := a.fq
	if f == nil || len(f.stack) == 0 {
		return
	}
	if f.stack[len(f.stack)-1].kind == fqPageReader {
		a.fqAutoReadStop()
		a.fqTTSStop()
		a.fqReaderCheckpoint()
		f.reader.chromeHidden = false
		f.reader.pagedGesture = fqPagedGesture{}
	}
	f.stack = f.stack[:len(f.stack)-1]
	f.reloadLocal()
}

func (a *app) fqEscape() {
	f := a.fq
	if f == nil {
		return
	}
	if a.fqModalOpen() {
		a.fqCloseDialogs()
		return
	}
	if top := f.top(); top != nil {
		if top.kind == fqPageReader && a.fqReaderEscape() {
			return
		}
		if top.kind == fqPageDetail && top.detail != nil && top.detail.reviewsOpen {
			top.detail.reviewsOpen = false
			return
		}
	}
	if len(f.stack) > 0 {
		a.fqPop()
	}
}

func (a *app) fqEnsureActiveLoaded() {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	if len(f.stack) > 0 {
		return
	}
	switch f.root {
	case fqRootShelf:
		a.fqMaybeAutoSyncShelf(false)
		a.fqMaybeEnrichShelfScores(f)
		if f.shelfTab == fqShelfComics {
			a.fqMaybeHydrateVideoFavorites(f)
		}
	case fqRootRecent:
		a.fqMaybeEnrichShelfScores(f)
	case fqRootMall:
		a.fqEnsureMallLoaded()
	case fqRootRank:
		if !f.rank.loaded && !f.rank.loading && f.rank.err == "" {
			a.fqLoadRanks(false)
		}
	}
}

func (a *app) fqMaybeEnrichShelfScores(f *fqApp) {
	if f == nil || f.svc == nil || f.shelfScoreEnriching {
		return
	}
	var pending []string
	check := func(items []fq.ShelfItem) {
		for _, it := range items {
			if fqNormSource(it.SourceID) != fq.BuiltinSourceID || it.BookID == "" {
				continue
			}
			if fq.NormalizeBookScore(it.Score) != "" {
				continue
			}
			if f.shelfScoreEnrichTried[it.BookID] {
				continue
			}
			pending = append(pending, it.BookID)
		}
	}
	check(f.shelf)
	check(f.recent)
	if len(pending) == 0 {
		return
	}
	if f.shelfScoreEnrichTried == nil {
		f.shelfScoreEnrichTried = make(map[string]bool, len(pending))
	}
	for _, id := range pending {
		f.shelfScoreEnrichTried[id] = true
	}
	f.shelfScoreEnriching = true
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		updated := svc.EnrichShelfScores(ctx)
		a.post(func() {
			if a.fq != f {
				return
			}
			f.shelfScoreEnriching = false
			if updated > 0 {
				f.reloadLocal()
			}
		})
	}()
}

// fqMaybeHydrateVideoFavorites backfills missing title/cover/episode metadata
// for synced Fanqie cloud video favorites via Hongguo's anonymous GetSeriesBatch.
func (a *app) fqMaybeHydrateVideoFavorites(f *fqApp) {
	if f == nil || f.svc == nil || f.videoHydrating {
		return
	}
	var pending []string
	seen := make(map[string]struct{})
	for _, vf := range f.videoFavs {
		id := strings.TrimSpace(vf.SeriesID)
		if id == "" {
			continue
		}
		if strings.TrimSpace(vf.Title) != "" && strings.TrimSpace(vf.CoverURL) != "" && vf.EpisodeCount > 0 {
			continue
		}
		if f.videoHydrateTried[id] {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		pending = append(pending, id)
	}
	if len(pending) == 0 {
		return
	}
	h := a.ensureHG()
	if h == nil || h.svc == nil {
		return
	}
	if f.videoHydrateTried == nil {
		f.videoHydrateTried = make(map[string]bool, len(pending))
	}
	for _, id := range pending {
		f.videoHydrateTried[id] = true
	}
	f.videoHydrating = true
	fqSvc := f.svc
	hgSvc := h.svc
	go func() {
		var patches []fq.CloudVideoFavorite
		for chunk := range slices.Chunk(pending, 20) {
			ctx, cancel := context.WithTimeout(context.Background(), hgRequestTimeout)
			got, err := hgSvc.GetSeriesBatch(ctx, chunk)
			cancel()
			if err != nil || len(got) == 0 {
				continue
			}
			for _, s := range got {
				if strings.TrimSpace(s.ID) == "" {
					continue
				}
				patches = append(patches, fq.CloudVideoFavorite{
					SeriesID:     s.ID,
					Title:        s.Title,
					CoverURL:     s.CoverURL,
					Abstract:     s.Abstract,
					EpisodeCount: s.EpisodeCount,
					ContentType:  s.ContentType,
				})
			}
		}
		a.post(func() {
			if a.fq != f {
				return
			}
			f.videoHydrating = false
			if len(patches) > 0 && fqSvc.HydrateVideoFavorites(patches) > 0 {
				f.reloadLocal()
				if a.hg != nil {
					a.hg.trackRev++
				}
			}
		})
	}()
}

// --- Bookmall (书城) loaders ---

func (a *app) fqSelectMallTab(tab fqMallTab) {
	f := a.ensureFQ()
	if f.mallTab == tab {
		return
	}
	f.mallTab = tab
	a.fqEnsureMallLoaded()
}

func (a *app) fqReloadMallTab() {
	f := a.ensureFQ()
	switch f.mallTab {
	case fqMallTop:
		a.fqLoadMallTop(true)
	case fqMallPub:
		a.fqLoadMallPub(true)
	case fqMallCategory:
		a.fqLoadMallCategory(true)
	default:
		a.fqLoadMallRecommend(true)
	}
}

func (a *app) fqEnsureMallLoaded() {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	switch f.mallTab {
	case fqMallTop:
		if !f.mallTop.loaded && !f.mallTop.loading && f.mallTop.err == "" {
			a.fqLoadMallTop(true)
		}
	case fqMallPub:
		if !f.mallPub.loaded && !f.mallPub.loading && f.mallPub.err == "" {
			a.fqLoadMallPub(true)
		}
	case fqMallCategory:
		if !f.mallCat.loaded && !f.mallCat.loading && f.mallCat.err == "" {
			a.fqLoadMallCategory(true)
		}
	default:
		if !f.mallRec.loaded && !f.mallRec.loading && f.mallRec.err == "" {
			a.fqLoadMallRecommend(true)
		}
	}
}

func (a *app) fqLoadMallRecommend(reset bool) {
	f := a.ensureFQ()
	l := f.mallRec
	if f.svc == nil {
		l.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if reset {
		l.reset()
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading, l.err = true, ""
	gen, cursor, svc := l.gen, l.cursor, f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		res, err := svc.Discover(ctx, cursor)
		a.post(func() {
			if a.fq != f || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			added := l.appendUnique(res.Items)
			l.loaded = true
			nextCursor := strings.TrimSpace(res.Cursor)
			if nextCursor == "" && res.Offset > 0 {
				nextCursor = strconv.Itoa(res.Offset)
			}
			if nextCursor == cursor {
				l.offset += len(res.Items)
				nextCursor = strconv.Itoa(l.offset)
			} else if res.Offset > l.offset {
				l.offset = res.Offset
			}
			l.cursor = nextCursor
			l.hasMore = res.HasMore && (added > 0 || len(res.Items) > 0)
		})
	}()
}

func (a *app) fqLoadMallTop(reset bool) {
	f := a.ensureFQ()
	l := f.mallTop
	if f.svc == nil {
		l.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if reset {
		l.reset()
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading, l.err = true, ""
	gen, offset, svc := l.gen, l.offset, f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		board, err := svc.TopBookList(ctx, fqPageSize, offset)
		a.post(func() {
			if a.fq != f || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			added := l.appendUnique(board.Items)
			l.loaded = true
			if board.NextOffset > offset {
				l.offset = board.NextOffset
			} else {
				l.offset = offset + len(board.Items)
			}
			l.hasMore = board.HasMore && added > 0
		})
	}()
}

func (a *app) fqLoadMallPub(reset bool) {
	f := a.ensureFQ()
	l := f.mallPub
	if f.svc == nil {
		l.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if reset {
		l.reset()
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading, l.err = true, ""
	gen, pageIdx, svc := l.gen, l.page, f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		board, err := svc.PublicationList(ctx, pageIdx, fqPageSize)
		a.post(func() {
			if a.fq != f || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			added := l.appendUnique(board.Items)
			l.loaded = true
			l.page = pageIdx + 1
			l.hasMore = board.HasMore && added > 0
		})
	}()
}

func (a *app) fqLoadMallCategory(reset bool) {
	f := a.ensureFQ()
	cat := f.mallCat
	if f.svc == nil {
		cat.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if reset {
		cat.gen++
		cat.list.reset()
		cat.err = ""
	} else if cat.list.loading || !cat.list.hasMore {
		return
	}
	cat.loading = reset && cat.page == nil
	cat.list.loading, cat.list.err = true, ""
	gen := cat.gen
	catID := cat.catID
	tab := cat.activeTab
	tabKey := fqFirstNonEmpty(tab, "8")
	haveTabs := len(cat.tabs) > 0
	cachedCats, haveCats := cat.catsByTab[tabKey]
	if haveCats && len(cachedCats) > 0 {
		cat.categories = cachedCats
	} else {
		haveCats = false
	}
	cursor := cat.list.cursor
	filters := make(map[string]string, len(cat.filters))
	for k, v := range cat.filters {
		if v != "" {
			filters[k] = v
		}
	}
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		var fetchedCats []fq.FilterOption
		resetFilters := false
		if reset && !haveCats {
			if list, cerr := svc.CategoryList(ctx, tabKey); cerr == nil && len(list) > 0 {
				fetchedCats = list
			}
		}
		activeCats := cachedCats
		if len(fetchedCats) > 0 {
			activeCats = fetchedCats
		}
		if reset && len(activeCats) > 0 && (catID == "" || !fqHasFilterOption(activeCats, catID)) {
			catID = activeCats[0].Value
			if len(filters) > 0 {
				filters = nil
				resetFilters = true
			}
		}
		var (
			pg  *fq.CategoryPage
			err error
		)
		if reset && !haveTabs && tab == "" && len(filters) == 0 {
			pg, err = svc.Categories(ctx, catID)
		} else {
			pg, err = svc.CategoryLanding(ctx, catID, tab, filters, cursor)
		}
		a.post(func() {
			if a.fq != f || cat.gen != gen {
				return
			}
			cat.loading = false
			cat.list.loading = false
			if len(fetchedCats) > 0 {
				if cat.catsByTab == nil {
					cat.catsByTab = map[string][]fq.FilterOption{}
				}
				cat.catsByTab[tabKey] = fetchedCats
				cat.categories = fetchedCats
			}
			if err != nil {
				if cat.page == nil && len(cat.tabs) == 0 && len(cat.categories) == 0 {
					cat.err = err.Error()
				} else {
					cat.list.err = err.Error()
				}
				return
			}
			cat.loaded = true
			if resolved := fqFirstNonEmpty(pg.CategoryID, catID); resolved != "" {
				cat.catID = resolved
			}
			if resetFilters {
				cat.filters = map[string]string{}
			}
			if len(pg.Tabs) > 0 {
				cat.tabs = pg.Tabs
				if cat.activeTab == "" {
					cat.activeTab = fq.ResolveDefaultCategoryTab(pg.Tabs, pg.DefaultTab)
				}
			}
			if cat.page == nil || len(pg.Filters) > 0 {
				cat.page = pg
			}
			added := cat.list.appendUnique(pg.Items)
			cat.list.loaded = true
			if pg.NextOffset > 0 {
				cat.list.offset = pg.NextOffset
				cat.list.cursor = strconv.Itoa(pg.NextOffset)
			} else {
				cat.list.offset += len(pg.Items)
				cat.list.cursor = strconv.Itoa(cat.list.offset)
			}
			cat.list.hasMore = pg.HasMore && added > 0
		})
	}()
}

func (a *app) fqSelectMallCategory(catID string) {
	f := a.ensureFQ()
	if f.mallCat.catID == catID {
		return
	}
	f.mallCat.catID = catID
	f.mallCat.filters = map[string]string{}
	a.fqLoadMallCategory(true)
}

func (a *app) fqSelectMallCategoryTab(tab string) {
	f := a.ensureFQ()
	cat := f.mallCat
	if cat.activeTab == tab {
		return
	}
	cat.activeTab = tab
	if cached := cat.catsByTab[fqFirstNonEmpty(tab, "8")]; len(cached) > 0 {
		cat.categories = cached
		if !fqHasFilterOption(cached, cat.catID) {
			cat.catID = cached[0].Value
			cat.filters = map[string]string{}
		}
	}
	a.fqLoadMallCategory(true)
}

func (a *app) fqSelectMallCategoryFilter(key, val string, isDefault bool) {
	f := a.ensureFQ()
	if f.mallCat.filters == nil {
		f.mallCat.filters = map[string]string{}
	}
	cur := f.mallCat.filters[key]
	if cur == val || (cur == "" && isDefault) {
		return
	}
	if val == "" {
		delete(f.mallCat.filters, key)
	} else {
		f.mallCat.filters[key] = val
	}
	a.fqLoadMallCategory(true)
}

// --- Ranks (榜单) loaders ---

func (a *app) fqLoadRanks(force bool) {
	f := a.ensureFQ()
	rk := f.rank
	if f.svc == nil {
		rk.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if rk.loading && !force {
		return
	}
	rk.gen++
	gen := rk.gen
	rk.loading, rk.err = true, ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		res, err := svc.Ranks(ctx)
		if err == nil && res != nil && len(res.Boards) == 0 && len(res.Categories) == 0 {
			if cats, cerr := svc.RankGroups(ctx); cerr == nil && len(cats) > 0 {
				res.Categories = cats
				res.SourceName = fq.SourceOHG
			}
		}
		a.post(func() {
			if a.fq != f || rk.gen != gen {
				return
			}
			rk.loading = false
			if err != nil {
				rk.err = err.Error()
				return
			}
			rk.loaded = true
			rk.boards = res.Boards
			if res.SourceName == fq.SourceOHG {
				rk.categories = res.Categories
			} else {
				rk.categories = nil
			}
			rk.ohgLists = map[string]*fqBookList{}
			rk.list = ui.ListState{}
			switch {
			case len(rk.boards) > 0:
				if rk.activeBoard < 0 || rk.activeBoard >= len(rk.boards) {
					rk.activeBoard = 0
				}
				rk.activeCatID = ""
			case len(rk.categories) > 0:
				rk.activeBoard = -1
				rk.activeCatID = rk.categories[0].ID
				a.fqLoadRankCategoryRows(rk.activeCatID, true)
			default:
				rk.activeBoard = 0
				rk.activeCatID = ""
			}
		})
	}()
}

func (a *app) fqSelectRankBoard(idx int) {
	f := a.ensureFQ()
	rk := f.rank
	if idx < 0 || idx >= len(rk.boards) {
		return
	}
	rk.activeBoard = idx
	rk.activeCatID = ""
	rk.list = ui.ListState{}
}

func (a *app) fqSelectRankCategory(catID string) {
	f := a.ensureFQ()
	rk := f.rank
	rk.activeBoard = -1
	rk.activeCatID = catID
	l := rk.ohgLists[catID]
	if l == nil || (!l.loaded && !l.loading) {
		a.fqLoadRankCategoryRows(catID, true)
	}
}

func (a *app) fqLoadRankCategoryRows(catID string, reset bool) {
	f := a.ensureFQ()
	rk := f.rank
	if f.svc == nil || catID == "" {
		return
	}
	l := rk.ohgLists[catID]
	if l == nil {
		l = newFQBookList()
		rk.ohgLists[catID] = l
	}
	if reset {
		l.reset()
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading, l.err = true, ""
	gen, offset, svc := l.gen, l.offset, f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		board, err := svc.RankRows(ctx, catID, offset)
		a.post(func() {
			if a.fq != f || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			added := l.appendUnique(board.Items)
			l.loaded = true
			if board.NextOffset > offset {
				l.offset = board.NextOffset
			} else {
				l.offset = offset + len(board.Items)
			}
			l.hasMore = board.HasMore && added > 0
		})
	}()
}

// --- Search (搜索) ---

func (a *app) fqSearch(raw string) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return
	}
	f := a.ensureFQ()
	*a.fqQuery() = q
	a.fqRecordHubSearch(q)
	f.reloadLocal()
	sourceFilter := ""
	if top := f.top(); top != nil && top.kind == fqPageSearch && top.search != nil {
		sourceFilter = top.search.sourceFilter
		top.title = "搜索：" + q
		top.search.query = q
		top.search.perSourceErrs = nil
		a.fqLoadSearch(top.search, true)
		return
	}
	st := &fqSearchState{
		query:        q,
		sourceFilter: sourceFilter,
		list:         newFQBookList(),
	}
	f.push(&fqPage{kind: fqPageSearch, title: "搜索：" + q, search: st})
	a.fqLoadSearch(st, true)
}

func (a *app) fqSetSearchSource(st *fqSearchState, sourceID string) {
	if st == nil || st.sourceFilter == sourceID {
		return
	}
	st.sourceFilter = sourceID
	st.perSourceErrs = nil
	a.fqLoadSearch(st, true)
}

func (a *app) fqLoadSearch(st *fqSearchState, reset bool) {
	f := a.ensureFQ()
	if st == nil {
		return
	}
	l := st.list
	if f.svc == nil {
		l.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	if reset {
		l.reset()
		st.perSourceErrs = nil
	} else if l.loading || !l.hasMore {
		return
	}
	l.loading, l.err = true, ""
	gen := l.gen
	page := l.page + 1
	q := st.query
	filter := st.sourceFilter
	svc := f.svc

	var targets []struct{ id, name string }
	if filter == "" {
		targets = append(targets, struct{ id, name string }{fq.BuiltinSourceID, "番茄"})
		for _, src := range f.enabledCustomSources() {
			targets = append(targets, struct{ id, name string }{src.ID, fqFirstNonEmpty(src.Name, src.ID)})
		}
	} else {
		targets = append(targets, struct{ id, name string }{filter, f.sourceLabel(filter)})
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		if len(targets) == 1 {
			res, err := svc.SearchSource(ctx, targets[0].id, q, page)
			a.post(func() {
				if a.fq != f || l.gen != gen {
					return
				}
				l.loading = false
				if err != nil {
					l.err = err.Error()
					return
				}
				for i := range res.Items {
					if res.Items[i].SourceID == "" {
						res.Items[i].SourceID = targets[0].id
					}
				}
				added := l.appendUnique(res.Items)
				l.loaded = true
				l.page = page
				l.hasMore = res.HasMore && (added > 0 || len(res.Items) > 0)
			})
			return
		}

		type part struct {
			name string
			res  *fq.SearchResult
			err  error
		}
		parts := make([]part, len(targets))
		var wg sync.WaitGroup
		for i, tgt := range targets {
			wg.Add(1)
			go func(idx int, id, name string) {
				defer wg.Done()
				res, err := svc.SearchSource(ctx, id, q, page)
				if res != nil {
					for j := range res.Items {
						if res.Items[j].SourceID == "" {
							res.Items[j].SourceID = id
						}
					}
				}
				parts[idx] = part{name: name, res: res, err: err}
			}(i, tgt.id, tgt.name)
		}
		wg.Wait()

		a.post(func() {
			if a.fq != f || l.gen != gen {
				return
			}
			l.loading = false
			var merged []fq.BookSummary
			var errs []string
			anyOK, anyMore := false, false
			for _, pt := range parts {
				if pt.err != nil {
					errs = append(errs, pt.name+": "+pt.err.Error())
					continue
				}
				anyOK = true
				if pt.res != nil {
					merged = append(merged, pt.res.Items...)
					if pt.res.HasMore {
						anyMore = true
					}
				}
			}
			if !anyOK && len(errs) > 0 {
				l.err = strings.Join(errs, "；")
				return
			}
			st.perSourceErrs = errs
			added := l.appendUnique(merged)
			l.loaded = true
			l.page = page
			l.hasMore = anyMore && (added > 0 || len(merged) > 0)
		})
	}()
}

// --- Book detail & directory (详情与分卷目录) ---

// fqOpenBookByID switches into MyFanqie if needed and opens the book detail page.
// Exported inside package app so hub_ui.go and hg_ui.go can jump straight to a novel.
func (a *app) fqOpenBookByID(sourceID, bookID, title, cover string) {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return
	}
	if a.mode != modeFanqie {
		a.switchMode(modeFanqie)
	}
	a.fqOpenBook(fq.BookSummary{
		SourceID: fqNormSource(sourceID),
		BookID:   bookID,
		Title:    strings.TrimSpace(title),
		CoverURL: strings.TrimSpace(cover),
	})
}

func (a *app) fqOpenBook(sum fq.BookSummary) {
	f := a.ensureFQ()
	sum.BookID = strings.TrimSpace(sum.BookID)
	if sum.BookID == "" {
		return
	}
	sum.SourceID = fqNormSource(sum.SourceID)
	if top := f.top(); top != nil && top.kind == fqPageDetail && top.detail != nil &&
		top.detail.sourceID == sum.SourceID && top.detail.bookID == sum.BookID {
		return
	}
	d := newFQDetailState(sum)
	title := fqFirstNonEmpty(sum.Title, "书籍详情")
	f.push(&fqPage{kind: fqPageDetail, title: title, detail: d})
	a.fqLoadDetail(d, false)
}

func (a *app) fqLoadDetail(d *fqDetailState, refreshDir bool) {
	f := a.ensureFQ()
	if d == nil {
		return
	}
	if f.svc == nil {
		d.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	d.gen++
	gen := d.gen
	svc := f.svc
	srcID, bookID := d.sourceID, d.bookID

	if d.detail == nil || !refreshDir {
		d.loading = true
		d.err = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
			defer cancel()
			det, err := svc.BookDetail(ctx, srcID, bookID)
			a.post(func() {
				if a.fq != f || d.gen != gen {
					return
				}
				d.loading = false
				if err != nil {
					d.err = err.Error()
					return
				}
				d.detail = det
				if det.Score != "" && fq.NormalizeBookScore(d.summary.Score) == "" {
					d.summary.Score = fq.NormalizeBookScore(det.Score)
				}
				if det.Score != "" && f.svc != nil {
					if _, onShelf := f.shelfLookup(srcID, bookID); onShelf {
						f.reloadLocal()
					}
				}
				if det.Title != "" {
					for _, pg := range f.stack {
						if pg.detail == d {
							pg.title = det.Title
						}
					}
				}
				// Use SSR detail volumes/chapters immediately until Directory returns.
				if d.dir == nil && (len(det.Volumes) > 0 || len(det.Chapters) > 0) {
					d.applyVolumes(det.Volumes, det.Chapters)
				}
			})
		}()
	}

	d.dirLoading = true
	d.dirErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		dir, err := svc.Directory(ctx, srcID, bookID, refreshDir)
		a.post(func() {
			if a.fq != f || d.gen != gen {
				return
			}
			d.dirLoading = false
			if err != nil {
				d.dirErr = err.Error()
				return
			}
			d.dir = dir
			d.applyVolumes(dir.Volumes, dir.Chapters)
			if f.svc != nil {
				f.reloadLocal()
				f.cacheStats = f.svc.CacheStats()
			}
			if top := f.top(); top != nil && top.kind == fqPageReader && f.reader.bookID == bookID && f.reader.sourceID == srcID {
				a.fqProgressEvaluateActive(f)
			}
		})
	}()
}

// --- Shelf & reading progress ---

func (a *app) fqToggleShelf(sum fq.BookSummary, chapterTotal int) {
	f := a.ensureFQ()
	if f.svc == nil || sum.BookID == "" {
		return
	}
	srcID := fqNormSource(sum.SourceID)
	if existing, ok := f.svc.GetShelfItem(srcID, sum.BookID); ok && existing.InShelf {
		a.fqRemoveFromShelf(srcID, sum.BookID)
		return
	}
	_, err := f.svc.AddToShelf(fq.ShelfItem{
		BookID:       sum.BookID,
		SourceID:     srcID,
		Title:        fqFirstNonEmpty(sum.Title, sum.BookID),
		Author:       sum.Author,
		CoverURL:     sum.CoverURL,
		Category:     sum.Category,
		Score:        fq.NormalizeBookScore(sum.Score),
		ChapterTotal: max(chapterTotal, sum.ChapterCount),
		InShelf:      true,
	})
	if err != nil {
		a.toast = "加入书架失败：" + err.Error()
		return
	}
	f.reloadLocal()
	a.toast = "已加入书架"
	a.fqOnLocalShelfAdded(f, srcID, sum.BookID)
}

func (a *app) fqRemoveFromShelf(sourceID, bookID string) {
	f := a.ensureFQ()
	if f.svc == nil || bookID == "" {
		return
	}
	srcID := fqNormSource(sourceID)
	prev, hadPrev := f.svc.GetShelfItem(srcID, bookID)
	if err := f.svc.RemoveFromShelf(srcID, bookID); err != nil {
		a.toast = "移出书架失败：" + err.Error()
		return
	}
	f.reloadLocal()
	a.toast = "已移出书架"
	a.fqOnLocalShelfRemoved(f, srcID, prev, hadPrev)
}

func (a *app) fqStartOrResume(d *fqDetailState) {
	if d == nil {
		return
	}
	f := a.ensureFQ()
	if item, ok := f.shelfLookup(d.sourceID, d.bookID); ok {
		if item.LastItemID != "" {
			// When the book's chapter list is already loaded, skip a stale
			// LastItemID that no longer appears in the directory and fall back
			// to the matching order below.
			if len(d.chapters) == 0 || fqContainsChapterItem(d.chapters, item.LastItemID) {
				a.fqOpenChapter(d.sourceID, d.bookID, item.LastItemID, item.LastOrder)
				return
			}
		}
		if item.LastOrder > 0 && len(d.chapters) > 0 {
			if ch, ord, ok := fqResolveChapterByOrder(d.chapters, item.LastOrder); ok {
				a.fqOpenChapter(d.sourceID, d.bookID, ch.ItemID, ord)
				return
			}
		}
	}
	if len(d.chapters) > 0 {
		ch := d.chapters[0]
		a.fqOpenChapter(d.sourceID, d.bookID, ch.ItemID, fqChapterOrder(ch.Order, ch.RealOrder, 1))
		return
	}
	if d.dirLoading || d.loading {
		a.toast = "目录加载中，请稍候"
		return
	}
	a.toast = "暂无可阅读的章节"
}

func (a *app) fqResumeShelfItem(it fq.ShelfItem) {
	sum := fq.BookSummary{
		BookID:       it.BookID,
		SourceID:     fqNormSource(it.SourceID),
		Title:        it.Title,
		Author:       it.Author,
		CoverURL:     it.CoverURL,
		Category:     it.Category,
		Score:        fq.NormalizeBookScore(it.Score),
		ChapterCount: it.ChapterTotal,
	}
	if it.LastItemID != "" {
		a.fqOpenBook(sum)
		a.fqOpenChapter(sum.SourceID, sum.BookID, it.LastItemID, it.LastOrder)
		return
	}
	a.fqOpenBook(sum)
}

func (a *app) fqRecordReadProgress(sourceID, bookID, itemID, chapterTitle string, order, paraIdx int, scrollOffset float64) {
	a.fqRecordReadProgressOnOpen(sourceID, bookID, itemID, chapterTitle, order, paraIdx, scrollOffset, false)
}

func (a *app) fqRecordReadProgressOnOpen(sourceID, bookID, itemID, chapterTitle string, order, paraIdx int, scrollOffset float64, preserveReopenTime bool) {
	f := a.fq
	if f == nil || f.svc == nil || bookID == "" || itemID == "" {
		return
	}
	srcID := fqNormSource(sourceID)
	item := fq.ShelfItem{
		BookID:         bookID,
		SourceID:       srcID,
		LastItemID:     itemID,
		LastTitle:      chapterTitle,
		LastOrder:      order,
		ParagraphIndex: paraIdx,
		ScrollOffset:   scrollOffset,
	}
	var existing fq.ShelfItem
	var hasExisting bool
	if ex, ok := f.svc.GetShelfItem(srcID, bookID); ok {
		existing = ex
		hasExisting = true
		item.Title = ex.Title
		item.Author = ex.Author
		item.CoverURL = ex.CoverURL
		item.Category = ex.Category
		item.Score = ex.Score
		item.ChapterTotal = ex.ChapterTotal
		item.InShelf = ex.InShelf
		if preserveReopenTime && ex.LastItemID == itemID {
			item.LastReadAt = ex.LastReadAt
			item.LocalReadAt = fq.LocalReadTime(ex)
		}
	}
	if d := f.detailFor(srcID, bookID); d != nil {
		s := d.currentSummary()
		item.Title = fqFirstNonEmpty(s.Title, item.Title)
		item.Author = fqFirstNonEmpty(s.Author, item.Author)
		item.CoverURL = fqFirstNonEmpty(s.CoverURL, item.CoverURL)
		item.Category = fqFirstNonEmpty(s.Category, item.Category)
		item.Score = fqFirstNonEmpty(fq.NormalizeBookScore(s.Score), item.Score)
		if tot := d.chapterTotal(); tot > item.ChapterTotal {
			item.ChapterTotal = tot
		}
	}
	if b, ok := a.pluginBookSummary(srcID, bookID); ok {
		item.Title = fqFirstNonEmpty(item.Title, b.Title)
		item.Author = fqFirstNonEmpty(item.Author, b.Author)
		item.CoverURL = fqFirstNonEmpty(item.CoverURL, b.CoverURL)
	}
	if item.Title == "" && f.reader.chapter != nil {
		item.Title = f.reader.chapter.BookName
		item.Author = fqFirstNonEmpty(item.Author, f.reader.chapter.Author)
	}
	if preserveReopenTime && hasExisting && existing.LastItemID == itemID &&
		existing.LastOrder == item.LastOrder &&
		existing.LastTitle == item.LastTitle &&
		existing.Title == item.Title &&
		existing.ParagraphIndex == item.ParagraphIndex &&
		existing.ScrollOffset == item.ScrollOffset {
		return
	}
	saved, err := f.svc.SetProgress(item)
	if err != nil {
		return
	}
	f.reloadLocal()
	a.fqRecordHubProgress(saved)
}
