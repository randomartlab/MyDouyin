package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/aisub"
)

func TestAISubLocalSettingsAndStaleTest(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.loadSettings(file)
	s := &a.aiSub
	s.engine = &fakeAISubEngine{testMsg: "old API result"}
	s.cfg = aisub.Config{BaseURL: "https://example.com/v1", Model: "whisper-1", APIKey: "saved-key", TranslateMode: aisub.TranslateLLM, LLMBaseURL: "https://llm.example.com/v1", LLMModel: "chat"}
	a.openAISubSettings()
	tt := newTester(a)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	a.testAISubConfig()
	var oldResult func()
	select {
	case oldResult = <-a.posted:
	case <-time.After(5 * time.Second):
		t.Fatal("no test result")
	}
	click("本地模型")
	oldResult()
	if !s.cfg.LocalASR || s.testBusy || s.testMsg != "" || s.testOK || tt.HasText("常用模板") {
		t.Fatal("switching to local transcription kept the API fields or the old test result")
	}
	if !tt.HasText("本地识别时不会复用语音识别的 API Key") || s.engineConfig().APIKey != "" || s.cfg.APIKey != "saved-key" {
		t.Fatal("custom translation must not use the saved ASR key in local mode")
	}
	if !aisub.LocalSupported() {
		if !tt.HasText("本地模型目前仅支持 Windows x64") || tt.HasText("下载模型") {
			t.Fatal("unsupported platform should explain the restriction and omit downloads")
		}
		return
	}
	if !tt.HasText("Whisper Tiny") || !tt.HasText("下载模型") || s.cfg.Ready() {
		t.Fatalf("unexpected initial model status: %q", tt.Texts())
	}
	click("选择本地识别模型")
	click("Whisper Base")
	click("字幕翻译方式")
	click("本地模型翻译")
	if !tt.HasText("Qwen2.5 0.5B") || tt.HasText("翻译接口地址") || s.install != nil {
		t.Fatal("local translation did not replace the API fields or started a download")
	}
	click("选择本地翻译模型")
	click("Qwen2.5 1.5B")
	s.cfg.DownloadDir = t.TempDir()
	tt.Frame()
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	cfg := next.aiSub.cfg
	if !cfg.LocalASR || cfg.WhisperModel != "base" || cfg.TranslateMode != aisub.TranslateLocal || cfg.TranslationModel != "qwen-1.5b" || cfg.DownloadDir != s.cfg.DownloadDir || cfg.APIKey != "saved-key" || cfg.LLMModel != "chat" {
		t.Fatal("local model selection and saved API settings did not round-trip")
	}
	backup := settings{AISub: &cfg}
	backup.keepLocal(settings{})
	if backup.AISub.DownloadDir != "" || backup.AISub.APIKey != "" || backup.AISub.WhisperModel != "base" {
		t.Fatal("backup should carry model choices without device paths or keys")
	}
	click("重置下载目录")
	if s.cfg.DownloadDir != "" {
		t.Fatal("restoring default model folder kept the custom directory")
	}
	click("API")
	if s.cfg.LocalASR || !tt.HasText("常用模板") || !tt.HasText("本地翻译模型") || s.engineConfig().APIKey != "saved-key" {
		t.Fatal("ASR API and local translation should work independently")
	}
	s.testMsg = "previous result"
	click("语音识别模型名")
	tt.Type("x")
	tt.Frame()
	if s.cfg.Model == "whisper-1" || s.testMsg != "" {
		t.Fatal("editing an API field should clear the old test result")
	}
}

func TestAISubInstallProgressCancelAndRepair(t *testing.T) {
	if !aisub.LocalSupported() {
		t.Skip("local models require Windows x64")
	}
	t.Setenv("APPDATA", t.TempDir())
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	s := &a.aiSub
	dir := t.TempDir()
	s.cfg = aisub.Config{LocalASR: true, DownloadDir: dir}
	a.openAISubSettings()
	tt := newTester(a)
	tt.Frame()
	a.installAISubModel(false, func(ctx context.Context, progress func(int64, int64)) error {
		progress(2<<20, 4<<20)
		<-ctx.Done()
		return ctx.Err()
	})
	t.Cleanup(s.install.cancel)
	if s.install.downloadDir != dir {
		t.Fatal("installation lost the selected directory")
	}
	waitUntil(t, a, tt, "download progress", func() bool { return tt.HasText("下载中 50%（共 4.0 MB）") })
	clickScrolled(t, tt, "取消安装")
	waitUntil(t, a, tt, "canceled install", func() bool { return s.install == nil && tt.HasText("下载模型") })
	s.activeKey, s.startErr = "old", "runtime unavailable"
	a.installAISubModel(false, func(context.Context, func(int64, int64)) error { return nil })
	waitUntil(t, a, tt, "repaired runtime", func() bool { return s.install == nil })
	if s.startErr != "" || s.activeKey != "" {
		t.Fatal("successful repair should let playback retry immediately")
	}
}

func TestAISubLocalRuntimeAndDirectory(t *testing.T) {
	if !aisub.LocalSupported() {
		t.Skip("local models require Windows x64")
	}
	t.Setenv("APPDATA", t.TempDir())
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	a.loadSettings(file)
	s := &a.aiSub
	s.cfg = aisub.Config{BaseURL: "https://example.com/v1", TranslateMode: aisub.TranslateOff}
	a.openAISubSettings()
	tt := newTester(a)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		clickScrolled(t, tt, label)
		tt.Frame()
	}
	if tt.HasText("模型常驻") || tt.HasText("选择下载目录") || tt.HasText("GPU 加速") {
		t.Fatal("API settings should hide local model options")
	}
	click("字幕翻译方式")
	click("本地模型翻译")
	if s.cfg.UseGPU || s.cfg.KeepLoaded || s.cfg.DownloadDir != "" || !tt.HasText("选择下载目录") || tt.HasText("选择已有目录") || tt.HasText("已有模型目录") {
		t.Fatal("local translation should expose one folder with runtime options initially off")
	}
	click("AI 字幕模型常驻开关")
	if !s.cfg.KeepLoaded || s.cfg.UseGPU {
		t.Fatal("keeping models loaded must not require the GPU")
	}
	click("AI 字幕 GPU 加速开关")
	if !s.cfg.UseGPU || !s.cfg.KeepLoaded || s.install != nil {
		t.Fatal("GPU toggle should preserve residency without starting an install")
	}
	click("AI 字幕模型常驻开关")
	if s.cfg.KeepLoaded || !s.cfg.UseGPU {
		t.Fatal("GPU acceleration should work separately")
	}
	click("AI 字幕模型常驻开关")
	click("本地模型")
	if !s.cfg.LocalASR || s.install != nil {
		t.Fatal("switching to local ASR should not download anything")
	}
	for _, tr := range []bool{false, true} {
		m := s.cfg.LocalModel(tr)
		if m.GPUSize() <= 0 || !tt.HasText(aiSubGPUStatus(aisub.ModelStatus{}, false, m.GPUSize())) {
			t.Errorf("missing GPU download size for %s", m.Name)
		}
	}
	download := t.TempDir()
	s.cfg.DownloadDir = download
	model := s.cfg.LocalModel(false)
	if err := os.WriteFile(filepath.Join(download, model.Filename), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(download, model.Filename), model.Size); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(download, "model.bin")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("下载组件") || !tt.HasText("下载模型") || tt.HasText("已有模型目录") {
		t.Fatal("expected the speech model to be detected and the translation model to be missing")
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	cfg := next.aiSub.engineConfig()
	if !cfg.UseGPU || !cfg.KeepLoaded || cfg.DownloadDir != download {
		t.Fatal("local inference options did not persist")
	}
	backup := settings{AISub: &cfg}
	backup.keepLocal(settings{})
	if backup.AISub.DownloadDir != "" {
		t.Fatal("model folder leaked into backup")
	}
	backup.keepLocal(settings{AISub: &cfg})
	if backup.AISub.DownloadDir != download {
		t.Fatal("restore did not preserve the local model folder")
	}
	click("重置下载目录")
	if s.cfg.DownloadDir != "" || tt.HasText("下载组件") {
		t.Fatal("resetting the folder kept the old model")
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "keep" {
		t.Fatal("resetting the folder must leave files alone")
	}
}

func TestAISubLegacyModelDirectoryMigration(t *testing.T) {
	for _, tc := range []struct {
		name, folderFields, want string
	}{
		{"lookup-only", `"modelDir":"legacy-models"`, "legacy-models"},
		{"both-folders", `"modelDir":"legacy-models","downloadDir":"chosen-models"`, "chosen-models"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "settings.json")
			data := `{"aiSub":{"localASR":true,"whisperModel":"small",` + tc.folderFields + `}}`
			if err := os.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			a := &app{}
			a.loadSettings(file)
			if cfg := a.aiSub.cfg; cfg.DownloadDir != tc.want || !cfg.LocalASR || cfg.WhisperModel != "small" {
				t.Fatalf("legacy settings not migrated: %+v", cfg)
			}
			a.aiSub.cfg.DownloadDir = ""
			flushTestSettings(t, a)
			next := &app{}
			next.loadSettings(file)
			if next.aiSub.cfg.DownloadDir != "" {
				t.Fatal("reset resurrected the old lookup folder")
			}
			written, err := os.ReadFile(file)
			if err != nil || strings.Contains(string(written), "modelDir") {
				t.Fatalf("legacy key was written back: %v", err)
			}
		})
	}
}

func TestAISubGPUFallbackNote(t *testing.T) {
	st := aisub.ModelStatus{ModelReady: true}
	note := aiSubGPUStatus(st, true, 12<<20)
	if _, action := aiSubModelAction(st); action != "下载组件" || !strings.Contains(note, "CPU") || !strings.Contains(note, "12.0 MB") {
		t.Fatalf("missing CPU fallback or missing component size: %q", note)
	}
	message := english("可用：语音识别和本地翻译可用 (GPU → CPU / Vulkan)")
	if hasHan(message) || !strings.Contains(message, "GPU → CPU / Vulkan") {
		t.Errorf("English result lost the active devices: %q", message)
	}
}

func TestAISubModelAction(t *testing.T) {
	for st, want := range map[aisub.ModelStatus]string{
		{}:                                     "下载模型",
		{RuntimeReady: true}:                   "下载模型",
		{ModelReady: true}:                     "下载组件",
		{ModelReady: true, RuntimeReady: true}: "校验与修复",
	} {
		if _, got := aiSubModelAction(st); got != want {
			t.Errorf("%+v: action %q, want %q", st, got, want)
		}
	}
}

func TestAISubInstallSwitchDiscardsLateResult(t *testing.T) {
	for _, change := range []string{"model", "gpu", "downloadDir"} {
		t.Run(change, func(t *testing.T) {
			a := &app{posted: make(chan func(), 2)}
			s := &a.aiSub
			s.cfg.LocalASR = true
			a.installAISubModel(false, func(ctx context.Context, progress func(int64, int64)) error {
				<-ctx.Done()
				progress(3, 4)
				return nil
			})
			t.Cleanup(s.install.cancel)
			s.cfg.KeepLoaded = true
			s.configChanged()
			if s.install == nil {
				t.Fatal("model residency must not interrupt a download")
			}
			switch change {
			case "model":
				s.cfg.WhisperModel = "base"
			case "gpu":
				s.cfg.UseGPU = true
			case "downloadDir":
				s.cfg.DownloadDir = t.TempDir()
			}
			s.configChanged()
			s.startErr = "other model"
			for range 2 {
				select {
				case f := <-a.posted:
					f()
				case <-time.After(5 * time.Second):
					t.Fatal("model switch did not cancel the previous installation")
				}
			}
			if s.install != nil || s.startErr != "other model" || a.toast != "" {
				t.Fatal("a late callback affected the new model")
			}
		})
	}
}
