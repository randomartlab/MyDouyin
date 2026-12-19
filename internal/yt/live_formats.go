package yt

import "strings"

// LiveNativeFormats is the codec set supported by the native live bridge.
// Keep the quality menu and the tracks handed to the player in agreement.
func LiveNativeFormats(formats []Format) []Format {
	var out []Format
	for _, f := range formats {
		codec := strings.ToLower(f.Codecs)
		if f.Itag > 0 && (f.IsVideo && strings.HasPrefix(codec, "avc1") || f.IsAudio && strings.HasPrefix(codec, "mp4a")) {
			out = append(out, f)
		}
	}
	return out
}
