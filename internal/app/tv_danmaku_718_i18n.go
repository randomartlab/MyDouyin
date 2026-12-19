package app

func init() {
	for zh, en := range map[string]string{
		"自定义弹幕源": "Custom danmaku source",
		"弹弹play 兼容服务地址或 XML / JSON 直链，留空清除": "Dandanplay server or direct XML / JSON URL. Leave blank to clear.",
		"弹幕源地址":   "Danmaku source URL",
		"保存弹幕源":   "Save source",
		"弹幕源已保存":  "Danmaku source saved",
		"弹幕源地址无效": "Invalid danmaku source URL",
		"弹幕源请求失败": "Could not reach the danmaku source",
		"请输入片名":   "Enter a title",
		"弹幕片名":    "Title to search for danmaku",
		"弹幕搜索失败":  "Danmaku search failed",
		"弹幕剧集无效":  "Invalid episode ID",
		"弹幕格式无效":  "Invalid danmaku format",
		"没有可用弹幕":  "No danmaku available",
		"弹幕源不可用":  "Danmaku source unavailable",
		"正在加载弹幕…": "Loading danmaku…",
		"正在搜索弹幕…": "Searching for danmaku…",
		"没有匹配的剧集": "No matching episodes",
		"选择弹幕":    "Select danmaku",
		"开启弹幕":    "Show danmaku",
		"关闭弹幕":    "Hide danmaku",
		"清除弹幕":    "Clear danmaku",
		"搜索弹幕":    "Search",
		"弹幕直链":    "Direct feed",
		"加载弹幕直链":  "Load direct feed",
		"片源弹幕":    "Video source",
		"加载片源弹幕":  "Load danmaku from video source",
		"请在设置 → MyTV 中填写自定义弹幕源": "Add a source in Settings → MyTV",
	} {
		if _, ok := enText[zh]; !ok {
			enText[zh] = en
		}
	}
}
