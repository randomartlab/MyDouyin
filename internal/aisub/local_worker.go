package aisub

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Each side of the session has one owner (ASR loop or translation loop).
// Separate processes also isolate incompatible GGML versions and driver faults.
type localWorkers struct{ speech, translation localWorker }

type localWorker struct {
	cmd                  *exec.Cmd
	in                   io.WriteCloser
	send                 *gob.Encoder
	recv                 *gob.Decoder
	device               string
	gpuFailed, cpuFailed bool
}

const workerArg = "--internal-aisub-worker"

type workerInit struct {
	Translation, GPU bool
	ModelID, Path    string
}

type workerInput struct {
	PCM      []int16
	Language string
	Prompt   string
}

type workerOutput struct {
	Device     string
	Transcript transcription
	Text       string
	Error      string
}

func (w *localWorker) close() {
	if w.cmd == nil {
		return
	}
	_ = w.in.Close()
	_ = w.cmd.Process.Kill()
	_ = w.cmd.Wait()
	w.cmd, w.in, w.send, w.recv = nil, nil, nil, nil
}

func (w *localWorker) start(ctx context.Context, cfg Config, translation, gpu bool) error {
	m := cfg.LocalModel(translation)
	e := m.engine
	if gpu {
		e = m.gpu()
	}
	if !e.present() {
		return errors.New("missing runtime")
	}
	path := m.verifiedPath(ctx)
	if path == "" {
		return errors.New("invalid model")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, workerArg)
	cmd.Dir = e.dir()
	hideLocalCommand(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	w.cmd, w.in, w.send, w.recv = cmd, in, gob.NewEncoder(in), gob.NewDecoder(out)
	return w.send.Encode(workerInit{Translation: translation, GPU: gpu, ModelID: m.ID, Path: path})
}

func (w *localWorker) exchange(ctx context.Context, cfg Config, translation, gpu bool, input workerInput) (workerOutput, error) {
	var reply workerOutput
	if w.cmd == nil {
		if err := w.start(ctx, cfg, translation, gpu); err != nil {
			return reply, err
		}
	}
	// Cancellation must also unblock a pipe write when the driver hangs.
	proc := w.cmd.Process
	stop := context.AfterFunc(ctx, func() { _ = proc.Kill() })
	defer stop()
	if err := w.send.Encode(input); err != nil {
		return reply, err
	}
	if err := w.recv.Decode(&reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	w.device = reply.Device
	return reply, nil
}

// Retry a broken GPU runtime on CPU once per session. If native CPU loading
// fails too, the caller still has the original, verified command line tools.
func (w *localWorker) infer(ctx context.Context, cfg Config, translation bool, input workerInput) (workerOutput, bool) {
	if !cfg.KeepLoaded {
		defer w.close()
	}
	for _, gpu := range []bool{true, false} {
		if gpu && (!cfg.UseGPU || w.gpuFailed) || !gpu && w.cpuFailed {
			continue
		}
		limit := 60 * time.Second
		if gpu {
			limit = 35 * time.Second
		}
		request, cancel := context.WithTimeout(ctx, limit)
		out, err := w.exchange(request, cfg, translation, gpu, input)
		cancel()
		if err == nil {
			return out, true
		}
		w.close()
		if ctx.Err() != nil {
			return workerOutput{}, false
		}
		log.Printf("aisub: %s GPU=%t: %v", cfg.LocalModel(translation).Name, gpu, err)
		if gpu {
			w.gpuFailed = true
		} else {
			w.cpuFailed = true
		}
	}
	w.device = "CPU"
	return workerOutput{}, false
}

// Called by the ASR owner after inference, without reading the independent
// translation worker. A requested GPU must not silently become CPU playback.
func (c Config) localASRWarning() string {
	if !c.LocalASR || !c.UseGPU || c.workers == nil || !c.workers.speech.gpuFailed {
		return ""
	}
	if !c.LocalModel(false).gpu().present() {
		return "GPU 组件未安装，当前使用 CPU。请在 AI 字幕设置中下载 GPU 组件"
	}
	return "GPU 加速不可用，当前使用 CPU，字幕可能延迟"
}

func (c Config) deviceSummary() string {
	if c.workers == nil {
		return ""
	}
	var devices []string
	for _, w := range []*localWorker{&c.workers.speech, &c.workers.translation} {
		if w.device == "" {
			continue
		}
		device := w.device
		if w.gpuFailed {
			device = "GPU → CPU"
		}
		devices = append(devices, device)
	}
	if len(devices) == 0 {
		return ""
	}
	return fmt.Sprintf(" (%s)", strings.Join(devices, " / "))
}
