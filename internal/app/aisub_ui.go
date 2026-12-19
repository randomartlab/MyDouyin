package app

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
	"douyin/internal/media"
)

type aiSubOption struct {
	label string
	value string
}

var aiSubLangChoices = []aiSubOption{
	{label: "自动检测", value: ""},
	{label: "英语 (en)", value: "en"},
	{label: "日语 (ja)", value: "ja"},
	{label: "韩语 (ko)", value: "ko"},
	{label: "法语 (fr)", value: "fr"},
	{label: "德语 (de)", value: "de"},
	{label: "西班牙语 (es)", value: "es"},
	{label: "俄语 (ru)", value: "ru"},
	{label: "中文 (zh)", value: "zh"},
}

var aiSubTranslateChoices = []struct {
	label string
	mode  aisub.TranslateMode
}{
	{label: "内置免费翻译", mode: aisub.TranslateFree},
	{label: "自定义 AI 翻译", mode: aisub.TranslateLLM},
	{label: "本地模型翻译", mode: aisub.TranslateLocal},
	{label: "仅转写不翻译", mode: aisub.TranslateOff},
}

var aiSubTargetChoices = []aiSubOption{
	{label: "简体中文", value: "zh-CN"},
	{label: "繁體中文", value: "zh-TW"},
	{label: "English", value: "en"},
}

var aiSubOffsetChoices = []struct {
	label  string
	offset int
}{
	{label: "标准底部", offset: 0},
	{label: "上移避让硬字幕", offset: 64},
	{label: "大幅上移", offset: 120},
}

// aiSubState owns the single active AI subtitle session and its Settings UI
// controls across all playback modes.
type aiSubState struct {
	cfg        aisub.Config
	autoEnable bool
	on         bool

	// Manual AI takes priority until the user closes it or selects a native track.
	manualOn  bool
	nativeKey string

	activeKey   string
	activeMedia *media.Live
	activeCfg   aisub.Config
	session     aisub.Session
	cancel      context.CancelFunc
	startErr    string

	engine aisub.Engine

	// Settings dialog inputs and connection test state.
	urlBox      ui.Handle
	keyBox      ui.Handle
	modelBox    ui.Handle
	llmURLBox   ui.Handle
	llmKeyBox   ui.Handle
	llmModelBox ui.Handle
	showKey     bool
	showLLMKey  bool
	testBusy    bool
	testGen     int
	testCancel  context.CancelFunc
	testOK      bool
	testMsg     string
	pickingDir  bool
	install     *aiSubInstall
}

func (a *app) aiSubEngine() aisub.Engine {
	if a.aiSub.engine == nil {
		a.aiSub.engine = aisub.NewEngine()
	}
	return a.aiSub.engine
}

func (a *app) closeAISubSession() {
	if a.aiSub.cancel != nil {
		a.aiSub.cancel()
		a.aiSub.cancel = nil
	}
	if a.aiSub.session != nil {
		a.aiSub.session.Close()
		a.aiSub.session = nil
	}
	a.aiSub.activeKey = ""
	a.aiSub.activeMedia = nil
	a.aiSub.startErr = ""
}

func (s *aiSubState) wantsAI(key string, hasNative bool) bool {
	return s.manualOn || (s.autoEnable && !hasNative && s.nativeKey != key)
}

func (a *app) setAISubEnabled(on bool) {
	if on {
		if err := a.aiSub.cfg.Validate(); err != nil {
			a.toast = "请先配置 AI 字幕：" + err.Error()
			a.openAISubSettings()
			return
		}
		a.aiSub.startErr = ""
	} else {
		// The player and Settings share the persisted automatic opt-in.
		a.aiSub.autoEnable = false
		a.closeAISubSession()
	}
	a.aiSub.nativeKey = ""
	a.aiSub.on = on
	a.aiSub.manualOn = on
}

func (a *app) setAISubAuto(on bool) {
	a.aiSub.autoEnable = on
	a.aiSub.manualOn = false
	a.aiSub.nativeKey = ""
	if !on {
		a.aiSub.on = false
		a.closeAISubSession()
	}
}

func (a *app) preferNativeSubtitles(key string) {
	a.aiSub.manualOn = false
	a.aiSub.nativeKey = key
	a.aiSub.on = false
	a.closeAISubSession()
}

// Keep the ASR credentials saved when changing modes, but don't pass a hidden
// ASR key to a custom translation endpoint as its fallback key.
func (s *aiSubState) engineConfig() aisub.Config {
	cfg := s.cfg.Normalized()
	if cfg.LocalASR {
		cfg.APIKey = ""
	}
	return cfg
}

// customTranslation is the translator 设置 → AI 字幕 selects when it is custom
// AI or local and ready. YouTube and TikTok subtitle, description and comment
// translation prefer it over the free chain; it needs no speech recognition.
func (a *app) customTranslation() (aisub.Config, bool) {
	cfg := a.aiSub.engineConfig()
	return cfg, cfg.TranslateReady()
}

func (s *aiSubState) resetTest() {
	if s.testCancel != nil {
		s.testCancel()
		s.testCancel = nil
	}
	s.testGen++
	s.testBusy, s.testOK, s.testMsg = false, false, ""
}

func (a *app) testAISubConfig() {
	if a.aiSub.testBusy {
		return
	}
	cfg := a.aiSub.engineConfig()
	if err := cfg.Validate(); err != nil && !cfg.TranslateReady() {
		a.aiSub.testOK = false
		a.aiSub.testMsg = err.Error()
		return
	}
	a.aiSub.testGen++
	gen := a.aiSub.testGen
	a.aiSub.testBusy = true
	a.aiSub.testOK = false
	a.aiSub.testMsg = "测试中…"
	eng := a.aiSubEngine()
	timeout := 15 * time.Second
	if cfg.LocalASR || cfg.TranslateMode == aisub.TranslateLocal {
		timeout = 90 * time.Second // allow time for the model to load on CPU
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	a.aiSub.testCancel = cancel
	go func() {
		defer cancel()
		msg, err := eng.TestConfig(ctx, cfg)
		a.post(func() {
			if a.aiSub.testGen != gen {
				return
			}
			a.aiSub.testCancel = nil
			a.aiSub.testBusy = false
			if err != nil {
				a.aiSub.testOK = false
				a.aiSub.testMsg = err.Error()
				return
			}
			a.aiSub.testOK = true
			if strings.TrimSpace(msg) == "" {
				msg = "连接成功"
			}
			a.aiSub.testMsg = msg
		})
	}()
}

// aiSubRows renders the shared configuration for every player.
func (a *app) aiSubRows(c *ui.Context, row func(string, string, func())) {
	before := a.aiSub.cfg
	defer func() {
		if !sameAISubSessionConfig(before, a.aiSub.cfg) {
			a.aiSub.configChanged()
		}
	}()

	textField := func(key string, box *ui.Handle, val *string, placeholder, label string, secret bool, show *bool) {
		ui.Row(c.Key(key+"-wrap")).Width(230).Height(32).PaddingX(10).Gap(6).Radius(8).AlignItems(ui.Center).
			Background(pal.searchTint).Border(1, onOff(c.Focused(*box), pal.focusBorder, pal.searchBorder)).Children(func() {
			in := ui.TextInputBase(c.Key(key), val).Bind(box).Grow(1).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl(label))
			if secret && (show == nil || !*show) {
				in.Password()
			}
			if secret && show != nil {
				toggleLabel := onOff(*show, "隐藏", "显示")
				b := ui.ButtonBase(c.Key(key + "-vis")).Height(22).PaddingX(6).Radius(5).Center().FocusRing(false).Label(tl(label + toggleLabel))
				if b.Hovered() || b.FocusVisible() {
					b.Background(pal.hover)
				}
				b.Children(func() {
					ui.Text(c, tl(toggleLabel)).FontSize(11.5).TextColor(pal.muted).SingleLine()
				})
				if b.Clicked() {
					*show = !*show
				}
			}
		})
	}

	presetButtons := func(key string, presets []aisub.Preset, baseURL, model *string) {
		ui.Row(c.Key(key)).Wrap().Gap(6).Justify(ui.End).MaxWidth(260).Children(func() {
			for _, p := range presets {
				active := strings.EqualFold(strings.TrimRight(strings.TrimSpace(*baseURL), "/"), p.BaseURL)
				b := ui.ButtonBase(c.Key(key+"-"+p.Name)).Height(26).PaddingX(10).Radius(13).Center().FocusRing(false).
					Label(tl("填入 "+p.Name+" 模板")).Border(1, onOff(active, pal.accent, pal.hairline))
				b.Background(onOff(active, pal.accent.Alpha(0.14), onOff(b.Hovered() || b.FocusVisible(), pal.press, pal.pillBg)))
				b.Children(func() {
					ui.Text(c, tl(p.Name)).FontSize(12).FontWeight(onOff(active, 600, 400)).TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
				})
				if b.Clicked() {
					*baseURL = p.BaseURL
					*model = p.Model
					a.toast = "已填入 " + p.Name + " 模板：" + p.Note
				}
			}
		})
	}

	row("语音识别方式", "使用 OpenAI 兼容接口，或在本机运行 Whisper", func() {
		segmented(c, "aisub-asr-mode", "语音识别方式", onOff(a.aiSub.cfg.LocalASR, "本地模型", "API"), []string{"API", "本地模型"}, func(v string) {
			a.aiSub.cfg.LocalASR = v == "本地模型"
			a.aiSub.showKey = false
		})
	})
	if a.aiSub.cfg.LocalASR {
		a.aiSubModelRows(c, row, false)
	} else {
		row("常用模板", "仅填入下方地址和模型名，不下载任何文件；API Key 需自行填写", func() {
			presetButtons("aisub-preset", aisub.Presets, &a.aiSub.cfg.BaseURL, &a.aiSub.cfg.Model)
		})
		row("接口地址", "兼容 /v1/audio/transcriptions，支持云端或本机自建服务", func() {
			textField("aisub-url", &a.aiSub.urlBox, &a.aiSub.cfg.BaseURL, "https://api.groq.com/openai/v1", "语音识别接口地址", false, nil)
		})
		row("API Key", "仅保存在本机设置里，本机 whisper-server 可留空", func() {
			textField("aisub-key", &a.aiSub.keyBox, &a.aiSub.cfg.APIKey, "sk-...", "语音识别 API Key", true, &a.aiSub.showKey)
		})
		row("模型名", "如 whisper-large-v3-turbo 或 FunAudioLLM/SenseVoiceSmall", func() {
			textField("aisub-model", &a.aiSub.modelBox, &a.aiSub.cfg.Model, "whisper-large-v3-turbo", "语音识别模型名", false, nil)
		})
	}
	row("源语言", "外语片多语混杂时建议保持「自动检测」", func() {
		labels := make([]string, len(aiSubLangChoices))
		cur := aiSubLangChoices[0].label
		for i, ch := range aiSubLangChoices {
			labels[i] = ch.label
			if ch.value == a.aiSub.cfg.Language {
				cur = ch.label
			}
		}
		if trSelect(c.Key("aisub-lang"), &cur, labels).Width(140).Label(tl("识别源语言")).Changed() {
			for _, ch := range aiSubLangChoices {
				if ch.label == cur {
					a.aiSub.cfg.Language = ch.value
					break
				}
			}
		}
	})
	trNote := "内置免费翻译会联网发送字幕文本。离线可选本地模型翻译或仅转写"
	if m := a.aiSub.cfg.TranslateMode; m == aisub.TranslateLLM || m == aisub.TranslateLocal {
		trNote = "同时用于 YouTube、TikTok 的外语字幕、简介和评论翻译，无需配置语音识别即可单独使用"
	}
	row("翻译方式", trNote, func() {
		labels := make([]string, len(aiSubTranslateChoices))
		cur := aiSubTranslateChoices[0].label
		for i, ch := range aiSubTranslateChoices {
			labels[i] = ch.label
			if ch.mode == a.aiSub.cfg.TranslateMode {
				cur = ch.label
			}
		}
		if trSelect(c.Key("aisub-tr-mode"), &cur, labels).Width(onOff[float32](uiEnglish.Load(), 230, 150)).Label(tl("字幕翻译方式")).Changed() {
			for _, ch := range aiSubTranslateChoices {
				if ch.label == cur {
					a.aiSub.cfg.TranslateMode = ch.mode
					a.aiSub.showLLMKey = false
					break
				}
			}
		}
	})
	switch a.aiSub.cfg.TranslateMode {
	case aisub.TranslateLocal:
		a.aiSubModelRows(c, row, true)
	case aisub.TranslateLLM:
		row("翻译模板", "支持任意 OpenAI 兼容接口，填入后可自由修改接口地址、API Key 和模型名", func() {
			presetButtons("aisub-llm-preset", aisub.TranslatePresets, &a.aiSub.cfg.LLMBaseURL, &a.aiSub.cfg.LLMModel)
		})
		row("翻译接口地址", "填到 /v1 或完整的 /chat/completions 地址均可", func() {
			textField("aisub-llm-url", &a.aiSub.llmURLBox, &a.aiSub.cfg.LLMBaseURL, "https://api.deepseek.com/v1", "AI 翻译接口地址", false, nil)
		})
		note, placeholder := "留空则复用上方语音识别的 API Key", "留空复用上方 Key"
		if a.aiSub.cfg.LocalASR {
			note, placeholder = "本地识别时不会复用语音识别的 API Key", "sk-..."
		}
		row("翻译 API Key", note, func() {
			textField("aisub-llm-key", &a.aiSub.llmKeyBox, &a.aiSub.cfg.LLMAPIKey, placeholder, "AI 翻译 API Key", true, &a.aiSub.showLLMKey)
		})
		row("翻译模型名", "如 gpt-4o-mini、deepseek-chat、qwen-turbo", func() {
			textField("aisub-llm-model", &a.aiSub.llmModelBox, &a.aiSub.cfg.LLMModel, "gpt-4o-mini", "AI 翻译模型名", false, nil)
		})
	}
	local := a.aiSub.cfg.LocalASR || a.aiSub.cfg.TranslateMode == aisub.TranslateLocal
	if a.aiSub.cfg.TranslateMode != aisub.TranslateOff {
		row("目标语言", "识别后的外语字幕译为该语言", func() {
			labels := make([]string, len(aiSubTargetChoices))
			target := a.aiSub.cfg.Normalized().TargetLang
			cur := aiSubTargetChoices[0].label
			for i, ch := range aiSubTargetChoices {
				labels[i] = ch.label
				if ch.value == target {
					cur = ch.label
				}
			}
			if trSelect(c.Key("aisub-target"), &cur, labels).Width(140).Label(tl("翻译目标语言")).Changed() {
				for _, ch := range aiSubTargetChoices {
					if ch.label == cur {
						a.aiSub.cfg.TargetLang = ch.value
						break
					}
				}
			}
		})
	}
	row(onOff(local, "配置检查", "连接测试"), a.aiSubTestSummary(), func() {
		if a.aiSub.testBusy {
			if ui.Button(c.Key("aisub-test-cancel"), tl("取消测试")).Clicked() {
				a.aiSub.resetTest()
			}
		} else if ui.Button(c.Key("aisub-test"), tl(onOff(local, "测试配置", "测试连接"))).Disabled(a.aiSub.install != nil).Clicked() {
			a.testAISubConfig()
		}
	})
	if a.aiSub.cfg.TranslateMode != aisub.TranslateOff {
		row("双语显示", "译文下方同时显示识别原文", func() {
			ui.Switch(c.Key("aisub-bilingual"), &a.aiSub.cfg.Bilingual).Label(tl("AI 字幕双语显示开关"))
		})
	}
	row("字幕位置", "画面底部有内嵌硬字幕时可上移避让，减少遮挡", func() {
		labels := make([]string, len(aiSubOffsetChoices))
		cur := aiSubOffsetChoices[0].label
		for i, ch := range aiSubOffsetChoices {
			labels[i] = ch.label
			if a.aiSub.cfg.VerticalOffset >= ch.offset {
				cur = ch.label
			}
		}
		if trSelect(c.Key("aisub-pos"), &cur, labels).Width(150).Label(tl("AI 字幕位置")).Changed() {
			for _, ch := range aiSubOffsetChoices {
				if ch.label == cur {
					a.aiSub.cfg.VerticalOffset = ch.offset
					break
				}
			}
		}
	})
	row("无字幕时自动开启", "配置就绪且视频没有自带字幕时自动启动。默认关闭，避免误消耗额度", func() {
		auto := a.aiSub.autoEnable
		if ui.Switch(c.Key("aisub-auto"), &auto).Label(tl("无字幕时自动开启 AI 字幕")).Changed() {
			a.setAISubAuto(auto)
		}
	})
}

func (a *app) aiSubTestSummary() string {
	if a.aiSub.testMsg != "" {
		if a.aiSub.testBusy {
			return a.aiSub.testMsg
		}
		if a.aiSub.testOK {
			return "可用：" + a.aiSub.testMsg
		}
		return "失败：" + a.aiSub.testMsg
	}
	if err := a.aiSub.cfg.Validate(); err != nil {
		if a.aiSub.cfg.TranslateReady() {
			return "翻译已配置，可单独测试；AI 实时字幕还需配置语音识别（" + err.Error() + "）"
		}
		return err.Error()
	}
	if a.aiSub.cfg.LocalASR || a.aiSub.cfg.TranslateMode == aisub.TranslateLocal {
		return "配置完整，点击测试语音识别和所选翻译方式"
	}
	return "配置完整，点击验证接口连通性"
}

// aiSubMenuItems appends the shared AI real-time subtitle toggle and settings
// shortcut to any player's subtitle menu.
func (a *app) aiSubMenuItems(c *ui.Context, keyPrefix string, closeMenu, onEnable func()) {
	ui.Box(c).FillWidth().Height(1).Margin(3, 0, 3, 0).Background(ui.RGBA(255, 255, 255, 0.12))
	label := "AI 实时字幕"
	if !a.aiSub.cfg.Ready() {
		label = "AI 实时字幕（未配置）"
	}
	if choice(c.Key(keyPrefix+"-ai-toggle"), label, a.aiSub.on).Clicked() {
		if closeMenu != nil {
			closeMenu()
		}
		if a.aiSub.on {
			a.setAISubEnabled(false)
		} else {
			a.setAISubEnabled(true)
			if a.aiSub.on && onEnable != nil {
				onEnable()
			}
		}
	}
	if choice(c.Key(keyPrefix+"-ai-settings"), "配置 AI 字幕…", false).Clicked() {
		if closeMenu != nil {
			closeMenu()
		}
		a.openAISubSettings()
	}
	title, cues, _ := a.subSource()
	a.subExportRow(c, keyPrefix+"-export", true, title, cues)
}

// syncAndDrawAISubtitle advances the active AI subtitle session for src and
// renders either the active bilingual cue or a compact status badge.
// It returns true while AI subtitles are enabled for this stream.
func (a *app) syncAndDrawAISubtitle(c *ui.Context, keyPrefix string, src aisub.StreamSource, at time.Duration, paused, hasNativeSubtitle bool, bottomInset, stageH float32) bool {
	if src.Key == "" {
		a.aiSub.on = false
		a.closeAISubSession()
		return false
	}
	a.aiSub.on = a.aiSub.wantsAI(src.Key, hasNativeSubtitle) && a.aiSub.cfg.Ready()
	if !a.aiSub.on {
		if a.aiSub.activeKey != "" {
			a.closeAISubSession()
		}
		return false
	}

	cfg := a.aiSub.engineConfig()
	playback, _ := src.Media.(*media.Live)
	needStart := a.aiSub.activeKey != src.Key || a.aiSub.activeMedia != playback || !sameAISubSessionConfig(a.aiSub.activeCfg, cfg) || (a.aiSub.session == nil && a.aiSub.startErr == "")
	if needStart {
		a.closeAISubSession()
		ctx, cancel := context.WithCancel(context.Background())
		sess, err := a.keptAISubs(src), error(nil)
		if sess == nil {
			sess, err = a.aiSubEngine().Start(ctx, cfg, src, func() {
				a.post(func() {})
			})
		}
		a.aiSub.activeKey = src.Key
		a.aiSub.activeMedia = playback
		a.aiSub.activeCfg = cfg
		if err != nil {
			cancel()
			a.aiSub.startErr = err.Error()
		} else {
			a.aiSub.cancel = cancel
			a.aiSub.session = sess
		}
	} else {
		a.aiSub.activeCfg = cfg
	}

	inset := aiSubBottomInset(bottomInset, stageH, cfg.VerticalOffset)
	if a.aiSub.session != nil {
		a.aiSub.session.UpdatePlayhead(at, paused)
		st, cue, ok := a.aiSub.session.Snapshot(at)
		a.keepAISubs(src, at)
		if !a.clear {
			if ok {
				a.drawAISubCue(c, keyPrefix, cue, st.Detail, cfg.Bilingual, inset, stageH)
			} else if st.Kind == aisub.StatusPreparing || st.Kind == aisub.StatusError || strings.TrimSpace(st.Detail) != "" {
				a.drawAISubStatus(c, keyPrefix, st, inset)
			} else if st.Kind == aisub.StatusRunning && !src.Live && at > st.AheadTo+500*time.Millisecond && (src.Duration <= 0 || at < src.Duration) {
				a.drawAISubStatus(c, keyPrefix, aisub.Status{Kind: aisub.StatusPreparing, Detail: "AI 字幕识别中…"}, inset)
			}
		}
		return true
	}

	if a.aiSub.startErr != "" && !a.clear {
		a.drawAISubStatus(c, keyPrefix, aisub.Status{Kind: aisub.StatusError, Detail: a.aiSub.startErr}, inset)
	}
	return true
}

func sameAISubSessionConfig(a, b aisub.Config) bool {
	a.Bilingual, b.Bilingual = false, false
	a.VerticalOffset, b.VerticalOffset = 0, 0
	return a == b
}

func aiSubBottomInset(bottomInset, stageH float32, verticalOffset int) float32 {
	if verticalOffset <= 0 {
		return bottomInset
	}
	scale := float32(1)
	if stageH > 720 {
		scale = stageH / 720
	}
	inset := bottomInset + float32(verticalOffset)*scale
	if stageH > 160 {
		inset = min(inset, max(bottomInset, stageH-96))
	}
	return inset
}

func (a *app) drawAISubCue(c *ui.Context, keyPrefix string, cue aisub.Cue, detail string, bilingual bool, bottomInset, stageH float32) {
	primary := strings.TrimSpace(cue.Translated)
	secondary := ""
	if primary == "" {
		primary = strings.TrimSpace(cue.Text)
	} else if bilingual && strings.TrimSpace(cue.Text) != "" && strings.TrimSpace(cue.Text) != primary {
		secondary = strings.TrimSpace(cue.Text)
	}
	warn := strings.TrimSpace(detail)
	if primary == "" {
		if warn != "" {
			a.drawAISubStatus(c, keyPrefix, aisub.Status{Kind: aisub.StatusRunning, Detail: warn}, bottomInset)
		}
		return
	}
	ui.Column(c.Key(keyPrefix + "-ai-sub-layer")).Absolute().Left(48).Right(48).Bottom(bottomInset).Gap(6).
		AlignItems(ui.Center).PassThrough().ZIndex(18).Children(func() {
		if warn != "" {
			ui.Box(c.Key(keyPrefix+"-ai-sub-warn")).Padding(3, 10).Radius(6).
				Background(ui.RGBA(120, 53, 15, 0.82)).PassThrough().Children(func() {
				ui.Text(c, tl(warn)).FontSize(11.5).FontWeight(500).TextColor(ui.RGB(254, 243, 199)).MaxLines(2).TextAlign(ui.Center).PassThrough()
			})
		}
		size := a.subtitleFont(stageH)
		ui.Column(c.Key(keyPrefix+"-ai-sub-pill")).MaxWidth(size*44).Padding(size*0.38, size*0.85).Gap(3).Radius(10).
			AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.72)).PassThrough().Children(func() {
			ui.Text(c, tl(primary)).FontSize(size).FontWeight(600).TextColor(white).TextAlign(ui.Center).MaxLines(3).PassThrough()
			if secondary != "" {
				ui.Text(c, tl(secondary)).FontSize(size * 0.78).TextColor(ui.RGBA(255, 255, 255, 0.78)).TextAlign(ui.Center).MaxLines(2).PassThrough()
			}
		})
	})
}

func (a *app) drawAISubStatus(c *ui.Context, keyPrefix string, st aisub.Status, bottomInset float32) {
	msg := strings.TrimSpace(st.Detail)
	if msg == "" {
		if st.Kind == aisub.StatusPreparing {
			msg = "AI 字幕准备中…"
		} else {
			return
		}
	}
	bg := ui.RGBA(0, 0, 0, 0.62)
	fg := ui.RGBA(255, 255, 255, 0.85)
	if st.Kind == aisub.StatusError {
		bg = ui.RGBA(127, 29, 29, 0.78)
		fg = ui.RGB(254, 226, 226)
		if !strings.HasPrefix(msg, "AI 字幕") {
			msg = "AI 字幕：" + msg
		}
	} else if st.Kind == aisub.StatusRunning {
		bg = ui.RGBA(120, 53, 15, 0.82)
		fg = ui.RGB(254, 243, 199)
	}
	ui.Row(c.Key(keyPrefix + "-ai-sub-status")).Absolute().Left(48).Right(48).Bottom(bottomInset).
		Justify(ui.Center).AlignItems(ui.End).PassThrough().ZIndex(18).Children(func() {
		ui.Box(c).Padding(5, 12).Radius(8).Background(bg).PassThrough().Children(func() {
			ui.Text(c, tl(msg)).FontSize(12).FontWeight(500).TextColor(fg).MaxLines(2).TextAlign(ui.Center).PassThrough()
		})
	})
}
