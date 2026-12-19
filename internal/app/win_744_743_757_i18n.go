package app

// Register English translations for the Windows full-screen form setting
// (#757) without touching i18n_en.go.
func init() {
	entries := map[string]string{
		"全屏时使用最大化窗口形态":                  "Full screen as a maximized window",
		"下次进入全屏时，仍可从屏幕顶边呼出灵动岛、顶部状态栏等工具": "Next time you enter full screen, you can still access tools like Dynamic Island and status bars from the top edge",
	}
	for zh, en := range entries {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
