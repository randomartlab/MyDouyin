package digest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTranslatePreservesSourceAndAlignsByID(t *testing.T) {
	cues := []Cue{{ID: "c1", Original: "hello"}, {ID: "c2", Original: "world", Translation: "旧译"}, {ID: "c3", Original: "third"}}
	batches, oversized, err := PlanTranslation(cues, "中文", "中文", 4096)
	if err != nil || len(oversized) != 0 || len(batches) != 1 {
		t.Fatalf("plan: %#v %#v %v", batches, oversized, err)
	}
	var sent translationInput
	if err = json.Unmarshal([]byte(batches[0].JSON), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Segments) != 2 || sent.Segments[0].ID != "c1" || sent.Segments[1].ID != "c3" {
		t.Fatalf("wrong pending rows: %#v", sent)
	}
	calls := 0
	got, err := TranslateBatch(context.Background(), batches[0], "中文", func(_ context.Context, system, user string, tokens int) (string, error) {
		calls++
		if tokens != 2048 || !strings.Contains(system, "Preserve") {
			t.Fatalf("bad completion contract: %d %q", tokens, system)
		}
		return `{"segments":[{"id":"c3","text":"三"},{"id":"unknown","text":"x"},{"id":"c1","text":"一"},{"id":"c1","text":"重复"}]}`, nil
	})
	if err != nil || calls != 1 || len(got) != 1 || got["c3"] != "三" {
		t.Fatalf("translation validation: %#v %v calls=%d", got, err, calls)
	}
	changed, _, err := PlanTranslation(cues, "英文", "中文", 4096)
	if err != nil || len(changed) != 1 || len(changed[0].IDs) != 3 {
		t.Fatalf("changed target reused old translations: %#v %v", changed, err)
	}
}

func TestPlanTranslationRejectsRequestOverflowBeforeAnyCall(t *testing.T) {
	cues := make([]Cue, 0, 129*24+1)
	for i := range 129*24 + 1 {
		cues = append(cues, Cue{ID: "id" + string(rune(0x100+i)), Original: "x"})
	}
	batches, _, err := PlanTranslation(cues, "en", "", 4096)
	if err == nil || batches != nil {
		t.Fatalf("expected whole-plan rejection, got %d batches, %v", len(batches), err)
	}
}

func TestPlanTranslationOversizedLineIsIsolated(t *testing.T) {
	cues := []Cue{{ID: "c1", Original: strings.Repeat("界", 5000)}, {ID: "c2", Original: "ok"}}
	batches, oversized, err := PlanTranslation(cues, "en", "", 4096)
	if err != nil || len(oversized) != 1 || oversized[0] != "c1" || len(batches) != 1 || len(batches[0].IDs) != 1 || batches[0].IDs[0] != "c2" {
		t.Fatalf("unexpected plan: %#v %#v %v", batches, oversized, err)
	}
}
