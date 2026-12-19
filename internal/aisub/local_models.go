package aisub

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// The selected directory supplies weights only. Runtime files and download
// URLs always come from the pinned catalog.
type LocalModel struct {
	ID, Name, Filename string
	Size               int64
	digest             string
	repo               string
	engine             *localEngine
	downloadDir        string
	useGPU             bool
}

type localEngine struct {
	version, exe, url, assetURL string
	size                        int64
	digest, treeDigest          string
}

var whisperCPU = localEngine{
	"whisper-v1.8.2", "whisper-cli.exe", "https://github.com/ggml-org/whisper.cpp/releases/download/v1.8.2/whisper-bin-x64.zip",
	"https://api.github.com/repos/ggml-org/whisper.cpp/releases/assets/304492409",
	3832432, "b1514ebc099765e39fa37eb780b92a140a94c86bb0b3b3d98226b38825979732", "7fa7ee163c3826c4c92df19c0b9d485a85f80f39fae5dd06b36d77740a8c8b31",
}
var llamaCPU = localEngine{
	"llama-b7600", "llama-completion.exe", "https://github.com/ggml-org/llama.cpp/releases/download/b7600/llama-b7600-bin-win-cpu-x64.zip",
	"https://api.github.com/repos/ggml-org/llama.cpp/releases/assets/335144513",
	22472977, "c96c16f15a22568819c9e968ddd3593e6346a7c69436b256041d29e7a18079a1", "f175660734cbb10bafb2224cbff5a9d819dad8e984f4498a17531c28dfd0da21",
}

var whisperGPU = localEngine{
	"whisper-vulkan-1.8.1", "", "https://api.nuget.org/v3-flatcontainer/whisper.net.runtime.vulkan/1.8.1/whisper.net.runtime.vulkan.1.8.1.nupkg",
	"https://www.nuget.org/api/v2/package/Whisper.net.Runtime.Vulkan/1.8.1",
	12918586, "bdb4eaba49348194c5e8774ff208bb9d056f1ce58e3e8c00a4f8fd1e88f245d1", "8739c07202929f0ab3d4f6d25134d92b9dfee06e8d85197f3806bef177046e14",
}
var llamaGPU = localEngine{
	"llama-vulkan-b7600", "", "https://github.com/ggml-org/llama.cpp/releases/download/b7600/llama-b7600-bin-win-vulkan-x64.zip",
	"https://api.github.com/repos/ggml-org/llama.cpp/releases/assets/335144674",
	37707879, "f4a4f781b00fe1217446c4189dbe96ccc366e093293f715a688dfb8617cab6f5", "0e5a52155df20d642f3f829fcf3c8bf2aeb662d4fafd6c4e822f97b015c65e22",
}

func (m LocalModel) gpu() *localEngine {
	if m.engine == &llamaCPU {
		return &llamaGPU
	}
	return &whisperGPU
}

func (m LocalModel) GPUSize() int64 { return m.gpu().size }

func LocalSupported() bool { return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" }

func model(id, name, file string, size int64, digest, repo string, engine *localEngine) LocalModel {
	return LocalModel{ID: id, Name: name, Filename: file, Size: size, digest: digest, repo: repo, engine: engine}
}

func LocalModels(translation bool) []LocalModel {
	if translation {
		return []LocalModel{
			model("qwen-0.5b", "Qwen2.5 0.5B", "qwen2.5-0.5b-instruct-q4_k_m.gguf", 491400032, "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db", "Qwen/Qwen2.5-0.5B-Instruct-GGUF", &llamaCPU),
			model("qwen-1.5b", "Qwen2.5 1.5B", "qwen2.5-1.5b-instruct-q4_k_m.gguf", 1117320736, "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e", "Qwen/Qwen2.5-1.5B-Instruct-GGUF", &llamaCPU),
		}
	}
	const repo = "ggerganov/whisper.cpp"
	return []LocalModel{
		model("tiny", "Whisper Tiny", "ggml-tiny.bin", 77691713, "be07e048e1e599ad46341c8d2a135645097a538221678b7acdd1b1919c6e1b21", repo, &whisperCPU),
		model("base", "Whisper Base", "ggml-base.bin", 147951465, "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe", repo, &whisperCPU),
		model("small", "Whisper Small", "ggml-small.bin", 487601967, "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b", repo, &whisperCPU),
		model("medium", "Whisper Medium", "ggml-medium.bin", 1533763059, "6c14d5adee5f86394037b4e4e8b59f1673b6cee10e3cf0b11bbdbee79c156208", repo, &whisperCPU),
	}
}

func (c Config) LocalModel(translation bool) LocalModel {
	id := strings.TrimSpace(c.WhisperModel)
	if translation {
		id = strings.TrimSpace(c.TranslationModel)
	}
	models := LocalModels(translation)
	selected := models[0]
	for _, m := range models {
		if id == m.ID {
			selected = m
			break
		}
	}
	selected.downloadDir = strings.TrimSpace(c.DownloadDir)
	selected.useGPU = c.UseGPU
	return selected
}

func (m LocalModel) destination() string {
	if m.downloadDir != "" {
		return m.downloadDir
	}
	return ModelDirectory()
}

func localRoot() string {
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, "Douyin", "ai-subtitles")
}

func ModelDirectory() string {
	if root := localRoot(); root != "" {
		return filepath.Join(root, "models")
	}
	return ""
}

func (e *localEngine) dir() string { return filepath.Join(localRoot(), "runtime", e.version) }

type ModelStatus struct{ ModelReady, RuntimeReady bool }

// Validate runs on every player frame. Limit filesystem probes to once every
// two seconds per selection. Install invalidates the cache immediately.
type modelKey struct {
	root, dir, id string
	gpu           bool
}
type modelProbe struct {
	ModelStatus
	at time.Time
}

var probes sync.Map

func (m LocalModel) Status() ModelStatus {
	if !LocalSupported() || localRoot() == "" || m.engine == nil {
		return ModelStatus{}
	}
	key := modelKey{localRoot(), m.downloadDir, m.ID, m.useGPU}
	if v, ok := probes.Load(key); ok && time.Since(v.(modelProbe).at) < 2*time.Second {
		return v.(modelProbe).ModelStatus
	}
	st := ModelStatus{ModelReady: m.existingPath() != "", RuntimeReady: m.engine.present() && (!m.useGPU || m.gpu().present())}
	probes.Store(key, modelProbe{st, time.Now()})
	return st
}

func (m LocalModel) existingPath() string {
	dir := m.destination()
	if !filepath.IsAbs(dir) || !filepath.IsLocal(m.Filename) {
		return ""
	}
	path := filepath.Join(dir, m.Filename)
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() == m.Size {
		return path
	}
	return ""
}

func (e *localEngine) present() bool {
	names := []string{e.exe, "ggml.dll", "ggml-base.dll"}
	switch e {
	case &whisperGPU:
		names = []string{"whisper.dll", "ggml-vulkan-whisper.dll", "ggml-base-whisper.dll", "ggml-whisper.dll", "ggml-cpu-whisper.dll"}
	case &llamaGPU:
		names = []string{"llama.dll", "ggml.dll", "ggml-base.dll", "ggml-vulkan.dll"}
	case &whisperCPU:
		names = append(names, "whisper.dll", "ggml-cpu.dll")
	case &llamaCPU:
		names = append(names, "llama.dll")
	}
	for _, name := range names {
		if st, err := os.Stat(filepath.Join(e.dir(), name)); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return false
		}
	}
	return true
}

func (c Config) validateLocal(translation bool) error {
	if !LocalSupported() {
		return errors.New("本地字幕模型暂仅支持 Windows x64")
	}
	if localRoot() == "" {
		return errors.New("无法获取本地字幕模型目录")
	}
	m := c.LocalModel(translation)
	if translation && m.ID != c.TranslationModel || !translation && m.ID != c.WhisperModel {
		return errors.New("请重新选择本地字幕模型")
	}
	// The CPU runtime is always installed first and remains usable if the
	// optional GPU component is missing or the driver cannot initialize.
	m.useGPU = false
	st := m.Status()
	if !st.ModelReady {
		return fmt.Errorf("当前目录中未找到 %s，请下载模型或更改下载目录", m.Name)
	}
	if !st.RuntimeReady {
		return fmt.Errorf("请下载 %s 的运行组件", m.Name)
	}
	return nil
}

// Hash weights off the UI thread and reuse the digest while the same file is
// unchanged. Interrupted checks must never bless a partial file.
type checkedFile struct {
	info   os.FileInfo
	digest [32]byte
}

var verifiedFiles sync.Map

func fileDigest(ctx context.Context, path string) ([32]byte, error) {
	var sum [32]byte
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return sum, err
	}
	if v, ok := verifiedFiles.Load(path); ok {
		cached := v.(checkedFile)
		if cached.info.Size() == info.Size() && cached.info.ModTime() == info.ModTime() && os.SameFile(cached.info, info) {
			return cached.digest, ctx.Err()
		}
	}
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		_, err = io.CopyN(h, f, 4<<20)
		if err == io.EOF {
			break
		}
		if err != nil {
			return sum, err
		}
	}
	h.Sum(sum[:0])
	verifiedFiles.Store(path, checkedFile{info, sum})
	return sum, nil
}

func (m LocalModel) verifiedPath(ctx context.Context) string {
	if path := m.existingPath(); path != "" {
		if sum, err := fileDigest(ctx, path); err == nil && fmt.Sprintf("%x", sum) == m.digest {
			return path
		}
	}
	return ""
}

// The pinned tree digest covers sorted filename + NUL + binary SHA-256 for
// each selected file in the official archive, including CPU backend DLLs.
func (e *localEngine) verified(ctx context.Context, dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	h := sha256.New()
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return false
		}
		sum, err := fileDigest(ctx, filepath.Join(dir, entry.Name()))
		if err != nil {
			return false
		}
		io.WriteString(h, entry.Name()+"\x00")
		h.Write(sum[:])
	}
	return fmt.Sprintf("%x", h.Sum(nil)) == e.treeDigest
}
