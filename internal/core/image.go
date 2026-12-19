package core

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"douyin/internal/netproxy"
	"github.com/gen2brain/h265/heic"
	"golang.org/x/image/draw"
)

// imageReferer is the Referer each built-in site's image CDN wants; plugins
// configure theirs via Manifest.Network.ImageReferer.
var imageReferer = map[Mode]string{
	ModeBili:     "https://www.bilibili.com/",
	ModeDouyin:   "https://www.douyin.com/",
	ModeTikTok:   "https://www.tiktok.com/",
	ModeFanqie:   "https://fanqienovel.com/",
	ModeXimalaya: "https://www.ximalaya.com/",
}

const maxImageBytes = 12 << 20

var imageProxy netproxy.Resolver

// imageClient fetches overseas covers through the configured/system proxy.
// The proxy resolves the host, so each hop's address is checked before it.
var imageClient = &http.Client{Timeout: 20 * time.Second, Transport: netproxy.NewTransport(imageProxy.Proxy), CheckRedirect: checkImageRedirect}

// directImageClient fetches domestic covers directly without routing through
// an overseas or system proxy. It dials only the public addresses it checked.
var directImageClient = &http.Client{Timeout: 20 * time.Second, Transport: publicImageTransport(), CheckRedirect: checkImageRedirect}

const maxImageRedirects = 5

var (
	awsIPv6Metadata  = netip.MustParseAddr("fd00:ec2::254")
	cloudIPv4MetaAlt = netip.MustParseAddr("100.100.100.200")
	errImageBlocked  = errBadRequest("图片地址指向本机或内网，已拒绝")
)

// imageAddrOK is the address policy of GET /api/v1/image. Covers live on
// public CDNs; lan admits loopback and private ranges, which TVBox needs for
// its local engine and NAS libraries. Link-local (cloud metadata), multicast
// and unspecified addresses are never fetched. Tests swap it to reach
// httptest servers.
var imageAddrOK = func(a netip.Addr, lan bool) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a == awsIPv6Metadata || a == cloudIPv4MetaAlt {
		return false
	}
	return lan || !(a.IsLoopback() || a.IsPrivate() || cgnatPrefix.Contains(a))
}

// imageLookup resolves cover hosts; tests swap it to fake DNS answers.
var imageLookup = net.DefaultResolver.LookupNetIP

// imageHostAddrs resolves host and returns its addresses only if every one
// passes imageAddrOK, so a name cannot mix a public and a private answer.
func imageHostAddrs(ctx context.Context, host string, lan bool) ([]netip.Addr, error) {
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else if addrs, err = imageLookup(ctx, "ip", host); err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errImageBlocked
	}
	for _, a := range addrs {
		if !imageAddrOK(a, lan) {
			return nil, errImageBlocked
		}
	}
	return addrs, nil
}

// checkImageURL admits an http(s) URL whose host resolves only to addresses
// imageAddrOK allows.
func checkImageURL(ctx context.Context, u *url.URL, lan bool) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errBadRequest("图片地址无效")
	}
	_, err := imageHostAddrs(ctx, u.Hostname(), lan)
	return err
}

func checkImageRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxImageRedirects {
		return errBadRequest("图片地址跳转次数过多")
	}
	return checkImageURL(req.Context(), req.URL, false)
}

// publicImageTransport dials only the addresses its own lookup checked, so a
// name that rebinds after the route's check still cannot reach a private one.
func publicImageTransport() *http.Transport {
	tr := netproxy.NewTransport(nil)
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		addrs, err := imageHostAddrs(ctx, host, false)
		if err != nil {
			return nil, err
		}
		var last error
		for _, a := range addrs {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
	return tr
}

func closeIdleImageConnections() {
	imageClient.CloseIdleConnections()
	directImageClient.CloseIdleConnections()
}

// modeNeedsProxy reports whether m requires the overseas proxy for image
// fetches: TikTok, YouTube, TVBox when TVBoxUseProxy is enabled, or plugins
// whose manifest requests ProxyPolicy "proxy". All domestic modes go direct.
func (c *Core) modeNeedsProxy(m Mode) bool {
	switch m {
	case ModeTikTok, ModeYouTube:
		return true
	case ModeTVBox:
		return c.env != nil && c.env.settings != nil && c.env.settings.Get().TVBoxUseProxy
	default:
		if pm, ok := c.pluginManifest(m); ok {
			return strings.EqualFold(strings.TrimSpace(pm.Network.ProxyPolicy), "proxy")
		}
		return false
	}
}

// image is GET /api/v1/image: the mode fetches a cover it guards, else a
// plain GET with its site's Referer. Both paths negotiate HEIC before caching.
func (c *Core) image(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	raw := q.Get("url")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		writeError(w, errBadRequest("图片地址无效"))
		return
	}
	w.Header().Add("Vary", "Accept")
	m, _ := c.parseMode(q.Get("source"))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	// Mode fetchers use their own clients, so the target is checked here
	// before any of them, as the proxied client relies on too.
	if err := checkImageURL(ctx, u, m == ModeTVBox); err != nil {
		writeError(w, asError(err))
		return
	}
	if m != "" {
		if a, err := c.mode(m); err == nil {
			data, ct, ok, err := a.Image(ctx, raw)
			if err != nil {
				writeError(w, asError(err))
				return
			}
			if ok {
				data, ct = maybeTranscodeHEIC(r, ct, data)
				writeImage(w, ct, data)
				return
			}
		}
	}
	client := directImageClient
	if c.modeNeedsProxy(m) {
		_ = imageProxy.Set(c.env.settings.Get().ProxyURL)
		client = imageClient
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 12) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	ref := imageReferer[m]
	if pm, ok := c.pluginManifest(m); ok {
		ref = strings.TrimSpace(pm.Network.ImageReferer)
	}
	if ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := client.Do(req)
	if err != nil {
		if e := (*Error)(nil); errors.As(err, &e) {
			writeError(w, e)
		} else {
			writeError(w, ErrUpstream(err))
		}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, &Error{Status: http.StatusBadGateway, Code: "upstream", Message: "图片加载失败：" + resp.Status, Action: ActionRetry})
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		writeError(w, ErrUpstream(err))
		return
	}
	data, ct := maybeTranscodeHEIC(r, resp.Header.Get("Content-Type"), data)
	writeImage(w, ct, data)
}

func writeImage(w http.ResponseWriter, ct string, data []byte) {
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(data)
}

func maybeTranscodeHEIC(r *http.Request, ct string, data []byte) ([]byte, string) {
	if strings.EqualFold(ct, "image/heic") || strings.EqualFold(ct, "image/heif") || hgImageType(data) == "image/heic" {
		ct = "image/heic"
		if !acceptsHEIF(r) {
			if jpg := heicToJPEG(data); jpg != nil {
				return jpg, "image/jpeg"
			}
		}
	}
	return data, ct
}

// An explicit retry overrides Accept. Legacy clients without Accept keep the original.
func acceptsHEIF(r *http.Request) bool {
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if strings.EqualFold(format, "jpeg") || strings.EqualFold(format, "jpg") {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return accept == "" || strings.Contains(accept, "image/heic") || strings.Contains(accept, "image/heif")
}

// maxCoverPixels bounds the picture heicToJPEG decodes, 64 MB as RGBA, as
// decodeNativeImage bounds the desktop's: the core runs on the TV.
const maxCoverPixels = 16 << 20

// heicToJPEG re-encodes a HEIC cover as JPEG, or returns nil when it does not
// decode, and the route serves the original bytes as before.
func heicToJPEG(data []byte) []byte {
	cfg, err := heic.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxCoverPixels {
		return nil
	}
	img, err := heic.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	// Decode gives NRGBA; jpeg encodes RGBA without going through At per pixel.
	b := img.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Copy(rgba, image.Point{}, img, b, draw.Src, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 82}); err != nil {
		return nil
	}
	return buf.Bytes()
}
