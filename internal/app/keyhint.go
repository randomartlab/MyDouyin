package app

import (
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// 界面快捷键提示 (#1004): held, ? or / puts each control's keys beside it, as
// bound now; let go of, they go. Pressed and let go of at once, the key
// opens 设置 → 快捷键 as ? always did.

// keyHintHold is how long a trigger is held before the hints show.
const keyHintHold = 220 * time.Millisecond

// keyHintTrigger is the keys that show the hints, as 设置 → 快捷键 picks.
type keyHintTrigger uint8

const (
	keyHintBoth     keyHintTrigger = iota // ? and /
	keyHintQuestion                       // ? alone
	keyHintSlash                          // / alone
)

var (
	keyHintTriggerLabels = [...]string{keyHintBoth: "? 与 /", keyHintQuestion: "仅 ?", keyHintSlash: "仅 /"}
	keyHintTriggerIDs    = [...]string{keyHintBoth: "", keyHintQuestion: "?", keyHintSlash: "/"} // as settings save them
)

func parseKeyHintTrigger(id string) keyHintTrigger {
	if i := slices.Index(keyHintTriggerIDs[:], id); i >= 0 {
		return keyHintTrigger(i)
	}
	return keyHintBoth
}

var (
	questionKey = keyCombo{ui.Shift, ui.KeySlash}
	slashKey    = keyCombo{0, ui.KeySlash}
)

// keyHint is a trigger held.
type keyHint struct {
	downAt time.Time // when it went down; zero while none is held
	shown  bool      // held past keyHintHold: the hints show
}

// keyHintTriggers are the keys that show the hints now: none while they
// are off, and not / while an action is bound to it.
func (a *app) keyHintTriggers() []keyCombo {
	if a.keyHintsOff {
		return nil
	}
	var out []keyCombo
	if a.keyHintTrigger != keyHintSlash {
		out = append(out, questionKey)
	}
	if a.keyHintTrigger == keyHintQuestion {
		return out
	}
	for id := range actCount {
		if slices.Contains(a.bound(id).combos, slashKey) {
			return out
		}
	}
	return append(out, slashKey)
}

// keyHintKeys takes the triggers where nothing blocks the keys, as a text
// field with the focus, and follows one held: past keyHintHold the hints
// show until it is let go of; let go of sooner, it opens 设置 → 快捷键.
func (a *app) keyHintKeys(c *ui.Context, blocked bool) {
	h := &a.keyHint
	if !h.downAt.IsZero() {
		if c.KeyDown(ui.KeySlash) {
			if !h.shown {
				if left := h.downAt.Add(keyHintHold).Sub(c.Now()); left <= 0 {
					h.shown = true
				} else {
					c.After(left)
				}
			}
		} else {
			if !h.shown && !blocked {
				a.openSettings(settingsKeys)
			}
			*h = keyHint{}
		}
	}
	if blocked {
		return
	}
	for _, k := range a.keyHintTriggers() {
		c.OnShortcut(k.mods, k.key, func() {
			if !h.downAt.IsZero() {
				return
			}
			h.downAt = c.Now()
			if c.ShortcutRepeated() { // held long enough to repeat, past keyHintHold
				h.downAt, h.shown = h.downAt.Add(-keyHintHold), true
				return
			}
			c.After(keyHintHold)
		})
	}
}

// keyBadgeLabel is keys as a badge names them, as "↑ / W".
func keyBadgeLabel(keys []keyCombo) string {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = strings.ReplaceAll(k.label(), " + ", "+")
	}
	return strings.Join(names, " / ")
}

// keyBadge puts the keys of act beside el while the hints show, none for
// an action without keys.
func (a *app) keyBadge(c *ui.Context, el ui.Element, act keyActionID) {
	if a.keyHint.shown {
		if keys := a.bound(act).combos; len(keys) > 0 {
			keyBadgeText(c, el, keyActions[act].id, keyBadgeLabel(keys))
		}
	}
}

// keyBadgeText puts a badge saying text on el's top right corner.
func keyBadgeText(c *ui.Context, el ui.Element, key, text string) {
	ui.Row(c.Key("keyhint:"+key)).AttachTo(el, ui.AnchorTopRight, ui.AnchorCenter).PassThrough().ZIndex(80).
		Height(18).PaddingX(6).Radius(5).AlignItems(ui.Center).
		Background(ui.RGBA(18, 20, 28, 0.9)).Border(1, vid.accent.Alpha(0.85)).Children(func() {
		ui.Text(c, tl(text)).FontSize(11).FontWeight(700).TextColor(white).SingleLine().PassThrough()
	})
}

// modeKeysName is 切换模式's keys as a badge names them.
var modeKeysName = onOff(runtime.GOOS == "darwin", "⌘1–⌘6", "Ctrl+1–6")

// keyHintLegend are the actions no control shows, which the card lists.
var keyHintLegend = []struct {
	id   keyActionID
	name string
}{
	{actPrev, "上一个"}, {actNext, "下一个"}, {actSeekBack, "快退"}, {actSeekForward, "快进"},
	{actVolumeUp, "音量 +"}, {actVolumeDown, "音量 -"}, {actSpeedDown, "减速"}, {actSpeedUp, "加速"},
}

// keyHintCard shows at the top of the window while the hints do: the keys
// no control shows, and 编辑快捷键.
func (a *app) keyHintCard(c *ui.Context) {
	if !a.keyHint.shown {
		return
	}
	ui.Row(c.Key("keyhint-card-wrap")).Absolute().Top(topBarHeight + 8).Left(0).Right(0).Justify(ui.Center).PassThrough().ZIndex(90).Children(func() {
		ui.Row(c.Key("keyhint-card")).Gap(10).Padding(8, 8, 8, 14).Radius(12).AlignItems(ui.Center).MaxWidth(820).Wrap().
			Background(ui.RGBA(18, 20, 28, 0.92)).Border(1, white.Alpha(0.14)).Shadow(0, 8, 24, -6, ui.RGBA(0, 0, 0, 0.45)).
			Role(ui.RoleStatus).Label(tl("快捷键提示")).Children(func() {
			ui.Text(c, tl("快捷键提示")).FontSize(12.5).FontWeight(700).TextColor(white).SingleLine()
			for _, l := range keyHintLegend {
				keys := a.bound(l.id).combos
				if len(keys) == 0 {
					continue
				}
				ui.Row(c.Key("keyhint-legend:" + keyActions[l.id].id)).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(l.name)).FontSize(11.5).TextColor(white.Alpha(0.7)).SingleLine()
					ui.Text(c, tl(keyBadgeLabel(keys))).FontSize(11.5).FontWeight(700).TextColor(white).SingleLine()
				})
			}
			ui.Text(c, tl("松开即收起")).FontSize(11.5).TextColor(white.Alpha(0.55)).SingleLine()
			if ui.Button(c.Key("keyhint-edit"), tl("编辑快捷键")).Clicked() {
				a.openSettings(settingsKeys)
			}
		})
	})
}
