package digest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxOutlineBlocks     = 96
	maxOutlineBytes      = 768 << 10
	maxOutlineCues       = 90
	outlinePromptVersion = 1
)

type OutlineSource struct{ CueID, Text string }
type OutlineBlock struct {
	JSON                 string
	StartCueID, EndCueID string
	Sources              map[string]OutlineSource
}
type OutlinePlan struct {
	SourceHash [32]byte
	Blocks     []OutlineBlock
	MaxCalls   int
}
type OutlineResult struct {
	Chapters []Chapter
	Summary  []SummaryItem
}

// OutlineCache retains only validated results, never request credentials or source text.
type OutlineCache struct {
	sourceHash [32]byte
	planHash   [32]byte
	blocks     map[int]Chapter
	complete   bool
	result     OutlineResult
	selections map[string][]string
	calls      int
}

type outlineInput struct {
	Segments []outlineSegment `json:"segments"`
}
type outlineSegment struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
type outlineReply struct {
	Title  string         `json:"title"`
	Points []outlinePoint `json:"points"`
}
type outlinePoint struct {
	Text  string `json:"text"`
	CueID string `json:"cueId"`
	Quote string `json:"quote"`
}

// PlanOutline partitions cues in input order and hashes their exact canonical
// JSON representation. Long cue text is split at rune boundaries and each
// fragment maps back to its original cue.
func PlanOutline(cues []Cue, inputBytes int) (OutlinePlan, error) {
	plan := OutlinePlan{}
	hashCues := make([]struct {
		ID       string `json:"id"`
		StartMs  int64  `json:"startMs"`
		EndMs    int64  `json:"endMs"`
		Original string `json:"original"`
	}, 0, len(cues))
	for _, cue := range cues {
		hashCues = append(hashCues, struct {
			ID       string `json:"id"`
			StartMs  int64  `json:"startMs"`
			EndMs    int64  `json:"endMs"`
			Original string `json:"original"`
		}{cue.ID, cue.StartMs, cue.EndMs, cue.Original})
	}
	hashInput, err := json.Marshal(hashCues)
	if err != nil {
		return plan, err
	}
	plan.SourceHash = sha256.Sum256(hashInput)
	if inputBytes < 4096 || inputBytes > 16384 {
		return plan, errors.New("invalid outline input limit")
	}
	blocks := make([]OutlineBlock, 0)
	var segments []outlineSegment
	var sources map[string]OutlineSource
	flush := func() error {
		if len(segments) == 0 {
			return nil
		}
		b, e := json.Marshal(outlineInput{Segments: segments})
		if e != nil {
			return e
		}
		block := OutlineBlock{JSON: string(b), StartCueID: sources[segments[0].ID].CueID, EndCueID: sources[segments[len(segments)-1].ID].CueID, Sources: sources}
		blocks = append(blocks, block)
		segments = nil
		sources = nil
		if len(blocks) > maxOutlineBlocks {
			return errors.New("transcript exceeds outline block limit")
		}
		return nil
	}
	seenCueIDs := make(map[string]struct{}, len(cues))
	reservedIDs := make(map[string]struct{}, len(cues))
	for _, cue := range cues {
		if cue.ID == "" {
			continue
		}
		if _, exists := reservedIDs[cue.ID]; exists {
			return plan, errors.New("duplicate cue ID")
		}
		reservedIDs[cue.ID] = struct{}{}
		seenCueIDs[cue.ID] = struct{}{}
	}
	chunkID := 0
	for _, cue := range cues {
		if cue.ID == "" || cue.Original == "" {
			continue
		}
		parts := splitOutlineText(cue.Original, cue.ID, inputBytes)
		for _, part := range parts {
			id := cue.ID
			if len(parts) > 1 {
				chunkID++
				id = fmt.Sprintf("__digest_chunk_%d", chunkID)
				for {
					if _, reserved := seenCueIDs[id]; !reserved {
						break
					}
					chunkID++
					id = fmt.Sprintf("__digest_chunk_%d", chunkID)
				}
				seenCueIDs[id] = struct{}{}
			}
			seg := outlineSegment{ID: id, Text: part}
			try := append(append([]outlineSegment(nil), segments...), seg)
			encoded, e := json.Marshal(outlineInput{Segments: try})
			if e != nil {
				return plan, e
			}
			if len(try) > maxOutlineCues || len(encoded) > inputBytes {
				if len(segments) > 0 {
					if e = flush(); e != nil {
						return plan, e
					}
				}
				encoded, e = json.Marshal(outlineInput{Segments: []outlineSegment{seg}})
				if e != nil {
					return plan, e
				}
				if len(encoded) > inputBytes {
					return plan, fmt.Errorf("cue %s exceeds outline input limit", cue.ID)
				}
			}
			if len(segments) == 0 {
				sources = make(map[string]OutlineSource)
			}
			segments = append(segments, seg)
			sources[id] = OutlineSource{CueID: cue.ID, Text: part}
		}
	}
	if err = flush(); err != nil {
		return plan, err
	}
	if len(blocks) > maxOutlineBlocks {
		return plan, errors.New("transcript exceeds outline block limit")
	}
	totalBytes := 0
	for _, block := range blocks {
		totalBytes += len(block.JSON)
	}
	if totalBytes > maxOutlineBytes {
		return plan, errors.New("transcript exceeds outline input byte limit")
	}
	plan.Blocks = blocks
	plan.MaxCalls = outlineCallBound(len(blocks))
	if plan.MaxCalls > 126 {
		return plan, errors.New("transcript exceeds outline request limit")
	}
	return plan, nil
}

func splitOutlineText(text, cueID string, inputBytes int) []string {
	runes := []rune(text)
	parts := make([]string, 0, (len(runes)+900-1)/900)
	for len(runes) > 0 {
		n := min(900, len(runes))
		for n > 0 {
			id := cueID
			if len(runes) > n || len(parts) > 0 {
				id = fmt.Sprintf("%s#%d", cueID, len(parts)+1)
			}
			encoded, err := json.Marshal(outlineInput{Segments: []outlineSegment{{ID: id, Text: string(runes[:n])}}})
			if err == nil && len(encoded) <= inputBytes {
				break
			}
			n--
		}
		if n == 0 {
			return []string{text}
		}
		parts = append(parts, string(runes[:n]))
		runes = runes[n:]
	}
	return parts
}

func outlineCallBound(n int) int {
	if n <= 1 {
		return n
	}
	calls := n
	for n > 6 {
		calls += n / 6
		if n%6 > 3 {
			calls++
		}
		n = 3*(n/6) + min(3, n%6)
	}
	return calls
}

// BuildOutline processes each block once, then performs bounded candidate
// selection for multi-block documents. Successful block results survive failures.
func BuildOutline(ctx context.Context, plan OutlinePlan, complete CompleteFunc, cache *OutlineCache) (OutlineResult, error) {
	if len(plan.Blocks) == 0 && plan.MaxCalls == 0 {
		return OutlineResult{Chapters: []Chapter{}, Summary: []SummaryItem{}}, nil
	}
	if complete == nil {
		return OutlineResult{}, errors.New("missing completion function")
	}
	if len(plan.Blocks) > maxOutlineBlocks || plan.MaxCalls < 0 || plan.MaxCalls > 126 || plan.MaxCalls < outlineCallBound(len(plan.Blocks)) {
		return OutlineResult{}, errors.New("invalid outline plan")
	}
	if err := validateOutlinePlan(plan); err != nil {
		return OutlineResult{}, err
	}
	planBytes, err := json.Marshal(plan.Blocks)
	if err != nil {
		return OutlineResult{}, err
	}
	planHash := sha256.Sum256(planBytes)
	if cache == nil {
		cache = &OutlineCache{}
	}
	if cache.sourceHash != plan.SourceHash || cache.planHash != planHash {
		*cache = OutlineCache{sourceHash: plan.SourceHash, planHash: planHash, blocks: make(map[int]Chapter)}
	}
	if cache.blocks == nil {
		cache.blocks = make(map[int]Chapter)
	}
	if cache.selections == nil {
		cache.selections = make(map[string][]string)
	}
	if cache.complete {
		return cloneOutline(cache.result), nil
	}
	operationCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	operationCalls := 0
	chapters := make([]Chapter, len(plan.Blocks))
	for i, block := range plan.Blocks {
		if ch, ok := cache.blocks[i]; ok {
			chapters[i] = ch
			continue
		}
		if operationCalls >= plan.MaxCalls {
			return OutlineResult{}, errors.New("outline request limit reached")
		}
		operationCalls++
		cache.calls++
		response, err := complete(operationCtx, outlineSystemPrompt, block.JSON, 1200)
		if err != nil {
			return OutlineResult{}, err
		}
		data, err := parseModelJSON(response)
		if err != nil {
			return OutlineResult{}, err
		}
		var shape map[string]json.RawMessage
		if err = json.Unmarshal(data, &shape); err != nil {
			return OutlineResult{}, err
		}
		titleJSON, titleOK := shape["title"]
		pointsJSON, pointsOK := shape["points"]
		if !titleOK || !pointsOK || string(pointsJSON) == "null" {
			return OutlineResult{}, errors.New("invalid outline block response")
		}
		var reply outlineReply
		if err = json.Unmarshal(data, &reply); err != nil {
			return OutlineResult{}, err
		}
		if !titleOK || utf8.RuneCountInString(reply.Title) > 64 || (len(reply.Points) > 0 && strings.TrimSpace(reply.Title) == "") || len(reply.Points) > 3 || len(titleJSON) == 0 {
			return OutlineResult{}, errors.New("invalid outline block response")
		}
		ch := Chapter{Title: reply.Title, StartCueID: block.StartCueID, EndCueID: block.EndCueID, Points: []SummaryItem{}}
		invalid := false
		for _, p := range reply.Points {
			if utf8.RuneCountInString(p.Text) > 180 || utf8.RuneCountInString(p.Quote) > 80 || strings.TrimSpace(p.Text) == "" {
				invalid = true
				break
			}
			source, ok := block.Sources[p.CueID]
			if !ok || !validQuote(source.Text, p.Quote) {
				invalid = true
				break
			}
			ch.Points = append(ch.Points, SummaryItem{Text: p.Text, CueID: source.CueID, Quote: p.Quote})
		}
		if invalid {
			return OutlineResult{}, errors.New("invalid outline evidence")
		}
		cache.blocks[i] = ch
		chapters[i] = ch
	}
	result := OutlineResult{Chapters: []Chapter{}, Summary: []SummaryItem{}}
	if len(chapters) == 1 {
		result.Summary = append(result.Summary, chapters[0].Points...)
		if len(result.Summary) == 0 {
			result.Summary = append(result.Summary, SummaryItem{Text: "此段无可摘录要点"})
		}
	} else {
		representatives := make([]SummaryItem, 0, len(chapters))
		for _, ch := range chapters {
			ch.Points = append([]SummaryItem(nil), ch.Points...)
			if len(ch.Points) == 0 {
				ch.Points = []SummaryItem{{Text: "此段无可摘录要点"}}
			}
			result.Chapters = append(result.Chapters, ch)
			if p := firstEvidencePoint(ch.Points); p != nil {
				representatives = append(representatives, SummaryItem{Text: p.Text, CueID: p.CueID, Quote: p.Quote})
			}
		}
		for len(representatives) > 6 {
			groups := candidateGroups(representatives)
			carry := []SummaryItem{}
			if len(groups) > 0 && len(groups[len(groups)-1].candidates) <= 3 {
				carry = groups[len(groups)-1].candidates
				groups = groups[:len(groups)-1]
			}
			next := make([]SummaryItem, 0, (len(groups)+1)/2*3+len(carry))
			for _, group := range groups {
				if len(group.candidates) <= 3 {
					next = append(next, group.candidates...)
					continue
				}
				key := candidateKey(group)
				if ids, ok := cache.selections[key]; ok {
					next = append(next, resolveCandidates(ids, group)...)
					continue
				}
				if operationCalls >= plan.MaxCalls {
					return OutlineResult{}, errors.New("outline request limit reached")
				}
				operationCalls++
				cache.calls++
				ids, err := selectCandidates(operationCtx, complete, group)
				if err != nil {
					return OutlineResult{}, err
				}
				cache.selections[key] = ids
				resolved := resolveCandidates(ids, group)
				if len(resolved) == 0 {
					return OutlineResult{}, errors.New("outline selection returned no valid candidates")
				}
				next = append(next, resolved...)
			}
			next = append(next, carry...)
			representatives = next
		}
		result.Summary = representatives
	}
	cache.result = cloneOutline(result)
	cache.complete = true
	return result, nil
}

func validateOutlinePlan(plan OutlinePlan) error {
	totalBytes := 0
	seen := make(map[string]bool)
	for _, block := range plan.Blocks {
		totalBytes += len(block.JSON)
		if len(block.JSON) == 0 || len(block.JSON) > 16384 || len(block.Sources) == 0 {
			return errors.New("invalid outline plan")
		}
		var input outlineInput
		if err := json.Unmarshal([]byte(block.JSON), &input); err != nil {
			return errors.New("invalid outline plan")
		}
		if len(input.Segments) == 0 || len(input.Segments) > maxOutlineCues || len(input.Segments) != len(block.Sources) {
			return errors.New("invalid outline plan")
		}
		for _, segment := range input.Segments {
			source, ok := block.Sources[segment.ID]
			if !ok || segment.ID == "" || segment.Text != source.Text || source.CueID == "" || source.Text == "" || seen[segment.ID] {
				return errors.New("invalid outline plan")
			}
			seen[segment.ID] = true
		}
		if block.Sources[input.Segments[0].ID].CueID != block.StartCueID || block.Sources[input.Segments[len(input.Segments)-1].ID].CueID != block.EndCueID {
			return errors.New("invalid outline plan")
		}
	}
	if totalBytes > maxOutlineBytes {
		return errors.New("invalid outline plan")
	}
	return nil
}

func firstEvidencePoint(points []SummaryItem) *SummaryItem {
	for i := range points {
		if points[i].CueID != "" && points[i].Quote != "" {
			return &points[i]
		}
	}
	return nil
}

type candidateGroup struct{ candidates []SummaryItem }

func candidateGroups(items []SummaryItem) []candidateGroup {
	groups := make([]candidateGroup, 0, (len(items)+5)/6)
	for len(items) > 0 {
		n := min(6, len(items))
		if len(items)-n > 0 && len(items)-n < 3 {
			n -= 3 - (len(items) - n)
		}
		groups = append(groups, candidateGroup{append([]SummaryItem(nil), items[:n]...)})
		items = items[n:]
	}
	return groups
}
func candidateKey(g candidateGroup) string {
	var b strings.Builder
	for _, p := range g.candidates {
		b.WriteString(p.CueID)
		b.WriteByte(0)
	}
	return b.String()
}
func resolveCandidates(ids []string, group candidateGroup) []SummaryItem {
	byID := make(map[string]SummaryItem, len(group.candidates))
	for _, p := range group.candidates {
		byID[p.CueID] = p
	}
	out := make([]SummaryItem, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if p, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, p)
		}
	}
	return out
}
func candidatePreview(p SummaryItem) string {
	type preview struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	for utf8.RuneCountInString(p.Text) > 0 {
		raw, _ := json.Marshal(preview{p.CueID, p.Text})
		if len(raw) <= 500 {
			return string(raw)
		}
		r := []rune(p.Text)
		p.Text = string(r[:len(r)-1])
	}
	return ""
}
func selectCandidates(ctx context.Context, complete CompleteFunc, group candidateGroup) ([]string, error) {
	type item struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	input := make([]item, 0, len(group.candidates))
	for _, p := range group.candidates {
		var v item
		if err := json.Unmarshal([]byte(candidatePreview(p)), &v); err != nil {
			return nil, err
		}
		input = append(input, item{ID: v.ID, Text: v.Text})
	}
	b, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	response, err := complete(ctx, outlineSelectionPrompt, string(b), 384)
	if err != nil {
		return nil, err
	}
	data, err := parseModelJSON(response)
	if err != nil {
		return nil, err
	}
	var reply struct {
		IDs []string `json:"ids"`
	}
	if err = json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	valid := make(map[string]bool, len(group.candidates))
	for _, p := range group.candidates {
		valid[p.CueID] = true
	}
	out := make([]string, 0, 3)
	seen := map[string]bool{}
	for _, id := range reply.IDs {
		if valid[id] && !seen[id] && len(out) < 3 {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

const outlineSelectionPrompt = "Select at most three useful existing candidate IDs, preserving key facts and coverage. Return only JSON {\"ids\":[\"...\"]}; do not invent IDs or rewrite claims."

const outlineSystemPrompt = "整理字幕为有证据支持的章节要点。保留事实、数字、限定词和行动；quote 必须是对应原句的逐字子串。没有证据不要编。仅返回 JSON {\"title\":\"...\",\"points\":[{\"text\":\"...\",\"cueId\":\"...\",\"quote\":\"...\"}]}。标题不超过64字，最多3条，每条不超过180字，证据不超过80字。"

func validQuote(source, quote string) bool {
	if strings.TrimSpace(quote) == "" {
		return false
	}
	return strings.Contains(strings.Join(strings.Fields(source), " "), strings.Join(strings.Fields(quote), " "))
}
func cloneOutline(in OutlineResult) OutlineResult {
	out := OutlineResult{Chapters: append([]Chapter(nil), in.Chapters...), Summary: append([]SummaryItem(nil), in.Summary...)}
	for i := range out.Chapters {
		out.Chapters[i].Points = append([]SummaryItem(nil), in.Chapters[i].Points...)
	}
	return out
}
