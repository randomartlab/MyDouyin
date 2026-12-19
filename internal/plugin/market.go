package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// DefaultMarketURL is the official MyDouyin Plugin Market index on R2 CDN.
	DefaultMarketURL = "https://dl.imclawd.tech/mydouyin/plugins/index.json"
	// GitHubMarketURL is the official GitHub plugin repository index fallback.
	GitHubMarketURL = "https://raw.githubusercontent.com/margbug01/mydouyin-plugins/main/index.json"

	maxMarketIndexBytes = 2 << 20 // 2 MiB
	marketFetchTimeout  = 15 * time.Second
)

// MarketItem describes one plugin card in the Plugin Market catalog.
type MarketItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Label         string   `json:"label"`
	LabelEn       string   `json:"labelEn,omitempty"`
	Version       string   `json:"version"`
	Author        string   `json:"author,omitempty"`
	Description   string   `json:"description"`
	DescriptionEn string   `json:"descriptionEn,omitempty"`
	Group         string   `json:"group,omitempty"`
	AccentColor   string   `json:"accentColor,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	TagsEn        []string `json:"tagsEn,omitempty"`
	IconURL       string   `json:"iconUrl,omitempty"`
	DownloadURL   string   `json:"downloadUrl"`
	SHA256        string   `json:"sha256,omitempty"`
	Official      bool     `json:"official,omitempty"`
	IconPNG       []byte   `json:"-"`
}

// MarketIndex is the JSON payload served by a Plugin Market subscription URL.
type MarketIndex struct {
	UpdatedAt string       `json:"updatedAt,omitempty"`
	Plugins   []MarketItem `json:"plugins"`
}

// SeedMarketItems returns the built-in official catalog cards so the Plugin
// Market renders immediately even when offline or before R2 index deployment.
func SeedMarketItems() []MarketItem {
	var dpPNG []byte
	var dpCaps []string
	dpVer := "0.1.0"
	if sub, err := fs.Sub(builtinFS, "builtin/dongpian"); err == nil {
		if m, merr := readManifestFromFS(sub, true, ""); merr == nil {
			dpPNG = m.PNGBytes
			dpCaps = slices.Clone(m.Capabilities)
			if strings.TrimSpace(m.Version) != "" {
				dpVer = strings.TrimSpace(m.Version)
			}
		}
	}
	var radioPNG []byte
	var radioCaps []string
	radioVer := "0.1.0"
	if sub, err := fs.Sub(builtinFS, "builtin/radio"); err == nil {
		if m, merr := readManifestFromFS(sub, true, ""); merr == nil {
			radioPNG = m.PNGBytes
			radioCaps = slices.Clone(m.Capabilities)
			if strings.TrimSpace(m.Version) != "" {
				radioVer = strings.TrimSpace(m.Version)
			}
		}
	}
	var cctvPNG []byte
	var cctvCaps []string
	cctvVer := "0.1.0"
	if sub, err := fs.Sub(builtinFS, "builtin/cctv"); err == nil {
		if m, merr := readManifestFromFS(sub, true, ""); merr == nil {
			cctvPNG = m.PNGBytes
			cctvCaps = slices.Clone(m.Capabilities)
			if strings.TrimSpace(m.Version) != "" {
				cctvVer = strings.TrimSpace(m.Version)
			}
		}
	}
	var xhsPNG []byte
	var xhsCaps []string
	xhsVer := "0.1.0"
	if sub, err := fs.Sub(builtinFS, "builtin/xhs"); err == nil {
		if m, merr := readManifestFromFS(sub, true, ""); merr == nil {
			xhsPNG = m.PNGBytes
			xhsCaps = slices.Clone(m.Capabilities)
			if strings.TrimSpace(m.Version) != "" {
				xhsVer = strings.TrimSpace(m.Version)
			}
		}
	}
	var wxrPNG []byte
	var wxrCaps []string
	wxrVer := "0.1.0"
	if sub, err := fs.Sub(builtinFS, "builtin/weread"); err == nil {
		if m, merr := readManifestFromFS(sub, true, ""); merr == nil {
			wxrPNG = m.PNGBytes
			wxrCaps = slices.Clone(m.Capabilities)
			if strings.TrimSpace(m.Version) != "" {
				wxrVer = strings.TrimSpace(m.Version)
			}
		}
	}
	return []MarketItem{
		{
			ID:            "dongpian",
			Name:          "MyDongpian",
			Label:         "懂片帝",
			LabelEn:       "Dongpian",
			Version:       dpVer,
			Author:        "MyDouyin Official",
			Description:   "聚合电影、剧集、动漫、综艺、竖屏短剧与追剧周表，支持自然语言 AI 剧情找片与多线路弹幕播放",
			DescriptionEn: "Movies, series, anime, variety, vertical short dramas, release schedule, streaming AI plot finder, and multi-line danmaku",
			Group:         GroupVODDrama,
			AccentColor:   "#6366F1",
			Capabilities:  dpCaps,
			Tags:          []string{"官方精选", "AI 找片", "竖屏短剧", "追剧周表", "弹幕"},
			TagsEn:        []string{"Official", "AI Finder", "Short Dramas", "Schedule", "Danmaku"},
			DownloadURL:   "https://dl.imclawd.tech/mydouyin/plugins/dongpian.mdp",
			Official:      true,
			IconPNG:       dpPNG,
		},
		{
			ID:            "radio",
			Name:          "MyRadio",
			Label:         "网络电台",
			LabelEn:       "Radio",
			Version:       radioVer,
			Author:        "MyDouyin Official",
			Description:   "聚合全球网络电台与直播广播（Radio Browser），支持华语电台、音乐流派、新闻资讯与全球广播按地区筛选收听",
			DescriptionEn: "Global live internet radio directory powered by Radio Browser with Chinese, music, news, and country channels",
			Group:         GroupReadListen,
			AccentColor:   "#0EA5E9",
			Capabilities:  radioCaps,
			Tags:          []string{"官方精选", "网络电台", "全球广播", "音乐电台", "直播音频"},
			TagsEn:        []string{"Official", "Internet Radio", "Global FM", "Music", "Live Audio"},
			DownloadURL:   "https://raw.githubusercontent.com/margbug01/mydouyin-plugins/main/dist/radio-" + radioVer + ".mdp",
			Official:      true,
			IconPNG:       radioPNG,
		},
		{
			ID:            "cctv",
			Name:          "MyCCTV",
			Label:         "央视直播",
			LabelEn:       "CCTV Live",
			Version:       cctvVer,
			Author:        "MyDouyin Official",
			Description:   "21 路央视官方电视直播（CCTV-1 至 CCTV-17、中文国际欧美版与 CCTV-4K），含 EPG 节目单、正在播出提示、多云 CDN 多线路多码率切换与纯伴音线路",
			DescriptionEn: "21 official CCTV live TV channels with EPG program guide, multi-CDN redundant lines, bitrate variants, and audio-only companion streams",
			Group:         GroupLiveHub,
			AccentColor:   "#C8281E",
			Capabilities:  cctvCaps,
			Tags:          []string{"官方精选", "电视直播", "央视", "EPG 节目单", "高清直播"},
			TagsEn:        []string{"Official", "Live TV", "CCTV", "EPG Guide", "HD Streams"},
			DownloadURL:   "https://raw.githubusercontent.com/margbug01/mydouyin-plugins/main/dist/cctv-" + cctvVer + ".mdp",
			Official:      true,
			IconPNG:       cctvPNG,
		},
		{
			ID:            "xhs",
			Name:          "MyXHS",
			Label:         "小红书",
			LabelEn:       "Xiaohongshu",
			Version:       xhsVer,
			Author:        "MyDouyin Official",
			Description:   "小红书图文与视频笔记：推荐/频道信息流、综合与视频搜索、图文图集浏览、视频多码率播放，支持扫码登录与 Cookie 导入",
			DescriptionEn: "Xiaohongshu (RED) image-and-video notes: recommended feed and category channels, search with sort and type filters, gallery reader, multi-bitrate playback, QR login and cookie import",
			Group:         GroupVideoCommunity,
			AccentColor:   "#FF2442",
			Capabilities:  xhsCaps,
			Tags:          []string{"官方精选", "小红书", "图文笔记", "视频笔记", "扫码登录"},
			TagsEn:        []string{"Official", "Xiaohongshu", "RED Notes", "Video Notes", "QR Login"},
			DownloadURL:   "https://raw.githubusercontent.com/margbug01/mydouyin-plugins/main/dist/xhs-" + xhsVer + ".mdp",
			Official:      true,
			IconPNG:       xhsPNG,
		},
		{
			ID:            "weread",
			Name:          "MyWXRead",
			Label:         "微信读书",
			LabelEn:       "WeRead",
			Version:       wxrVer,
			Author:        "MyDouyin Official",
			Description:   "微信读书：微信扫码登录，书架与阅读进度和网页/App 同步，榜单分类与搜索，EPUB/TXT 正文与插图，付费章试读，书评",
			DescriptionEn: "WeChat Read: WeChat QR sign-in, shelf and reading progress synced with the web and app, rankings, categories and search, EPUB/TXT chapters with pictures, paid-chapter previews, book reviews",
			Group:         GroupReadListen,
			AccentColor:   "#1B6FF2",
			Capabilities:  wxrCaps,
			Tags:          []string{"官方精选", "微信读书", "电子书", "进度同步", "扫码登录", "书评"},
			TagsEn:        []string{"Official", "WeRead", "Ebooks", "Progress Sync", "QR Login", "Reviews"},
			DownloadURL:   "https://raw.githubusercontent.com/margbug01/mydouyin-plugins/main/dist/weread-" + wxrVer + ".mdp",
			Official:      true,
			IconPNG:       wxrPNG,
		},
	}
}

// NewMarketHTTPClient builds an HTTP client for market index and bundle pulls,
// honoring optional proxyURL for non-loopback targets.
func NewMarketHTTPClient(proxyURL string) *http.Client {
	trimmed := strings.TrimSpace(proxyURL)
	var parsed *url.URL
	if trimmed != "" {
		if !strings.Contains(trimmed, "://") {
			trimmed = "http://" + trimmed
		}
		parsed, _ = url.Parse(trimmed)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil || isLoopbackHost(req.URL.Hostname()) {
			return nil, nil
		}
		if parsed != nil {
			return parsed, nil
		}
		return http.ProxyFromEnvironment(req)
	}
	return &http.Client{
		Transport: tr,
		Timeout:   marketFetchTimeout,
	}
}

func marketHTTPClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return NewMarketHTTPClient("")
}

// FetchMarket loads the official seed catalog and merges remote MarketIndex
// entries from DefaultMarketURL and any user-configured extraSources.
// Failure on DefaultMarketURL alone falls back cleanly to SeedMarketItems;
// explicit extraSources return an error only when every requested extra source fails.
func FetchMarket(ctx context.Context, client *http.Client, extraSources []string) ([]MarketItem, error) {
	hc := marketHTTPClient(client)
	items := SeedMarketItems()
	byID := make(map[string]int, len(items))
	for i, it := range items {
		byID[it.ID] = i
	}

	merge := func(remote []MarketItem) {
		for _, it := range remote {
			it.ID = strings.TrimSpace(it.ID)
			if it.ID == "" {
				continue
			}
			if idx, exists := byID[it.ID]; exists {
				prev := items[idx]
				if prev.Official && strings.TrimSpace(prev.Version) != "" && strings.TrimSpace(it.Version) != "" &&
					CompareVersions(prev.Version, it.Version) > 0 {
					continue
				}
				if len(it.IconPNG) == 0 {
					it.IconPNG = prev.IconPNG
				}
				if it.LabelEn == "" {
					it.LabelEn = prev.LabelEn
				}
				if it.DescriptionEn == "" {
					it.DescriptionEn = prev.DescriptionEn
				}
				if len(it.TagsEn) == 0 {
					it.TagsEn = prev.TagsEn
				}
				items[idx] = it
			} else {
				byID[it.ID] = len(items)
				items = append(items, it)
			}
		}
	}

	if !testing.Testing() {
		if idx, err := FetchMarketIndex(ctx, hc, DefaultMarketURL); err == nil {
			merge(idx.Plugins)
		} else if idx, gerr := FetchMarketIndex(ctx, hc, GitHubMarketURL); gerr == nil {
			merge(idx.Plugins)
		}
	}

	var firstExtraErr error
	for _, src := range extraSources {
		src = strings.TrimSpace(src)
		if src == "" || src == DefaultMarketURL || src == GitHubMarketURL {
			continue
		}
		idx, err := FetchMarketIndex(ctx, hc, src)
		if err != nil {
			if firstExtraErr == nil {
				firstExtraErr = err
			}
			continue
		}
		merge(idx.Plugins)
	}
	return items, firstExtraErr
}

// FetchMarketIndex fetches and parses a remote MarketIndex JSON URL.
func FetchMarketIndex(ctx context.Context, client *http.Client, indexURL string) (MarketIndex, error) {
	raw, _, err := fetchURLBytes(ctx, marketHTTPClient(client), indexURL, maxMarketIndexBytes)
	if err != nil {
		return MarketIndex{}, err
	}
	var idx MarketIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return MarketIndex{}, fmt.Errorf("plugin market: invalid index JSON from %s: %w", indexURL, err)
	}
	if idx.Plugins == nil {
		return MarketIndex{}, fmt.Errorf("plugin market: %s missing plugins array", indexURL)
	}
	return idx, nil
}

// PullMarketItem pulls a MarketItem's Bundle over HTTP (verifying SHA256 when
// specified), falling back to the embedded official bundle if an official item's
// remote CDN package is temporarily offline or not yet uploaded.
func PullMarketItem(ctx context.Context, client *http.Client, item MarketItem) (Bundle, error) {
	if item.Official {
		if seedM, _, ok := embeddedSeedPlugin(item.ID, ""); ok &&
			strings.TrimSpace(seedM.Version) != "" && strings.TrimSpace(item.Version) != "" &&
			CompareVersions(seedM.Version, item.Version) > 0 {
			if seed, ok := BuiltinBundle(item.ID); ok {
				return seed, nil
			}
		}
	}
	hc := marketHTTPClient(client)
	dl := strings.TrimSpace(item.DownloadURL)
	if dl != "" {
		b, err := pullBundleWithSHA(ctx, hc, dl, item.SHA256)
		if err == nil {
			return b, nil
		}
		if item.Official {
			if seed, ok := BuiltinBundle(item.ID); ok {
				return seed, nil
			}
		}
		return Bundle{}, err
	}
	if seed, ok := BuiltinBundle(item.ID); ok {
		return seed, nil
	}
	return Bundle{}, fmt.Errorf("plugin market: %q has no downloadUrl", item.ID)
}

func pullBundleWithSHA(ctx context.Context, client *http.Client, rawURL, wantSHA256 string) (Bundle, error) {
	wantSHA256 = strings.ToLower(strings.TrimSpace(wantSHA256))
	if wantSHA256 == "" {
		return PullBundleFromURL(ctx, client, rawURL)
	}
	raw, _, err := fetchURLBytes(ctx, client, rawURL, maxBundleArchiveBytes)
	if err != nil {
		return Bundle{}, err
	}
	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	if got != wantSHA256 {
		return Bundle{}, fmt.Errorf("plugin: sha256 mismatch for %s (got %s, want %s)", rawURL, got, wantSHA256)
	}
	return BundleFromZipBytes(raw)
}

// PullBundleFromURL downloads and packages a plugin Bundle from:
//  1. A .zip or .mdp HTTP(S) archive URL
//  2. A GitHub repository or subdirectory URL (https://github.com/owner/repo[/tree/ref/dir])
//  3. A direct manifest.json HTTP(S) URL (fetching entry script and icons relative to it)
func PullBundleFromURL(ctx context.Context, client *http.Client, rawURL string) (Bundle, error) {
	hc := marketHTTPClient(client)
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return Bundle{}, errors.New("plugin: empty URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return Bundle{}, fmt.Errorf("plugin: invalid HTTP(S) URL %q", trimmed)
	}

	if strings.EqualFold(u.Hostname(), "github.com") {
		if b, handled, gerr := pullFromGitHubURL(ctx, hc, u); handled {
			return b, gerr
		}
	}

	data, ct, err := fetchURLBytes(ctx, hc, trimmed, maxBundleArchiveBytes)
	if err != nil {
		return Bundle{}, err
	}

	// Detect ZIP / MDP archive by magic header PK\x03\x04 or file extension.
	lowerPath := strings.ToLower(u.Path)
	if (len(data) >= 4 && bytes.Equal(data[:4], []byte{'P', 'K', 3, 4})) ||
		strings.HasSuffix(lowerPath, ".zip") || strings.HasSuffix(lowerPath, ".mdp") ||
		strings.Contains(strings.ToLower(ct), "zip") {
		return BundleFromZipBytes(data)
	}

	// Otherwise treat as manifest.json (or a base directory URL containing manifest.json).
	manifestURL := u
	manifestRaw := data
	var m Manifest
	if err := json.Unmarshal(bytes.TrimSpace(manifestRaw), &m); err != nil || strings.TrimSpace(m.ID) == "" {
		// Try appending /manifest.json when user pasted a directory URL.
		dirURL := *u
		if !strings.HasSuffix(dirURL.Path, "/") {
			dirURL.Path += "/"
		}
		candURL, _ := dirURL.Parse("manifest.json")
		mdata, _, merr := fetchURLBytes(ctx, hc, candURL.String(), maxBundleFileBytes)
		if merr != nil {
			return Bundle{}, fmt.Errorf("plugin: URL did not return a .zip/.mdp archive or valid manifest.json: %w", err)
		}
		if jerr := json.Unmarshal(bytes.TrimSpace(mdata), &m); jerr != nil || strings.TrimSpace(m.ID) == "" {
			return Bundle{}, fmt.Errorf("plugin: invalid remote manifest.json: %w", jerr)
		}
		manifestURL = candURL
		manifestRaw = mdata
	}
	m.ID = strings.TrimSpace(m.ID)
	if err := validatePluginID(m.ID); err != nil {
		return Bundle{}, err
	}

	files := map[string][]byte{}
	entryCandidates := defaultEntryCandidates
	if e := strings.TrimSpace(m.Entry); e != "" {
		entryCandidates = []string{e}
	}
	var foundEntry bool
	for _, cand := range entryCandidates {
		clean, cerr := cleanPluginRelPath(cand)
		if cerr != nil {
			continue
		}
		ref, rerr := manifestURL.Parse(clean)
		if rerr != nil {
			continue
		}
		scriptBytes, _, ferr := fetchURLBytes(ctx, hc, ref.String(), maxBundleFileBytes)
		if ferr == nil {
			files[clean] = scriptBytes
			foundEntry = true
			break
		}
	}
	if !foundEntry {
		return Bundle{}, fmt.Errorf("plugin %s: could not fetch entry script relative to %s", m.ID, manifestURL.String())
	}

	for _, asset := range []string{m.Icon, m.IconPNG} {
		asset = strings.TrimSpace(asset)
		if asset == "" {
			continue
		}
		clean, cerr := cleanPluginRelPath(asset)
		if cerr != nil {
			continue
		}
		if ref, rerr := manifestURL.Parse(clean); rerr == nil {
			if abytes, _, ferr := fetchURLBytes(ctx, hc, ref.String(), maxBundleFileBytes); ferr == nil {
				files[clean] = abytes
			}
		}
	}
	return Bundle{
		ID:           m.ID,
		ManifestJSON: manifestRaw,
		Files:        files,
	}, nil
}

func pullFromGitHubURL(ctx context.Context, client *http.Client, u *url.URL) (Bundle, bool, error) {
	var segs []string
	for _, s := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) < 2 {
		return Bundle{}, false, nil
	}
	// Let /releases/download/... or /archive/... go through normal archive download.
	if len(segs) >= 3 && (segs[2] == "releases" || segs[2] == "archive" || segs[2] == "raw") {
		return Bundle{}, false, nil
	}
	owner := segs[0]
	repo := strings.TrimSuffix(segs[1], ".git")
	var refs []string
	var subdir string
	switch {
	case len(segs) == 2:
		refs = []string{"refs/heads/main", "refs/heads/master"}
	case len(segs) >= 4 && segs[2] == "tree":
		refs = []string{segs[3]}
		if len(segs) > 4 {
			subdir = strings.Join(segs[4:], "/")
		}
	default:
		return Bundle{}, false, nil
	}

	var lastErr error
	for _, ref := range refs {
		zipURL := fmt.Sprintf("https://codeload.github.com/%s/%s/zip/%s", owner, repo, ref)
		data, _, err := fetchURLBytes(ctx, client, zipURL, maxBundleArchiveBytes)
		if err != nil {
			lastErr = err
			continue
		}
		b, berr := bundleFromZipBytesSubdir(data, subdir)
		return b, true, berr
	}
	return Bundle{}, true, fmt.Errorf("plugin: pull GitHub %s/%s failed: %w", owner, repo, lastErr)
}

func fetchURLBytes(ctx context.Context, client *http.Client, targetURL string, maxBytes int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "MyDouyin-PluginMarket/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, targetURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("response from %s exceeds %d bytes", targetURL, maxBytes)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// CompareVersions returns 1 if a > b, -1 if a < b, and 0 if equal (dotted ints).
func CompareVersions(a, b string) int {
	pa := parseVerParts(a)
	pb := parseVerParts(b)
	n := max(len(pa), len(pb))
	for i := range n {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func parseVerParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "v"), "V")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, _ := strconv.Atoi(strings.TrimSpace(p))
		out = append(out, n)
	}
	return out
}
