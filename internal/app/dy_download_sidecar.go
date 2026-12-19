package app

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	danmakuFormatBoth = "both" // default: save both .ass and .xml
	danmakuFormatASS  = "ass"  // save only .ass
	danmakuFormatXML  = "xml"  // save only .xml
)

// normalizeDanmakuFormat maps persisted/empty values to a canonical danmaku
// export format ("both", "ass", or "xml").
func normalizeDanmakuFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case danmakuFormatASS:
		return danmakuFormatASS
	case danmakuFormatXML:
		return danmakuFormatXML
	default:
		return danmakuFormatBoth
	}
}

// downloadSidecarOpts captures the user's media-library sidecar preferences
// when a download job starts so concurrent toggles cannot mid-flight mix states.
type downloadSidecarOpts struct {
	SaveCover      bool
	SaveDanmakuSub bool
	SaveSubs       bool   // 下载视频时同步下载可用字幕: subtitles without the danmaku (#921)
	DanmakuFormat  string // "", "both", "ass", or "xml"
}

// danmakuASSOpts configures canvas resolution and typography when generating a
// SubStation Alpha v4+ (.ass) danmaku sidecar.
type danmakuASSOpts struct {
	Vertical bool
	PlayResX int
	PlayResY int
	FontSize int
}

// danmakuXMLEntry is one timed bullet comment written to a standard Bilibili /
// DanmakuFactory / Bili23 compatible XML sidecar (<basename>.xml).
type danmakuXMLEntry struct {
	At    time.Duration
	Mode  int
	Color uint32
	CTime int64
	ID    string
	Text  string
}

// subtitleSRTCue is one timed subtitle entry written to a standard SubRip
// sidecar (<basename>.<lang>.srt).
type subtitleSRTCue struct {
	From time.Duration
	To   time.Duration
	Text string
}

// videoSidecarBase strips the video extension from videoDst so sidecars sit
// beside the video with matching basename (e.g. foo.mp4 -> foo).
func videoSidecarBase(videoDst string) string {
	ext := filepath.Ext(videoDst)
	if ext == "" {
		return videoDst
	}
	return strings.TrimSuffix(videoDst, ext)
}

// sanitizeLangCode normalizes a subtitle language tag into a safe filename
// component (e.g. "zh-CN", "ai-zh", "en"; fallback "sub").
func sanitizeLangCode(lang string) string {
	lang = strings.TrimSpace(lang)
	var b strings.Builder
	for _, r := range lang {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.' || r == '/':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "sub"
	}
	return out
}

// writeSidecarAtomic writes data to dst via dst.part and renames atomically,
// never leaving a partial file on error.
func writeSidecarAtomic(dst string, data []byte) (err error) {
	if dst == "" || len(data) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(part)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(part, dst)
}

// saveCoverSidecar fetches coverURL and writes it atomically to dst if dst
// does not already exist. Best-effort: failures are logged and never fail the
// parent video download.
func saveCoverSidecar(ctx context.Context, dst, coverURL string, fetch func(context.Context, string) ([]byte, error)) {
	coverURL = strings.TrimSpace(coverURL)
	if dst == "" || coverURL == "" || fetch == nil {
		return
	}
	if onDiskFile(dst) {
		return
	}
	if ctx.Err() != nil {
		return
	}
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, err := fetch(fctx, coverURL)
	if err != nil {
		log.Printf("download: cover fetch %s: %v", coverURL, err)
		return
	}
	if len(data) == 0 {
		return
	}
	if err := writeSidecarAtomic(dst, data); err != nil {
		log.Printf("download: cover write %s: %v", dst, err)
	}
}

// sanitizeXMLText strips characters forbidden in XML 1.0 so players and tools
// like DanmakuFactory / Bili23 / DanDanPlay always parse the XML cleanly.
func sanitizeXMLText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

// formatDanmakuXML renders entries into standard Bilibili XML danmaku format.
// Returns nil when entries contains no non-empty danmaku text.
func formatDanmakuXML(chatID int64, entries []danmakuXMLEntry) []byte {
	valid := make([]danmakuXMLEntry, 0, len(entries))
	for _, e := range entries {
		text := strings.TrimSpace(sanitizeXMLText(e.Text))
		if text == "" {
			continue
		}
		e.Text = text
		valid = append(valid, e)
	}
	if len(valid) == 0 {
		return nil
	}
	sort.SliceStable(valid, func(i, j int) bool {
		return valid[i].At < valid[j].At
	})
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	buf.WriteString("\n<i>\n")
	buf.WriteString("<chatserver>chat.bilibili.com</chatserver>\n")
	fmt.Fprintf(&buf, "<chatid>%d</chatid>\n", chatID)
	buf.WriteString("<mission>0</mission>\n")
	fmt.Fprintf(&buf, "<maxlimit>%d</maxlimit>\n", max(1000, len(valid)))
	buf.WriteString("<state>0</state>\n")
	buf.WriteString("<real_name>0</real_name>\n")
	buf.WriteString("<source>k-v</source>\n")
	for i, e := range valid {
		sec := max(0.0, e.At.Seconds())
		mode := e.Mode
		if mode <= 0 {
			mode = 1
		}
		color := e.Color
		if color == 0 {
			color = 0xFFFFFF
		}
		dmid := sanitizeLangCode(e.ID)
		if strings.TrimSpace(e.ID) == "" {
			dmid = strconv.Itoa(i + 1)
		}
		fmt.Fprintf(&buf, `<d p="%.3f,%d,25,%d,%d,0,0,%s">`, sec, mode, color, max(int64(0), e.CTime), dmid)
		_ = xml.EscapeText(&buf, []byte(e.Text))
		buf.WriteString("</d>\n")
	}
	buf.WriteString("</i>\n")
	return buf.Bytes()
}

// writeDanmakuXMLSidecar writes <basename>.xml next to videoDst. Best-effort.
func writeDanmakuXMLSidecar(videoDst string, chatID int64, entries []danmakuXMLEntry) {
	data := formatDanmakuXML(chatID, entries)
	if len(data) == 0 {
		return
	}
	xmlDst := videoSidecarBase(videoDst) + ".xml"
	if err := writeSidecarAtomic(xmlDst, data); err != nil {
		log.Printf("download: danmaku xml write %s: %v", xmlDst, err)
	}
}

// writeDanmakuASSSidecar writes <basename>.ass next to videoDst. Best-effort.
func writeDanmakuASSSidecar(videoDst string, entries []danmakuXMLEntry, opts danmakuASSOpts) {
	data := formatDanmakuASS(entries, opts)
	if len(data) == 0 {
		return
	}
	assDst := videoSidecarBase(videoDst) + ".ass"
	if err := writeSidecarAtomic(assDst, data); err != nil {
		log.Printf("download: danmaku ass write %s: %v", assDst, err)
	}
}

// writeDanmakuSidecars writes danmaku sidecar(s) beside videoDst according to
// the user's configured format ("both", "ass", or "xml"). Best-effort.
func writeDanmakuSidecars(videoDst string, chatID int64, entries []danmakuXMLEntry, format string, vertical bool) {
	if videoDst == "" || len(entries) == 0 {
		return
	}
	mode := normalizeDanmakuFormat(format)
	if mode == danmakuFormatBoth || mode == danmakuFormatXML {
		writeDanmakuXMLSidecar(videoDst, chatID, entries)
	}
	if mode == danmakuFormatBoth || mode == danmakuFormatASS {
		writeDanmakuASSSidecar(videoDst, entries, danmakuASSOpts{Vertical: vertical})
	}
}

// formatASSTimestamp formats d as standard ASS H:MM:SS.cc rounded to the
// nearest centisecond.
func formatASSTimestamp(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	cs := (d + 5*time.Millisecond) / (10 * time.Millisecond)
	h := cs / 360000
	cs %= 360000
	m := cs / 6000
	cs %= 6000
	s := cs / 100
	cs %= 100
	return fmt.Sprintf("%d:%02d:%02d.%02d", h, m, s, cs)
}

// formatASSColor converts a 0xRRGGBB color into an ASS BGR override value
// (&HBBGGRR&). Default white (0 or 0xFFFFFF) returns "" so Dialogue lines stay
// compact and inherit the Default style PrimaryColour.
func formatASSColor(rgb uint32) string {
	rgb &= 0xFFFFFF
	if rgb == 0 || rgb == 0xFFFFFF {
		return ""
	}
	r := (rgb >> 16) & 0xFF
	g := (rgb >> 8) & 0xFF
	b := rgb & 0xFF
	return fmt.Sprintf("&H%02X%02X%02X&", b, g, r)
}

// escapeASSText strips control characters, neutralizes ASS override/escape
// tokens ({, }, \), and converts literal line breaks into ASS \N breaks.
func escapeASSText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7F:
			continue
		case r == '{':
			b.WriteRune('｛')
		case r == '}':
			b.WriteRune('｝')
		case r == '\\':
			b.WriteRune('＼')
		default:
			b.WriteRune(r)
		}
	}
	trimmed := strings.TrimSpace(b.String())
	if trimmed == "" {
		return ""
	}
	return strings.ReplaceAll(trimmed, "\n", `\N`)
}

// estimateDanmakuWidth estimates the rendered pixel width of a danmaku string
// at fontSize (CJK/non-ASCII ~1.0x, ASCII ~0.55x).
func estimateDanmakuWidth(escaped string, fontSize int) float64 {
	if fontSize <= 0 {
		fontSize = 40
	}
	maxW := 0.0
	for _, line := range strings.Split(escaped, `\N`) {
		w := 0.0
		for _, r := range line {
			if r < 0x80 {
				w += float64(fontSize) * 0.55
			} else {
				w += float64(fontSize)
			}
		}
		if w > maxW {
			maxW = w
		}
	}
	if maxW < float64(fontSize) {
		return float64(fontSize)
	}
	return maxW
}

type assScrollLane struct {
	used  bool
	start float64
	end   float64
	width float64
	speed float64
}

// formatDanmakuASS renders danmaku entries as a SubStation Alpha v4+ (.ass)
// script compatible with MPV, PotPlayer, VLC, IINA, Kodi, Jellyfin, Emby, and
// Plex. Returns nil when entries contains no non-empty danmaku text.
func formatDanmakuASS(entries []danmakuXMLEntry, opts ...danmakuASSOpts) []byte {
	var cfg danmakuASSOpts
	if len(opts) > 0 {
		cfg = opts[0]
	}
	playResX, playResY := cfg.PlayResX, cfg.PlayResY
	if playResX <= 0 || playResY <= 0 {
		if cfg.Vertical {
			playResX, playResY = 1080, 1920
		} else {
			playResX, playResY = 1920, 1080
		}
	}
	fontSize := cfg.FontSize
	if fontSize <= 0 {
		fontSize = 40
	}

	type prepared struct {
		at    time.Duration
		mode  int
		color uint32
		text  string
	}
	valid := make([]prepared, 0, len(entries))
	for _, e := range entries {
		escaped := escapeASSText(e.Text)
		if escaped == "" {
			continue
		}
		at := e.At
		if at < 0 {
			at = 0
		}
		mode := e.Mode
		if mode <= 0 {
			mode = 1
		}
		valid = append(valid, prepared{
			at:    at,
			mode:  mode,
			color: e.Color,
			text:  escaped,
		})
	}
	if len(valid) == 0 {
		return nil
	}
	sort.SliceStable(valid, func(i, j int) bool {
		return valid[i].at < valid[j].at
	})

	lineHeight := fontSize + 8
	topMargin := 12
	bottomMargin := 16
	hGap := 24.0
	scrollDur := 9 * time.Second
	if playResX < playResY {
		scrollDur = 8 * time.Second
	}
	pinDur := 4500 * time.Millisecond

	scrollLaneCount := max(1, (int(float64(playResY)*0.78)-topMargin)/lineHeight)
	topLaneCount := max(1, (playResY/2-topMargin)/lineHeight)
	bottomLaneCount := max(1, (int(float64(playResY)*0.40)-bottomMargin)/lineHeight)

	scrollLanes := make([]assScrollLane, scrollLaneCount)
	topLanes := make([]time.Duration, topLaneCount)
	bottomLanes := make([]time.Duration, bottomLaneCount)

	var buf bytes.Buffer
	buf.WriteString("[Script Info]\n")
	buf.WriteString("ScriptType: v4.00+\n")
	fmt.Fprintf(&buf, "PlayResX: %d\n", playResX)
	fmt.Fprintf(&buf, "PlayResY: %d\n", playResY)
	buf.WriteString("ScaledBorderAndShadow: yes\n")
	buf.WriteString("WrapStyle: 2\n")
	buf.WriteString("Collisions: Normal\n\n")

	buf.WriteString("[V4+ Styles]\n")
	buf.WriteString("Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&buf, "Style: Default,Microsoft YaHei,%d,&H33FFFFFF,&H33FFFFFF,&H33000000,&H66000000,-1,0,0,0,100,100,0,0,1,2,1,7,0,0,0,1\n\n", fontSize)

	buf.WriteString("[Events]\n")
	buf.WriteString("Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")

	centerX := playResX / 2
	scrollDurSec := scrollDur.Seconds()

	for _, e := range valid {
		colorTag := ""
		if bgr := formatASSColor(e.color); bgr != "" {
			colorTag = `\c` + bgr
		}

		switch e.mode {
		case 5: // Top-pinned
			lane := pickPinLane(topLanes, e.at)
			topLanes[lane] = e.at + pinDur
			y := topMargin + lane*lineHeight
			fmt.Fprintf(&buf, "Dialogue: 1,%s,%s,Default,,0,0,0,,{\\an8\\pos(%d,%d)%s}%s\n",
				formatASSTimestamp(e.at),
				formatASSTimestamp(e.at+pinDur),
				centerX, y, colorTag, e.text)

		case 4: // Bottom-pinned
			lane := pickPinLane(bottomLanes, e.at)
			bottomLanes[lane] = e.at + pinDur
			y := playResY - bottomMargin - lane*lineHeight
			fmt.Fprintf(&buf, "Dialogue: 1,%s,%s,Default,,0,0,0,,{\\an2\\pos(%d,%d)%s}%s\n",
				formatASSTimestamp(e.at),
				formatASSTimestamp(e.at+pinDur),
				centerX, y, colorTag, e.text)

		default: // Scrolling right-to-left (modes 1, 2, 3, etc.)
			w := estimateDanmakuWidth(e.text, fontSize)
			tStart := e.at.Seconds()
			speed := (float64(playResX) + w) / scrollDurSec
			lane := pickScrollLane(scrollLanes, tStart, speed, float64(playResX), hGap)
			scrollLanes[lane] = assScrollLane{
				used:  true,
				start: tStart,
				end:   tStart + scrollDurSec,
				width: w,
				speed: speed,
			}
			y := topMargin + lane*lineHeight
			endX := -int(math.Ceil(w))
			fmt.Fprintf(&buf, "Dialogue: 0,%s,%s,Default,,0,0,0,,{\\move(%d,%d,%d,%d)%s}%s\n",
				formatASSTimestamp(e.at),
				formatASSTimestamp(e.at+scrollDur),
				playResX, y, endX, y, colorTag, e.text)
		}
	}

	return buf.Bytes()
}

func pickPinLane(lanes []time.Duration, at time.Duration) int {
	best := 0
	for i, freeAt := range lanes {
		if freeAt <= at {
			return i
		}
		if freeAt < lanes[best] {
			best = i
		}
	}
	return best
}

func pickScrollLane(lanes []assScrollLane, tStart, speed, screenW, gap float64) int {
	best := 0
	bestSafeAt := math.Inf(1)
	for i, l := range lanes {
		if !l.used || tStart >= l.end {
			return i
		}
		entryFreeAt := l.start + (l.width+gap)/l.speed
		catchupFreeAt := l.end - (screenW-gap)/speed
		safeAt := max(entryFreeAt, catchupFreeAt)
		if tStart >= safeAt {
			return i
		}
		if safeAt < bestSafeAt {
			bestSafeAt = safeAt
			best = i
		}
	}
	return best
}

func formatSRTTimestamp(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	ms := d.Milliseconds()
	h := ms / 3_600_000
	ms %= 3_600_000
	m := ms / 60_000
	ms %= 60_000
	s := ms / 1_000
	ms %= 1_000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

// formatSRT formats subtitle cues as standard SubRip (.srt).
// Returns nil if cues contains no non-empty entries.
func formatSRT(cues []subtitleSRTCue) []byte {
	valid := make([]subtitleSRTCue, 0, len(cues))
	for _, c := range cues {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		if c.To < c.From {
			c.To = c.From
		}
		c.Text = text
		valid = append(valid, c)
	}
	if len(valid) == 0 {
		return nil
	}
	sort.SliceStable(valid, func(i, j int) bool {
		return valid[i].From < valid[j].From
	})
	var buf bytes.Buffer
	for i, c := range valid {
		fmt.Fprintf(&buf, "%d\n%s --> %s\n%s\n\n", i+1, formatSRTTimestamp(c.From), formatSRTTimestamp(c.To), c.Text)
	}
	return buf.Bytes()
}

// writeSRTSidecar writes <basename>.<lang>.srt next to videoDst. Best-effort.
func writeSRTSidecar(videoDst, lang string, cues []subtitleSRTCue) {
	data := formatSRT(cues)
	if len(data) == 0 {
		return
	}
	srtDst := videoSidecarBase(videoDst) + "." + sanitizeLangCode(lang) + ".srt"
	if err := writeSidecarAtomic(srtDst, data); err != nil {
		log.Printf("download: subtitle srt write %s: %v", srtDst, err)
	}
}

// parseWebVTTToSRT parses WebVTT caption payloads (such as TikTok subtitle
// tracks) into SubRip (.srt) cues.
func parseWebVTTToSRT(raw []byte) []subtitleSRTCue {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimPrefix(text, "\uFEFF")
	lines := strings.Split(text, "\n")
	var cues []subtitleSRTCue
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.Contains(line, "-->") {
			continue
		}
		left, right, ok := strings.Cut(line, "-->")
		if !ok {
			continue
		}
		from, ok1 := parseVTTTimestamp(strings.TrimSpace(left))
		rightFields := strings.Fields(strings.TrimSpace(right))
		if len(rightFields) == 0 {
			continue
		}
		to, ok2 := parseVTTTimestamp(rightFields[0])
		if !ok1 || !ok2 {
			continue
		}
		var body []string
		for i+1 < len(lines) {
			next := strings.TrimSpace(lines[i+1])
			if next == "" {
				break
			}
			i++
			body = append(body, next)
		}
		if len(body) > 0 {
			cues = append(cues, subtitleSRTCue{
				From: from,
				To:   to,
				Text: strings.Join(body, "\n"),
			})
		}
	}
	return cues
}

func parseVTTTimestamp(s string) (time.Duration, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var h, m int
	var secStr string
	if len(parts) == 3 {
		var err1, err2 error
		h, err1 = strconv.Atoi(parts[0])
		m, err2 = strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			return 0, false
		}
		secStr = parts[2]
	} else {
		var err error
		m, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		secStr = parts[1]
	}
	secF, err := strconv.ParseFloat(secStr, 64)
	if err != nil || secF < 0 || h < 0 || m < 0 {
		return 0, false
	}
	total := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(secF*float64(time.Second))
	return total, true
}

// localSubtitleSidecar is one parsed local .srt subtitle track sitting next to
// a downloaded video file (#479).
type localSubtitleSidecar struct {
	Lang  string
	Label string
	Path  string
	Cues  []subtitleSRTCue
}

// parseDanmakuXML parses a Bilibili-compatible XML danmaku sidecar (<d p="...">text</d>)
// into sorted danmakuXMLEntry items (#479).
func parseDanmakuXML(raw []byte) []danmakuXMLEntry {
	type xmlEntry struct {
		P    string `xml:"p,attr"`
		Text string `xml:",chardata"`
	}
	type xmlDoc struct {
		Entries []xmlEntry `xml:"d"`
	}
	var doc xmlDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := make([]danmakuXMLEntry, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		text := strings.TrimSpace(e.Text)
		if text == "" {
			continue
		}
		parts := strings.Split(e.P, ",")
		if len(parts) < 4 {
			continue
		}
		sec, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil || sec < 0 {
			continue
		}
		mode, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		if mode <= 0 {
			mode = 1
		}
		colorU64, _ := strconv.ParseUint(strings.TrimSpace(parts[3]), 10, 32)
		color := uint32(colorU64)
		if color == 0 {
			color = 0xFFFFFF
		}
		var ctime int64
		if len(parts) >= 5 {
			ctime, _ = strconv.ParseInt(strings.TrimSpace(parts[4]), 10, 64)
		}
		var id string
		if len(parts) >= 8 {
			id = strings.TrimSpace(parts[7])
		}
		out = append(out, danmakuXMLEntry{
			At:    time.Duration(sec * float64(time.Second)),
			Mode:  mode,
			Color: color,
			CTime: ctime,
			ID:    id,
			Text:  text,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].At < out[j].At
	})
	return out
}

// parseASSTimestamp parses an ASS timestamp (H:MM:SS.cc) into a time.Duration.
func parseASSTimestamp(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || sec < 0 {
		return 0, false
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(math.Round(sec*float64(time.Second))), true
}

// parseASSColorTag extracts a 0xRRGGBB color from ASS override tags containing
// \c&HBBGGRR& or \1c&H(AA)BBGGRR&.
func parseASSColorTag(tags string) (uint32, bool) {
	for i := 0; i < len(tags); i++ {
		if tags[i] != '\\' {
			continue
		}
		rest := tags[i+1:]
		if len(rest) >= 3 && (rest[0] == 'c' || rest[0] == 'C') && rest[1] == '&' && (rest[2] == 'H' || rest[2] == 'h') {
			rest = rest[3:]
		} else if len(rest) >= 4 && rest[0] == '1' && (rest[1] == 'c' || rest[1] == 'C') && rest[2] == '&' && (rest[3] == 'H' || rest[3] == 'h') {
			rest = rest[4:]
		} else {
			continue
		}
		end := 0
		for end < len(rest) && isHexDigit(rest[end]) {
			end++
		}
		if end == 0 {
			continue
		}
		v, err := strconv.ParseUint(rest[:end], 16, 32)
		if err != nil {
			continue
		}
		bgr := uint32(v) & 0xFFFFFF
		b := (bgr >> 16) & 0xFF
		g := (bgr >> 8) & 0xFF
		r := bgr & 0xFF
		return (r << 16) | (g << 8) | b, true
	}
	return 0, false
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// parseDanmakuASS parses SubStation Alpha v4+ (.ass) Dialogue lines back into
// sorted danmakuXMLEntry items so MyDouyin's offline player works even when
// only .ass danmaku sidecars are saved (#473, #479).
func parseDanmakuASS(raw []byte) []danmakuXMLEntry {
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []danmakuXMLEntry
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Dialogue:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "Dialogue:"))
		fields := strings.SplitN(rest, ",", 10)
		if len(fields) < 10 {
			continue
		}
		start, ok := parseASSTimestamp(fields[1])
		if !ok {
			continue
		}
		rawText := fields[9]
		mode := 1
		color := uint32(0xFFFFFF)
		var clean strings.Builder
		clean.Grow(len(rawText))
		for i := 0; i < len(rawText); {
			if rawText[i] == '{' {
				if end := strings.IndexByte(rawText[i+1:], '}'); end >= 0 {
					tags := rawText[i+1 : i+1+end]
					if strings.Contains(tags, `\an8`) {
						mode = 5
					} else if strings.Contains(tags, `\an2`) {
						mode = 4
					}
					if parsedColor, ok := parseASSColorTag(tags); ok {
						color = parsedColor
					}
					i += end + 2
					continue
				}
			}
			clean.WriteByte(rawText[i])
			i++
		}
		body := clean.String()
		body = strings.ReplaceAll(body, `\N`, "\n")
		body = strings.ReplaceAll(body, `\n`, "\n")
		body = strings.ReplaceAll(body, `\h`, " ")
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		out = append(out, danmakuXMLEntry{
			At:    start,
			Mode:  mode,
			Color: color,
			ID:    strconv.Itoa(len(out) + 1),
			Text:  body,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].At < out[j].At
	})
	return out
}

// loadLocalDanmakuSidecar reads and parses <basename>.xml beside videoDst, or
// falls back to <basename>.ass when .xml is absent.
func loadLocalDanmakuSidecar(videoDst string) []danmakuXMLEntry {
	if videoDst == "" {
		return nil
	}
	base := videoSidecarBase(videoDst)
	if raw, err := os.ReadFile(base + ".xml"); err == nil && len(raw) > 0 {
		if entries := parseDanmakuXML(raw); len(entries) > 0 {
			return entries
		}
	}
	if raw, err := os.ReadFile(base + ".ass"); err == nil && len(raw) > 0 {
		if entries := parseDanmakuASS(raw); len(entries) > 0 {
			return entries
		}
	}
	return nil
}

// looksLikeDanmakuXML performs a fast structural check so unrelated XML files
// (e.g. NFO/media-server metadata) are never misidentified as danmaku.
func looksLikeDanmakuXML(raw []byte) bool {
	return bytes.Contains(raw, []byte("<i")) && bytes.Contains(raw, []byte("<d "))
}

// convertDirDanmakuXMLToASS walks rootDir and converts each Bilibili danmaku
// .xml file into an adjacent .ass file when the .ass does not already exist
// (or is empty). Unrelated .xml files are left untouched.
func convertDirDanmakuXMLToASS(rootDir string) (converted int, skipped int, err error) {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return 0, 0, nil
	}
	if _, statErr := os.Stat(rootDir); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, statErr
	}
	var firstErr error
	walkErr := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if firstErr == nil {
				firstErr = werr
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".xml") {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			if firstErr == nil {
				firstErr = rerr
			}
			return nil
		}
		if !looksLikeDanmakuXML(raw) {
			return nil
		}
		entries := parseDanmakuXML(raw)
		if len(entries) == 0 {
			return nil
		}
		assPath := videoSidecarBase(path) + ".ass"
		if info, serr := os.Stat(assPath); serr == nil && !info.IsDir() && info.Size() > 0 {
			skipped++
			return nil
		}
		assData := formatDanmakuASS(entries)
		if len(assData) == 0 {
			skipped++
			return nil
		}
		if werr := writeSidecarAtomic(assPath, assData); werr != nil {
			if firstErr == nil {
				firstErr = werr
			}
			return nil
		}
		converted++
		return nil
	})
	if walkErr != nil && firstErr == nil {
		firstErr = walkErr
	}
	return converted, skipped, firstErr
}

// loadLocalSubtitleSidecars discovers and parses <basename>.*.srt and
// <basename>.srt sidecar files sitting beside videoDst (#479).
func loadLocalSubtitleSidecars(videoDst string) []localSubtitleSidecar {
	if videoDst == "" {
		return nil
	}
	base := videoSidecarBase(videoDst)
	dir := filepath.Dir(base)
	prefix := filepath.Base(base)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []localSubtitleSidecar
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".srt") {
			continue
		}
		stem := name[:len(name)-4]
		lang := ""
		switch {
		case stem == prefix:
			lang = "sub"
		case strings.HasPrefix(stem, prefix+"."):
			lang = strings.TrimSpace(strings.TrimPrefix(stem, prefix+"."))
		default:
			continue
		}
		fullPath := filepath.Join(dir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil || len(raw) == 0 {
			continue
		}
		cues := parseWebVTTToSRT(raw)
		if len(cues) == 0 {
			continue
		}
		label := lang
		if label == "" || label == "sub" {
			label = "本地字幕"
		}
		out = append(out, localSubtitleSidecar{
			Lang:  lang,
			Label: label,
			Path:  fullPath,
			Cues:  cues,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		zi := strings.Contains(strings.ToLower(out[i].Lang), "zh")
		zj := strings.Contains(strings.ToLower(out[j].Lang), "zh")
		if zi != zj {
			return zi
		}
		return out[i].Lang < out[j].Lang
	})
	return out
}
