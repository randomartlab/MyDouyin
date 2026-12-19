package media

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	maxPlaylistBytes = 4 << 20
	vodHeadCacheSize = 256 << 10 // 256 KiB preflight head cache for instant VOD startup
)

var m3u8URIAttr = regexp.MustCompile(`URI="([^"]+)"`)

// ErrNoCompatibleDisplayVideo means the native player rejected all video variants for the current display.
var ErrNoCompatibleDisplayVideo = errors.New("media: no compatible video for the current display")

// ErrSourceForbidden lets the feed refresh an expired CDN address after preflight.
var ErrSourceForbidden = errors.New("media: HTTP 403")

// StreamOptions configures custom HTTP headers and optional ISO-BMFF CENC
// (AES-128-CTR) streaming decryption for a media stream. Client, when set,
// fetches the stream instead of the loopback proxy's own (which follows the
// environment's proxy), as TikTok's goes through its proxy and nothing else
// does; a stream with one always goes through the loopback proxy.
type StreamOptions struct {
	Headers         map[string]string
	FallbackSources []string // backup upstream URLs tried in order during preflight on failure/403/410/5xx
	DecryptKey      []byte   // optional 16-byte AES-128-CTR (cenc) key
	Client          *http.Client
	DASH            *DASHSource // optional split-track DASH stream bridged to HLS
	SABR            *SABRSource // optional YouTube SABR stream bridged to HLS
	FilterAds       bool        // strip short inserted HLS ad bursts on VOD playlists
	// SplitAudio plays a VOD HLS or DASH stream's sound apart from its
	// picture, where splitAudioSupported, so that a change of speed does not
	// stall the picture (#26) and keeps the sound's pitch (#223).
	SplitAudio bool
	// SplitMP4Audio opts a Windows VOD into separate audio playback for
	// recognized progressive AAC MP4s (#33), encrypted (CENC) ones too (#223).
	SplitMP4Audio bool
	preloadHead   bool // a background MP4 probe must not download past its cached prefix
	// SourceReader uses the Windows file decoder for a VOD that Media Engine rejects.
	SourceReader bool
	// ManualReaderFallback leaves the retry to a caller that also manages
	// alternative renditions, so the same MP4 isn't downloaded twice.
	ManualReaderFallback bool
	// FastRates plays a split DASH VOD on macOS above 2×, every picture,
	// from its two tracks joined in a composition (#284). AVFoundation reads
	// each track whole before that plays, seconds or minutes for a long video
	// (#303), so without it the stream starts at once as HLS, which AVPlayer
	// plays no faster than 2×.
	FastRates bool

	// AudioTrack selects a specific MKV audio track number to mux into fMP4;
	// 0 keeps the default track selection.
	AudioTrack uint64

	// Loudness is what the service says of the stream's loudness; with
	// LoudnessNorm the player levels the stream toward LoudnessTargetLUFS.
	Loudness     LoudnessMeta
	LoudnessNorm bool

	// LiveDelay holds back live playlist publication by up to MaxLiveDelay
	// (30 s) for multi-room delay alignment; zero keeps default live-edge playback.
	LiveDelay time.Duration

	// onSegmentAudio receives, now and then, the head of an HLS segment the
	// proxy served (kind "ts" or "adts"), on a goroutine of its own, for the
	// macOS player to measure loudness AVPlayer gives no access to.
	onSegmentAudio func(data []byte, kind string)

	// mfRawMP2 serves recovery-point MP2 audio as elementary streams for
	// the local Windows Media Foundation player.
	mfRawMP2 bool

	// passthrough serves the source's bytes as they are, for a player that
	// is not ours (an external player, a LAN renderer): no MKV or HEVC-TS
	// remux and no hev1 rename, which only the built-in players need and
	// which would drop what such a player can play (Dolby Vision, TrueHD,
	// DTS, ASS/PGS subtitles).
	passthrough bool
}

const (
	segmentAudioEvery = 2 * time.Second
	segmentAudioMax   = 192 << 10
)

type proxyRoute struct {
	playlist       http.HandlerFunc
	addr           string // host:port the route's player reaches the proxy at
	requests       atomic.Int32
	mediaRequests  atomic.Int32 // requests other than playlist loads and refreshes
	originSource   string       // original registered URL before redirect pinning
	source         string
	sourceHost     string
	sourcePrivate  bool
	signKey        [32]byte
	headers        map[string]string
	client         *http.Client // fetches source upstream
	filterAds      bool
	h5e            bool // CCTV H5E-encrypted live video (see h5e_live.go)
	sessionID      string
	live           bool
	liveDelay      time.Duration
	liveDelayStart time.Time
	hlsDelays      *hlsDelayStore
	liveEndless    bool
	liveType       string
	liveHead       []byte
	liveRest       io.ReadCloser
	split          *hlsSplit // see StreamOptions.SplitAudio; nil for none
	mp4            *mp4Split
	// passthrough: see StreamOptions.passthrough.
	passthrough bool
	plan        *cencPlan
	dash        *dashPlan
	sabr        *sabrPlan
	mkvPlan     *mkvPlan
	flv         *flvPlan
	ctx         context.Context
	cancel      context.CancelFunc

	segmentAudio   func(data []byte, kind string)
	segmentAudioAt atomic.Int64 // UnixNano of the last segment handed to segmentAudio

	// Optional one-shot cached playlist from preflight probe so the first
	// Media Foundation request does not fetch the .m3u8 a second time.
	mu                 sync.Mutex
	playerURL          string // loopback URL handed to the player
	hevcRemux          *tsFMP4Plan
	avcVariants        map[string]bool
	avcProbeGeneration map[string]string
	cachedBody         []byte
	cachedType         string
	cachedAt           time.Time

	// Optional cached head bytes from VOD preflight so HEAD and initial Range
	// reads respond immediately from RAM instead of paying another network RTT.
	headData    []byte
	headTotal   int64
	headType    string
	headETag    string
	headMod     string
	headRanges  bool
	rangeProbed bool // relay returned 200 at offset zero, 206 at a nonzero offset
	// headRest is the preflight's body past headData, which the first read
	// past the head continues instead of waiting on the upstream again (#28).
	// It waits as long as the route lives: a preloaded video's turn may come
	// minutes later. Guarded by mu; whoever takes it closes it.
	headRest   io.ReadCloser
	headRestAt int64 // next byte on a slow sequential response, guarded by mu
	slowMP4    bool

	// Bounded per-route LRU chunk cache of raw upstream bytes for instant
	// backward seeks (#392). Released immediately when the route closes.
	vodCache *vodRouteCache

	// Upstream byte progress for low-bandwidth stall detection (#408).
	bytesRead     atomic.Int64
	lastReadAt    atomic.Int64 // UnixNano of the last upstream chunk received
	hasByteRange  atomic.Bool  // true when rewritten m3u8 declares #EXT-X-BYTERANGE
	hasEncryption atomic.Bool
}

func (r *proxyRoute) noteBytes(n int) {
	if r == nil || n <= 0 {
		return
	}
	r.bytesRead.Add(int64(n))
	r.lastReadAt.Store(time.Now().UnixNano())
}

func (r *proxyRoute) progress() (int64, time.Time) {
	if r == nil {
		return 0, time.Time{}
	}
	ns := r.lastReadAt.Load()
	var last time.Time
	if ns > 0 {
		last = time.Unix(0, ns)
	}
	return r.bytesRead.Load(), last
}

type progressReader struct {
	r       io.Reader
	onBytes func(int)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 && p.onBytes != nil {
		p.onBytes(n)
	}
	return n, err
}

type progressReadCloser struct {
	progressReader
	c io.Closer
}

func (p *progressReadCloser) Close() error {
	return p.c.Close()
}

// wrapClientWithProgress returns a shallow copy of base whose Transport invokes
// onHeader when response headers arrive and wraps response bodies so every byte
// read calls onBytes.
func wrapClientWithProgress(base *http.Client, onHeader func(), onBytes func(int)) *http.Client {
	if base == nil || (onHeader == nil && onBytes == nil) {
		return base
	}
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	cp := *base
	cp.Transport = &progressTransport{
		base:     rt,
		onHeader: onHeader,
		onBytes:  onBytes,
	}
	return &cp
}

type progressTransport struct {
	base     http.RoundTripper
	onHeader func()
	onBytes  func(int)
}

func (t *progressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if t.onHeader != nil {
		t.onHeader()
	}
	if resp.Body != nil && t.onBytes != nil {
		resp.Body = &progressReadCloser{
			progressReader: progressReader{r: resp.Body, onBytes: t.onBytes},
			c:              resp.Body,
		}
	}
	return resp, nil
}

// idleDeadline cancels its context when no progress arrives for idle, or once
// maxTotal elapses (when maxTotal > 0). Unlike a fixed short wall-clock
// deadline, slow links actively receiving bytes keep making progress while
// silent/dead upstreams still fail at idle (#408).
type idleDeadline struct {
	idle    time.Duration
	cancel  context.CancelFunc
	mu      sync.Mutex
	timer   *time.Timer
	done    bool
	stopped atomic.Bool
	expired atomic.Bool
}

func withIdleDeadline(parent context.Context, idle, maxTotal time.Duration) (context.Context, *idleDeadline, func()) {
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if maxTotal > 0 {
		ctx, cancel = context.WithTimeout(parent, maxTotal)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	d := &idleDeadline{idle: idle, cancel: cancel}
	if idle > 0 {
		d.timer = time.AfterFunc(idle, func() {
			d.expired.Store(true)
			cancel()
		})
	}
	stop := func() {
		d.stopped.Store(true)
		d.mu.Lock()
		d.done = true
		if d.timer != nil {
			d.timer.Stop()
		}
		d.mu.Unlock()
		cancel()
	}
	return ctx, d, stop
}

func (d *idleDeadline) bump() {
	if d == nil || d.idle <= 0 || d.stopped.Load() {
		return
	}
	d.mu.Lock()
	if !d.done && d.timer != nil {
		d.timer.Reset(d.idle)
	}
	d.mu.Unlock()
}

func (d *idleDeadline) mapErr(err error) error {
	if err != nil && d != nil && d.expired.Load() && errors.Is(err, context.Canceled) {
		return context.DeadlineExceeded
	}
	return err
}

var (
	vodPreflightIdle  = 8 * time.Second
	vodPreflightMax   = 20 * time.Second
	cencPreflightIdle = 12 * time.Second
	cencPreflightMax  = 90 * time.Second
	dashInitIdle      = 15 * time.Second
	dashInitMax       = 45 * time.Second
)

// preflightReach is how far into a file the preflight can read before its
// deadline, at the rate the file's start came in: head bytes in took. A moov
// past it would spend the whole deadline to be dropped, and with it the
// connection that goes on with the video: a 29-minute video's 1.9 MB moov
// on a 60 KB/s hotspot waited 20 s for nothing (#522).
func preflightReach(ctx context.Context, head int, took time.Duration) uint64 {
	deadline, ok := ctx.Deadline()
	if !ok || took <= 0 {
		return math.MaxUint64
	}
	left := time.Until(deadline)
	if left <= 0 {
		return uint64(head)
	}
	return uint64(head) + uint64(min(float64(head)*left.Seconds()/took.Seconds(), 1<<40))
}

func (r *proxyRoute) currentSource() string {
	r.mu.Lock()
	s := r.source
	r.mu.Unlock()
	return s
}

func (r *proxyRoute) setSource(u string) {
	if u == "" {
		return
	}
	r.mu.Lock()
	r.source = u
	r.mu.Unlock()
}

// fetchRoot sends an upstream request for the route's current pinned source.
// If that fails (or returns 403/410/5xx) and the route was originally pinned
// via a redirector (such as Douyin's aweme/v1/play), it falls back to
// originSource once to re-roll a healthy CDN edge and re-pins the new target.
func (r *proxyRoute) fetchRoot(ctx context.Context, method string, extra http.Header) (*http.Response, error) {
	send := func(target string, dropValidators bool) (*http.Response, error) {
		upReq, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, err
		}
		r.applyHeaders(upReq.Header, upReq.URL)
		for k, vals := range extra {
			if dropValidators && (strings.EqualFold(k, "If-Range") || strings.EqualFold(k, "If-None-Match") || strings.EqualFold(k, "If-Modified-Since")) {
				continue
			}
			for _, v := range vals {
				upReq.Header.Set(k, v)
			}
		}
		return fetch(r.client, upReq)
	}
	cur := r.currentSource()
	resp, err := send(cur, false)
	badStatus := err == nil && (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone || isRetryableUpstreamStatus(resp.StatusCode))
	if (err != nil || badStatus) && r.originSource != "" && r.originSource != cur && ctx.Err() == nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		resp2, err2 := send(r.originSource, true)
		if err2 == nil {
			if resp2.StatusCode >= 200 && resp2.StatusCode < 300 && resp2.Request != nil && resp2.Request.URL != nil {
				r.setSource(resp2.Request.URL.String())
			}
			return resp2, nil
		}
		return nil, err2
	}
	return resp, err
}

// Some netdisk relays ignore ranges starting at zero. Verify the last byte,
// or probe byte 1 to learn the length when the initial 200 was chunked.
func (r *proxyRoute) probeRangeSize(ctx context.Context, size int64) int64 {
	offset := max(1, size-1)
	resp, err := r.fetchRoot(ctx, http.MethodGet, http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", offset, offset)}})
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	start, end, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
	VideoDiagf("proxy range probe HTTP %d start=%d end=%d total=%d expected=%d", resp.StatusCode, start, end, total, size)
	if resp.StatusCode != http.StatusPartialContent || !ok || start != offset || end != offset || total <= end || (size > 0 && total != size) || resp.Header.Get("Content-Encoding") != "" {
		return 0
	}
	var b [1]byte
	if _, err := io.ReadFull(resp.Body, b[:]); err != nil {
		return 0
	}
	return total
}

func (r *proxyRoute) setPlayerURL(u string) {
	if r == nil || u == "" {
		return
	}
	r.mu.Lock()
	r.playerURL = u
	r.mu.Unlock()
}

func (r *proxyRoute) loggedPlayerURL() string {
	r.mu.Lock()
	u := r.playerURL
	r.mu.Unlock()
	if u != "" {
		return u
	}
	return "<unknown>"
}

func winSystemProxyBlocksLoopback(enabled uint64, server, override, pac string) bool {
	return strings.TrimSpace(pac) != "" ||
		enabled != 0 && strings.TrimSpace(server) != "" && !bypassesLoopback(override)
}

// ProxyDiagnostics reports the current listener without starting it.
func ProxyDiagnostics() string {
	addr := localProxy.listenAddr()
	if addr == "<stopped>" {
		return "listen=未启动" + platformProxyDiagFields()
	}
	return fmt.Sprintf("listen=%s self_probe=(%s)%s", addr, localProxy.probeStatus(), platformProxyDiagFields())
}

func (r *proxyRoute) mediaUnreached() bool {
	return r != nil && r.mediaRequests.Load() == 0
}

func (r *proxyRoute) stallDiagnostic(reason string) (diagLine, userHint string) {
	if r == nil {
		return "", ""
	}
	probe := localProxy.probeStatus()
	playerURL := r.loggedPlayerURL()
	mediaRequests, requests := r.mediaRequests.Load(), r.requests.Load()
	diagLine = fmt.Sprintf("reason=%q url=%s listen=%s requests=%d media_requests=%d upstream_bytes=%d self_probe=(%s)%s",
		reason, playerURL, localProxy.listenAddr(), requests, mediaRequests, r.bytesRead.Load(), probe, platformProxyDiagFields())
	if mediaRequests == 0 {
		if probe != "ok" && !strings.HasPrefix(probe, "ok;") {
			userHint = "本地回环代理连接异常（127.0.0.1），请检查防火墙或网络过滤驱动"
		} else {
			userHint = platformLoopbackHint(playerURL, requests, mediaRequests)
		}
	}
	return diagLine, userHint
}

func (r *proxyRoute) logMFPlaybackFailure(message string) {
	diag := " general_level_idc=unobserved rewrite=unobserved"
	switch {
	case r.plan != nil && r.plan.hevcDiag.Len() > 0:
		diag = r.plan.hevcDiag.String()
	case r.dash != nil && r.dash.video.hevcDiag != "":
		diag = r.dash.video.hevcDiag
	}
	line := fmt.Sprintf("MF playback failure:%s decoder_input_subtype=unobserved (IMFMediaEngine) error=%s", diag, message)
	VideoDiagf("%s", line)
	// Once a failure, so always: the app's log, which 复制诊断信息 brings,
	// has it without MYDOUYIN_VIDEO_DIAG (#52).
	log.Print(line)
	if strings.Contains(message, "0xc00d0035") {
		// NS_E_SERVER_NOT_FOUND on every video of a machine (#193, #258, #572):
		// log the exact loopback URL handed to MF, the proxy listen address,
		// how many requests reached the route, system proxy shape, proxy
		// locator callback count, and an active loopback self-probe result.
		// Once a run.
		if serverNotFoundLogged.CompareAndSwap(false, true) {
			log.Printf("MF server not found: url=%s listen=%s requests=%d media_requests=%d system_proxy=(%s) locator_calls=%d self_probe=(%s)",
				r.loggedPlayerURL(), localProxy.listenAddr(), r.requests.Load(), r.mediaRequests.Load(), systemProxyShape(), mfDirectProxyCalls(), localProxy.probeStatus())
		}
	}
}

var serverNotFoundLogged atomic.Bool

func (r *proxyRoute) takeHeadRest() io.ReadCloser {
	return r.resumeHead(-1)
}

type continuedBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *continuedBody) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

// Keep a slow CDN response across adjacent Media Foundation range requests.
// A seek, release or cancelled reader must not leave a second download running.
func (r *proxyRoute) resumeHead(pos int64) io.ReadCloser {
	r.mu.Lock()
	body, at := r.headRest, r.headRestAt
	r.headRest = nil
	r.mu.Unlock()
	if body != nil && pos >= 0 && at != pos {
		body.Close()
		return nil
	}
	return body
}

func (r *proxyRoute) keepHead(body io.ReadCloser, pos int64) {
	r.mu.Lock()
	if r.ctx.Err() == nil && pos < r.headTotal && r.headRest == nil {
		r.headRest, r.headRestAt = body, pos
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	body.Close()
}

func (r *proxyRoute) dropHeadRest() {
	if b := r.takeHeadRest(); b != nil {
		b.Close()
	}
}

func (r *proxyRoute) takeLiveRest() ([]byte, io.ReadCloser) {
	r.mu.Lock()
	defer r.mu.Unlock()
	head := r.liveHead
	b := r.liveRest
	r.liveRest = nil
	return head, b
}

func (r *proxyRoute) dropLiveRest() {
	if _, b := r.takeLiveRest(); b != nil {
		b.Close()
	}
}

const (
	loopbackProbePath         = "/_health"
	loopbackProbeTimeout      = 500 * time.Millisecond
	loopbackAliveProbeTimeout = 250 * time.Millisecond
)

type streamProxy struct {
	listen  string    // listen address; "" is loopback only
	once    sync.Once // kept for test listener injection compatibility; lifecycle uses startMu
	startMu sync.Mutex
	addr    string
	ln      net.Listener
	srv     *http.Server
	err     error
	client  *http.Client

	// Optional test hooks overriding net.Listen and loopback self-probe.
	listenFn func(network, address string) (net.Listener, error)
	probeFn  func(addr string) error

	mu           sync.RWMutex
	probeSummary string
	routes       map[string]*proxyRoute
}

func mediaCipherSuites() []uint16 {
	base := tls.CipherSuites()
	out := make([]uint16, 0, len(base)+2)
	for _, cs := range base {
		out = append(out, cs.ID)
	}
	// Legacy CDN edges such as Douyu's *.edgesrv.com:8443 negotiate only
	// TLS 1.2 RSA-key-exchange AEAD GCM suites disabled by Go 1.22+ defaults.
	out = append(out,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	)
	return out
}

var localProxy = &streamProxy{
	routes: make(map[string]*proxyRoute),
	client: &http.Client{
		Transport: &http.Transport{
			Proxy: func(r *http.Request) (*url.URL, error) {
				return httpproxy.FromEnvironment().ProxyFunc()(r.URL)
			},
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSClientConfig: &tls.Config{
				CipherSuites: mediaCipherSuites(),
			},
			ResponseHeaderTimeout: 20 * time.Second,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   32,
			MaxConnsPerHost:       32,
			IdleConnTimeout:       60 * time.Second,
		},
	},
}

// lanProxy serves streams to LAN players (DLNA renderers). It keeps routes
// of its own, so a loopback route never becomes reachable from the network.
var lanProxy = &streamProxy{
	listen: ":0",
	routes: make(map[string]*proxyRoute),
	client: localProxy.client,
}

// DropIdleConnections closes the proxies' pooled upstream connections, for
// a player opened again after its stream went quiet without closing: the
// connections pooled with the one that stalled may be dead as well (#121).
func DropIdleConnections() {
	localProxy.client.CloseIdleConnections()
}

// SuspendLoopback prepares the loopback proxy for OS background suspension:
// closes idle upstream connections and drops open preflight headRest streams
// across active routes without deleting routes, so subsequent reads fall back
// to fresh upstream Range requests.
func SuspendLoopback() {
	DropIdleConnections()
	localProxy.dropAllHeadRest()
}

func (p *streamProxy) dropAllHeadRest() {
	p.mu.RLock()
	routes := make([]*proxyRoute, 0, len(p.routes))
	for _, route := range p.routes {
		if route != nil {
			routes = append(routes, route)
		}
	}
	p.mu.RUnlock()
	for _, route := range routes {
		route.dropHeadRest()
		if route.client != nil && route.client != p.client {
			route.client.CloseIdleConnections()
		}
	}
}

// upstreamIdle is how long a read of a stream's body waits for its next
// bytes. A connection that goes quiet without closing would hold the
// player's read for good: Media Foundation then neither plays on nor
// reports buffering, and its seeks wait behind that read. Past it the
// request fails, the player sees its connection close, and asks again from
// where it got to.
var upstreamIdle = 15 * time.Second

// Proxy upstream retry settings for transient network errors and 502/503/504
// before any response body byte is written to the player (#392).
const proxyRetryMax = 2

var (
	proxyRetryDelay       = 300 * time.Millisecond
	redirectHopTimeout    = 3 * time.Second
	redirectBadTTL        = 3 * time.Minute
	maxBadRedirectRetries = 6
)

var (
	errUpstreamIdle    = errors.New("media: the stream stopped sending")
	errBadRedirectHost = errors.New("media: unhealthy redirect host")
)

const redirectBadMaxEntries = 256

type redirectHealth struct {
	mu  sync.Mutex
	bad map[string]time.Time
}

var defaultRedirectHealth = &redirectHealth{bad: make(map[string]time.Time)}

func (h *redirectHealth) isBad(host string, now time.Time) bool {
	if host == "" {
		return false
	}
	h.mu.Lock()
	until, ok := h.bad[host]
	if ok && !now.Before(until) {
		delete(h.bad, host)
		ok = false
	}
	h.mu.Unlock()
	return ok
}

func (h *redirectHealth) markBad(host string, now time.Time) {
	if host == "" {
		return
	}
	h.mu.Lock()
	if h.bad == nil {
		h.bad = make(map[string]time.Time)
	}
	if len(h.bad) >= redirectBadMaxEntries {
		for k, until := range h.bad {
			if !now.Before(until) {
				delete(h.bad, k)
			}
		}
		if len(h.bad) >= redirectBadMaxEntries {
			clear(h.bad)
		}
	}
	h.bad[host] = now.Add(redirectBadTTL)
	h.mu.Unlock()
}

func (h *redirectHealth) markGood(host string) {
	if host == "" {
		return
	}
	h.mu.Lock()
	delete(h.bad, host)
	h.mu.Unlock()
}

func (h *redirectHealth) reset() {
	h.mu.Lock()
	clear(h.bad)
	h.mu.Unlock()
}

func isRetryableUpstreamStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
}

// fetch sends req through client; a read of the response's body fails
// once it waited upstreamIdle for bytes. Idempotent GET/HEAD requests with no
// body retry up to proxyRetryMax times on transient network errors or
// 502/503/504 while req.Context() remains active, and fast-fail / avoid
// cross-host redirect targets that fail to connect or go redirectHopTimeout
// without progress. Each step of the hop (DNS, connect, TLS, request) has
// the whole of it, so a live target on a slow link is waited for while a
// dead one still fails in redirectHopTimeout (#522).
func fetch(client *http.Client, req *http.Request) (*http.Response, error) {
	idempotent := req.Body == nil && (req.Method == http.MethodGet || req.Method == http.MethodHead)
	maxNetAttempts := 1
	if idempotent {
		maxNetAttempts += proxyRetryMax
	}
	baseCtx := req.Context()
	netAttempts := 0
	badRedirectSkips := 0
	probedBadRedirect := false
	avoidBadRedirect := idempotent
	var lastErr error

	for {
		ctx, cancel := context.WithCancel(baseCtx)
		var (
			hopMu          sync.Mutex
			hopTimer       *time.Timer
			hopProgressAt  time.Time
			headersDone    bool
			hopTimedOut    bool
			redirectedHost string
		)
		reqClient, reqCtx := client, ctx
		if idempotent {
			progress := func() {
				hopMu.Lock()
				hopProgressAt = time.Now()
				hopMu.Unlock()
			}
			reqCtx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				DNSDone:           func(httptrace.DNSDoneInfo) { progress() },
				ConnectDone:       func(string, string, error) { progress() },
				TLSHandshakeStart: progress,
				TLSHandshakeDone:  func(tls.ConnectionState, error) { progress() },
				WroteRequest:      func(httptrace.WroteRequestInfo) { progress() },
			})
			c := *client
			origCheck := client.CheckRedirect
			c.CheckRedirect = func(next *http.Request, via []*http.Request) error {
				if origCheck != nil {
					if err := origCheck(next, via); err != nil {
						return err
					}
				} else if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				prev := via[len(via)-1]
				if next.URL != nil && prev.URL != nil && !strings.EqualFold(next.URL.Host, prev.URL.Host) {
					host := strings.ToLower(next.URL.Host)
					hopMu.Lock()
					redirectedHost = host
					if avoidBadRedirect && defaultRedirectHealth.isBad(host, time.Now()) {
						hopMu.Unlock()
						return errBadRedirectHost
					}
					if hopTimer != nil {
						hopTimer.Stop()
					}
					if redirectHopTimeout > 0 && !headersDone {
						hopProgressAt = time.Now()
						var timer *time.Timer
						timer = time.AfterFunc(redirectHopTimeout, func() {
							hopMu.Lock()
							defer hopMu.Unlock()
							if headersDone {
								return
							}
							if wait := redirectHopTimeout - time.Since(hopProgressAt); wait > 0 {
								timer.Reset(wait)
								return
							}
							hopTimedOut = true
							cancel()
						})
						hopTimer = timer
					}
					hopMu.Unlock()
				}
				return nil
			}
			reqClient = &c
		}

		resp, err := reqClient.Do(req.Clone(reqCtx))

		hopMu.Lock()
		headersDone = true
		if hopTimer != nil {
			hopTimer.Stop()
		}
		timedOut := hopTimedOut
		rHost := redirectedHost
		hopMu.Unlock()

		if err == nil && timedOut {
			_ = resp.Body.Close()
			resp = nil
			err = context.DeadlineExceeded
		}
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			cancel()
			if errors.Is(err, errBadRedirectHost) {
				lastErr = err
				if baseCtx.Err() != nil {
					return nil, baseCtx.Err()
				}
				badRedirectSkips++
				if badRedirectSkips < maxBadRedirectRetries {
					continue
				}
				if !probedBadRedirect {
					probedBadRedirect = true
					avoidBadRedirect = false
					continue
				}
				return nil, lastErr
			}
			if timedOut {
				err = context.DeadlineExceeded
			}
			lastErr = err
			if rHost != "" && baseCtx.Err() == nil {
				defaultRedirectHealth.markBad(rHost, time.Now())
				if probedBadRedirect {
					return nil, lastErr
				}
				netAttempts++
				if netAttempts < maxNetAttempts {
					continue
				}
				return nil, lastErr
			}
			netAttempts++
			if baseCtx.Err() != nil || netAttempts >= maxNetAttempts {
				return nil, lastErr
			}
		} else {
			if rHost != "" {
				if isRetryableUpstreamStatus(resp.StatusCode) {
					defaultRedirectHealth.markBad(rHost, time.Now())
				} else if resp.StatusCode < 500 {
					defaultRedirectHealth.markGood(rHost)
				}
			}
			if isRetryableUpstreamStatus(resp.StatusCode) && netAttempts+1 < maxNetAttempts && baseCtx.Err() == nil {
				_ = resp.Body.Close()
				cancel()
				netAttempts++
				if rHost != "" {
					continue
				}
			} else {
				b := &idleBody{body: resp.Body, cancel: cancel}
				b.timer = time.AfterFunc(upstreamIdle, b.expire)
				b.timer.Stop()
				resp.Body = b
				return resp, nil
			}
		}

		timer := time.NewTimer(proxyRetryDelay)
		select {
		case <-baseCtx.Done():
			timer.Stop()
			return nil, baseCtx.Err()
		case <-timer.C:
		}
	}
}

// PrewarmConnection issues a lightweight HEAD request through the proxy's
// upstream HTTP client to establish and pool a reusable TLS keep-alive
// connection without downloading the media body (#392).
func PrewarmConnection(ctx context.Context, rawURL string, opts StreamOptions) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("media: unsupported stream URL")
	}
	hdrs, err := validateHTTPHeaders(opts.Headers)
	if err != nil {
		return err
	}
	warmCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(warmCtx, http.MethodHead, rawURL, nil)
	if err != nil {
		return err
	}
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	client := localProxy.client
	if opts.Client != nil {
		client = opts.Client
	}
	resp, err := fetch(client, req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}

type idleBody struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	timer   *time.Timer
	expired atomic.Bool
}

func (b *idleBody) expire() {
	b.expired.Store(true)
	b.cancel()
}

// Read times only its wait for the stream, not the time between reads,
// which is the player's: Media Foundation stops reading while its buffer is
// full.
func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(upstreamIdle)
	n, err := b.body.Read(p)
	b.timer.Stop()
	if err != nil && b.expired.Load() {
		err = errUpstreamIdle
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.body.Close()
	b.cancel()
	return err
}

func validateHTTPHeaders(headers map[string]string) (map[string]string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		if k == "" || strings.ContainsAny(k, "\r\n:") || strings.ContainsAny(v, "\r\n") {
			return nil, errors.New("media: invalid HTTP header")
		}
		out[k] = v
	}
	return out, nil
}

func normalizeLocalSource(source string) (string, bool, error) {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		return source, false, nil
	}
	if strings.HasPrefix(source, "file://") {
		raw := strings.ReplaceAll(strings.TrimPrefix(source, "file://"), `\`, "/")
		if len(raw) >= 2 && raw[1] == ':' {
			return filepath.FromSlash(raw), true, nil
		}
		u, err := url.Parse("file://" + raw)
		if err != nil {
			return "", false, err
		}
		p := u.Path
		if runtime.GOOS == "windows" {
			p = strings.TrimPrefix(p, "/")
		}
		if u.Host != "" {
			p = "//" + u.Host + u.Path
		}
		return filepath.FromSlash(p), true, nil
	}
	return source, true, nil
}

func (p *streamProxy) ensureStarted() error {
	p.mu.RLock()
	addr := p.addr
	p.mu.RUnlock()
	if addr != "" {
		return nil
	}
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.RLock()
	addr = p.addr
	p.mu.RUnlock()
	if addr != "" {
		return nil
	}
	return p.startLocked("")
}

func (p *streamProxy) startLocked(preferAddr string) error {
	listenFn := p.listenFn
	if listenFn == nil {
		listenFn = net.Listen
	}
	if p.listen != "" {
		ln, err := listenFn("tcp", p.listen)
		if err != nil {
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			return err
		}
		srv := p.newServer()
		p.mu.Lock()
		p.ln = ln
		p.srv = srv
		p.addr = ln.Addr().String()
		p.err = nil
		p.mu.Unlock()
		go p.serveWith(srv, ln)
		return nil
	}
	return p.startLoopback(listenFn, preferAddr)
}

// EnsureLoopbackAlive probes the proxy's /_health endpoint with a short
// timeout and rebinds the listener if it is dead (for example after iOS XNU
// reclaims sockets during background suspension), preferring the previous
// port when available.
func (p *streamProxy) EnsureLoopbackAlive() (string, error) {
	p.startMu.Lock()
	defer p.startMu.Unlock()

	p.mu.RLock()
	addr := p.addr
	oldLn := p.ln
	oldSrv := p.srv
	p.mu.RUnlock()

	if addr != "" {
		if err := p.probeAddrWithTimeout(addr, loopbackAliveProbeTimeout); err == nil {
			return addr, nil
		}
		log.Printf("media: loopback proxy %s unreachable, rebinding", addr)
		if oldSrv != nil {
			_ = oldSrv.Close()
		}
		if oldLn != nil {
			_ = oldLn.Close()
		}
		p.mu.Lock()
		p.ln = nil
		p.srv = nil
		p.addr = ""
		p.mu.Unlock()
	}

	if err := p.startLocked(addr); err != nil {
		return "", err
	}
	p.mu.RLock()
	newAddr := p.addr
	p.mu.RUnlock()
	return newAddr, nil
}

// EnsureLoopbackAlive checks that the local loopback proxy answers /_health
// and rebinds its listener if the OS reclaimed the socket.
func EnsureLoopbackAlive() (string, error) {
	return localProxy.EnsureLoopbackAlive()
}

// startLoopback binds the local loopback proxy and self-probes it (#572).
// When Windows WFP filter drivers or widened low ephemeral port ranges stall
// connections to the initial 127.0.0.1:0 socket (requests=0 / 0xc00d0035),
// it falls back to a high-range IPv4 loopback port and then IPv6 [::1]:0,
// adopting the first listener that answers its own /_health probe.
func (p *streamProxy) startLoopback(listenFn func(network, address string) (net.Listener, error), preferAddr string) error {
	type candidate struct {
		network string
		address string
	}
	candidates := make([]candidate, 0, 4)
	if preferAddr != "" {
		netName := "tcp4"
		if h, _, err := net.SplitHostPort(preferAddr); err == nil {
			if ip := net.ParseIP(h); ip != nil && ip.To4() == nil {
				netName = "tcp6"
			}
		}
		candidates = append(candidates, candidate{network: netName, address: preferAddr})
	}
	candidates = append(candidates,
		candidate{network: "tcp4", address: "127.0.0.1:0"},
		candidate{network: "tcp4", address: highLoopbackBindAddr()},
		candidate{network: "tcp6", address: "[::1]:0"},
	)

	var (
		firstLn   net.Listener
		firstSrv  *http.Server
		firstAddr string
		firstErr  error
		attempts  []string
	)
	for i, cand := range candidates {
		ln, err := listenFn(cand.network, cand.address)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			attempts = append(attempts, fmt.Sprintf("%s listen=%v", cand.address, err))
			continue
		}
		addr := ln.Addr().String()
		srv := p.newServer()
		go p.serveWith(srv, ln)

		if probeErr := p.probeAddr(addr); probeErr == nil {
			if firstSrv != nil {
				_ = firstSrv.Close()
			}
			if firstLn != nil {
				_ = firstLn.Close()
			}
			summary := ""
			if i > 0 && len(attempts) > 0 {
				fromAddr := firstAddr
				if fromAddr == "" {
					fromAddr = preferAddr
				}
				summary = fmt.Sprintf("fallback=%s(%s)", addr, strings.Join(attempts, "; "))
				log.Printf("media: loopback proxy fallback from %s to %s (%s)", fromAddr, addr, strings.Join(attempts, "; "))
			}
			p.mu.Lock()
			p.ln = ln
			p.srv = srv
			p.addr = addr
			p.probeSummary = summary
			p.err = nil
			p.mu.Unlock()
			return nil
		} else {
			attempts = append(attempts, fmt.Sprintf("%s=%v", addr, probeErr))
			if firstLn == nil {
				firstLn = ln
				firstSrv = srv
				firstAddr = addr
			} else {
				_ = srv.Close()
				_ = ln.Close()
			}
		}
	}

	if firstLn == nil {
		p.mu.Lock()
		p.err = firstErr
		p.mu.Unlock()
		return firstErr
	}
	summary := fmt.Sprintf("failed(%s)", strings.Join(attempts, "; "))
	p.mu.Lock()
	p.ln = firstLn
	p.srv = firstSrv
	p.addr = firstAddr
	p.probeSummary = summary
	p.err = nil
	p.mu.Unlock()
	log.Printf("media: loopback proxy self-probe failed on all candidates (%s); local firewall or WFP filter driver may be blocking loopback TCP", strings.Join(attempts, "; "))
	return nil
}

func highLoopbackBindAddr() string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "127.0.0.1:0"
	}
	port := 49152 + int(binary.BigEndian.Uint16(b[:]))%15000
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func (p *streamProxy) probeAddr(addr string) error {
	return p.probeAddrWithTimeout(addr, loopbackProbeTimeout)
}

func (p *streamProxy) probeAddrWithTimeout(addr string, timeout time.Duration) error {
	if p.probeFn != nil {
		return p.probeFn(addr)
	}
	return probeLoopbackProxy(addr, timeout)
}

func probeLoopbackProxy(addr string, timeout time.Duration) error {
	if addr == "" {
		return errors.New("proxy stopped")
	}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: (&net.Dialer{
			Timeout: timeout,
		}).DialContext,
	}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: timeout}
	resp, err := c.Get("http://" + addr + loopbackProbePath)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func (p *streamProxy) probeStatus() string {
	p.mu.RLock()
	addr := p.addr
	summary := p.probeSummary
	p.mu.RUnlock()
	if addr == "" {
		return "stopped"
	}
	status := "ok"
	if err := p.probeAddr(addr); err != nil {
		status = err.Error()
	}
	if summary != "" {
		return status + "; startup=" + summary
	}
	return status
}

func (p *streamProxy) listenAddr() string {
	p.mu.RLock()
	addr := p.addr
	p.mu.RUnlock()
	if addr == "" {
		return "<stopped>"
	}
	return addr
}

func (p *streamProxy) newServer() *http.Server {
	return &http.Server{Handler: p, ConnState: func(c net.Conn, s http.ConnState) {
		if s == http.StateNew {
			VideoDiagf("proxy conn from %s", c.RemoteAddr())
		}
	}}
}

func (p *streamProxy) serve(ln net.Listener) {
	p.serveWith(p.newServer(), ln)
}

func (p *streamProxy) serveWith(srv *http.Server, ln net.Listener) {
	_ = srv.Serve(keepAccepting{ln})
}

// keepAccepting keeps a listener accepting past a failed accept. net/http's
// Serve returns at an accept error it does not take for temporary, which on
// Windows is any AcceptEx error but a connection reset: the proxy's address
// then refuses every player for as long as the app runs, and every stream of
// every mode fails (#193).
type keepAccepting struct{ net.Listener }

func (l keepAccepting) Accept() (net.Conn, error) {
	var wait time.Duration
	last := ""
	for {
		c, err := l.Listener.Accept()
		if err == nil || errors.Is(err, net.ErrClosed) {
			return c, err
		}
		if msg := err.Error(); msg != last {
			log.Printf("media: loopback proxy accept: %v", err)
			last = msg
		}
		wait = min(max(2*wait, 5*time.Millisecond), time.Second)
		time.Sleep(wait)
	}
}

func newRouteToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// queryNamesMP3 reports whether rawURL says in its query that it is MP3:
// TikTok's music addresses carry mime_type=audio_mpeg while their server
// answers Content-Type video/mp4.
func queryNamesMP3(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	mt := strings.ToLower(u.Query().Get("mime_type"))
	return mt == "audio_mpeg" || mt == "audio/mpeg"
}

func preflightSources(primary string, fallbacks []string, allowPrivate bool) []string {
	out := make([]string, 0, 1+len(fallbacks))
	seen := map[string]bool{}
	add := func(raw string, checkPrivate bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return
		}
		if checkPrivate && !allowPrivate && isPrivateOrLocalHost(strings.ToLower(u.Hostname())) {
			return
		}
		seen[raw] = true
		out = append(out, raw)
	}
	add(primary, false)
	for _, fb := range fallbacks {
		add(fb, true)
	}
	return out
}

func isRetryablePreflightStatus(code int) bool {
	return code == http.StatusForbidden || code == http.StatusNotFound || code == http.StatusGone || code >= 500
}

func urlExt(rawURL, fallback string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fallback
	}
	ext := strings.ToLower(path.Ext(u.Path))
	switch ext {
	case ".mp4", ".m4v", ".m4a", ".mov", ".m3u8", ".mpd", ".ts", ".m4s", ".aac", ".mp3", ".ogg", ".flac", ".webm", ".mkv", ".key":
		return ext
	default:
		return fallback
	}
}

func inferLiveMediaExt(finalURL, contentType string) string {
	if ext := urlExt(finalURL, ""); ext != "" && ext != ".m3u8" && ext != ".mpd" {
		return ext
	}
	ct := strings.ToLower(contentType)
	switch {
	case strings.Contains(ct, "audio/mpeg"), strings.Contains(ct, "audio/mp3"), queryNamesMP3(finalURL):
		return ".mp3"
	case strings.Contains(ct, "audio/aac"), strings.Contains(ct, "audio/x-aac"):
		return ".aac"
	case strings.Contains(ct, "audio/mp4"), strings.Contains(ct, "audio/x-m4a"):
		return ".m4a"
	case strings.Contains(ct, "audio/ogg"), strings.Contains(ct, "application/ogg"):
		return ".ogg"
	case strings.Contains(ct, "audio/flac"), strings.Contains(ct, "audio/x-flac"):
		return ".flac"
	default:
		return ""
	}
}

func isPlaylistResponse(rawURL, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "mpegurl") || strings.Contains(ct, "x-mpegurl") {
		return true
	}
	return urlExt(rawURL, "") == ".m3u8"
}

func isM3U8Magic(head []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")))
	return bytes.HasPrefix(trimmed, []byte("#EXTM3U"))
}

func isDASHManifestResponse(rawURL, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "dash+xml") {
		return true
	}
	return urlExt(rawURL, "") == ".mpd"
}

func isNonMediaTextHead(contentType string, head []byte) bool {
	if len(head) == 0 {
		return false
	}
	ct := strings.ToLower(contentType)
	if !strings.Contains(ct, "text/plain") && !strings.Contains(ct, "text/html") {
		return false
	}
	s := strings.TrimSpace(string(head[:min(256, len(head))]))
	lower := strings.ToLower(s)
	return strings.HasPrefix(s, "@Headers=") ||
		strings.HasPrefix(lower, "<!doctype html") ||
		strings.HasPrefix(lower, "<html")
}

// singleLineHTTPURL returns s when a spider proxy answers a playlist request
// with a single plain-text http(s) URL instead of a 302 redirect.
func singleLineHTTPURL(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}

// errNotMuxable is why the DASH or SABR bridge cannot serve its tracks as one
// fMP4 stream: a codec the muxer does not carry.
var errNotMuxable = errors.New("media: tracks cannot be muxed into one stream")

// ExposeProxy exposes an HTTP(S) media stream through the local loopback proxy
// so external players (IINA, mpv, PotPlayer, VLC) can play header-protected
// streams without needing player-specific header CLI flags. The stream's
// bytes go through as they are: only its headers are added and Range passed
// on. Call release when the route is no longer needed.
//
// Split DASH and SABR tracks reach the player as one stream with both in
// where the codecs allow: libavformat (mpv, IINA, mpv.net, MPC-HC) decodes
// next to nothing of split HLS renditions from a start mid-way, as --start
// asks (TestExposeProxyDASHPlaysWithBothTracksInFFmpeg).
func ExposeProxy(ctx context.Context, source string, opts StreamOptions, vod bool) (string, func(), error) {
	opts.passthrough = true
	if muxed, ok := muxedForExternal(opts); ok {
		u, release, err := localProxy.registerOptions(ctx, source, muxed, vod)
		if !errors.Is(err, errNotMuxable) {
			return u, release, err
		}
	}
	return localProxy.registerOptions(ctx, source, opts, vod)
}

// PlaylistURLs lets mpv scope --start to one file between two playlists.
// Players taking a single M3U open FromCurrent instead.
type PlaylistURLs struct {
	Before, Current, After, FromCurrent string
}

// ExposePlaylist resolves signed streams only when the external player
// reaches them, including jumps (#591).
func ExposePlaylist(titles []string, start int, at time.Duration, open func(context.Context, int) (string, func(), error)) (PlaylistURLs, func(), error) {
	var urls PlaylistURLs
	if start < 0 || start >= len(titles) {
		return urls, nil, errors.New("media: invalid playlist position")
	}
	addr, err := LoopbackAddr()
	if err != nil {
		return urls, nil, err
	}
	token, err := newRouteToken()
	if err != nil {
		return urls, nil, err
	}
	base := "http://" + addr + "/s/" + token + "/"
	episodeURL := func(i int) string { return base + strconv.Itoa(i+1) + ".mp4" }
	clean := strings.NewReplacer("\r", " ", "\n", " ", "\x00", "")
	lists := make(map[string]string)
	playlist := func(name string, from, to int) string {
		if from == to {
			return ""
		}
		var list strings.Builder
		list.WriteString("#EXTM3U\n")
		for i := from; i < to; i++ {
			fmt.Fprintf(&list, "#EXTINF:-1,%s\n", clean.Replace(titles[i]))
			if i == start && at >= 3*time.Second {
				fmt.Fprintf(&list, "#EXTVLCOPT:start-time=%d\n", at/time.Second)
			}
			fmt.Fprintln(&list, episodeURL(i))
		}
		lists[name] = list.String()
		return base + name
	}
	urls.Before = playlist("before.m3u", 0, start)
	urls.Current = episodeURL(start)
	urls.After = playlist("after.m3u", start+1, len(titles))
	urls.FromCurrent = playlist("series.m3u", start, len(titles))
	ctx, cancel := context.WithCancel(context.Background())
	// Keep the current stream and its neighbours for range requests and
	// prefetch. A long series must not retain every episode's media cache.
	type entry struct {
		index int
		url   string
		close func()
	}
	var mu sync.Mutex
	var recent []entry
	opening := make([]sync.Mutex, len(titles))
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		leaf := path.Base(r.URL.Path)
		if body, ok := lists[leaf]; ok {
			w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
			http.ServeContent(w, r, leaf, time.Time{}, strings.NewReader(body))
			return
		}
		n, err := strconv.Atoi(strings.TrimSuffix(leaf, ".mp4"))
		if err != nil || n < 1 || n > len(titles) || leaf != strconv.Itoa(n)+".mp4" {
			http.NotFound(w, r)
			return
		}
		// A player may probe and open the same episode concurrently.
		opening[n-1].Lock()
		defer opening[n-1].Unlock()
		if ctx.Err() != nil || r.Context().Err() != nil {
			return
		}
		mu.Lock()
		for _, e := range recent {
			if e.index == n {
				mu.Unlock()
				http.Redirect(w, r, e.url, http.StatusTemporaryRedirect)
				return
			}
		}
		mu.Unlock()
		req, stop := context.WithCancel(r.Context())
		defer stop()
		stopCancel := context.AfterFunc(ctx, stop)
		defer stopCancel()
		u, closeStream, err := open(req, n-1)
		if err != nil {
			http.Error(w, "episode unavailable", http.StatusBadGateway)
			return
		}
		if closeStream == nil {
			closeStream = func() {}
		}
		mu.Lock()
		if ctx.Err() != nil {
			mu.Unlock()
			closeStream()
			return
		}
		recent = append(recent, entry{n, u, closeStream})
		if len(recent) > 3 {
			defer recent[0].close()
			recent = recent[1:]
		}
		mu.Unlock()
		http.Redirect(w, r, u, http.StatusTemporaryRedirect)
	}
	localProxy.mu.Lock()
	localProxy.routes[token] = &proxyRoute{ctx: ctx, playlist: handler}
	localProxy.mu.Unlock()
	release := func() {
		localProxy.mu.Lock()
		delete(localProxy.routes, token)
		localProxy.mu.Unlock()
		cancel()
		mu.Lock()
		old := recent
		recent = nil
		mu.Unlock()
		for _, e := range old {
			e.close()
		}
	}
	return urls, release, nil
}

// coreVODPassthrough is true for core API clients whose player handles raw
// hev1 MP4 and MKV directly (e.g. Android TV Media3). Apple AVFoundation on
// iOS needs hev1->hvc1 renaming and MKV-to-fMP4 remuxing, so passthrough stays
// false on iOS while DASH/SABR still mux into single fMP4.
var coreVODPassthrough = runtime.GOOS != "ios"

// ExposeCoreProxy exposes an HTTP(S) media stream for core API clients such as
// Android TV Media3 and iOS AVFoundation. Non-iOS VOD streams delegate to
// ExposeProxy passthrough, while iOS VOD keeps hev1->hvc1 and MKV remuxing
// active (and still muxes split DASH/SABR into a single fMP4); live streams
// keep native HTTP-FLV and endless MPEG-TS to HLS remuxing active.
func ExposeCoreProxy(ctx context.Context, source string, opts StreamOptions, vod bool) (string, func(), error) {
	if vod {
		if coreVODPassthrough {
			return ExposeProxy(ctx, source, opts, true)
		}
		opts.passthrough = false
		if muxed, ok := muxedForExternal(opts); ok {
			u, release, err := localProxy.registerOptions(ctx, source, muxed, true)
			if !errors.Is(err, errNotMuxable) {
				return u, release, err
			}
		}
		return localProxy.registerOptions(ctx, source, opts, true)
	}
	opts.passthrough = false
	return localProxy.registerOptions(ctx, source, opts, false)
}

// muxedForExternal is opts with its DASH or SABR tracks muxed into one fMP4
// stream; false when opts has neither or a live SABR, which muxes not.
func muxedForExternal(opts StreamOptions) (StreamOptions, bool) {
	switch {
	case opts.DASH != nil:
		d := *opts.DASH
		d.ForceMuxedFMP4 = true
		opts.DASH = &d
	case opts.SABR != nil && !opts.SABR.Live:
		s := *opts.SABR
		s.ForceMuxedFMP4, s.ForceMPEGTS = true, false
		opts.SABR = &s
	default:
		return opts, false
	}
	return opts, true
}

// ExposeLANProxy works like ExposeProxy but binds a LAN-reachable listener and
// rewrites playlist URLs using the local IP facing targetHost so LAN DLNA
// renderers can fetch the stream.
func ExposeLANProxy(ctx context.Context, source string, opts StreamOptions, vod bool, targetHost string) (string, func(), error) {
	ip, err := lanIPFor(targetHost)
	if err != nil {
		return "", nil, err
	}
	opts.passthrough = true
	return lanProxy.registerAt(ctx, ip, source, opts, vod)
}

// lanIPFor returns this machine's IPv4 address on the route to targetHost (a
// host or host:port; "" means the SSDP multicast group). Dialing UDP sends
// nothing, it only picks the route.
func lanIPFor(targetHost string) (string, error) {
	host := strings.TrimSpace(targetHost)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		host = "239.255.255.250"
	}
	conn, err := net.Dial("udp", net.JoinHostPort(host, "1900"))
	if err != nil {
		return "", fmt.Errorf("media: no route to %s: %w", host, err)
	}
	defer conn.Close()
	ip := conn.LocalAddr().(*net.UDPAddr).IP.To4()
	if ip == nil {
		return "", fmt.Errorf("media: no IPv4 address on the route to %s", host)
	}
	return ip.String(), nil
}

// register exposes an HTTP(S) media stream through a loopback URL that injects
// the required headers and rewrites HLS playlists without touching disk.
// A lightweight preflight check validates reachability and fails fast on 4xx/5xx.
func (p *streamProxy) register(ctx context.Context, source string, headers map[string]string, vod bool) (string, func(), error) {
	return p.registerOptions(ctx, source, StreamOptions{Headers: headers}, vod)
}

func (p *streamProxy) registerOptions(ctx context.Context, source string, opts StreamOptions, vod bool) (string, func(), error) {
	if p == localProxy {
		SyncLoopbackProxy()
	}
	return p.registerAt(ctx, "", source, opts, vod)
}

// registerAt registers a route whose URLs, its playlists' included, name the
// proxy as host (an IP the player reaches it at) instead of its listen
// address; "" keeps the listen address.
func (p *streamProxy) registerAt(ctx context.Context, host, source string, opts StreamOptions, vod bool) (string, func(), error) {
	if len(opts.DecryptKey) != 0 && len(opts.DecryptKey) != 16 {
		return "", nil, errors.New("media: decrypt key must be 16 bytes")
	}
	hdrs, err := validateHTTPHeaders(opts.Headers)
	if err != nil {
		return "", nil, err
	}
	var sourceHost string
	var sourcePrivate bool
	if opts.DASH == nil && opts.SABR == nil {
		u, err := url.Parse(source)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "", nil, errors.New("media: unsupported stream URL")
		}
		sourceHost = strings.ToLower(u.Hostname())
		sourcePrivate = isPrivateOrLocalHost(sourceHost)
	}
	if err := p.ensureStarted(); err != nil {
		return "", nil, err
	}
	p.mu.RLock()
	addr := p.addr
	p.mu.RUnlock()
	if host != "" {
		_, port, _ := net.SplitHostPort(addr)
		addr = net.JoinHostPort(host, port)
	}
	token, err := newRouteToken()
	if err != nil {
		return "", nil, err
	}
	var signKey [32]byte
	if _, err := rand.Read(signKey[:]); err != nil {
		return "", nil, err
	}

	client := p.client
	if opts.Client != nil {
		client = opts.Client
	}
	routeCtx, routeCancel := context.WithCancel(context.Background())
	route := &proxyRoute{
		addr:          addr,
		originSource:  source,
		source:        source,
		sourceHost:    sourceHost,
		sourcePrivate: sourcePrivate,
		signKey:       signKey,
		headers:       hdrs,
		client:        client,
		filterAds:     opts.FilterAds && vod,
		h5e:           cctvH5ESource(source),
		sessionID:     hex.EncodeToString(signKey[:]),
		live:          !vod,
		passthrough:   opts.passthrough,
		ctx:           routeCtx,
		cancel:        routeCancel,

		segmentAudio: opts.onSegmentAudio,
	}
	if opts.SplitAudio && vod && splitAudioSupported && !opts.passthrough && len(opts.DecryptKey) == 0 && opts.DASH == nil && opts.SABR == nil {
		route.split = &hlsSplit{ctx: routeCtx}
	}

	if opts.DASH != nil {
		probeCtx, probeDL, stopProbe := withIdleDeadline(ctx, dashInitIdle, dashInitMax)
		defer stopProbe()
		dp, derr := newDASHPlan(probeCtx, client, opts.DASH, hdrs, func(n int) {
			probeDL.bump()
			route.noteBytes(n)
		})
		if derr != nil {
			derr = probeDL.mapErr(derr)
			routeCancel()
			return "", nil, derr
		}
		dp.setOnBytes(route.noteBytes)
		route.dash = dp
		p.mu.Lock()
		p.routes[token] = route
		p.mu.Unlock()

		var once sync.Once
		release := func() {
			once.Do(func() {
				p.mu.Lock()
				delete(p.routes, token)
				p.mu.Unlock()
				routeCancel()
			})
		}
		u := fmt.Sprintf("http://%s/s/%s/stream.m3u8", addr, token)
		route.setPlayerURL(u)
		return u, release, nil
	}

	if opts.SABR != nil {
		// No deadline over the whole: before a video starts YouTube may hold it
		// back as long as the ad it would have shown, 24 s and more (measured
		// 2026-11-30), and each request has its own timeouts.
		sp, serr := newSABRPlan(ctx, routeCtx, client, opts.SABR, hdrs)
		if serr != nil {
			routeCancel()
			return "", nil, serr
		}
		route.sabr = sp
		if opts.SABR.Live {
			go sp.followLive(routeCtx)
		}
		p.mu.Lock()
		p.routes[token] = route
		p.mu.Unlock()

		var once sync.Once
		release := func() {
			once.Do(func() {
				p.mu.Lock()
				delete(p.routes, token)
				p.mu.Unlock()
				routeCancel()
			})
		}
		u := fmt.Sprintf("http://%s/s/%s/stream.m3u8", addr, token)
		route.setPlayerURL(u)
		return u, release, nil
	}

	fallbackExt := ".mp4"
	if !vod {
		fallbackExt = ".m3u8"
	}
	ext := urlExt(source, fallbackExt)
	cands := preflightSources(source, opts.FallbackSources, sourcePrivate)
	setRouteSource := func(cand string) {
		source = cand
		ext = urlExt(cand, fallbackExt)
		route.originSource = cand
		route.setSource(cand)
		if u, perr := url.Parse(cand); perr == nil {
			h := strings.ToLower(u.Hostname())
			route.sourceHost = h
			route.sourcePrivate = isPrivateOrLocalHost(h)
		}
	}

	if len(opts.DecryptKey) == 16 {
		keyCopy := append([]byte(nil), opts.DecryptKey...)
		var (
			probeCtx   context.Context
			stopProbe  func()
			cencClient *http.Client
			plan       *cencPlan
			lastErr    error
		)
		for _, cand := range cands {
			setRouteSource(cand)
			pCtx, pDL, pStop := withIdleDeadline(ctx, cencPreflightIdle, cencPreflightMax)
			candClient := client
			if vod && !opts.SourceReader && os.Getenv("MYDOUYIN_NO_HEAD_CACHE") != "1" {
				route.vodCache = defaultVODCache.newRoute(0)
				route.vodCache.onBytes = route.noteBytes
				candClient = wrapClientWithVODCache(client, route.vodCache)
			} else {
				candClient = wrapClientWithProgress(client, nil, route.noteBytes)
			}
			probeClient := wrapClientWithProgress(candClient, pDL.bump, func(int) {
				pDL.bump()
			})
			p, perr := newCENCPlan(pCtx, probeClient, cand, hdrs, keyCopy)
			if perr == nil {
				plan = p
				probeCtx = pCtx
				stopProbe = pStop
				cencClient = candClient
				break
			}
			lastErr = pDL.mapErr(perr)
			pStop()
			route.vodCache.Close()
			route.vodCache = nil
			if ctx.Err() != nil {
				break
			}
		}
		if plan == nil {
			route.vodCache.Close()
			routeCancel()
			return "", nil, lastErr
		}
		defer stopProbe()
		plan.client = cencClient
		route.plan = plan
		if ext == ".m3u8" || ext == "" {
			ext = ".mp4"
		}
		if opts.SplitMP4Audio && splitAudioSupported && vod && !opts.SourceReader && !plan.fragmented {
			// The head newCENCPlan read holds the moov: decrypting it takes
			// no request.
			if n := int64(len(plan.lookupCachedPrefix(0, mp4SplitMaxHead))); n > 0 {
				if body, err := plan.openRange(probeCtx, 0, n-1); err == nil {
					head, err := io.ReadAll(body)
					body.Close()
					if err == nil && int64(len(head)) == n {
						route.mp4 = newMP4Split(route, head, plan.totalSize, plan.openRange)
					}
				}
			}
		}
	} else {
		// Preflight check: verify the stream is reachable before starting the native
		// player, and cache the initial HLS playlist so the player's first GET is free.
		var (
			probeCtx     context.Context
			probeDL      *idleDeadline
			stopProbe    func()
			detach       func() bool
			resp         *http.Response
			wantManifest bool
			lastErr      error
		)
		for _, cand := range cands {
			candExt := urlExt(cand, fallbackExt)
			candWantManifest := candExt == ".m3u8" || candExt == ".mpd"
			pCtx, pDL, pStop := withIdleDeadline(ctx, vodPreflightIdle, vodPreflightMax)
			probeClient := wrapClientWithProgress(client, pDL.bump, func(int) {
				pDL.bump()
			})
			// The request lives with the route, so that a VOD's body can outlast
			// the preflight (headRest); until detached, the probe's deadline ends it.
			rCtx, rCancel := context.WithCancel(routeCtx)
			rDetach := context.AfterFunc(pCtx, rCancel)
			req, rerr := http.NewRequestWithContext(rCtx, http.MethodGet, cand, nil)
			if rerr != nil {
				rDetach()
				rCancel()
				pStop()
				lastErr = rerr
				continue
			}
			for k, v := range hdrs {
				req.Header.Set(k, v)
			}
			// Native live playback sniffs this response and keeps reading it
			// after detecting TS or FLV. A one-byte range prevents both.
			if !candWantManifest {
				if vod && opts.preloadHead {
					req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", vodHeadCacheSize-1))
				} else if vod {
					req.Header.Set("Range", "bytes=0-")
				} else if route.passthrough {
					req.Header.Set("Range", "bytes=0-0")
				}
			}
			r, ferr := fetch(probeClient, req)
			if ferr != nil {
				lastErr = pDL.mapErr(ferr)
				rDetach()
				rCancel()
				pStop()
				if ctx.Err() != nil {
					break
				}
				continue
			}
			pDL.bump()
			if r.StatusCode < 200 || r.StatusCode >= 300 {
				status := r.StatusCode
				r.Body.Close()
				rDetach()
				rCancel()
				pStop()
				if status == http.StatusForbidden {
					lastErr = ErrSourceForbidden
				} else {
					lastErr = fmt.Errorf("media: HTTP %d", status)
				}
				if !isRetryablePreflightStatus(status) || ctx.Err() != nil {
					break
				}
				continue
			}
			setRouteSource(cand)
			wantManifest = candWantManifest
			probeCtx, probeDL, stopProbe = pCtx, pDL, pStop
			detach = rDetach
			resp = r
			break
		}
		if resp == nil {
			routeCancel()
			return "", nil, lastErr
		}
		defer stopProbe()
		br := bufio.NewReaderSize(resp.Body, 64<<10)
		resp.Body = struct {
			io.Reader
			io.Closer
		}{br, resp.Body}
		peek64, _ := br.Peek(64)
		if !route.passthrough {
			// An FLV, live or not, whatever its address says, which only
			// its first bytes tell.
			if sig, _ := br.Peek(9); isFLVHeader(sig) {
				plan, ferr := newFLVPlan(probeCtx, routeCtx, client, source, hdrs, resp, vod, detach)
				if ferr != nil {
					routeCancel()
					return "", nil, ferr
				}
				if !vod && opts.LiveDelay > 0 {
					plan.setDelay(opts.LiveDelay)
				}
				route.flv = plan
				ext = ".m3u8"
			} else if !vod {
				// A live MPEG-TS, which plays only cut into HLS, as a live
				// FLV does (#30). Peek returns what there is of a shorter
				// body, as a playlist's.
				if sig, _ := br.Peek(3 * tsPacketSize); isTSStart(sig) {
					plan, terr := newTSLivePlan(probeCtx, routeCtx, client, source, hdrs, resp, detach, opts.mfRawMP2)
					if terr != nil {
						routeCancel()
						return "", nil, terr
					}
					if opts.LiveDelay > 0 {
						plan.setDelay(opts.LiveDelay)
					}
					route.flv = plan
					ext = ".m3u8"
				}
			}
		}
		if !vod && opts.LiveDelay > 0 {
			route.liveDelay = ClampLiveDelay(opts.LiveDelay)
			route.liveDelayStart = time.Now()
			if route.flv == nil {
				route.hlsDelays = newHLSDelayStore(route.liveDelay)
			}
		}
		ct := resp.Header.Get("Content-Type")
		if route.flv != nil {
			// newFLVPlan has the body.
		} else if isDASHManifestResponse(resp.Request.URL.String(), ct) {
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes+1))
			resp.Body.Close()
			if rerr != nil {
				routeCancel()
				return "", nil, rerr
			}
			if len(body) > maxPlaylistBytes {
				routeCancel()
				return "", nil, errors.New("media: DASH manifest too large")
			}
			dashSrc, perr := parseMPD(body, resp.Request.URL)
			if perr != nil {
				routeCancel()
				return "", nil, perr
			}
			dashCtx, dashDL, stopDash := withIdleDeadline(ctx, dashInitIdle, dashInitMax)
			dp, derr := newDASHPlan(dashCtx, client, dashSrc, hdrs, func(n int) {
				dashDL.bump()
				route.noteBytes(n)
			})
			stopDash()
			if derr != nil {
				derr = dashDL.mapErr(derr)
				routeCancel()
				return "", nil, derr
			}
			dp.setOnBytes(route.noteBytes)
			route.dash = dp
			ext = ".m3u8"
		} else if isPlaylistResponse(resp.Request.URL.String(), ct) || isM3U8Magic(peek64) {
			ext = ".m3u8"
			playlistURL := resp.Request.URL
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes+1))
			resp.Body.Close()
			if rerr != nil {
				routeCancel()
				return "", nil, rerr
			}
			if len(body) > maxPlaylistBytes {
				routeCancel()
				return "", nil, errors.New("media: playlist too large")
			}
			trimmed := strings.TrimSpace(string(body))
			if !strings.HasPrefix(trimmed, "#EXTM3U") {
				if nextURL := singleLineHTTPURL(trimmed); nextURL != "" {
					req2, err2 := http.NewRequestWithContext(probeCtx, http.MethodGet, nextURL, nil)
					if err2 == nil {
						for k, v := range hdrs {
							req2.Header.Set(k, v)
						}
						if resp2, err2 := fetch(client, req2); err2 == nil {
							if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
								if body2, rerr2 := io.ReadAll(io.LimitReader(resp2.Body, maxPlaylistBytes+1)); rerr2 == nil && len(body2) <= maxPlaylistBytes {
									body = body2
									trimmed = strings.TrimSpace(string(body2))
									playlistURL = resp2.Request.URL
									route.setSource(resp2.Request.URL.String())
								}
							}
							resp2.Body.Close()
						}
					}
				}
			}
			if !strings.HasPrefix(trimmed, "#EXTM3U") {
				routeCancel()
				return "", nil, errors.New("media: invalid HLS playlist")
			}
			playlistText := string(body)
			if route.filterAds {
				playlistText, _ = filterM3U8Ads(playlistText)
			}
			if route.split != nil {
				playlistText = route.split.master(playlistText)
				route.split.observe(playlistText, playlistURL)
			}
			if route.hlsDelays != nil {
				playlistText = route.hlsDelays.apply(playlistText, playlistURL)
			}
			rewritten := route.rewritePlaylist(probeCtx, playlistText, playlistURL, addr, token)
			route.cachedBody = []byte(rewritten)
			route.cachedType = "application/vnd.apple.mpegurl"
			route.cachedAt = time.Now()
		} else if vod && !wantManifest {
			if urlExt(source, "") == "" && (strings.Contains(strings.ToLower(ct), "audio/mpeg") || queryNamesMP3(source)) {
				ext = ".mp3"
			}
			noHeadCache := opts.SourceReader || os.Getenv("MYDOUYIN_NO_HEAD_CACHE") == "1"
			canMP4Split := opts.SplitMP4Audio && splitAudioSupported && !route.passthrough && !noHeadCache &&
				resp.StatusCode == http.StatusPartialContent && (wholeResponse(resp) || opts.preloadHead) && resp.Header.Get("Content-Encoding") == ""
			tryMP4Split := canMP4Split && ext == ".mp4"
			probeRange := !noHeadCache && resp.Header.Get("Content-Encoding") == "" &&
				(resp.ContentLength <= 0 || resp.ContentLength > vodHeadCacheSize && net.ParseIP(resp.Request.URL.Hostname()).IsLoopback())
			if resp.StatusCode == http.StatusPartialContent {
				total, hasTotal := parseContentRangeTotal(resp.Header.Get("Content-Range"))
				headReader := &progressReader{r: resp.Body, onBytes: func(n int) {
					probeDL.bump()
					route.noteBytes(n)
				}}
				headFrom := time.Now()
				head, rerr := io.ReadAll(io.LimitReader(headReader, vodHeadCacheSize))
				headTook := time.Since(headFrom)
				if rerr == nil && len(head) > 0 && hasTotal && total > 0 {
					if shouldNormalizeMP4MIME(source, ct, ext, head) {
						ct = "video/mp4"
						ext = ".mp4"
						tryMP4Split = canMP4Split
					}
					// A seek near a block's end waits for its prefix. If that alone can
					// exhaust splitMute, keep audio and video on the same reader (#522).
					block := min(int64(mp4SplitBlock), total-int64(len(head)))
					route.slowMP4 = tryMP4Split && block > 0 && headTook*time.Duration(block) > splitMute*time.Duration(len(head))
					if route.slowMP4 {
						tryMP4Split = false
					}
					if tryMP4Split && !opts.preloadHead {
						_, head = mp4ProgressiveMoov(head, uint64(total), headReader, preflightReach(probeCtx, len(head), headTook))
					}
					route.headData = head
					route.headTotal = total
					route.headType = ct
					route.headETag = resp.Header.Get("ETag")
					route.headMod = resp.Header.Get("Last-Modified")
					route.headRanges = true
					// Follow any redirect target so subsequent tail reads hit the final CDN node directly.
					if finalURL := resp.Request.URL.String(); finalURL != "" {
						route.setSource(finalURL)
					}
					if !opts.preloadHead && int64(len(head)) < total && wholeResponse(resp) && detach() {
						route.headRest, route.headRestAt = resp.Body, int64(len(head))
					}
				}
				if route.headRest == nil {
					resp.Body.Close()
				}
			} else if resp.StatusCode == http.StatusOK && (probeRange || resp.ContentLength > 0 && resp.ContentLength <= vodHeadCacheSize) {
				headReader := &progressReader{r: resp.Body, onBytes: func(n int) {
					probeDL.bump()
					route.noteBytes(n)
				}}
				limit := int64(vodHeadCacheSize)
				if probeRange {
					limit = int64(br.Buffered()) // use only what the initial sniff already read
				}
				head, rerr := io.ReadAll(io.LimitReader(headReader, limit))
				resp.Body.Close()
				total := resp.ContentLength
				if probeRange && rerr == nil && len(head) > 0 {
					total = route.probeRangeSize(probeCtx, total)
				}
				if rerr == nil && len(head) > 0 && int64(len(head)) <= total && (probeRange || int64(len(head)) == total) {
					if shouldNormalizeMP4MIME(source, ct, ext, head) {
						ct = "video/mp4"
						ext = ".mp4"
					}
					route.headData = head
					route.headTotal = total
					route.headType = ct
					route.headETag = resp.Header.Get("ETag")
					route.headMod = resp.Header.Get("Last-Modified")
					route.rangeProbed = probeRange
					route.headRanges = probeRange || strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes")
				}
			} else {
				resp.Body.Close()
			}
			if isNonMediaTextHead(route.headType, route.headData) {
				route.dropHeadRest()
				routeCancel()
				return "", nil, errors.New("media: upstream returned non-media text instead of video")
			}
			if !route.passthrough && isMKVHeader(route.headData) {
				// A deadline of its own: a netdisk MKV's Tracks and Cues can
				// take more than what the preflight's has left.
				mkvCtx, mkvCancel := context.WithTimeout(ctx, mkvProbeTimeout)
				plan, merr := newMKVPlanWithAudio(mkvCtx, routeCtx, client, route.currentSource(), hdrs, route.headData, route.headTotal, opts.AudioTrack)
				mkvCancel()
				if errors.Is(merr, ErrNeedsExternalPlayer) {
					route.dropHeadRest()
					routeCancel()
					return "", nil, merr
				}
				if merr == nil {
					route.mkvPlan = plan
					route.dropHeadRest()
					route.headData = nil
					route.headTotal = 0
					ext = ".m3u8"
				}
			}
			if route.mkvPlan == nil && !noHeadCache && route.headRanges && route.headTotal > 0 && len(route.headData) > 0 {
				route.vodCache = defaultVODCache.newRoute(route.headTotal)
				route.vodCache.onBytes = route.noteBytes
				route.vodCache.put(0, route.headData)
			}
			if route.mkvPlan == nil && rewriteHEV1 && !route.passthrough {
				patchHEV1InPlace(route.headData)
			}
			if noHeadCache {
				// The compatibility download needs one fresh, complete body.
				// The diagnostic switch also compares playback without the cache (#40).
				route.dropHeadRest()
				route.headData, route.headTotal = nil, 0
			}
			if tryMP4Split && route.mkvPlan == nil && route.headRanges {
				route.mp4 = newMP4Split(route, route.headData, route.headTotal, route.openMP4Range)
			}
			VideoDiagf("proxy preflight HTTP %d head=%d total=%d headRest=%v", resp.StatusCode, len(route.headData), route.headTotal, route.headRest != nil)
		} else {
			if isNonMediaTextHead(ct, peek64) {
				resp.Body.Close()
				routeCancel()
				return "", nil, errors.New("media: upstream returned non-media text instead of stream")
			}
			finalURL := resp.Request.URL.String()
			if !vod && ext == ".m3u8" && urlExt(source, "") == "" {
				ext = inferLiveMediaExt(finalURL, ct)
			}
			if !vod && ct != "" {
				route.liveType = ct
			}
			if finalURL != "" && finalURL != source {
				route.setSource(finalURL)
			}
			if !vod && resp.ContentLength < 0 && detach() {
				route.liveEndless = true
				if len(peek64) > 0 {
					// Drain the already-peeked bytes from br so liveRest continues right after liveHead.
					head := make([]byte, len(peek64))
					if _, rerr := io.ReadFull(resp.Body, head); rerr == nil {
						route.liveHead = head
					}
				}
				route.liveRest = resp.Body
			} else {
				resp.Body.Close()
			}
		}
		if route.headRest != nil || route.slowMP4 {
			context.AfterFunc(routeCtx, route.dropHeadRest)
		}
		if route.liveRest != nil {
			context.AfterFunc(routeCtx, route.dropLiveRest)
		}
	}

	if ext != ".m3u8" || route.flv != nil || route.mkvPlan != nil || route.plan != nil {
		route.split = nil
	}
	p.mu.Lock()
	p.routes[token] = route
	p.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.routes, token)
			p.mu.Unlock()
			route.vodCache.Close()
			routeCancel()
		})
	}
	u := fmt.Sprintf("http://%s/s/%s/stream%s", addr, token, ext)
	route.setPlayerURL(u)
	return u, release, nil
}

// routeOf returns the route proxyURL names, if it is still registered.
func (p *streamProxy) routeOf(proxyURL string) *proxyRoute {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil
	}
	token, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/s/"), "/")
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.routes[token]
}

// MKVTracksForProxy returns the playable audio tracks, active audio track
// number, and embedded text subtitle tracks of an active MKV loopback route.
func MKVTracksForProxy(proxyURL string) (audio []AudioTrack, activeAudio uint64, subs []SubtitleTrack) {
	if r := localProxy.routeOf(proxyURL); r != nil && r.mkvPlan != nil {
		return r.mkvPlan.trackInfo()
	}
	return nil, 0, nil
}

// MKVSubtitleAtForProxy returns the active embedded subtitle text at at for
// trackNum on an active MKV loopback route.
func MKVSubtitleAtForProxy(proxyURL string, trackNum uint64, at time.Duration) string {
	if r := localProxy.routeOf(proxyURL); r != nil && r.mkvPlan != nil {
		return r.mkvPlan.subtitleAt(trackNum, at)
	}
	return ""
}

// MKVSubtitleCuesForProxy returns a copy of all embedded subtitle cues
// collected so far for trackNum on an active MKV loopback route.
func MKVSubtitleCuesForProxy(proxyURL string, trackNum uint64) []SubtitleCue {
	if r := localProxy.routeOf(proxyURL); r != nil && r.mkvPlan != nil {
		return r.mkvPlan.subtitleCues(trackNum)
	}
	return nil
}

func isPlaylistLeaf(leaf string) bool {
	leaf = strings.ToLower(strings.TrimSpace(leaf))
	return strings.HasSuffix(leaf, ".m3u8") || strings.HasSuffix(leaf, ".m3u")
}

func (p *streamProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == loopbackProbePath {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Expected path: /s/<token>/<file>
	trimmed := strings.TrimPrefix(r.URL.Path, "/s/")
	slash := strings.IndexByte(trimmed, '/')
	if slash <= 0 || trimmed == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	token := trimmed[:slash]
	leaf := trimmed[slash+1:]

	p.mu.RLock()
	route := p.routes[token]
	p.mu.RUnlock()
	if route == nil {
		http.NotFound(w, r)
		return
	}
	route.requests.Add(1)
	if !isPlaylistLeaf(leaf) {
		route.mediaRequests.Add(1)
	}
	if route.playlist != nil {
		route.playlist(w, r)
		return
	}
	if route.dash != nil {
		reqCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(route.ctx, cancel)
		defer stop()
		route.dash.serve(reqCtx, w, r, leaf)
		return
	}
	if route.sabr != nil {
		reqCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(route.ctx, cancel)
		defer stop()
		route.sabr.serve(reqCtx, w, r, leaf)
		return
	}
	if route.mkvPlan != nil {
		reqCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(route.ctx, cancel)
		defer stop()
		route.mkvPlan.serve(reqCtx, w, r, leaf)
		return
	}
	if route.flv != nil {
		reqCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(route.ctx, cancel)
		defer stop()
		route.flv.serve(reqCtx, w, r, leaf)
		return
	}

	if route.mp4 != nil && route.mp4.serve(w, r, leaf) {
		return
	}
	if leaf == "audio.ts" && route.split != nil {
		reqCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(route.ctx, cancel)
		defer stop()
		route.serveSplitAudio(reqCtx, w, r)
		return
	}

	if leaf == "init.mp4" {
		route.mu.Lock()
		hevc := route.hevcRemux
		route.mu.Unlock()
		if hevc == nil || len(hevc.initMP4) == 0 {
			http.NotFound(w, r)
			return
		}
		serveBytesWithRange(w, r, "video/mp4", hevc.initMP4)
		return
	}

	var remuxPlan *tsFMP4Plan
	if leaf == "seg.m4s" {
		route.mu.Lock()
		remuxPlan = route.hevcRemux
		route.mu.Unlock()
	}

	var target string
	isRoot := strings.HasPrefix(leaf, "stream")
	var segByteRange string
	if isRoot {
		if route.plan != nil {
			reqCtx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(route.ctx, cancel)
			defer stop()
			route.plan.serve(reqCtx, w, r)
			return
		}
		if len(route.headData) > 0 && route.headTotal > 0 && (route.mp4 == nil || !route.mp4.failed.Load()) {
			if p.serveCachedHead(w, r, route) {
				return
			}
		}
		VideoDiagf("proxy %s range=%q cachedHead=false", r.Method, r.Header.Get("Range"))
		target = route.currentSource()
		if r.Method == http.MethodGet {
			route.mu.Lock()
			body, ct, at := route.cachedBody, route.cachedType, route.cachedAt
			route.cachedBody = nil
			route.mu.Unlock()
			if len(body) > 0 && time.Since(at) < 5*time.Second {
				w.Header().Set("Content-Type", ct)
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(body)
				return
			}
		}
	} else {
		enc := r.URL.Query().Get("u")
		raw, err := base64.RawURLEncoding.DecodeString(enc)
		if err != nil {
			http.Error(w, "bad target", http.StatusBadRequest)
			return
		}
		target = string(raw)
		segByteRange = r.URL.Query().Get("br")
		if segByteRange != "" && !validByteRangeSpec(segByteRange) {
			http.Error(w, "bad byte range", http.StatusBadRequest)
			return
		}
		if !route.verifyTargetRange(target, segByteRange, r.URL.Query().Get("s")) {
			http.Error(w, "forbidden target", http.StatusForbidden)
			return
		}
	}

	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		http.Error(w, "forbidden scheme", http.StatusForbidden)
		return
	}
	if !strings.HasPrefix(leaf, "stream") && !route.allowSubTarget(u) {
		http.Error(w, "forbidden target", http.StatusForbidden)
		return
	}

	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(route.ctx, cancel)
	defer stop()

	if route.split != nil && route.split.current() == splitOn && r.Method == http.MethodGet && leaf == "seg.ts" {
		// The picture alone, cut from the segment audio.ts plays the sound of.
		ts, err := route.split.segment(target, route.fetchTS)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if route.split.accept(ts) && r.Header.Get(subtitleAudioHeader) == "" {
			ts = stripTS(ts, false)
		}
		serveBytesWithRange(w, r, "video/mp2t", ts)
		return
	}

	if route.h5e && leaf == "seg.ts" && r.Method == http.MethodGet {
		route.serveH5ESegment(reqCtx, w, r, target)
		return
	}

	if remuxPlan != nil {
		// Fetch the upstream MPEG-TS segment (or declared #EXT-X-BYTERANGE slice) and remux into fMP4 (moof+mdat).
		upReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		route.applyHeaders(upReq.Header, upReq.URL)
		if segByteRange != "" {
			upReq.Header.Set("Range", "bytes="+segByteRange)
		}
		resp, err := fetch(route.client, upReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			http.Error(w, fmt.Sprintf("upstream HTTP %d", resp.StatusCode), http.StatusBadGateway)
			return
		}
		tsBytes, err := io.ReadAll(io.LimitReader(&progressReader{r: resp.Body, onBytes: route.noteBytes}, maxTSSegmentSize+1))
		if err != nil || len(tsBytes) > maxTSSegmentSize {
			http.Error(w, "segment read failed", http.StatusBadGateway)
			return
		}
		seqIdx, _ := strconv.Atoi(r.URL.Query().Get("seq"))
		if seqIdx < 0 {
			seqIdx = 0
		}
		route.sampleSegmentAudio(tsBytes, "ts")
		fmp4, err := remuxTSToFMP4(tsBytes, uint32(seqIdx+1), remuxPlan)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		serveBytesWithRange(w, r, "video/iso.segment", fmp4)
		return
	}

	method := r.Method
	if method != http.MethodHead {
		method = http.MethodGet
	}
	if isRoot && route.liveEndless {
		ct := route.liveType
		if ct == "" {
			ct = "application/octet-stream"
		}
		if method == http.MethodHead {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			return
		}
		// AVFoundation probes progressive URLs with GET Range: bytes=0-1 before
		// opening the real live stream (Icy-Metadata: 1). Answer the probe
		// immediately from the preflight head bytes without consuming liveRest
		// or opening another upstream connection.
		if strings.TrimSpace(r.Header.Get("Range")) == "bytes=0-1" && len(route.liveHead) > 0 {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(route.liveHead)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
			if _, rest := route.takeLiveRest(); rest != nil {
				defer rest.Close()
				stopLive := context.AfterFunc(reqCtx, func() { _ = rest.Close() })
				defer stopLive()
				copyLiveFlushing(w, &progressReader{r: rest, onBytes: route.noteBytes})
			}
			return
		}
		if head, rest := route.takeLiveRest(); rest != nil {
			defer rest.Close()
			stopLive := context.AfterFunc(reqCtx, func() { _ = rest.Close() })
			defer stopLive()
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if len(head) > 0 {
				_, _ = w.Write(head)
				route.noteBytes(len(head))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
			}
			copyLiveFlushing(w, &progressReader{r: rest, onBytes: route.noteBytes})
			return
		}
	}
	var resp *http.Response
	if isRoot {
		extra := http.Header{}
		if !route.liveEndless {
			for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
				if v := r.Header.Get(h); v != "" {
					extra.Set(h, v)
				}
			}
		}
		resp, err = route.fetchRoot(reqCtx, method, extra)
	} else {
		var upReq *http.Request
		upReq, err = http.NewRequestWithContext(reqCtx, method, target, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		route.applyHeaders(upReq.Header, upReq.URL)
		for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
			if v := r.Header.Get(h); v != "" {
				upReq.Header.Set(h, v)
			}
		}
		resp, err = fetch(route.client, upReq)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	body := io.Reader(resp.Body)
	if method == http.MethodGet && leaf == "seg.ts" && wholeResponse(resp) && !route.hasByteRange.Load() && !route.hasEncryption.Load() {
		br := bufio.NewReaderSize(resp.Body, tsDisguisePeek)
		head, _ := br.Peek(tsDisguisePeek)
		// Cloudflare in front of such a CDN at times gzips the segment
		// even for a Range request that did not ask for it (2026-12-01).
		gz := bytes.HasPrefix(head, []byte{0x1f, 0x8b, 0x08})
		if off := tsStart(head); gz || off > 0 || (off == 0 && strings.HasPrefix(strings.ToLower(ct), "image/")) {
			// MPEG-TS behind a fake image header: the player would take it
			// for a picture. Serve the bare TS, sized, for the player's own
			// Range (Media Foundation asks for "bytes=0-").
			data, err := io.ReadAll(io.LimitReader(br, maxTSSegmentSize+1))
			if err == nil && gz {
				var zr *gzip.Reader
				if zr, err = gzip.NewReader(bytes.NewReader(data)); err == nil {
					data, err = io.ReadAll(io.LimitReader(zr, maxTSSegmentSize+1))
					off = tsStart(data[:min(len(data), tsDisguisePeek)])
				}
			}
			if err != nil || len(data) > maxTSSegmentSize {
				http.Error(w, "segment read failed", http.StatusBadGateway)
				return
			}
			if off < 0 {
				serveBytesWithRange(w, r, ct, data)
				return
			}
			route.sampleSegmentAudio(data[off:], "ts")
			serveBytesWithRange(w, r, "video/mp2t", data[off:])
			return
		}
		body = br
	}
	if kind := segmentAudioKind(leaf); kind != "" && method == http.MethodGet && wholeResponse(resp) && !route.hasEncryption.Load() && route.claimSegmentAudio() {
		body = &segmentTee{r: body, buf: make([]byte, 0, segmentAudioMax), kind: kind, done: route.segmentAudio}
	}
	if method == http.MethodGet && resp.StatusCode >= 200 && resp.StatusCode < 300 && isPlaylistResponse(resp.Request.URL.String(), ct) {
		body, rerr := io.ReadAll(io.LimitReader(body, maxPlaylistBytes+1))
		if rerr != nil || len(body) > maxPlaylistBytes {
			http.Error(w, "playlist read failed", http.StatusBadGateway)
			return
		}
		playlistText := string(body)
		if route.filterAds {
			playlistText, _ = filterM3U8Ads(playlistText)
		}
		if route.split != nil {
			playlistText = route.split.master(playlistText)
			route.split.observe(playlistText, resp.Request.URL)
		}
		if route.hlsDelays != nil {
			playlistText = route.hlsDelays.apply(playlistText, resp.Request.URL)
		}
		playlistAddr := route.addr
		if p.listen == "" {
			if cur := p.listenAddr(); cur != "<stopped>" {
				playlistAddr = cur
			}
		}
		rewritten := route.rewritePlaylist(reqCtx, playlistText, resp.Request.URL, playlistAddr, token)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Content-Length", strconv.Itoa(len(rewritten)))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, rewritten)
		return
	}

	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if isRoot && route.headType == "video/mp4" && strings.HasPrefix(strings.ToLower(ct), "image/") {
		ct = "video/mp4"
		w.Header().Set("Content-Type", ct)
	} else if leaf == "seg.ts" && (route.hasByteRange.Load() || route.hasEncryption.Load()) && strings.HasPrefix(strings.ToLower(ct), "image/") {
		ct = "video/mp2t"
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	if isRoot && route.live && resp.StatusCode == http.StatusOK && resp.ContentLength < 0 {
		w.Header().Set("Accept-Ranges", "none")
	}
	w.WriteHeader(resp.StatusCode)
	if method == http.MethodGet {
		body = &progressReader{r: body, onBytes: route.noteBytes}
		if route.renamesHEV1(r.URL.Path, ct) {
			pw := &hev1PatchWriter{dst: w}
			_, _ = io.Copy(pw, body)
			_ = pw.Flush()
			return
		}
		if route.live && resp.ContentLength < 0 {
			copyLiveFlushing(w, body)
			return
		}
		_, _ = io.Copy(w, body)
	}
}

func copyLiveFlushing(w http.ResponseWriter, body io.Reader) {
	fl, ok := w.(http.Flusher)
	if !ok {
		_, _ = io.Copy(w, body)
		return
	}
	fl.Flush()
	buf := make([]byte, 8<<10)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			fl.Flush()
		}
		if rerr != nil {
			return
		}
	}
}

func segmentAudioKind(leaf string) string {
	switch leaf {
	case "seg.ts":
		return "ts"
	case "seg.aac":
		return "adts"
	}
	return ""
}

// claimSegmentAudio reports whether a segment served now should go to
// segmentAudio: at most one every segmentAudioEvery.
func (route *proxyRoute) claimSegmentAudio() bool {
	if route.segmentAudio == nil {
		return false
	}
	now := time.Now().UnixNano()
	last := route.segmentAudioAt.Load()
	return now-last >= int64(segmentAudioEvery) && route.segmentAudioAt.CompareAndSwap(last, now)
}

// sampleSegmentAudio hands a copy of data's head to segmentAudio when one
// is due, without waiting for it.
func (route *proxyRoute) sampleSegmentAudio(data []byte, kind string) {
	if route.claimSegmentAudio() {
		go route.segmentAudio(append([]byte(nil), data[:min(len(data), segmentAudioMax)]...), kind)
	}
}

// segmentTee copies the first cap(buf) bytes read through it and hands them
// to done, on a goroutine of its own, once it has them or the body ends.
type segmentTee struct {
	r    io.Reader
	buf  []byte
	kind string
	done func([]byte, string)
}

func (t *segmentTee) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if t.buf != nil {
		t.buf = append(t.buf, p[:min(n, cap(t.buf)-len(t.buf))]...)
		if len(t.buf) == cap(t.buf) || err != nil {
			go t.done(t.buf, t.kind)
			t.buf = nil
		}
	}
	return n, err
}

// tsDisguisePeek is how far into an HLS segment a fake image header may run.
const tsDisguisePeek = 64 << 10

// wholeResponse reports that resp carries the whole file: a 200, or a 206
// whose range runs from its first byte to its last.
func wholeResponse(resp *http.Response) bool {
	if resp.StatusCode == http.StatusOK {
		return true
	}
	if resp.StatusCode != http.StatusPartialContent {
		return false
	}
	var first, last, total int64
	n, _ := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &first, &last, &total)
	return n == 3 && first == 0 && last == total-1
}

// tsStart finds where MPEG-TS begins in a segment some sites disguise as a
// JPEG or PNG by prepending an image: three packets in a row must start
// with the sync byte. It returns -1 when the data is not TS.
func tsStart(data []byte) int {
	for i := 0; i+2*tsPacketSize < len(data); i++ {
		if data[i] == 0x47 && data[i+tsPacketSize] == 0x47 && data[i+2*tsPacketSize] == 0x47 {
			return i
		}
	}
	return -1
}

func isMP4Magic(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	box := string(head[4:8])
	return box == "ftyp" || box == "styp"
}

func shouldNormalizeMP4MIME(rawURL, contentType, ext string, head []byte) bool {
	if !isMP4Magic(head) {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "image/") {
		return true
	}
	switch urlExt(rawURL, "") {
	case ".mp4", ".m4v", ".m4a", ".mov":
		return false
	default:
		return ext != ".mp4" || (!strings.HasPrefix(ct, "video/") && !strings.HasPrefix(ct, "audio/"))
	}
}

func isMP4Content(urlPath, contentType string) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "mp4") || strings.Contains(ct, "quicktime") || ct == "" || ct == "application/octet-stream" {
		return true
	}
	ext := strings.ToLower(path.Ext(urlPath))
	return ext == ".mp4" || ext == ".m4v" || ext == ".mov"
}

// rewriteHEV1 renames HEVC sample entries for AVFoundation, which
// hardware-decodes hvc1/dvh1 but not the hev1/dvhe FFmpeg writes by default.
var rewriteHEV1 = runtime.GOOS == "darwin" || runtime.GOOS == "ios"

// renamesHEV1 reports whether a response of this route is renamed on its way.
func (route *proxyRoute) renamesHEV1(urlPath, contentType string) bool {
	return rewriteHEV1 && !route.passthrough && isMP4Content(urlPath, contentType)
}

// sampleEntryRenames maps the HEVC sample entries that may carry parameter
// sets in band to the ones that keep them in the sample entry.
var sampleEntryRenames = map[string]string{"hev1": "hvc1", "dvhe": "dvh1"}

const (
	stsdHead       = 12 // "stsd" + version/flags + entry_count
	maxStsdEntries = 16
	maxSampleEntry = 64 << 10
)

// patchHEV1InPlace renames, in every stsd box of buf, each of its
// entry_count sample entries that is hev1 to hvc1 and dvhe to dvh1. It
// returns how much of buf it is done with: past that lies an stsd whose
// entries run on beyond buf, or the start of one buf cuts short, which a
// streaming caller holds back for the bytes that follow.
func patchHEV1InPlace(buf []byte) (done int) {
	done = max(0, len(buf)-3)
	for from := 0; ; {
		k := bytes.Index(buf[from:], []byte("stsd"))
		if k < 0 {
			return done
		}
		i := from + k
		from = i + 4
		if i+stsdHead > len(buf) {
			return min(done, i)
		}
		if binary.BigEndian.Uint32(buf[i+4:]) != 0 {
			continue
		}
		count := binary.BigEndian.Uint32(buf[i+8:])
		if count == 0 || count > maxStsdEntries {
			continue
		}
		off := i + stsdHead
		for range count {
			if off+8 > len(buf) {
				return min(done, i)
			}
			size := binary.BigEndian.Uint32(buf[off:])
			if size < 8 || size > maxSampleEntry {
				break
			}
			if to, ok := sampleEntryRenames[string(buf[off+4:off+8])]; ok {
				copy(buf[off+4:off+8], to)
			}
			off += int(size)
		}
	}
}

// hev1PatchWriter streams bytes to dst through patchHEV1InPlace, holding
// back an stsd until all its sample entries have arrived.
type hev1PatchWriter struct {
	dst io.Writer
	buf []byte
}

func (p *hev1PatchWriter) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	done := patchHEV1InPlace(p.buf)
	if done == 0 {
		return len(b), nil
	}
	if _, err := p.dst.Write(p.buf[:done]); err != nil {
		return 0, err
	}
	p.buf = append(p.buf[:0], p.buf[done:]...)
	return len(b), nil
}

func (p *hev1PatchWriter) Flush() error {
	if len(p.buf) == 0 {
		return nil
	}
	_, err := p.dst.Write(p.buf)
	p.buf = p.buf[:0]
	return err
}

// serveCachedHead serves HEAD and initial Range/GET requests directly from the
// preflight head buffer in RAM, seamlessly streaming any uncached tail from
// upstream when a request starts inside the buffer and extends beyond it.
func (p *streamProxy) serveCachedHead(w http.ResponseWriter, r *http.Request, route *proxyRoute) (served bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	// MYDOUYIN_VIDEO_DIAG: when the bytes past the head came, and from where.
	t0 := time.Now()
	restState := "none"
	var headWrite, tailFirst time.Duration
	var fromRest, fromFallback int64
	if VideoDiag() {
		defer func() {
			if served {
				VideoDiagf("proxy %s range=%q cachedHead=true headRest=%s headWriteMs=%d tailFirstByteMs=%d bytesFromHeadRest=%d bytesFromFallback=%d",
					r.Method, r.Header.Get("Range"), restState, headWrite.Milliseconds(), tailFirst.Milliseconds(), fromRest, fromFallback)
			}
		}()
	}
	// Let conditional requests pass through to upstream.
	if r.Header.Get("If-Range") != "" || r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
		return false
	}
	total := route.headTotal
	headLen := int64(len(route.headData))
	start, end, partial, ok := parseSingleByteRange(r.Header.Get("Range"), total)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	writeMeta := func(reqLen int64) {
		if route.headType != "" {
			w.Header().Set("Content-Type", route.headType)
		}
		if route.headRanges {
			w.Header().Set("Accept-Ranges", "bytes")
		}
		if route.headETag != "" {
			w.Header().Set("ETag", route.headETag)
		}
		if route.headMod != "" {
			w.Header().Set("Last-Modified", route.headMod)
		}
		w.Header().Set("Content-Length", strconv.FormatInt(reqLen, 10))
		w.Header().Set("Cache-Control", "no-store")
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}
	if r.Method == http.MethodHead {
		writeMeta(end - start + 1)
		return true
	}
	reqLen := end - start + 1
	if route.vodCache != nil {
		return p.serveVODCached(w, r, route, start, end, reqLen, writeMeta, t0, &restState, &headWrite, &tailFirst, &fromRest, &fromFallback)
	}
	if start >= headLen {
		return false
	}
	if end < headLen {
		writeMeta(reqLen)
		_, _ = w.Write(route.headData[start : end+1])
		return true
	}
	if !route.headRanges {
		return false
	}
	// Stream cached head bytes immediately (0 ms TTFB), then the tail: the
	// preflight's connection where it still runs on, else a request of its own.
	// A moov at the end of the file has its stsd in the tail, so the head
	// goes through the renamer too: an stsd may straddle the two.
	writeMeta(reqLen)
	out := io.Writer(w)
	if route.renamesHEV1(r.URL.Path, route.headType) {
		pw := &hev1PatchWriter{dst: w}
		defer pw.Flush()
		out = pw
	}
	if _, err := out.Write(route.headData[start:headLen]); err != nil {
		return true
	}
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	headWrite = time.Since(t0)
	pos := headLen
	if rest := route.takeHeadRest(); rest != nil {
		restState, tailFirst = "used", time.Since(t0)
		stopRest := context.AfterFunc(r.Context(), func() { rest.Close() })
		n, _ := io.CopyN(out, &progressReader{r: rest, onBytes: route.noteBytes}, end-pos+1)
		stopRest()
		rest.Close()
		pos += n
		fromRest = n
		// Short of end, the upstream dropped the connection while it
		// waited, or the player left: ask again from where it got to.
		if pos > end || r.Context().Err() != nil {
			return true
		}
		restState = "dropped"
	}
	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(route.ctx, cancel)
	defer stop()

	resp, err := route.fetchRoot(reqCtx, http.MethodGet, http.Header{
		"Range": {fmt.Sprintf("bytes=%d-%d", pos, end)},
	})
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	tailFirst = time.Since(t0)
	countedBody := &progressReader{r: resp.Body, onBytes: route.noteBytes}
	if resp.StatusCode == http.StatusPartialContent {
		fromFallback, _ = io.CopyN(out, countedBody, end-pos+1)
	} else if resp.StatusCode == http.StatusOK {
		if _, err := io.CopyN(io.Discard, countedBody, pos); err == nil {
			fromFallback, _ = io.CopyN(out, countedBody, end-pos+1)
		}
	}
	return true
}

// serveVODCached serves a Range/GET request from route.vodCache, seamlessly
// filling any uncached holes from headRest or upstream and caching every raw
// upstream byte read along the way (#392).
func (p *streamProxy) serveVODCached(
	w http.ResponseWriter,
	r *http.Request,
	route *proxyRoute,
	start, end, reqLen int64,
	writeMeta func(int64),
	t0 time.Time,
	restState *string,
	headWrite, tailFirst *time.Duration,
	fromRest, fromFallback *int64,
) bool {
	headLen := int64(len(route.headData))
	var (
		headersSent bool
		out         io.Writer = w
		pw          *hev1PatchWriter
		buf         [32 << 10]byte
	)
	defer func() {
		if pw != nil {
			_ = pw.Flush()
		}
	}()
	ensureHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		writeMeta(reqLen)
		if route.renamesHEV1(r.URL.Path, route.headType) {
			pw = &hev1PatchWriter{dst: w}
			out = pw
		}
	}
	streamAndCache := func(src io.Reader, pos *int64, limitEnd int64, counter *int64) (complete bool, writeErr bool) {
		fl, canFlush := w.(http.Flusher)
		for *pos <= limitEnd {
			want := min(int64(len(buf)), limitEnd-*pos+1)
			n, err := src.Read(buf[:want])
			if n > 0 {
				ensureHeaders()
				route.noteBytes(n)
				chunk := buf[:n]
				route.vodCache.put(*pos, chunk)
				if _, werr := out.Write(chunk); werr != nil {
					return false, true
				}
				if canFlush {
					fl.Flush()
				}
				*pos += int64(n)
				*counter += int64(n)
			}
			if err != nil {
				// A body may hand back its last bytes with io.EOF.
				return *pos > limitEnd, false
			}
		}
		return true, false
	}

	pos := start
	for pos <= end {
		if cached := route.vodCache.readPrefix(pos, end-pos+1); len(cached) > 0 {
			first := !headersSent
			ensureHeaders()
			if _, err := out.Write(cached); err != nil {
				return true
			}
			pos += int64(len(cached))
			if first {
				*headWrite = time.Since(t0)
				if pos <= end {
					if fl, ok := w.(http.Flusher); ok {
						fl.Flush()
					}
				}
			}
			continue
		}

		if pos == headLen || route.slowMP4 {
			if rest := route.resumeHead(pos); rest != nil {
				*restState, *tailFirst = "used", time.Since(t0)
				stop := context.AfterFunc(r.Context(), func() { rest.Close() })
				complete, writeErr := streamAndCache(rest, &pos, end, fromRest)
				if stop() {
					if complete && route.slowMP4 {
						route.keepHead(rest, pos)
					} else {
						rest.Close()
					}
				}
				if writeErr || pos > end || r.Context().Err() != nil {
					return true
				}
				*restState = "dropped"
				continue
			}
		}

		holeEnd := route.vodCache.nextHoleEnd(pos, end)
		// A bounded preload has no open response. Re-establish sequential
		// reading when playback crosses its prefix, never for random seeks.
		resume := route.slowMP4 && pos == headLen && holeEnd == end && end < route.headTotal-1
		span := fmt.Sprintf("bytes=%d-%d", pos, holeEnd)
		if resume {
			span = fmt.Sprintf("bytes=%d-", pos)
		}
		reqCtx, cancel := context.WithCancel(route.ctx)
		stop := context.AfterFunc(r.Context(), cancel)
		resp, err := route.fetchRoot(reqCtx, http.MethodGet, http.Header{
			"Range": {span},
		})
		if err != nil {
			stop()
			cancel()
			if !headersSent {
				http.Error(w, err.Error(), http.StatusBadGateway)
			}
			return true
		}
		*tailFirst = time.Since(t0)
		if route.rangeProbed || resume {
			start, end, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
			VideoDiagf("proxy relay HTTP %d requested=%d-%d returned=%d-%d total=%d", resp.StatusCode, pos, holeEnd, start, end, total)
			if resp.StatusCode != http.StatusPartialContent || !ok || start != pos || total != route.headTotal || end >= total || resp.Header.Get("Content-Encoding") != "" {
				resp.Body.Close()
				stop()
				cancel()
				if !headersSent {
					http.Error(w, "inconsistent upstream range", http.StatusBadGateway)
				}
				return true
			}
			resume = resume && end == total-1
			holeEnd = min(holeEnd, end)
		}
		switch resp.StatusCode {
		case http.StatusPartialContent:
			ensureHeaders()
			ok, _ := streamAndCache(resp.Body, &pos, holeEnd, fromFallback)
			if stop() && ok && resume {
				route.keepHead(&continuedBody{resp.Body, cancel}, pos)
				return true
			}
			_ = resp.Body.Close()
			cancel()
			if !ok {
				return true
			}
		case http.StatusOK:
			if pos > 0 {
				if _, err := io.CopyN(io.Discard, resp.Body, pos); err != nil {
					_ = resp.Body.Close()
					stop()
					cancel()
					if !headersSent {
						http.Error(w, err.Error(), http.StatusBadGateway)
					}
					return true
				}
			}
			ensureHeaders()
			ok, _ := streamAndCache(resp.Body, &pos, holeEnd, fromFallback)
			_ = resp.Body.Close()
			stop()
			cancel()
			if !ok {
				return true
			}
		default:
			code := resp.StatusCode
			_ = resp.Body.Close()
			stop()
			cancel()
			if !headersSent {
				http.Error(w, fmt.Sprintf("upstream HTTP %d", code), http.StatusBadGateway)
			}
			return true
		}
	}
	return true
}

func (r *proxyRoute) signTarget(rawURL string) string {
	return r.signTargetRange(rawURL, "")
}

func (r *proxyRoute) signTargetRange(rawURL, byteRange string) string {
	mac := hmac.New(sha256.New, r.signKey[:])
	_, _ = mac.Write([]byte(rawURL))
	if byteRange != "" {
		_, _ = mac.Write([]byte("\n"))
		_, _ = mac.Write([]byte(byteRange))
	}
	sum := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func (r *proxyRoute) verifyTargetRange(rawURL, byteRange, sig string) bool {
	if rawURL == "" || sig == "" {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(r.signTargetRange(rawURL, byteRange)))
}

func validByteRangeSpec(spec string) bool {
	a, b, ok := strings.Cut(spec, "-")
	if !ok || a == "" || b == "" {
		return false
	}
	start, err1 := strconv.ParseInt(a, 10, 64)
	end, err2 := strconv.ParseInt(b, 10, 64)
	return err1 == nil && err2 == nil && start >= 0 && end >= start
}

func isPrivateOrLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return true
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func (r *proxyRoute) allowSubTarget(u *url.URL) bool {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return false
	}
	if !r.sourcePrivate && isPrivateOrLocalHost(u.Hostname()) {
		return false
	}
	return true
}

func isSensitiveHeader(name string) bool {
	return strings.EqualFold(name, "Authorization") ||
		strings.EqualFold(name, "Cookie") ||
		strings.EqualFold(name, "Proxy-Authorization")
}

// applyHeaders sets the route's headers on a request to target. Credentials
// go only to the source's own host, except that a TikTok route's Cookie goes
// on to TikTok's other hosts over HTTPS: its play address redirects from
// www.tiktok.com to a CDN host that answers 403 without it (#1063).
func (r *proxyRoute) applyHeaders(dst http.Header, target *url.URL) {
	sameHost := target != nil && r.sourceHost != "" && strings.EqualFold(target.Hostname(), r.sourceHost)
	tiktok := target != nil && target.Scheme == "https" && IsTikTokMediaHost(r.sourceHost) && IsTikTokMediaHost(target.Hostname())
	for k, v := range r.headers {
		if !sameHost && isSensitiveHeader(k) && !(tiktok && strings.EqualFold(k, "Cookie")) {
			continue
		}
		dst.Set(k, v)
	}
}

// tiktokDomains are the registrable domains TikTok serves its site and
// media from.
var tiktokDomains = []string{
	"tiktok.com", "tiktokcdn.com", "tiktokcdn-us.com", "tiktokcdn-eu.com",
	"tiktokv.com", "tiktokv.us", "tiktokv.eu", "tiktokw.us", "tiktokw.eu",
}

// IsTikTokMediaHost reports whether host, a URL's Hostname, is one of
// tiktokDomains or a name under one: a DNS name of letters, digits and
// hyphens whose labels are not empty, matched by whole labels, so neither
// eviltiktok.com nor tiktok.com.evil.example is one.
func IsTikTokMediaHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	for _, d := range tiktokDomains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func (r *proxyRoute) rewriteM3U8(body string, base *url.URL, proxyAddr, token string) string {
	rewriteURL := func(raw string) string {
		ref, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return raw
		}
		abs := base.ResolveReference(ref)
		if !r.allowSubTarget(abs) {
			return raw
		}
		absStr := abs.String()
		ext := urlExt(absStr, ".ts")
		enc := base64.RawURLEncoding.EncodeToString([]byte(absStr))
		sig := r.signTarget(absStr)
		return fmt.Sprintf("http://%s/s/%s/seg%s?u=%s&s=%s", proxyAddr, token, ext, enc, sig)
	}

	// RFC 8216 requires #EXT-X-VERSION >= 4 for #EXT-X-BYTERANGE (and >= 6 for
	// #EXT-X-INDEPENDENT-SEGMENTS). Some CDNs emit #EXT-X-VERSION:3 alongside
	// #EXT-X-BYTERANGE, which Apple CoreMedia rejects with error -12642.
	minVersion := 0
	if strings.Contains(body, "#EXT-X-BYTERANGE:") {
		r.hasByteRange.Store(true)
		minVersion = 4
		if strings.Contains(body, "#EXT-X-INDEPENDENT-SEGMENTS") {
			minVersion = 6
		}
	}
	hasVersionTag := strings.Contains(body, "#EXT-X-VERSION:")

	var out strings.Builder
	out.Grow(len(body) + 256)
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), maxPlaylistBytes)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			out.WriteByte('\n')
		case trimmed == "#EXTM3U" && minVersion > 0 && !hasVersionTag:
			out.WriteString("#EXTM3U\n")
			fmt.Fprintf(&out, "#EXT-X-VERSION:%d\n", minVersion)
		case minVersion > 0 && strings.HasPrefix(trimmed, "#EXT-X-VERSION:"):
			vStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "#EXT-X-VERSION:"))
			if v, err := strconv.Atoi(vStr); err == nil && v > 0 && v < minVersion {
				fmt.Fprintf(&out, "#EXT-X-VERSION:%d\n", minVersion)
			} else {
				out.WriteString(line)
				out.WriteByte('\n')
			}
		case strings.HasPrefix(trimmed, "#"):
			if strings.HasPrefix(trimmed, "#EXT-X-BYTERANGE:") {
				r.hasByteRange.Store(true)
			}
			if strings.HasPrefix(trimmed, "#EXT-X-KEY:") && !strings.Contains(strings.ToUpper(trimmed), "METHOD=NONE") {
				r.hasEncryption.Store(true)
			}
			if strings.Contains(line, `URI="`) {
				line = m3u8URIAttr.ReplaceAllStringFunc(line, func(m string) string {
					inner := m[5 : len(m)-1]
					return `URI="` + rewriteURL(inner) + `"`
				})
			}
			out.WriteString(line)
			out.WriteByte('\n')
		default:
			out.WriteString(rewriteURL(trimmed))
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// LoopbackAddr starts the loopback proxy if it is not running and returns
// the host:port it listens on, which the TV core reports as mediaBaseUrl.
func LoopbackAddr() (string, error) {
	if err := localProxy.ensureStarted(); err != nil {
		return "", err
	}
	localProxy.mu.RLock()
	addr := localProxy.addr
	localProxy.mu.RUnlock()
	return addr, nil
}
