package app

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type biliCDNSettings struct {
	prefs   *biliAccelPrefs
	cleared time.Time
	open    bool
	cancel  context.CancelFunc
	status  string
	current string
	results map[string]biliCDNSample
	recent  map[string]time.Time
}

// Keep untested backup hosts visible without retaining signed URLs.
func (x *biliCDNSettings) remember(urls []string) {
	if x.recent == nil {
		x.recent = make(map[string]time.Time)
	}
	now := time.Now()
	maps.DeleteFunc(x.recent, func(_ string, at time.Time) bool { return now.Sub(at) >= biliCDNTTL })
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil && biliCDNHost(strings.ToLower(u.Host)) {
			x.recent[strings.ToLower(u.Host)] = now
		}
	}
}

func (a *app) startBiliCDNTest(hosts []string) {
	x := &a.biliCDN
	if x.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	x.status = "正在获取测速地址…"
	x.results = make(map[string]biliCDNSample)
	svc := a.ensureBili().svc
	go func() {
		targets, headers := biliCDNTargets(ctx, svc, hosts)
		client := cmp.Or(svc.MediaClient(), http.DefaultClient)
		cache := biliCDNTest(ctx, client, targets, headers, func(i int, host string, n biliCDNSample) {
			a.post(func() {
				x.status = fmt.Sprintf("正在测速 %d/%d…", i, len(targets))
				x.current = host
				x.results[host] = n
			})
		})
		a.post(func() {
			defer cancel()
			x.cancel, x.current, x.results = nil, "", nil
			switch {
			case ctx.Err() != nil:
				x.status = "已取消测速"
			case len(targets) == 0:
				x.status = "无法获取测速地址，请稍后重试"
			default:
				p := a.biliAccelPrefs()
				p.CDN = cache
				a.saveBiliAccel(p)
				x.status = "没有可用节点"
				for _, n := range cache.Nodes {
					if !n.Failed {
						x.status = "测速完成"
						break
					}
				}
			}
		})
	}()
}

func biliCDNLabel(n biliCDNSample, now time.Time) string {
	switch {
	case n.At.IsZero():
		return "未测速"
	case now.Sub(n.At) >= biliCDNTTL:
		return "测速记录已过期"
	case n.Timeout:
		return "测速超时"
	case n.Failed:
		return "节点不可用"
	case n.LatencyMS > 0:
		return fmt.Sprintf("%.2f Mbps · %d ms", n.Mbps, n.LatencyMS)
	default:
		return fmt.Sprintf("%.2f Mbps", n.Mbps)
	}
}

func (a *app) biliCDNSection(s *settingsUI) {
	x, c := &a.biliCDN, s.c
	s.disclosure("bili-cdn", "CDN 节点测速与优选", "逐条测试，每个节点最多 32 KiB。加速时优先使用可用节点，记录有效期为 48 小时。", "", false, &x.open, func() {
		p := a.biliAccelPrefs()
		now := time.Now()
		cfg := p.CDN.config(now)
		nodes := make(map[string]biliCDNSample)
		for _, host := range biliMirrorHosts {
			nodes[host] = biliCDNSample{}
		}
		for host, at := range x.recent {
			if now.Sub(at) < biliCDNTTL {
				nodes[host] = biliCDNSample{}
			}
		}
		if p.CDN != nil {
			maps.Copy(nodes, p.CDN.Nodes)
		}
		maps.Copy(nodes, x.results)
		hosts := slices.Sorted(maps.Keys(nodes))
		slices.SortStableFunc(hosts, func(a, b string) int { return cmp.Compare(biliCDNScore(b, cfg), biliCDNScore(a, cfg)) })
		running := x.cancel != nil
		mode := "自动优选"
		if cfg.Preferred != "" {
			mode = "手动优选"
		}
		s.row(mode, x.status, func() {
			if running {
				if ui.Button(c.Key("cdn-cancel"), tl("取消测速")).Clicked() {
					x.cancel()
				}
			} else if ui.Button(c.Key("cdn-start"), tl("逐条测速并优选")).Clicked() {
				a.startBiliCDNTest(hosts)
			}
		})
		if !running && p.CDN != nil {
			s.row("测速记录", "镜像扩展关闭时，仅使用视频自带的节点。", func() {
				if p.CDN.Pinned != "" && ui.Button(c.Key("cdn-auto"), tl("自动优选")).Clicked() {
					p.CDN.Pinned = ""
					a.saveBiliAccel(p)
				}
				if ui.Button(c.Key("cdn-clear"), tl("清除测速记录")).Clicked() {
					x.cleared = time.Now()
					x.status = ""
					p.CDN = nil
					a.saveBiliAccel(p)
				}
			})
		}
		for i, host := range hosts {
			n := nodes[host]
			label := biliCDNLabel(n, now)
			if x.current == host && n.At.IsZero() {
				label = "测速中"
			}
			s.row(host, label, func() {
				if running || p.CDN == nil || biliCDNScore(host, cfg) <= 0 {
					return
				}
				if i == 0 {
					ui.Text(c, tl("首选节点")).TextColor(pal.muted).FontSize(12)
				}
				if host != cfg.Preferred && ui.Button(c.Key("cdn-pin-"+host), tl("设为首选")).Clicked() {
					p.CDN.Pinned = host
					a.saveBiliAccel(p)
				}
			})
		}
	})
}
