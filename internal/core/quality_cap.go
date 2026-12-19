package core

import (
	"regexp"
	"strconv"
	"strings"
)

var qualityLines = regexp.MustCompile(`(?i)(\d{3,4})\s*p`)

// qualityHeight is the lines a quality's label or ID names: "1080P 高清"
// 1080, "720p60" 720, "4K" 2160; 0 when it names none (原画, 蓝光).
func qualityHeight(q Quality) int {
	for _, s := range []string{q.Label, q.ID} {
		if m := qualityLines.FindStringSubmatch(s); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
		switch u := strings.ToUpper(s); {
		case strings.Contains(u, "8K"):
			return 4320
		case strings.Contains(u, "4K"):
			return 2160
		case strings.Contains(u, "2K"):
			return 1440
		}
	}
	return 0
}

// cappedQuality is the ID of the finest of qs within maxHeight lines, to
// play instead of the active one above it; "" when the active one is within
// it, maxHeight is 0, or the heights cannot be read. With none within it,
// the lowest goes.
func cappedQuality(qs []Quality, maxHeight int) string {
	if maxHeight <= 0 {
		return ""
	}
	active := -1
	for i, q := range qs {
		if q.Active {
			active = i
		}
	}
	if active < 0 {
		return ""
	}
	if h := qualityHeight(qs[active]); h == 0 || h <= maxHeight {
		return ""
	}
	best, bestH, low, lowH := "", 0, "", 0
	for _, q := range qs {
		h := qualityHeight(q)
		if h == 0 {
			continue
		}
		if h <= maxHeight && h > bestH {
			best, bestH = q.ID, h
		}
		if low == "" || h < lowH {
			low, lowH = q.ID, h
		}
	}
	if best != "" {
		return best
	}
	return low
}
