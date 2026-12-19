package aisub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"douyin/internal/media"
	"douyin/internal/netproxy"
	"douyin/internal/yt"
)

type subtitleAudio interface {
	Read(context.Context, time.Duration, time.Duration) (media.SubtitlePCM, error)
	Close()
}

type subtitleEngine struct {
	openAudio  func(context.Context, StreamSource) (subtitleAudio, error)
	freeHTTP   *http.Client
	retryDelay time.Duration
}

// NewEngine connects subtitle sessions to the playback proxy and desktop decoders.
func NewEngine() Engine {
	return subtitleEngine{openAudio: openStreamSubtitleAudio}
}

func openStreamSubtitleAudio(ctx context.Context, src StreamSource) (subtitleAudio, error) {
	return media.OpenSubtitleAudio(ctx, src.Media, src.URL, media.StreamOptions{
		Headers: src.Headers, DecryptKey: src.DecryptKey, Client: src.Client,
	}, src.Live)
}

func (e subtitleEngine) Start(ctx context.Context, cfg Config, src StreamSource, onUpdate func()) (Session, error) {
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return newSession(ctx, cfg, src, e.openAudio, e.freeHTTP, e.retryDelay, onUpdate), nil
}

func (e subtitleEngine) TestConfig(ctx context.Context, cfg Config) (string, error) {
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	client := configuredClient(nil)
	var models struct{ Data []json.RawMessage }
	err := endpointRequest(ctx, client, "语音识别", http.MethodGet, cfg.BaseURL, "models", cfg.APIKey, "", nil, &models)
	var status endpointStatus
	if (err == nil && models.Data == nil) || errors.Is(err, errEndpointJSON) || (errors.As(err, &status) && (status == 404 || status == 405)) {
		_, err = transcribe(ctx, client, cfg, make([]int16, media.SubtitleSampleRate/2))
	}
	if err != nil {
		return "", err
	}
	switch cfg.TranslateMode {
	case TranslateLLM:
		if _, err := translateLLM(ctx, client, cfg, nil, []string{"Hello."}); err != nil {
			return "", err
		}
		return "语音识别和 AI 翻译接口连接成功", nil
	case TranslateFree:
		probeText, probeSource := "Hello.", "en"
		if languageCode(cfg.TargetLang) == "en" {
			probeText, probeSource = "Bonjour.", "fr"
		}
		res, err := newFreeTranslator(e.freeHTTP, 4*time.Second).TranslateSubtitlesFrom(ctx, []yt.SubtitleCue{{Text: probeText}}, probeSource, cfg.TargetLang)
		if err != nil || len(res) == 0 || strings.TrimSpace(res[0].Translated) == "" {
			return "", errors.New("语音识别可用，但内置免费翻译连接失败，请检查海外代理或改用自定义 AI 翻译")
		}
		return "语音识别和免费翻译连接成功", nil
	default:
		return "语音识别接口连接成功", nil
	}
}

var systemClient = &http.Client{Transport: netproxy.NewTransport(func(req *http.Request) (*url.URL, error) {
	if req.URL.Hostname() == "localhost" || net.ParseIP(req.URL.Hostname()).IsLoopback() {
		return nil, nil
	}
	return (*netproxy.Resolver)(nil).Proxy(req)
})}

func configuredClient(base *http.Client) *http.Client {
	if base == nil {
		base = systemClient
	}
	return &http.Client{
		Transport:     base.Transport,
		Timeout:       base.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func endpointURL(base, path string) (string, error) {
	return url.JoinPath(base, path)
}
