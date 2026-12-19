package app

import (
	"testing"

	"douyin/internal/plugin"
)

func TestPluginVODCardKeepsEpisodePicker(t *testing.T) {
	env := newPluginTestEnv(t)
	t.Cleanup(env.a.pluginsClose)
	env.a.switchMode(pluginMode("dongpian"))
	p := env.a.ensurePlugin("dongpian")
	env.a.pluginOpenCardFor(p, plugin.CatalogCard{ID: "av_fanren_s2", Title: "凡人修仙传", ContentKind: "drama", Playable: true})
	env.wait(t, "VOD detail and playback", func() bool {
		return p.player != nil && p.player.pl.vp != nil && p.player.detailLoaded
	})
	if p.player.isLive() || len(p.player.episodes) != 3 || p.player.currentEpisodeNum() != 1 {
		t.Fatal("expected on-demand playback with all three episodes available")
	}
}

func TestPluginChannelCardClickStartsPlayback(t *testing.T) {
	for _, tc := range []struct{ id, kind, title, stream string }{
		{"cctv", "tv_live", "CCTV-1 综合", "live_hls"},
		{"radio", "radio", "中国之声", "live_audio"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			env := newPluginTestEnv(t)
			a := env.a
			reg := a.ensurePluginRegistry()
			m := plugin.Manifest{
				ID: tc.id, Name: tc.id, Label: tc.id, Version: "1.0.0",
				Capabilities: []string{plugin.CapHome, plugin.CapDetail},
				Channels:     []plugin.ChannelSpec{{ID: "home", Title: "推荐", Kind: "shelves"}},
			}
			card := plugin.CatalogCard{ID: "channel", Title: tc.title, ContentKind: tc.kind, Playable: true}
			inst := &fakeRadioPluginInstance{
				detail:   plugin.WorkDetail{Card: card, Description: "今日节目"},
				episodes: []plugin.EpisodeItem{{Number: 1, Token: "channel"}},
				stream:   plugin.ResolvedStream{StreamURL: "https://example.org/channel", URLKind: tc.stream},
			}
			reg.RegisterCustom(m, func(m plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
				inst.BaseInstance = plugin.BaseInstance{M: m, Hist: hist}
				return inst, nil
			})
			internPluginManifest(m)
			t.Cleanup(a.pluginsClose)
			a.switchMode(pluginMode(tc.id))
			p := a.ensurePlugin(tc.id)
			env.wait(t, "channel card", func() bool { return env.tt.HasText(tc.title) })
			if err := env.tt.Click(tc.title); err != nil {
				t.Fatal(err)
			}
			env.wait(t, "live player", func() bool { return p.player != nil && p.player.pl.vp != nil && p.player.detailLoaded })
			if !p.player.isLive() || env.lastStreamURL() != inst.stream.StreamURL || p.player.detail.Description != "今日节目" {
				t.Fatal("channel did not open with live stream and program information")
			}
		})
	}
}
