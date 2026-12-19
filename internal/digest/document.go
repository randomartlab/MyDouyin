// Package digest defines platform-independent video transcript documents.
package digest

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// VideoRef identifies the exact platform video or Bilibili part being excerpted.
type VideoRef struct {
	Platform string `json:"platform"`
	ID       string `json:"id"`
	PartID   string `json:"partId,omitempty"`
	URL      string `json:"url"`
	Title    string `json:"title"`
}

// Cue preserves source timing and text separately from derived translation.
type Cue struct {
	ID          string `json:"id"`
	StartMs     int64  `json:"startMs"`
	EndMs       int64  `json:"endMs"`
	Original    string `json:"original"`
	Translation string `json:"translation"`
}

type SkippedRange struct {
	StartMs int64 `json:"startMs"`
	EndMs   int64 `json:"endMs"`
}

type ASRCoverage struct {
	Mode      string         `json:"mode"`
	SkippedMs int64          `json:"skippedMs"`
	Skipped   []SkippedRange `json:"skipped"`
}

type Transcript struct {
	Source              string       `json:"source"`
	Language            string       `json:"language"`
	Label               string       `json:"label"`
	Complete            bool         `json:"complete"`
	ProcessedMs         int64        `json:"processedMs"`
	TotalMs             int64        `json:"totalMs"`
	TranslationLanguage string       `json:"translationLanguage"`
	TranslationModel    string       `json:"translationModel"`
	ApproximateTiming   bool         `json:"approximateTiming"`
	ASRCoverage         *ASRCoverage `json:"asrCoverage"`
	Cues                []Cue        `json:"cues"`
}

type SummaryItem struct {
	Text  string `json:"text"`
	CueID string `json:"cueId"`
	Quote string `json:"quote"`
}

type Chapter struct {
	Title      string        `json:"title"`
	StartCueID string        `json:"startCueId"`
	EndCueID   string        `json:"endCueId"`
	Points     []SummaryItem `json:"points"`
}

type Document struct {
	Version    int           `json:"version"`
	Video      VideoRef      `json:"video"`
	AuthorText string        `json:"authorText"`
	Transcript *Transcript   `json:"transcript"`
	Chapters   []Chapter     `json:"chapters"`
	Summary    []SummaryItem `json:"summary"`
}

// NormalizeCues validates, stably orders and assigns deterministic IDs.
func NormalizeCues(in []Cue) []Cue {
	out := make([]Cue, 0, len(in))
	for _, cue := range in {
		cue.Original = strings.TrimSpace(strings.ReplaceAll(cue.Original, "\r\n", "\n"))
		if cue.Original == "" || cue.StartMs < 0 || cue.EndMs <= cue.StartMs {
			continue
		}
		cue.ID = ""
		out = append(out, cue)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartMs < out[j].StartMs })
	write := 0
	for _, cue := range out {
		if write > 0 {
			prev := out[write-1]
			if prev.StartMs == cue.StartMs && prev.EndMs == cue.EndMs && prev.Original == cue.Original {
				continue
			}
		}
		out[write] = cue
		write++
	}
	out = out[:write]
	for i := range out {
		out[i].ID = fmt.Sprintf("c%d", i+1)
	}
	return out
}

// Normalize initializes the stable schema defaults without exposing host state.
func (d Document) Normalize() Document {
	d.Version = 1
	if d.Chapters == nil {
		d.Chapters = []Chapter{}
	}
	if d.Summary == nil {
		d.Summary = []SummaryItem{}
	}
	if d.Transcript != nil {
		copy := *d.Transcript
		copy.Cues = NormalizeCues(copy.Cues)
		if copy.ASRCoverage != nil {
			coverage := *copy.ASRCoverage
			coverage.Skipped = append([]SkippedRange(nil), coverage.Skipped...)
			copy.ASRCoverage = &coverage
		}
		if copy.Language == "" {
			copy.Language = "und"
		}
		d.Transcript = &copy
	}
	return d
}

// Export serializes the complete document as JSON, plain text or Markdown.
func Export(doc Document, format string) ([]byte, error) {
	doc = doc.Normalize()
	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "json":
		b, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(b, '\n'), nil
	case "txt", "md", "markdown":
		return []byte(exportText(doc, format == "md" || format == "markdown")), nil
	default:
		return nil, fmt.Errorf("unsupported video digest format %q", format)
	}
}

func exportText(doc Document, markdown bool) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	if markdown {
		line("# " + escapeMarkdown(firstNonEmpty(doc.Video.Title, doc.Video.ID)))
	} else {
		line(firstNonEmpty(doc.Video.Title, doc.Video.ID))
	}
	if markdown && doc.Video.URL != "" {
		line("视频链接：<" + doc.Video.URL + ">")
	} else {
		line("视频链接：" + doc.Video.URL)
	}
	if doc.Transcript != nil {
		t := doc.Transcript
		label, language := t.Label, firstNonEmpty(t.Language, "und")
		if markdown {
			label, language = escapeMarkdown(label), escapeMarkdown(language)
		}
		line(fmt.Sprintf("字幕来源：%s；语言：%s；完整：%t", label, language, t.Complete))
		if !t.Complete {
			line(fmt.Sprintf("部分转写：已处理 %s / %s", formatMillis(t.ProcessedMs), formatMillis(t.TotalMs)))
		}
		if t.ApproximateTiming {
			line("时间为近似定位")
		}
		if markdown {
			line("## 字幕")
		} else {
			line("字幕")
		}
		translated := slices.ContainsFunc(t.Cues, func(c Cue) bool { return c.Translation != "" })
		for _, cue := range t.Cues {
			text := fmt.Sprintf("[%s] %s", formatMillis(cue.StartMs), cue.Original)
			if markdown {
				text = escapeMarkdown(text)
			}
			line(text)
			if translated {
				translation := cue.Translation
				if translation == "" {
					translation = "未翻译"
				}
				if markdown {
					translation = escapeMarkdown(translation)
				}
				line("译：" + translation)
			}
		}
	}
	if doc.AuthorText != "" {
		if markdown {
			line("## 作者文案")
		} else {
			line("作者文案")
		}
		if markdown {
			line(escapeMarkdown(doc.AuthorText))
		} else {
			line(doc.AuthorText)
		}
	}
	if len(doc.Chapters) > 0 || len(doc.Summary) > 0 {
		if markdown {
			line("## AI 整理")
		} else {
			line("AI 整理")
		}
		for _, chapter := range doc.Chapters {
			rangeText := chapterRange(chapter, doc.Transcript)
			if markdown {
				line("### " + escapeMarkdown(chapter.Title) + rangeText)
			} else {
				line(chapter.Title + rangeText)
			}
			for _, point := range chapter.Points {
				writeSummaryLine(&b, point, doc.Transcript, markdown)
			}
		}
		for _, point := range doc.Summary {
			writeSummaryLine(&b, point, doc.Transcript, markdown)
		}
	}
	return b.String()
}

func chapterRange(chapter Chapter, transcript *Transcript) string {
	if transcript == nil || chapter.StartCueID == "" || chapter.EndCueID == "" {
		return ""
	}
	var start, end int64
	foundStart, foundEnd := false, false
	for _, cue := range transcript.Cues {
		if cue.ID == chapter.StartCueID {
			start, foundStart = cue.StartMs, true
		}
		if cue.ID == chapter.EndCueID {
			end, foundEnd = cue.EndMs, true
		}
	}
	if !foundStart || !foundEnd {
		return ""
	}
	return fmt.Sprintf("（%s–%s）", formatMillis(start), formatMillis(end))
}

func writeSummaryLine(b *strings.Builder, point SummaryItem, transcript *Transcript, markdown bool) {
	text := point.Text
	if markdown {
		text = escapeMarkdown(text)
	}
	b.WriteString("- ")
	b.WriteString(text)
	b.WriteByte('\n')
	if point.Quote != "" {
		quote := point.Quote
		if markdown {
			quote = escapeMarkdown(quote)
		}
		b.WriteString("  证据：")
		b.WriteString(quote)
		if transcript != nil {
			for _, cue := range transcript.Cues {
				if cue.ID == point.CueID {
					fmt.Fprintf(b, "（%s）", formatMillis(cue.StartMs))
					break
				}
			}
		}
		b.WriteByte('\n')
	}
}

func formatMillis(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / 3_600_000
	m := ms / 60_000 % 60
	s := ms / 1000 % 60
	millis := ms % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, millis)
}

func escapeMarkdown(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' {
			b.WriteString("&#10;")
			continue
		}
		if r == '\r' {
			b.WriteString("&#13;")
			continue
		}
		if strings.ContainsRune("\\`*_{}[]<>()#+-.!>&", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return "未命名视频"
}

// CueFromTimes adapts platform timings without changing their media timestamps.
func CueFromTimes(start, end time.Duration, text string) Cue {
	return Cue{StartMs: start.Milliseconds(), EndMs: end.Milliseconds(), Original: text}
}
