package aisub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// DigestModels keeps video-digest model choices separate from live subtitle settings.
type DigestModels struct {
	ASR            DigestEndpoint     `json:"asr,omitzero"` // Legacy single profile.
	ASRProfiles    []DigestASRProfile `json:"asrProfiles,omitempty"`
	ASRProfileID   string             `json:"asrProfileId,omitempty"`
	Chat           DigestEndpoint     `json:"chat"`
	TargetLanguage string             `json:"targetLanguage"`
}

type DigestASRProfile struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Endpoint DigestEndpoint `json:"endpoint"`
}

func (m DigestModels) ASRProfile(id string) (DigestASRProfile, bool) {
	for _, profile := range m.ASRProfiles {
		if profile.ID == id {
			return profile, true
		}
	}
	return DigestASRProfile{}, false
}

// Equal compares canonical configurations. Callers normalize settings once before comparing.
func (m DigestModels) Equal(other DigestModels) bool {
	return m.ASR == other.ASR && m.Chat == other.Chat && m.TargetLanguage == other.TargetLanguage &&
		m.ASRProfileID == other.ASRProfileID && slices.Equal(m.ASRProfiles, other.ASRProfiles)
}

// DigestEndpoint is the non-secret configuration for one digest model endpoint.
type DigestEndpoint struct {
	BaseURL                              string `json:"baseUrl"`
	Model                                string `json:"model"`
	Auth                                 string `json:"auth"`
	KeyEnv                               string `json:"keyEnv"`
	ASRProtocol                          string `json:"asrProtocol"`
	ASRFormat                            string `json:"asrFormat"`
	Language                             string `json:"language"`
	MinBilledSeconds                     int    `json:"minBilledSeconds"`
	BillingIncrementMs                   int    `json:"billingIncrementMs"`
	ASRRateMicrosPerHour                 int64  `json:"asrRateMicrosPerHour"`
	ChatInputRateMicrosPerMillionTokens  int64  `json:"chatInputRateMicrosPerMillionTokens"`
	ChatOutputRateMicrosPerMillionTokens int64  `json:"chatOutputRateMicrosPerMillionTokens"`
	Currency                             string `json:"currency"`
	ChatLimitField                       string `json:"chatLimitField"`
	ChatInputBytes                       int    `json:"chatInputBytes"`
}

// Normalized trims model selections and applies digest-wide defaults.
func (m DigestModels) Normalized() DigestModels {
	if len(m.ASRProfiles) == 0 && m.ASRProfileID == "" {
		legacy := m.ASR.Normalized("asr")
		if legacy.BaseURL != "" || legacy.Model != "" {
			m.ASRProfileID = "legacy-asr"
			m.ASRProfiles = []DigestASRProfile{{ID: m.ASRProfileID, Endpoint: legacy}}
		}
	}
	m.ASR = DigestEndpoint{}
	m.ASRProfiles = slices.Clone(m.ASRProfiles)
	for i := range m.ASRProfiles {
		p := &m.ASRProfiles[i]
		p.Name = strings.TrimSpace(p.Name)
		p.Endpoint = p.Endpoint.Normalized("asr")
	}
	m.Chat = m.Chat.Normalized("chat")
	m.TargetLanguage = strings.TrimSpace(m.TargetLanguage)
	if m.TargetLanguage == "" {
		m.TargetLanguage = "zh-CN"
	}
	return m
}

var digestEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var digestLanguage = regexp.MustCompile(`^[A-Za-z]{2}$`)
var digestCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

// Normalized trims user-entered values, supplies protocol defaults, and drops fields
// that do not apply to the selected endpoint kind.
func (e DigestEndpoint) Normalized(kind string) DigestEndpoint {
	e.BaseURL = strings.TrimRight(strings.TrimSpace(e.BaseURL), "/")
	e.Model = strings.TrimSpace(e.Model)
	e.Auth = strings.TrimSpace(e.Auth)
	e.KeyEnv = strings.TrimSpace(e.KeyEnv)
	e.ASRProtocol = strings.TrimSpace(e.ASRProtocol)
	e.ASRFormat = strings.TrimSpace(e.ASRFormat)
	e.Language = strings.TrimSpace(e.Language)
	e.Currency = strings.TrimSpace(e.Currency)
	e.ChatLimitField = strings.TrimSpace(e.ChatLimitField)
	if e.Auth == "" {
		e.Auth = "none"
	}
	if kind == "asr" {
		if e.ASRProtocol == "" {
			e.ASRProtocol = "openai_transcriptions"
		}
		if e.ASRProtocol == "deepseek_tools_asr" {
			e.Model, e.ASRFormat, e.Language = "", "", ""
		} else if e.ASRFormat == "" {
			e.ASRFormat = "segments"
		}
		e.ChatInputRateMicrosPerMillionTokens = 0
		e.ChatOutputRateMicrosPerMillionTokens = 0
		e.ChatLimitField = ""
		e.ChatInputBytes = 0
	} else if kind == "chat" {
		if e.ChatLimitField == "" {
			e.ChatLimitField = "max_tokens"
		}
		if e.ChatInputBytes == 0 {
			e.ChatInputBytes = 8192
		}
		e.ASRProtocol = ""
		e.ASRFormat = ""
		e.Language = ""
		e.MinBilledSeconds, e.BillingIncrementMs = 0, 0
		e.ASRRateMicrosPerHour = 0
	}
	return e
}

// Validate checks a normalized copy of this endpoint without changing the receiver.
func (e DigestEndpoint) Validate(kind string) error {
	return e.validate(kind, true)
}

func (e DigestEndpoint) ValidateModelProbe(kind string) error {
	return e.validate(kind, false)
}

func (e DigestEndpoint) validate(kind string, requireModel bool) error {
	if kind != "asr" && kind != "chat" {
		return errors.New("模型类型必须是 asr 或 chat")
	}
	raw := e
	raw.ASRProtocol = strings.TrimSpace(raw.ASRProtocol)
	if kind == "asr" && raw.ASRProtocol == "deepseek_tools_asr" {
		if raw.Model != "" || raw.ASRFormat != "" || raw.Language != "" {
			return errors.New("DeepSeek ASR 不接受模型、时间格式或语言字段")
		}
	}
	if kind == "asr" && (raw.ChatInputRateMicrosPerMillionTokens != 0 || raw.ChatOutputRateMicrosPerMillionTokens != 0 || raw.ChatLimitField != "" || raw.ChatInputBytes != 0) {
		return errors.New("不适用于 ASR 服务的 Chat 配置无效")
	}
	if kind == "chat" && (raw.MinBilledSeconds != 0 || raw.BillingIncrementMs != 0 || raw.ASRRateMicrosPerHour != 0 || raw.ASRProtocol != "" || raw.ASRFormat != "" || raw.Language != "") {
		return errors.New("不适用于 Chat 服务的 ASR 配置无效")
	}
	e = e.Normalized(kind)
	if len(e.Model) > 128 || (requireModel && e.ASRProtocol != "deepseek_tools_asr" && e.Model == "") {
		return errors.New("模型名称必填且不能超过 128 字节")
	}
	if e.BaseURL == "" || len(e.BaseURL) > 2048 {
		return errors.New("服务地址必填且不能超过 2048 字节")
	}
	u, err := url.Parse(e.BaseURL)
	if err != nil || u == nil || u.Opaque != "" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("服务地址无效")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		host := u.Hostname()
		ip := net.ParseIP(host)
		if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			return errors.New("仅允许 HTTPS 或本机回环 HTTP 服务")
		}
	default:
		return errors.New("服务地址必须使用 HTTP 或 HTTPS")
	}
	path := strings.ToLower(strings.TrimRight(u.Path, "/"))
	for _, suffix := range []string{"/audio/transcriptions", "/chat/completions", "/v1/tools/asr", "/models"} {
		if strings.HasSuffix(path, suffix) {
			return errors.New("请填写服务基础地址，不要填写完整接口路径")
		}
	}
	if strings.ContainsAny(e.BaseURL, "\r\n\x00") || strings.ContainsAny(e.Model, "\r\n\x00") {
		return errors.New("服务地址或模型名称含无效字符")
	}
	if e.Auth != "none" && e.Auth != "session" && e.Auth != "env" {
		return errors.New("鉴权方式无效")
	}
	if e.Auth == "env" && !digestEnvName.MatchString(e.KeyEnv) {
		return errors.New("环境变量名称无效")
	}
	if e.Auth != "env" && e.KeyEnv != "" {
		return errors.New("仅环境变量鉴权可填写环境变量名称")
	}
	if kind == "asr" {
		if e.ASRProtocol != "openai_transcriptions" && e.ASRProtocol != "deepseek_tools_asr" {
			return errors.New("ASR 协议无效")
		}
		if e.ASRProtocol != "deepseek_tools_asr" && e.ASRFormat != "segments" && e.ASRFormat != "text" {
			return errors.New("ASR 时间格式必须是 segments 或 text")
		}
		if e.Language != "" && !digestLanguage.MatchString(e.Language) {
			return errors.New("ASR 语言须为空或 ISO 639-1 两字母代码")
		}
		if e.MinBilledSeconds < 0 || e.MinBilledSeconds > 30 || e.BillingIncrementMs < 0 || e.BillingIncrementMs > 3_600_000 || e.ASRRateMicrosPerHour < 0 {
			return errors.New("ASR 计费配置无效")
		}
		if e.Currency != "" && !digestCurrency.MatchString(e.Currency) {
			return errors.New("币种须为 ISO 4217 三字母代码")
		}
	} else {
		if e.ChatLimitField != "max_tokens" && e.ChatLimitField != "max_completion_tokens" {
			return errors.New("Chat 输出上限字段无效")
		}
		if e.ChatInputBytes < 4096 || e.ChatInputBytes > 16384 {
			return errors.New("Chat 输入上限须为 4096–16384 字节")
		}
		if e.ChatInputRateMicrosPerMillionTokens < 0 || e.ChatOutputRateMicrosPerMillionTokens < 0 {
			return errors.New("Chat 费率不能为负数")
		}
		if e.Currency != "" && !digestCurrency.MatchString(e.Currency) {
			return errors.New("币种须为 ISO 4217 三字母代码")
		}
	}
	return nil
}

// ResolveDigestKey resolves only this endpoint's explicitly selected key source.
func ResolveDigestKey(cfg DigestEndpoint, sessionKey string) (string, error) {
	cfg.Auth = strings.TrimSpace(cfg.Auth)
	if cfg.Auth == "" {
		cfg.Auth = "none"
	}
	var key string
	switch cfg.Auth {
	case "none":
		return "", nil
	case "session":
		key = sessionKey
		if key == "" {
			return "", errors.New("请填写本次会话的密钥")
		}
	case "env":
		name := strings.TrimSpace(cfg.KeyEnv)
		if !digestEnvName.MatchString(name) {
			return "", errors.New("环境变量名称无效")
		}
		var ok bool
		key, ok = os.LookupEnv(name)
		if !ok || key == "" {
			return "", errors.New("未找到所选服务的密钥")
		}
	default:
		return "", errors.New("鉴权方式无效")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return "", errors.New("密钥含无效字符")
	}
	return key, nil
}

// ModelListResult distinguishes an implemented model listing from a known model.
type ModelListResult struct {
	Supported bool
	Contains  bool
	IDs       []string
}

// ProbeDigestModels performs only GET {BaseURL}/models. A missing listing endpoint
// is a normal result. Model IDs do not indicate transcription support.
func ProbeDigestModels(ctx context.Context, cfg DigestEndpoint, key string) (ModelListResult, error) {
	kind := "asr"
	if cfg.ChatLimitField != "" || cfg.ChatInputBytes != 0 || cfg.ChatInputRateMicrosPerMillionTokens != 0 || cfg.ChatOutputRateMicrosPerMillionTokens != 0 {
		kind = "chat"
	}
	cfg = cfg.Normalized(kind)
	if err := cfg.ValidateModelProbe(kind); err != nil {
		return ModelListResult{}, err
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return ModelListResult{}, errors.New("密钥含无效字符")
	}
	if cfg.Auth != "none" && key == "" {
		return ModelListResult{}, errors.New("请填写所选服务的密钥")
	}
	modelsPath := "/models"
	if cfg.ASRProtocol == "deepseek_tools_asr" {
		modelsPath = "/v1/models"
	}
	endpoint, err := endpointURL(cfg.BaseURL, modelsPath)
	if err != nil {
		return ModelListResult{}, errors.New("服务地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ModelListResult{}, errors.New("服务地址无效")
	}
	if cfg.Auth != "none" && key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := configuredClient(nil)
	client.Timeout = 20 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return ModelListResult{}, errors.New("无法连接模型列表接口")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return ModelListResult{Supported: false}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ModelListResult{}, fmt.Errorf("模型列表接口返回 HTTP %d", resp.StatusCode)
	}
	var listing struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	const maxModelListBytes = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelListBytes+1))
	if err != nil || len(body) > maxModelListBytes || json.Unmarshal(body, &listing) != nil {
		return ModelListResult{}, errors.New("模型列表响应无法读取")
	}
	result := ModelListResult{Supported: true}
	seen := make(map[string]bool)
	for _, model := range listing.Data {
		id := strings.TrimSpace(model.ID)
		if id == "" || len(id) > 128 || strings.ContainsAny(id, "\r\n\x00") || seen[id] {
			continue
		}
		seen[id] = true
		result.IDs = append(result.IDs, id)
	}
	result.Contains = seen[cfg.Model]
	return result, nil
}
