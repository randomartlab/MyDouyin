package aisub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"douyin/internal/media"
)

// BatchOptions authorizes cumulative limits across an entire batch, including resumes.
type BatchOptions struct {
	TrimQuiet   bool
	MaxInputMs  int64 // estimated billable milliseconds
	MaxRequests int
}

// BatchProgress separates confirmed coverage from audio attempted and its estimate.
type BatchProgress struct {
	Processed, Total                  time.Duration
	UploadedMs, EstimateMs, SkippedMs int64
	Requests                          int
}

// BatchRange is a half-open interval on the original media clock.
type BatchRange struct {
	Start, End time.Duration
}

// BatchEstimate is a conservative, no-audio estimate for one complete VOD run.
type BatchEstimate struct {
	MaxInputMs     int64
	MaxRequests    int
	MaxUploadBytes int64
}

// EstimateDigestBatch bounds the number of requests and billable audio duration
// without opening or decoding the media stream.
func EstimateDigestBatch(src StreamSource, cfg DigestEndpoint) (BatchEstimate, error) {
	if src.Live || src.Duration < time.Second || src.Duration > 2*time.Hour {
		return BatchEstimate{}, errBatchDuration
	}
	cfg = cfg.Normalized("asr")
	if err := cfg.Validate("asr"); err != nil {
		return BatchEstimate{}, err
	}
	total := src.Duration.Truncate(batchTick)
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		chunk := time.Duration(batchDeepSeekCore) * batchTick
		stride := time.Duration(batchDeepSeekCore-batchDeepSeekPauseSearch) * batchTick
		requests := 1
		if extra := total - chunk; extra > 0 {
			requests += int((extra + stride - 1) / stride)
		}
		var billed, maxUploadBytes int64
		remaining := total
		for range requests {
			length := min(chunk, remaining)
			samples := int(length / batchTick)
			ms := batchUploadMs(samples)
			billed += digestBilledDuration(ms, cfg, int64(cfg.MinBilledSeconds)*1000)
			maxUploadBytes = max(maxUploadBytes, digestWAVBytes(samples))
			remaining -= stride
		}
		return BatchEstimate{MaxInputMs: billed, MaxRequests: requests, MaxUploadBytes: maxUploadBytes}, nil
	}
	coreSize, edge := time.Duration(batchSegmentCore)*batchTick, time.Duration(batchContext)*batchTick
	textMode := cfg.ASRFormat == "text"
	if textMode {
		coreSize, edge = time.Duration(batchTextCore)*batchTick, 0
	}
	stride := coreSize
	if textMode {
		stride = time.Duration(batchSegmentCore) * batchTick
	}
	requests := int((total + stride - 1) / stride)
	minimum := int64(cfg.MinBilledSeconds) * 1000
	if textMode {
		var maxInputMs, maxUploadBytes int64
		for i := range requests {
			start := time.Duration(i) * stride
			length := min(time.Duration(batchTextCore)*batchTick, total-start)
			samples := int(length / batchTick)
			actual := batchUploadMs(samples)
			maxInputMs += digestBilledDuration(actual, cfg, minimum)
			maxUploadBytes = max(maxUploadBytes, digestWAVBytes(samples))
		}
		return BatchEstimate{MaxInputMs: maxInputMs, MaxRequests: requests, MaxUploadBytes: maxUploadBytes}, nil
	}
	var maxInputMs, maxUploadBytes int64
	for i := range requests {
		start := time.Duration(i) * stride
		end := min(start+coreSize, total)
		uploadStart := max(time.Duration(0), start-edge)
		uploadEnd := min(end+edge, total)
		ms := batchUploadMs(int((uploadEnd - uploadStart) / batchTick))
		maxInputMs += digestBilledDuration(ms, cfg, minimum)
		maxUploadBytes = max(maxUploadBytes, digestWAVBytes(int((uploadEnd-uploadStart)/batchTick)))
	}
	return BatchEstimate{MaxInputMs: maxInputMs, MaxRequests: requests, MaxUploadBytes: maxUploadBytes}, nil
}

type BatchResult struct {
	BatchProgress
	Cues                 []Cue
	DetectedLang         string
	Complete             bool
	ApproximateTiming    bool
	LastRequestUncertain bool
	QuietRanges          []BatchRange
	lastCore             BatchRange
	lastCueStart         int
}

var (
	errBatchDuration           = errors.New("仅支持时长为 1 秒至 2 小时的点播视频")
	errBatchBudget             = errors.New("达到本次额度")
	errBatchReply              = errors.New("语音识别响应无效，请检查服务协议")
	errBatchSegments           = errors.New("当前模型未返回分段时间，可改用片段时间模式")
	errBatchSample             = errors.New("样例未识别到文字，请选取有对白的片段")
	errBatchIncompleteResponse = errors.New("语音识别响应传输中断，本次可能已计费")
)

// TranscribeVOD reads a captured VOD source sequentially. A nonzero seed must
// come from the same audio source, endpoint, and mode.
func TranscribeVOD(ctx context.Context, cfg DigestEndpoint, key string, src StreamSource, opt BatchOptions, seed BatchResult, progress func(BatchProgress)) (BatchResult, error) {
	return transcribeVOD(ctx, cfg, key, src, opt, seed, progress, openStreamSubtitleAudio, recognizeDigestChunkForEndpoint)
}

func recognizeDigestChunkForEndpoint(ctx context.Context, cfg DigestEndpoint, key string, pcm []int16) (transcription, error) {
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		return recognizeDeepSeekDigestChunk(ctx, cfg, key, pcm)
	}
	return recognizeDigestChunk(ctx, cfg, key, pcm)
}

func transcribeVOD(ctx context.Context, cfg DigestEndpoint, key string, src StreamSource, opt BatchOptions, seed BatchResult, progress func(BatchProgress), open func(context.Context, StreamSource) (subtitleAudio, error), recognize func(context.Context, DigestEndpoint, string, []int16) (transcription, error)) (BatchResult, error) {
	cfg, key, err := prepareDigestASR(cfg, key, src)
	if err != nil {
		return seed, err
	}
	total := src.Duration.Truncate(batchTick)
	if seed.Processed < 0 || seed.Processed > total || seed.Processed%batchTick != 0 || (seed.Total != 0 && seed.Total != src.Duration) {
		return seed, errors.New("转写断点与当前视频时长不符")
	}
	if opt.MaxInputMs <= 0 || opt.MaxRequests <= 0 {
		return seed, errBatchBudget
	}
	if err := ctx.Err(); err != nil {
		return seed, err
	}
	result := seed
	result.Total = src.Duration
	result.ApproximateTiming = cfg.ASRProtocol == "deepseek_tools_asr" || cfg.ASRFormat == "text"
	if result.Complete || result.Processed == total {
		result.Complete = true
		return result, nil
	}
	audio, err := open(ctx, src)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errBatchRead
	}
	defer audio.Close()

	coreSize, edge := time.Duration(batchSegmentCore)*batchTick, time.Duration(batchContext)*batchTick
	windowCapacity := batchTextCore
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		coreSize, edge, windowCapacity = time.Duration(batchDeepSeekCore)*batchTick, 0, batchDeepSeekCore
	} else if result.ApproximateTiming {
		coreSize, edge = time.Duration(batchTextCore)*batchTick, 0
	}
	minimum := int64(cfg.MinBilledSeconds) * 1000
	windows := newBatchWindowsWithCapacity(audio, max(0, result.Processed-edge), total, windowCapacity)
	result.Cues = slices.Clone(result.Cues)
	result.QuietRanges = slices.Clone(result.QuietRanges)
	notify := func() {
		if progress != nil {
			progress(result.BatchProgress)
		}
	}
	for result.Processed < total {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		start := result.Processed
		core := BatchRange{start, min(start+coreSize, total)}
		upload := BatchRange{max(0, start-edge), min(core.End+edge, total)}
		if err := windows.fill(ctx, upload.Start, upload.End); err != nil {
			return result, err
		}
		if windows.end() <= start {
			break
		}
		core.End = min(core.End, windows.end())
		upload.End = min(upload.End, windows.end())
		if result.ApproximateTiming && !windows.eof && core.End < total {
			pcm := windows.interval(core.Start, core.End)
			var samples int
			if cfg.ASRProtocol == "deepseek_tools_asr" {
				samples = deepSeekCoreSamples(pcm)
			} else {
				samples = textCoreSamples(pcm)
			}
			core.End = core.Start + time.Duration(samples)*batchTick
			upload.End = core.End
		}
		pcm := windows.interval(upload.Start, upload.End)
		var skippedFront, skippedBack BatchRange
		var cues []Cue
		if corePCM := windows.interval(core.Start, core.End); opt.TrimQuiet && len(corePCM) >= batchQuietMin && quietBatchEdge(corePCM, false) == len(corePCM) {
			skippedFront = core
		} else {
			if opt.TrimQuiet {
				left, right := trimBatchEdges(pcm, cfg)
				trimmed := BatchRange{upload.Start + time.Duration(left)*batchTick, upload.End - time.Duration(right)*batchTick}
				if trimmed.End > core.Start && trimmed.Start < core.End {
					upload = trimmed
					pcm = pcm[left : len(pcm)-right]
					skippedFront = BatchRange{core.Start, upload.Start}
					skippedBack = BatchRange{upload.End, core.End}
				}
			}
			billed := digestBatchBilledMs(len(pcm), cfg, minimum)
			if result.Requests >= opt.MaxRequests || billed > opt.MaxInputMs-result.EstimateMs {
				return result, errBatchBudget
			}
			if err := ctx.Err(); err != nil {
				return result, err
			}
			result.Requests++
			result.UploadedMs += batchUploadMs(len(pcm))
			result.EstimateMs += billed
			notify()
			reply, err := recognize(ctx, cfg, key, pcm)
			if err != nil {
				if uncertainDigestRequest(err) {
					result.LastRequestUncertain = true
				}
				return result, err
			}
			if reply.Language != "" {
				result.DetectedLang = reply.Language
			}
			if result.ApproximateTiming {
				reply.Segments = nil
				cues = reply.cues(media.SubtitlePCM{Start: core.Start, End: core.End})
			} else {
				cues = batchCoreCues(reply, upload, core)
			}
		}
		if !result.ApproximateTiming && len(cues) != 0 && result.lastCore.End == core.Start {
			kept, added := mergeBatchCues(result.Cues[result.lastCueStart:], cues, result.lastCore, core)
			result.Cues = result.Cues[:result.lastCueStart+kept]
			cues = cues[:added]
		}
		result.lastCore, result.lastCueStart = core, len(result.Cues)
		result.Cues = append(result.Cues, cues...)
		result.recordQuiet(skippedFront)
		result.recordQuiet(skippedBack)
		result.Processed = core.End
		result.LastRequestUncertain = false
		notify()
	}
	if result.Total-result.Processed > time.Millisecond {
		return result, errBatchEOF
	}
	result.Complete = true
	return result, nil
}

func digestWAVBytes(samples int) int64 {
	return int64(44 + samples*2)
}

func EstimateDigestASRSample(src StreamSource, cfg DigestEndpoint, start, length time.Duration) (BatchEstimate, error) {
	if src.Live || src.Duration < time.Second || src.Duration > 2*time.Hour {
		return BatchEstimate{}, errBatchDuration
	}
	cfg = cfg.Normalized("asr")
	if err := cfg.Validate("asr"); err != nil {
		return BatchEstimate{}, err
	}
	length = min(length, 10*time.Second, src.Duration).Truncate(batchTick)
	if length < time.Second {
		return BatchEstimate{}, errBatchSample
	}
	start = min(max(0, start), src.Duration-length).Truncate(batchTick)
	samples := int(length / batchTick)
	ms := batchUploadMs(samples)
	return BatchEstimate{MaxInputMs: digestBilledDuration(ms, cfg, int64(cfg.MinBilledSeconds)*1000), MaxRequests: 1, MaxUploadBytes: digestWAVBytes(samples)}, nil
}

func digestBilledDuration(ms int64, cfg DigestEndpoint, minimum int64) int64 {
	if cfg.BillingIncrementMs > 0 {
		increment := int64(cfg.BillingIncrementMs)
		ms = (ms + increment - 1) / increment * increment
	}
	return max(ms, minimum)
}

func digestBatchBilledMs(samples int, cfg DigestEndpoint, minimum int64) int64 {
	return digestBilledDuration(batchUploadMs(samples), cfg, minimum)
}

func uncertainDigestRequest(err error) bool {
	var status endpointStatus
	if errors.As(err, &status) {
		return status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout
	}
	return errors.Is(err, errEndpointConnection) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errBatchIncompleteResponse) || errors.Is(err, errBatchReply)
}

func (b *BatchResult) recordQuiet(r BatchRange) {
	if r.Start >= r.End {
		return
	}
	if i := len(b.QuietRanges) - 1; i >= 0 && b.QuietRanges[i].End == r.Start {
		b.SkippedMs -= (r.Start - b.QuietRanges[i].Start).Milliseconds()
		r.Start = b.QuietRanges[i].Start
		b.QuietRanges[i] = r
	} else {
		b.QuietRanges = append(b.QuietRanges, r)
	}
	b.SkippedMs += (r.End - r.Start).Milliseconds()
}

func prepareDigestASR(cfg DigestEndpoint, key string, src StreamSource) (DigestEndpoint, string, error) {
	if src.Live || src.Duration < time.Second || src.Duration > 2*time.Hour {
		return cfg, "", errBatchDuration
	}
	cfg = cfg.Normalized("asr")
	if err := cfg.Validate("asr"); err != nil {
		return cfg, "", err
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return cfg, "", errors.New("密钥含无效字符")
	}
	switch cfg.Auth {
	case "none":
		key = ""
	case "session":
		if key == "" {
			return cfg, "", errors.New("请填写本次会话的密钥")
		}
	case "env":
		if key == "" {
			return cfg, "", errors.New("未找到所选服务的密钥")
		}
	}
	return cfg, key, nil
}

// SampleDigestASR recognizes one media interval without affecting a batch.
func SampleDigestASR(ctx context.Context, cfg DigestEndpoint, key string, src StreamSource, start, length time.Duration) ([]Cue, error) {
	return sampleDigestASR(ctx, cfg, key, src, start, length, openStreamSubtitleAudio, recognizeDigestChunkForEndpoint)
}

func sampleDigestASR(ctx context.Context, cfg DigestEndpoint, key string, src StreamSource, start, length time.Duration, open func(context.Context, StreamSource) (subtitleAudio, error), recognize func(context.Context, DigestEndpoint, string, []int16) (transcription, error)) ([]Cue, error) {
	cfg, key, err := prepareDigestASR(cfg, key, src)
	if err != nil {
		return nil, err
	}
	length = min(length, 10*time.Second, src.Duration).Truncate(batchTick)
	if length < time.Second {
		return nil, errors.New("样例至少需要 1 秒音频")
	}
	start = min(max(0, start), src.Duration-length).Truncate(batchTick)
	end := start + length
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	audio, err := open(ctx, src)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errBatchRead
	}
	defer audio.Close()
	windows := newBatchWindows(audio, start, end)
	if err := windows.fill(ctx, start, end); err != nil {
		return nil, err
	}
	if windows.end() < end-time.Millisecond || windows.end()-start < time.Second {
		return nil, errBatchEOF
	}
	audible := false
	for _, sample := range windows.pcm {
		if sample != 0 {
			audible = true
			break
		}
	}
	if !audible {
		return nil, errBatchSample
	}
	reply, err := recognize(ctx, cfg, key, windows.pcm)
	if err != nil {
		return nil, err
	}
	if cfg.ASRProtocol == "deepseek_tools_asr" || cfg.ASRFormat == "text" {
		reply.Segments = nil
	}
	cues := reply.cues(media.SubtitlePCM{Start: start, End: windows.end()})
	if len(cues) == 0 {
		return nil, errBatchSample
	}
	return cues, nil
}

func recognizeDigestChunk(ctx context.Context, cfg DigestEndpoint, key string, pcm []int16) (transcription, error) {
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		return recognizeDeepSeekDigestChunk(ctx, cfg, key, pcm)
	}
	if err := ctx.Err(); err != nil {
		return transcription{}, err
	}
	if len(pcm) == 0 || len(pcm) > batchTextCore {
		return transcription{}, errors.New("语音识别片段超出音频限制")
	}
	format := "json"
	segments := cfg.ASRFormat == "segments"
	if segments {
		format = "verbose_json"
	}
	var reply transcription
	err := postTranscription(ctx, configuredClient(nil), Config{BaseURL: cfg.BaseURL, APIKey: key, Model: cfg.Model, Language: cfg.Language}, pcm, format, segments, false, func(body io.Reader) error {
		var err error
		reply, err = decodeDigestTranscription(ctx, body, segments, float64(len(pcm))/batchRate)
		return err
	})
	if errors.Is(err, endpointStatus(http.StatusRequestEntityTooLarge)) {
		hint := "请检查服务上传限制"
		if segments {
			hint += "，或尝试无重叠的片段时间模式"
		}
		return transcription{}, fmt.Errorf("服务拒绝了当前音频大小（%w），%s", endpointStatus(http.StatusRequestEntityTooLarge), hint)
	}
	return reply, err
}

func decodeDigestTranscription(ctx context.Context, body io.Reader, segments bool, seconds float64) (transcription, error) {
	var wire struct {
		Text     *string
		Language string
		Error    json.RawMessage
		Segments json.RawMessage
	}
	limited := &io.LimitedReader{R: body, N: endpointResponseLimit + 1}
	decoder := json.NewDecoder(limited)
	err := decoder.Decode(&wire)
	if err == nil {
		err = decoder.Decode(new(json.RawMessage))
		if err == io.EOF && limited.N > 0 {
			err = nil
		} else if err == nil || err == io.EOF {
			err = errEndpointJSON
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return transcription{}, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return transcription{}, context.DeadlineExceeded
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return transcription{}, errBatchIncompleteResponse
		}
		var syntax *json.SyntaxError
		var shape *json.UnmarshalTypeError
		if err == io.EOF || errors.Is(err, errEndpointJSON) || errors.As(err, &syntax) || errors.As(err, &shape) {
			return transcription{}, errBatchReply
		}
		return transcription{}, errBatchIncompleteResponse
	}
	if len(wire.Error) != 0 && string(wire.Error) != "null" {
		return transcription{}, errBatchReply
	}
	reply := transcription{Language: wire.Language}
	if !segments {
		if wire.Text == nil {
			return transcription{}, errBatchReply
		}
		reply.Text = *wire.Text
		return reply, nil
	}
	var rawSegments []json.RawMessage
	if len(wire.Segments) != 0 && json.Unmarshal(wire.Segments, &rawSegments) != nil {
		return transcription{}, errBatchReply
	}
	if len(rawSegments) == 0 {
		if wire.Text != nil {
			if strings.TrimSpace(*wire.Text) != "" {
				return transcription{}, errBatchSegments
			}
			if rawSegments != nil {
				return reply, nil
			}
		}
		return transcription{}, errBatchReply
	}
	for _, raw := range rawSegments {
		var s struct {
			Start, End *float64
			Text       string
			NoSpeech   float64 `json:"no_speech_prob"`
		}
		if json.Unmarshal(raw, &s) != nil || s.Start == nil || s.End == nil || *s.End <= *s.Start {
			continue
		}
		if *s.End <= 0 || *s.Start >= seconds {
			continue
		}
		reply.Segments = append(reply.Segments, transcriptionSegment{Start: *s.Start, End: *s.End, Text: s.Text, NoSpeech: s.NoSpeech})
	}
	if len(reply.Segments) == 0 {
		return transcription{}, errBatchReply
	}
	return reply, nil
}
