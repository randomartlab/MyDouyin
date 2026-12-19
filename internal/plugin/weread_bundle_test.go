// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"encoding/json"
	"testing"
)

// TestWeReadBuiltinBundle verifies the embedded weread plugin exports as an
// installable market bundle with all files intact.
func TestWeReadBuiltinBundle(t *testing.T) {
	b, ok := BuiltinBundle("weread")
	if !ok {
		t.Fatal("weread builtin bundle missing")
	}
	for _, need := range []string{"plugin.ts", "api.ts", "crypto.ts", "chapter.ts", "icon.svg", "icon.png"} {
		if len(b.Files[need]) == 0 {
			t.Errorf("bundle missing %s", need)
		}
	}
	if len(b.ManifestJSON) == 0 {
		t.Fatal("ManifestJSON empty")
	}
	var m Manifest
	if err := json.Unmarshal(b.ManifestJSON, &m); err != nil {
		t.Fatalf("manifest json: %v", err)
	}
	if m.ID != "weread" || !m.HasCapability(CapReader) {
		t.Fatalf("manifest = %+v", m)
	}
}
