// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/MoeForge/moejs"
)

// callWXR calls one export of the weread bundle and decodes its result.
func callWXR(t *testing.T, inst *scriptInstance, name string, out any, args ...moejs.Value) {
	t.Helper()
	hook, err := inst.compiled.entry.Hook(name)
	if err != nil {
		t.Fatalf("hook %q: %v", name, err)
	}
	if err := inst.callHook(context.Background(), resolvedHook{hook: hook, ok: true},
		func(*moejs.Runtime) ([]moejs.Value, error) { return args, nil }, out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func openWeRead(t *testing.T) *scriptInstance {
	t.Helper()
	sub, err := fs.Sub(builtinFS, "builtin/weread")
	if err != nil {
		t.Fatal(err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatal(err)
	}
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: m.Network.BaseURL}, nil, cp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

// TestWeReadCryptoGoldens checks the reader's decryption chain against live
// captures from weread.qq.com: if any step drifts, chapters stop decrypting.
func TestWeReadCryptoGoldens(t *testing.T) {
	inst := openWeRead(t)

	// e(bookId) and e(chapterUid) as the live reader sent them.
	for in, want := range map[string]string{
		"25802407": "832322d07189b6a783291eb",
		"53":       "d8232f00235d82c8d161fb2",
		"54":       "a6832360236a684eceeee20",
	} {
		var got string
		callWXR(t, inst, "encodeE", &got, moejs.String(in))
		if got != want {
			t.Errorf("encodeE(%q) = %q, want %q", in, got, want)
		}
	}

	// A live chapter request's sorted querystring, signed to a6287e40.
	qs := "b=832322d07189b6a783291eb&c=d8232f00235d82c8d161fb2&ct=1797435085&pc=26732f707ab6ab14g01516c&ps=9d2320107ab6ab14g01486c&r=90345025&sc=0&st=1"
	var sig string
	callWXR(t, inst, "chapterSign", &sig, moejs.String(qs))
	if sig != "a6287e40" {
		t.Errorf("chapterSign = %q, want a6287e40", sig)
	}

	body := "Pabc123"
	sum := md5.Sum([]byte(body))
	var stripped, rejected string
	callWXR(t, inst, "chkStrip", &stripped, moejs.String(strings.ToUpper(hex.EncodeToString(sum[:]))+body))
	callWXR(t, inst, "chkStrip", &rejected, moejs.String(strings.Repeat("0", 32)+body))
	if stripped != body || rejected != "" {
		t.Errorf("chkStrip valid=%q invalid=%q", stripped, rejected)
	}

	// Chapter 5 of book 25802407: chk-stripped e_0+e_1+e_3 as captured, the
	// XHTML the live reader decrypted it to, and its 11 paragraphs.
	input := readGolden(t, "chapter5_input.bin")
	wantHTML := readGolden(t, "chapter5_html.txt")
	var html string
	callWXR(t, inst, "decryptDT", &html, moejs.String(input))
	if html != wantHTML {
		t.Fatalf("decryptDT mismatch:\n got  %.120q\nwant %.120q", html, wantHTML)
	}
	var content struct {
		Paragraphs []string `json:"paragraphs"`
		Images     []struct {
			Index int     `json:"index"`
			URL   string  `json:"url"`
			Ratio float64 `json:"ratio"`
		} `json:"images"`
	}
	callWXR(t, inst, "xhtmlContent", &content, moejs.String(html))
	var wantParas []string
	if err := json.Unmarshal([]byte(readGolden(t, "chapter5_paragraphs.json")), &wantParas); err != nil {
		t.Fatal(err)
	}
	// The chapter ends with one illustration (<div class="bodyPic"><img … data-ratio="1.441">):
	// an empty paragraph of its own after the text.
	paras := content.Paragraphs
	if len(paras) != len(wantParas)+1 || paras[len(wantParas)] != "" {
		t.Fatalf("xhtmlContent = %d paragraphs, want %d and the picture's empty one", len(paras), len(wantParas))
	}
	if len(content.Images) != 1 || content.Images[0].Index != len(wantParas) ||
		content.Images[0].URL != "https://res.weread.qq.com/wrepub/epub_25802407_3" || content.Images[0].Ratio != 1.441 {
		t.Fatalf("images %+v", content.Images)
	}
	for i := range wantParas {
		if paras[i] != wantParas[i] {
			t.Errorf("paragraph %d:\n got  %.80q\nwant %.80q", i, paras[i], wantParas[i])
		}
	}
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/weread/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
