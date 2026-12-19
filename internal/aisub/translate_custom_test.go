package aisub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEndpointURLAcceptsBaseOrFullEndpoint(t *testing.T) {
	for _, tc := range []struct{ base, path, want string }{
		{"https://api.deepseek.com", "chat/completions", "https://api.deepseek.com/chat/completions"},
		{"https://api.deepseek.com/v1", "chat/completions", "https://api.deepseek.com/v1/chat/completions"},
		{"https://api.deepseek.com/chat/completions", "chat/completions", "https://api.deepseek.com/chat/completions"},
		{"https://api.deepseek.com/v1/chat/completions/", "chat/completions", "https://api.deepseek.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", "chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/V1/Chat/Completions", "chat/completions", "https://api.openai.com/V1/chat/completions"},
		{"https://api.siliconflow.cn/v1", "audio/transcriptions", "https://api.siliconflow.cn/v1/audio/transcriptions"},
		{"https://api.siliconflow.cn/v1/audio/transcriptions", "audio/transcriptions", "https://api.siliconflow.cn/v1/audio/transcriptions"},
		{"https://api.groq.com/openai/v1/audio/transcriptions/", "models", "https://api.groq.com/openai/v1/models"},
		{"http://127.0.0.1:11434/v1", "chat/completions", "http://127.0.0.1:11434/v1/chat/completions"},
		{"https://openrouter.ai/api/v1", "chat/completions", "https://openrouter.ai/api/v1/chat/completions"},
		{"https://example.com/openai/v1/chat/completions?api-version=2024", "chat/completions", "https://example.com/openai/v1/chat/completions?api-version=2024"},
	} {
		if got, err := endpointURL(tc.base, tc.path); err != nil || got != tc.want {
			t.Errorf("endpointURL(%q, %q) = %q, %v; want %q", tc.base, tc.path, got, err, tc.want)
		}
	}
}

// echoLLM answers chat completions at /v1/chat/completions the way a
// reasoning model does, translating each line as "译:<line>".
func echoLLM(t *testing.T, requests, lines *atomic.Int32, auth *atomic.Value) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		auth.Store(r.Header.Get("Authorization"))
		var req struct{ Messages []struct{ Content string } }
		var in struct{ Lines []string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &in) != nil {
			t.Errorf("bad chat request: %v", err)
			return
		}
		requests.Add(1)
		lines.Add(int32(len(in.Lines)))
		out := make([]string, len(in.Lines))
		for i, l := range in.Lines {
			out[i] = "译:" + l
		}
		body, _ := json.Marshal(out)
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, "<think>align lines</think>\n"+string(body))
	}))
}

func TestConfigTestsTranslationWithoutSpeechRecognition(t *testing.T) {
	var requests, lines atomic.Int32
	var auth atomic.Value
	server := echoLLM(t, &requests, &lines, &auth)
	defer server.Close()

	// A pasted full endpoint and no API key, as with a local Ollama.
	cfg := Config{TranslateMode: TranslateLLM, LLMBaseURL: server.URL + "/v1/chat/completions", LLMModel: "qwen2.5:7b"}
	if cfg.Ready() || !cfg.TranslateReady() {
		t.Fatalf("translation-only config: Ready=%v TranslateReady=%v", cfg.Ready(), cfg.TranslateReady())
	}
	msg, err := NewEngine().TestConfig(t.Context(), cfg)
	if err != nil || !strings.Contains(msg, "AI 翻译接口连接成功") || !strings.Contains(msg, "语音识别尚未就绪") || requests.Load() != 1 {
		t.Fatalf("TestConfig = %q, %v (requests %d)", msg, err, requests.Load())
	}
	if got := auth.Load(); got != "" {
		t.Fatalf("empty API key sent Authorization %q", got)
	}

	// Without a ready translator, speech recognition is still required.
	for _, c := range []Config{{}, {TranslateMode: TranslateLLM, LLMBaseURL: server.URL + "/v1"}} {
		if _, err := NewEngine().TestConfig(t.Context(), c); err == nil {
			t.Errorf("TestConfig(%+v) passed without speech recognition or a complete translator", c)
		}
	}
}

func TestTranslateLinesBatchesSkipsTargetAndCaches(t *testing.T) {
	var requests, lines atomic.Int32
	var auth atomic.Value
	server := echoLLM(t, &requests, &lines, &auth)
	defer server.Close()
	cfg := Config{TranslateMode: TranslateLLM, LLMBaseURL: server.URL + "/v1", LLMAPIKey: "sk-deepseek", LLMModel: "deepseek-chat"}

	in := []string{"", "已经是中文了"}
	for i := range 100 {
		in = append(in, fmt.Sprintf("line %d", i))
	}
	in = append(in, "line 7")
	out, err := TranslateLines(t.Context(), cfg, "zh-CN", in)
	if err != nil || len(out) != len(in) {
		t.Fatalf("TranslateLines = %d lines, %v", len(out), err)
	}
	if out[0] != "" || out[1] != "" || out[2] != "译:line 0" || out[101] != "译:line 99" || out[102] != "译:line 7" {
		t.Fatalf("misaligned translations: %q", out)
	}
	if requests.Load() != 3 || lines.Load() != 100 || auth.Load() != "Bearer sk-deepseek" {
		t.Fatalf("sent %d requests with %d lines, auth %q; want 3 requests with 100 unique foreign lines", requests.Load(), lines.Load(), auth.Load())
	}

	again, err := TranslateLines(t.Context(), cfg, "zh-CN", []string{"line 42"})
	if err != nil || again[0] != "译:line 42" || requests.Load() != 3 {
		t.Fatalf("repeat = %q, %v after %d requests; want a cached translation", again, err, requests.Load())
	}

	if _, err := TranslateLines(t.Context(), Config{}, "zh-CN", []string{"hello"}); err == nil {
		t.Fatal("TranslateLines without a custom or local translator must fail")
	}
}
