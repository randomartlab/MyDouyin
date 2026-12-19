package app

import (
	"context"
	"slices"
	"time"

	"douyin/internal/plugin"
	"github.com/egoist/mygo/ui"
)

// Keep the shortcut above the scrubber even when the toolbar drops subtitles.
func (a *app) digestShortcut(c *ui.Context) bool {
	reg := a.pluginReg
	if reg == nil {
		reg = a.ensurePluginRegistry()
	}
	if reg == nil {
		return false
	}
	m, ok := reg.Manifest("video-digest")
	if !ok || !m.IsPlayerExtension() {
		return false
	}
	const label = "视频摘录"
	clicked := false
	ui.Row(c.Key("digest-row")).PaddingX(12).Children(func() {
		btn := ui.ButtonBase(c.Key("video-digest-shortcut")).Height(32).PaddingX(12).Radius(8).Center().Label(tl(label))
		btn.Background(ui.RGBA(20, 22, 28, onOff(btn.Hovered(), float32(0.94), float32(0.76)))).Border(1, ui.RGBA(255, 255, 255, 0.32))
		btn.Children(func() { ui.Text(c, tl(label)).FontSize(13).FontWeight(600).TextColor(white).SingleLine() })
		clicked = btn.Clicked()
	})
	return clicked
}

func (a *app) transcriptMenu(c *ui.Context) string {
	reg := a.ensurePluginRegistry()
	if reg == nil {
		return ""
	}
	for _, m := range reg.Manifests() {
		if m.IsPlayerExtension() && choice(c.Key("transcript-"+m.ID), pluginDisplayLabel(m), false).Clicked() {
			return m.ID
		}
	}
	return ""
}

func (a *app) openTranscriptExtension(id string, src digestSource) {
	if validateDigestSource(src) != nil || src.isCurrent == nil || !src.isCurrent() {
		return
	}
	reg := a.pluginReg
	if reg == nil {
		return
	}
	m, ok := reg.Manifest(id)
	if !ok || !m.IsPlayerExtension() {
		return
	}
	a.closeVideoDigest()
	d := &a.digest
	d.extensionID = id
	generation := d.generation
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	d.cancel = cancel
	go func() {
		defer cancel()
		var policy plugin.TranscriptPolicy
		inst, err := reg.Open(id)
		if err == nil {
			policy, err = plugin.ReadTranscriptPolicy(ctx, inst, src.ref.Platform)
		}
		a.post(func() {
			if d.generation != generation {
				return
			}
			if !src.isCurrent() || err != nil {
				a.closeVideoDigest()
				if err != nil {
					a.toast = "摘录插件加载失败，请在插件市场自检"
				}
				return
			}
			a.openVideoDigest(src)
			d.extensionID = id
			d.policy = policy
		})
	}()
}

func (d *digestState) allowsFormat(format string) bool {
	return d.extensionID == "" || slices.Contains(d.policy.Formats, format)
}
