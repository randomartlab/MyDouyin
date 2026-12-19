//go:build windows

package media

import (
	"fmt"
	"strings"
)

func platformProxyDiagFields() string {
	return fmt.Sprintf(" system_proxy=(%s) locator_calls=%d", systemProxyShape(), mfDirectProxyCalls())
}

func platformLoopbackHint(playerURL string, requests, mediaRequests int32) string {
	if mediaRequests != 0 {
		return ""
	}
	s, err := readInternetProxySettings()
	if err == nil && winSystemProxyBlocksLoopback(s.enabled, s.server, s.override, s.pac) {
		return "Windows 系统代理或 PAC 未绕过本地回环地址（127.0.0.1），导致系统播放器无法读取直播流，请在代理软件中开启绕过本地/局域网"
	}
	if strings.HasSuffix(strings.ToLower(playerURL), ".m3u8") {
		return "系统播放器未能读取本地直播代理（127.0.0.1），请检查代理软件是否开启绕过本地/局域网，或防火墙是否拦截本地回环连接"
	}
	return ""
}
