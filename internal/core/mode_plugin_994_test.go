package core

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"douyin/internal/plugin"
)

// qrDongpian is a plugin runtime that also drives a QR login, as 小红书 and
// 微信读书 do through their qrStart/qrPoll hooks.
type qrDongpian struct {
	fakeDongpianInstance
}

func (*qrDongpian) QRSessionStart(context.Context) (plugin.QRSessionStart, error) {
	return plugin.QRSessionStart{SessionID: "wr1", QRURL: "https://weread.qq.com/web/confirm?uid=wr1", ExpiresInSec: 55}, nil
}

func (*qrDongpian) QRSessionPoll(context.Context, string) (plugin.QRSessionPoll, error) {
	return plugin.QRSessionPoll{Status: QRWaiting}, nil
}

// #994: Android decides whether a plugin offers 扫码登录 from the capabilities
// /modes lists, because /auth/status answers an empty state for a plugin the
// core has not built yet. The listing must carry qr_login without building the
// plugin, and a QR start on a cold core must build it and hand out a code.
func TestColdPluginDeclaresQRLoginAndStartsIt(t *testing.T) {
	c := startCore(t, Config{EnableRemoteWeb: true})
	m, ok := c.Plugins().Manifest("weread")
	if !ok {
		t.Fatal("builtin weread manifest missing")
	}
	if !m.HasCapability(plugin.CapQRLogin) || !m.HasCapability(plugin.CapCookieAuth) {
		t.Fatalf("weread manifest capabilities = %v, want qr_login and cookie_auth", m.Capabilities)
	}
	c.Plugins().RegisterCustom(m, func(m plugin.Manifest, cfg plugin.RuntimeConfig, h *plugin.HistoryStore) (plugin.Instance, error) {
		f := &qrDongpian{}
		f.M = m
		return f, nil
	})

	var modes struct {
		Modes []ModeInfo `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/modes", nil, &modes); st != http.StatusOK {
		t.Fatalf("modes status = %d", st)
	}
	i := slices.IndexFunc(modes.Modes, func(mi ModeInfo) bool { return mi.ID == "weread" })
	if i < 0 {
		t.Fatal("weread missing from /modes")
	}
	if caps := modes.Modes[i].Capabilities; !slices.Contains(caps, plugin.CapQRLogin) || !slices.Contains(caps, plugin.CapCookieAuth) {
		t.Fatalf("/modes weread capabilities = %v, want qr_login and cookie_auth", caps)
	}
	if l := c.lazyModeOf("weread"); l == nil || l.loaded() != nil {
		t.Fatal("listing modes built the weread plugin")
	}

	var start QRStart
	if st := call(t, c, "POST", "/api/v1/auth/weread/qr/start", map[string]string{}, &start); st != http.StatusOK {
		t.Fatalf("qr start status = %d", st)
	}
	if start.SessionID != "wr1" || start.QRURL != "https://weread.qq.com/web/confirm?uid=wr1" {
		t.Fatalf("qr start = %+v", start)
	}

	var auth struct {
		Modes map[Mode]AuthState `json:"modes"`
	}
	if st := call(t, c, "GET", "/api/v1/auth/status", nil, &auth); st != http.StatusOK {
		t.Fatalf("auth status = %d", st)
	}
	if got := auth.Modes["weread"]; !got.CanQR || !got.CanImport || got.SignedIn {
		t.Fatalf("built weread auth = %+v, want canQr and canImport, signed out", got)
	}
}
