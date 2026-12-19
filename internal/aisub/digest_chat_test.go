package aisub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDigestChatUsesOnlyConfiguredFieldAndKey(t *testing.T) {
	const sessionKey = "digest-session-marker"
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+sessionKey {
			t.Errorf("Authorization = %q", got)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if _, ok := body["max_completion_tokens"]; !ok {
			t.Errorf("max_completion_tokens missing: %s", body["max_completion_tokens"])
		}
		if _, ok := body["max_tokens"]; ok {
			t.Error("sent both output-limit fields")
		}
		if got := string(body["stream"]); got != "false" {
			t.Errorf("stream = %s", got)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":13,"completion_tokens":5}}`))
	}))
	defer server.Close()
	cfg := DigestEndpoint{BaseURL: server.URL + "/v1", Model: "chat-model", Auth: "session", ChatLimitField: "max_completion_tokens", ChatInputBytes: 8192}
	reply, err := DigestChat(context.Background(), cfg, sessionKey, "system", "user", 111)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Content != `{"ok":true}` || reply.PromptTokens == nil || *reply.PromptTokens != 13 || reply.CompletionTokens == nil || *reply.CompletionTokens != 5 {
		t.Fatalf("unexpected reply: %#v", reply)
	}
	if requests != 1 {
		t.Fatalf("request count = %d, want one", requests)
	}
}

func TestDigestChatRejectsBadOutputAndNeverFollowsRedirect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "empty content", status: http.StatusOK, body: `{"choices":[{"message":{"content":" "},"finish_reason":"stop"}]}`},
		{name: "length", status: http.StatusOK, body: `{"choices":[{"message":{"content":"truncated"},"finish_reason":"length"}]}`},
		{name: "content filter", status: http.StatusOK, body: `{"choices":[{"message":{"content":""},"finish_reason":"content_filter"}]}`},
		{name: "trailing JSON", status: http.StatusOK, body: `{"choices":[{"message":{"content":"ok"}}]} {}`},
		{name: "trailing data", status: http.StatusOK, body: `{"choices":[{"message":{"content":"ok"}}]}oops`},
		{name: "oversized response", status: http.StatusOK, body: `{"choices":[{"message":{"content":"ok"}}]}` + strings.Repeat(" ", 2<<20)},
		{name: "service failure", status: http.StatusBadGateway, body: `{"error":"private body"}`},
		{name: "redirect", status: http.StatusFound, body: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targetRequests := 0
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetRequests++
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
			}))
			defer target.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "redirect" {
					http.Redirect(w, r, target.URL, http.StatusFound)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			cfg := DigestEndpoint{BaseURL: server.URL, Model: "model", Auth: "none", ChatLimitField: "max_tokens", ChatInputBytes: 8192}
			_, err := DigestChat(context.Background(), cfg, "must-not-be-sent", "s", "u", 10)
			if err == nil {
				t.Fatal("invalid response succeeded")
			}
			if strings.Contains(err.Error(), "private body") || strings.Contains(err.Error(), "must-not-be-sent") {
				t.Fatalf("error included provider body or key: %v", err)
			}
			if targetRequests != 0 {
				t.Fatalf("redirect target received %d requests", targetRequests)
			}
		})
	}
}
