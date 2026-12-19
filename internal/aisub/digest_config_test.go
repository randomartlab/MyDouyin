package aisub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDigestEndpointValidationAndNormalization(t *testing.T) {
	valid := DigestEndpoint{BaseURL: " http://127.0.0.1:8080/v1/// ", Model: " model ", Auth: "none"}
	if err := valid.Validate("asr"); err != nil {
		t.Fatalf("loopback HTTP endpoint should be valid: %v", err)
	}
	got := valid.Normalized("asr")
	if got.BaseURL != "http://127.0.0.1:8080/v1" || got.Model != "model" || got.ASRFormat != "segments" {
		t.Fatalf("unexpected normalized endpoint: %#v", got)
	}
	for _, base := range []string{
		"http://example.com/v1", "http://[::ffff:192.0.2.1]/v1", "https://u:p@example.com/v1",
		"https://example.com/v1?token=secret", "https://example.com/v1#fragment",
		"https://example.com/v1/audio/transcriptions", "https://example.com/v1/chat/completions",
	} {
		cfg := DigestEndpoint{BaseURL: base, Model: "m"}
		if err := cfg.Validate("asr"); err == nil {
			t.Errorf("Validate accepted %q", base)
		}
	}
	if (DigestEndpoint{BaseURL: "https://example.com/", Model: strings.Repeat("m", 129)}).Validate("chat") == nil {
		t.Fatal("accepted oversized model name")
	}
	if (DigestEndpoint{BaseURL: "https://example.com/", Model: "m", Auth: "env", KeyEnv: "bad-name"}).Validate("chat") == nil {
		t.Fatal("accepted invalid environment variable name")
	}
	if err := (DigestEndpoint{BaseURL: "https://example.com/", Model: "m"}).Validate("other"); err == nil {
		t.Fatal("accepted unknown endpoint kind")
	}
}

func TestResolveDigestKeyIsolation(t *testing.T) {
	t.Setenv("DIGEST_TEST_KEY", "env-key")
	if key, err := ResolveDigestKey(DigestEndpoint{Auth: "none"}, "other-config-key"); err != nil || key != "" {
		t.Fatalf("none auth resolved another key: %q, %v", key, err)
	}
	if key, err := ResolveDigestKey(DigestEndpoint{Auth: "session"}, "session-key"); err != nil || key != "session-key" {
		t.Fatalf("session key resolution = %q, %v", key, err)
	}
	if _, err := ResolveDigestKey(DigestEndpoint{Auth: "session"}, ""); err == nil || !strings.Contains(err.Error(), "请填写本次会话的密钥") {
		t.Fatalf("empty session key error = %v", err)
	}
	if key, err := ResolveDigestKey(DigestEndpoint{Auth: "env", KeyEnv: "DIGEST_TEST_KEY"}, "ignored"); err != nil || key != "env-key" {
		t.Fatalf("env key resolution = %q, %v", key, err)
	}
	if _, err := ResolveDigestKey(DigestEndpoint{Auth: "env", KeyEnv: "DIGEST_MISSING_KEY"}, "other"); err == nil {
		t.Fatal("missing env key was accepted")
	}
	for _, key := range []string{"x\r\ny", "x\x00y"} {
		if _, err := ResolveDigestKey(DigestEndpoint{Auth: "session"}, key); err == nil {
			t.Errorf("accepted unsafe key %q", key)
		}
	}
}

func TestProbeDigestModelsGETOnlyAndStatuses(t *testing.T) {
	const secret = "probe-secret-marker"
	var targetRequests int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRequests++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Errorf("authorization header was not scoped to probe")
		}
		switch r.URL.Query().Get("case") {
		case "missing":
			w.WriteHeader(http.StatusNotFound)
		case "method":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "redirect":
			http.Redirect(w, r, target.URL, http.StatusFound)
		case "unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"listed-model"},{"id":"other"}]}`))
		}
	}))
	defer server.Close()

	cfg := DigestEndpoint{BaseURL: server.URL + "/v1?case=ok", Model: "listed-model", Auth: "session"}
	// Query-bearing BaseURLs must be rejected before any request is made.
	if _, err := ProbeDigestModels(context.Background(), cfg, secret); err == nil {
		t.Fatal("probe accepted a query-bearing BaseURL")
	}
	cfg.BaseURL = server.URL + "/v1"
	cfg.Model = "listed-model"
	cfg.Auth = "session"
	result, err := ProbeDigestModels(context.Background(), cfg, secret)
	if err != nil || !result.Supported || !result.Contains {
		t.Fatalf("listed model result = %#v, %v", result, err)
	}
	cfg.Model = "absent"
	result, err = ProbeDigestModels(context.Background(), cfg, secret)
	if err != nil || !result.Supported || result.Contains {
		t.Fatalf("absent model result = %#v, %v", result, err)
	}
	for _, status := range []string{"missing", "method"} {
		probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected fallback method %s", r.Method)
			}
			if status == "missing" {
				w.WriteHeader(http.StatusNotFound)
			} else {
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		c := DigestEndpoint{BaseURL: probe.URL, Model: "m"}
		got, err := ProbeDigestModels(context.Background(), c, "")
		probe.Close()
		if err != nil || got.Supported || got.Contains {
			t.Errorf("%s result = %#v, %v", status, got, err)
		}
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	_, err = ProbeDigestModels(context.Background(), DigestEndpoint{BaseURL: redirect.URL, Model: "m"}, secret)
	redirect.Close()
	if err == nil || strings.Contains(err.Error(), secret) || targetRequests != 0 {
		t.Fatalf("redirect handling leaked/followed request: err=%v targetRequests=%d", err, targetRequests)
	}
	failure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(secret))
	}))
	_, err = ProbeDigestModels(context.Background(), DigestEndpoint{BaseURL: failure.URL, Model: "m"}, secret)
	failure.Close()
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("failure leaked key: %v", err)
	}
}

func TestDeepSeekDigestEndpointIsProtocolBoundAndEditable(t *testing.T) {
	for _, base := range []string{"https://api.deepseek.com", "https://gateway.example", "http://127.0.0.1:8080"} {
		cfg := DigestEndpoint{BaseURL: base, Auth: "session", ASRProtocol: "deepseek_tools_asr"}
		if err := cfg.Validate("asr"); err != nil {
			t.Errorf("valid origin %q rejected: %v", base, err)
		}
		normalized := cfg.Normalized("asr")
		if normalized.ASRProtocol != "deepseek_tools_asr" || normalized.BillingIncrementMs != 0 || normalized.Model != "" || normalized.ASRFormat != "" {
			t.Errorf("incorrect normalized DeepSeek endpoint: %+v", normalized)
		}
	}
	for _, base := range []string{"https://gateway.example/v1/tools/asr", "https://u:p@gateway.example"} {
		if err := (DigestEndpoint{BaseURL: base, ASRProtocol: "deepseek_tools_asr"}).Validate("asr"); err == nil {
			t.Errorf("accepted non-origin DeepSeek URL %q", base)
		}
	}
	if err := (DigestEndpoint{BaseURL: "https://api.deepseek.com", ASRProtocol: "deepseek_tools_asr", BillingIncrementMs: 1000}).Validate("asr"); err != nil {
		t.Fatalf("rejected a user-entered DeepSeek billing increment: %v", err)
	}
	if got := (DigestEndpoint{BaseURL: "https://gateway.example", ASRProtocol: "deepseek_tools_asr", BillingIncrementMs: 1000, MinBilledSeconds: 1}).Normalized("asr"); got.BillingIncrementMs != 1000 || got.MinBilledSeconds != 1 {
		t.Fatalf("custom gateway billing configuration was not preserved: %+v", got)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/prefix/v1/models" || r.ContentLength > 0 {
			t.Errorf("unexpected probe request: %s %s body=%d", r.Method, r.URL.Path, r.ContentLength)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gateway-model"}]}`))
	}))
	defer server.Close()
	got, err := ProbeDigestModels(context.Background(), DigestEndpoint{BaseURL: server.URL + "/prefix", ASRProtocol: "deepseek_tools_asr"}, "")
	if err != nil || !got.Supported || len(got.IDs) != 1 || got.IDs[0] != "gateway-model" {
		t.Fatalf("DeepSeek-compatible gateway listing: got %+v, err %v", got, err)
	}
}

func TestDigestModelsJSONContract(t *testing.T) {
	data, err := json.Marshal(DigestModels{
		ASR:            DigestEndpoint{BaseURL: "https://asr.example/v1", Model: "asr", Auth: "env", KeyEnv: "ASR_KEY", ASRFormat: "text", Language: "zh", MinBilledSeconds: 10, ASRRateMicrosPerHour: 40000, Currency: "USD"},
		Chat:           DigestEndpoint{BaseURL: "https://chat.example/v1", Model: "chat", ChatInputRateMicrosPerMillionTokens: 1, ChatOutputRateMicrosPerMillionTokens: 2, ChatLimitField: "max_tokens", ChatInputBytes: 8192},
		TargetLanguage: "zh-CN",
	})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"asr", "chat", "targetLanguage"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing JSON field %q: %s", key, data)
		}
	}
	if strings.Contains(string(data), "Key\"") {
		t.Fatalf("unexpected secret-like field in JSON contract: %s", data)
	}
}
