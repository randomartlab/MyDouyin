package plugin

import (
	"encoding/json"
	"testing"
)

func TestManifestIsAudio(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Manifest
		want bool
	}{
		{"declared audio", Manifest{ID: "podcasts", Group: GroupVODDrama, Capabilities: []string{CapCatalog, CapAudio}}, true},
		{"listen group without audio capability", Manifest{ID: "fm-legacy", Group: GroupReadListen, Capabilities: []string{CapCatalog}}, true},
		{"book reader in listen group", Manifest{ID: "books", Group: GroupReadListen, Capabilities: []string{CapReader}}, false},
		{"video plugin", Manifest{ID: "films", Capabilities: []string{CapCatalog}}, false},
		{"id radio outside listen group", Manifest{ID: "radio", Group: GroupVODDrama}, false},
	} {
		if got := tc.m.IsAudio(); got != tc.want {
			t.Errorf("%s: IsAudio = %v, want %v", tc.name, got, tc.want)
		}
	}

	for id, want := range map[string]bool{"radio": true, "weread": false, "dongpian": false, "xhs": false, "cctv": false} {
		b, ok := BuiltinBundle(id)
		if !ok {
			t.Fatalf("builtin %s missing", id)
		}
		var m Manifest
		if err := json.Unmarshal(b.ManifestJSON, &m); err != nil {
			t.Fatal(err)
		}
		if m.IsAudio() != want {
			t.Errorf("builtin %s: IsAudio = %v, want %v", id, m.IsAudio(), want)
		}
	}
}
