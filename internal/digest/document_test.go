package digest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNormalizeCuesOrdersDeduplicatesAndAssignsStableIDs(t *testing.T) {
	cues := NormalizeCues([]Cue{
		CueFromTimes(2*time.Second, 3*time.Second, "second"),
		CueFromTimes(1250*time.Millisecond, 2*time.Second, " first\nline "),
		CueFromTimes(1250*time.Millisecond, 2*time.Second, " first\nline "),
		CueFromTimes(1250*time.Millisecond, 2500*time.Millisecond, "interleaved"),
		CueFromTimes(-time.Second, 0, "invalid"),
		CueFromTimes(3*time.Second, 3*time.Second, "invalid interval"),
	})
	if len(cues) != 3 || cues[0].ID != "c1" || cues[0].StartMs != 1250 || cues[0].Original != "first\nline" || cues[1].Original != "interleaved" || cues[2].ID != "c3" {
		t.Fatalf("unexpected normalized cues: %#v", cues)
	}
}

func TestExportKeepsProvenanceAndEscapesMarkdown(t *testing.T) {
	doc := Document{
		Video:      VideoRef{Platform: "douyin", ID: "v1", URL: "https://example.test/video/v1?x=1", Title: "Title *\n# injected"},
		AuthorText: "Author [text]\n<img src=x>",
		Transcript: &Transcript{Source: "platform", Language: "zh", Label: "中文*", Complete: true, Cues: []Cue{{ID: "c1", StartMs: 1250, EndMs: 2700, Original: "原句 *", Translation: "译文"}, {ID: "c2", StartMs: 3000, EndMs: 4000, Original: "第二句"}}},
		Chapters:   []Chapter{{Title: "一章", StartCueID: "c1", EndCueID: "c2", Points: []SummaryItem{{Text: "要点", CueID: "c1", Quote: "原句 *"}}}},
		Summary:    []SummaryItem{{Text: "摘要", CueID: "c2"}},
	}
	md, err := Export(doc, "md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Title \\*&#10;\\# injected", "视频链接：<https://example.test/video/v1?x=1>", "中文\\*", "Author \\[text\\]&#10;\\<img src=x\\>", "原句 \\*", "译：未翻译", "证据：原句 \\*（00:00:01.250）"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	jsonBytes, err := Export(doc, "json")
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Document
	if err := json.Unmarshal(jsonBytes, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.Transcript == nil || roundTrip.Transcript.Cues[0].StartMs != 1250 || roundTrip.Transcript.Cues[0].ID != "c1" || roundTrip.Chapters[0].Points[0].Quote != "原句 *" {
		t.Fatalf("provenance changed in JSON round-trip: %#v", roundTrip)
	}
	if strings.Contains(string(jsonBytes), "mediaUrl") || strings.Contains(string(jsonBytes), "apiKey") {
		t.Fatalf("JSON leaked non-document data: %s", jsonBytes)
	}
}
