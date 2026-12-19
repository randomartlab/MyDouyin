package app

func init() {
	for zh, en := range map[string]string{
		"最多弹幕":              "Most danmaku",
		"搜索标题或作者":           "Search by title or author",
		"没有匹配的观看记录":         "No matching watch history",
		"已匹配 %d 条，共搜索 %d 条": "%d matched out of %d searched",
	} {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
