package app

import (
	"fmt"
	"testing"
	"time"
)

// A tall window at 100% 显示区域 used to stop at 24 lanes, about half of a
// 1600-high layer with 21 px comments (#751). The comments now reach as far
// down as the area set, for scrolling, top-pinned and bottom-pinned alike.
func TestDanmakuAreaFillsTallLayer(t *testing.T) {
	t.Parallel()
	const w, h = 2560, 1600
	crowd := func(mode uint8) []dmBullet {
		var list []dmBullet
		for i := range 200 {
			list = append(list, dmBullet{At: time.Second, Text: fmt.Sprintf("弹幕%03d", i), Mode: mode, Seq: uint64(i + 1)})
		}
		return list
	}
	for _, area := range []float32{0.25, 0.5, 0.75, 1} {
		a := &app{dmMergeOff: true, dmStyle: danmakuStyle{Area: area, Size: 21}}
		laneH := float32(a.dmLaneHeight())
		reach := area * h
		for _, mode := range []uint8{dmModeScroll, dmModeTop, dmModeBottom} {
			flying, _ := flyDanmakuBullets(a, &dmField{}, crowd(mode), 1500*time.Millisecond, w, h, dmPointer{})
			top, bottom := float32(h), float32(0)
			ys := map[float32]bool{}
			for _, fl := range flying {
				top, bottom = min(top, fl.y), max(bottom, fl.y+laneH)
				ys[fl.y] = true
			}
			if len(ys) != len(flying) {
				t.Fatalf("area %.2f mode %d: %d comments share %d rows", area, mode, len(flying), len(ys))
			}
			covered := bottom - top
			if covered < reach-2*laneH || covered > reach {
				t.Fatalf("area %.2f mode %d: comments cover %.0f of %.0f px (rows %.0f–%.0f)", area, mode, covered, reach, top, bottom)
			}
			if mode == dmModeBottom && bottom < h-laneH {
				t.Fatalf("area %.2f: bottom-pinned comments end at %.0f, not at the foot of %d", area, bottom, h)
			}
		}
	}
}
