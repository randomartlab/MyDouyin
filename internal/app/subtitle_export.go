package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"douyin/internal/aisub"
)

// subCue is one timed line of the subtitles the player on screen shows: a
// native track, a local .srt, or AI subtitles. Trans is its translation.
type subCue struct {
	Start, End  time.Duration
	Text, Trans string
}

// subLang is which text of each cue an export or a copy carries.
type subLang uint8

const (
	subLangOrig subLang = iota
	subLangTrans
	subLangBoth
)

var subLangLabels = [...]string{subLangOrig: "原文", subLangTrans: "译文", subLangBoth: "双语"}

// line is the cue's text in lang, or whichever text it has.
func (c subCue) line(lang subLang) string {
	orig, trans := strings.TrimSpace(c.Text), strings.TrimSpace(c.Trans)
	switch {
	case trans == "" || trans == orig:
		return orig
	case orig == "" || lang == subLangTrans:
		return trans
	case lang == subLangBoth:
		return orig + "\n" + trans
	}
	return orig
}

func hasTrans(cues []subCue) bool {
	for _, c := range cues {
		if strings.TrimSpace(c.Trans) != "" {
			return true
		}
	}
	return false
}

// formatSubs writes cues as SubRip ("srt"), WebVTT ("vtt") or plain text
// ("txt", each line after its [MM:SS] when stamps). Nil when no cue has text.
func formatSubs(cues []subCue, ext string, lang subLang, stamps bool) []byte {
	var b strings.Builder
	if ext == "vtt" {
		b.WriteString("WEBVTT\n\n")
	}
	n := 0
	for _, c := range cues {
		text := c.line(lang)
		if text == "" {
			continue
		}
		n++
		from, to := formatSRTTimestamp(c.Start), formatSRTTimestamp(max(c.End, c.Start))
		switch ext {
		case "srt":
			fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", n, from, to, text)
		case "vtt":
			fmt.Fprintf(&b, "%s --> %s\n%s\n\n", strings.Replace(from, ",", ".", 1), strings.Replace(to, ",", ".", 1), text)
		default:
			if stamps {
				fmt.Fprintf(&b, "[%s] ", clock(c.Start))
			}
			b.WriteString(text + "\n")
		}
	}
	if n == 0 {
		return nil
	}
	return []byte(b.String())
}

// writeNewFile writes data to dir/<name>.<ext>, or <name> (2).<ext> and on
// when that is taken: never over a file, never outside dir.
func writeNewFile(dir, name, ext string, data []byte) (string, error) {
	name = biliFileName(name, "subtitles")
	for i := 1; i <= 999; i++ {
		path := filepath.Join(dir, name+"."+ext)
		if i > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s (%d).%s", name, i, ext))
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fs.ErrExist
}

// saveSubs is 下载字幕: the cues as ext in the download folder.
func (a *app) saveSubs(title string, cues []subCue, ext string) {
	data := formatSubs(cues, ext, a.subPanel.lang, false)
	if data == nil {
		a.toast = "暂无可导出的字幕"
		return
	}
	dir, err := downloadsDir()
	path := ""
	if err == nil {
		path, err = writeNewFile(dir, title, ext, data)
	}
	if err != nil {
		a.toast = "保存字幕失败：" + err.Error()
		return
	}
	a.toast = "已保存字幕：" + path
}

// copySubs is 复制全文: the cues as text, with their times when stamps.
func (a *app) copySubs(cues []subCue, stamps bool) {
	data := formatSubs(cues, "txt", a.subPanel.lang, stamps)
	if data == nil {
		a.toast = "暂无可导出的字幕"
		return
	}
	if err := copyText(string(data)); err != nil {
		a.toast = "复制失败：" + err.Error()
		return
	}
	a.toast = "已复制字幕全文"
}

// aiSubCachePath is where AI subtitles of the stream key are kept as .srt
// (AI 字幕自动缓存), the original over its translation in each cue.
func aiSubCachePath(key string) string {
	dir, err := appUserCacheDir()
	if err != nil || key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	prefix := sanitizeLangCode(strings.ReplaceAll(key, ":", "-"))
	if len(prefix) > 48 {
		prefix = prefix[:48]
	}
	return filepath.Join(dir, "douyin", "aisub", fmt.Sprintf("%s-%x.srt", prefix, sum[:8]))
}

func fromAICues(in []aisub.Cue) []subCue {
	out := make([]subCue, len(in))
	for i, c := range in {
		out[i] = subCue{Start: c.Start, End: c.End, Text: strings.Join(strings.Fields(c.Text), " "), Trans: c.Translated}
	}
	return out
}

// aiSubsDone says AI subtitles of a video dur long are whole enough to keep:
// played to its end, with no stretch over 90s left without a line, as when
// a seek skipped it.
func aiSubsDone(cues []subCue, at, dur time.Duration) bool {
	if dur <= 0 || at < dur-3*time.Second || len(cues) == 0 {
		return false
	}
	const gap = 90 * time.Second
	last := time.Duration(0)
	for _, c := range cues {
		if c.Start-last > gap {
			return false
		}
		last = max(last, c.End)
	}
	return dur-last <= gap
}

// loadAISubCache reads the cues aiSubCachePath kept for key, nil if none.
func loadAISubCache(key string) []aisub.Cue {
	path := aiSubCachePath(key)
	raw, err := os.ReadFile(path)
	if path == "" || err != nil {
		return nil
	}
	var out []aisub.Cue
	for _, c := range parseWebVTTToSRT(raw) {
		text, trans, _ := strings.Cut(c.Text, "\n")
		out = append(out, aisub.Cue{Start: c.From, End: c.To, Text: text, Translated: trans})
	}
	return out
}

// cachedAISubs plays AI subtitles kept on disk as a session that is done.
type cachedAISubs struct{ store *aisub.CueStore }

func (s cachedAISubs) UpdatePlayhead(time.Duration, bool) {}
func (s cachedAISubs) Close()                             {}
func (s cachedAISubs) Cues() []aisub.Cue                  { return s.store.Cues() }
func (s cachedAISubs) Snapshot(at time.Duration) (aisub.Status, aisub.Cue, bool) {
	n, ahead := s.store.Stats()
	cue, ok := s.store.Active(at)
	return aisub.Status{Kind: aisub.StatusRunning, CueCount: n, AheadTo: ahead}, cue, ok
}
