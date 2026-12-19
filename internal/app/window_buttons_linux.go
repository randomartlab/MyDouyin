//go:build linux && !android && (amd64 || arm64)

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/ebitengine/purego"
)

type gtkGValue struct {
	typ  uintptr
	data [2]uint64
}

const gtkGTypeString = 16 << 2

// syncLinuxWindowButtons ensures KDE Plasma sessions expose minimize and
// maximize buttons on hidden-title-bar windows when GTK's decoration layout
// fell back to GNOME's close-only default (e.g. "appmenu:close") without
// mutating the user's global gsettings.
func syncLinuxWindowButtons() {
	if !isKDEDesktop(os.Getenv("XDG_CURRENT_DESKTOP"), os.Getenv("DESKTOP_SESSION")) {
		return
	}
	libGTK, err := purego.Dlopen("libgtk-3.so.0", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	defer purego.Dlclose(libGTK)
	libGObject, err := purego.Dlopen("libgobject-2.0.so.0", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	defer purego.Dlclose(libGObject)
	var (
		gtkSettingsGetDefault func() uintptr
		gObjectGetProperty    func(obj uintptr, name string, val *gtkGValue)
		gObjectSetProperty    func(obj uintptr, name string, val *gtkGValue)
		gValueInit            func(val *gtkGValue, gtype uintptr) *gtkGValue
		gValueUnset           func(val *gtkGValue)
		gValueGetString       func(val *gtkGValue) string
		gValueSetString       func(val *gtkGValue, s string)
	)
	bind := func(fn any, lib uintptr, sym string) bool {
		if _, err := purego.Dlsym(lib, sym); err != nil {
			return false
		}
		purego.RegisterLibFunc(fn, lib, sym)
		return true
	}
	if !bind(&gtkSettingsGetDefault, libGTK, "gtk_settings_get_default") ||
		!bind(&gObjectGetProperty, libGObject, "g_object_get_property") ||
		!bind(&gObjectSetProperty, libGObject, "g_object_set_property") ||
		!bind(&gValueInit, libGObject, "g_value_init") ||
		!bind(&gValueUnset, libGObject, "g_value_unset") ||
		!bind(&gValueGetString, libGObject, "g_value_get_string") ||
		!bind(&gValueSetString, libGObject, "g_value_set_string") {
		return
	}
	settings := gtkSettingsGetDefault()
	if settings == 0 {
		return
	}

	var curVal gtkGValue
	gValueInit(&curVal, gtkGTypeString)
	gObjectGetProperty(settings, "gtk-decoration-layout", &curVal)
	cur := gValueGetString(&curVal)
	gValueUnset(&curVal)

	if !needsKDEWindowButtons(cur) {
		return
	}

	layout := kdeDecorationLayout(readKWinRC())
	if layout == "" {
		return
	}
	var nextVal gtkGValue
	gValueInit(&nextVal, gtkGTypeString)
	gValueSetString(&nextVal, layout)
	gObjectSetProperty(settings, "gtk-decoration-layout", &nextVal)
	gValueUnset(&nextVal)
}

func isKDEDesktop(xdgCurrentDesktop, desktopSession string) bool {
	for part := range strings.SplitSeq(xdgCurrentDesktop, ":") {
		if strings.EqualFold(strings.TrimSpace(part), "KDE") {
			return true
		}
	}
	if strings.TrimSpace(xdgCurrentDesktop) != "" {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(desktopSession))
	return strings.Contains(s, "plasma") || strings.Contains(s, "kde")
}

func needsKDEWindowButtons(layout string) bool {
	switch strings.TrimSpace(layout) {
	case "", "appmenu:close", "menu:close", ":close":
		return true
	}
	return false
}

func readKWinRC() []byte {
	cfg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if cfg == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return nil
		}
		cfg = filepath.Join(home, ".config")
	}
	b, err := os.ReadFile(filepath.Join(cfg, "kwinrc"))
	if err != nil {
		return nil
	}
	return b
}

// kdeDecorationLayout translates KWin's [org.kde.kdecoration2] button order
// into a GTK gtk-decoration-layout string, defaulting to KDE's standard
// "menu:minimize,maximize,close".
func kdeDecorationLayout(kwinrc []byte) string {
	leftRaw, rightRaw := "M", "IAX"
	inSection := false
	for raw := range bytes.Lines(kwinrc) {
		line := strings.TrimSpace(string(raw))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inSection = line == "[org.kde.kdecoration2]"
			continue
		}
		if !inSection {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "ButtonsOnLeft":
			leftRaw = strings.TrimSpace(v)
		case "ButtonsOnRight":
			rightRaw = strings.TrimSpace(v)
		}
	}
	left := mapKWinButtons(leftRaw)
	right := mapKWinButtons(rightRaw)
	if !hasWindowActionButton(left) && !hasWindowActionButton(right) {
		return ""
	}
	return left + ":" + right
}

func mapKWinButtons(raw string) string {
	var out []string
	for _, r := range raw {
		switch r {
		case 'I':
			out = append(out, "minimize")
		case 'A':
			out = append(out, "maximize")
		case 'X':
			out = append(out, "close")
		case 'M':
			out = append(out, "menu")
		}
	}
	return strings.Join(out, ",")
}

func hasWindowActionButton(side string) bool {
	for btn := range strings.SplitSeq(side, ",") {
		switch btn {
		case "minimize", "maximize", "close":
			return true
		}
	}
	return false
}
