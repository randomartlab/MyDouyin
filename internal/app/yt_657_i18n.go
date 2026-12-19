package app

const ytProxyHint = "当前账号已登录仍触发验证，通常是当前代理节点出口 IP 被 YouTube 风控，建议切换代理节点后点「重试」"

func init() {
	enText[ytProxyHint] = "You’re already signed in. YouTube may have flagged your proxy’s exit IP. Switch to a different proxy server, then click Retry."
}
