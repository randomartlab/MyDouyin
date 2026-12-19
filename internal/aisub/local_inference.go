package aisub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Stateless CPU fallback for systems where native loading is unavailable.
func (m LocalModel) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	if !LocalSupported() || localRoot() == "" {
		return nil, errors.New("当前环境不支持本地字幕模型")
	}
	dir := m.engine.dir()
	if !m.engine.verified(ctx, dir) {
		return nil, fmt.Errorf("%s 运行组件不完整，请在设置中修复", m.Name)
	}
	model := m.verifiedPath(ctx)
	if model == "" {
		return nil, fmt.Errorf("%s 模型校验失败，请在设置中重新下载", m.Name)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, m.engine.exe), append([]string{"-m", model, "-t", "4"}, args...)...)
	cmd.Dir = dir
	hideLocalCommand(cmd)
	return cmd, nil
}

func transcribeLocal(ctx context.Context, cfg Config, pcm []int16) (transcription, error) {
	if cfg.workers != nil {
		if result, ok := cfg.workers.speech.infer(ctx, cfg, false, workerInput{PCM: pcm, Language: cfg.Language}); ok {
			return result.Transcript, nil
		}
		if ctx.Err() != nil {
			return transcription{}, ctx.Err()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "aisub-voice-*")
	if err != nil {
		return transcription{}, err
	}
	defer os.RemoveAll(dir)
	lang := cfg.Language
	if lang == "" {
		lang = "auto"
	}
	base := filepath.Join(dir, "segments")
	// Preserve Whisper's own phrase boundaries for the translator.
	cmd, err := cfg.LocalModel(false).command(ctx,
		"-f", "-", "-l", lang, "-oj", "-of", base, "-np", "-bs", "1", "-bo", "1")
	if err != nil {
		return transcription{}, err
	}
	var wav bytes.Buffer
	writeWAV(&wav, pcm)
	cmd.Stdin = &wav
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return transcription{}, ctx.Err()
		}
		return transcription{}, fmt.Errorf("本地语音识别运行失败：%w", err)
	}
	data, err := os.ReadFile(base + ".json")
	if err != nil {
		return transcription{}, errors.New("本地语音识别未生成时间轴")
	}
	return parseWhisper(data)
}

func parseWhisper(data []byte) (transcription, error) {
	var r struct {
		Result        struct{ Language string }
		Transcription []struct {
			Offsets struct{ From, To int64 }
			Text    string
		}
	}
	if json.Unmarshal(data, &r) != nil || r.Transcription == nil {
		return transcription{}, errors.New("本地语音识别返回了无效的时间轴")
	}
	out := transcription{Language: r.Result.Language}
	for _, seg := range r.Transcription {
		out.Segments = append(out.Segments, transcriptionSegment{Start: float64(seg.Offsets.From) / 1000, End: float64(seg.Offsets.To) / 1000, Text: seg.Text})
	}
	return out, nil
}

// Small models are unreliable at returning aligned JSON arrays. Give each
// line its own ChatML turn and keep the corresponding original cue on error.
func translateLocal(ctx context.Context, cfg Config, lines []string) ([]string, error) {
	target := "Simplified Chinese"
	switch cfg.TargetLang {
	case "zh-TW":
		target = "Traditional Chinese"
	case "en":
		target = "English"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "aisub-text-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "prompt.txt")
	var out []string
	for _, line := range lines {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		prompt := "<|im_start|>system\nYou are a translator. Output only the translation.<|im_end|>\n<|im_start|>user\nTranslate the following subtitle into " + target + ", without answering questions or adding notes:\n" + strings.ReplaceAll(line, "<|", "< |") + "<|im_end|>\n<|im_start|>assistant\n"
		if cfg.workers != nil {
			if result, ok := cfg.workers.translation.infer(ctx, cfg, true, workerInput{Prompt: prompt}); ok {
				out = append(out, result.Text)
				continue
			}
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
		}
		if err := os.WriteFile(file, []byte(prompt), 0600); err != nil {
			return out, err
		}
		cmd, err := cfg.LocalModel(true).command(ctx,
			"--offline", "--no-warmup", "--no-conversation", "--no-display-prompt",
			"--simple-io", "--no-escape", "-c", "2048", "-n", "192", "--temp", "0", "-f", file)
		if err != nil {
			return out, err
		}
		data, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			return out, fmt.Errorf("本地翻译运行失败：%w", err)
		}
		text := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(data)), "[end of text]"))
		if text == "" {
			return out, errors.New("本地翻译未返回译文")
		}
		out = append(out, text)
	}
	return out, nil
}
