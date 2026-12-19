package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

// Only hostnames and observations survive playback. Signed URLs and media
// headers belong to a single request and must never enter the preferences.
type biliCDNCache struct {
	Pinned string                   `json:"pinned,omitempty"`
	Nodes  map[string]biliCDNSample `json:"nodes"`
}

type biliCDNSample struct {
	Mbps      float64   `json:"mbps,omitempty"`
	LatencyMS int64     `json:"latencyMs,omitempty"`
	At        time.Time `json:"at"`
	Failed    bool      `json:"failed,omitempty"`
	Timeout   bool      `json:"timeout,omitempty"`
}

const biliCDNTTL = 48 * time.Hour

// Bilibili also uses this dedicated overseas mirror. Never substitute
// arbitrary third-party hosts into the signed sample URL.
func biliCDNHost(host string) bool {
	return host == "upos-hz-mirrorakam.akamaized.net" || (biliOfficialHost(host) && !strings.ContainsAny(host, "/:@?#%\\"))
}

func (c *biliCDNCache) config(now time.Time) media.DASHAccelConfig {
	cfg := media.DASHAccelConfig{Nodes: make(map[string]media.DASHNodeStat)}
	if c == nil {
		return cfg
	}
	for host, n := range c.Nodes {
		age := now.Sub(n.At)
		if !biliCDNHost(host) || age < 0 || age >= biliCDNTTL || (n.Failed && age >= 5*time.Minute) {
			continue
		}
		cfg.Nodes[host] = media.DASHNodeStat{Mbps: n.Mbps, Failed: n.Failed}
		if host == c.Pinned && !n.Failed && n.Mbps > 0 {
			cfg.Preferred = host
		}
	}
	return cfg
}

func biliCDNScore(host string, cfg media.DASHAccelConfig) float64 {
	n := cfg.Nodes[host]
	switch {
	case n.Failed:
		return -1
	case host != "" && host == cfg.Preferred:
		return math.Inf(1)
	default:
		return n.Mbps
	}
}

func biliRankURLs(urls []string, mirrors bool, cfg media.DASHAccelConfig) []string {
	if mirrors {
		urls = biliMirrorURLs(urls)
	}
	if len(cfg.Nodes) == 0 || len(urls) < 2 {
		return urls
	}
	scores := make(map[string]float64, len(urls))
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil {
			scores[raw] = biliCDNScore(strings.ToLower(u.Host), cfg)
		}
	}
	out := slices.Clone(urls)
	slices.SortStableFunc(out, func(a, b string) int { return cmp.Compare(scores[b], scores[a]) })
	return out
}

func (a *app) recordBiliCDN(stats []media.DASHNodeStat) {
	p := a.biliAccelPrefs()
	if p.CDN == nil {
		p.CDN = &biliCDNCache{}
	}
	nodes := p.CDN.Nodes
	if nodes == nil {
		nodes = make(map[string]biliCDNSample)
		p.CDN.Nodes = nodes
	}
	changed := false
	for _, n := range stats {
		old := nodes[n.Host]
		if !biliCDNHost(n.Host) || !n.Observed.After(a.biliCDN.cleared) || !n.Observed.After(old.At) {
			continue
		}
		nodes[n.Host] = biliCDNSample{Mbps: n.Mbps, LatencyMS: old.LatencyMS, At: n.Observed, Failed: n.Failed}
		changed = true
	}
	if changed {
		maps.DeleteFunc(nodes, func(host string, n biliCDNSample) bool { return host != p.CDN.Pinned && time.Since(n.At) > biliCDNTTL })
		a.saveBiliAccel(p)
	}
}

// Use a fresh public DASH sample even when Settings opens before playback.
// Reuse the same signed path on official mirrors, as biliMirrorURLs does.
func biliCDNTargets(ctx context.Context, svc bili.Service, hosts []string) (map[string]string, map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, biliRequestTimeout)
	defer cancel()
	const bvid = "BV1GJ411x7h7"
	detail, err := svc.VideoDetail(ctx, bvid)
	if err != nil {
		return nil, nil
	}
	pb, err := svc.PlayURL(ctx, bvid, detail.Video.CID, 32)
	if err != nil || pb.DASH == nil {
		return nil, nil
	}
	targets := map[string]string{}
	var template *url.URL
	for _, raw := range pb.DASH.Video.URLs {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || !biliCDNHost(u.Host) || !strings.Contains(u.Path, "/upgcxcode/") {
			continue
		}
		u.Scheme = "https"
		targets[u.Host] = u.String()
		if template == nil {
			template = u
		}
	}
	if template != nil {
		for _, host := range hosts {
			if _, ok := targets[host]; ok || !biliCDNHost(host) {
				continue
			}
			m := *template
			m.Host = host
			targets[host] = m.String()
		}
	}
	return targets, pb.MediaHeaders
}

const biliCDNBytes = 32 << 10

func biliCDNProbe(ctx context.Context, client *http.Client, raw string, headers map[string]string) (result biliCDNSample) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result.Failed = true
	defer func() { result.At = time.Now(); result.Timeout = ctx.Err() == context.DeadlineExceeded }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", biliCDNBytes-1))
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	result.LatencyMS = max(1, time.Since(start).Milliseconds())
	if resp.StatusCode != http.StatusPartialContent || !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes 0-%d/", biliCDNBytes-1)) {
		return
	}
	if _, err = io.CopyN(io.Discard, resp.Body, biliCDNBytes); err != nil {
		return
	}
	result.Mbps = float64(biliCDNBytes) * 8 / 1e6 / time.Since(start).Seconds()
	result.Failed = false
	return
}

// One blocking request per iteration. Publish a complete replacement only
// after all nodes finish, so cancelling preserves the previous preference.
func biliCDNTest(ctx context.Context, client *http.Client, targets, headers map[string]string, progress func(int, string, biliCDNSample)) *biliCDNCache {
	c := &biliCDNCache{Nodes: make(map[string]biliCDNSample)}
	for i, host := range slices.Sorted(maps.Keys(targets)) {
		if ctx.Err() != nil {
			return nil
		}
		progress(i+1, host, biliCDNSample{})
		n := biliCDNProbe(ctx, client, targets[host], headers)
		if ctx.Err() != nil {
			return nil
		}
		c.Nodes[host] = n
		progress(i+1, host, n)
	}
	return c
}
