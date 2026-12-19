package app

func init() {
	for zh, en := range map[string]string{
		"评论区查找":                   "Find in comments",
		"查找评论或用户名":                "Find comment or username",
		"上一个匹配":                   "Previous match",
		"下一个匹配":                   "Next match",
		"关闭评论查找":                  "Close comment search",
		"加载更多评论继续查找":              "Load more comments to continue searching",
		"抖音要求验证，已停止自动加载":          "Douyin asked for verification; auto-loading stopped",
		"找到匹配，已暂停自动加载":            "Found a match; auto-loading paused",
		"加载评论出错，已停止自动加载":          "Comments failed to load; auto-loading stopped",
		"评论已全部加载":                 "All comments loaded",
		"已自动加载 %d 页，已暂停":          "Auto-loaded %d pages; paused",
		"自动加载更多评论":                "Auto-load more comments",
		"停止自动加载（已加载 %d 页 · %d 条）": "Stop auto-loading (%d pages · %d comments loaded)",
		"常驻显示评论搜索加载按钮":            "Always show comment search load buttons",
		"评论区查找栏打开且评论未加载完时，始终显示「加载更多评论继续查找」与「自动加载更多评论」；关闭后只在查到最后一个匹配时显示": "While the comment find bar is open and comments remain, always show \"Load more comments to continue searching\" and \"Auto-load more comments\"; when off, they show only at the last match",
		"常驻显示评论搜索加载按钮开关": "Always show comment search load buttons switch",
		"评论区查找栏提供「自动加载更多评论」，一页加载完并等待间隔后才加载下一页，遇到验证或出错立即停止": "The comment find bar offers \"Auto-load more comments\": each page loads only once the last one finished and the interval is over, and it stops at once on verification or an error",
		"自动加载更多评论开关": "Auto-load more comments switch",
		"找到匹配后自动暂停":  "Pause when a match is found",
		"自动加载到含关键词的新评论时暂停，并定位到第一个新匹配": "Pause auto-loading when new comments contain the keyword, and jump to the first new match",
		"找到匹配后自动暂停开关":                 "Pause when a match is found switch",
		"自动加载间隔":                      "Auto-load interval",
		"每加载完一页后至少等待的时间，另加少量随机间隔，降低触发风控的可能": "The least wait after each page, plus a little random time, to make rate limiting less likely",
		"自动加载间隔选择":   "Auto-load interval",
		"单次最多自动加载页数": "Max pages per auto-load",
		"一次自动加载达到此页数后暂停，再点「自动加载更多评论」可继续": "Auto-loading pauses after this many pages; press \"Auto-load more comments\" to go on",
		"单次最多自动加载页数选择":                   "Max pages per auto-load",
		"%d 页":                           "%d pages",
	} {
		if _, ok := enText[zh]; !ok {
			enText[zh] = en
		}
	}
}
