package plugin

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/MoeForge/moejs"
)

func (m Manifest) IsPlayerExtension() bool { return m.HasCapability("player_transcript_v1") }

// TranscriptPolicy describes host operations. Only the platform enum crosses into JS.
type TranscriptPolicy struct {
	Translation string
	Outline     string
	Selection   string
	Formats     []string
}

func ReadTranscriptPolicy(ctx context.Context, inst Instance, platform string) (TranscriptPolicy, error) {
	s, ok := inst.(*scriptInstance)
	if !ok || !s.manifest.IsPlayerExtension() {
		return TranscriptPolicy{}, ErrUnsupported
	}
	switch platform {
	case "youtube", "bilibili", "douyin":
	default:
		return TranscriptPolicy{}, ErrUnsupported
	}
	var policy TranscriptPolicy
	err := s.callHook(ctx, s.compiled.hooks.transcriptPolicy, func(*moejs.Runtime) ([]moejs.Value, error) {
		return []moejs.Value{moejs.String(platform)}, nil
	}, &policy)
	if err != nil {
		return TranscriptPolicy{}, err
	}
	for _, hint := range []string{policy.Translation, policy.Outline, policy.Selection} {
		if strings.TrimSpace(hint) == "" || len(hint) > 1024 {
			return TranscriptPolicy{}, errors.New("invalid transcript instruction")
		}
	}
	if len(policy.Formats) == 0 || len(policy.Formats) > 4 {
		return TranscriptPolicy{}, errors.New("invalid export format count")
	}
	for i, f := range policy.Formats {
		if !slices.Contains([]string{"txt", "md", "json", "srt"}, f) || slices.Contains(policy.Formats[:i], f) {
			return TranscriptPolicy{}, errors.New("invalid export format")
		}
	}
	return policy, nil
}
