package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// panelTabKeys lets 右侧面板切换下一标签页 and 上一标签页 (Ctrl+Tab and
// Ctrl+Shift+Tab by default) go round the tabs of a side panel (#1047):
// tabs as they show, cur the one showing, and pick what a click on a tab
// does, loading what it shows. A panel calls it where it draws its tabs, so
// the keys know only the tabs showing, and only while it is open. With
// fewer than two tabs or a dialog open they do nothing here, and a key
// without Ctrl, Alt or ⌘ leaves a field taking text its typing.
func panelTabKeys[T comparable](a *app, c *ui.Context, tabs []T, cur T, pick func(T)) {
	if len(tabs) < 2 {
		return
	}
	for _, s := range [...]struct {
		id keyActionID
		d  int
	}{{actPanelTabNext, 1}, {actPanelTabPrev, -1}} {
		for _, k := range a.bound(s.id).combos {
			if k.mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 && c.FocusTakesText() {
				continue
			}
			c.OnWindowShortcut(k.mods, k.key, func() {
				n := len(tabs)
				i := slices.Index(tabs, cur)
				switch {
				case i >= 0:
					i = (i + s.d + n) % n
				case s.d > 0:
					i = 0
				default:
					i = n - 1
				}
				pick(tabs[i])
			})
		}
	}
}
