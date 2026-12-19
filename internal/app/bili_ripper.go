package app

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/media"
)

// MyBili's 加速 (#453): a DASH video fetches each byte range over several
// connections and CDN hosts at once, and the next subsegments ahead
// (media.DASHAccel). Outside mainland China one connection to a B站 node
// gives a few Mbps, which 1080P+ outruns; several do not.

// biliAccelFile keeps 加速's switches and optional host measurements.
const biliAccelFile = "bili-accel.json"

type biliAccelPrefs struct {
	On      bool          `json:"on"`      // 多线程加速
	Mirrors bool          `json:"mirrors"` // 大陆 CDN 节点扩展
	CDN     *biliCDNCache `json:"cdn,omitempty"`
}

// All players share preferences on the UI thread.
type biliAccel struct {
	record     func([]media.DASHNodeStat)
	nextRecord time.Time
	handle     *media.DASHAccel // nil while off or between streams
	menuOpen   bool
}

// loadBiliAccelPrefs reads dir's bili-accel.json: 多线程加速 on and no
// extra nodes where there is none.
func loadBiliAccelPrefs(dir string) biliAccelPrefs {
	p := biliAccelPrefs{On: true}
	if dir == "" {
		return p
	}
	if b, err := os.ReadFile(filepath.Join(dir, biliAccelFile)); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

func saveBiliAccelPrefs(dir string, p biliAccelPrefs) error {
	if dir == "" {
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeFileAtomicSynced(filepath.Join(dir, biliAccelFile), b, 0o644)
}

func (a *app) biliAccelPrefs() biliAccelPrefs {
	if a.biliCDN.prefs == nil {
		p := loadBiliAccelPrefs(a.dir)
		a.biliCDN.prefs = &p
	}
	return *a.biliCDN.prefs
}

func (a *app) saveBiliAccel(p biliAccelPrefs) {
	a.biliCDN.prefs = &p
	if err := saveBiliAccelPrefs(a.dir, p); err != nil {
		log.Printf("bilibili: save %s: %v", biliAccelFile, err)
		a.toast = "无法保存 CDN 设置"
	}
}

func (x *biliAccel) stop() {
	if x.handle != nil {
		x.handle.Close()
		if x.record != nil {
			x.record(x.handle.Stats().Nodes)
		}
		x.handle, x.record = nil, nil
	}
}

// biliAccelStart gives bp a new accelerator for the stream about to open,
// on the UI thread, and returns what sets each DASH candidate up with it.
func (a *app) biliAccelStart(bp *biliPlayer) func(*media.DASHSource) {
	bp.accel.stop()
	p := a.biliAccelPrefs()
	if !p.On {
		return func(*media.DASHSource) {}
	}
	// Snapshot before handing the source builder to the opener goroutine.
	cfg := p.CDN.config(time.Now())
	h := media.NewDASHAccel(cfg)
	bp.accel.handle, bp.accel.record = h, a.recordBiliCDN
	bp.accel.nextRecord = time.Now().Add(10 * time.Second)
	return func(src *media.DASHSource) {
		src.Accel = h
		src.Video.URLs = biliRankURLs(src.Video.URLs, p.Mirrors, cfg)
		if src.Audio != nil {
			src.Audio.URLs = biliRankURLs(src.Audio.URLs, p.Mirrors, cfg)
		}
	}
}

// biliSetAccel saves 加速's switches and opens the video again where it is,
// so they take effect now.
func (a *app) biliSetAccel(bp *biliPlayer, p biliAccelPrefs) {
	a.saveBiliAccel(p)
	if bp.pb.DASH != nil && (bp.pl.vp != nil || bp.pl.live != nil) && !bp.loading {
		pos := bp.currentPos()
		bp.releasePlayer()
		a.biliLoadStream(bp, bp.currentCID(), pos)
	}
}

// biliMirrorHosts are B站's own upos mirrors, which serve any
// /upgcxcode/ file under the same signed query. 大陆 CDN 节点扩展 adds them
// after the hosts B站 gave; the accelerator measures each and sets aside
// one that refuses or lags.
var biliMirrorHosts = []string{
	"upos-sz-mirrorcos.bilivideo.com",
	"upos-sz-mirrorali.bilivideo.com",
	"upos-sz-mirrorhw.bilivideo.com",
	"upos-sz-mirror08c.bilivideo.com",
	"upos-sz-estgoss.bilivideo.com",
}

// biliOfficialHost is whether host is B站's own CDN, not a PCDN edge
// (mcdn, szbdyd) on someone's box.
func biliOfficialHost(host string) bool {
	return strings.HasSuffix(host, ".bilivideo.com") && !strings.Contains(host, "mcdn")
}

// biliMirrorURLs is a track's URLs with biliMirrorHosts added: B站's own
// hosts first as given, then the mirrors, then PCDN edges. URLs that are no
// official /upgcxcode/ stream come back as they are.
func biliMirrorURLs(urls []string) []string {
	var official, edge []string
	var tmpl *url.URL
	have := map[string]bool{}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			edge = append(edge, raw)
			continue
		}
		host := strings.ToLower(u.Hostname())
		have[host] = true
		if !biliOfficialHost(host) {
			edge = append(edge, raw)
			continue
		}
		official = append(official, raw)
		if tmpl == nil && strings.Contains(u.Path, "/upgcxcode/") {
			tmpl = u
		}
	}
	if tmpl == nil {
		return urls
	}
	out := official
	for _, h := range biliMirrorHosts {
		if !have[h] {
			m := *tmpl
			m.Host = h
			out = append(out, m.String())
		}
	}
	return append(out, edge...)
}

// biliAccelLines are 加速's live figures.
func biliAccelLines(st media.DASHAccelStats) []string {
	lines := []string{
		fmt.Sprintf("%d 条连接 · %d 个节点 · %.1f Mbps", st.Conns, len(st.Nodes), st.Mbps),
		fmt.Sprintf("已预取 %d 段", st.Prefetched),
	}
	for _, n := range st.Nodes {
		switch {
		case n.Cooling:
			lines = append(lines, n.Host+"  冷却中")
		case n.Mbps <= 0:
			lines = append(lines, n.Host+"  测速中")
		default:
			lines = append(lines, fmt.Sprintf("%s  %.1f Mbps", n.Host, n.Mbps))
		}
	}
	return lines
}

// biliAccelMenu is the bar's 加速: switch 多线程加速 and 大陆 CDN 节点扩展,
// and watch what the accelerator does while the menu is open.
func (a *app) biliAccelMenu(c *ui.Context, bp *biliPlayer) {
	x := &bp.accel
	p := a.biliAccelPrefs()
	btn := chip(c.Key("bili-accel"), "加速", p.On)
	if btn.Clicked() {
		x.menuOpen = !x.menuOpen
		if x.menuOpen {
			bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.subtitleOpen, bp.coinOpen = false, false, false, false, false, false
			bp.sponsor.menuOpen = false
		}
	}
	barMenu(c, "bili-accel-menu", btn, &x.menuOpen, 260, func() {
		row := func(key, label, hint string, on, disabled bool, set func(bool)) {
			ui.Column(c.Key(key+"-row")).Padding(2, 4, 6, 4).Gap(2).Children(func() {
				sw := toggleChip(c.Key(key), label, on)
				if disabled {
					sw.Disabled(true)
				} else if sw.Clicked() {
					set(!on)
				}
				ui.Text(c, tl(hint)).FontSize(11).TextColor(vid.faint).MaxLines(2).Margin(0, 6)
			})
		}
		row("bili-accel-on", "多线程加速", "多条连接、多个节点同时下载，海外播放不再卡顿", p.On, false, func(on bool) {
			p.On = on
			a.biliSetAccel(bp, p)
		})
		row("bili-accel-mirrors", "大陆 CDN 节点扩展", "加入 B 站官方镜像节点，冷门视频更快", p.Mirrors, !p.On, func(on bool) {
			p.Mirrors = on
			a.biliSetAccel(bp, p)
		})
		if !p.On {
			return
		}
		ui.Box(c).Height(1).Background(ui.RGBA(255, 255, 255, 0.1)).Margin(2, 6)
		ui.Column(c.Key("bili-accel-stats")).Padding(4, 10, 6, 10).Gap(3).Children(func() {
			if x.handle == nil {
				ui.Text(c, tl("开始播放后显示实时数据")).FontSize(11.5).TextColor(vid.faint)
				return
			}
			for i, line := range biliAccelLines(x.handle.Stats()) {
				ui.Text(c, tl(line)).FontSize(onOff[float32](i == 0, 12, 11.5)).FontWeight(onOff(i == 0, 600, 500)).
					TextColor(onOff(i == 0, vid.text, vid.faint)).SingleLine()
			}
			c.After(500 * time.Millisecond)
		})
	})
}
