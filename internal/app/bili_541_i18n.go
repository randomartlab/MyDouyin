package app

// Register English translations for Bilibili single/multi-window mode (#541)
// without modifying i18n_en.go.
func init() {
	entries := map[string]string{
		"窗口模式": "Window mode",
		"多窗口模式下，点击 B 站视频会独立弹出播放窗口，可同时观看多个视频": "In multi-window mode, clicking a Bilibili video opens an independent player window so multiple videos can play side by side",
		"窗口模式选择":   "Window mode choice",
		"单窗口":      "Single window",
		"多窗口":      "Multi-window",
		"开":        "On",
		"自动聚焦播放窗口": "Auto-focus player window",
		"多窗口模式下，切回 B 站时聚焦最近活跃的播放窗口，关闭后聚焦主窗口": "In multi-window mode, switching back to Bilibili focuses the last active player window. Turn this off to focus the main window.",
		"置顶播放窗口":    "Pin player window on top",
		"取消置顶播放窗口":  "Unpin player window",
		"播放窗口已置顶":   "Player window pinned on top",
		"已取消播放窗口置顶": "Player window unpinned",
		"关闭窗口":      "Close window",
	}
	for zh, en := range entries {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
