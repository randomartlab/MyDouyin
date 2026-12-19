package hg

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

const expirySafetyMargin = 30 * time.Second

// IsSupportedCodec reports whether the system players can decode codec.
// bytevc2 is ByteDance's own VVC-family codec, which neither AVPlayer nor
// Media Foundation decodes; an empty or unknown codec is assumed playable.
func IsSupportedCodec(codec string) bool {
	return !isByteVC2Codec(codec)
}

func isByteVC2Codec(codec string) bool {
	c := strings.NewReplacer(".", "", "-", "", "_", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(codec)))
	switch c {
	case "bytevc2", "vvc", "vvc1", "vvi1", "h266":
		return true
	}
	return false
}

// HasDecodableStream reports whether pb has at least one stream with an
// address and a codec the built-in system players can decode.
func HasDecodableStream(pb Playback) bool {
	for _, s := range pb.Streams {
		if strings.TrimSpace(s.URL) == "" && strings.TrimSpace(s.BackupURL) == "" {
			continue
		}
		if IsSupportedCodec(s.Codec) {
			return true
		}
	}
	return false
}

// UnsupportedCodec returns the first undecodable codec name (for example
// "bytevc2") when pb has usable stream addresses but none in a codec the
// built-in system players decode; otherwise "".
func UnsupportedCodec(pb Playback) string {
	var first string
	for _, s := range pb.Streams {
		if strings.TrimSpace(s.URL) == "" && strings.TrimSpace(s.BackupURL) == "" {
			continue
		}
		if IsSupportedCodec(s.Codec) {
			return ""
		}
		if first == "" {
			first = strings.TrimSpace(s.Codec)
		}
	}
	return first
}

// PlayableStreams is the streams with an address and a decodable codec. When
// every stream with an address is undecodable they are all returned, so the
// caller fails on the codec rather than on an empty playback.
func PlayableStreams(pb Playback) []Stream {
	var usable, decodable []Stream
	for _, s := range pb.Streams {
		if strings.TrimSpace(s.URL) == "" && strings.TrimSpace(s.BackupURL) == "" {
			continue
		}
		usable = append(usable, s)
		if IsSupportedCodec(s.Codec) {
			decodable = append(decodable, s)
		}
	}
	if len(decodable) > 0 {
		return decodable
	}
	return usable
}

// PreferredDefinition applies a saved resolution within the preferred codec.
// A manual player choice goes straight to OrderedStreams instead.
func PreferredDefinition(pb Playback, limit int, legacyHEVC bool) string {
	if limit == 0 && !legacyHEVC {
		return ""
	}
	streams := OrderedStreams(pb, "", true)
	if len(streams) == 0 {
		return ""
	}
	avc := isH264Codec(streams[0].Codec)
	if limit == 0 {
		if avc {
			return ""
		}
		// Leave headroom for HEVC on pre-N TVs (#734, #735).
		limit = 540
	}
	var best int
	var definition string
	for _, s := range streams {
		if isH264Codec(s.Codec) != avc {
			break
		}
		name := strings.TrimSpace(s.Definition)
		if name == "" {
			name = strings.TrimSpace(s.Quality)
		}
		resolution := leadingDigits(name)
		if resolution == 0 {
			resolution = min(s.Width, s.Height)
		}
		if name == "" || resolution <= 0 {
			continue
		}
		// Prefer the highest at or below the limit, otherwise the smallest above it.
		if best == 0 || (best > limit && resolution < best) || (resolution <= limit && resolution > best) {
			best, definition = resolution, name
		}
	}
	return definition
}

// OrderedStreams returns playable streams in preference order: the quality
// match (if any) first, then the rest highest quality first with H.264
// preferred when preferH264 is set. Each entry preserves its own mirror URLs
// and byte ranges so split-track DASH failover never mixes renditions.
func OrderedStreams(pb Playback, preferredQuality string, preferH264 bool) []Stream {
	usable := PlayableStreams(pb)
	if len(usable) == 0 {
		return nil
	}

	want := normalizeQuality(preferredQuality)

	sortDesc := func(list []Stream) []Stream {
		cp := append([]Stream(nil), list...)
		sort.SliceStable(cp, func(i, j int) bool {
			hi, hj := streamHeightRank(cp[i]), streamHeightRank(cp[j])
			if hi != hj {
				return hi > hj
			}
			if cp[i].Bitrate != cp[j].Bitrate {
				return cp[i].Bitrate > cp[j].Bitrate
			}
			return !cp[i].Dash && cp[j].Dash
		})
		return cp
	}

	pickBest := func(list []Stream) Stream {
		if preferH264 {
			var h264 []Stream
			for _, s := range list {
				if isH264Codec(s.Codec) {
					h264 = append(h264, s)
				}
			}
			if len(h264) > 0 {
				return sortDesc(h264)[0]
			}
		}
		return sortDesc(list)[0]
	}

	var chosen Stream
	if want != "" {
		var matched []Stream
		for _, s := range usable {
			if matchesQuality(s, want) {
				matched = append(matched, s)
			}
		}
		if len(matched) > 0 {
			chosen = pickBest(matched)
		}
	}
	if chosen.URL == "" && chosen.BackupURL == "" {
		chosen = pickBest(usable)
	}

	ordered := sortDesc(usable)
	if preferH264 {
		sort.SliceStable(ordered, func(i, j int) bool {
			hi, hj := isH264Codec(ordered[i].Codec), isH264Codec(ordered[j].Codec)
			if hi != hj {
				return hi
			}
			return false
		})
	}

	out := make([]Stream, 0, len(ordered))
	out = append(out, chosen)
	chosenSkipped := false
	for _, s := range ordered {
		if !chosenSkipped && s == chosen {
			chosenSkipped = true
			continue
		}
		out = append(out, s)
	}
	return out
}

func SelectStream(pb Playback, preferredQuality string, preferH264 bool) (chosen Stream, candidates []string) {
	ordered := OrderedStreams(pb, preferredQuality, preferH264)
	if len(ordered) == 0 {
		return Stream{}, nil
	}
	chosen = ordered[0]

	seen := make(map[string]struct{}, len(ordered)*2)
	addURL := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		if _, ok := seen[u]; ok {
			return
		}
		seen[u] = struct{}{}
		candidates = append(candidates, u)
	}

	for _, s := range ordered {
		addURL(s.URL)
		addURL(s.BackupURL)
	}

	return chosen, candidates
}

func IsExpired(pb Playback, now time.Time) bool {
	return !pb.ExpiresAt.IsZero() && now.After(pb.ExpiresAt.Add(-expirySafetyMargin))
}

func DecodeKeyHex(hexKey string) ([]byte, error) {
	trimmed := strings.TrimSpace(hexKey)
	if trimmed == "" {
		return nil, fmt.Errorf("hg: empty content key")
	}
	key, err := hex.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("hg: invalid content key hex: %w", err)
	}
	if len(key) != 16 {
		return nil, fmt.Errorf("hg: content key must be 16 bytes, got %d", len(key))
	}
	return key, nil
}

func normalizeQuality(q string) string {
	s := strings.ToLower(strings.TrimSpace(q))
	switch s {
	case "", "智能", "auto", "best":
		return ""
	default:
		return s
	}
}

func matchesQuality(s Stream, want string) bool {
	if strings.EqualFold(strings.TrimSpace(s.Definition), want) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(s.Quality), want) {
		return true
	}
	wantDigits := leadingDigits(want)
	if wantDigits > 0 && leadingDigits(strings.ToLower(strings.TrimSpace(s.Definition))) == wantDigits {
		return true
	}
	return false
}

func isH264Codec(codec string) bool {
	c := strings.ToLower(strings.TrimSpace(codec))
	c = strings.NewReplacer(".", "", "-", "", "_", "", " ", "").Replace(c)
	return strings.Contains(c, "h264") || strings.Contains(c, "avc")
}

func streamHeightRank(s Stream) int {
	if s.Height > 0 {
		return s.Height
	}
	if digits := leadingDigits(strings.TrimSpace(s.Definition)); digits > 0 {
		return digits
	}
	return s.Width
}

func leadingDigits(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}
