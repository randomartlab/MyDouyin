package aisub

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/windows"
)

// Start before GUI/single-instance initialization. Each worker is private to
// its parent and exits on pipe EOF, including when the parent crashes.
func init() {
	if len(os.Args) == 2 && os.Args[1] == workerArg {
		runNativeWorker()
		os.Exit(0)
	}
}

type nativeInference func(workerInput) (workerOutput, error)

func runNativeWorker() {
	in, out := gob.NewDecoder(os.Stdin), gob.NewEncoder(os.Stdout)
	defer func() {
		if cause := recover(); cause != nil {
			_ = out.Encode(workerOutput{Error: fmt.Sprint(cause)})
		}
	}()
	var init workerInit
	if in.Decode(&init) != nil {
		return
	}
	cfg := Config{WhisperModel: init.ModelID, TranslationModel: init.ModelID}
	m := cfg.LocalModel(init.Translation)
	e := m.engine
	if init.GPU {
		e = m.gpu()
	}
	// Never load libraries from a directory supplied in the request.
	if localRoot() == "" || m.ID != init.ModelID || !filepath.IsAbs(init.Path) || !strings.EqualFold(filepath.Base(init.Path), m.Filename) || !e.verified(context.Background(), e.dir()) {
		panic("unverified runtime")
	}
	lib := nativeLibraries{dir: e.dir()}
	// Consume the input before loading. A failed load can then return its
	// error without blocking on a pending audio write in the other pipe.
	var req workerInput
	if in.Decode(&req) != nil {
		return
	}
	var execute nativeInference
	var device string
	if init.Translation {
		execute, device = lib.loadQwen(init)
	} else {
		execute, device = lib.loadWhisper(init)
	}
	for {
		reply, err := execute(req)
		if err != nil {
			reply.Error = err.Error()
		}
		reply.Device = device
		if out.Encode(reply) != nil {
			return
		}
		req = workerInput{}
		if in.Decode(&req) != nil {
			return
		}
	}
}

// The OS frees the loaded libraries, model and driver state on worker exit.
// Only the hashed DLL tree and Windows system directory supply dependencies.
type nativeLibraries struct{ dir string }

func (l nativeLibraries) open(name string) uintptr {
	h, err := windows.LoadLibraryEx(filepath.Join(l.dir, name), 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		panic(fmt.Errorf("%s: %w", name, err))
	}
	return uintptr(h)
}

func bind[T any](h uintptr, name string) T {
	var fn T
	purego.RegisterLibFunc(&fn, h, name)
	return fn
}

func (l nativeLibraries) device(gpu bool, suffix string) string {
	if !gpu {
		return "CPU"
	}
	registry := l.open("ggml" + suffix + ".dll")
	base := l.open("ggml-base" + suffix + ".dll")
	byType := bind[func(int32) uintptr](registry, "ggml_backend_dev_by_type")
	dev := byType(1) // GGML_BACKEND_DEVICE_TYPE_GPU
	if dev == 0 {    // integrated GPU on newer GGML
		dev = byType(2)
	}
	if dev == 0 {
		panic("no Vulkan device")
	}
	name := bind[func(uintptr) string](base, "ggml_backend_dev_description")(dev)
	return "Vulkan · " + name
}

// Open via Windows Unicode file APIs. Some whisper.cpp builds interpret
// their filename argument in the current ANSI code page instead of UTF-8.
func mappedWhisperModel(h uintptr, path string, params *byte) uintptr {
	f, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		panic(err)
	}
	mapping, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		panic(err)
	}
	defer windows.CloseHandle(mapping)
	addr, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		panic(err)
	}
	defer windows.UnmapViewOfFile(addr)
	return bind[func(uintptr, uintptr, *byte) uintptr](h, "whisper_init_from_buffer_with_params")(addr, uintptr(st.Size()), params)
}

// The pinned 64-bit Windows builds pass large C structs by reference. Keep
// the library's own defaults intact except for fields named below. In the
// older Whisper.net Vulkan ABI the prompt struct lacks carry_initial_prompt.
func (l nativeLibraries) loadWhisper(init workerInit) (nativeInference, string) {
	h := l.open("whisper.dll")
	suffix := ""
	languageOffset, bestOfOffset := 104, 144
	if init.GPU {
		suffix = "-whisper"
		languageOffset, bestOfOffset = 96, 136
	}
	device := l.device(init.GPU, suffix)
	params := bind[func() *byte](h, "whisper_context_default_params_by_ref")()
	defer bind[func(*byte)](h, "whisper_free_context_params")(params)
	*params = 0
	if init.GPU {
		*params = 1
	}
	ctx := mappedWhisperModel(h, init.Path, params)
	if ctx == 0 {
		panic("Whisper model load failed")
	}
	defaults := bind[func(int32) *byte](h, "whisper_full_default_params_by_ref")
	free := bind[func(*byte)](h, "whisper_free_params")
	full := bind[func(uintptr, *byte, *float32, int32) int32](h, "whisper_full")
	count := bind[func(uintptr) int32](h, "whisper_full_n_segments")
	t0 := bind[func(uintptr, int32) int64](h, "whisper_full_get_segment_t0")
	t1 := bind[func(uintptr, int32) int64](h, "whisper_full_get_segment_t1")
	text := bind[func(uintptr, int32) string](h, "whisper_full_get_segment_text")
	langID := bind[func(uintptr) int32](h, "whisper_full_lang_id")
	langName := bind[func(int32) string](h, "whisper_lang_str")
	return func(input workerInput) (workerOutput, error) {
		if len(input.PCM) == 0 {
			return workerOutput{}, nil
		}
		samples := make([]float32, len(input.PCM))
		for i, v := range input.PCM {
			samples[i] = float32(v) / 32768
		}
		p := defaults(0) // greedy decoding
		defer free(p)
		b := unsafe.Slice(p, bestOfOffset+4)
		b[21] = 1       // no_context: independent chunks, including after seeking
		clear(b[24:28]) // disable native console output
		*(*int32)(unsafe.Pointer(&b[bestOfOffset])) = 1
		lang := input.Language
		if lang == "" {
			lang = "auto"
		}
		language := append([]byte(lang), 0)
		*(**byte)(unsafe.Pointer(&b[languageOffset])) = &language[0]
		code := full(ctx, p, &samples[0], int32(len(samples)))
		runtime.KeepAlive(language)
		if code != 0 {
			return workerOutput{}, fmt.Errorf("whisper_full: %d", code)
		}
		var result transcription
		if id := langID(ctx); id >= 0 {
			result.Language = langName(id)
		}
		for i, n := int32(0), count(ctx); i < n; i++ {
			result.Segments = append(result.Segments, transcriptionSegment{Start: float64(t0(ctx, i)) / 100, End: float64(t1(ctx, i)) / 100, Text: text(ctx, i)})
		}
		return workerOutput{Transcript: result}, nil
	}, device
}

// Win64 uses a hidden first argument for struct return storage. The arrays
// below hold the b7600 llama_model_params, llama_context_params and batch.
func (l nativeLibraries) loadQwen(init workerInit) (nativeInference, string) {
	h := l.open("llama.dll")
	ggml := l.open("ggml.dll")
	bind[func(string)](ggml, "ggml_backend_load_all_from_path")(l.dir)
	bind[func()](h, "llama_backend_init")()
	device := l.device(init.GPU, "")
	var mp, cp [64]uint64
	bind[func(*uint64)](h, "llama_model_default_params")(&mp[0])
	layers := (*int32)(unsafe.Pointer(&mp[2])) // n_gpu_layers after two pointers
	*layers = 0
	if init.GPU {
		*layers = 999
	}
	model := bind[func(string, *uint64) uintptr](h, "llama_model_load_from_file")(init.Path, &mp[0])
	if model == 0 {
		panic("Qwen model load failed")
	}
	bind[func(*uint64)](h, "llama_context_default_params")(&cp[0])
	*(*uint32)(unsafe.Pointer(&cp[0])) = 2048 // n_ctx
	ctx := bind[func(uintptr, *uint64) uintptr](h, "llama_init_from_model")(model, &cp[0])
	if ctx == 0 {
		panic("Qwen context allocation failed")
	}
	vocab := bind[func(uintptr) uintptr](h, "llama_model_get_vocab")(model)
	memory := bind[func(uintptr) uintptr](h, "llama_get_memory")(ctx)
	reset := bind[func(uintptr, bool)](h, "llama_memory_clear")
	tokenize := bind[func(uintptr, string, int32, *int32, int32, bool, bool) int32](h, "llama_tokenize")
	makeBatch := bind[func(*uint64, *int32, int32)](h, "llama_batch_get_one")
	decode := bind[func(uintptr, *uint64) int32](h, "llama_decode")
	sampler := bind[func() uintptr](h, "llama_sampler_init_greedy")()
	sample := bind[func(uintptr, uintptr, int32) int32](h, "llama_sampler_sample")
	end := bind[func(uintptr, int32) bool](h, "llama_vocab_is_eog")
	piece := bind[func(uintptr, int32, *byte, int32, int32, bool) int32](h, "llama_token_to_piece")
	return func(req workerInput) (workerOutput, error) {
		reset(memory, true)
		tokens := make([]int32, 2048-192)
		n := tokenize(vocab, req.Prompt, int32(len(req.Prompt)), &tokens[0], int32(len(tokens)), true, true)
		if n <= 0 || n > int32(len(tokens)) {
			return workerOutput{}, errors.New("invalid prompt size")
		}
		var batch [16]uint64
		var buf [1024]byte
		var text strings.Builder
		for range 192 {
			makeBatch(&batch[0], &tokens[0], n)
			if rc := decode(ctx, &batch[0]); rc != 0 {
				return workerOutput{}, fmt.Errorf("llama_decode: %d", rc)
			}
			id := sample(sampler, ctx, -1)
			if end(vocab, id) {
				break
			}
			size := piece(vocab, id, &buf[0], int32(len(buf)), 0, false)
			if size < 0 || size > int32(len(buf)) {
				return workerOutput{}, errors.New("invalid token")
			}
			text.Write(buf[:size])
			tokens[0], n = id, 1
		}
		runtime.KeepAlive(tokens)
		value := strings.TrimSpace(text.String())
		if value == "" {
			return workerOutput{}, errors.New("empty translation")
		}
		return workerOutput{Text: value}, nil
	}, device
}
