package core

import (
	"testing"

	"douyin/internal/plugin"
)

func TestPluginLiveCardRouting(t *testing.T) {
	p := &pluginMode{e: &env{}, inst: &plugin.BaseInstance{}}
	for _, tc := range []struct {
		kind string
		live bool
	}{
		{"tv_live", true}, {"radio", true}, {"live", true}, {"live_audio", true}, {"audio_live", true}, {"live_hls", true},
		{"drama", false}, {"movie", false}, {"audio", false}, {"podcast", false}, {"gallery", false}, {"book", false},
	} {
		card := p.catalogCard(plugin.CatalogCard{ID: "channel", ContentKind: tc.kind, Playable: true, Remarks: "program"})
		if card.IsLive != tc.live || card.Badge != "program" {
			t.Errorf("%s card = %+v", tc.kind, card)
		}
	}
}
