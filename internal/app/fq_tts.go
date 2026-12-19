// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/fq/tts"
	"douyin/internal/media"
)

const (
	fqTTSOpenAIKeyName   = "fanqie-tts-openai-key"
	fqTTSCacheSubdir     = "tts-cache"
	fqTTSVoiceTimeout    = 8 * time.Second
	fqTTSBarBottomMargin = 88
)

var (
	fqIconTTS      = strokeIcon(`<path d="M3 14h3a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a9 9 0 0 1 18 0v7a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3"/>`)
	fqIconVoice    = strokeIcon(`<path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><path d="M12 19v3"/><path d="M8 22h8"/>`)
	fqIconSkipPrev = strokeIcon(`<path d="M19 20 9 12l10-8v16Z"/><path d="M5 19V5"/>`)
	fqIconSkipNext = strokeIcon(`<path d="m5 4 10 8-10 8V4Z"/><path d="M19 5v14"/>`)
	fqIconRefresh  = strokeIcon(`<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/>`)

	fqTTSProviderChoices = []struct{ value, label string }{
		{tts.ProviderFanqie, "番茄官方智能朗读（多角色 AI）"},
		{tts.ProviderSystem, "系统离线语音（默认）"},
		{tts.ProviderOpenAI, "自定义在线 / 本地 TTS（OpenAI 兼容）"},
	}
	fqTTSFormatChoices = []struct{ value, label string }{
		{tts.FormatWAV, "WAV（推荐，无损直出）"},
		{tts.FormatMP3, "MP3（更省流量）"},
	}
	fqTTSCachePresetsMB = []int{0, 50, 100, 200, 500, 1024, 2048}
)

// fqTTSSettingsJSON is the persisted subset of MyFanqie TTS settings inside
// settings.json. The OpenAI-compatible API key is NEVER persisted here; it is
// stored exclusively in fq.SecretStore (OS Keychain).
type fqTTSSettingsJSON struct {
	Provider        string  `json:"provider,omitempty"`
	FanqieToneID    int64   `json:"fanqieToneID,omitempty"`
	FanqieStreamTTS bool    `json:"fanqieStreamTTS,omitempty"`
	SystemVoice     string  `json:"systemVoice,omitempty"`
	OpenAIBaseURL   string  `json:"openAIBaseURL,omitempty"`
	OpenAIModel     string  `json:"openAIModel,omitempty"`
	OpenAIVoice     string  `json:"openAIVoice,omitempty"`
	OpenAIFormat    string  `json:"openAIFormat,omitempty"`
	Speed           float64 `json:"speed,omitempty"`
	FallbackSystem  *bool   `json:"fallbackSystem,omitempty"`
	CacheDir        string  `json:"cacheDir,omitempty"`
	CacheLimitMB    *int    `json:"cacheLimitMB,omitempty"`
}

func (c fqTTSSettingsJSON) normalized() fqTTSSettingsJSON {
	toneID := c.FanqieToneID
	if toneID <= 0 {
		toneID = fq.DefaultAudioToneID
	}
	out := fqTTSSettingsJSON{
		Provider:        tts.NormalizeProvider(c.Provider),
		FanqieToneID:    toneID,
		FanqieStreamTTS: c.FanqieStreamTTS,
		SystemVoice:     strings.TrimSpace(c.SystemVoice),
		OpenAIBaseURL:   strings.TrimSpace(c.OpenAIBaseURL),
		OpenAIModel:     strings.TrimSpace(c.OpenAIModel),
		OpenAIVoice:     strings.TrimSpace(c.OpenAIVoice),
		OpenAIFormat:    tts.NormalizeFormat(c.OpenAIFormat),
		Speed:           tts.ClampSpeed(c.Speed),
		CacheDir:        strings.TrimSpace(c.CacheDir),
	}
	fb := true
	if c.FallbackSystem != nil {
		fb = *c.FallbackSystem
	}
	out.FallbackSystem = &fb
	lim := tts.DefaultCacheLimitMB
	if c.CacheLimitMB != nil {
		lim = tts.ClampCacheLimitMB(*c.CacheLimitMB)
	}
	out.CacheLimitMB = &lim
	return out
}

func eqFQTTSSettings(a, b *fqTTSSettingsJSON) bool {
	var va, vb fqTTSSettingsJSON
	if a != nil {
		va = *a
	}
	if b != nil {
		vb = *b
	}
	na, nb := va.normalized(), vb.normalized()
	return na.Provider == nb.Provider &&
		na.FanqieToneID == nb.FanqieToneID &&
		na.FanqieStreamTTS == nb.FanqieStreamTTS &&
		na.SystemVoice == nb.SystemVoice &&
		na.OpenAIBaseURL == nb.OpenAIBaseURL &&
		na.OpenAIModel == nb.OpenAIModel &&
		na.OpenAIVoice == nb.OpenAIVoice &&
		na.OpenAIFormat == nb.OpenAIFormat &&
		na.Speed == nb.Speed &&
		*na.FallbackSystem == *nb.FallbackSystem &&
		na.CacheDir == nb.CacheDir &&
		*na.CacheLimitMB == *nb.CacheLimitMB
}

// fqTTSSettings lives on app so zero-value app uses clean defaults without
// eagerly initializing MyFanqie or touching OS Keychain.
type fqTTSSettings struct {
	provider          string
	fanqieToneID      int64
	fanqieStreamTTS   bool
	systemVoice       string
	openAIBaseURL     string
	openAIModel       string
	openAIVoice       string
	openAIFormat      string
	speed             float64
	fallbackSystemOff bool // inverted so zero-value defaults to true
	cacheDir          string
	cacheLimitMB      int
	cacheLimitSet     bool

	// Transient settings UI state
	urlBox        ui.Handle
	modelBox      ui.Handle
	voiceBox      ui.Handle
	sysVoiceBox   ui.Handle
	keyBox        ui.Handle
	keyDraft      string
	showKey       bool
	hasKey        bool
	keyLoaded     bool
	keyBusy       bool
	keyValue      string
	keyStore      fq.SecretStore
	keyErr        string
	cacheDirBox   ui.Handle
	cacheDirDraft string
	cacheDirInit  bool
	voices        []tts.Voice
	voicesLoaded  bool
	voicesLoading bool
	voicesErr     string
	stats         tts.CacheStats
	statsLoaded   bool

	// Test hooks (nil in production)
	newProvider      func(providerID string, cfg tts.OpenAIConfig) tts.Provider
	newPlayer        tts.PlayerFactory
	newChapterPlayer tts.ChapterPlayerFactory
}

// fqTTSState holds active MyFanqie TTS playback resources inside fqApp.
type fqTTSState struct {
	engine           *tts.Engine
	cache            *tts.Cache
	cacheDir         string
	cacheLimitBytes  int64
	state            tts.State
	lastFollowedKey  string
	lastFollowedPara int
	autoStartSource  string
	autoStartBook    string
	autoStartItem    string
	tonesBookID      string
	tones            []fq.AudioTone
	tonesLoading     bool
	tonesErr         string
	toneMenuOpen     bool
	volumeOpen       bool
}

func (a *app) applyFQTTSSettings(s *fqTTSSettingsJSON) {
	if s == nil {
		a.fqTTS.provider = tts.ProviderSystem
		a.fqTTS.fanqieToneID = fq.DefaultAudioToneID
		a.fqTTS.fanqieStreamTTS = false
		a.fqTTS.systemVoice = ""
		a.fqTTS.openAIBaseURL = ""
		a.fqTTS.openAIModel = ""
		a.fqTTS.openAIVoice = ""
		a.fqTTS.openAIFormat = tts.DefaultOpenAIFormat
		a.fqTTS.speed = tts.DefaultSpeed
		a.fqTTS.fallbackSystemOff = false
		a.fqTTS.cacheDir = ""
		a.fqTTS.cacheLimitMB = tts.DefaultCacheLimitMB
		a.fqTTS.cacheLimitSet = false
		a.fqTTS.cacheDirDraft = ""
		a.fqTTS.cacheDirInit = false
		return
	}
	n := s.normalized()
	a.fqTTS.provider = n.Provider
	a.fqTTS.fanqieToneID = n.FanqieToneID
	a.fqTTS.fanqieStreamTTS = n.FanqieStreamTTS
	a.fqTTS.systemVoice = n.SystemVoice
	a.fqTTS.openAIBaseURL = n.OpenAIBaseURL
	a.fqTTS.openAIModel = n.OpenAIModel
	a.fqTTS.openAIVoice = n.OpenAIVoice
	a.fqTTS.openAIFormat = n.OpenAIFormat
	a.fqTTS.speed = n.Speed
	a.fqTTS.fallbackSystemOff = !*n.FallbackSystem
	a.fqTTS.cacheDir = n.CacheDir
	a.fqTTS.cacheLimitMB = *n.CacheLimitMB
	a.fqTTS.cacheLimitSet = s.CacheLimitMB != nil
	a.fqTTS.cacheDirDraft = n.CacheDir
	a.fqTTS.cacheDirInit = true
}

func (a *app) exportFQTTSSettings() *fqTTSSettingsJSON {
	prov := a.fqTTSProviderValue()
	toneID := a.fqTTSFanqieToneIDValue()
	streamTTS := a.fqTTS.fanqieStreamTTS
	sysVoice := strings.TrimSpace(a.fqTTS.systemVoice)
	baseURL := strings.TrimSpace(a.fqTTS.openAIBaseURL)
	model := strings.TrimSpace(a.fqTTS.openAIModel)
	voice := strings.TrimSpace(a.fqTTS.openAIVoice)
	format := a.fqTTSFormatValue()
	speed := a.fqTTSSpeedValue()
	cacheDir := strings.TrimSpace(a.fqTTS.cacheDir)
	lim := a.fqTTSCacheLimitMBValue()
	fbOff := a.fqTTS.fallbackSystemOff

	var fbPtr *bool
	if fbOff {
		v := false
		fbPtr = &v
	}
	var limPtr *int
	if lim != tts.DefaultCacheLimitMB {
		v := lim
		limPtr = &v
	}
	out := fqTTSSettingsJSON{
		Provider:        onOff(prov == tts.ProviderSystem, "", prov),
		FanqieToneID:    onOff(toneID == fq.DefaultAudioToneID, int64(0), toneID),
		FanqieStreamTTS: streamTTS,
		SystemVoice:     sysVoice,
		OpenAIBaseURL:   baseURL,
		OpenAIModel:     model,
		OpenAIVoice:     voice,
		OpenAIFormat:    onOff(format == tts.DefaultOpenAIFormat, "", format),
		Speed:           onOff(speed == tts.DefaultSpeed, 0.0, speed),
		FallbackSystem:  fbPtr,
		CacheDir:        cacheDir,
		CacheLimitMB:    limPtr,
	}
	if out.Provider == "" && out.FanqieToneID == 0 && !out.FanqieStreamTTS && out.SystemVoice == "" && out.OpenAIBaseURL == "" &&
		out.OpenAIModel == "" && out.OpenAIVoice == "" && out.OpenAIFormat == "" &&
		out.Speed == 0 && out.FallbackSystem == nil && out.CacheDir == "" && out.CacheLimitMB == nil {
		return nil
	}
	return &out
}

func (a *app) fqTTSProviderValue() string {
	return tts.NormalizeProvider(a.fqTTS.provider)
}

func (a *app) fqTTSFanqieToneIDValue() int64 {
	if a.fqTTS.fanqieToneID > 0 {
		return a.fqTTS.fanqieToneID
	}
	return fq.DefaultAudioToneID
}

func (a *app) fqTTSFormatValue() string {
	return tts.NormalizeFormat(a.fqTTS.openAIFormat)
}

func (a *app) fqTTSSpeedValue() float64 {
	return tts.ClampSpeed(a.fqTTS.speed)
}

func (a *app) fqTTSFallbackEnabled() bool {
	return !a.fqTTS.fallbackSystemOff
}

func (a *app) fqTTSCacheLimitMBValue() int {
	if !a.fqTTS.cacheLimitSet {
		return tts.DefaultCacheLimitMB
	}
	return tts.ClampCacheLimitMB(a.fqTTS.cacheLimitMB)
}

func (a *app) fqTTSDefaultCacheDir() string {
	base := a.fqDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, fqTTSCacheSubdir)
}

func (a *app) fqTTSResolvedCacheDir() string {
	if custom := strings.TrimSpace(a.fqTTS.cacheDir); custom != "" {
		return filepath.Clean(custom)
	}
	return a.fqTTSDefaultCacheDir()
}

func fqTTSSpeedLabel(speed float64) string {
	s := tts.ClampSpeed(speed)
	txt := fmt.Sprintf("%.2f", s)
	txt = strings.TrimSuffix(txt, "0")
	if strings.HasSuffix(txt, ".") {
		txt += "0"
	}
	return txt + "x"
}

func fqTTSNextSpeed(cur float64) float64 {
	cur = tts.ClampSpeed(cur)
	for _, p := range tts.SpeedPresets {
		if p > cur+0.01 {
			return p
		}
	}
	return tts.SpeedPresets[0]
}

func fqTTSFormatClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int64(d / time.Second)
	hrs := totalSec / 3600
	mins := (totalSec % 3600) / 60
	secs := totalSec % 60
	if hrs > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hrs, mins, secs)
	}
	return fmt.Sprintf("%02d:%02d", mins, secs)
}

// --- Fanqie official whole-chapter AI reading adapter ---

type fqFanqieChapterSource struct {
	svc *fq.Service
}

func (s fqFanqieChapterSource) ID() string { return tts.ProviderFanqie }

func (s fqFanqieChapterSource) ResolveChapter(ctx context.Context, ch tts.ChapterInput, toneID int64) (tts.ChapterAudio, error) {
	if ch.SourceID != "" && ch.SourceID != fq.BuiltinSourceID {
		return tts.ChapterAudio{}, errors.New("仅番茄小说书库支持官方智能朗读")
	}
	if s.svc == nil {
		return tts.ChapterAudio{}, fq.ErrUnavailable
	}
	if toneID <= 0 {
		toneID = fq.DefaultAudioToneID
	}

	tpCh := make(chan *fq.AudioTimePointSet, 1)
	tpCtx, tpCancel := context.WithTimeout(ctx, 4*time.Second)
	defer tpCancel()
	go func() {
		set, err := s.svc.AudioTimePoints(tpCtx, ch.BookID, ch.ItemID, toneID)
		if err != nil {
			tpCh <- nil
			return
		}
		tpCh <- set
	}()

	info, err := s.svc.AudioPlayInfo(ctx, ch.BookID, ch.ItemID, toneID)
	if errors.Is(err, fq.ErrNoChapterAudio) {
		return tts.ChapterAudio{}, fmt.Errorf("%w: %w", tts.ErrNoChapterAudio, err)
	}
	if err != nil {
		return tts.ChapterAudio{}, err
	}

	var paraStartMS map[int]int64
	select {
	case set := <-tpCh:
		paraStartMS = fqExtractParaStartMS(ch.BookID, set)
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
	}

	return tts.ChapterAudio{
		StreamURL:   info.MainURL,
		BackupURL:   info.BackupURL,
		DecryptKey:  info.DecryptKey,
		Duration:    info.Duration,
		Loudness:    info.Loudness,
		Peak:        info.Peak,
		ToneID:      info.ToneID,
		ToneLabel:   info.ToneTitle,
		ParaStartMS: paraStartMS,
	}, nil
}

func fqExtractParaStartMS(bookID string, tp *fq.AudioTimePointSet) map[int]int64 {
	if tp == nil || len(tp.Points) == 0 {
		return nil
	}
	if tp.AudioBookID != "" && tp.AudioBookID != strings.TrimSpace(bookID) {
		return nil
	}
	out := make(map[int]int64, len(tp.Points))
	for _, pt := range tp.Points {
		if pt.Para < 0 || pt.StartTimeMS < 0 {
			continue
		}
		if _, exists := out[pt.Para]; !exists {
			out[pt.Para] = pt.StartTimeMS
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type fqStreamFallbackError struct {
	reason string
	err    error
}

func (e fqStreamFallbackError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return e.reason
}

func (e fqStreamFallbackError) Unwrap() error { return e.err }

func (e fqStreamFallbackError) StreamFallbackReason() string { return e.reason }

type fqFanqieStreamSource struct {
	svc *fq.Service
}

func (s fqFanqieStreamSource) ID() string { return tts.ProviderFanqie }

func (s fqFanqieStreamSource) FetchBatch(ctx context.Context, ch tts.ChapterInput, toneID int64, taskID string) (tts.StreamBatch, error) {
	if ch.SourceID != "" && ch.SourceID != fq.BuiltinSourceID {
		return tts.StreamBatch{}, errors.New("仅番茄小说书库支持官方智能朗读")
	}
	if s.svc == nil {
		return tts.StreamBatch{}, fq.ErrUnavailable
	}
	if toneID <= 0 {
		toneID = fq.DefaultAudioToneID
	}

	resp, err := s.svc.StreamTTSItem(ctx, fq.StreamTTSRequest{
		BookID: ch.BookID,
		ItemID: ch.ItemID,
		ToneID: toneID,
		TaskID: taskID,
	})
	if err != nil {
		switch {
		case errors.Is(err, fq.ErrAuthRequired):
			return tts.StreamBatch{}, fqStreamFallbackError{reason: tts.StreamFallbackAuth, err: err}
		case errors.Is(err, fq.ErrStreamTTSAccountGate):
			return tts.StreamBatch{}, fqStreamFallbackError{reason: tts.StreamFallbackGate, err: err}
		default:
			return tts.StreamBatch{}, err
		}
	}

	batch := tts.StreamBatch{
		ToneID:    resp.ToneID,
		ToneLabel: resp.ToneTitle,
	}
	if resp.OffAudio != nil && strings.TrimSpace(resp.OffAudio.MainURL) != "" {
		off := resp.OffAudio
		offToneID := off.ToneID
		if offToneID <= 0 {
			offToneID = resp.ToneID
		}
		offToneLabel := off.ToneTitle
		if offToneLabel == "" {
			offToneLabel = resp.ToneTitle
		}
		batch.OffAudio = &tts.ChapterAudio{
			StreamURL:  off.MainURL,
			BackupURL:  off.BackupURL,
			DecryptKey: off.DecryptKey,
			Duration:   off.Duration,
			Loudness:   off.Loudness,
			Peak:       off.Peak,
			ToneID:     offToneID,
			ToneLabel:  offToneLabel,
		}
	}
	if sa := resp.StreamAudio; sa != nil {
		batch.TaskID = sa.TaskID
		batch.DecryptKey = sa.DecryptKey
		batch.IsEnd = sa.IsEnd
		if sa.ReqGapMS > 0 {
			batch.ReqGap = time.Duration(sa.ReqGapMS) * time.Millisecond
		}
		if sa.PredictAudioDurationMS > 0 {
			batch.PredictTotalDuration = time.Duration(sa.PredictAudioDurationMS) * time.Millisecond
		}
		if len(sa.Segments) > 0 {
			batch.Segments = make([]tts.StreamSegment, 0, len(sa.Segments))
			for _, seg := range sa.Segments {
				durMS := seg.DurationMS
				if durMS <= 0 {
					durMS = seg.PredictDurationMS
				}
				if durMS < 0 {
					durMS = 0
				}
				ts := tts.StreamSegment{
					PartNo:        seg.PartNo,
					SentenceIndex: seg.SentenceIndex,
					URL:           seg.URL,
					Duration:      time.Duration(durMS) * time.Millisecond,
				}
				if seg.SentencePart != nil {
					ts.ParaIndex = seg.SentencePart.ParaIndex
					ts.HasParaIndex = seg.SentencePart.HasParaIndex
					ts.Text = seg.SentencePart.Text
				}
				batch.Segments = append(batch.Segments, ts)
			}
		}
	}
	if resp.UserSelectPoint != nil && resp.UserSelectPoint.TTSSentenceIndex > 0 {
		batch.StartSentenceIndex = resp.UserSelectPoint.TTSSentenceIndex
	}
	return batch, nil
}

type fqMusicChapterPlayer struct {
	m *media.Music
}

func (p fqMusicChapterPlayer) Play()                   { p.m.Play() }
func (p fqMusicChapterPlayer) Pause()                  { p.m.Pause() }
func (p fqMusicChapterPlayer) Close()                  { p.m.Close() }
func (p fqMusicChapterPlayer) Seek(at time.Duration)   { p.m.Seek(at) }
func (p fqMusicChapterPlayer) SetSpeed(rate float64)   { p.m.SetSpeed(rate) }
func (p fqMusicChapterPlayer) SetVolume(v float64)     { p.m.SetVolume(v) }
func (p fqMusicChapterPlayer) Position() time.Duration { return p.m.Position() }
func (p fqMusicChapterPlayer) Duration() time.Duration { return p.m.Duration() }
func (p fqMusicChapterPlayer) Ended() bool             { return p.m.Ended() }
func (p fqMusicChapterPlayer) Err() error              { return p.m.Err() }

func (a *app) fqTTSChapterPlayerFactory(f *fqApp) tts.ChapterPlayerFactory {
	if a.fqTTS.newChapterPlayer != nil {
		return a.fqTTS.newChapterPlayer
	}
	loudnessNorm := a.loudnessNorm
	var svc *fq.Service
	if f != nil {
		svc = f.svc
	}
	return func(ctx context.Context, audio tts.ChapterAudio) (tts.ChapterPlayer, error) {
		opts := media.StreamOptions{
			Headers:      audio.Headers,
			DecryptKey:   audio.DecryptKey,
			LoudnessNorm: loudnessNorm,
		}
		if svc != nil {
			opts.Client = svc.MediaClient()
		}
		if backup := strings.TrimSpace(audio.BackupURL); backup != "" {
			opts.FallbackSources = []string{backup}
		}
		if audio.Loudness != 0 || audio.Peak != 0 {
			opts.Loudness = media.NewLoudnessMeta(audio.Loudness, audio.Peak)
		}
		m, err := media.OpenAudio(ctx, audio.StreamURL, opts)
		if err != nil {
			return nil, err
		}
		return fqMusicChapterPlayer{m: m}, nil
	}
}

// --- SecretStore helpers (OpenAI TTS API key stays out of settings.json) ---

func (a *app) fqTTSSecretStore() fq.SecretStore {
	if a.fq != nil {
		return a.fq.secretStore()
	}
	if a.fqTTS.keyStore == nil {
		a.fqTTS.keyStore = a.fqNewSecretStore()
	}
	return a.fqTTS.keyStore
}

func (a *app) fqTTSEnsureKeyLoaded(after func()) {
	if a.fqTTS.keyLoaded {
		if after != nil {
			after()
		}
		return
	}
	if a.fqTTS.keyBusy {
		return
	}
	store := a.fqTTSSecretStore()
	a.fqTTS.keyBusy = true
	var got string
	a.fqRunSecretOp(store, func() error {
		v, err := store.Get(fqTTSOpenAIKeyName)
		if errors.Is(err, fq.ErrSecretNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		got = strings.TrimSpace(v)
		return nil
	}, func(err error) {
		a.fqTTS.keyBusy = false
		a.fqTTS.keyLoaded = true
		if err != nil {
			a.fqTTS.keyErr = err.Error()
		} else {
			a.fqTTS.keyErr = ""
			a.fqTTS.keyValue = got
			a.fqTTS.hasKey = got != ""
		}
		if after != nil {
			after()
		}
	})
}

func (a *app) fqTTSSaveAPIKey() {
	typed := strings.TrimSpace(a.fqTTS.keyDraft)
	if typed == "" {
		a.toast = "请先输入 API Key"
		return
	}
	store := a.fqTTSSecretStore()
	a.fqTTS.keyBusy = true
	a.fqRunSecretOp(store, func() error {
		return store.Set(fqTTSOpenAIKeyName, typed)
	}, func(err error) {
		a.fqTTS.keyBusy = false
		if err != nil {
			a.fqTTS.keyErr = err.Error()
			a.toast = "保存 API Key 失败：" + err.Error()
			return
		}
		a.fqTTS.keyErr = ""
		a.fqTTS.keyLoaded = true
		a.fqTTS.keyValue = typed
		a.fqTTS.hasKey = true
		a.fqTTS.keyDraft = ""
		a.fqTTSReconfigureIfReady()
		a.toast = "听书 API Key 已保存至系统钥匙串"
	})
}

func (a *app) fqTTSClearAPIKey() {
	store := a.fqTTSSecretStore()
	a.fqTTS.keyBusy = true
	a.fqRunSecretOp(store, func() error {
		err := store.Delete(fqTTSOpenAIKeyName)
		if errors.Is(err, fq.ErrSecretNotFound) {
			return nil
		}
		return err
	}, func(err error) {
		a.fqTTS.keyBusy = false
		if err != nil {
			a.fqTTS.keyErr = err.Error()
			a.toast = "清除 API Key 失败：" + err.Error()
			return
		}
		a.fqTTS.keyErr = ""
		a.fqTTS.keyLoaded = true
		a.fqTTS.keyValue = ""
		a.fqTTS.hasKey = false
		a.fqTTS.keyDraft = ""
		a.fqTTSReconfigureIfReady()
		a.toast = "已清除听书 API Key"
	})
}

// --- Provider, cache, and engine lifecycle ---

func (a *app) fqTTSBuildProvider(id string) tts.Provider {
	cfg := tts.OpenAIConfig{
		BaseURL: strings.TrimSpace(a.fqTTS.openAIBaseURL),
		APIKey:  a.fqTTS.keyValue,
		Model:   fqFirstNonEmpty(a.fqTTS.openAIModel, tts.DefaultOpenAIModel),
		Voice:   fqFirstNonEmpty(a.fqTTS.openAIVoice, tts.DefaultOpenAIVoice),
		Format:  a.fqTTSFormatValue(),
	}
	if a.fqTTS.newProvider != nil {
		return a.fqTTS.newProvider(id, cfg)
	}
	if id == tts.ProviderOpenAI {
		return tts.NewOpenAIProvider(cfg)
	}
	return tts.NewSystemProvider()
}

func (a *app) fqTTSEnsureCache(f *fqApp) *tts.Cache {
	dir := a.fqTTSResolvedCacheDir()
	limitBytes := int64(a.fqTTSCacheLimitMBValue()) << 20
	if f != nil {
		if f.tts.cache != nil && f.tts.cacheDir == dir {
			if f.tts.cacheLimitBytes != limitBytes {
				_ = f.tts.cache.SetLimitBytes(limitBytes)
				f.tts.cacheLimitBytes = limitBytes
			}
			a.fqTTS.stats = f.tts.cache.Stats()
			a.fqTTS.statsLoaded = true
			return f.tts.cache
		}
		c, err := tts.NewCache(dir, limitBytes, nil)
		if err != nil {
			return nil
		}
		f.tts.cache = c
		f.tts.cacheDir = dir
		f.tts.cacheLimitBytes = limitBytes
		a.fqTTS.stats = c.Stats()
		a.fqTTS.statsLoaded = true
		return c
	}
	c, err := tts.NewCache(dir, limitBytes, nil)
	if err != nil {
		return nil
	}
	a.fqTTS.stats = c.Stats()
	a.fqTTS.statsLoaded = true
	return c
}

func (a *app) fqTTSRefreshCacheStats() {
	a.fqTTSEnsureCache(a.fq)
}

func (a *app) fqTTSClearCache() {
	c := a.fqTTSEnsureCache(a.fq)
	if c == nil {
		a.toast = "清除听书缓存失败"
		return
	}
	if err := c.Clear(); err != nil {
		a.toast = "清除听书缓存失败：" + err.Error()
		return
	}
	a.fqTTS.stats = c.Stats()
	a.fqTTS.statsLoaded = true
	a.toast = "已清除听书音频缓存"
}

func (a *app) fqTTSApplyCacheDir(dir string) {
	a.fqTTS.cacheDir = strings.TrimSpace(dir)
	a.fqTTS.cacheDirDraft = a.fqTTS.cacheDir
	a.fqTTS.cacheDirInit = true
	if a.fq != nil {
		a.fq.tts.cache = nil
	}
	a.fqTTSEnsureCache(a.fq)
	a.fqTTSReconfigureIfReady()
	if a.fqTTS.cacheDir == "" {
		a.toast = "听书缓存目录已恢复默认"
	} else {
		a.toast = "听书缓存目录已更新"
	}
}

func (a *app) fqTTSLoadSystemVoices(force bool) {
	if a.fqTTS.voicesLoading || (a.fqTTS.voicesLoaded && !force) {
		return
	}
	prov := a.fqTTSBuildProvider(tts.ProviderSystem)
	a.fqTTS.voicesLoading = true
	a.fqTTS.voicesErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqTTSVoiceTimeout)
		defer cancel()
		voices, err := prov.ListVoices(ctx)
		a.post(func() {
			a.fqTTS.voicesLoading = false
			a.fqTTS.voicesLoaded = true
			if err != nil {
				a.fqTTS.voicesErr = err.Error()
				return
			}
			a.fqTTS.voices = voices
		})
	}()
}

func (a *app) fqTTSLoadBookTones(f *fqApp, bookID string, force bool) {
	if f == nil || f.svc == nil {
		return
	}
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return
	}
	if f.tts.tonesLoading && f.tts.tonesBookID == bookID {
		return
	}
	if !force && f.tts.tonesBookID == bookID && len(f.tts.tones) > 0 {
		return
	}
	if f.tts.tonesBookID != bookID {
		f.tts.tones = nil
	}
	f.tts.tonesBookID = bookID
	f.tts.tonesLoading = true
	f.tts.tonesErr = ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqTTSVoiceTimeout)
		defer cancel()
		info, err := svc.AudioToneInfo(ctx, bookID)
		a.post(func() {
			if a.fq != f || f.reader.bookID != bookID || f.tts.tonesBookID != bookID {
				return
			}
			f.tts.tonesLoading = false
			if err != nil {
				f.tts.tonesErr = err.Error()
				return
			}
			f.tts.tonesErr = ""
			if info != nil && len(info.TTSTones) > 0 {
				f.tts.tones = info.TTSTones
			} else {
				f.tts.tones = nil
			}
		})
	}()
}

func (a *app) fqTTSSelectFanqieTone(f *fqApp, toneID int64) {
	if toneID <= 0 {
		toneID = fq.DefaultAudioToneID
	}
	sameActive := a.fqTTSProviderValue() == tts.ProviderFanqie &&
		a.fqTTSFanqieToneIDValue() == toneID &&
		f != nil && f.tts.state.Active && f.tts.state.ChapterAudio &&
		f.tts.state.ToneID == toneID && f.tts.state.ErrMsg == "" && !f.tts.state.UsingFallback
	a.fqTTS.provider = tts.ProviderFanqie
	a.fqTTS.fanqieToneID = toneID
	if f != nil {
		f.tts.toneMenuOpen = false
	}
	a.saveSettings()
	if sameActive {
		return
	}
	if f != nil && a.fq == f && a.fqTTSActiveForReader(f, &f.reader) {
		para := f.tts.state.ParaIdx
		if !f.tts.state.Active {
			para = f.reader.currentParagraphIndex()
		}
		a.fqTTSStartFromReader(para)
		return
	}
	a.fqTTSReconfigureIfReady()
}

func (a *app) fqTTSSelectSystemProvider(f *fqApp) {
	sameActive := a.fqTTSProviderValue() == tts.ProviderSystem &&
		f != nil && f.tts.state.Active && !f.tts.state.ChapterAudio && f.tts.state.ErrMsg == ""
	a.fqTTS.provider = tts.ProviderSystem
	if f != nil {
		f.tts.toneMenuOpen = false
	}
	a.saveSettings()
	if sameActive {
		return
	}
	if f != nil && a.fq == f && a.fqTTSActiveForReader(f, &f.reader) {
		para := f.tts.state.ParaIdx
		if !f.tts.state.Active {
			para = f.reader.currentParagraphIndex()
		}
		a.fqTTSStartFromReader(para)
		return
	}
	a.fqTTSReconfigureIfReady()
}

func (a *app) fqTTSSetFanqieStreamTTS(f *fqApp, enabled bool) {
	if a.fqTTS.fanqieStreamTTS == enabled {
		return
	}
	a.fqTTS.fanqieStreamTTS = enabled
	a.saveSettings()
	if f != nil && a.fq == f && a.fqTTSProviderValue() == tts.ProviderFanqie && a.fqTTSActiveForReader(f, &f.reader) {
		para := f.tts.state.ParaIdx
		if !f.tts.state.Active {
			para = f.reader.currentParagraphIndex()
		}
		a.fqTTSStartFromReader(para)
		return
	}
	a.fqTTSReconfigureIfReady()
}

func (a *app) fqTTSEngineOptions(f *fqApp) tts.EngineOptions {
	provID := a.fqTTSProviderValue()
	var primary tts.Provider
	var fallback tts.Provider
	var streamSource tts.StreamAudioSource
	var chapterSource tts.ChapterAudioSource
	var newChapterPlayer tts.ChapterPlayerFactory
	var toneID int64
	if provID == tts.ProviderFanqie && f != nil && f.svc != nil {
		chapterSource = fqFanqieChapterSource{svc: f.svc}
		streamSource = fqFanqieStreamSource{svc: f.svc}
		newChapterPlayer = a.fqTTSChapterPlayerFactory(f)
		toneID = a.fqTTSFanqieToneIDValue()
		fallback = a.fqTTSBuildProvider(tts.ProviderSystem)
	} else {
		primary = a.fqTTSBuildProvider(provID)
		if provID != tts.ProviderSystem {
			fallback = a.fqTTSBuildProvider(tts.ProviderSystem)
		}
	}
	voice := strings.TrimSpace(a.fqTTS.systemVoice)
	format := tts.FormatWAV
	if provID == tts.ProviderOpenAI {
		voice = fqFirstNonEmpty(a.fqTTS.openAIVoice, tts.DefaultOpenAIVoice)
		format = a.fqTTSFormatValue()
	}
	return tts.EngineOptions{
		Primary:          primary,
		Fallback:         fallback,
		FallbackSystem:   a.fqTTSFallbackEnabled(),
		Voice:            voice,
		FallbackVoice:    strings.TrimSpace(a.fqTTS.systemVoice),
		Format:           format,
		Cache:            a.fqTTSEnsureCache(f),
		NewPlayer:        a.fqTTS.newPlayer,
		StreamSource:     streamSource,
		StreamFirst:      a.fqTTS.fanqieStreamTTS,
		ChapterSource:    chapterSource,
		NewChapterPlayer: newChapterPlayer,
		ToneID:           toneID,
		Speed:            a.fqTTSSpeedValue(),
		OnState: func(st tts.State) {
			a.post(func() {
				a.fqTTSHandleState(f, st)
			})
		},
	}
}

func (a *app) fqTTSEnsureEngine(f *fqApp) *tts.Engine {
	opts := a.fqTTSEngineOptions(f)
	if f.tts.engine == nil {
		f.tts.engine = tts.NewEngine(opts)
	} else {
		f.tts.engine.Reconfigure(opts)
	}
	// NewEngine treats zero in its options as full volume.
	vol, _ := a.sound(modeFanqie)
	f.tts.engine.SetVolume(vol)
	return f.tts.engine
}

func (a *app) fqTTSReconfigureIfReady() {
	if a.fq != nil && a.fq.tts.engine != nil {
		a.fq.tts.engine.Reconfigure(a.fqTTSEngineOptions(a.fq))
	}
}

func (a *app) fqTTSHandleState(f *fqApp, st tts.State) {
	if a.fq != f {
		return
	}
	f.tts.state = st
	if f.tts.cache != nil {
		a.fqTTS.stats = f.tts.cache.Stats()
		a.fqTTS.statsLoaded = true
	}
	if st.StreamFallbackNotice {
		switch st.StreamFallbackReason {
		case tts.StreamFallbackAuth:
			a.toast = "未登录番茄账号，已切换整章官方朗读"
		case tts.StreamFallbackGate:
			a.toast = "当前账号暂未开放逐句流式合成，已切换整章官方朗读"
		default:
			a.toast = "逐句流式合成暂不可用，已切换整章官方朗读"
		}
	}
	if st.FallbackNotice {
		if a.fqTTSProviderValue() == tts.ProviderFanqie {
			a.toast = "官方智能朗读失败，已自动降级系统语音"
		} else {
			a.toast = "自定义音色失败，已自动降级系统语音"
		}
	}

	rd := &f.reader
	sameChapter := rd.chapter != nil &&
		st.SourceID == rd.sourceID &&
		st.BookID == rd.bookID &&
		st.ItemID == rd.itemID

	if st.Active && sameChapter {
		if f.tts.lastFollowedKey != st.ItemID || f.tts.lastFollowedPara != st.ParaIdx {
			f.tts.lastFollowedKey = st.ItemID
			f.tts.lastFollowedPara = st.ParaIdx
			rd.jumpToParagraph(st.ParaIdx, true, a.fqIsPagedMode())
		}
	}

	if st.ChapterDone && sameChapter {
		nb := fqReaderNeighbors(f, rd)
		if nb.nextID != "" {
			f.tts.autoStartSource = rd.sourceID
			f.tts.autoStartBook = rd.bookID
			f.tts.autoStartItem = nb.nextID
			a.fqOpenChapterAt(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder, 0, false, false)
			return
		}
		a.syncNowPlaying()
		a.toast = "本章已朗读完毕"
		return
	}

	a.syncNowPlaying()
}

// --- Playback actions & reader lifecycle hooks ---

func (a *app) fqTTSStartFromReader(startPara int) {
	f := a.fq
	if f == nil || f.reader.chapter == nil {
		a.toast = "暂无可朗读的正文"
		return
	}
	rd := &f.reader
	ch := rd.chapter
	if ch.Locked {
		a.toast = "当前章节未解锁，无法听书"
		return
	}
	if !fqTTSHasSpeakable(ch.Paragraphs) {
		a.toast = "暂无可朗读的正文"
		return
	}
	if a.fqTTSProviderValue() == tts.ProviderOpenAI && strings.TrimSpace(a.fqTTS.openAIBaseURL) == "" && !a.fqTTSFallbackEnabled() {
		a.toast = "请先在设置中填写自定义 TTS 接口地址"
		return
	}

	begin := func() {
		if a.fq != f || f.reader.chapter != ch {
			return
		}
		f.tts.autoStartSource = ""
		f.tts.autoStartBook = ""
		f.tts.autoStartItem = ""
		f.tts.lastFollowedKey = ""
		f.tts.lastFollowedPara = -1
		if a.fqTTSProviderValue() == tts.ProviderFanqie && (rd.sourceID == "" || rd.sourceID == fq.BuiltinSourceID) {
			a.fqTTSLoadBookTones(f, rd.bookID, false)
		}
		eng := a.fqTTSEnsureEngine(f)
		eng.Start(tts.ChapterInput{
			SourceID:   rd.sourceID,
			BookID:     rd.bookID,
			BookName:   ch.BookName,
			ItemID:     rd.itemID,
			Title:      ch.Title,
			Order:      rd.order,
			Paragraphs: ch.Paragraphs,
		}, startPara)
	}

	if a.fqTTSProviderValue() == tts.ProviderOpenAI && !a.fqTTS.keyLoaded {
		a.fqTTSEnsureKeyLoaded(begin)
		return
	}
	begin()
}

func (a *app) fqTTSToggle() {
	if a.fq == nil || a.fq.tts.engine == nil || !a.fq.tts.state.Active {
		if a.fq != nil && a.fq.reader.chapter != nil {
			a.fqTTSStartFromReader(a.fq.reader.currentParagraphIndex())
		}
		return
	}
	a.fq.tts.engine.Toggle()
}

func (a *app) fqTTSPause() {
	if a.fq != nil && a.fq.tts.engine != nil {
		a.fq.tts.engine.Pause()
	}
}

func (a *app) fqTTSResume() {
	if a.fq != nil && a.fq.tts.engine != nil {
		a.fq.tts.engine.Resume()
	}
}

func (a *app) fqTTSStop() {
	if a.fq == nil {
		return
	}
	a.fq.tts.autoStartSource = ""
	a.fq.tts.autoStartBook = ""
	a.fq.tts.autoStartItem = ""
	a.fq.tts.lastFollowedKey = ""
	a.fq.tts.lastFollowedPara = -1
	a.fq.tts.toneMenuOpen = false
	a.fq.tts.volumeOpen = false
	if a.fq.tts.engine != nil {
		a.fq.tts.engine.Stop()
	}
	a.fq.tts.state = tts.State{Speed: a.fqTTSSpeedValue()}
	a.syncNowPlaying()
}

func (a *app) fqTTSStepParagraph(delta int) {
	if a.fq == nil || a.fq.tts.engine == nil || !a.fq.tts.state.Active {
		return
	}
	a.fq.tts.engine.StepParagraph(delta)
}

func (a *app) fqTTSStepChapter(itemID string, order int) {
	if a.fq == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	rd := &a.fq.reader
	keepReading := a.fq.tts.state.Active && !a.fq.tts.state.Paused
	if keepReading {
		a.fq.tts.autoStartSource = rd.sourceID
		a.fq.tts.autoStartBook = rd.bookID
		a.fq.tts.autoStartItem = itemID
	} else {
		a.fq.tts.autoStartSource = ""
		a.fq.tts.autoStartBook = ""
		a.fq.tts.autoStartItem = ""
	}
	a.fqOpenChapterAt(rd.sourceID, rd.bookID, itemID, order, 0, false, false)
}

func (a *app) fqTTSSetSpeed(speed float64) {
	s := tts.ClampSpeed(speed)
	a.fqTTS.speed = s
	if a.fq != nil && a.fq.tts.engine != nil {
		a.fq.tts.engine.SetSpeed(s)
		a.fq.tts.state.Speed = s
		a.syncNowPlaying()
	}
}

// fqTTSOnChapterChanging stops active speech unless the incoming chapter was
// armed by TTS auto-advance or TTS prev/next chapter controls.
func (a *app) fqTTSOnChapterChanging(sourceID, bookID, itemID string) {
	if a.fq == nil {
		return
	}
	auto := a.fq.tts.autoStartItem != "" &&
		a.fq.tts.autoStartSource == sourceID &&
		a.fq.tts.autoStartBook == bookID &&
		a.fq.tts.autoStartItem == itemID
	if a.fq.tts.engine != nil {
		a.fq.tts.engine.Stop()
	}
	a.fq.tts.state = tts.State{Speed: a.fqTTSSpeedValue()}
	a.fq.tts.lastFollowedKey = ""
	a.fq.tts.lastFollowedPara = -1
	a.fq.tts.toneMenuOpen = false
	a.fq.tts.volumeOpen = false
	if !auto {
		a.fq.tts.autoStartSource = ""
		a.fq.tts.autoStartBook = ""
		a.fq.tts.autoStartItem = ""
		a.syncNowPlaying()
	}
}

// fqTTSOnChapterLoaded starts reading from paragraph 0 when auto-advance was armed.
func (a *app) fqTTSOnChapterLoaded(f *fqApp, rd *fqReaderState) {
	if a.fq != f || rd == nil || rd.chapter == nil {
		return
	}
	if f.tts.autoStartItem == "" ||
		f.tts.autoStartSource != rd.sourceID ||
		f.tts.autoStartBook != rd.bookID ||
		f.tts.autoStartItem != rd.itemID {
		return
	}
	f.tts.autoStartSource = ""
	f.tts.autoStartBook = ""
	f.tts.autoStartItem = ""
	if rd.chapter.Locked {
		a.syncNowPlaying()
		a.toast = "下一章未解锁，已停止听书"
		return
	}
	if !fqTTSHasSpeakable(rd.chapter.Paragraphs) {
		a.syncNowPlaying()
		return
	}
	a.fqTTSStartFromReader(0)
}

func (a *app) fqTTSOnChapterLoadError() {
	if a.fq == nil {
		return
	}
	if a.fq.tts.autoStartItem != "" {
		a.fq.tts.autoStartSource = ""
		a.fq.tts.autoStartBook = ""
		a.fq.tts.autoStartItem = ""
		a.syncNowPlaying()
	}
}

func (a *app) fqTTSActiveForReader(f *fqApp, rd *fqReaderState) bool {
	if f == nil || rd == nil {
		return false
	}
	st := f.tts.state
	if st.Active && st.SourceID == rd.sourceID && st.BookID == rd.bookID && st.ItemID == rd.itemID {
		return true
	}
	return f.tts.autoStartItem != "" &&
		f.tts.autoStartSource == rd.sourceID &&
		f.tts.autoStartBook == rd.bookID &&
		f.tts.autoStartItem == rd.itemID
}

// fqTTSHighlightPara returns the paragraph index to highlight inside fqReaderBody.
func (a *app) fqTTSHighlightPara(f *fqApp, rd *fqReaderState) (int, bool) {
	if f == nil || rd == nil || rd.chapter == nil {
		return -1, false
	}
	st := f.tts.state
	if !st.Active || st.SourceID != rd.sourceID || st.BookID != rd.bookID || st.ItemID != rd.itemID {
		return -1, false
	}
	if st.ParaIdx < 0 || st.ParaIdx >= len(rd.trimmedParas) {
		return -1, false
	}
	return st.ParaIdx, true
}

func fqTTSHasSpeakable(paras []string) bool {
	for _, p := range paras {
		if tts.NormalizeText(p) != "" {
			return true
		}
	}
	return false
}

func fqTTSNeighborSpeakable(paras []string, cur int) (hasPrev, hasNext bool) {
	for i := cur - 1; i >= 0; i-- {
		if tts.NormalizeText(paras[i]) != "" {
			hasPrev = true
			break
		}
	}
	for i := cur + 1; i < len(paras); i++ {
		if tts.NormalizeText(paras[i]) != "" {
			hasNext = true
			break
		}
	}
	return hasPrev, hasNext
}

// --- System media controls (#786): 番茄听书 read in MyFanqie ---

// fqTTSMediaSession is 番茄听书 as the system's media controls show it,
// while MyFanqie shows: what it reads, or the next chapter it goes on to.
// Next and previous go a paragraph on or back, then to the chapter beside.
func (a *app) fqTTSMediaSession() (mediaSession, bool) {
	f := a.fq
	if f == nil || a.mode != modeFanqie {
		return mediaSession{}, false
	}
	st := f.tts.state
	if !(st.Active && !st.ChapterDone || f.tts.autoStartItem != "") {
		return mediaSession{}, false
	}
	title, artist := tl("阅读"), tl("番茄小说")
	if ch := f.reader.chapter; ch != nil {
		title = firstNonEmptyStr(strings.TrimSpace(ch.Title), title)
		artist = firstNonEmptyStr(strings.TrimSpace(ch.BookName), artist)
	}
	hasPrev, hasNext := fqTTSNeighborSpeakable(f.reader.trimmedParas, st.ParaIdx)
	nb := fqReaderNeighbors(f, &f.reader)
	playing := !st.Paused
	return mediaSession{
		title: title, artist: artist, rate: tts.ClampSpeed(st.Speed), playing: playing,
		toggle: func() {
			if playing {
				a.fqTTSPause()
			} else {
				a.fqTTSResume()
			}
		},
		stop: a.fqTTSStop,
		step: func(d int) {
			switch {
			case d > 0 && hasNext, d < 0 && hasPrev:
				a.fqTTSStepParagraph(d)
			case d > 0:
				a.fqTTSStepChapter(nb.nextID, nb.nextOrder)
			default:
				a.fqTTSStepChapter(nb.prevID, nb.prevOrder)
			}
		},
		canPrev: hasPrev || nb.prevID != "", canNext: hasNext || nb.nextID != "",
	}, true
}

// --- Reader toolbar button & floating bottom TTS bar ---

func (a *app) fqTTSBarButton(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, compact bool) {
	active := a.fqTTSActiveForReader(f, rd)
	if fqReaderBarBtn(c.Key("fq-rd-btn-tts"), rp, fqIconTTS, "听书", active, compact).Clicked() {
		if active {
			a.fqTTSToggle()
		} else {
			a.fqTTSStartFromReader(rd.currentParagraphIndex())
		}
	}
}

func (a *app) fqTTSFloatingBar(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, winW float32) {
	if f == nil || rd == nil {
		return
	}
	if !a.fqTTSActiveForReader(f, rd) {
		return
	}
	st := f.tts.state
	isBuiltinFanqie := rd.sourceID == "" || rd.sourceID == fq.BuiltinSourceID
	stacked := winW < 580
	maxBarW := onOff(st.StreamTTS, float32(668), float32(620))
	barW := min(maxBarW, max(272, winW-24))
	leftX := max(float32(12), (winW-barW)/2)

	hasPrevPara, hasNextPara := fqTTSNeighborSpeakable(rd.trimmedParas, st.ParaIdx)
	curPara := st.ParaIdx + 1
	totalParas := max(1, st.TotalParas)
	if !st.Active {
		curPara = 1
		totalParas = max(1, len(rd.trimmedParas))
	}

	dotCol := rp.accent
	statusTag := ""
	switch {
	case st.ErrMsg != "":
		dotCol = fqErrColor
		statusTag = "朗读失败"
	case st.Loading || !st.Active:
		dotCol = fqWarnColor
		statusTag = "生成中…"
	case st.Paused:
		dotCol = rp.faint
		statusTag = "已暂停"
	}

	statusGroup := func() {
		ui.Row(c.Key("fq-tts-status")).Gap(7).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
			ui.Text(c, tl(fmt.Sprintf("第 %d / %d 段", curPara, totalParas))).
				FontSize(12).FontWeight(600).TextColor(rp.strong).SingleLine().Shrink(0)
			if st.ChapterAudio && st.Duration > 0 && st.ErrMsg == "" {
				clock := fqTTSFormatClock(st.Position) + " / " + fqTTSFormatClock(st.Duration)
				rawText(c, clock).FontSize(11).TextColor(rp.muted).SingleLine().Shrink(0)
			}
			if statusTag != "" {
				ui.Text(c, tl(statusTag)).FontSize(11).
					TextColor(onOff(st.ErrMsg != "", fqErrColor, rp.muted)).SingleLine().Shrink(1).MinWidth(0)
			} else if st.UsingFallback {
				ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).
					Background(fqWarnColor.Alpha(0.14)).Shrink(0).Children(func() {
					ui.Text(c, tl("系统降级")).FontSize(10).FontWeight(600).TextColor(fqWarnColor).SingleLine()
				})
			} else if st.ChapterAudio && !st.Loading && !st.Paused && !stacked {
				if st.StreamTTS {
					ui.Row(c).Height(18).PaddingX(5).Radius(4).AlignItems(ui.Center).
						Background(rp.accent.Alpha(0.16)).Shrink(0).Children(func() {
						ui.Text(c, tl("流式")).FontSize(10).FontWeight(600).TextColor(rp.accent).SingleLine()
					})
				}
				if st.ToneLabel != "" {
					ui.Row(c).Height(18).PaddingX(6).Radius(4).AlignItems(ui.Center).
						Background(rp.accent.Alpha(0.12)).MinWidth(0).Shrink(1).Children(func() {
						rawText(c, st.ToneLabel).FontSize(10.5).FontWeight(600).TextColor(rp.accent).SingleLine().MinWidth(0).Shrink(1)
					})
				}
			}
		})
	}

	ctrlBtn := func(key string, icon *ui.SVG, size float32, label string, disabled bool, onClick func()) {
		b := ui.ButtonBase(c.Key(key)).Size(28, 28).Radius(7).Center().FocusRing(false).
			Disabled(disabled).Label(tl(label)).Tooltip(tl(label))
		if !disabled && b.Hovered() {
			b.Background(rp.hover)
		}
		ic := onOff(disabled, rp.faint.Alpha(0.5), onOff(b.Hovered(), rp.strong, rp.text))
		b.Children(func() {
			ui.Icon(c, icon).Size(size, size).TextColor(ic)
		})
		if !disabled && b.Clicked() {
			onClick()
		}
	}

	controlsGroup := func() {
		ui.Row(c.Key("fq-tts-controls")).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			ctrlBtn("fq-tts-prev-ch", fqIconSkipPrev, 13.5, "上一章", nb.prevID == "", func() {
				a.fqTTSStepChapter(nb.prevID, nb.prevOrder)
			})
			ctrlBtn("fq-tts-prev-para", iconBack, 13.5, "上一段", !st.Active || !hasPrevPara, func() {
				a.fqTTSStepParagraph(-1)
			})

			isPaused := st.Paused || st.ErrMsg != ""
			toggleIcon := onOff(isPaused, iconPlay, iconPause)
			toggleLabel := onOff(isPaused, "继续朗读", "暂停朗读")
			playBtn := ui.ButtonBase(c.Key("fq-tts-toggle")).Size(32, 32).Radius(16).Center().
				FocusRing(false).Background(rp.accent).Label(tl(toggleLabel)).Tooltip(tl(toggleLabel))
			if playBtn.Hovered() {
				playBtn.Opacity(0.9)
			}
			playBtn.Children(func() {
				ui.Icon(c, toggleIcon).Size(14, 14).TextColor(white)
			})
			if playBtn.Clicked() {
				a.fqTTSToggle()
			}

			ctrlBtn("fq-tts-next-para", iconNext, 13.5, "下一段", !st.Active || !hasNextPara, func() {
				a.fqTTSStepParagraph(1)
			})
			ctrlBtn("fq-tts-next-ch", fqIconSkipNext, 13.5, "下一章", nb.nextID == "", func() {
				a.fqTTSStepChapter(nb.nextID, nb.nextOrder)
			})

			if isBuiltinFanqie {
				tb := ui.ButtonBase(c.Key("fq-tts-tone-btn")).Size(28, 28).Radius(7).Center().FocusRing(false).
					Label(tl("切换音色")).Tooltip(tl("切换音色"))
				if f.tts.toneMenuOpen {
					tb.Background(rp.accent.Alpha(0.14))
				} else if tb.Hovered() {
					tb.Background(rp.hover)
				}
				ic := onOff(f.tts.toneMenuOpen, rp.accent, onOff(tb.Hovered(), rp.strong, rp.text))
				tb.Children(func() {
					ui.Icon(c, fqIconVoice).Size(13.5, 13.5).TextColor(ic)
				})
				if tb.Clicked() {
					f.tts.toneMenuOpen = !f.tts.toneMenuOpen
					if f.tts.toneMenuOpen {
						f.tts.volumeOpen = false
						a.fqTTSLoadBookTones(f, rd.bookID, false)
					}
				}
			}

			vol, _ := a.sound(modeFanqie)
			vb := ui.ButtonBase(c.Key("fq-tts-volume-btn")).Size(28, 28).Radius(7).Center().FocusRing(false).
				Label(tl("音量")).Tooltip(tl("音量"))
			if f.tts.volumeOpen {
				vb.Background(rp.accent.Alpha(0.14))
			} else if vb.Hovered() {
				vb.Background(rp.hover)
			}
			vic := onOff(f.tts.volumeOpen, rp.accent, onOff(vb.Hovered(), rp.strong, rp.text))
			if vol <= 0.001 && !f.tts.volumeOpen {
				vic = fqWarnColor
			}
			vb.Children(func() {
				ui.Icon(c, onOff(vol <= 0.001, iconMuted, iconVolume)).Size(15, 15).TextColor(vic)
			})
			if vb.Clicked() {
				f.tts.volumeOpen = !f.tts.volumeOpen
				if f.tts.volumeOpen {
					f.tts.toneMenuOpen = false
				}
			}

			speedText := fqTTSSpeedLabel(a.fqTTSSpeedValue())
			spd := ui.ButtonBase(c.Key("fq-tts-speed")).Size(54, 26).Radius(13).
				Center().FocusRing(false).Border(1, rp.hairline).Background(rp.chrome).
				Label(tl("切换语速")).Tooltip(tl("切换语速"))
			if spd.Hovered() {
				spd.Background(rp.hover)
			}
			spd.Children(func() {
				rawText(c, speedText).FontSize(11.5).FontWeight(600).TextColor(rp.strong).SingleLine()
			})
			if spd.Clicked() {
				a.fqTTSSetSpeed(fqTTSNextSpeed(a.fqTTSSpeedValue()))
			}

			ui.Box(c).Width(1).Height(16).Margin(0, 2, 0, 2).Background(rp.hairline)

			ctrlBtn("fq-tts-stop", iconClose, 13, "停止听书", false, func() {
				a.fqTTSStop()
			})
		})
	}

	card := ui.Column(c.Key("fq-tts-bar")).Absolute().Bottom(12).Left(leftX).Width(barW).
		Padding(8, 12).Gap(6).Radius(14).ZIndex(30).
		Background(rp.popover).Border(1, rp.accent.Alpha(0.28)).Shadow(0, 10, 28, -6, rp.shadow)
	card.Children(func() {
		if stacked {
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(statusGroup)
			ui.Row(c).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Children(controlsGroup)
		} else {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(statusGroup)
				controlsGroup()
			})
		}
		if st.ErrMsg != "" {
			rawText(c, st.ErrMsg).FontSize(11).TextColor(fqErrColor).MaxLines(2)
		}
	})

	if isBuiltinFanqie && f.tts.toneMenuOpen {
		a.fqTTSTonePopover(c, f, rd, rp, leftX, barW, winW, stacked)
	}
	if f.tts.volumeOpen {
		a.fqTTSVolumePopover(c, rp, leftX, barW, winW, stacked)
	}
}

// fqTTSSetVolume sets the sound of the pane 番茄 shows in: the side pane's
// while 分屏 puts it there, else the window's.
func (a *app) fqTTSSetVolume(v float64, muted bool) {
	if a.split.on && a.split.side == modeFanqie {
		a.setSideVolume(v, muted)
		return
	}
	a.setVolume(v, muted)
}

func (a *app) fqTTSVolumePopover(c *ui.Context, rp fqReaderPalette, leftX, barW, winW float32, stacked bool) {
	popW := min(float32(240), max(200, winW-24))
	popLeft := max(float32(12), leftX+barW-popW)
	popBottom := onOff(stacked, float32(98), float32(66))
	vol, muted := a.sound(modeFanqie)
	silent := muted || vol <= 0.001

	ui.Row(c.Key("fq-tts-volume-popover")).Absolute().Bottom(popBottom).Left(popLeft).Width(popW).ZIndex(35).
		Padding(8, 10).Gap(8).Radius(12).AlignItems(ui.Center).Background(rp.popover).Border(1, rp.hairline).
		Shadow(0, 10, 28, -6, rp.shadow).Children(func() {
		mb := ui.ButtonBase(c.Key("fq-tts-volume-mute")).Size(26, 26).Radius(6).Center().FocusRing(false).Shrink(0).
			Label(tl(onOff(silent, "取消静音", "静音"))).Tooltip(tl(onOff(silent, "取消静音", "静音")))
		if mb.Hovered() {
			mb.Background(rp.hover)
		}
		mb.Children(func() {
			ui.Icon(c, onOff(silent, iconMuted, iconVolume)).Size(15, 15).TextColor(onOff(silent, fqWarnColor, rp.text))
		})
		if mb.Clicked() {
			if silent {
				v := a.volume
				if a.split.on && a.split.side == modeFanqie {
					v = a.sideVolume()
				}
				if v <= 0.01 {
					v = 0.7
				}
				a.fqTTSSetVolume(v, false)
			} else {
				a.fqTTSSetVolume(vol, true)
			}
		}
		v := vol
		if ui.Slider(c.Key("fq-tts-volume-slider"), &v, 0, 1).Step(0.01).Grow(1).MinWidth(0).Label(tl("音量大小")).Changed() {
			a.fqTTSSetVolume(v, false)
		}
		rawText(c, fmt.Sprint(int(math.Round(vol*100)))).FontSize(11.5).FontWeight(600).TextColor(rp.strong).
			SingleLine().Width(26).Shrink(0)
	})
}

func (a *app) fqTTSTonePopover(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, leftX, barW, winW float32, stacked bool) {
	st := f.tts.state
	popW := min(float32(272), max(220, winW-24))
	popLeft := max(float32(12), leftX+barW-popW)
	popBottom := onOff(stacked, float32(98), float32(66))

	tones := fq.DefaultAudioTones()
	if f.tts.tonesBookID == rd.bookID && len(f.tts.tones) > 0 {
		tones = f.tts.tones
	}
	prov := a.fqTTSProviderValue()
	activeToneID := a.fqTTSFanqieToneIDValue()
	if st.Active && st.ChapterAudio && st.ToneID > 0 {
		activeToneID = st.ToneID
	}

	ui.Column(c.Key("fq-tts-tone-popover")).Absolute().Bottom(popBottom).Left(popLeft).Width(popW).ZIndex(35).
		Padding(10).Gap(6).Radius(12).Background(rp.popover).Border(1, rp.hairline).
		Shadow(0, 10, 28, -6, rp.shadow).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tl("番茄官方智能朗读")).FontSize(12).FontWeight(600).TextColor(rp.strong).SingleLine()
			rb := ui.ButtonBase(c.Key("fq-tts-tone-refresh")).Size(24, 24).Radius(6).Center().FocusRing(false).
				Disabled(f.tts.tonesLoading).Label(tl("刷新官方音色")).Tooltip(tl("刷新官方音色"))
			if rb.Hovered() && !f.tts.tonesLoading {
				rb.Background(rp.hover)
			}
			rb.Children(func() {
				ui.Icon(c, fqIconRefresh).Size(12.5, 12.5).TextColor(onOff(f.tts.tonesLoading, rp.faint, rp.muted))
			})
			if !f.tts.tonesLoading && rb.Clicked() {
				a.fqTTSLoadBookTones(f, rd.bookID, true)
			}
		})

		if f.tts.tonesLoading {
			ui.Text(c, tl("正在加载本书可用音色…")).FontSize(11).TextColor(rp.muted).SingleLine()
		} else if f.tts.tonesErr != "" {
			ui.Text(c, tl("加载失败，显示默认音色")).FontSize(11).TextColor(fqWarnColor).SingleLine()
		}

		ui.Scroll(c.Key("fq-tts-tone-list")).MaxHeight(240).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, t := range tones {
					tone := t
					selected := prov == tts.ProviderFanqie && activeToneID == tone.ID && !st.UsingFallback
					name := tone.DisplayName()
					rowBtn := ui.ButtonBase(c.Key(fmt.Sprintf("fq-tts-tone-%d", tone.ID))).
						FillWidth().MinHeight(30).Padding(5, 8).Radius(7).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).FocusRing(false).
						Label(rawStr(name))
					if selected {
						rowBtn.Background(rp.accent.Alpha(0.12))
					} else if rowBtn.Hovered() {
						rowBtn.Background(rp.hover)
					}
					rowBtn.Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							rawText(c, name).FontSize(12).FontWeight(onOff(selected, 600, 500)).
								TextColor(onOff(selected, rp.accent, rp.strong)).SingleLine()
							if tone.Description != "" {
								rawText(c, tone.Description).FontSize(10.5).TextColor(rp.muted).SingleLine()
							}
						})
						if selected {
							ui.Icon(c, iconCheck).Size(12.5, 12.5).TextColor(rp.accent).Shrink(0)
						}
					})
					if rowBtn.Clicked() {
						a.fqTTSSelectFanqieTone(f, tone.ID)
					}
				}
			})
		})

		ui.Row(c.Key("fq-tts-stream-row")).FillWidth().Padding(2, 6).AlignItems(ui.Center).Children(func() {
			streamOn := a.fqTTS.fanqieStreamTTS
			if ui.Checkbox(c.Key("fq-tts-stream-toggle"), &streamOn, tl("逐句流式合成（需登录）")).Changed() {
				a.fqTTSSetFanqieStreamTTS(f, streamOn)
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(rp.hairline)

		sysSelected := prov == tts.ProviderSystem
		sysBtn := ui.ButtonBase(c.Key("fq-tts-tone-system")).
			FillWidth().MinHeight(30).Padding(5, 8).Radius(7).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).FocusRing(false).
			Label(tl("系统离线语音"))
		if sysSelected {
			sysBtn.Background(rp.accent.Alpha(0.12))
		} else if sysBtn.Hovered() {
			sysBtn.Background(rp.hover)
		}
		sysBtn.Children(func() {
			ui.Text(c, tl("系统离线语音")).FontSize(12).FontWeight(onOff(sysSelected, 600, 500)).
				TextColor(onOff(sysSelected, rp.accent, rp.strong)).SingleLine()
			if sysSelected {
				ui.Icon(c, iconCheck).Size(12.5, 12.5).TextColor(rp.accent).Shrink(0)
			}
		})
		if sysBtn.Clicked() {
			a.fqTTSSelectSystemProvider(f)
		}
	})
}

// --- Settings UI (设置 → 频道与账号 → 番茄小说 → 听书) ---

func (a *app) fqTTSSettingsDisclosure(
	c *ui.Context,
	row func(string, string, func()),
	disclosure func(key, title, note, pill string, pillOK bool, open *bool, body func()),
) {
	prov := a.fqTTSProviderValue()
	pill := "系统语音"
	pillOK := true
	switch prov {
	case tts.ProviderFanqie:
		pill = "番茄智能朗读"
		pillOK = true
	case tts.ProviderOpenAI:
		if strings.TrimSpace(a.fqTTS.openAIBaseURL) != "" {
			pill = "自定义 TTS"
			pillOK = true
		} else {
			pill = "未配置"
			pillOK = false
		}
	}
	disclosure("fq-tts", "听书（语音朗读）", "番茄官方多角色 AI 朗读、离线系统朗读或 OpenAI 兼容音色", pill, pillOK, &a.settingsFQTTSOpen, func() {
		a.fqTTSSettingsRows(c, row)
	})
}

func (a *app) fqTTSSettingsRows(c *ui.Context, row func(string, string, func())) {
	if !a.fqTTS.statsLoaded {
		a.fqTTSRefreshCacheStats()
	}
	if !a.fqTTS.cacheDirInit {
		a.fqTTS.cacheDirDraft = a.fqTTS.cacheDir
		a.fqTTS.cacheDirInit = true
	}
	if !a.fqTTS.voicesLoaded && !a.fqTTS.voicesLoading {
		a.fqTTSLoadSystemVoices(false)
	}
	prov := a.fqTTSProviderValue()
	if prov == tts.ProviderOpenAI && !a.fqTTS.keyLoaded && !a.fqTTS.keyBusy {
		a.fqTTSEnsureKeyLoaded(nil)
	}

	textField := func(key string, h *ui.Handle, val *string, placeholder, label string, secret bool, show *bool, width float32) {
		focused := c.Focused(*h)
		ui.Row(c.Key(key+"-wrap")).Width(width).Height(30).PaddingX(8).Gap(4).Radius(7).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key(key), val).Bind(h).Grow(1).MinWidth(0).
				Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
			if secret && (show == nil || !*show) {
				in.Password()
			}
			if in.Changed() {
				a.fqTTSReconfigureIfReady()
			}
			if secret && show != nil {
				toggleLabel := onOff(*show, "隐藏", "显示")
				b := ui.ButtonBase(c.Key(key + "-vis")).Height(22).PaddingX(6).Radius(5).Center().FocusRing(false).Label(tl(label + toggleLabel))
				if b.Hovered() || b.FocusVisible() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(toggleLabel)).FontSize(11.5).TextColor(pal.muted).SingleLine()
				})
				if b.Clicked() {
					*show = !*show
				}
			}
		})
	}

	row("朗读来源", "可选番茄官方多角色 AI 智能朗读、本机离线系统语音或 OpenAI 兼容接口", func() {
		labels := make([]string, len(fqTTSProviderChoices))
		cur := fqTTSProviderChoices[0].label
		for i, ch := range fqTTSProviderChoices {
			labels[i] = ch.label
			if ch.value == prov {
				cur = ch.label
			}
		}
		if trSelect(c.Key("fq-tts-provider"), &cur, labels).Width(236).Label(tl("听书朗读来源")).Changed() {
			for _, ch := range fqTTSProviderChoices {
				if ch.label == cur {
					a.fqTTS.provider = ch.value
					a.fqTTSReconfigureIfReady()
					break
				}
			}
		}
	})

	if prov == tts.ProviderFanqie {
		row("官方默认音色", "部分书籍仅开放部分音色，不支持所选音色时会自动匹配该书可用音色", func() {
			presets := fq.DefaultAudioTones()
			opts := make([]string, 0, len(presets)+1)
			ids := make([]int64, 0, len(presets)+1)
			curID := a.fqTTSFanqieToneIDValue()
			selected := ""
			for _, t := range presets {
				lbl := t.DisplayName()
				if t.Description != "" {
					lbl = fmt.Sprintf("%s（%s）", lbl, t.Description)
				}
				opts = append(opts, lbl)
				ids = append(ids, t.ID)
				if t.ID == curID {
					selected = lbl
				}
			}
			if selected == "" {
				selected = fq.AudioToneLabel(presets, curID)
				opts = append(opts, selected)
				ids = append(ids, curID)
			}
			if trSelect(c.Key("fq-tts-fanqie-tone"), &selected, opts).Width(236).Label(tl("官方默认音色")).Changed() {
				if idx := slices.Index(opts, selected); idx >= 0 {
					a.fqTTS.fanqieToneID = ids[idx]
					a.fqTTSReconfigureIfReady()
				}
			}
		})
		row("逐句流式合成", "登录番茄账号后按句实时流式合成并支持原生段落对齐；未登录或未开放时自动切回整章朗读", func() {
			streamOn := a.fqTTS.fanqieStreamTTS
			if ui.Checkbox(c.Key("fq-tts-fanqie-stream"), &streamOn, tl("优先使用逐句流式合成（需登录）")).Changed() {
				a.fqTTS.fanqieStreamTTS = streamOn
				a.fqTTSReconfigureIfReady()
			}
		})
	}

	if prov == tts.ProviderOpenAI {
		ui.Box(c.Key("fq-tts-privacy-wrap")).Padding(6, 16, 8, 16).Children(func() {
			fqModalBanner(c, fqWarnColor, "将使用第三方或自建音色，章节正文将发送至你配置的接口", "")
		})
	}

	// System voice picker (always available because fallback can also use it).
	sysVoiceNote := "留空跟随系统默认语音；中文音色优先排序"
	if a.fqTTS.voicesLoading {
		sysVoiceNote = "正在读取本机语音列表…"
	} else if a.fqTTS.voicesErr != "" {
		sysVoiceNote = "读取本机语音列表失败，可手动填写音色名"
	} else if len(a.fqTTS.voices) > 0 {
		sysVoiceNote = fmt.Sprintf("已检测到 %d 个本机语音（中文优先）", len(a.fqTTS.voices))
	}
	row("系统语音音色", sysVoiceNote, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if len(a.fqTTS.voices) > 0 {
				const defaultLabel = "跟随系统默认"
				opts := make([]string, 0, len(a.fqTTS.voices)+2)
				ids := make([]string, 0, len(a.fqTTS.voices)+2)
				opts = append(opts, defaultLabel)
				ids = append(ids, "")
				selected := defaultLabel
				curID := strings.TrimSpace(a.fqTTS.systemVoice)
				for _, v := range a.fqTTS.voices {
					lbl := v.Name
					if v.Lang != "" {
						lbl = fmt.Sprintf("%s (%s)", v.Name, v.Lang)
					}
					opts = append(opts, lbl)
					ids = append(ids, v.ID)
					if curID != "" && curID == v.ID {
						selected = lbl
					}
				}
				if curID != "" && selected == defaultLabel {
					opts = append(opts, curID)
					ids = append(ids, curID)
					selected = curID
				}
				if trSelect(c.Key("fq-tts-sys-voice-sel"), &selected, opts).Width(204).Label(tl("系统语音音色")).Changed() {
					if idx := slices.Index(opts, selected); idx >= 0 {
						a.fqTTS.systemVoice = ids[idx]
						a.fqTTSReconfigureIfReady()
					}
				}
			} else {
				textField("fq-tts-sys-voice", &a.fqTTS.sysVoiceBox, &a.fqTTS.systemVoice, "留空跟随系统默认", "系统语音音色", false, nil, 178)
			}
			rb := ui.ButtonBase(c.Key("fq-tts-voice-refresh")).Size(28, 28).Radius(7).Center().
				FocusRing(false).Disabled(a.fqTTS.voicesLoading).Label(tl("刷新语音列表")).Tooltip(tl("刷新语音列表")).
				Border(1, pal.hairline).Background(pal.pillBg)
			if rb.Hovered() && !a.fqTTS.voicesLoading {
				rb.Background(pal.hover)
			}
			rb.Children(func() {
				ui.Icon(c, fqIconRefresh).Size(13, 13).TextColor(pal.muted)
			})
			if !a.fqTTS.voicesLoading && rb.Clicked() {
				a.fqTTSLoadSystemVoices(true)
			}
		})
	})

	if prov == tts.ProviderOpenAI {
		row("TTS 接口地址", "兼容 /v1/audio/speech，支持 OpenAI、Fish Speech、Kokoro 等", func() {
			textField("fq-tts-url", &a.fqTTS.urlBox, &a.fqTTS.openAIBaseURL, tts.DefaultOpenAIBaseURL, "TTS 接口地址", false, nil, 236)
		})
		keyNote := "仅存系统钥匙串，不写入 settings.json；本机服务可留空"
		if a.fqTTS.hasKey {
			keyNote = "已保存在系统钥匙串（留空保持不变）"
		}
		if a.fqTTS.keyErr != "" {
			keyNote = "钥匙串访问异常：" + a.fqTTS.keyErr
		}
		row("TTS API Key", keyNote, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ph := onOff(a.fqTTS.hasKey, "已保存（输入新 Key 覆盖）", "可选，sk-...")
				textField("fq-tts-key", &a.fqTTS.keyBox, &a.fqTTS.keyDraft, ph, "TTS API Key", true, &a.fqTTS.showKey, 168)
				if ui.Button(c.Key("fq-tts-key-save"), tl("保存")).Disabled(a.fqTTS.keyBusy || strings.TrimSpace(a.fqTTS.keyDraft) == "").Clicked() {
					a.fqTTSSaveAPIKey()
				}
				if a.fqTTS.hasKey {
					if ui.Button(c.Key("fq-tts-key-clear"), tl("清除")).Disabled(a.fqTTS.keyBusy).Clicked() {
						a.fqTTSClearAPIKey()
					}
				}
			})
		})
		row("TTS 模型名", "如 tts-1、tts-1-hd、kokoro 或自建模型名", func() {
			textField("fq-tts-model", &a.fqTTS.modelBox, &a.fqTTS.openAIModel, tts.DefaultOpenAIModel, "TTS 模型名", false, nil, 210)
		})
		row("TTS 音色名", "如 alloy、nova 或自建服务提供的音色 ID", func() {
			textField("fq-tts-voice", &a.fqTTS.voiceBox, &a.fqTTS.openAIVoice, tts.DefaultOpenAIVoice, "TTS 音色名", false, nil, 210)
		})
		row("音频格式", "默认 WAV 兼容性最好；MP3 占用空间更小", func() {
			labels := make([]string, len(fqTTSFormatChoices))
			cur := fqTTSFormatChoices[0].label
			curFmt := a.fqTTSFormatValue()
			for i, ch := range fqTTSFormatChoices {
				labels[i] = ch.label
				if ch.value == curFmt {
					cur = ch.label
				}
			}
			if trSelect(c.Key("fq-tts-format"), &cur, labels).Width(196).Label(tl("听书音频格式")).Changed() {
				for _, ch := range fqTTSFormatChoices {
					if ch.label == cur {
						a.fqTTS.openAIFormat = ch.value
						a.fqTTSReconfigureIfReady()
						break
					}
				}
			}
		})
	}

	row("默认朗读语速", "支持 0.5x～2.0x 变速不变调", func() {
		opts := make([]string, len(tts.SpeedPresets))
		curSpd := a.fqTTSSpeedValue()
		selected := fqTTSSpeedLabel(curSpd)
		for i, p := range tts.SpeedPresets {
			opts[i] = fqTTSSpeedLabel(p)
			if math.Abs(p-curSpd) < 0.01 {
				selected = opts[i]
			}
		}
		if trSelect(c.Key("fq-tts-default-speed"), &selected, opts).Width(112).Label(tl("默认朗读语速")).Changed() {
			if idx := slices.Index(opts, selected); idx >= 0 {
				a.fqTTSSetSpeed(tts.SpeedPresets[idx])
			}
		}
	})

	cacheNote := "默认存放在番茄小说数据目录下的 tts-cache"
	if a.fqTTS.statsLoaded {
		if !a.fqTTS.stats.Enabled {
			cacheNote = "已关闭听书音频缓存"
		} else {
			cacheNote = fmt.Sprintf("已缓存 %s · %d 个文件", fqBytesLabel(a.fqTTS.stats.Bytes), a.fqTTS.stats.Files)
		}
	}
	row("听书缓存上限", cacheNote, func() {
		curMB := a.fqTTSCacheLimitMBValue()
		vals := slices.Clone(fqTTSCachePresetsMB)
		if !slices.Contains(vals, curMB) {
			vals = append(vals, curMB)
			slices.Sort(vals)
		}
		formatMB := func(mb int) string {
			if mb == 0 {
				return "关闭（0 MB）"
			}
			return fmt.Sprintf("%d MB", mb)
		}
		opts := make([]string, len(vals))
		selected := formatMB(curMB)
		for i, mb := range vals {
			opts[i] = formatMB(mb)
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if trSelect(c.Key("fq-tts-cache-limit"), &selected, opts).Width(124).Label(tl("听书缓存上限")).Changed() {
				if idx := slices.Index(opts, selected); idx >= 0 {
					a.fqTTS.cacheLimitMB = tts.ClampCacheLimitMB(vals[idx])
					a.fqTTS.cacheLimitSet = true
					a.fqTTSRefreshCacheStats()
					a.fqTTSReconfigureIfReady()
				}
			}
			if ui.Button(c.Key("fq-tts-cache-clear"), tl("清除缓存")).Clicked() {
				a.fqTTSClearCache()
			}
		})
	})

	dirNote := "留空使用默认目录"
	if def := a.fqTTSDefaultCacheDir(); def != "" {
		dirNote = def
	}
	row("音频缓存目录", dirNote, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			textField("fq-tts-cache-dir", &a.fqTTS.cacheDirBox, &a.fqTTS.cacheDirDraft, "默认目录（可选覆盖）", "听书音频缓存目录", false, nil, 178)
			if ui.Button(c.Key("fq-tts-cache-dir-apply"), tl("应用")).Clicked() {
				a.fqTTSApplyCacheDir(a.fqTTS.cacheDirDraft)
			}
			if strings.TrimSpace(a.fqTTS.cacheDir) != "" {
				if ui.Button(c.Key("fq-tts-cache-dir-reset"), tl("恢复默认")).Clicked() {
					a.fqTTSApplyCacheDir("")
				}
			}
		})
	})

	ui.Row(c.Key("fq-tts-fallback-row")).Padding(10, 16, 12, 16).AlignItems(ui.Center).Children(func() {
		fb := a.fqTTSFallbackEnabled()
		fbLabel := onOff(prov == tts.ProviderFanqie, "官方朗读失败时自动降级系统语音", "自定义音色失败时自动降级系统语音")
		if ui.Checkbox(c.Key("fq-tts-fallback"), &fb, tl(fbLabel)).Changed() {
			a.fqTTS.fallbackSystemOff = !fb
			a.fqTTSReconfigureIfReady()
		}
	})
}
