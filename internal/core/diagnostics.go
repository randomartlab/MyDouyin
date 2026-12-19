package core

import (
	_ "embed"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed diagnostics.html
var diagnosticsHTML []byte

const maxDiagnosticsBytes = 64 << 10

// DiagnosticsSnapshot is the latest Android/TV diagnostic text pushed over
// loopback and served on the LAN remote diagnostics page for phone QR export.
type DiagnosticsSnapshot struct {
	Report    string `json:"report"`
	Version   string `json:"version,omitempty"`
	Platform  string `json:"platform,omitempty"`
	OSDetail  string `json:"osDetail,omitempty"`
	Mode      string `json:"mode,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

func (c *Core) putDiagnosticsSnapshot(r *http.Request) (any, error) {
	var snap DiagnosticsSnapshot
	if err := decodeBody(r, &snap); err != nil {
		return nil, err
	}
	snap.Report = trimUTF8Bytes(strings.TrimSpace(snap.Report), maxDiagnosticsBytes)
	snap.Version = strings.TrimSpace(snap.Version)
	snap.Platform = strings.TrimSpace(snap.Platform)
	snap.OSDetail = strings.TrimSpace(snap.OSDetail)
	snap.Mode = strings.TrimSpace(snap.Mode)
	snap.UpdatedAt = time.Now().UnixMilli()

	c.diagMu.Lock()
	c.diagSnapshot = snap
	c.diagMu.Unlock()
	return map[string]bool{"ok": true}, nil
}

func (c *Core) remoteDiagnostics(_ *http.Request) (any, error) {
	c.diagMu.RLock()
	snap := c.diagSnapshot
	c.diagMu.RUnlock()
	if snap.Report == "" {
		var b strings.Builder
		if c.cfg.AppVersion != "" {
			b.WriteString("MyDouyin " + c.cfg.AppVersion + "\n")
		}
		if c.cfg.DeviceName != "" {
			b.WriteString("设备 " + c.cfg.DeviceName + "\n")
		}
		b.WriteString("尚未收到设备端诊断快照，请在电视/手机上打开「设置 → 诊断信息」后刷新。")
		snap.Report = b.String()
		if snap.Version == "" {
			snap.Version = c.cfg.AppVersion
		}
	}
	return snap, nil
}

func (c *Core) serveRemoteDiagnosticsHTML(w http.ResponseWriter, r *http.Request) {
	if !c.remoteAuthorized(r) {
		http.Error(w, "二维码已失效，请在设备上重新打开诊断信息", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(diagnosticsHTML)
	c.env.events.Emit(EvToast, map[string]string{"message": "手机已打开诊断导出页", "level": "info"})
}

func trimUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s[:maxBytes])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}
