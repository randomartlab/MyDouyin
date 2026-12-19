package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/digest"
	"douyin/internal/plugin"
)

type digestState struct {
	extensionID            string
	policy                 plugin.TranscriptPolicy
	open                   bool
	source                 digestSource
	generation             uint64
	cancel                 context.CancelFunc
	busy                   bool
	exporting              bool
	status                 string
	doc                    digest.Document
	track                  int
	search                 string
	selected               string
	list                   ui.ListState
	page                   int
	saving                 bool
	processing             bool
	processKind            string
	processCancel          context.CancelFunc
	sampleCancel           context.CancelFunc
	sampleBusy             bool
	sampleStatus           string
	confirmASRSample       bool
	asrSampleConfirmStart  time.Duration
	asrSampleConfirmLength time.Duration
	nativeDoc              *digest.Document
	asrDoc                 *digest.Document
	showASR                bool
	outlineCache           *digest.OutlineCache
	outlineModel           string
	outlineInputBytes      int
	confirmASR             bool
	asrConfirmGeneration   uint64
	asrConfirmConfig       aisub.DigestEndpoint
	asrConfirmSource       aisub.StreamSource
	asrConfirmSourceHash   [32]byte
	asrConfirmKeyHash      [32]byte
	asrConfirmEstimate     aisub.BatchEstimate
}

func (a *app) openVideoDigest(src digestSource) {
	if validateDigestSource(src) != nil || src.isCurrent == nil || !src.isCurrent() {
		return
	}
	a.closeVideoDigest()
	d := &a.digest
	d.open = true
	d.source = src
	d.track = -1
	d.status = ""
	d.doc = digest.Document{Version: 1, Video: src.ref, AuthorText: strings.TrimSpace(src.authorText), Chapters: []digest.Chapter{}, Summary: []digest.SummaryItem{}}
	d.nativeDoc, d.asrDoc, d.outlineCache = nil, nil, nil
	d.outlineModel, d.outlineInputBytes = "", 0
	d.clearASRConfirmation()
	d.sampleStatus, d.processKind = "", ""
	d.search, d.selected, d.page = "", "", 0
	d.list = ui.ListState{}
	a.loadDigestTrack(src.defaultTrack)
}

func (a *app) closeVideoDigest() {
	d := &a.digest
	d.generation++
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.open, d.busy, d.exporting = false, false, false
	if d.processCancel != nil {
		d.processCancel()
		d.processCancel = nil
	}
	if d.sampleCancel != nil {
		d.sampleCancel()
		d.sampleCancel = nil
	}
	d.processing, d.sampleBusy = false, false
	d.nativeDoc, d.asrDoc, d.outlineCache = nil, nil, nil
	d.showASR = false
	d.outlineModel, d.outlineInputBytes = "", 0
	d.clearASRConfirmation()
	d.sampleStatus, d.processKind = "", ""
	d.extensionID = ""
	d.policy = plugin.TranscriptPolicy{}
	d.source = digestSource{}
	d.doc = digest.Document{}
	d.track, d.search, d.selected, d.page = -1, "", "", 0
	d.saving = false
	d.list = ui.ListState{}
	d.status = ""
}

func (a *app) digestCloseIfStale() {
	if a.digest.open && !a.digestOpenStillCurrent() {
		a.closeVideoDigest()
	}
}

func (d *digestState) resetTranscriptForTrack(src digestSource) {
	d.storeActiveTranscriptDocument()
	base := digest.Document{Version: 1, Video: src.ref, AuthorText: strings.TrimSpace(src.authorText), Chapters: []digest.Chapter{}, Summary: []digest.SummaryItem{}}
	d.nativeDoc = &base
	d.doc = cloneDigestDocument(base)
	d.showASR = false
	d.track = -1
	d.search, d.selected, d.page = "", "", 0
	d.list = ui.ListState{}
}

func (a *app) loadDigestTrack(index int) {
	d := &a.digest
	if !d.open || d.busy || d.processing || d.sampleBusy || d.exporting || d.saving {
		return
	}
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.generation++
	gen, src := d.generation, d.source
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	d.cancel, d.busy = cancel, true
	d.status = "正在读取字幕"
	d.resetTranscriptForTrack(src)
	d.outlineCache = nil
	d.outlineModel, d.outlineInputBytes = "", 0
	d.clearASRConfirmation()
	go func() {
		tracks := append([]digestTrack(nil), src.tracks...)
		needsLogin := false
		discovered := false
		var err error
		if src.discover != nil {
			tracks, needsLogin, err = src.discover(ctx)
			discovered = err == nil
		}
		chosen := index
		if chosen < 0 || chosen >= len(tracks) || tracks[chosen].load == nil {
			chosen = firstUsableDigestTrack(tracks)
		}
		var cues []digest.Cue
		if err == nil && chosen >= 0 {
			load := tracks[chosen].load
			if load == nil {
				err = errors.New("subtitle reader unavailable")
			} else {
				cues, err = load(ctx)
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		a.post(func() {
			if !d.open || d.generation != gen || d.source.isCurrent == nil || !d.source.isCurrent() {
				return
			}
			cancel()
			d.busy = false
			d.cancel = nil
			if discovered {
				d.source.tracks = tracks
				d.source.nativeRequiresLogin = src.nativeRequiresLogin || needsLogin
				if firstUsableDigestTrack(tracks) >= 0 || needsLogin {
					d.source.discover = nil
				}
			}
			if err != nil {
				if !discovered {
					d.source.tracks = tracks
				}
				d.track = chosen
				switch {
				case errors.Is(err, context.DeadlineExceeded):
					d.status = "字幕读取超时"
				case errors.Is(err, context.Canceled):
					d.status = "字幕读取已停止"
				default:
					d.status = "字幕读取失败，可重试"
				}
				if chosen < 0 && (needsLogin || src.nativeRequiresLogin) {
					d.status = "字幕暂不可访问"
				}
				var subtitleErr dySubtitleHTTPError
				if errors.As(err, &subtitleErr) && subtitleErr.status == http.StatusTooManyRequests {
					d.status = "字幕请求受限"
				}
				return
			}
			if chosen < 0 {
				d.source.tracks = tracks
				d.track = -1
				if needsLogin || src.nativeRequiresLogin {
					d.status = "字幕暂不可访问"
				} else {
					d.status = digestFirstNonEmpty(src.nativeUnavailable, "未找到平台字幕")
				}
				return
			}
			cues = digest.NormalizeCues(cues)
			if len(cues) == 0 {
				d.source.tracks = tracks
				d.track = chosen
				if needsLogin || src.nativeRequiresLogin {
					d.status = "字幕暂不可访问"
				} else {
					d.status = "未找到平台字幕"
				}
				return
			}
			d.source.tracks = tracks
			d.track = chosen
			d.status = ""
			totalMs := max(int64(0), src.duration.Milliseconds())
			native := digest.Document{Version: 1, Video: src.ref, AuthorText: strings.TrimSpace(src.authorText), Chapters: []digest.Chapter{}, Summary: []digest.SummaryItem{}}
			native.Transcript = &digest.Transcript{
				Source: "platform", Language: digestFirstNonEmpty(tracks[chosen].lang, "und"), Label: tracks[chosen].label,
				Complete: true, ProcessedMs: totalMs, TotalMs: totalMs, Cues: cues,
			}
			if native.Transcript.TotalMs <= 0 && len(native.Transcript.Cues) > 0 {
				native.Transcript.ProcessedMs = native.Transcript.Cues[len(native.Transcript.Cues)-1].EndMs
			}
			doc := cloneDigestDocument(native)
			d.nativeDoc, d.doc, d.showASR = &native, doc, false
		})
	}()
}

func (a *app) digestASRConfig() (aisub.DigestEndpoint, string, error) {
	profile, ok := a.digestModels.ASRProfile(a.digestModels.ASRProfileID)
	cfg := profile.Endpoint
	if !ok || cfg.BaseURL == "" {
		return cfg, "", errors.New("请先配置视频摘录的 ASR 模型")
	}
	if err := cfg.Validate("asr"); err != nil {
		return cfg, "", err
	}
	key, err := a.resolveDigestKey("asr", profile.ID, cfg, a.digestASRSessionKeys[profile.ID])
	return cfg, key, err
}

func (a *app) digestChatConfig() (aisub.DigestEndpoint, string, error) {
	cfg := a.digestModels.Chat.Normalized("chat")
	if cfg.BaseURL == "" || cfg.Model == "" {
		return cfg, "", errors.New("请先配置视频摘录的 Chat 模型")
	}
	key, err := a.resolveDigestKey("chat", "", cfg, a.digestChatSessionKey)
	return cfg, key, err
}

func cloneDigestDocument(src digest.Document) digest.Document {
	out := src
	if src.Transcript != nil {
		tr := *src.Transcript
		tr.Cues = append([]digest.Cue(nil), src.Transcript.Cues...)
		if src.Transcript.ASRCoverage != nil {
			coverage := *src.Transcript.ASRCoverage
			coverage.Skipped = append([]digest.SkippedRange(nil), coverage.Skipped...)
			tr.ASRCoverage = &coverage
		}
		out.Transcript = &tr
	}
	out.Chapters = append([]digest.Chapter(nil), src.Chapters...)
	for i := range out.Chapters {
		out.Chapters[i].Points = append([]digest.SummaryItem(nil), out.Chapters[i].Points...)
	}
	out.Summary = append([]digest.SummaryItem(nil), src.Summary...)
	return out
}

func (a *app) digestDocumentFromASR(result aisub.BatchResult, ref digest.VideoRef, author string, cfg aisub.DigestEndpoint) digest.Document {
	cues := make([]digest.Cue, 0, len(result.Cues))
	for _, cue := range result.Cues {
		cues = append(cues, digest.CueFromTimes(cue.Start, cue.End, cue.Text))
	}
	coverage := &digest.ASRCoverage{Mode: "preserve_quiet", SkippedMs: result.SkippedMs}
	if result.SkippedMs > 0 {
		coverage.Mode = "trim_quiet"
	}
	for _, quiet := range result.QuietRanges {
		coverage.Skipped = append(coverage.Skipped, digest.SkippedRange{StartMs: quiet.Start.Milliseconds(), EndMs: quiet.End.Milliseconds()})
	}
	language := result.DetectedLang
	if language == "" {
		language = cfg.Language
	}
	if language == "" {
		language = "und"
	}
	label := cfg.Model
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		label = "DeepSeek ASR"
	}
	return digest.Document{
		Version: 1, Video: ref, AuthorText: author,
		Transcript: &digest.Transcript{
			Source: "asr", Language: language, Label: label,
			Complete: result.Complete, ProcessedMs: result.Processed.Milliseconds(), TotalMs: result.Total.Milliseconds(),
			ApproximateTiming: result.ApproximateTiming, ASRCoverage: coverage, Cues: digest.NormalizeCues(cues),
		},
		Chapters: []digest.Chapter{}, Summary: []digest.SummaryItem{},
	}
}

func (a *app) stopDigestProcessing() {
	if a.digest.processCancel != nil {
		a.digest.processCancel()
	}
	if a.digest.sampleCancel != nil {
		a.digest.sampleCancel()
	}
}

func (a *app) startDigestASRSample() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || d.busy || d.processing || d.sampleBusy || d.source.audio == nil || d.confirmASRSample || d.confirmASR {
		return
	}
	cfg, key, err := a.digestASRConfig()
	if err != nil {
		a.toast = err.Error()
		return
	}
	src := d.source.audio()
	if src.Duration <= 0 {
		src.Duration = d.source.duration
	}
	start := time.Duration(0)
	if d.source.playhead != nil {
		start = d.source.playhead()
	}
	start = min(max(0, start), max(0, src.Duration-10*time.Second))
	length := min(10*time.Second, src.Duration).Truncate(time.Second / 16000)
	estimate, err := aisub.EstimateDigestASRSample(src, cfg, start, length)
	if err != nil {
		a.toast = err.Error()
		return
	}
	d.clearASRConfirmation()
	d.confirmASRSample = true
	d.asrConfirmGeneration = d.generation
	d.asrConfirmConfig = cfg
	d.asrConfirmSource = cloneDigestASRSource(src)
	d.asrConfirmSourceHash = digestASRSourceHash(src)
	d.asrConfirmKeyHash = sha256.Sum256([]byte(key))
	d.asrConfirmEstimate = estimate
	d.asrSampleConfirmStart, d.asrSampleConfirmLength = start, length
}

func (a *app) confirmDigestASRSample() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || !d.confirmASRSample || d.busy || d.processing || d.sampleBusy || d.source.audio == nil {
		d.clearASRConfirmation()
		return
	}
	cfg, key, err := a.digestASRConfig()
	if err != nil {
		d.clearASRConfirmation()
		a.toast = err.Error()
		return
	}
	src := d.source.audio()
	if src.Duration <= 0 {
		src.Duration = d.source.duration
	}
	start, length := d.asrSampleConfirmStart, d.asrSampleConfirmLength
	estimate, err := aisub.EstimateDigestASRSample(src, cfg, start, length)
	if err != nil || d.asrConfirmGeneration != d.generation || d.asrConfirmConfig != cfg ||
		d.asrConfirmSourceHash != digestASRSourceHash(src) || d.asrConfirmKeyHash != sha256.Sum256([]byte(key)) || d.asrConfirmEstimate != estimate {
		d.clearASRConfirmation()
		if err != nil {
			a.toast = err.Error()
		} else {
			a.toast = "视频音轨或识别设置已变化，请重新确认"
		}
		return
	}
	src = cloneDigestASRSource(d.asrConfirmSource)
	d.clearASRConfirmation()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	gen := d.generation
	d.sampleCancel = cancel
	d.sampleBusy, d.sampleStatus = true, "正在试转写当前片段…"
	go func() {
		defer cancel()
		cues, err := aisub.SampleDigestASR(ctx, cfg, key, src, start, length)
		a.post(func() {
			if !d.open || d.generation != gen || !a.digestOpenStillCurrent() {
				return
			}
			d.sampleBusy, d.sampleCancel = false, nil
			if err != nil {
				if errors.Is(err, context.Canceled) {
					d.sampleStatus = "试转写已停止"
					return
				}
				d.sampleStatus = "试转写失败：" + err.Error()
				return
			}
			var text strings.Builder
			for i, cue := range cues {
				if i > 0 {
					text.WriteString(" / ")
				}
				text.WriteString(cue.Text)
			}
			d.sampleStatus = "试转写结果：" + text.String()
		})
	}()
}

func (a *app) startDigestASR() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || d.busy || d.processing || d.sampleBusy || d.source.audio == nil {
		return
	}
	if d.confirmASR {
		cfg, key, configErr := a.digestASRConfig()
		src := d.source.audio()
		if src.Duration <= 0 {
			src.Duration = d.source.duration
		}
		estimate, estimateErr := aisub.EstimateDigestBatch(src, cfg)
		if configErr != nil || estimateErr != nil || !d.asrConfirmationMatches(cfg, key, src, estimate) {
			d.clearASRConfirmation()
			if configErr != nil {
				a.toast = configErr.Error()
			} else if estimateErr != nil {
				a.toast = estimateErr.Error()
			} else {
				a.toast = "视频音轨或识别设置已变化，请重新确认"
			}
		}
		return
	}
	if d.confirmASRSample {
		d.clearASRConfirmation()
	}
	cfg, key, err := a.digestASRConfig()
	if err != nil {
		a.toast = err.Error()
		return
	}
	src := d.source.audio()
	if src.Duration <= 0 {
		src.Duration = d.source.duration
	}
	estimate, err := aisub.EstimateDigestBatch(src, cfg)
	if err != nil {
		a.toast = err.Error()
		return
	}
	d.clearASRConfirmation()
	d.asrConfirmGeneration = d.generation
	d.asrConfirmConfig = cfg
	d.asrConfirmSource = cloneDigestASRSource(src)
	d.asrConfirmSourceHash = digestASRSourceHash(src)
	d.asrConfirmKeyHash = sha256.Sum256([]byte(key))
	d.asrConfirmEstimate = estimate
	d.confirmASR = true
}

func (a *app) confirmDigestASR() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || !d.confirmASR || d.busy || d.processing || d.source.audio == nil {
		d.clearASRConfirmation()
		return
	}
	cfg, key, err := a.digestASRConfig()
	if err != nil {
		d.clearASRConfirmation()
		a.toast = err.Error()
		return
	}
	src := d.source.audio()
	if src.Duration <= 0 {
		src.Duration = d.source.duration
	}
	estimate, err := aisub.EstimateDigestBatch(src, cfg)
	if err != nil || !d.asrConfirmationMatches(cfg, key, src, estimate) {
		d.clearASRConfirmation()
		if err != nil {
			a.toast = err.Error()
		} else {
			a.toast = "视频音轨或识别设置已变化，请重新确认"
		}
		return
	}
	src = cloneDigestASRSource(d.asrConfirmSource)
	base := cloneDigestDocument(d.doc)
	d.clearASRConfirmation()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	gen := d.generation
	d.processing, d.processKind, d.processCancel = true, "正在转写整段", cancel
	go func() {
		defer cancel()
		result, err := aisub.TranscribeVOD(ctx, cfg, key, src, aisub.BatchOptions{MaxInputMs: estimate.MaxInputMs, MaxRequests: estimate.MaxRequests}, aisub.BatchResult{}, func(progress aisub.BatchProgress) {
			a.post(func() {
				if d.open && d.generation == gen {
					d.processKind = fmt.Sprintf("转写中：已处理 %s / %s · 请求 %d", formatDigestMillis(progress.Processed.Milliseconds()), formatDigestMillis(progress.Total.Milliseconds()), progress.Requests)
				}
			})
		})
		a.post(func() {
			if d.generation != gen || !d.open || !a.digestOpenStillCurrent() {
				return
			}
			d.processing, d.processCancel = false, nil
			if err != nil && len(result.Cues) == 0 {
				note := "整段转写失败："
				if result.LastRequestUncertain {
					note = "整段转写失败；上游可能已计费："
				}
				d.status = note + err.Error()
				return
			}
			doc := a.digestDocumentFromASR(result, base.Video, base.AuthorText, cfg)
			if d.nativeDoc == nil {
				original := cloneDigestDocument(base)
				original.Transcript, original.Chapters, original.Summary = nil, []digest.Chapter{}, []digest.SummaryItem{}
				d.nativeDoc = &original
			}
			asr := cloneDigestDocument(doc)
			d.asrDoc, d.showASR, d.doc = &asr, true, doc
			if err != nil {
				d.status = "已保留部分转写：" + err.Error()
				if result.LastRequestUncertain {
					d.status = "已保留部分转写；上游可能已计费：" + err.Error()
				}
			} else {
				d.status = ""
			}
		})
	}()
}

func cloneDigestASRSource(src aisub.StreamSource) aisub.StreamSource {
	out := src
	out.DecryptKey = append([]byte(nil), src.DecryptKey...)
	if src.Headers != nil {
		out.Headers = make(map[string]string, len(src.Headers))
		for key, value := range src.Headers {
			out.Headers[key] = value
		}
	}
	return out
}

func digestASRSourceHash(src aisub.StreamSource) [32]byte {
	h := sha256.New()
	write := func(value string) {
		_ = binary.Write(h, binary.BigEndian, uint64(len(value)))
		_, _ = h.Write([]byte(value))
	}
	write(src.Key)
	write(src.URL)
	write(fmt.Sprint(src.Live, "\x00", src.Duration.Nanoseconds()))
	write(fmt.Sprintf("%T:%p", src.Media, src.Media))
	keys := make([]string, 0, len(src.Headers))
	for key := range src.Headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		write(key)
		write(src.Headers[key])
	}
	_ = binary.Write(h, binary.BigEndian, uint64(len(src.DecryptKey)))
	_, _ = h.Write(src.DecryptKey)
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func (d *digestState) asrConfirmationMatches(cfg aisub.DigestEndpoint, key string, src aisub.StreamSource, estimate aisub.BatchEstimate) bool {
	return d.confirmASR && d.asrConfirmGeneration == d.generation &&
		d.asrConfirmConfig == cfg && d.asrConfirmSourceHash == digestASRSourceHash(src) &&
		d.asrConfirmKeyHash == sha256.Sum256([]byte(key)) && d.asrConfirmEstimate == estimate
}

func (d *digestState) clearASRConfirmation() {
	d.confirmASR = false
	d.confirmASRSample = false
	d.asrSampleConfirmStart = 0
	d.asrSampleConfirmLength = 0
	d.asrConfirmGeneration = 0
	d.asrConfirmConfig = aisub.DigestEndpoint{}
	d.asrConfirmSource = aisub.StreamSource{}
	d.asrConfirmSourceHash = [32]byte{}
	d.asrConfirmKeyHash = [32]byte{}
	d.asrConfirmEstimate = aisub.BatchEstimate{}
}

func digestASRFeeEstimate(cfg aisub.DigestEndpoint, estimate aisub.BatchEstimate) string {
	if cfg.ASRRateMicrosPerHour <= 0 || estimate.MaxInputMs <= 0 {
		return "费用未知；上游可能采用不同计费规则"
	}
	costNumerator := new(big.Int).Mul(big.NewInt(cfg.ASRRateMicrosPerHour), big.NewInt(estimate.MaxInputMs))
	microCurrency, remainder := new(big.Int), new(big.Int)
	microCurrency.QuoRem(costNumerator, big.NewInt(3_600_000), remainder)
	if remainder.Sign() > 0 {
		microCurrency.Add(microCurrency, big.NewInt(1))
	}
	amount := new(big.Rat).SetFrac(microCurrency, big.NewInt(1_000_000))
	currency := cfg.Currency
	if currency == "" {
		currency = "币种未设置"
	}
	return fmt.Sprintf("%s%s %s%s", tl("最高约："), amount.FloatString(6), currency, tl("（估算，以上游账单为准）"))
}

func digestASRTarget(cfg aisub.DigestEndpoint) string {
	path := "/audio/transcriptions"
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		path = "/v1/tools/asr"
	}
	endpoint, err := url.JoinPath(cfg.BaseURL, path)
	if err != nil {
		return "服务地址无效"
	}
	return endpoint
}

func formatDigestMillis(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d", ms/3_600_000, ms/60_000%60, ms/1_000%60)
}

func formatDigestBillableDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	seconds := (ms + 999) / 1000
	return fmt.Sprintf("%d 分 %02d 秒", seconds/60, seconds%60)
}

func (d *digestState) storeActiveTranscriptDocument() {
	snapshot := cloneDigestDocument(d.doc)
	if d.showASR {
		d.asrDoc = &snapshot
	} else {
		d.nativeDoc = &snapshot
	}
}

func (d *digestState) selectTranscriptSource(asr bool) {
	if d.processing || d.busy || d.sampleBusy || d.confirmASR || d.confirmASRSample {
		return
	}
	target := d.nativeDoc
	if asr {
		target = d.asrDoc
	}
	if target == nil {
		return
	}
	d.showASR = asr
	d.doc = cloneDigestDocument(*target)
	d.search, d.selected = "", ""
	d.page = 0
	d.list = ui.ListState{}
}

func (a *app) startDigestTranslation() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || d.busy || d.processing || d.doc.Transcript == nil {
		return
	}
	cfg, key, err := a.digestChatConfig()
	if err != nil {
		a.toast = err.Error()
		return
	}
	target := a.digestModels.TargetLanguage
	if target == "" {
		target = "zh-CN"
	}
	batches, _, err := digest.PlanTranslation(d.doc.Transcript.Cues, target, d.doc.Transcript.TranslationLanguage, cfg.ChatInputBytes)
	if err != nil {
		a.toast = err.Error()
		return
	}
	if len(batches) == 0 {
		a.toast = "没有需要翻译的字幕"
		return
	}
	base := cloneDigestDocument(d.doc)
	policy := d.policy
	gen := d.generation
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	d.processing, d.processKind, d.processCancel = true, "正在翻译字幕", cancel
	go func() {
		updates := make(map[string]string)
		for _, batch := range batches {
			values, batchErr := digest.TranslateBatch(ctx, batch, target, func(c context.Context, system, user string, maxTokens int) (string, error) {
				reply, callErr := aisub.DigestChat(c, cfg, key, digest.ApplyInstructions(system, policy.Translation, policy.Outline, policy.Selection), user, maxTokens)
				if callErr != nil {
					return "", callErr
				}
				return reply.Content, nil
			})
			if batchErr != nil {
				err = batchErr
				break
			}
			for id, value := range values {
				updates[id] = value
			}
		}
		a.post(func() {
			if d.generation != gen || !d.open || !a.digestOpenStillCurrent() {
				return
			}
			d.processing, d.processCancel = false, nil
			if err != nil {
				d.status = "翻译失败：" + err.Error()
				return
			}
			if base.Transcript != nil {
				for i := range base.Transcript.Cues {
					if value, ok := updates[base.Transcript.Cues[i].ID]; ok {
						base.Transcript.Cues[i].Translation = value
					}
				}
				base.Transcript.TranslationLanguage, base.Transcript.TranslationModel = target, cfg.Model
			}
			d.doc = base
			d.storeActiveTranscriptDocument()
			d.status = ""
		})
	}()
}

func (a *app) startDigestOutline() {
	d := &a.digest
	if !a.digestOpenStillCurrent() || d.busy || d.processing || d.doc.Transcript == nil || !d.doc.Transcript.Complete {
		return
	}
	cfg, key, err := a.digestChatConfig()
	if err != nil {
		a.toast = err.Error()
		return
	}
	plan, err := digest.PlanOutline(d.doc.Transcript.Cues, cfg.ChatInputBytes)
	if err != nil {
		a.toast = err.Error()
		return
	}
	if d.outlineCache == nil || d.outlineModel != cfg.BaseURL+"\x00"+cfg.Model+"\x00"+cfg.ChatLimitField || d.outlineInputBytes != cfg.ChatInputBytes {
		d.outlineCache = &digest.OutlineCache{}
		d.outlineModel = cfg.BaseURL + "\x00" + cfg.Model + "\x00" + cfg.ChatLimitField
		d.outlineInputBytes = cfg.ChatInputBytes
	}
	policy := d.policy
	cache := d.outlineCache
	gen := d.generation
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	d.processing, d.processKind, d.processCancel = true, "正在生成 AI 整理", cancel
	go func() {
		result, runErr := digest.BuildOutline(ctx, plan, func(c context.Context, system, user string, maxTokens int) (string, error) {
			reply, callErr := aisub.DigestChat(c, cfg, key, digest.ApplyInstructions(system, policy.Translation, policy.Outline, policy.Selection), user, maxTokens)
			if callErr != nil {
				return "", callErr
			}
			return reply.Content, nil
		}, cache)
		a.post(func() {
			if d.generation != gen || !d.open || !a.digestOpenStillCurrent() {
				return
			}
			d.processing, d.processCancel = false, nil
			if runErr != nil {
				d.status = "整理失败：" + runErr.Error()
				return
			}
			d.doc.Chapters, d.doc.Summary = result.Chapters, result.Summary
			d.storeActiveTranscriptDocument()
			d.page = 0
			d.status = ""
		})
	}()
}

func (a *app) videoDigestDialog(c *ui.Context) {
	d := &a.digest
	if !d.open {
		return
	}
	if !a.digestOpenStillCurrent() {
		a.closeVideoDigest()
		return
	}
	w, h := c.Size()
	pw, ph, _ := dialogSafeSize(c, 760, 620, 32, 32)
	wasOpen := d.open
	ui.DialogBase(c.Key("video-digest"), &d.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.62))
		panel.Width(min(pw, w-32)).MaxHeight(min(ph, h-32)).Radius(16).Padding(18).Gap(10).Background(pal.popover).Label(tl("视频摘录"))
		ui.Row(c.Key("video-digest-header")).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c.Key("video-digest-title")).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tl("视频摘录")).FontSize(17).FontWeight(700).TextColor(pal.strong)
				ui.Text(c, tl(fmt.Sprintf("%s · %s · %s", d.source.ref.Platform, digestFirstNonEmpty(d.source.ref.Title, d.source.ref.ID), d.source.ref.ID))).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
			})
			if iconButton(c.Key("video-digest-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				a.closeVideoDigest()
			}
		})
		if len(d.source.tracks) > 0 {
			ui.Scroll(c.Key("video-digest-tracks")).Height(42).Children(func() {
				ui.Row(c.Key("video-digest-track-row")).Gap(5).Children(func() {
					for i, track := range d.source.tracks {
						button := ui.ButtonBase(c.Key(fmt.Sprintf("video-digest-track-%d", i))).Height(30).PaddingX(9).Radius(7).Label(tl(track.label)).FocusRing(true).Disabled(track.load == nil || d.busy || d.processing || d.sampleBusy || d.exporting || d.saving)
						if d.track == i {
							button.Background(pal.accent.Alpha(0.18))
						} else if button.Hovered() {
							button.Background(pal.hover)
						}
						button.Children(func() {
							ui.Text(c, tl(track.label)).FontSize(12).TextColor(onOff(d.track == i, pal.accent, pal.text)).SingleLine()
						})
						if button.Clicked() && !d.busy && !d.processing && !d.sampleBusy && !d.exporting && !d.saving && track.load != nil {
							a.loadDigestTrack(i)
						}
					}
				})
			})
		}
		if d.status != "" || d.processing || d.sampleBusy {
			ui.Row(c.Key("video-digest-status")).Gap(8).AlignItems(ui.Center).Children(func() {
				status := d.status
				if d.processing {
					status = d.processKind
				}
				if d.sampleBusy {
					status = d.sampleStatus
				}
				ui.Text(c, tl(status)).FontSize(12.5).TextColor(pal.muted).Grow(1).MaxLines(2)
				if (d.processing || d.sampleBusy) && ui.Button(c.Key("video-digest-stop"), tl("停止")).Clicked() {
					a.stopDigestProcessing()
				}
				if d.status == "字幕暂不可访问" && d.source.nativeLogin != nil && !d.exporting && !d.saving && ui.Button(c.Key("video-digest-login"), tl("登录后读取 B 站字幕")).Clicked() {
					nativeLogin := d.source.nativeLogin
					a.closeVideoDigest()
					nativeLogin()
				}
				if !d.busy && !d.processing && !d.sampleBusy && !d.exporting && !d.saving && (d.source.discover != nil || d.track >= 0 && d.track < len(d.source.tracks) && d.source.tracks[d.track].load != nil) && ui.Button(c.Key("video-digest-retry"), tl("重试")).Clicked() {
					a.loadDigestTrack(d.track)
				}
			})
		}
		if d.nativeDoc != nil && d.asrDoc != nil {
			ui.Row(c.Key("video-digest-transcript-source")).Gap(6).Children(func() {
				nativeLabel := "原始内容"
				if d.nativeDoc.Transcript != nil {
					nativeLabel = "平台字幕"
				}
				if choice(c, nativeLabel, !d.showASR).Clicked() {
					d.selectTranscriptSource(false)
				}
				if choice(c, "ASR 转写", d.showASR).Clicked() {
					d.selectTranscriptSource(true)
				}
			})
		}
		ui.Row(c.Key("video-digest-pages")).Gap(6).Children(func() {
			labels := []string{"字幕"}
			if d.doc.AuthorText != "" {
				labels = append(labels, "作者文案")
			}
			if d.doc.Transcript != nil {
				labels = append(labels, "AI 整理")
			}
			for i, label := range labels {
				if choice(c, label, d.page == i).Clicked() {
					d.page = i
				}
			}
		})
		outlinePage := 1
		if d.doc.AuthorText != "" {
			outlinePage = 2
		}
		if d.page == outlinePage && d.doc.Transcript != nil {
			ui.Scroll(c.Key("video-digest-outline")).Grow(1).MinHeight(120).Children(func() {
				if len(d.doc.Chapters) == 0 && len(d.doc.Summary) == 0 {
					ui.Text(c, tl("暂无 AI 整理")).TextColor(pal.muted)
				}
				for _, chapter := range d.doc.Chapters {
					ui.Text(c, tl(chapter.Title)).FontSize(14).FontWeight(700).TextColor(pal.strong)
					for _, point := range chapter.Points {
						ui.Text(c, tl("• "+point.Text)).FontSize(13).TextColor(pal.text)
					}
				}
				for _, point := range d.doc.Summary {
					ui.Text(c, tl("• "+point.Text)).FontSize(13).TextColor(pal.text)
				}
			})
		} else if d.page == 1 && d.doc.AuthorText != "" {
			ui.Row(c.Key("video-digest-author-actions")).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("video-digest-copy-author"), tl("复制作者文案")).Disabled(d.exporting || d.saving).Clicked() {
					if err := copyText(d.doc.AuthorText); err != nil {
						a.toast = "复制失败"
					} else {
						a.toast = "已复制作者文案"
					}
				}
			})
			ui.Scroll(c.Key("video-digest-author")).Grow(1).MinHeight(120).Children(func() {
				rawText(c, d.doc.AuthorText).TextColor(pal.text).FontSize(14)
			})
		} else {
			digestCues := []digest.Cue(nil)
			if d.doc.Transcript != nil {
				digestCues = d.doc.Transcript.Cues
			}
			ui.Row(c.Key("video-digest-search-row")).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c.Key("video-digest-search"), &d.search).Width(240).Height(32).Placeholder(tl("搜索原句")).Label(tl("搜索原句"))
				if ui.Button(c.Key("video-digest-copy"), tl("复制原句")).Disabled(d.selected == "" || d.busy || d.exporting || d.saving).Clicked() {
					if cue, ok := digestCueByID(digestCues, d.selected); ok {
						if err := copyText(cue.Original); err != nil {
							a.toast = "复制失败"
						} else {
							a.toast = "已复制原句"
						}
					}
				}
			})
			filtered := filterDigestCues(digestCues, d.search)
			d.list.KeepOffset = true
			d.list.Key = func(row int) any { return filtered[row].ID }
			if len(filtered) == 0 {
				msg := "暂无字幕"
				if len(digestCues) > 0 {
					msg = "没有匹配的字幕"
				}
				ui.Box(c.Key("video-digest-empty")).Grow(1).Center().Children(func() { ui.Text(c, tl(msg)).TextColor(pal.muted) })
			} else {
				ui.List(c.Key("video-digest-cues"), &d.list, len(filtered), func(row int) {
					cue := filtered[row]
					ui.Row(c.Key("video-digest-cue-row")).Gap(8).Padding(5, 4).AlignItems(ui.Start).Children(func() {
						if ui.Button(c.Key("seek"), tl(formatDigestMillis(cue.StartMs))).Width(82).Height(28).Clicked() && d.source.isCurrent != nil && d.source.seek != nil && d.source.isCurrent() {
							d.source.seek(time.Duration(cue.StartMs) * time.Millisecond)
						}
						rowButton := ui.ButtonBase(c.Key("cue")).Grow(1).Padding(5, 7).Radius(6).FocusRing(true).Label(rawStr(cue.Original))
						if d.selected == cue.ID {
							rowButton.Background(pal.accent.Alpha(0.12))
						}
						rowButton.Children(func() {
							ui.Column(c.Key("cue-text")).Gap(3).Children(func() {
								rawText(c, cue.Original).TextColor(pal.strong).FontSize(13)
								if cue.Translation != "" {
									rawText(c, cue.Translation).TextColor(pal.muted).FontSize(12)
								}
							})
						})
						if rowButton.Clicked() {
							d.selected = cue.ID
						}
					})
				}).Grow(1).MinHeight(100)
			}
		}
		canExport := d.doc.AuthorText != "" || d.doc.Transcript != nil && len(d.doc.Transcript.Cues) > 0 || len(d.doc.Summary) > 0 || len(d.doc.Chapters) > 0
		if d.page == 0 && !d.processing && !d.sampleBusy {
			if ui.Button(c.Key("video-digest-sample-asr"), tl("试转写当前片段")).Disabled(d.source.audio == nil || d.confirmASR || d.confirmASRSample).Clicked() {
				a.startDigestASRSample()
			}
			if ui.Button(c.Key("video-digest-asr"), tl("转写整段")).Disabled(d.source.audio == nil || d.confirmASR || d.confirmASRSample).Clicked() {
				a.startDigestASR()
			}
			if d.doc.Transcript != nil && d.doc.Transcript.Complete && len(d.doc.Transcript.Cues) > 0 {
				if ui.Button(c.Key("video-digest-translate"), tl("翻译字幕")).Clicked() {
					a.startDigestTranslation()
				}
				if ui.Button(c.Key("video-digest-outline"), tl("生成 AI 整理")).Clicked() {
					a.startDigestOutline()
				}
			}
		}
		ui.Row(c.Key("video-digest-export")).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			if d.busy || d.processing || d.sampleBusy || d.exporting || d.saving {
				status := d.processKind
				if d.busy {
					status = "正在读取字幕"
				}
				if d.sampleBusy {
					status = d.sampleStatus
				}
				if status == "" {
					status = onOff(d.exporting, "正在选择导出位置", "正在保存摘录")
				}
				ui.Text(c, tl(status)).FontSize(12).TextColor(pal.muted).Grow(1)
				return
			}
			for _, item := range []struct{ label, format string }{{"导出 TXT", "txt"}, {"导出 Markdown", "md"}, {"导出 JSON", "json"}} {
				if d.allowsFormat(item.format) && ui.Button(c.Key("export-"+item.format), tl(item.label)).Disabled(!canExport).Clicked() {
					a.saveVideoDigest(item.format)
				}
			}
			if ui.Button(c.Key("video-digest-copy-all"), tl("复制全文")).Disabled(!canExport).Clicked() && canExport {
				data, err := digest.Export(d.doc, "txt")
				if err != nil {
					a.toast = "无法导出视频摘录"
				} else if err := copyText(string(data)); err != nil {
					a.toast = "复制失败"
				} else {
					a.toast = "已复制全文"
				}
			}
			complete := d.doc.Transcript != nil && d.doc.Transcript.Complete
			hasSRT := complete && len(d.doc.Transcript.Cues) > 0
			if d.allowsFormat("srt") && ui.Button(c.Key("export-srt"), tl("导出 SRT")).Disabled(!hasSRT).Clicked() && hasSRT {
				a.saveVideoDigest("srt")
			}
		})
	})
	if (d.confirmASR || d.confirmASRSample) && d.open {
		confirmOpen := true
		ui.DialogBase(c.Key("video-digest-asr-confirm"), &confirmOpen, func(back, panel ui.Element) {
			back.Background(ui.RGBA(0, 0, 0, 0.58))
			title := "确认整段转写"
			if d.confirmASRSample {
				title = "确认试转写"
			}
			panel.Width(min(440, w-32)).Radius(16).MaxHeight(min(520, h-32)).Padding(20).Gap(12).Background(pal.popover).Label(tl(title))
			ui.Text(c, tl(title)).FontSize(17).FontWeight(700).TextColor(pal.strong)
			rawText(c, fmt.Sprintf(tl("视频：%s"), d.source.ref.Title)).FontSize(13).TextColor(pal.text).MaxLines(2)
			modelLabel := d.asrConfirmConfig.Model
			if d.asrConfirmConfig.ASRProtocol == "deepseek_tools_asr" {
				modelLabel = "DeepSeek ASR"
			}
			rawText(c, fmt.Sprintf(tl("识别模型：%s"), modelLabel)).FontSize(13).TextColor(pal.text).MaxLines(2)
			rawText(c, fmt.Sprintf(tl("发送端点：%s"), digestASRTarget(d.asrConfirmConfig))).FontSize(13).TextColor(pal.text).MaxLines(2)
			rawText(c, fmt.Sprintf(tl("预计最多 %d 次请求，计费音频时长上限 %s"), d.asrConfirmEstimate.MaxRequests, formatDigestBillableDuration(d.asrConfirmEstimate.MaxInputMs))).FontSize(13).TextColor(pal.text).MaxLines(3)
			ui.Text(c, tl(digestASRFeeEstimate(d.asrConfirmConfig, d.asrConfirmEstimate))).FontSize(13).TextColor(pal.text).MaxLines(2)
			if d.asrConfirmConfig.ASRProtocol == "deepseek_tools_asr" {
				ui.Text(c, tl(fmt.Sprintf("单次 WAV 文件上限估算：%.2f MiB", float64(d.asrConfirmEstimate.MaxUploadBytes)/(1<<20)))).FontSize(13).TextColor(pal.text).MaxLines(2)
			}
			if d.confirmASRSample {
				rawText(c, fmt.Sprintf(tl("样例时长：%s"), formatDigestBillableDuration(d.asrSampleConfirmLength.Milliseconds()))).FontSize(13).TextColor(pal.text).MaxLines(2)
			}
			ui.Text(c, tl("估算不保证上游实际价格；请求中断时上游可能已计费。确认前不会上传音频。")).FontSize(12).TextColor(pal.muted).MaxLines(3)
			ui.Row(c.Key("video-digest-asr-confirm-actions")).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c.Key("video-digest-asr-cancel"), tl("取消")).Clicked() {
					confirmOpen = false
					d.clearASRConfirmation()
				}
				if ui.Button(c.Key("video-digest-asr-confirm-send"), tl("确认并转写")).Clicked() {
					if d.confirmASRSample {
						a.confirmDigestASRSample()
					} else {
						a.confirmDigestASR()
					}
					confirmOpen = d.confirmASR || d.confirmASRSample
				}
			})
		})
		if !confirmOpen && (d.confirmASR || d.confirmASRSample) {
			d.clearASRConfirmation()
		}
	}
	if wasOpen && !d.open {
		a.closeVideoDigest()
	}
}

func digestCueByID(cues []digest.Cue, id string) (digest.Cue, bool) {
	for _, cue := range cues {
		if cue.ID == id {
			return cue, true
		}
	}
	return digest.Cue{}, false
}

func filterDigestCues(cues []digest.Cue, query string) []digest.Cue {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return cues
	}
	out := make([]digest.Cue, 0, len(cues))
	for _, cue := range cues {
		if strings.Contains(strings.ToLower(cue.Original), query) || strings.Contains(strings.ToLower(cue.Translation), query) {
			out = append(out, cue)
		}
	}
	return out
}

func (a *app) saveVideoDigest(format string) {
	d := &a.digest
	if !a.digestOpenStillCurrent() || d.busy || d.processing || d.exporting || d.saving {
		return
	}
	if !d.allowsFormat(format) {
		return
	}
	ext := "." + format
	var data []byte
	if format == "srt" {
		var err error
		data, err = videoDigestSRT(d.doc)
		if err != nil {
			a.toast = "没有可导出的字幕"
			return
		}
	} else {
		var err error
		data, err = digest.Export(d.doc, format)
		if err != nil {
			a.toast = "无法导出视频摘录"
			return
		}
	}
	if len(data) == 0 || d.doc.AuthorText == "" && (d.doc.Transcript == nil || len(d.doc.Transcript.Cues) == 0) && len(d.doc.Summary) == 0 && len(d.doc.Chapters) == 0 {
		a.toast = "没有可导出的内容"
		return
	}
	id := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_", r) {
			return r
		}
		return '_'
	}, d.doc.Video.ID)
	id = strings.Trim(id, "_")
	if id == "" {
		id = "video"
	}
	if len(id) > 96 {
		id = id[:96]
	}
	base := d.doc.Video.Platform + "-" + id
	if d.doc.Video.PartID != "" {
		base += "-p" + d.doc.Video.PartID
	}
	base += "-摘录"
	gen, win := d.generation, a.win
	if win == nil {
		a.toast = "无法保存摘录，请检查目录和权限"
		return
	}
	d.exporting = true
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: tl("导出视频摘录"), DefaultPath: base + ext})
		if err != nil || dest == "" {
			a.post(func() {
				if d.generation == gen {
					d.exporting = false
				}
			})
			return
		}
		a.post(func() {
			if d.generation != gen {
				return
			}
			d.exporting = false
			if !d.open || !a.digestOpenStillCurrent() || d.saving {
				return
			}
			destExt := strings.ToLower(filepath.Ext(dest))
			if destExt == "" {
				dest += ext
			} else if destExt != ext {
				a.toast = "文件扩展名与所选格式不一致"
				return
			}
			d.saving = true
			go func() {
				err := writeDigestExport(dest, data)
				a.post(func() {
					if d.generation != gen {
						return
					}
					d.saving = false
					if !d.open || !a.digestOpenStillCurrent() {
						return
					}
					if err != nil {
						if errors.Is(err, os.ErrExist) {
							a.toast = "文件已存在，请另存为"
						} else {
							a.toast = "无法安全保存，请另选目录"
						}
						return
					}
					a.toast = "已导出视频摘录"
				})
			}()
		})
	}()
}

func videoDigestSRT(doc digest.Document) ([]byte, error) {
	if doc.Transcript == nil || !doc.Transcript.Complete || len(doc.Transcript.Cues) == 0 {
		return nil, errors.New("no complete transcript to export")
	}
	cues := make([]subtitleSRTCue, 0, len(doc.Transcript.Cues))
	for _, cue := range doc.Transcript.Cues {
		if cue.StartMs < 0 || cue.EndMs <= cue.StartMs {
			continue
		}
		cues = append(cues, subtitleSRTCue{
			From: time.Duration(cue.StartMs) * time.Millisecond,
			To:   time.Duration(cue.EndMs) * time.Millisecond,
			Text: cue.Original,
		})
	}
	if len(cues) == 0 {
		return nil, errors.New("no valid subtitle cues to export")
	}
	return formatSRT(cues), nil
}

func writeDigestExport(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".video-digest-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	return nil
}
