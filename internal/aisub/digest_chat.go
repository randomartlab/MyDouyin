package aisub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// DigestChatReply contains one chat response and usage only when the provider
// supplied the corresponding counters.
type DigestChatReply struct {
	Content          string
	PromptTokens     *int64
	CompletionTokens *int64
}

// DigestChat sends one non-streaming request to the configured chat endpoint.
// It never retries or switches the output-limit field automatically.
func DigestChat(ctx context.Context, cfg DigestEndpoint, key, system, user string, maxTokens int) (DigestChatReply, error) {
	cfg = cfg.Normalized("chat")
	if err := cfg.Validate("chat"); err != nil {
		return DigestChatReply{}, err
	}
	if maxTokens <= 0 {
		return DigestChatReply{}, errors.New("输出上限必须大于零")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return DigestChatReply{}, errors.New("密钥含无效字符")
	}
	if cfg.Auth == "none" {
		key = ""
	}
	bodyFields := map[string]any{
		"model": cfg.Model,
		"messages": []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		"stream": false,
	}
	bodyFields[cfg.ChatLimitField] = maxTokens
	body, err := json.Marshal(bodyFields)
	if err != nil {
		return DigestChatReply{}, errors.New("无法构造 Chat 请求")
	}
	endpoint, err := endpointURL(cfg.BaseURL, "chat/completions")
	if err != nil {
		return DigestChatReply{}, errors.New("Chat 服务地址无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return DigestChatReply{}, errors.New("Chat 服务地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := configuredClient(nil)
	client.Timeout = 120 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return DigestChatReply{}, errors.New("Chat 请求已取消或超时")
		}
		return DigestChatReply{}, errors.New("无法连接 Chat 服务")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return DigestChatReply{}, chatStatusError(resp.StatusCode)
	}
	var wire struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     *int64 `json:"prompt_tokens"`
			CompletionTokens *int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	const maxResponseBytes = 2 << 20
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(responseBody) > maxResponseBytes || json.Unmarshal(responseBody, &wire) != nil {
		return DigestChatReply{}, errors.New("Chat 服务响应无法读取")
	}
	if len(wire.Choices) == 0 {
		return DigestChatReply{}, errors.New("Chat 服务未返回选项")
	}
	choice := wire.Choices[0]
	switch choice.FinishReason {
	case "length":
		return DigestChatReply{}, errors.New("Chat 输出达到长度上限")
	case "content_filter":
		return DigestChatReply{}, errors.New("Chat 输出被服务过滤")
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return DigestChatReply{}, errors.New("Chat 服务返回空内容")
	}
	out := DigestChatReply{Content: choice.Message.Content}
	if wire.Usage != nil {
		out.PromptTokens = wire.Usage.PromptTokens
		out.CompletionTokens = wire.Usage.CompletionTokens
	}
	return out, nil
}

func chatStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("Chat 服务拒绝访问，请检查密钥和权限")
	case http.StatusTooManyRequests:
		return errors.New("Chat 服务请求受限")
	case http.StatusNotFound:
		return errors.New("Chat 服务未找到接口或模型")
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return errors.New("Chat 服务请求超时")
	default:
		return errors.New("Chat 服务请求失败")
	}
}
