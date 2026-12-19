package app

// Register English for the 红果 danmaku drawer's counted-but-not-served
// note (#1018) without modifying i18n_en_hongguo.go.
func init() {
	entries := map[string]string{
		"红果只向每台设备下发部分精选弹幕，本集没有下发到这台设备的弹幕": "Hongguo serves each device only a curated share of danmaku, and none of this episode's reached this device",
	}
	for zh, en := range entries {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
