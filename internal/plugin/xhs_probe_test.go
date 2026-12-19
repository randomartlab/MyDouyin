package plugin

import (
	"encoding/json"
	"os"
	"testing"
)

// Temporary live probe: runs the plugin bootstrap chain step-by-step against
// the real endpoints and dumps each stage's status. Only runs with
// XHS_LIVE_TEST=1.
func TestXHSLiveProbe(t *testing.T) {
	if os.Getenv("XHS_LIVE_TEST") != "1" {
		t.Skip("set XHS_LIVE_TEST=1 to run")
	}
	inst := openXHSInstance(t)
	raw, err := callXHSHook(t, inst, "debugProbe")
	if err != nil {
		t.Fatalf("debugProbe: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	t.Logf("probe:\n%s", enc)
}
