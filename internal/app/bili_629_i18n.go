package app

func init() {
	for zh, en := range map[string]string{
		"动态详情":     "Post details",
		"暂无动态":     "No posts yet",
		"文字动态":     "Text post",
		"转发动态":     "Shared post",
		"专栏":       "Article",
		"动态评论暂不可用": "Comments are unavailable for this post",
	} {
		if _, exists := enText[zh]; !exists {
			enText[zh] = en
		}
	}
}
