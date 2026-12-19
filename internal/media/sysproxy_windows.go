package media

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	getIEProxyConfig = windows.NewLazySystemDLL("winhttp.dll").NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	freeProxyString  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

// WINHTTP_CURRENT_USER_IE_PROXY_CONFIG describes the active connection.
// Disabled manual proxies and PAC scripts have nil pointers. WinHTTP reads
// the system settings independently of our process's WinINet override.
type ieProxyConfig struct {
	detect                int32
	pac, server, override *uint16
}

type internetProxySettings struct {
	enabled               uint64
	server, override, pac string
	detect                bool
}

func readInternetProxySettings() (internetProxySettings, error) {
	if err := getIEProxyConfig.Find(); err != nil {
		return internetProxySettings{}, err
	}
	var c ieProxyConfig
	if ok, _, err := getIEProxyConfig.Call(uintptr(unsafe.Pointer(&c))); ok == 0 {
		if err == windows.ERROR_FILE_NOT_FOUND {
			return internetProxySettings{}, nil
		}
		return internetProxySettings{}, err
	}
	take := func(p *uint16) string {
		if p == nil {
			return ""
		}
		s := windows.UTF16PtrToString(p)
		freeProxyString.Call(uintptr(unsafe.Pointer(p)))
		return s
	}
	var s internetProxySettings
	if c.server != nil {
		s.enabled = 1
	}
	s.server, s.override, s.pac = take(c.server), take(c.override), take(c.pac)
	s.detect = c.detect != 0
	return s, nil
}

// Keep hosts and PAC URLs out of diagnostics shared in public issues (#193, #258).
func systemProxyShape() string {
	s, err := readInternetProxySettings()
	if err != nil {
		return "unreadable: " + err.Error()
	}
	manual := "off"
	if s.enabled != 0 && strings.TrimSpace(s.server) != "" {
		manual = "on(" + proxyWhere(s.server) + ")"
	}
	return fmt.Sprintf("manual=%s bypass127=%s pac=%s autodetect=%s", manual, onOff(bypassesLoopback(s.override)), onOff(strings.TrimSpace(s.pac) != ""), onOff(s.detect))
}
