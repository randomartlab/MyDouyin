package aisub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

const (
	deepSeekASRMaxUploadBytes = 8 << 20
	deepSeekASRRequestTimeout = 10 * time.Minute
)

// recognizeDeepSeekDigestChunk sends one bounded PCM WAV chunk to the DeepSeek
// Tools ASR endpoint. The POST is never replayed or redirected.
func recognizeDeepSeekDigestChunk(ctx context.Context, cfg DigestEndpoint, key string, pcm []int16) (transcription, error) {
	return recognizeDeepSeekDigestChunkWithClient(ctx, cfg, key, pcm, nil)
}

func recognizeDeepSeekDigestChunkWithClient(ctx context.Context, cfg DigestEndpoint, key string, pcm []int16, base *http.Client) (transcription, error) {
	cfg = cfg.Normalized("asr")
	if err := cfg.Validate("asr"); err != nil {
		return transcription{}, err
	}
	if cfg.ASRProtocol != "deepseek_tools_asr" {
		return transcription{}, errors.New("ASR 协议不匹配")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return transcription{}, errors.New("密钥含无效字符")
	}
	if cfg.Auth == "none" {
		key = ""
	} else if key == "" {
		return transcription{}, errors.New("请填写所选 ASR 服务的密钥")
	}
	if len(pcm) == 0 || len(pcm) > batchDeepSeekCore || 44+len(pcm)*2 > deepSeekASRMaxUploadBytes {
		return transcription{}, errors.New("DeepSeek ASR 音频块超出 120 秒或 8 MiB 限制")
	}

	var body bytes.Buffer
	body.Grow(44 + len(pcm)*2 + 1024)
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "speech.wav")
	if err != nil {
		return transcription{}, errors.New("无法构造 DeepSeek ASR 请求")
	}
	writeWAV(file, pcm)
	if err := form.Close(); err != nil {
		return transcription{}, errors.New("无法构造 DeepSeek ASR 请求")
	}
	if body.Len() > deepSeekASRMaxUploadBytes {
		return transcription{}, errors.New("DeepSeek ASR 上传超过 8 MiB 限制")
	}
	endpoint, err := endpointURL(cfg.BaseURL, "/v1/tools/asr")
	if err != nil {
		return transcription{}, errors.New("DeepSeek ASR 服务地址无效")
	}
	ctx, cancel := context.WithTimeout(ctx, deepSeekASRRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body.Bytes()))
	if err != nil {
		return transcription{}, errors.New("DeepSeek ASR 服务地址无效")
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", form.FormDataContentType())
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := configuredClient(base)
	client.Timeout = deepSeekASRRequestTimeout
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return transcription{}, fmt.Errorf("DeepSeek ASR 请求已取消或超时（%w）", ctx.Err())
		}
		return transcription{}, fmt.Errorf("%wDeepSeek ASR 服务，请检查地址和代理设置", errEndpointConnection)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return transcription{}, fmt.Errorf("DeepSeek ASR 服务返回 %w", endpointStatus(resp.StatusCode))
	}
	var wire struct {
		Text       *string         `json:"text"`
		DurationMS *int64          `json:"duration_ms"`
		Error      json.RawMessage `json:"error"`
	}
	const maxResponseBytes = 2 << 20
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(responseBody) > maxResponseBytes || json.Unmarshal(responseBody, &wire) != nil {
		return transcription{}, errBatchReply
	}
	if wire.Text == nil || (len(wire.Error) > 0 && string(wire.Error) != "null") || (wire.DurationMS != nil && *wire.DurationMS < 0) {
		return transcription{}, errBatchReply
	}
	return transcription{Text: *wire.Text}, nil
}
