package digest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestOutlineCoversTailAndValidatesQuotes(t *testing.T) {
	cues := make([]Cue, 0, 11)
	for i := 0; i < 10; i++ {
		cues = append(cues, Cue{ID: string(rune('a' + i)), Original: "source text"})
	}
	cues = append(cues, Cue{ID: "tail", Original: strings.Repeat("界", 2400) + "END"})
	plan, err := PlanOutline(cues, 4096)
	if err != nil || len(plan.Blocks) < 2 || plan.MaxCalls != outlineCallBound(len(plan.Blocks)) {
		t.Fatalf("plan: blocks=%d max=%d err=%v", len(plan.Blocks), plan.MaxCalls, err)
	}
	tailFound := false
	for _, block := range plan.Blocks {
		for _, s := range block.Sources {
			if s.CueID == "tail" && strings.Contains(s.Text, "END") {
				tailFound = true
			}
		}
	}
	if !tailFound {
		t.Fatal("tail of long cue was lost")
	}
	calls := 0
	result, err := BuildOutline(context.Background(), plan, func(_ context.Context, _, user string, tokens int) (string, error) {
		calls++
		if tokens != 1200 || len(user) > 4096 {
			t.Fatalf("invalid block request: tokens=%d bytes=%d", tokens, len(user))
		}
		var input outlineInput
		if e := json.Unmarshal([]byte(user), &input); e != nil {
			t.Fatal(e)
		}
		seg := input.Segments[len(input.Segments)-1]
		return `{"title":"part","points":[{"text":"supported","cueId":"` + seg.ID + `","quote":"` + firstRune(seg.Text) + `"}]}`, nil
	}, nil)
	if err != nil || calls != len(plan.Blocks) {
		t.Fatalf("result: calls=%d chapters=%d err=%v", calls, len(result.Chapters), err)
	}
	if len(plan.Blocks) == 1 && len(result.Summary) == 0 {
		t.Fatal("single-block outline did not produce a summary")
	}
	if len(plan.Blocks) > 1 && len(result.Chapters) != len(plan.Blocks) {
		t.Fatalf("missing chapters: got %d want %d", len(result.Chapters), len(plan.Blocks))
	}
	for _, chapter := range result.Chapters {
		for _, p := range chapter.Points {
			src := findSource(plan, p.CueID, p.Quote)
			if !src {
				t.Fatalf("quote not source substring: %#v", p)
			}
		}
	}
	if len(result.Summary) > 6 {
		t.Fatalf("summary exceeds six representatives: %d", len(result.Summary))
	}
	calls = 0
	_, err = BuildOutline(context.Background(), plan, func(_ context.Context, _, _ string, _ int) (string, error) {
		calls++
		segment := plan.Blocks[0].StartCueID
		return `{"title":"bad","points":[{"text":"fake","cueId":"` + segment + `","quote":"forged"}]}`, nil
	}, nil)
	if err == nil || calls != 1 {
		t.Fatalf("forged evidence accepted: calls=%d err=%v", calls, err)
	}
}

func TestOutlineResumeKeepsValidatedBlocks(t *testing.T) {
	cues := make([]Cue, 100)
	for i := range cues {
		cues[i] = Cue{ID: string(rune(0x100 + i)), Original: "text"}
	}
	plan, err := PlanOutline(cues, 4096)
	if err != nil || len(plan.Blocks) < 2 {
		t.Fatalf("plan: %v %d", err, len(plan.Blocks))
	}
	cache := &OutlineCache{}
	calls := 0
	_, err = BuildOutline(context.Background(), plan, func(_ context.Context, _, _ string, _ int) (string, error) {
		calls++
		if calls == 2 {
			return "", context.DeadlineExceeded
		}
		return `{"title":"ok","points":[]}`, nil
	}, cache)
	if err == nil || len(cache.blocks) != 1 {
		t.Fatalf("expected first block cached: %d %v", len(cache.blocks), err)
	}
	firstCalls := calls
	_, err = BuildOutline(context.Background(), plan, func(_ context.Context, _, _ string, _ int) (string, error) {
		calls++
		return `{"title":"ok","points":[]}`, nil
	}, cache)
	if err != nil || calls-firstCalls != len(plan.Blocks)-1 {
		t.Fatalf("resume resent completed block: calls=%d delta=%d err=%v", calls, calls-firstCalls, err)
	}
}

func TestOutlineLimitsMakeNoCalls(t *testing.T) {
	if _, err := PlanOutline([]Cue{{ID: "c1", Original: "x"}}, 0); err == nil {
		t.Fatal("accepted zero input limit")
	}
	cues := make([]Cue, 0, 96*90+1)
	for i := 0; i < 96*90+1; i++ {
		cues = append(cues, Cue{ID: "c" + string(rune(0x100+i)), Original: "x"})
	}
	plan, err := PlanOutline(cues, 4096)
	if err == nil {
		t.Fatal("accepted >96 blocks")
	}
	maxCues := make([]Cue, 0, 96*90)
	for i := range 96 * 90 {
		maxCues = append(maxCues, Cue{ID: "m" + string(rune(0x100+i)), Original: "x"})
	}
	maxPlan, maxErr := PlanOutline(maxCues, 4096)
	if maxErr != nil || len(maxPlan.Blocks) != 96 || maxPlan.MaxCalls != 126 {
		t.Fatalf("wrong maximum plan: blocks=%d calls=%d err=%v", len(maxPlan.Blocks), maxPlan.MaxCalls, maxErr)
	}
	called := false
	_, err = BuildOutline(context.Background(), plan, func(context.Context, string, string, int) (string, error) { called = true; return "", nil }, nil)
	if called {
		t.Fatalf("empty plan unexpectedly called completion: called=%v err=%v", called, err)
	}
}

func firstRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return string(r[0])
}
func findSource(plan OutlinePlan, cueID, quote string) bool {
	for _, b := range plan.Blocks {
		for _, s := range b.Sources {
			if s.CueID == cueID && strings.Contains(strings.Join(strings.Fields(s.Text), " "), strings.Join(strings.Fields(quote), " ")) {
				return true
			}
		}
	}
	return false
}
