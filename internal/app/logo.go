package app

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"math"

	"github.com/egoist/mygo/ui"
)

// logo.png is the app icon's rounded square alone, without the room Apple's
// grid leaves around it, drawn from resources/icon.svg at 128 pixels.
//
//go:embed logo.png
var logoPNG []byte

// logo is the app's icon, at the top left beside its name.
var logo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(logoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// hongguo_logo.png is the MyHongguo rounded-square badge at 128 pixels.
//
//go:embed hongguo_logo.png
var hongguoLogoPNG []byte

// hongguoLogo is the MyHongguo mode icon, shown in the top-left brand switcher
// and MyHongguo views.
var hongguoLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(hongguoLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// tiktok_logo.png is the MyTikTok rounded-square badge at 128 pixels, drawn
// from resources/tiktok-icon.svg.
//
//go:embed tiktok_logo.png
var tiktokLogoPNG []byte

// tiktokLogo is the MyTikTok mode icon, shown in the top-left brand switcher
// and brand menu.
var tiktokLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(tiktokLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// bili_logo.png is the MyBili rounded-square badge at 128 pixels, drawn from
// resources/bilibili-icon.svg.
//
//go:embed bili_logo.png
var biliLogoPNG []byte

// biliLogo is the MyBili mode icon, shown in the top-left brand switcher and
// brand menu.
var biliLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(biliLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// youtube_logo.png is the MyYouTube rounded-square badge at 128 pixels, drawn
// from resources/youtube-icon.svg.
//
//go:embed youtube_logo.png
var youtubeLogoPNG []byte

// youtubeLogo is the MyYouTube mode icon, shown in the top-left brand switcher
// and brand menu.
var youtubeLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(youtubeLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// renren_logo.png is the MyRenren rounded-square badge at 128 pixels, drawn
// from resources/renren-icon.svg.
//
//go:embed renren_logo.png
var renrenLogoPNG []byte

// renrenLogo is the MyRenren mode icon, shown in the top-left brand switcher
// and brand menu.
var renrenLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(renrenLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// tvbox_logo.png is the MyTV rounded-square badge at 128 pixels, drawn from
// resources/tvbox-icon.svg.
//
//go:embed tvbox_logo.png
var tvboxLogoPNG []byte

// tvboxLogo is the MyTV mode icon, shown in the top-left brand switcher and
// brand menu.
var tvboxLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(tvboxLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// fanqie_logo.png is the MyFanqie rounded-square badge at 128 pixels, drawn
// from resources/fanqie-icon.svg.
//
//go:embed fanqie_logo.png
var fanqieLogoPNG []byte

// fanqieLogo is the MyFanqie mode icon, shown in the top-left brand switcher
// and brand menu.
var fanqieLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(fanqieLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

//go:embed plat_huya.png
var platHuyaPNG []byte

//go:embed plat_douyu.png
var platDouyuPNG []byte

//go:embed plat_bili.png
var platBiliPNG []byte

//go:embed plat_douyin.png
var platDouyinPNG []byte

//go:embed plat_twitch.png
var platTwitchPNG []byte

var (
	platHuyaLogo   = mustDecodeBitmap(platHuyaPNG)
	platDouyuLogo  = mustDecodeBitmap(platDouyuPNG)
	platBiliLogo   = mustDecodeBitmap(platBiliPNG)
	platDouyinLogo = mustDecodeBitmap(platDouyinPNG)
	platTwitchLogo = mustDecodeBitmap(platTwitchPNG)
)

func mustDecodeBitmap(data []byte) *ui.Bitmap {
	b, err := ui.DecodeBitmap(data)
	if err != nil {
		panic(err)
	}
	return b
}

// liveLogoPNG is the 128x128 rounded-square MyLive badge generated in Go so no
// extra asset needs to be added under resources/.
var liveLogoPNG = buildLiveLogoPNG()

// liveLogo is the MyLive mode icon, shown in the top-left brand switcher,
// edge dock, and brand menu.
var liveLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(liveLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

func buildLiveLogoPNG() []byte {
	const size = 128
	const ss = 2 // 2x2 supersampling for crisp edges
	const radius = 29.0
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	sdfRoundRect := func(px, py, x0, y0, x1, y1, r float64) float64 {
		cx := (x0 + x1) * 0.5
		cy := (y0 + y1) * 0.5
		hx := (x1-x0)*0.5 - r
		hy := (y1-y0)*0.5 - r
		dx := math.Abs(px-cx) - hx
		dy := math.Abs(py-cy) - hy
		ox := math.Max(dx, 0)
		oy := math.Max(dy, 0)
		return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
	}

	smoothCov := func(dist, edge float64) float64 {
		if dist <= -edge {
			return 1
		}
		if dist >= edge {
			return 0
		}
		t := (edge - dist) / (2 * edge)
		return t * t * (3 - 2*t)
	}

	mix := func(a, b, t float64) float64 {
		return a*(1-t) + b*t
	}

	tiles := [4][4]float64{
		{32, 34, 61, 61},
		{67, 34, 96, 61},
		{32, 67, 61, 94},
		{67, 67, 96, 94},
	}

	samplePixel := func(px, py float64) (r, g, b, a float64) {
		dOuter := sdfRoundRect(px, py, 0, 0, size, size, radius)
		bgCov := smoothCov(dOuter, 0.6)
		if bgCov <= 0 {
			return 0, 0, 0, 0
		}

		// 1. Porcelain silver-white cushion matching resources/*-icon.svg:
		// #D7E0EC (0%) -> #F2F5FA (38%) -> #DCE4F0 (100%)
		vy := math.Max(0, math.Min(1, py/float64(size)))
		if vy < 0.38 {
			k := vy / 0.38
			r = mix(0xD7, 0xF2, k)
			g = mix(0xE0, 0xF5, k)
			b = mix(0xEC, 0xFA, k)
		} else {
			k := (vy - 0.38) / 0.62
			r = mix(0xF2, 0xDC, k)
			g = mix(0xF5, 0xE4, k)
			b = mix(0xFA, 0xF0, k)
		}

		// Subtle squircle rim highlight (#FFFFFF top-left -> #94A3B8 bottom-right)
		rimMask := smoothCov(dOuter, 0.6) - smoothCov(dOuter+1.8, 0.6)
		if rimMask > 0 {
			diag := math.Max(0, math.Min(1, (px*0.4+py*0.8)/float64(size*1.2)))
			rr := mix(255, 0x94, diag)
			rg := mix(255, 0xA3, diag)
			rb := mix(255, 0xB8, diag)
			ra := mix(0.92, 0.50, diag) * rimMask
			r = mix(r, rr, ra)
			g = mix(g, rg, ra)
			b = mix(b, rb, ra)
		}

		// 2. Soft drop shadow beneath the sculpted dark monitor card
		dShadow := sdfRoundRect(px, py-4.0, 20, 22, 108, 106, 20.0)
		if dShadow < 8.0 {
			sh := math.Max(0, 1.0-math.Max(0, dShadow+2.0)/10.0)
			sh = sh * sh * 0.24
			r = mix(r, 15, sh)
			g = mix(g, 23, sh)
			b = mix(b, 42, sh)
		}

		// 3. Sculpted obsidian broadcast monitor body (#222C42 -> #0D1220)
		dCard := sdfRoundRect(px, py, 20, 22, 108, 106, 20.0)
		cardCov := smoothCov(dCard, 0.55)
		if cardCov > 0 {
			ct := math.Max(0, math.Min(1, ((px-20)*0.35+(py-22)*0.85)/96.0))
			cr := mix(0x24, 0x0B, ct)
			cg := mix(0x30, 0x10, ct)
			cb := mix(0x48, 0x1D, ct)

			// Subtle emerald ambient bounce inside monitor
			eg := math.Max(0, 1.0-math.Hypot(px-46, py-48)/54.0)
			cr += eg * 8.0
			cg += eg * 32.0
			cb += eg * 24.0

			// 4. Four multi-stream panes inside the monitor
			for i, tl := range tiles {
				dt := sdfRoundRect(px, py, tl[0], tl[1], tl[2], tl[3], 6.0)
				tc := smoothCov(dt, 0.55)
				if tc <= 0 {
					continue
				}
				if i == 0 {
					// Primary active stream tile: vibrant emerald (#16C79A -> #059669) with white play glyph
					lt := math.Max(0, math.Min(1, (py-tl[1])/(tl[3]-tl[1])))
					tr := mix(0x18, 0x05, lt)
					tg := mix(0xCC, 0x98, lt)
					tb := mix(0x98, 0x6B, lt)

					// Crisp white play triangle centered at (46.5, 47.5)
					tx, ty := px-43.2, py-47.5
					if tx >= -0.4 && tx <= 8.8 {
						halfH := (8.8 - tx) * 0.62
						triDist := math.Max(-tx, math.Abs(ty)-halfH)
						triCov := smoothCov(triDist, 0.5)
						tr = mix(tr, 255, triCov)
						tg = mix(tg, 255, triCov)
						tb = mix(tb, 255, triCov)
					}
					cr = mix(cr, tr, tc)
					cg = mix(cg, tg, tc)
					cb = mix(cb, tb, tc)
				} else {
					// Sibling monitor panes: crisp cool-slate screen fill + subtle frosted border
					inner := smoothCov(dt+2.4, 0.55)
					border := tc - inner
					cr = mix(cr, 0x33, inner*0.55)
					cg = mix(cg, 0x41, inner*0.55)
					cb = mix(cb, 0x58, inner*0.55)
					cr = mix(cr, 0xE2, border*0.72)
					cg = mix(cg, 0xE8, border*0.72)
					cb = mix(cb, 0xF0, border*0.72)
				}
			}

			// Coral-red LIVE broadcast beacon on top-right tile
			dotDist := math.Hypot(px-89.0, py-41.0) - 4.8
			dotRing := smoothCov(dotDist-1.6, 0.5)
			if dotRing > 0 {
				cr = mix(cr, 0x11, dotRing*0.65)
				cg = mix(cg, 0x17, dotRing*0.65)
				cb = mix(cb, 0x26, dotRing*0.65)
			}
			dotCov := smoothCov(dotDist, 0.5)
			if dotCov > 0 {
				cr = mix(cr, 0xFF, dotCov)
				cg = mix(cg, 0x4D, dotCov)
				cb = mix(cb, 0x6A, dotCov)
			}

			r = mix(r, cr, cardCov)
			g = mix(g, cg, cardCov)
			b = mix(b, cb, cardCov)
		}

		return r, g, b, bgCov * 255.0
	}

	clamp := func(v float64) uint8 {
		return uint8(math.Max(0, math.Min(255, math.Round(v))))
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/float64(ss)
					py := float64(y) + (float64(sy)+0.5)/float64(ss)
					pr, pg, pb, pa := samplePixel(px, py)
					sr += pr * (pa / 255.0)
					sg += pg * (pa / 255.0)
					sb += pb * (pa / 255.0)
					sa += pa
				}
			}
			n := float64(ss * ss)
			avgA := sa / n
			if avgA <= 0.5 {
				continue
			}
			scale := n / (sa / 255.0)
			img.SetNRGBA(x, y, color.NRGBA{
				R: clamp(sr / (sa / 255.0)),
				G: clamp(sg / (sa / 255.0)),
				B: clamp(sb / (sa / 255.0)),
				A: clamp(avgA),
			})
			_ = scale
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// ximalaya_logo.png is the MyXimalaya rounded-square badge at 128 pixels, drawn
// from resources/ximalaya-icon.svg.
//
//go:embed ximalaya_logo.png
var ximalayaLogoPNG []byte

// ximalayaLogo is the MyXimalaya mode icon, shown in the top-left brand
// switcher, edge dock, and brand menu.
var ximalayaLogo = mustDecodeBitmap(ximalayaLogoPNG)
