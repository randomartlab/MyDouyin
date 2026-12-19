//go:build !windows

package media

func platformProxyDiagFields() string { return "" }

func platformLoopbackHint(playerURL string, requests, mediaRequests int32) string { return "" }
