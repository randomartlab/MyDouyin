package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hub"
	"douyin/internal/plugin"
)

func TestPluginGalleryNavigation(t *testing.T) {
	env := newPluginTestEnv(t)
	t.Cleanup(func() { hub.UnregisterSource("albums") })
	_, err := env.a.applyInstalledBundle(plugin.Bundle{
		ID:           "albums",
		ManifestJSON: []byte(`{"id":"albums","version":"1.0.0","name":"Albums","label":"相册","group":"short_video","entry":"plugin.ts","capabilities":["home","detail","search"],"channels":[{"id":"home","title":"推荐","kind":"shelves"}]}`),
		Files: map[string][]byte{"plugin.ts": []byte(`
            const cards = [
                {id:"pair", title:"山与海", content_kind:"gallery"},
                {id:"one", title:"山峰", content_kind:"gallery"}
            ];
            export function homeFeed() {
                return {sections:[{id:"photos", title:"旅行", cards}]};
            }
            export function browseCatalog() {
                return {cards: [cards[0]], page: 1, has_more: false};
            }
            export function detail(id: string) {
                if (id === "one" && !host.kvGet("retried")) {
                    host.kvSet("retried", "yes");
                    return {card: cards[1], images: []};
                }
                const images = [{url:"https://example.org/mountain.jpg",width:600,height:800}];
                if (id === "pair") images.push({url:" "}, {url:"https://example.org/sea.jpg"});
                return {card: cards[id === "pair" ? 0 : 1], description:"沿岸的风景", images};
            }`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.a.switchMode(pluginMode("albums"))
	t.Cleanup(env.a.pluginsClose)
	tt := env.tt
	env.wait(t, "gallery cards", func() bool { return tt.HasText("山与海") })
	p := env.a.activePlugin()
	p.img = newImages(func(string) ([]byte, error) { return pngBytes(60, 80), nil }, env.a.post)
	waitImage := func(want string) {
		t.Helper()
		env.wait(t, want, func() bool {
			pic := p.img.m["@gallery:"+want]
			return pic != nil && pic.bmp != nil && pic.drawn > 0 && !tt.HasText("图片载入中…")
		})
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("山与海")
	env.wait(t, "first image and caption", func() bool { return tt.HasText("沿岸的风景") && tt.HasText("1 / 2") })
	waitImage("https://example.org/mountain.jpg")
	env.wait(t, "the next image loaded ahead", func() bool {
		pic := p.img.m["@gallery:https://example.org/sea.jpg"]
		return pic != nil && pic.bmp != nil && pic.drawn == 0
	})
	if p.player != nil {
		t.Fatal("gallery opened a media player")
	}
	tt.SetSize(420, 640)
	tt.Frame()
	for _, label := range []string{"下一张", "沿岸的风景", "返回"} {
		if r, ok := tt.Find(label); !ok || r.X < 0 || r.Y < 0 || r.X+r.W > 420 || r.Y+r.H > 640 {
			t.Fatalf("narrow gallery clipped %q: %+v", label, r)
		}
	}
	click("下一张")
	if tt.HasText("图片载入中…") {
		t.Fatal("the next image was not ready when shown")
	}
	waitImage("https://example.org/sea.jpg")
	if !tt.HasText("2 / 2") {
		t.Fatalf("next image: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !tt.HasText("1 / 2") {
		t.Fatalf("previous image: %q", tt.Texts())
	}
	click("返回")
	tt.SetSize(1100, 760)
	tt.Frame()
	click("山峰")
	env.wait(t, "empty gallery", func() bool { return tt.HasText("这个图文已经没有图片了") })
	click("重试")
	env.wait(t, "single image", func() bool { return tt.HasText("沿岸的风景") && !tt.HasText("载入中…") })
	if tt.HasText("1 / 1") || tt.HasText("下一张") || tt.HasText("上一张") {
		t.Fatalf("single image: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !tt.HasText("山与海") {
		t.Fatalf("did not return to the gallery: %q", tt.Texts())
	}
	env.a.pluginSearchFor(p, "海岸")
	results := func() bool { return tt.HasText("海岸") && tt.HasText("山与海") && !tt.HasText("山峰") }
	env.wait(t, "gallery results", results)
	click("山与海")
	env.wait(t, "gallery from search", func() bool { return tt.HasText("1 / 2") })
	click("返回")
	if !results() {
		t.Fatal("gallery lost search results on back")
	}
	provider := pluginHubProvider{reg: env.a.pluginReg, manifest: p.manifest}
	items, err := provider.Search(t.Context(), "海岸")
	if err != nil || len(items) != 1 {
		t.Fatalf("global search: %v, %v", items, err)
	}
	env.a.pluginHubOpen(p.id, items[0])
	env.wait(t, "gallery from global search", func() bool { return tt.HasText("1 / 2") })
}
