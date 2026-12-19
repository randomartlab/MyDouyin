package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestFocusSearchShortcut(t *testing.T) {
	for _, mode := range []appMode{modeDouyin, modeTikTok, modeHongguo, modeBili, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive, modeXimalaya, pluginMode("dongpian")} {
		t.Run(mode.String(), func(t *testing.T) {
			var a *app
			var tt *ui.Tester
			switch mode {
			case modeDouyin, modeTikTok:
				p := stub("推荐", 1)
				ready(t, p.list[0])
				a = withRoots(&app{mode: mode, pages: []*page{p}})
				tt = newTester(a)
			case modeHongguo:
				a, tt = newHGTestApp(t, &stubHGService{})
			case modeBili:
				a, tt, _ = newBiliTestApp(t, &stubBiliService{})
			case modeYouTube:
				a, tt, _ = ytPlayerHarness(t, filepath.Join(t.TempDir(), "settings.json"), nil, nil)
			case modeRenren:
				a, tt, _ = newRRTestApp(t, &stubRRService{}, nil)
			case modeTVBox:
				a, tt, _ = newTVTestApp(t, &fakeTVService{})
			case modeFanqie:
				a, tt = newFQTestApp(t, nil)
			case modeLive:
				env := newMyLiveTestEnv(t)
				a, tt = env.a, env.tt
			case modeXimalaya:
				a, tt, _, _ = newXMTestApp(t, nil)
			default:
				env := newPluginTestEnv(t)
				a, tt = env.a, env.tt
				t.Cleanup(a.pluginsClose)
			}
			if a.mode != mode {
				a.switchMode(mode)
			}
			tt.Frame()
			if a.mode != mode {
				t.Fatalf("opened mode %v", a.mode)
			}
			query := &a.query
			switch {
			case a.isShortVideo():
				a.setFullScreen(true)
			case mode == modeLive:
				a.ml.sidebarCollapsed = true
				query = &a.ml.rawInput
			case mode.isPlugin():
				query = &a.activePlugin().searchQuery
			}
			*query = "旧关键词 abc"
			tt.Frame()
			for _, text := range []string{"new", "替换"} {
				tt.Key(ui.Cmd, ui.KeyF)
				tt.Frame()
				tt.Type(text)
				tt.Frame()
				if *query != text || a.fullScreen() || a.theater {
					t.Fatalf("query = %q, want %q, fullscreen=%v theater=%v", *query, text, a.fullScreen(), a.theater)
				}
			}
		})
	}
}

func TestFocusSearchShortcutHiddenBiliBar(t *testing.T) {
	a, _, _, tt := biliChapterTestApp(t, nil, 0, false)
	a.biliWatchLayout = "immersive"
	a.setClear(true)
	tt.Move(600, 400)
	tt.Frame()
	tt.Advance(biliImmTopBarHideDelay + time.Second)
	tt.Frame()
	if _, ok := tt.Access("搜索"); ok {
		t.Fatal("search visible before shortcut")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("video")
	tt.Frame()
	if a.query != "video" || !a.clear {
		t.Fatalf("query=%q clear=%v", a.query, a.clear)
	}
}

func TestFocusSearchShortcutSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	find := keyCombo{ui.Cmd, ui.KeyF}
	if b := resolveKeys(map[string]string{"clear": find.String()}); len(b[actFocusSearch].combos) != 0 {
		t.Fatal("search took a custom shortcut")
	}
	a.keyRec = &keyRecording{id: actFocusSearch, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyM})
	if a.keyRec == nil || a.keyRec.other != actCycleMode {
		t.Fatal("missing conflict with cycle mode")
	}
	a.keyRec = &keyRecording{id: actFocusSearch, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyU})
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	a = withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("ignored")
	tt.Frame()
	if a.query != "" {
		t.Fatal("old shortcut still active")
	}
	tt.Key(0, ui.KeyU)
	tt.Frame()
	tt.Type("abc")
	tt.Frame()
	tt.Key(0, ui.KeyU)
	tt.Type("u")
	tt.Frame()
	if a.query != "abcu" {
		t.Fatalf("rebound shortcut or typing failed: %q", a.query)
	}
	a.resetKeys()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	tt.Type("reset")
	tt.Frame()
	if a.query != "reset" || len(a.keyOverrides) != 0 {
		t.Fatalf("reset: query=%q overrides=%v", a.query, a.keyOverrides)
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
}
