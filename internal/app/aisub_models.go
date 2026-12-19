package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/aisub"
)

// Only the settings UI changes this state. The worker posts progress for the
// specific model and directory it started with, even if the panel is closed.
type aiSubInstall struct {
	translation, useGPU bool
	id, downloadDir     string
	cancel              context.CancelFunc
	progress            string
}

func (s *aiSubState) configChanged() {
	s.resetTest()
	if job := s.install; job != nil {
		active := onOff(job.translation, s.cfg.TranslateMode == aisub.TranslateLocal, s.cfg.LocalASR)
		if !active || s.cfg.DownloadDir != job.downloadDir ||
			s.cfg.UseGPU != job.useGPU || s.cfg.LocalModel(job.translation).ID != job.id {
			job.cancel()
			s.install = nil
		}
	}
}

func (a *app) installAISubModel(translation bool, install func(context.Context, func(int64, int64)) error) {
	s := &a.aiSub
	if s.install != nil {
		return
	}
	s.resetTest()
	ctx, cancel := context.WithCancel(context.Background())
	job := &aiSubInstall{
		translation: translation, id: s.cfg.LocalModel(translation).ID,
		downloadDir: s.cfg.DownloadDir, useGPU: s.cfg.UseGPU,
		cancel: cancel, progress: "安装中…",
	}
	s.install = job
	go func() {
		defer cancel()
		err := install(ctx, func(done, total int64) {
			a.post(func() {
				if s.install == job {
					job.progress = downloadProgress(done, total)
				}
			})
		})
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		a.post(func() {
			if s.install != job {
				return
			}
			s.install = nil
			switch {
			case errors.Is(err, context.Canceled):
				a.toast = "已取消安装"
			case err != nil:
				a.toast = "安装失败：" + err.Error()
			default:
				// Also retry a failed session after repairing its runtime in place.
				a.closeAISubSession()
				a.toast = "字幕模型与运行组件已就绪"
			}
		})
	}()
}

func aiSubModelAction(st aisub.ModelStatus) (note, action string) {
	switch {
	case !st.ModelReady:
		return "未找到模型，下载时会一并安装所需的运行组件", "下载模型"
	case !st.RuntimeReady:
		return "已有模型，仍需安装运行组件", "下载组件"
	default:
		return "模型和运行组件已就绪", "校验与修复"
	}
}

func aiSubGPUStatus(st aisub.ModelStatus, cpuReady bool, size int64) string {
	switch {
	case st.RuntimeReady && st.ModelReady:
		return "模型与 GPU 组件已就绪"
	case st.RuntimeReady:
		return "GPU 组件已就绪，当前目录中未找到模型"
	case !st.ModelReady:
		return fmt.Sprintf(tl("下载模型时一并安装所需组件，GPU 组件约 %s"), tvHumanSize(size))
	case cpuReady:
		return fmt.Sprintf(tl("当前可用 CPU，点击下载 GPU 组件（约 %s）"), tvHumanSize(size))
	default:
		return fmt.Sprintf(tl("需安装 CPU 和 GPU 组件，GPU 组件约 %s"), tvHumanSize(size))
	}
}

func (a *app) aiSubModelRows(c *ui.Context, row func(string, string, func()), translation bool) {
	s := &a.aiSub
	key := onOff(translation, "aisub-local-tr", "aisub-local-asr")
	label := onOff(translation, "本地翻译模型", "本地识别模型")
	if !aisub.LocalSupported() {
		row(label, "本地模型目前仅支持 Windows x64", nil)
		return
	}
	if !translation || !s.cfg.LocalASR {
		row("GPU 加速", "优先使用支持 Vulkan 的显卡，不可用时改用 CPU。仅在点击下载后安装组件", func() {
			ui.Switch(c.Key("aisub-use-gpu"), &s.cfg.UseGPU).Label(tl("AI 字幕 GPU 加速开关"))
		})
		row("模型常驻", "开启后保留模型至本次字幕结束，减少重复加载。关闭时每段处理后释放内存", func() {
			ui.Switch(c.Key("aisub-keep-loaded"), &s.cfg.KeepLoaded).Label(tl("AI 字幕模型常驻开关"))
		})
		a.aiSubModelDirRow(c, row)
	}
	m := s.cfg.LocalModel(translation)
	row(label, m.Filename+" · "+tvHumanSize(m.Size), func() {
		models := aisub.LocalModels(translation)
		names := make([]string, len(models))
		for i, model := range models {
			names[i] = model.Name
		}
		selected := m.Name
		pick := onOff(translation, "选择本地翻译模型", "选择本地识别模型")
		if trSelect(c.Key(key+"-model"), &selected, names).Width(220).Label(tl(pick)).Changed() {
			for _, model := range models {
				if model.Name == selected {
					if translation {
						s.cfg.TranslationModel = model.ID
					} else {
						s.cfg.WhisperModel = model.ID
					}
					break
				}
			}
		}
	})
	status := onOff(translation, "翻译模型状态", "识别模型状态")
	if job := s.install; job != nil && job.translation == translation {
		row(status, job.progress, func() {
			if ui.Button(c.Key(key+"-cancel"), tl("取消安装")).Clicked() {
				job.cancel()
			}
		})
		return
	}
	st := m.Status()
	note, action := aiSubModelAction(st)
	if s.cfg.UseGPU {
		cpu := s.cfg
		cpu.UseGPU = false
		cpuReady := st.ModelReady && !st.RuntimeReady && cpu.LocalModel(translation).Status().RuntimeReady
		note = aiSubGPUStatus(st, cpuReady, m.GPUSize())
	}
	row(status, note, func() {
		if ui.Button(c.Key(key+"-install"), tl(action)).Disabled(s.install != nil || s.pickingDir).Clicked() {
			a.installAISubModel(translation, m.Install)
		}
	})
}

func (a *app) aiSubModelDirRow(c *ui.Context, row func(string, string, func())) {
	s := &a.aiSub
	dir := s.cfg.DownloadDir
	if dir == "" {
		dir = aisub.ModelDirectory()
	}
	note := tl("只在此目录查找已有模型，新模型也会下载到这里")
	row("模型下载目录", note+"\n"+dir, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			busy := s.pickingDir || s.install != nil
			if ui.Button(c.Key("aisub-download-dir-pick"), tl("选择下载目录")).Disabled(busy).Clicked() {
				s.pickingDir = true
				opts := mygo.OpenDialogOptions{Parent: a.win, Title: tl("选择模型下载目录"), DefaultPath: dir, Directory: true, CreateDirectories: true}
				go func() {
					paths, err := mygo.Dialog.Open(opts)
					a.post(func() {
						s.pickingDir = false
						if err == nil && len(paths) > 0 && s.cfg.DownloadDir != paths[0] {
							s.cfg.DownloadDir = paths[0]
							s.configChanged()
						}
					})
				}()
			}
			if s.cfg.DownloadDir != "" && ui.Button(c.Key("aisub-download-dir-default"), tl("重置下载目录")).Disabled(busy).Clicked() {
				s.cfg.DownloadDir = ""
			}
		})
	})
}
