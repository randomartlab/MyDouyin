//go:build linux && !android && (amd64 || arm64)

package app

import "testing"

func TestIsKDEDesktop(t *testing.T) {
	t.Parallel()
	cases := []struct {
		xdg, session string
		want         bool
	}{
		{"KDE", "", true},
		{"ubuntu:KDE", "", true},
		{"", "plasma", true},
		{"", "plasmawayland", true},
		{"GNOME", "gnome", false},
		{"GNOME", "plasma", false},
		{" KDE :GNOME", "", true},
		{"Hyprland", "hyprland", false},
		{"", "", false},
	}
	for _, tc := range cases {
		if got := isKDEDesktop(tc.xdg, tc.session); got != tc.want {
			t.Fatalf("isKDEDesktop(%q, %q) = %v, want %v", tc.xdg, tc.session, got, tc.want)
		}
	}
}

func TestNeedsKDEWindowButtons(t *testing.T) {
	t.Parallel()
	cases := []struct {
		layout string
		want   bool
	}{
		{"", true},
		{"appmenu:close", true},
		{"menu:close", true},
		{":close", true},
		{"close:", false},
		{":", false},
		{"icon:menu", false},
		{"icon:minimize,maximize,close", false},
		{"close,minimize,maximize:", false},
		{":minimize,close", false},
	}
	for _, tc := range cases {
		if got := needsKDEWindowButtons(tc.layout); got != tc.want {
			t.Fatalf("needsKDEWindowButtons(%q) = %v, want %v", tc.layout, got, tc.want)
		}
	}
}

func TestKWinButtonOverrides(t *testing.T) {
	const section = "[org.kde.kdecoration2]\n"
	for _, tc := range []struct{ config, want string }{
		{"", "menu:minimize,maximize,close"},
		{"ButtonsOnRight=", ""},
		{"ButtonsOnLeft=\nButtonsOnRight=", ""},
		{"ButtonsOnLeft=", ":minimize,maximize,close"},
		{"# ButtonsOnLeft=M\nButtonsOnRight=\r\n; ButtonsOnRight=X\nButtonsOnLeft = X_SAI\n[Other]\nButtonsOnRight=X", "close,maximize,minimize:"},
		{"buttonsonleft=X\nButtonsOnRight=HX", "menu:close"},
	} {
		if got := kdeDecorationLayout([]byte(section + tc.config)); got != tc.want {
			t.Errorf("config %q: got %q, want %q", tc.config, got, tc.want)
		}
	}
}

func TestKDEDecorationLayout(t *testing.T) {
	t.Parallel()
	if got := kdeDecorationLayout(nil); got != "menu:minimize,maximize,close" {
		t.Fatalf("default layout = %q", got)
	}
	kwinrc := []byte(`
[General]
Font=Noto Sans,10,-1,5,400,0,0,0,0,0,0,0,0,0,0,1

[org.kde.kdecoration2]
ButtonsOnLeft=XIA
ButtonsOnRight=M
`)
	if got := kdeDecorationLayout(kwinrc); got != "close,minimize,maximize:menu" {
		t.Fatalf("custom kwinrc layout = %q, want close,minimize,maximize:menu", got)
	}
	rightOnly := []byte("[org.kde.kdecoration2]\nButtonsOnRight=SIAX\n")
	if got := kdeDecorationLayout(rightOnly); got != "menu:minimize,maximize,close" {
		t.Fatalf("rightOnly layout = %q, want menu:minimize,maximize,close", got)
	}
}
