package aisub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TranslateMode selects how transcribed foreign text is translated.
type TranslateMode string

const (
	TranslateFree  TranslateMode = ""      // built-in free fallback chain (default)
	TranslateLLM   TranslateMode = "llm"   // user-configured OpenAI-compatible chat completions
	TranslateLocal TranslateMode = "local" // offline translation, independent of ASR
	TranslateOff   TranslateMode = "off"   // transcription only, no translation
)

// Config keeps API settings intact when switching to local inference.
type Config struct {
	LocalASR         bool          `json:"localASR,omitempty"`
	WhisperModel     string        `json:"whisperModel,omitempty"`
	TranslationModel string        `json:"translationModel,omitempty"`
	DownloadDir      string        `json:"downloadDir,omitempty"` // sole folder for both existing and new weights
	UseGPU           bool          `json:"useGPU,omitempty"`
	KeepLoaded       bool          `json:"keepLoaded,omitempty"`
	workers          *localWorkers // scoped to a single playback session or test

	BaseURL  string `json:"baseUrl,omitempty"`
	APIKey   string `json:"apiKey,omitempty"`
	Model    string `json:"model,omitempty"`
	Language string `json:"language,omitempty"` // "" = auto-detect, or ISO-639-1 ("en", "ja", ...)

	TranslateMode  TranslateMode `json:"translateMode,omitempty"`
	TargetLang     string        `json:"targetLang,omitempty"` // default "zh-CN"
	Bilingual      bool          `json:"bilingual,omitempty"`
	VerticalOffset int           `json:"verticalOffset,omitempty"`

	LLMBaseURL string `json:"llmBaseUrl,omitempty"`
	LLMAPIKey  string `json:"llmApiKey,omitempty"`
	LLMModel   string `json:"llmModel,omitempty"`
}

// Older settings could specify a separate lookup folder. Only import it
// when no download folder was selected, and never write the old key back.
func (c *Config) UnmarshalJSON(data []byte) error {
	type config Config
	legacy := struct {
		*config
		ModelDir string `json:"modelDir"`
	}{config: (*config)(c)}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	if strings.TrimSpace(c.DownloadDir) == "" {
		c.DownloadDir = strings.TrimSpace(legacy.ModelDir)
	}
	return nil
}

// Preset prefills common BaseURL and Model fields in Settings without
// downloading any binaries or shipping credentials.
type Preset struct {
	Name    string
	BaseURL string
	Model   string
	Note    string
}

// Presets are the quick-fill templates shown in 设置 -> AI 字幕.
var Presets = []Preset{
	{
		Name:    "Groq",
		BaseURL: "https://api.groq.com/openai/v1",
		Model:   "whisper-large-v3-turbo",
		Note:    "速度快、费用低，需填 Groq API Key",
	},
	{
		Name:    "硅基流动",
		BaseURL: "https://api.siliconflow.cn/v1",
		Model:   "FunAudioLLM/SenseVoiceSmall",
		Note:    "国内直连，中日英韩识别佳",
	},
	{
		Name:    "OpenAI",
		BaseURL: "https://api.openai.com/v1",
		Model:   "gpt-4o-mini-transcribe",
		Note:    "官方转写接口",
	},
	{
		Name:    "本机服务",
		BaseURL: "http://127.0.0.1:8080/v1",
		Model:   "whisper-1",
		Note:    "自建 whisper-server / mlx-whisper / faster-whisper",
	},
}

// TranslatePresets are the quick-fill templates for 自定义 AI 翻译. Any other
// OpenAI-compatible chat completions endpoint works the same way.
var TranslatePresets = []Preset{
	{
		Name:    "DeepSeek",
		BaseURL: "https://api.deepseek.com/v1",
		Model:   "deepseek-chat",
		Note:    "国内直连，性价比高，支持 deepseek-chat / deepseek-reasoner，需填 DeepSeek API Key",
	},
	{
		Name:    "硅基流动",
		BaseURL: "https://api.siliconflow.cn/v1",
		Model:   "Qwen/Qwen2.5-7B-Instruct",
		Note:    "国内直连，需填硅基流动 API Key",
	},
	{
		Name:    "OpenAI",
		BaseURL: "https://api.openai.com/v1",
		Model:   "gpt-4o-mini",
		Note:    "官方接口，需填 OpenAI API Key",
	},
	{
		Name:    "本机 Ollama",
		BaseURL: "http://127.0.0.1:11434/v1",
		Model:   "qwen2.5:7b",
		Note:    "本机服务可留空 API Key",
	},
}

// Normalized returns a trimmed copy with defaults applied.
func (c Config) Normalized() Config {
	out := Config{
		LocalASR:         c.LocalASR,
		WhisperModel:     strings.TrimSpace(c.WhisperModel),
		TranslationModel: strings.TrimSpace(c.TranslationModel),
		DownloadDir:      strings.TrimSpace(c.DownloadDir),
		UseGPU:           c.UseGPU,
		KeepLoaded:       c.KeepLoaded,
		BaseURL:          strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"),
		APIKey:           strings.TrimSpace(c.APIKey),
		Model:            strings.TrimSpace(c.Model),
		Language:         strings.TrimSpace(c.Language),
		TranslateMode:    c.TranslateMode,
		TargetLang:       strings.TrimSpace(c.TargetLang),
		Bilingual:        c.Bilingual,
		VerticalOffset:   min(max(0, c.VerticalOffset), 240),
		LLMBaseURL:       strings.TrimRight(strings.TrimSpace(c.LLMBaseURL), "/"),
		LLMAPIKey:        strings.TrimSpace(c.LLMAPIKey),
		LLMModel:         strings.TrimSpace(c.LLMModel),
	}
	switch out.TranslateMode {
	case TranslateFree, TranslateLLM, TranslateOff, TranslateLocal:
	default:
		out.TranslateMode = TranslateFree
	}
	if out.TargetLang == "" {
		out.TargetLang = "zh-CN"
	}
	if out.LocalASR && out.WhisperModel == "" {
		out.WhisperModel = out.LocalModel(false).ID
	}
	if out.TranslateMode == TranslateLocal && out.TranslationModel == "" {
		out.TranslationModel = out.LocalModel(true).ID
	}
	return out
}

// IsZero reports whether the user has not configured any AI subtitle fields.
func (c Config) IsZero() bool {
	return !c.LocalASR && !c.UseGPU && !c.KeepLoaded && c.DownloadDir == "" && c.WhisperModel == "" && c.TranslationModel == "" &&
		strings.TrimSpace(c.BaseURL) == "" &&
		strings.TrimSpace(c.APIKey) == "" &&
		strings.TrimSpace(c.Model) == "" &&
		strings.TrimSpace(c.Language) == "" &&
		c.TranslateMode == TranslateFree &&
		(strings.TrimSpace(c.TargetLang) == "" || strings.TrimSpace(c.TargetLang) == "zh-CN") &&
		!c.Bilingual &&
		c.VerticalOffset <= 0 &&
		strings.TrimSpace(c.LLMBaseURL) == "" &&
		strings.TrimSpace(c.LLMAPIKey) == "" &&
		strings.TrimSpace(c.LLMModel) == ""
}

// Validate checks everything an AI subtitle session needs: speech
// recognition and the selected translation.
func (c Config) Validate() error {
	n := c.Normalized()
	if n.LocalASR {
		if err := n.validateLocal(false); err != nil {
			return err
		}
	} else if n.BaseURL == "" {
		return errors.New("请填写语音识别接口地址")
	} else if err := validateHTTPURL(n.BaseURL); err != nil {
		return errors.New("语音识别接口地址须以 http:// 或 https:// 开头")
	}
	return n.ValidateTranslate()
}

// ValidateTranslate checks only the selected translation, which needs no
// speech recognition.
func (c Config) ValidateTranslate() error {
	n := c.Normalized()
	if n.TranslateMode == TranslateLocal {
		return n.validateLocal(true)
	}
	if n.TranslateMode == TranslateLLM {
		if n.LLMBaseURL == "" {
			return errors.New("请填写自定义 AI 翻译接口地址")
		}
		if err := validateHTTPURL(n.LLMBaseURL); err != nil {
			return errors.New("AI 翻译接口地址须以 http:// 或 https:// 开头")
		}
		if n.LLMModel == "" {
			return errors.New("请填写自定义 AI 翻译模型名")
		}
	}
	return nil
}

// Ready reports whether Config is valid enough to start a session.
func (c Config) Ready() bool {
	return c.Validate() == nil
}

// TranslateReady reports whether the user picked custom AI or local
// translation and configured it. TranslateLines then works without speech
// recognition.
func (c Config) TranslateReady() bool {
	mode := c.Normalized().TranslateMode
	return (mode == TranslateLLM || mode == TranslateLocal) && c.ValidateTranslate() == nil
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("invalid http url")
	}
	return nil
}

// StatusKind is the finite state of an active AI subtitle session.
type StatusKind uint8

const (
	StatusOff StatusKind = iota
	StatusPreparing
	StatusRunning
	StatusError
)

// Status describes the live progress or error state of a Session.
type Status struct {
	Kind         StatusKind
	Detail       string
	CueCount     int
	AheadTo      time.Duration
	DetectedLang string
}

// Cue is one timed subtitle segment produced by ASR and optional translation.
type Cue struct {
	Start      time.Duration
	End        time.Duration
	Text       string
	Translated string
}

// StreamSource identifies the active media stream to transcribe.
type StreamSource struct {
	Key        string
	URL        string
	Headers    map[string]string
	DecryptKey []byte
	Client     *http.Client
	Live       bool
	Duration   time.Duration
	// Media optionally holds the active *media.Live (typed as any so aisub
	// stays decoupled from platform-specific media build tags).
	Media any
}

// Session drives background audio extraction, ASR, and translation for one
// active stream. All methods are safe for concurrent calls.
type Session interface {
	// UpdatePlayhead reports the current playback clock and pause state so the
	// backend can schedule VOD look-ahead windows and cancel stale requests on seek.
	UpdatePlayhead(at time.Duration, paused bool)
	// Snapshot returns the latest status and the active cue at media time at.
	Snapshot(at time.Duration) (Status, Cue, bool)
	// Cues returns a snapshot copy of all transcribed cues so far.
	Cues() []Cue
	// Close cancels background workers and frees audio resources.
	Close()
}

// Engine starts transcription sessions and checks user settings.
type Engine interface {
	Start(ctx context.Context, cfg Config, src StreamSource, onUpdate func()) (Session, error)
	TestConfig(ctx context.Context, cfg Config) (string, error)
}
