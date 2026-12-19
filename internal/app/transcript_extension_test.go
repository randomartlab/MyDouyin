package app

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/digest"
	"douyin/internal/plugin"
	"douyin/internal/yt"
	"github.com/egoist/mygo/ui"
)

func TestDigestPlayerControls(t *testing.T) {
	reg, err := plugin.NewRegistry(plugin.RegistryOptions{PluginsDir: t.TempDir(), ProfileDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	var output bytes.Buffer
	if runCLIPluginInstall(reg, "../../plugins/video-digest", &output, &output) != 0 {
		t.Fatal(output.String())
	}
	for _, platform := range []string{"douyin", "bilibili", "youtube"} {
		t.Run(platform, func(t *testing.T) {
			p := stub("推荐", 1)
			p.list[0].v.ID = "123456789"
			a := withRoots(&app{pluginReg: reg, pages: []*page{p}, posted: make(chan func(), 8)})
			defer a.closeVideoDigest()
			bp := &biliPlayer{video: bili.Video{BVID: "BV1nVs16tESg", CID: 42}, activeSubIdx: -1}
			yp := &ytPlayer{video: yt.Video{ID: "M7lc1UVf-VE"}, session: &yt.WatchSession{}, activeSubIdx: -1}
			switch platform {
			case "douyin":
				a.mode = modeDouyin
			case "bilibili":
				a.mode = modeBili
				a.bili = &biliApp{player: bp, svc: &stubBiliService{}}
			case "youtube":
				a.mode = modeYouTube
				a.yt = &ytApp{player: yp}
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).FillWidth().FillHeight().Background(ui.RGB(45, 50, 56)).Children(func() {
					switch platform {
					case "douyin":
						a.controls(c, p.list[0], 0, 640, 1, true, nil)
					case "bilibili":
						a.biliControls(c, bp, 0, time.Minute, 640, 1, true, false)
					case "youtube":
						a.ytControlsBar(c, yp, 0, time.Minute, 1)
					}
				})
				a.videoDigestDialog(c)
			}, 640, 400)
			tt.Frame()
			tt.Frame()
			if bounds, ok := tt.Find("视频摘录"); !ok || bounds.W > 160 || bounds.X > 40 || bounds.H < 30 {
				t.Fatalf("shortcut geometry: %+v", bounds)
			}
			if err := tt.Click("视频摘录"); err != nil {
				t.Fatal(err)
			}
			receiveDigestPost(t, a.posted)()
			tt.Frame()
			if !a.digest.open || a.digest.source.ref.Platform != platform {
				t.Fatalf("panel missing: %s", a.toast)
			}
			if _, ok := tt.Find("试转写当前片段"); !ok {
				t.Fatal("missing panel actions")
			}
		})
	}
}

func TestTranscriptExtensionLifecycle(t *testing.T) {
	reg, err := plugin.NewRegistry(plugin.RegistryOptions{PluginsDir: t.TempDir(), ProfileDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	const dir = "../../plugins/video-digest"
	const id = "video-digest"
	var output bytes.Buffer
	if runCLIPluginInstall(reg, dir, &output, &output) != 0 {
		t.Fatal(output.String())
	}
	a := &app{pluginReg: reg, posted: make(chan func(), 8)}
	defer a.closeVideoDigest()
	for _, m := range a.pluginManifests() {
		if m.ID == id {
			t.Fatal("player extension registered as content source")
		}
	}
	inst, err := reg.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	if rep := plugin.Verify(context.Background(), inst, false); !rep.OK {
		t.Fatalf("verify: %+v", rep)
	}
	for _, platform := range []string{"youtube", "bilibili", "douyin"} {
		p, err := plugin.ReadTranscriptPolicy(context.Background(), inst, platform)
		if err != nil || strings.Contains(p.Outline, "短视频") != (platform == "douyin") {
			t.Fatalf("%s policy: %+v %v", platform, p, err)
		}
	}
	src := digestSource{ref: digest.VideoRef{Platform: "youtube", ID: "example"}, defaultTrack: -1, isCurrent: func() bool { return true }}
	open := func() {
		a.openTranscriptExtension(id, src)
		timeout := time.After(3 * time.Second)
		for !a.digest.open || a.digest.busy {
			select {
			case fn := <-a.posted:
				fn()
			case <-timeout:
				t.Fatalf("open failed %s", a.toast)
			}
		}
	}
	open()
	if !a.digest.allowsFormat("srt") {
		t.Fatal("missing SRT")
	}
	b, err := plugin.BundleFromPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	b.ManifestJSON = bytes.ReplaceAll(b.ManifestJSON, []byte("0.1.1"), []byte("0.1.2"))
	b.Files["plugin.ts"] = bytes.ReplaceAll(b.Files["plugin.ts"], []byte(", \"srt\""), nil)
	m, err := a.applyInstalledBundle(b)
	if err != nil || m.Version != "0.1.2" || a.digest.open {
		t.Fatalf("upgrade: %v %s", err, m.Version)
	}
	open()
	if a.digest.allowsFormat("srt") || !a.digest.allowsFormat("md") {
		t.Fatal("old script reused")
	}
	a.uninstallPlugin(id)
	if _, ok := reg.Manifest(id); ok || a.digest.open {
		t.Fatal("uninstall left extension active")
	}
}

func TestTranscriptMenuInitializesInstalledPlayerExtension(t *testing.T) {
	profileDir := t.TempDir()
	pluginsDir := filepath.Join(profileDir, "plugins")
	reg, err := plugin.NewRegistry(plugin.RegistryOptions{PluginsDir: pluginsDir, ProfileDir: profileDir})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	var output bytes.Buffer
	if runCLIPluginInstall(reg, "../../plugins/video-digest", &output, &output) != 0 {
		t.Fatal(output.String())
	}
	a := &app{settingsFile: filepath.Join(profileDir, "settings.json")}
	tt := ui.NewTester(func(c *ui.Context) { a.transcriptMenu(c) }, 500, 300)
	tt.Frame()
	if a.pluginReg == nil {
		t.Fatal("player subtitle menu did not initialize the installed plugin registry")
	}
	found := false
	for _, manifest := range a.pluginReg.Manifests() {
		found = found || manifest.ID == "video-digest"
	}
	if !found {
		t.Fatal("player subtitle menu did not discover video-digest")
	}
}

func TestTranscriptMarketSettings(t *testing.T) {
	reg, err := plugin.NewRegistry(plugin.RegistryOptions{PluginsDir: t.TempDir(), ProfileDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	var output bytes.Buffer
	if runCLIPluginInstall(reg, "../../plugins/video-digest", &output, &output) != 0 {
		t.Fatal(output.String())
	}
	for _, query := range []string{"", "视频摘录"} {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}, pluginReg: reg, pluginMarketSeeded: true})
		a.openSettings(settingsPlugins)
		a.settingsQuery = query
		mode := a.mode
		tt := newTester(a)
		tt.Frame()
		tvClickScrolled(t, a, tt, "配置模型")
		tt.Frame()
		if !a.settingsOpen || a.settingsPage != settingsDigest || a.settingsQuery != "" || a.mode != mode || a.digestModelsForm == nil {
			t.Fatalf("market query %q did not open model editor", query)
		}
	}
}
