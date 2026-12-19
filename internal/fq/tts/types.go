// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

// Package tts provides offline system and OpenAI-compatible HTTP text-to-speech
// synthesis, bounded LRU disk caching, and paragraph-queued audio playback for
// MyFanqie (番茄小说 听书).
package tts

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
)

const (
	ProviderFanqie = "fanqie"
	ProviderSystem = "system"
	ProviderOpenAI = "openai"

	FormatWAV = "wav"
	FormatMP3 = "mp3"

	MinSpeed     = 0.5
	MaxSpeed     = 2.0
	DefaultSpeed = 1.0

	DefaultCacheLimitMB = 200
	MaxCacheLimitMB     = 2048

	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "tts-1"
	DefaultOpenAIVoice   = "alloy"
	DefaultOpenAIFormat  = FormatWAV
)

// SpeedPresets lists the playback rates offered in the reader bar and settings.
var SpeedPresets = []float64{0.5, 0.75, 1.0, 1.25, 1.5, 1.75, 2.0}

var (
	ErrUnavailable     = errors.New("tts: system offline speech is unavailable on this platform")
	ErrEmptyText       = errors.New("tts: nothing to speak")
	ErrInvalidConfig   = errors.New("tts: invalid provider configuration")
	ErrVoiceNotFound   = errors.New("tts: requested voice not found")
	ErrPayloadTooLarge = errors.New("tts: synthesized audio exceeds size limit")
	// ErrNoChapterAudio from a ChapterAudioSource means the chapter has no
	// prebuilt audio in the tone, so the Engine streams it instead.
	ErrNoChapterAudio = errors.New("tts: chapter has no prebuilt audio in this tone")
)

// Voice describes a selectable TTS voice.
type Voice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Lang   string `json:"lang"`
	Sample string `json:"sample,omitempty"`
}

// AudioClip holds synthesized audio bytes ready for caching and playback.
type AudioClip struct {
	Data         []byte
	Format       string // "wav" or "mp3"
	UsedFallback bool
}

// Provider synthesizes text into playable audio clips.
type Provider interface {
	ID() string
	ListVoices(ctx context.Context) ([]Voice, error)
	Synthesize(ctx context.Context, text string, voice string) (AudioClip, error)
}

// ChapterInput supplies chapter metadata and paragraphs to Engine.Start.
type ChapterInput struct {
	SourceID   string
	BookID     string
	BookName   string
	ItemID     string
	Title      string
	Order      int
	Paragraphs []string
}

// BookKey returns the canonical cache directory key for the chapter's book.
func (c ChapterInput) BookKey() string {
	src := strings.TrimSpace(c.SourceID)
	if src == "" {
		src = "fanqie"
	}
	bid := strings.TrimSpace(c.BookID)
	if bid == "" {
		return ""
	}
	return src + "_" + bid
}

// NormalizeProvider maps empty or unknown values to ProviderSystem.
func NormalizeProvider(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ProviderFanqie:
		return ProviderFanqie
	case ProviderOpenAI:
		return ProviderOpenAI
	default:
		return ProviderSystem
	}
}

// NormalizeFormat maps empty or unknown audio formats to FormatWAV.
func NormalizeFormat(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case FormatMP3:
		return FormatMP3
	default:
		return FormatWAV
	}
}

// ClampSpeed clamps playback speed to [MinSpeed, MaxSpeed], treating <= 0 or NaN as DefaultSpeed.
func ClampSpeed(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return DefaultSpeed
	}
	if v < MinSpeed {
		return MinSpeed
	}
	if v > MaxSpeed {
		return MaxSpeed
	}
	return math.Round(v*100) / 100
}

// ClampVolume clamps volume gain to [0, 1].
func ClampVolume(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 1
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ClampCacheLimitMB clamps the TTS disk cache cap in megabytes to [0, MaxCacheLimitMB].
func ClampCacheLimitMB(mb int) int {
	if mb < 0 {
		return 0
	}
	if mb > MaxCacheLimitMB {
		return MaxCacheLimitMB
	}
	return mb
}

// NormalizeText trims surrounding whitespace and collapses internal runs of
// whitespace/control separators so equivalent paragraphs share cache keys.
func NormalizeText(s string) string {
	fields := strings.Fields(strings.ReplaceAll(s, "\u3000", " "))
	return strings.Join(fields, " ")
}

func voiceLangRank(lang string) int {
	l := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
	switch {
	case l == "zh-cn" || strings.HasPrefix(l, "zh-hans"):
		return 0
	case l == "zh-tw" || strings.HasPrefix(l, "zh-hant"):
		return 1
	case l == "zh-hk":
		return 2
	case strings.HasPrefix(l, "zh"):
		return 3
	default:
		return 4
	}
}

// SortVoices places Chinese voices first (zh_CN, zh_TW, zh_HK, other zh), then
// all remaining locales, sorted case-insensitively by ID within each group.
func SortVoices(voices []Voice) {
	sort.SliceStable(voices, func(i, j int) bool {
		ri, rj := voiceLangRank(voices[i].Lang), voiceLangRank(voices[j].Lang)
		if ri != rj {
			return ri < rj
		}
		li, lj := strings.ToLower(voices[i].ID), strings.ToLower(voices[j].ID)
		if li != lj {
			return li < lj
		}
		return voices[i].Lang < voices[j].Lang
	})
}

// ParseSayVoices parses the output of macOS `/usr/bin/say -v '?'`.
// Lines have the form: `<voice name>   <locale>   # <sample text>`.
// Duplicate voice IDs are deduplicated and Chinese voices are sorted first.
func ParseSayVoices(raw string) []Voice {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	seen := make(map[string]bool, len(lines))
	out := make([]Voice, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		left, sample, _ := strings.Cut(line, "#")
		left = strings.TrimRight(left, " \t")
		if left == "" {
			continue
		}
		sep := strings.LastIndexAny(left, " \t")
		if sep <= 0 {
			continue
		}
		name := strings.TrimSpace(left[:sep])
		lang := strings.TrimSpace(left[sep+1:])
		if name == "" || lang == "" {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, Voice{
			ID:     name,
			Name:   name,
			Lang:   lang,
			Sample: strings.TrimSpace(sample),
		})
	}
	SortVoices(out)
	return out
}
