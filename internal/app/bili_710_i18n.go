package app

func init() {
	for zh, en := range map[string]string{
		"听视频":        "Listen to video",
		"听直播":        "Listen to live stream",
		"恢复画面":       "Show video",
		"仅音频":        "Audio only",
		"已暂停":        "Paused",
		"此视频没有独立音轨":  "No separate audio track for this video",
		"此直播间没有独立音轨": "No separate audio track for this stream",
		"无法播放独立音轨，继续播放视频": "Audio only is unavailable. Video will keep playing.",
		"无法恢复视频，继续播放音频":   "Video is unavailable. Audio will keep playing.",
	} {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
