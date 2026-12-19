// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

//go:build ios || (!darwin && !windows && !linux)

package tts

import "context"

// SystemProvider reports ErrUnavailable on platforms without a built-in
// offline speech synthesizer backend.
type SystemProvider struct{}

// NewSystemProvider returns an unavailable system TTS provider stub.
func NewSystemProvider() *SystemProvider {
	return &SystemProvider{}
}

func (p *SystemProvider) ID() string { return ProviderSystem }

func (p *SystemProvider) ListVoices(context.Context) ([]Voice, error) {
	return nil, ErrUnavailable
}

func (p *SystemProvider) Synthesize(context.Context, string, string) (AudioClip, error) {
	return AudioClip{}, ErrUnavailable
}
