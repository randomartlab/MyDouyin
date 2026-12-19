package core

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRemoteDiagnosticsSnapshotAndHTML(t *testing.T) {
	c, err := Start(t.TempDir(), t.TempDir(), Config{
		DeviceName:      "LivingRoomTV",
		AppVersion:      "0.3.12",
		EnableRemoteWeb: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer c.Close()

	parsed, err := url.Parse(c.Info().RemoteWebURL)
	if err != nil {
		t.Fatalf("parse remote url: %v", err)
	}
	key := parsed.Query().Get("k")
	base := parsed.Scheme + "://" + parsed.Host

	// Unauthorized requests are rejected.
	resp, err := http.Get(base + "/remote/diagnostics")
	if err != nil {
		t.Fatalf("GET unauth /remote/diagnostics: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauth /remote/diagnostics status = %d, want 403", resp.StatusCode)
	}

	resp, err = http.Get(base + "/remote/api/diagnostics")
	if err != nil {
		t.Fatalf("GET unauth /remote/api/diagnostics: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauth /remote/api/diagnostics status = %d, want 403", resp.StatusCode)
	}

	// Upload snapshot over authenticated loopback /api/v1/diagnostics/snapshot.
	bigReport := "MyDouyin 0.3.12-tv\n设备 当贝 B3\n" + strings.Repeat("诊断行\n", 10000)
	st := call(t, c, "POST", "/api/v1/diagnostics/snapshot", DiagnosticsSnapshot{
		Report:   bigReport,
		Version:  "0.3.12",
		Platform: "Android TV",
		OSDetail: "当贝 B3，Android 9",
		Mode:     "红果短剧（MyHongguo）",
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /api/v1/diagnostics/snapshot status = %d, want 200", st)
	}

	// Authorized LAN API returns the stored, bounded snapshot.
	req, _ := http.NewRequest("GET", base+"/remote/api/diagnostics", nil)
	req.Header.Set("X-Remote-Key", key)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /remote/api/diagnostics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /remote/api/diagnostics status = %d, want 200", resp.StatusCode)
	}
	var got DiagnosticsSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode diagnostics snapshot: %v", err)
	}
	if got.Version != "0.3.12" || got.Platform != "Android TV" || got.Mode != "红果短剧（MyHongguo）" || got.UpdatedAt == 0 {
		t.Fatalf("unexpected snapshot metadata: %+v", got)
	}
	if !strings.HasPrefix(got.Report, "MyDouyin 0.3.12-tv") || len(got.Report) > maxDiagnosticsBytes {
		t.Fatalf("snapshot report invalid (len=%d, max=%d)", len(got.Report), maxDiagnosticsBytes)
	}

	// Authorized LAN HTML serves copy & GitHub prefill controls.
	respHTML, err := http.Get(base + "/remote/diagnostics?k=" + url.QueryEscape(key))
	if err != nil {
		t.Fatalf("GET /remote/diagnostics: %v", err)
	}
	defer respHTML.Body.Close()
	bodyBytes, _ := io.ReadAll(respHTML.Body)
	body := string(bodyBytes)
	if respHTML.StatusCode != http.StatusOK {
		t.Fatalf("GET /remote/diagnostics status = %d, want 200", respHTML.StatusCode)
	}
	for _, want := range []string{"/remote/api/diagnostics", "execCommand('copy')", "template', 'bug.yml'", "一键复制诊断信息"} {
		if !strings.Contains(body, want) {
			t.Errorf("diagnostics.html missing %q", want)
		}
	}
}
