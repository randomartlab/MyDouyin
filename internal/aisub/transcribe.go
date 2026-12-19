package aisub

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"douyin/internal/media"
)

type transcription struct {
	Text     string                 `json:"text"`
	Language string                 `json:"language"`
	Segments []transcriptionSegment `json:"segments"`
}

type transcriptionSegment struct {
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Text     string  `json:"text"`
	NoSpeech float64 `json:"no_speech_prob"`
}

func transcribe(ctx context.Context, client *http.Client, cfg Config, pcm []int16) (transcription, error) {
	if cfg.LocalASR {
		return transcribeLocal(ctx, cfg, pcm)
	}
	reply, err := requestTranscription(ctx, client, cfg, pcm, "verbose_json", true)
	var status endpointStatus
	if errors.As(err, &status) && (status == 400 || status == 422) {
		return requestTranscription(ctx, client, cfg, pcm, "json", false)
	}
	return reply, err
}

func requestTranscription(ctx context.Context, client *http.Client, cfg Config, pcm []int16, format string, segmentTimes bool) (transcription, error) {
	var reply transcription
	err := postTranscription(ctx, client, cfg, pcm, format, segmentTimes, true, func(body io.Reader) error {
		return decodeEndpointJSON(body, "语音识别", &reply)
	})
	return reply, err
}

func postTranscription(ctx context.Context, client *http.Client, cfg Config, pcm []int16, format string, segmentTimes, allowReplay bool, decode func(io.Reader) error) error {
	var body bytes.Buffer
	body.Grow(44 + len(pcm)*2 + 1024)
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "speech.wav")
	if err != nil {
		return err
	}
	writeWAV(file, pcm)
	for _, field := range []struct{ key, value string }{{"model", cfg.Model}, {"language", cfg.Language}, {"response_format", format}} {
		if field.value != "" {
			_ = form.WriteField(field.key, field.value)
		}
	}
	if segmentTimes {
		_ = form.WriteField("timestamp_granularities[]", "segment")
	}
	_ = form.Close()
	return exchangeEndpoint(ctx, client, "语音识别", http.MethodPost, cfg.BaseURL, "audio/transcriptions", cfg.APIKey, form.FormDataContentType(), &body, allowReplay, decode)
}

func (r transcription) cues(chunk media.SubtitlePCM) []Cue {
	var cues []Cue
	if len(r.Segments) == 0 {
		if text := strings.TrimSpace(r.Text); text != "" {
			return []Cue{{Start: chunk.Start, End: chunk.End, Text: text}}
		}
		return nil
	}
	length := chunk.End - chunk.Start
	for _, seg := range r.Segments {
		text := strings.TrimSpace(seg.Text)
		if text == "" || seg.NoSpeech >= 0.8 || seg.End <= seg.Start || seg.End <= 0 || seg.Start >= length.Seconds() {
			continue
		}
		start := chunk.Start + time.Duration(max(0, seg.Start)*float64(time.Second))
		end := chunk.Start + time.Duration(min(length.Seconds(), seg.End)*float64(time.Second))
		if end > start {
			cues = append(cues, Cue{Start: start, End: end, Text: text})
		}
	}
	return cues
}

func writeWAV(dst io.Writer, pcm []int16) {
	const rate = media.SubtitleSampleRate
	var head [44]byte
	copy(head[0:], "RIFF")
	binary.LittleEndian.PutUint32(head[4:], uint32(36+len(pcm)*2))
	copy(head[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(head[16:], 16)
	binary.LittleEndian.PutUint16(head[20:], 1)
	binary.LittleEndian.PutUint16(head[22:], 1)
	binary.LittleEndian.PutUint32(head[24:], rate)
	binary.LittleEndian.PutUint32(head[28:], rate*2)
	binary.LittleEndian.PutUint16(head[32:], 2)
	binary.LittleEndian.PutUint16(head[34:], 16)
	copy(head[36:], "data")
	binary.LittleEndian.PutUint32(head[40:], uint32(len(pcm)*2))
	_, _ = dst.Write(head[:])
	_ = binary.Write(dst, binary.LittleEndian, pcm)
}

func rms(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	var sum, squares float64
	for _, sample := range pcm {
		v := float64(sample) / 32768
		sum += v
		squares += v * v
	}
	mean := sum / float64(len(pcm))
	return math.Sqrt(max(0, squares/float64(len(pcm))-mean*mean))
}

func hasSpeechEnergy(pcm []int16) bool {
	const frame = media.SubtitleSampleRate / 20
	var audible int
	for len(pcm) > 0 {
		n := min(frame, len(pcm))
		if rms(pcm[:n]) >= 0.004 {
			audible += n
		}
		pcm = pcm[n:]
	}
	return audible >= media.SubtitleSampleRate*120/1000
}

var errEndpointJSON = errors.New("接口返回无法读取的 JSON，请检查接口地址和服务协议")
var errEndpointConnection = errors.New("无法连接")

const endpointResponseLimit = 2 << 20

type endpointStatus int

func (s endpointStatus) Error() string { return fmt.Sprintf("HTTP %d", s) }

func endpointRequest(ctx context.Context, client *http.Client, label, method, base, path, key, contentType string, body io.Reader, reply any) error {
	return exchangeEndpoint(ctx, client, label, method, base, path, key, contentType, body, true, func(body io.Reader) error {
		return decodeEndpointJSON(body, label, reply)
	})
}

func decodeEndpointJSON(body io.Reader, label string, reply any) error {
	if reply != nil {
		if err := json.NewDecoder(io.LimitReader(body, endpointResponseLimit)).Decode(reply); err != nil {
			return fmt.Errorf("%s%w", label, errEndpointJSON)
		}
	}
	return nil
}

func exchangeEndpoint(ctx context.Context, client *http.Client, label, method, base, path, key, contentType string, body io.Reader, allowReplay bool, decode func(io.Reader) error) error {
	endpoint, err := endpointURL(base, path)
	if err != nil {
		return fmt.Errorf("%s接口地址无效", label)
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("%s接口地址无效", label)
	}
	if !allowReplay {
		// A digest POST has a billing side effect: do not make its body replayable.
		req.GetBody = nil
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s请求已取消或超时（%w）", label, ctx.Err())
		}
		return fmt.Errorf("%w%s接口，请检查地址、服务和代理设置", errEndpointConnection, label)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		hint := "请检查接口地址和模型名"
		switch resp.StatusCode {
		case 401, 403:
			hint = "请检查 API Key 和访问权限"
		case 429:
			hint = "请求受限，请检查额度或稍后重试"
		case 301, 302, 303, 307, 308:
			hint = "请填写服务最终地址"
		}
		return fmt.Errorf("%s接口返回 %w，%s", label, endpointStatus(resp.StatusCode), hint)
	}
	return decode(resp.Body)
}
