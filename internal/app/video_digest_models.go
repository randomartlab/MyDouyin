package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
)

var defaultDigestModels = (aisub.DigestModels{}).Normalized()

func normalizedDigestModels(saved *aisub.DigestModels) aisub.DigestModels {
	if saved == nil {
		return defaultDigestModels
	}
	return saved.Normalized()
}

func sameDigestService(a, b aisub.DigestEndpoint) bool {
	return a.BaseURL == b.BaseURL && a.Auth == b.Auth && a.KeyEnv == b.KeyEnv && a.ASRProtocol == b.ASRProtocol
}

// nextDigestSessionKey receives normalized endpoint configurations. An empty
// password draft never copies a saved key to a different endpoint or model.
func nextDigestSessionKey(old, next aisub.DigestEndpoint, current, entered string) string {
	if next.Auth != "session" {
		return ""
	}
	if entered != "" {
		return entered
	}
	if old.Model == next.Model && sameDigestService(old, next) {
		return current
	}
	return ""
}

func (a *app) loadDigestModels(saved *aisub.DigestModels) {
	a.setDigestModels(normalizedDigestModels(saved), nil, "")
}

func (a *app) setDigestModels(next aisub.DigestModels, asrKeys map[string]string, chatKey string) {
	a.digest.clearASRConfirmation()
	old := a.digestModels
	keys := make(map[string]string)
	for _, profile := range next.ASRProfiles {
		previous, _ := old.ASRProfile(profile.ID)
		if key := nextDigestSessionKey(previous.Endpoint, profile.Endpoint, a.digestASRSessionKeys[profile.ID], asrKeys[profile.ID]); key != "" {
			keys[profile.ID] = key
		}
	}
	a.digestASRSessionKeys = keys
	a.digestChatSessionKey = nextDigestSessionKey(old.Chat, next.Chat, a.digestChatSessionKey, chatKey)
	a.digestModels = next
	if form := a.digestModelsForm; form != nil {
		for _, profile := range form.asrProfiles {
			profile.resetProbe()
			profile.key = ""
		}
		form.chat.resetProbe()
		form.chat.key = ""
		a.digestModelsForm = nil
	}
}

func (a *app) saveDigestModels(models aisub.DigestModels, asrKeys map[string]string, chatKey string) error {
	models = models.Normalized()
	seen := make(map[string]bool)
	for _, profile := range models.ASRProfiles {
		if profile.ID == "" || seen[profile.ID] {
			return errors.New("识别配置 ID 无效或重复")
		}
		seen[profile.ID] = true
		if profile.Endpoint.BaseURL == "" && profile.Endpoint.Model == "" {
			continue
		}
		if err := validateDigestModelSave("asr", profile.Endpoint, asrKeys[profile.ID]); err != nil {
			return fmt.Errorf("%s：%w", digestProfileName(profile.Name), err)
		}
	}
	if models.ASRProfileID != "" && !seen[models.ASRProfileID] {
		return errors.New("请选择有效的识别配置")
	}
	if models.Chat.BaseURL != "" || models.Chat.Model != "" {
		if err := validateDigestModelSave("chat", models.Chat, chatKey); err != nil {
			return fmt.Errorf("Chat：%w", err)
		}
	}
	if store := a.digestSecretStore(); store != nil {
		if err := a.persistDigestSecrets(store, models, asrKeys, chatKey); err != nil {
			return err
		}
	} else if !testing.Testing() {
		for _, profile := range models.ASRProfiles {
			if profile.Endpoint.Auth == "session" && asrKeys[profile.ID] != "" {
				return errors.New("系统钥匙串不可用，无法安全保存语音识别 API 密钥")
			}
		}
		if models.Chat.Auth == "session" && chatKey != "" {
			return errors.New("系统钥匙串不可用，无法安全保存文本模型 API 密钥")
		}
	}
	a.setDigestModels(models, asrKeys, chatKey)
	a.saveSettings()
	return nil
}

func validateDigestModelSave(kind string, endpoint aisub.DigestEndpoint, key string) error {
	if err := endpoint.Validate(kind); err != nil {
		return err
	}
	if endpoint.Auth == "session" && key != "" {
		_, err := aisub.ResolveDigestKey(endpoint, key)
		return err
	}
	return nil
}

// The draft never preloads a saved key. Its numeric strings preserve partially
// typed values so validation happens only on an explicit save.
type digestEndpointForm struct {
	endpoint         aisub.DigestEndpoint
	key              string
	minBilled        string
	billingIncrement string
	asrRate          string
	chatInputRate    string
	chatOutputRate   string
	chatInputBytes   string
	modelIDs         []string
	catalogModel     string
	probeCancel      context.CancelFunc
	probeStatus      string
}

type digestASRProfileForm struct {
	id, name string
	digestEndpointForm
}

type digestModelsForm struct {
	asrProfiles    []*digestASRProfileForm
	asrProfileID   string
	chat           digestEndpointForm
	targetLanguage string
	saveError      string
}

func digestNumberText(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func digestRateText(micros int64) string {
	if micros <= 0 {
		return ""
	}
	whole, fraction := micros/1_000_000, micros%1_000_000
	if fraction == 0 {
		return strconv.FormatInt(whole, 10)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%06d", whole, fraction), "0")
}

func parseDigestRate(text, label string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	wholeText, fractionText, hasFraction := strings.Cut(text, ".")
	if wholeText == "" || (hasFraction && (fractionText == "" || len(fractionText) > 6)) {
		return 0, fmt.Errorf("%s须为最多 6 位小数的非负金额", label)
	}
	for _, part := range []string{wholeText, fractionText} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, fmt.Errorf("%s须为最多 6 位小数的非负金额", label)
			}
		}
	}
	whole, err := strconv.ParseInt(wholeText, 10, 64)
	const maxInt64 = int64(^uint64(0) >> 1)
	if err != nil || whole > maxInt64/1_000_000 {
		return 0, fmt.Errorf("%s超出可保存范围", label)
	}
	fractionText += strings.Repeat("0", 6-len(fractionText))
	fraction := int64(0)
	if fractionText != "" {
		fraction, err = strconv.ParseInt(fractionText, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s超出可保存范围", label)
		}
	}
	micros := whole*1_000_000 + fraction
	if fraction > 0 && micros < 0 {
		return 0, fmt.Errorf("%s超出可保存范围", label)
	}
	return micros, nil
}

func newDigestEndpointForm(e aisub.DigestEndpoint) digestEndpointForm {
	return digestEndpointForm{
		endpoint:         e,
		minBilled:        digestNumberText(int64(e.MinBilledSeconds)),
		billingIncrement: digestNumberText(int64(e.BillingIncrementMs)),
		asrRate:          digestRateText(e.ASRRateMicrosPerHour),
		chatInputRate:    digestRateText(e.ChatInputRateMicrosPerMillionTokens),
		chatOutputRate:   digestRateText(e.ChatOutputRateMicrosPerMillionTokens),
		chatInputBytes:   digestNumberText(int64(e.ChatInputBytes)),
	}
}

func (f *digestEndpointForm) config(kind string) (aisub.DigestEndpoint, error) {
	e := f.endpoint
	var small int64
	for _, field := range [...]struct {
		kind, text, label string
		bits              int
		dst               *int64
	}{
		{"asr", f.minBilled, "最低计费秒数", strconv.IntSize, &small},
		{"chat", f.chatInputBytes, "输入上限", strconv.IntSize, &small},
	} {
		if field.kind != kind {
			continue
		}
		*field.dst = 0
		if text := strings.TrimSpace(field.text); text != "" {
			n, err := strconv.ParseInt(text, 10, field.bits)
			if err != nil || n < 0 {
				return e, fmt.Errorf("%s须为非负整数", field.label)
			}
			*field.dst = n
		}
	}
	if kind == "asr" {
		e.MinBilledSeconds = int(small)
		increment, err := strconv.ParseInt(strings.TrimSpace(f.billingIncrement), 10, strconv.IntSize)
		if strings.TrimSpace(f.billingIncrement) == "" {
			increment = 0
		} else if err != nil || increment < 0 || increment > 3_600_000 {
			return e, errors.New("计费进位毫秒数须为 0–3600000 的整数")
		}
		e.BillingIncrementMs = int(increment)
		rate, err := parseDigestRate(f.asrRate, "识别费率")
		if err != nil {
			return e, err
		}
		e.ASRRateMicrosPerHour = rate
	} else {
		e.ChatInputBytes = int(small)
		inputRate, err := parseDigestRate(f.chatInputRate, "输入费率")
		e.ChatInputRateMicrosPerMillionTokens = inputRate
		if err != nil {
			return e, err
		}
		outputRate, err := parseDigestRate(f.chatOutputRate, "输出费率")
		if err != nil {
			return e, err
		}
		e.ChatOutputRateMicrosPerMillionTokens = outputRate
	}
	return e, nil
}

func (f *digestModelsForm) save(a *app) error {
	chat, err := f.chat.config("chat")
	if err != nil {
		return fmt.Errorf("Chat：%w", err)
	}
	models := aisub.DigestModels{ASRProfileID: f.asrProfileID, Chat: chat, TargetLanguage: f.targetLanguage}
	asrKeys := make(map[string]string)
	for _, profile := range f.asrProfiles {
		endpoint, err := profile.config("asr")
		if err != nil {
			return fmt.Errorf("%s：%w", digestProfileName(profile.name), err)
		}
		models.ASRProfiles = append(models.ASRProfiles, aisub.DigestASRProfile{ID: profile.id, Name: strings.TrimSpace(profile.name), Endpoint: endpoint})
		asrKeys[profile.id] = profile.key
	}
	return a.saveDigestModels(models, asrKeys, f.chat.key)
}

func (f *digestEndpointForm) resetProbe() {
	if f.probeCancel != nil {
		f.probeCancel()
		f.probeCancel = nil
	}
	f.probeStatus = ""
	f.modelIDs = nil
	f.catalogModel = ""
}

func (a *app) probeDigestModel(kind, profileID string, f *digestEndpointForm, sessionKey string) {
	f.resetProbe()
	cfg := f.endpoint.Normalized(kind)
	if err := cfg.ValidateModelProbe(kind); err != nil {
		f.probeStatus = err.Error()
		return
	}
	if f.key != "" {
		sessionKey = f.key
	}
	key, err := a.resolveDigestKey(kind, profileID, cfg, sessionKey)
	if err != nil {
		f.probeStatus = err.Error()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.probeCancel = cancel
	f.probeStatus = "正在检查模型列表…"
	go func() {
		result, err := aisub.ProbeDigestModels(ctx, cfg, key)
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			f.probeCancel = nil
			switch {
			case err != nil:
				f.probeStatus = err.Error()
			case !result.Supported:
				f.probeStatus = "此服务不提供模型列表"
			default:
				f.modelIDs = result.IDs
				f.probeStatus = fmt.Sprintf(tl("连接成功；找到 %d 个模型"), len(result.IDs))
			}
		})
	}()
}

func (a *app) digestModelRows(c *ui.Context, row func(string, string, func())) {
	if a.digestModelsForm == nil {
		m := a.digestModels.Normalized()
		form := &digestModelsForm{asrProfileID: m.ASRProfileID, chat: newDigestEndpointForm(m.Chat), targetLanguage: m.TargetLanguage}
		for _, p := range m.ASRProfiles {
			form.asrProfiles = append(form.asrProfiles, &digestASRProfileForm{id: p.ID, name: p.Name, digestEndpointForm: newDigestEndpointForm(p.Endpoint)})
		}
		a.digestModelsForm = form
	}
	f := a.digestModelsForm
	a.digestASRProfileRows(c, row, f)
	a.digestEndpointRows(c, row, "chat", "", "文本模型 (Chat)", "digest-chat-", &f.chat, a.digestModels.Chat, a.digestChatSessionKey, func() { a.digestChatSessionKey = "" })
	digestChoiceRow(c, row, "digest-target", "摘录目标语言", &f.targetLanguage, []aiSubOption{
		{label: "简体中文", value: "zh-CN"}, {label: "繁體中文", value: "zh-TW"}, {label: "English", value: "en"},
	})
	row("摘录模型设置", f.saveError, func() {
		if ui.Button(c.Key("digest-models-save"), tl("保存摘录模型")).Clicked() {
			if err := f.save(a); err != nil {
				f.saveError = err.Error()
				return
			}
			a.toast = tl("已保存视频摘录模型设置")
		}
	})
}

func digestProfileName(name string) string {
	if strings.TrimSpace(name) == "" {
		return tl("未命名识别配置")
	}
	return name
}

func (a *app) digestASRProfileRows(c *ui.Context, row func(string, string, func()), form *digestModelsForm) {
	row("语音识别 (ASR)", "", func() {
		if ui.Button(c.Key("digest-asr-add"), tl("新增识别配置")).Clicked() {
			profile := &digestASRProfileForm{id: rand.Text(), digestEndpointForm: newDigestEndpointForm((aisub.DigestEndpoint{}).Normalized("asr"))}
			form.asrProfiles = append(form.asrProfiles, profile)
			form.asrProfileID = profile.id
		}
	})
	if len(form.asrProfiles) == 0 {
		return
	}
	row("当前识别配置", "", func() {
		options := []string{tl("停用语音识别")}
		selected := options[0]
		for i, profile := range form.asrProfiles {
			label := fmt.Sprintf("%d. %s", i+1, digestProfileName(profile.name))
			options = append(options, label)
			if profile.id == form.asrProfileID {
				selected = label
			}
		}
		if styledSelect(c.Key("digest-asr-select"), &selected, options).Width(210).Label(tl("当前识别配置")).Changed() {
			form.asrProfileID = ""
			if index := slices.Index(options, selected); index > 0 {
				form.asrProfileID = form.asrProfiles[index-1].id
			}
		}
	})
	for i, profile := range form.asrProfiles {
		if profile.id != form.asrProfileID {
			continue
		}
		prefix := "digest-asr-" + profile.id + "-"
		row("配置名称", "", func() {
			digestTextField(c, prefix+"name", "配置名称", "", &profile.name, false)
		})
		row("移除识别配置", "保存后生效", func() {
			if ui.Button(c.Key(prefix+"remove"), tl("移除")).Clicked() {
				profile.resetProbe()
				profile.key = ""
				form.asrProfiles = slices.Delete(form.asrProfiles, i, i+1)
				form.asrProfileID = ""
			}
		})
		saved, _ := a.digestModels.ASRProfile(profile.id)
		a.digestEndpointRows(c, row, "asr", profile.id, "语音识别 (ASR)", prefix, &profile.digestEndpointForm, saved.Endpoint, a.digestASRSessionKeys[profile.id], func() {
			delete(a.digestASRSessionKeys, profile.id)
			a.digest.clearASRConfirmation()
		})
		break
	}
}

func (a *app) digestEndpointRows(c *ui.Context, row func(string, string, func()), kind, profileID, title, prefix string, f *digestEndpointForm, saved aisub.DigestEndpoint, sessionKey string, clearKey func()) {
	before, beforeKey := f.endpoint.Normalized(kind), f.key
	row(title, "", func() {
		if ui.Button(c.Key(prefix+"reset"), tl("清空配置")).Clicked() {
			f.resetProbe()
			*f = newDigestEndpointForm((aisub.DigestEndpoint{}).Normalized(kind))
		}
	})
	e := &f.endpoint
	field := func(key, label, note, placeholder string, value *string) {
		row(label, note, func() {
			digestTextField(c, prefix+key, title+" · "+label, placeholder, value, false)
		})
	}
	field("url", "服务基础地址", "", "https://…/v1", &e.BaseURL)
	if before.BaseURL != e.Normalized(kind).BaseURL {
		f.key = ""
	}
	if kind == "chat" {
		field("model", "模型 ID", "", "", &e.Model)
	}
	if digestChoiceRow(c, row, prefix+"auth", "鉴权方式", &e.Auth, []aiSubOption{
		{label: "无需密钥", value: "none"}, {label: "系统钥匙串", value: "session"}, {label: "环境变量", value: "env"},
	}) {
		if e.Auth != "env" {
			e.KeyEnv = ""
		}
		if e.Auth != "session" {
			f.key = ""
		}
	}
	switch e.Auth {
	case "env":
		field("env", "密钥环境变量名", "", "API_KEY", &e.KeyEnv)
	case "session":
		row("服务 API 密钥", "保存在系统钥匙串，留空沿用已保存的密钥", func() {
			digestTextField(c, prefix+"key", title+" · 服务 API 密钥", "", &f.key, true)
		})
	}
	if e.Auth == "session" || saved.Auth == "session" {
		row("清除 API 密钥", "", func() {
			if ui.Button(c.Key(prefix+"clear-key"), tl("立即清除")).Clicked() {
				if err := a.clearDigestSecret(kind, profileID, saved); err != nil {
					f.probeStatus = err.Error()
					return
				}
				clearKey()
				sessionKey = ""
				f.key = ""
				f.resetProbe()
				f.probeStatus = "已清除 API 密钥"
			}
		})
	}
	if kind == "asr" {
		oldProtocol := e.ASRProtocol
		digestChoiceRow(c, row, prefix+"protocol", "识别协议", &e.ASRProtocol, []aiSubOption{
			{label: "OpenAI 兼容", value: "openai_transcriptions"}, {label: "DeepSeek ASR Tools API", value: "deepseek_tools_asr"},
		})
		if oldProtocol != e.ASRProtocol {
			f.resetProbe()
			f.key, f.asrRate, f.minBilled, f.billingIncrement = "", "", "", ""
			if e.ASRProtocol == "deepseek_tools_asr" {
				e.Model, e.ASRFormat, e.Language = "", "", ""
				e.MinBilledSeconds = 0
			} else {
				e.ASRProtocol = "openai_transcriptions"
				e.ASRFormat, e.BillingIncrementMs = "segments", 0
			}
		}
		if e.ASRProtocol == "deepseek_tools_asr" {
			row("DeepSeek ASR 预设", "仅回填设置；可修改基础地址、鉴权与币种", func() {
				if ui.Button(c.Key(prefix+"deepseek-preset"), tl("填入 DeepSeek ASR 预设")).Clicked() {
					*e = aisub.DigestEndpoint{BaseURL: "https://api.deepseek.com", Auth: "session", ASRProtocol: "deepseek_tools_asr", Currency: "USD"}
					f.key, f.asrRate, f.minBilled, f.billingIncrement = "", "", "", ""
					f.resetProbe()
				}
			})
			row("发送接口", "路径固定、Base URL 可编辑；设置不会联网", func() { ui.Text(c, tl("/v1/tools/asr")).FontSize(12).TextColor(pal.muted) })
		} else {
			for _, p := range aisub.Presets {
				if p.Name != "Groq" {
					continue
				}
				row("识别接口模板", "", func() {
					if ui.Button(c.Key(prefix+"groq-preset"), tl("填入 Groq 模板")).Clicked() {
						e.BaseURL, e.Model, e.ASRFormat = p.BaseURL, p.Model, "segments"
						f.key, f.asrRate, f.billingIncrement, e.Currency = "", "", "", ""
						f.minBilled = "10"
					}
				})
			}
			digestChoiceRow(c, row, prefix+"format", "识别返回格式", &e.ASRFormat, []aiSubOption{
				{label: "分段时间", value: "segments"}, {label: "纯文本", value: "text"},
			})
			field("model", "模型 ID", "", "", &e.Model)
			field("language", "识别源语言", "", "自动检测或 ISO 639-1", &e.Language)
		}
		field("min-billed", "最低计费秒数", "", "1–30，留空表示未知", &f.minBilled)
		field("billing-increment", "计费进位毫秒数", "按服务规则填写；留空表示未知", "如 1000", &f.billingIncrement)
		field("rate", "识别估算费率", "每小时十进制金额，如 1.25；留空表示未知", "", &f.asrRate)
	} else {
		digestChoiceRow(c, row, prefix+"output-limit", "输出上限字段", &e.ChatLimitField, []aiSubOption{
			{label: "max_tokens", value: "max_tokens"}, {label: "max_completion_tokens", value: "max_completion_tokens"},
		})
		field("input-limit", "输入上限 (UTF-8 字节)", "", "4096–16384，默认 8192", &f.chatInputBytes)
		field("input-rate", "输入估算费率", "每百万 Token 十进制金额；留空表示未知", "", &f.chatInputRate)
		field("output-rate", "输出估算费率", "每百万 Token 十进制金额；留空表示未知", "", &f.chatOutputRate)
	}
	field("currency", "估算币种", "", "ISO 4217（如 CNY）", &e.Currency)
	now := e.Normalized(kind)
	if !sameDigestService(before, now) || f.key != beforeKey {
		f.resetProbe()
	}
	if !sameDigestService(saved, now) || saved.Model != now.Model {
		sessionKey = ""
	}
	note := f.probeStatus
	if note == "" {
		note = "查询当前服务的模型列表，无需上传音频"
	}
	row("模型列表", note, func() {
		if ui.Button(c.Key(prefix+"probe"), tl("获取模型列表")).Disabled(now.BaseURL == "" || f.probeCancel != nil).Clicked() {
			a.probeDigestModel(kind, profileID, f, sessionKey)
		}
	})
	if len(f.modelIDs) > 0 {
		deepSeek := now.ASRProtocol == "deepseek_tools_asr"
		if deepSeek {
			row("服务模型目录", "服务目录仅供参考，识别能力可在视频摘录中试转写", func() {
				styledSelect(c.Key(prefix+"catalog"), &f.catalogModel, f.modelIDs).Width(210).Label(tl("服务模型目录"))
			})
			return
		}
		note := "选择后写入模型 ID"
		row("列表中的模型", note, func() {
			selected := e.Model
			if styledSelect(c.Key(prefix+"listed-model"), &selected, f.modelIDs).Width(210).Label(tl("列表中的模型")).Changed() {
				e.Model = selected
			}
		})
	}
}

func digestChoiceRow(c *ui.Context, row func(string, string, func()), key, label string, value *string, options []aiSubOption) bool {
	changed := false
	row(label, "", func() {
		labels := make([]string, len(options))
		cur := options[0].label
		for i, o := range options {
			labels[i] = o.label
			if *value == o.value {
				cur = o.label
			}
		}
		if trSelect(c.Key(key), &cur, labels).Width(210).Label(tl(label)).Changed() {
			for _, o := range options {
				if cur == o.label {
					*value = o.value
					changed = true
					break
				}
			}
		}
	})
	return changed
}

func digestTextField(c *ui.Context, key, label, placeholder string, value *string, secret bool) {
	ui.Row(c.Key(key+"-wrap")).Width(210).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
		Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
		in := ui.TextInputBase(c.Key(key), value).Grow(1).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
		if secret {
			in.Password()
		}
	})
}
