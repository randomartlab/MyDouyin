package digest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// CompleteFunc performs one non-streaming chat completion.
type CompleteFunc func(ctx context.Context, system, user string, maxTokens int) (string, error)

type TextBatch struct {
	IDs  []string
	JSON string
}

const (
	maxTranslationBatches = 128
	maxTranslationBytes   = 768 << 10
	maxTranslationLines   = 24
)

type translationInput struct {
	TargetLanguage string              `json:"targetLanguage"`
	Segments       []translationSource `json:"segments"`
}

type translationSource struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// PlanTranslation prepares all requests without sending any. Existing translations
// are reused only when their language matches target.
func PlanTranslation(cues []Cue, target, existingLanguage string, inputBytes int) (batches []TextBatch, oversizedIDs []string, err error) {
	pending := make([]translationSource, 0, len(cues))
	for _, cue := range cues {
		if cue.ID == "" || (strings.EqualFold(strings.TrimSpace(existingLanguage), strings.TrimSpace(target)) && strings.TrimSpace(cue.Translation) != "") {
			continue
		}
		pending = append(pending, translationSource{ID: cue.ID, Text: cue.Original})
	}
	if len(pending) == 0 {
		return []TextBatch{}, []string{}, nil
	}
	if inputBytes < 1 {
		for _, line := range pending {
			oversizedIDs = append(oversizedIDs, line.ID)
		}
		return nil, oversizedIDs, nil
	}
	batches = make([]TextBatch, 0, (len(pending)+maxTranslationLines-1)/maxTranslationLines)
	var current []translationSource
	totalBytes := 0
	flush := func() error {
		if len(current) == 0 {
			return nil
		}
		b, e := json.Marshal(translationInput{TargetLanguage: target, Segments: current})
		if e != nil {
			return e
		}
		batch := TextBatch{JSON: string(b), IDs: make([]string, len(current))}
		for i := range current {
			batch.IDs[i] = current[i].ID
		}
		batches = append(batches, batch)
		totalBytes += len(b)
		current = nil
		return nil
	}
	for _, line := range pending {
		tentative := append(current, line)
		encoded, e := json.Marshal(translationInput{TargetLanguage: target, Segments: tentative})
		if e != nil {
			return nil, nil, e
		}
		if len(encoded) > inputBytes || len(tentative) > maxTranslationLines {
			if len(current) > 0 {
				if e = flush(); e != nil {
					return nil, nil, e
				}
				encoded, e = json.Marshal(translationInput{TargetLanguage: target, Segments: []translationSource{line}})
				if e != nil {
					return nil, nil, e
				}
			}
			if len(encoded) > inputBytes {
				oversizedIDs = append(oversizedIDs, line.ID)
				continue
			}
			current = []translationSource{line}
			continue
		}
		current = tentative
	}
	if e := flush(); e != nil {
		return nil, nil, e
	}
	if len(batches) > maxTranslationBatches || totalBytes > maxTranslationBytes {
		return nil, nil, errors.New("字幕量超过本次翻译上限，可保留原文导出")
	}
	return batches, oversizedIDs, nil
}

const translationSystemPrompt = "Translate each subtitle segment into the requested language. Preserve IDs, meaning, terminology and numbers. Do not explain or add text. Return only JSON: {\"segments\":[{\"id\":\"...\",\"text\":\"...\"}]}"

type translationReply struct {
	Segments []translationValue `json:"segments"`
}
type translationValue struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// TranslateBatch maps validated output by ID. Malformed, unknown, duplicated,
// empty, or excessively long translations are discarded.
func TranslateBatch(ctx context.Context, batch TextBatch, target string, complete CompleteFunc) (map[string]string, error) {
	if complete == nil {
		return nil, errors.New("missing completion function")
	}
	if len(batch.JSON) == 0 || len(batch.JSON) > 16<<10 {
		return nil, errors.New("invalid translation batch")
	}
	var input translationInput
	if err := json.Unmarshal([]byte(batch.JSON), &input); err != nil || input.TargetLanguage != target || len(input.Segments) == 0 || len(input.Segments) > maxTranslationLines {
		return nil, errors.New("invalid translation batch")
	}
	allowed := make(map[string]struct{}, len(input.Segments))
	if len(batch.IDs) != len(input.Segments) {
		return nil, errors.New("invalid translation batch")
	}
	for i, line := range input.Segments {
		if line.ID == "" || len(line.ID) > 256 || batch.IDs[i] != line.ID {
			return nil, errors.New("invalid translation batch")
		}
		if _, exists := allowed[line.ID]; exists {
			return nil, errors.New("invalid translation batch")
		}
		allowed[line.ID] = struct{}{}
	}
	user := batch.JSON
	requestCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	response, err := complete(requestCtx, translationSystemPrompt, user, 2048)
	if err != nil {
		return nil, err
	}
	data, err := parseModelJSON(response)
	if err != nil {
		return nil, err
	}
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(data, &shape); err != nil {
		return nil, err
	}
	segmentsJSON, exists := shape["segments"]
	if !exists || len(segmentsJSON) == 0 || string(segmentsJSON) == "null" {
		return nil, errors.New("invalid translation response")
	}
	var reply translationReply
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(reply.Segments))
	for _, value := range reply.Segments {
		if _, ok := allowed[value.ID]; ok {
			counts[value.ID]++
		}
	}
	out := make(map[string]string)
	for _, value := range reply.Segments {
		if counts[value.ID] != 1 {
			continue
		}
		if _, ok := allowed[value.ID]; !ok || strings.TrimSpace(value.Text) == "" || utf8.RuneCountInString(value.Text) > 4000 {
			continue
		}
		out[value.ID] = value.Text
	}
	return out, nil
}

// parseModelJSON accepts one complete JSON value, optionally wrapped in one
// standard Markdown JSON fence. It never scans for embedded JSON.
func parseModelJSON(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		firstNL := strings.IndexByte(text, '\n')
		if firstNL < 0 || !strings.HasSuffix(text, "```") {
			return nil, errors.New("invalid model response")
		}
		header := strings.TrimSpace(text[3:firstNL])
		if header != "" && !strings.EqualFold(header, "json") {
			return nil, errors.New("invalid model response")
		}
		text = strings.TrimSpace(text[firstNL+1 : len(text)-3])
	}
	dec := json.NewDecoder(bytes.NewBufferString(text))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing model response")
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("invalid model response")
	}
	return raw, nil
}

// ApplyInstructions keeps the host's output contract after the extension's guidance.
func ApplyInstructions(system, translation, outline, selection string) string {
	var hint string
	switch system {
	case translationSystemPrompt:
		hint = translation
	case outlineSystemPrompt:
		hint = outline
	case outlineSelectionPrompt:
		hint = selection
	}
	if hint == "" {
		return system
	}
	return hint + "\n" + system
}
