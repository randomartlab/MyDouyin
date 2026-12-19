// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

//go:build darwin && !ios

package tts

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const macSayPath = "/usr/bin/say"

// SystemProvider synthesizes speech offline using macOS `/usr/bin/say`.
type SystemProvider struct {
	bin string
}

// NewSystemProvider returns the macOS offline system TTS provider.
func NewSystemProvider() *SystemProvider {
	return &SystemProvider{bin: macSayPath}
}

func (p *SystemProvider) sayBin() string {
	if p != nil && p.bin != "" {
		return p.bin
	}
	return macSayPath
}

func (p *SystemProvider) ID() string { return ProviderSystem }

func (p *SystemProvider) ListVoices(ctx context.Context) ([]Voice, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, p.sayBin(), "-v", "?")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return nil, fmt.Errorf("tts: list macOS voices: %s", detail)
		}
		return nil, fmt.Errorf("tts: list macOS voices: %w", err)
	}
	return ParseSayVoices(stdout.String()), nil
}

func (p *SystemProvider) Synthesize(ctx context.Context, text string, voice string) (AudioClip, error) {
	norm := NormalizeText(text)
	if norm == "" {
		return AudioClip{}, ErrEmptyText
	}
	tmp, err := os.CreateTemp("", "mydouyin-tts-*.wav")
	if err != nil {
		return AudioClip{}, fmt.Errorf("tts: create temp wav: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return AudioClip{}, err
	}
	defer func() { _ = os.Remove(tmpPath) }()

	args := make([]string, 0, 8)
	if v := strings.TrimSpace(voice); v != "" {
		args = append(args, "-v", v)
	}
	// Pass text via stdin (`-f -`) so arbitrary punctuation, length, or quotes
	// never touch shell parsing or argv limits.
	args = append(args, "--file-format=WAVE", "--data-format=LEI16@22050", "-o", tmpPath, "-f", "-")

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, p.sayBin(), args...)
	cmd.Stdin = strings.NewReader(norm)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return AudioClip{}, ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(detail), "voice") && strings.Contains(strings.ToLower(detail), "not found") {
			return AudioClip{}, fmt.Errorf("%w: %s", ErrVoiceNotFound, voice)
		}
		if detail != "" {
			return AudioClip{}, fmt.Errorf("tts: say failed: %s", detail)
		}
		return AudioClip{}, fmt.Errorf("tts: say failed: %w", err)
	}
	data, err := os.ReadFile(tmpPath)
	if err != nil {
		return AudioClip{}, fmt.Errorf("tts: read synthesized wav: %w", err)
	}
	if len(data) == 0 {
		return AudioClip{}, fmt.Errorf("tts: say produced empty audio")
	}
	return AudioClip{Data: data, Format: FormatWAV}, nil
}
