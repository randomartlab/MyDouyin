package aisub

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalModelPaths(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "new models")
	cfg := Config{LocalASR: true, DownloadDir: " " + dest + " ", UseGPU: true, KeepLoaded: true}.Normalized()
	if !cfg.UseGPU || !cfg.KeepLoaded || cfg.DownloadDir != dest || cfg.IsZero() {
		t.Fatal(cfg)
	}
	m := cfg.LocalModel(false)
	if m.destination() != dest || m.GPUSize() != whisperGPU.size || cfg.LocalModel(true).GPUSize() != llamaGPU.size {
		t.Fatal("wrong model destination or GPU runtime")
	}
	if !LocalSupported() {
		t.Skip("Windows model folders")
	}
	t.Setenv("APPDATA", t.TempDir())
	m.Size = 3
	m.digest = fmt.Sprintf("%x", sha256.Sum256([]byte("foo")))
	for _, d := range []string{ModelDirectory(), dest} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, m.Filename), []byte("foo"), 0600); err != nil {
			t.Fatal(err)
		}
		if d != dest {
			if m.Status().ModelReady || m.verifiedPath(t.Context()) != "" {
				t.Fatal("custom folder silently used the default copy")
			}
			reset := m
			reset.downloadDir = ""
			if !reset.Status().ModelReady || reset.verifiedPath(t.Context()) != filepath.Join(d, m.Filename) {
				t.Fatal("reset did not restore default lookup")
			}
			continue
		}
		probes.Clear()
		if !m.Status().ModelReady || m.verifiedPath(t.Context()) != filepath.Join(dest, m.Filename) {
			t.Fatal("model in selected directory was not recognized")
		}
	}
	m.downloadDir = t.TempDir()
	if m.Status().ModelReady || m.verifiedPath(t.Context()) != "" {
		t.Fatal("switching folders retained the old model")
	}
}

func TestLocalASRCPUFallbackWarning(t *testing.T) {
	if !LocalSupported() {
		t.Skip("Windows GPU runtime")
	}
	t.Setenv("APPDATA", t.TempDir())
	cfg := Config{LocalASR: true, UseGPU: true, workers: &localWorkers{}}
	if got := cfg.localASRWarning(); got != "" {
		t.Fatalf("GPU has not been attempted: %q", got)
	}
	cfg.workers.speech.gpuFailed = true
	if got := cfg.localASRWarning(); !strings.Contains(got, "GPU 组件未安装") {
		t.Fatalf("missing runtime is not explained: %q", got)
	}
	if err := os.MkdirAll(whisperGPU.dir(), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"whisper.dll", "ggml-vulkan-whisper.dll", "ggml-base-whisper.dll", "ggml-whisper.dll", "ggml-cpu-whisper.dll"} {
		if err := os.WriteFile(filepath.Join(whisperGPU.dir(), name), []byte{1}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := cfg.localASRWarning(); !strings.Contains(got, "GPU 加速不可用") {
		t.Fatalf("runtime initialization failure is not explained: %q", got)
	}
	cfg.UseGPU = false
	if got := cfg.localASRWarning(); got != "" {
		t.Fatalf("intentional CPU use warned: %q", got)
	}
	cfg.UseGPU, cfg.LocalASR = true, false
	if got := cfg.localASRWarning(); got != "" {
		t.Fatalf("API ASR warned about local GPU: %q", got)
	}
}

func installTestEngine(t *testing.T, dir string, e *localEngine) {
	t.Helper()
	archive := filepath.Join(dir, filepath.Base(e.url))
	sum, err := fileDigest(t.Context(), archive)
	if err != nil || fmt.Sprintf("%x", sum) != e.digest {
		t.Fatalf("wrong fixture %s: %v", archive, err)
	}
	if err := os.MkdirAll(filepath.Dir(e.dir()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := e.installArchive(t.Context(), archive); err != nil {
		t.Fatal(err)
	}
}

func testRecording(t *testing.T, dir string) []int16 {
	t.Helper()
	wav, err := os.ReadFile(filepath.Join(dir, "sample.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) < 44 {
		t.Fatal("invalid recording")
	}
	pcm := make([]int16, (len(wav)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(wav[44+i*2:]))
	}
	return pcm
}

// Exercise the shipped GUI subsystem executable, including its init order,
// Windows pipe handles and automatic shutdown when the player disappears.
func TestLocalPackagedWorkers(t *testing.T) {
	exe, dir := os.Getenv("AISUB_TEST_EXE"), os.Getenv("AISUB_TEST_FIXTURES")
	if !LocalSupported() || exe == "" || dir == "" {
		t.Skip("requires packaged app and Vulkan fixtures")
	}
	t.Setenv("APPDATA", t.TempDir())
	pcm := testRecording(t, dir)
	installTestEngine(t, dir, &whisperGPU)
	installTestEngine(t, dir, &llamaGPU)
	for _, m := range append(LocalModels(false), LocalModels(true)...) {
		tr := m.engine == &llamaCPU
		m.downloadDir = dir
		weights := m.verifiedPath(t.Context())
		if weights == "" && os.Getenv("AISUB_TEST_EXTRA") != "" {
			m.downloadDir = os.Getenv("AISUB_TEST_EXTRA")
			weights = m.verifiedPath(t.Context())
		}
		if weights == "" {
			if m.ID == "tiny" || m.ID == "qwen-0.5b" {
				t.Fatalf("missing %s", m.Name)
			}
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, workerArg)
		cmd.Dir = m.gpu().dir()
		hideLocalCommand(cmd)
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		output, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		enc, dec := gob.NewEncoder(input), gob.NewDecoder(output)
		if err = enc.Encode(workerInit{Translation: tr, GPU: true, ModelID: m.ID, Path: weights}); err != nil {
			t.Fatal(err)
		}
		request := workerInput{PCM: pcm, Language: "en"}
		if tr {
			request = workerInput{Prompt: "<|im_start|>user\nTranslate into Chinese: Hello.<|im_end|>\n<|im_start|>assistant\n"}
		}
		requests := 2
		if m.ID == "small" {
			requests = 12 // catch resident workers that stop after the first few cues
		}
		for range requests {
			started := time.Now()
			if err = enc.Encode(request); err != nil {
				t.Fatal(err)
			}
			var reply workerOutput
			if err = dec.Decode(&reply); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(reply.Device, "Vulkan") || reply.Error != "" || tr && reply.Text == "" || !tr && len(reply.Transcript.Segments) == 0 {
				t.Fatalf("bad response %+v", reply)
			}
			t.Logf("%s PID=%d device=%s elapsed=%s", m.Name, cmd.Process.Pid, reply.Device, time.Since(started))
		}
		input.Close()
		if err = cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

// Opt-in: the same fixtures as TestLocalInferenceOffline plus the pinned
// Whisper.net Runtime.Vulkan nupkg and llama.cpp Vulkan zip, and a Vulkan GPU.
func TestLocalResident(t *testing.T) {
	dir := os.Getenv("AISUB_TEST_FIXTURES")
	if dir == "" || !LocalSupported() {
		t.Skip("requires offline model fixtures")
	}
	t.Setenv("AppData", t.TempDir())
	installTestEngine(t, dir, &whisperCPU)
	installTestEngine(t, dir, &llamaCPU)
	weights := filepath.Join(t.TempDir(), "模型 文件夹")
	if err := os.Mkdir(weights, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []bool{false, true} {
		name := (Config{}).LocalModel(tr).Filename
		if err := os.Link(filepath.Join(dir, name), filepath.Join(weights, name)); err != nil {
			t.Fatal(err)
		}
	}
	pcm := testRecording(t, dir)
	for _, mode := range []string{"CPU", "Fallback", "GPU", "TransientGPU"} {
		t.Run(mode, func(t *testing.T) {
			isGPU := strings.Contains(mode, "GPU")
			if isGPU && os.Getenv("AISUB_TEST_GPU") != "1" {
				t.Skip("requires Vulkan fixtures")
			}
			if isGPU {
				installTestEngine(t, dir, &whisperGPU)
				installTestEngine(t, dir, &llamaGPU)
				probes.Clear()
			}
			cfg := Config{LocalASR: true, TranslateMode: TranslateLocal, DownloadDir: weights, UseGPU: mode != "CPU", KeepLoaded: mode != "TransientGPU"}.Normalized()
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			cfg.workers = &localWorkers{}
			a, b := &cfg.workers.speech, &cfg.workers.translation
			defer a.close()
			defer b.close()
			var pids [2]int
			for i := range 2 {
				start := time.Now()
				asr, err := transcribeLocal(t.Context(), cfg, pcm)
				elapsed := time.Since(start)
				if err != nil || len(asr.Segments) == 0 || asr.Language != "en" || !strings.Contains(strings.ToLower(asr.Segments[0].Text), "americans") {
					t.Fatalf("ASR: %+v, %v", asr, err)
				}
				if warning := cfg.localASRWarning(); (warning != "") != (mode == "Fallback") {
					t.Fatalf("unexpected CPU fallback warning %q for %s", warning, mode)
				}
				values, err := translateLocal(t.Context(), cfg, []string{asr.Segments[0].Text})
				if err != nil || len(values) != 1 || values[0] == "" {
					t.Fatalf("translation: %q, %v", values, err)
				}
				t.Logf("%d %s ASR=%v translation=%v %s", i, cfg.deviceSummary(), elapsed, time.Since(start)-elapsed, values[0])
				for j, w := range []*localWorker{a, b} {
					if w.cpuFailed || w.gpuFailed != (mode == "Fallback") || isGPU != strings.HasPrefix(w.device, "Vulkan") {
						t.Fatalf("unexpected device %q, cpuFailed=%t gpuFailed=%t", w.device, w.cpuFailed, w.gpuFailed)
					}
					if !cfg.KeepLoaded {
						if w.cmd != nil {
							t.Fatal("transient worker leaked")
						}
						continue
					}
					if w.cmd == nil {
						t.Fatal("worker did not stay resident")
					}
					if i > 0 && pids[j] != w.cmd.Process.Pid {
						t.Fatal("worker restarted")
					}
					pids[j] = w.cmd.Process.Pid
				}
			}
			if cfg.KeepLoaded {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				_, err := transcribeLocal(ctx, cfg, pcm)
				if err == nil || a.cmd != nil {
					t.Fatal("seek did not interrupt inference")
				}
			}
		})
	}
}
