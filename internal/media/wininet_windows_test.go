package media

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWinINetProxyOptions(t *testing.T) {
	var opt internetOption
	var list internetOptionList
	ptr := unsafe.Sizeof(uintptr(0))
	if unsafe.Sizeof(opt) != ptr+8 || unsafe.Offsetof(opt.value) != ptr ||
		unsafe.Sizeof(list) != 3*ptr+8 || unsafe.Offsetof(list.connection) != ptr ||
		unsafe.Offsetof(list.options) != 2*ptr+8 || unsafe.Sizeof(ieProxyConfig{}) != 4*ptr {
		t.Fatal("proxy structures disagree with wininet.h or winhttp.h")
	}
	var pins runtime.Pinner
	defer pins.Unpin()
	c := manualLoopbackProxy("http=代理.test:8080;https=[::1]:7890", "*.内网", "", false)
	opts, err := proxyOptions(c, &pins)
	if err != nil {
		t.Fatal(err)
	}
	if opts[0] != (internetOption{1, 3}) || opts[1].key != 2 || opts[2].key != 3 {
		t.Fatal("expected DIRECT | PROXY, server and bypass")
	}
	for i, want := range []string{c.server, c.bypass} {
		p := (*uint16)(mfCPtr(uintptr(opts[i+1].value)))
		if windows.UTF16PtrToString(p) != want {
			t.Fatal("proxy option is not a NUL-terminated UTF-16 string")
		}
	}
	if _, err := proxyOptions(loopbackProxyConfig{server: "bad\x00name"}, &pins); err == nil {
		t.Fatal("accepted a truncated proxy name")
	}
	if err := winINetSession(0).set(optionPerConnection, nil, 0); err == nil {
		t.Fatal("accepted a system-wide proxy write")
	}
}

// Query a separate PRECONFIG session, like one opened by MF. No network
// requests are made and the test never passes NULL to InternetSetOption.
func TestWinINetIndependentSession(t *testing.T) {
	// Isolate the temporary proxy from any players in other tests.
	if os.Getenv("MYDOUYIN_TEST_WININET_CHILD") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWinINetIndependentSession$")
		cmd.Env = append(os.Environ(), "MYDOUYIN_TEST_WININET_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("WinINet child: %v\n%s", err, out)
		}
		return
	}
	type proxyInfo struct {
		access         uint32
		server, bypass *uint16
	}
	query := wininet.NewProc("InternetQueryOptionW")
	read := func() loopbackProxyConfig {
		t.Helper()
		agent, _ := windows.UTF16PtrFromString("MyDouyinTest")
		h, _, err := internetOpen.Call(uintptr(unsafe.Pointer(agent)), openPreconfig, 0, 0, 0)
		if h == 0 {
			t.Fatal(err)
		}
		defer internetCloseHandle.Call(h)
		const optionProxy = 38
		var n uint32
		query.Call(h, optionProxy, 0, uintptr(unsafe.Pointer(&n)))
		if uintptr(n) < unsafe.Sizeof(proxyInfo{}) {
			t.Fatal("no INTERNET_PROXY_INFO returned")
		}
		buf := make([]byte, n)
		if ok, _, err := query.Call(h, optionProxy, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); ok == 0 {
			t.Fatal(err)
		}
		info := (*proxyInfo)(unsafe.Pointer(&buf[0]))
		return loopbackProxyConfig{windows.UTF16PtrToString(info.server), windows.UTF16PtrToString(info.bypass)}
	}
	system, err := readInternetProxySettings()
	if err != nil {
		t.Fatal(err)
	}
	before := read()
	var session winINetSession
	defer session.apply(loopbackProxyConfig{})
	c := manualLoopbackProxy("127.0.0.1:49151", "*.example.invalid", "", false)
	if err := session.apply(c); err != nil {
		t.Fatal(err)
	}
	if current, err := readInternetProxySettings(); err != nil || current != system {
		t.Fatal("WinHTTP no longer sees the original system configuration")
	}
	if got := read(); !strings.Contains(got.server, c.server) || !strings.Contains(got.bypass, "127.*") || !strings.Contains(got.bypass, "*.example.invalid") {
		t.Fatal("new WinINet session did not inherit the process proxy and bypass")
	}
	if err := session.apply(loopbackProxyConfig{}); err != nil {
		t.Fatal(err)
	}
	if read() != before {
		t.Fatal("new WinINet session retained the override after refresh")
	}
}
