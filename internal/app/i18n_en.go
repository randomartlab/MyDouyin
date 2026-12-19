package app

import "fmt"

// enText is the English of what the window shows (#228), by its Chinese.
// A line with verbs is a template: tl fills in the values it finds there.
// Entries are split by domain across i18n_en_*.go so parallel work on
// different modes does not collide on a single file.
// go test -run TestEnglishHasEveryString lists the strings it lacks.
var enText = mergeEnText(
	enTextCore,
	enTextDouyin,
	enTextBili,
	enTextBiliCDN,
	enTextHongguo,
	enTextFanqie,
	enTextLive,
	enTextTVBox,
	enTextYouTube,
	enTextRenren,
	enTextSettings,
	enTextMedia,
)

func mergeEnText(tables ...map[string]string) map[string]string {
	total := 0
	for _, t := range tables {
		total += len(t)
	}
	out := make(map[string]string, total)
	for _, t := range tables {
		for k, v := range t {
			if prev, dup := out[k]; dup {
				panic(fmt.Sprintf("i18n duplicate enText key %q (%q vs %q)", k, prev, v))
			}
			out[k] = v
		}
	}
	return out
}
