package hg

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/hg/hgsign"
	"douyin/internal/media"
	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

const (
	pathPlaybackV5     = defaultV5PlayerPath
	pathPlaybackLegacy = defaultLegacyPath
)

// PlaybackAttempt records one gateway-rejected (empty HTTP 200) playback route
// probe for diagnostics and error classification.
type PlaybackAttempt struct {
	Route        PlaybackRoute
	Path         string
	HTTPStatus   int
	BodyLen      int
	LogID        string
	ServerTiming string
}

// PlaybackGatewayError reports that local playback routes returned empty HTTP
// 200 responses. It wraps sdk.ErrAnonymousLimited without forcing device resets.
type PlaybackGatewayError struct {
	EpisodeID        string
	Attempts         []PlaybackAttempt
	allEmpty         bool
	transientFailure bool
	deviceID         string
}

func (e *PlaybackGatewayError) Error() string {
	if e == nil {
		return "hg: playback gateway returned empty response"
	}
	parts := make([]string, 0, len(e.Attempts))
	for _, a := range e.Attempts {
		s := fmt.Sprintf("%s(http=%d,len=%d", a.Route, a.HTTPStatus, a.BodyLen)
		if a.LogID != "" {
			s += ",logid=" + a.LogID
		}
		if a.ServerTiming != "" {
			s += ",timing=" + a.ServerTiming
		}
		s += ")"
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return fmt.Sprintf("hg: playback gateway empty response for episode %s", e.EpisodeID)
	}
	return fmt.Sprintf("hg: playback gateway empty response for episode %s: %s", e.EpisodeID, strings.Join(parts, ", "))
}

func (e *PlaybackGatewayError) Unwrap() error {
	return sdk.ErrAnonymousLimited
}

func (e *PlaybackGatewayError) LastLogID() string {
	if e == nil {
		return ""
	}
	for i := len(e.Attempts) - 1; i >= 0; i-- {
		if id := strings.TrimSpace(e.Attempts[i].LogID); id != "" {
			return id
		}
	}
	return ""
}

type playbackPassResult struct {
	pb                 Playback
	err                error
	contentUnavailable bool
}

func (c *Client) resolveLocalPlayback(ctx context.Context, episodeID string, contentType int, cfg PlaybackConfig) (Playback, error) {
	dev, err := c.fallbackIdentity(ctx)
	if err != nil {
		return Playback{}, err
	}
	if pb, ok := c.batch.take(episodeID, dev.DeviceID, cfg, time.Now()); ok {
		return pb, nil
	}
	if contentType == ContentTypePUGC {
		res := c.runPlaybackPass(ctx, dev, episodeID, strconv.Itoa(ContentTypePUGC), 1, cfg, true)
		if res.err == nil {
			c.noteContentType(episodeID, ContentTypePUGC)
			return res.pb, nil
		}
		return Playback{}, res.err
	}

	ctKey := strconv.Itoa(ContentTypeMotionComic)
	if contentType > 0 {
		ctKey = strconv.Itoa(contentType)
	}
	res := c.runPlaybackPass(ctx, dev, episodeID, ctKey, 0, cfg, false)
	if res.err == nil {
		if contentType > 0 {
			c.noteContentType(episodeID, contentType)
		}
		return res.pb, nil
	}
	if ctx.Err() != nil {
		return Playback{}, ctx.Err()
	}
	if !res.contentUnavailable {
		return Playback{}, res.err
	}

	pugcRes := c.runPlaybackPass(ctx, dev, episodeID, strconv.Itoa(ContentTypePUGC), 1, cfg, true)
	if pugcRes.err == nil {
		c.noteContentType(episodeID, ContentTypePUGC)
		return pugcRes.pb, nil
	}
	if ctx.Err() != nil {
		return Playback{}, ctx.Err()
	}
	return Playback{}, cmp.Or(pugcRes.err, res.err)
}

type playbackRouteOpts struct {
	// osPlayer requests the lowest device tier and OS-player compatibility
	// flags (device_level=0, use_os_player=true, player_so_load=0) when the
	// default pass only yielded undecodable bytevc2 streams (#486).
	osPlayer bool
	ids      []string
}

const (
	routeCooldownEmpty = 30 * time.Second
	routeCooldownError = 5 * time.Second
)

type routeHealthState struct {
	lastSuccess   time.Time
	cooldownUntil time.Time
}

// playbackRouteHealth tracks per-route success and transient failure cooldowns
// within a Client so subsequent episodes try healthy routes first without
// dropping fallback routes when every route is degraded.
type playbackRouteHealth struct {
	mu     sync.Mutex
	states map[PlaybackRoute]routeHealthState
}

func (h *playbackRouteHealth) reset() {
	h.mu.Lock()
	h.states = nil
	h.mu.Unlock()
}

func (h *playbackRouteHealth) recordSuccess(route PlaybackRoute, now time.Time) {
	h.mu.Lock()
	if h.states == nil {
		h.states = make(map[PlaybackRoute]routeHealthState)
	}
	h.states[route] = routeHealthState{lastSuccess: now}
	h.mu.Unlock()
}

func (h *playbackRouteHealth) recordFailure(route PlaybackRoute, now time.Time, empty bool) {
	h.mu.Lock()
	if h.states == nil {
		h.states = make(map[PlaybackRoute]routeHealthState)
	}
	st := h.states[route]
	cooldown := routeCooldownError
	if empty {
		cooldown = routeCooldownEmpty
	}
	st.cooldownUntil = now.Add(cooldown)
	h.states[route] = st
	h.mu.Unlock()
}

func (h *playbackRouteHealth) order(configured []PlaybackRoute, now time.Time) []PlaybackRoute {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(configured) <= 1 || len(h.states) == 0 {
		return configured
	}
	type ranked struct {
		route PlaybackRoute
		idx   int
		st    routeHealthState
		cool  bool
	}
	items := make([]ranked, len(configured))
	for i, r := range configured {
		st := h.states[r]
		items[i] = ranked{route: r, idx: i, st: st, cool: st.cooldownUntil.After(now)}
	}
	slices.SortStableFunc(items, func(a, b ranked) int {
		if a.cool != b.cool {
			if !a.cool {
				return -1
			}
			return 1
		}
		if !a.cool {
			// Among healthy routes, prefer the most recently succeeded route.
			if !a.st.lastSuccess.Equal(b.st.lastSuccess) {
				if a.st.lastSuccess.After(b.st.lastSuccess) {
					return -1
				}
				return 1
			}
		} else {
			// Among cooled-down routes, try the one closest to recovery first.
			if !a.st.cooldownUntil.Equal(b.st.cooldownUntil) {
				if a.st.cooldownUntil.Before(b.st.cooldownUntil) {
					return -1
				}
				return 1
			}
		}
		return cmp.Compare(a.idx, b.idx)
	})
	out := make([]PlaybackRoute, len(items))
	for i, it := range items {
		out[i] = it.route
	}
	return out
}

func (c *Client) runPlaybackPass(ctx context.Context, dev deviceIdentity, episodeID, ctKey string, idType int, cfg PlaybackConfig, isPUGC bool) playbackPassResult {
	routes := c.routeHealth.order(cfg.resolvedRoutes(), time.Now())
	prof := cfg.SignProfile()

	var (
		attempts         []PlaybackAttempt
		lastErr          error
		contentMissing   bool
		transientFailure bool
		skipToLegacy     bool
		// undecodable is a route's answer in codecs no system player decodes
		// (video_tab sends bytevc2, #141), kept in case every route answers so.
		undecodable     *Playback
		codecRetries    []PlaybackRoute
		fallbackAPIURLs []string
	)
	recordFallbackAPI := func(rawURL string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL != "" && !slices.Contains(fallbackAPIURLs, rawURL) {
			fallbackAPIURLs = append(fallbackAPIURLs, rawURL)
		}
	}

	for _, route := range routes {
		if err := ctx.Err(); err != nil {
			return playbackPassResult{err: err}
		}
		if skipToLegacy && route != RouteLegacy {
			continue
		}

		var opts playbackRouteOpts
		if (route == RouteV5Player || route == RouteV5) && !isPUGC {
			opts.ids = c.playbackIDs(episodeID, ctKey)
		}
		raw, attempt, err := c.doPlaybackRoute(ctx, dev, route, episodeID, ctKey, idType, cfg, prof, opts)
		if err != nil {
			if ctx.Err() != nil {
				return playbackPassResult{err: ctx.Err()}
			}
			if isTerminalPlaybackError(err) {
				return playbackPassResult{err: err}
			}
			c.routeHealth.recordFailure(route, time.Now(), false)
			transientFailure = transientFailure || isNetworkError(err) || attempt.HTTPStatus >= 500
			lastErr = err
			continue
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			log.Printf("hg: playback empty 200 ep=%s route=%s path=%s logid=%q timing=%q",
				episodeID, attempt.Route, attempt.Path, attempt.LogID, attempt.ServerTiming)
			c.routeHealth.recordFailure(route, time.Now(), true)
			attempts = append(attempts, attempt)
			continue
		}

		parseCT := ctKey
		if route == RouteLegacy {
			parseCT = ""
		}
		models, perr := parsePlaybackModels(raw, parseCT)
		var pb Playback
		var fbURL string
		if perr == nil {
			pb, fbURL, perr = models.episode(episodeID, len(opts.ids) > 1)
		}
		if len(opts.ids) > 1 && perr != nil && !isTerminalPlaybackError(perr) {
			// A missing neighbour can invalidate the entire batch.
			raw, attempt, err = c.doPlaybackRoute(ctx, dev, route, episodeID, ctKey, idType, cfg, prof, playbackRouteOpts{})
			if err != nil {
				if isTerminalPlaybackError(err) {
					return playbackPassResult{err: err}
				}
				transientFailure = transientFailure || isNetworkError(err) || attempt.HTTPStatus >= 500
				lastErr = err
				continue
			}
			opts.ids = nil
			pb, fbURL, perr = parseFallbackPlaybackWithAPI(raw, parseCT, episodeID)
		}
		if perr == nil {
			if HasDecodableStream(pb) {
				if len(opts.ids) > 1 {
					c.batch = newPlaybackBatch(models, opts.ids[1:], dev.DeviceID, cfg)
				}
				c.routeHealth.recordSuccess(route, time.Now())
				return playbackPassResult{pb: pb}
			}
			log.Printf("hg: playback ep=%s route=%s has no decodable stream, trying the next route", episodeID, attempt.Route)
			c.routeHealth.recordFailure(route, time.Now(), false)
			if undecodable == nil {
				pbCopy := pb
				undecodable = &pbCopy
			}
			codecRetries = append(codecRetries, route)
			recordFallbackAPI(fbURL)
			continue
		}
		if isTerminalPlaybackError(perr) {
			return playbackPassResult{err: perr}
		}
		if errors.Is(perr, sdk.ErrContentUnavailable) {
			contentMissing = true
			lastErr = perr
			// Health ordering can put legacy or video_tab first. Neither
			// receives the V5 content type, so a miss cannot rule it out.
			if route != RouteV5Player && route != RouteV5 {
				continue
			}
			if !isPUGC {
				break
			}
			// Under PUGC a V5 miss leaves legacy video_id_type=1.
			skipToLegacy = true
			continue
		}
		lastErr = perr
	}

	if err := ctx.Err(); err != nil {
		return playbackPassResult{err: err}
	}

	// If routes answered only with undecodable bytevc2 streams, try two
	// targeted codec-negotiation passes before giving up (#486):
	//  1. Request OS-player compatibility once per route that returned a
	//     model. Never retry an empty response for codec negotiation.
	//  2. Query video_model.fallback_api (ByteDance VOD fplay) with
	//     codec_type=3 (bytevc1/HEVC), preserving its signed query params.
	if undecodable != nil {
		for _, route := range codecRetries {
			if err := ctx.Err(); err != nil {
				return playbackPassResult{err: err}
			}
			raw, _, err := c.doPlaybackRoute(ctx, dev, route, episodeID, ctKey, idType, cfg, prof, playbackRouteOpts{osPlayer: true})
			if isTerminalPlaybackError(err) {
				return playbackPassResult{err: err}
			}
			if err != nil || len(bytes.TrimSpace(raw)) == 0 {
				continue
			}
			parseCT := ctKey
			if route == RouteLegacy {
				parseCT = ""
			}
			pb, fbURL, err := parseFallbackPlaybackWithAPI(raw, parseCT, episodeID)
			if isTerminalPlaybackError(err) {
				return playbackPassResult{err: err}
			}
			if err != nil {
				continue
			}
			if HasDecodableStream(pb) {
				c.routeHealth.recordSuccess(route, time.Now())
				return playbackPassResult{pb: pb}
			}
			recordFallbackAPI(fbURL)
		}
		if err := ctx.Err(); err != nil {
			return playbackPassResult{err: err}
		}
		for _, fbURL := range fallbackAPIURLs {
			if pb, err := c.resolveFallbackAPI(ctx, fbURL, episodeID); err == nil && HasDecodableStream(pb) {
				log.Printf("hg: playback ep=%s fallback_api negotiated decodable stream", episodeID)
				return playbackPassResult{pb: pb}
			}
			if err := ctx.Err(); err != nil {
				return playbackPassResult{err: err}
			}
		}
	}

	// Keep empty responses visible alongside unsupported streams (#141).
	// A network failure on another route can explain why fallback failed.
	if len(attempts) > 0 && !contentMissing {
		return playbackPassResult{err: &PlaybackGatewayError{
			EpisodeID: episodeID, Attempts: attempts, deviceID: dev.DeviceID,
			allEmpty: len(attempts) == len(routes), transientFailure: transientFailure,
		}}
	}
	if undecodable != nil {
		return playbackPassResult{pb: *undecodable}
	}
	if lastErr == nil {
		lastErr = errors.New("hg: playback model unavailable")
	}
	return playbackPassResult{err: lastErr, contentUnavailable: contentMissing}
}

func isTerminalPlaybackError(err error) bool {
	return errors.Is(err, sdk.ErrAuthenticationRequired) ||
		errors.Is(err, sdk.ErrChallengeRequired) ||
		errors.Is(err, sdk.ErrRateLimited) ||
		errors.Is(err, sdk.ErrDeviceRejected) ||
		errors.Is(err, sdk.ErrDRMProtected)
}

func (c *Client) doPlaybackRoute(
	ctx context.Context,
	dev deviceIdentity,
	route PlaybackRoute,
	episodeID, ctKey string,
	idType int,
	cfg PlaybackConfig,
	prof hgsign.SignProfile,
	opts playbackRouteOpts,
) ([]byte, PlaybackAttempt, error) {
	path := cfg.PathFor(route)
	if path == "" {
		return nil, PlaybackAttempt{}, fmt.Errorf("hg: unsupported playback route %q", route)
	}
	versionCode := cmp.Or(cfg.VersionCode, defaultPlaybackVersionCode)
	versionName := cmp.Or(cfg.VersionName, defaultPlaybackVersionName)
	now := time.Now().UnixMilli()

	var (
		method    string
		query     string
		headers   map[string]string
		bodyBytes []byte
		gzipped   bool
		err       error
	)

	switch route {
	case RouteV5Player, RouteV5:
		method = http.MethodPost
		ids := opts.ids
		if len(ids) == 0 {
			ids = []string{episodeID}
		}
		deviceLevel := cfg.DeviceLevelValue()
		useOSPlayer := false
		if opts.osPlayer {
			deviceLevel = 0
			useOSPlayer = true
		}
		rawJSON, merr := json.Marshal(map[string]any{
			"biz_param": map[string]any{
				"detail_page_version":       0,
				"device_level":              deviceLevel,
				"disable_digg_stat":         false,
				"disable_video_relate_book": false,
				"need_all_video_definition": true,
				"need_mp4_align":            false,
				"use_os_player":             useOSPlayer,
				"use_server_dns":            false,
				"video_platform":            1024,
			},
			"mixed_video_id_map": map[string][]string{ctKey: ids},
			"dr_scene":           "player",
		})
		if merr != nil {
			return nil, PlaybackAttempt{}, merr
		}
		bodyBytes, err = gzipBytes(rawJSON)
		if err != nil {
			return nil, PlaybackAttempt{}, err
		}
		gzipped = true
		pairs := playbackV5Pairs(dev, versionCode, versionName)
		if opts.osPlayer {
			pairs = setQueryPair(pairs, "player_so_load", "0")
		}
		query, headers, err = hgsign.SignPlaybackV5(pairs, now, bodyBytes, prof, nil)
		if err != nil {
			return nil, PlaybackAttempt{}, err
		}

	case RouteVideoTab:
		method = http.MethodGet
		pairs := playbackVideoTabPairs(dev, episodeID, strconv.Itoa(idType), cfg)
		if opts.osPlayer {
			pairs = setQueryPair(pairs, "device_level", "0")
			pairs = setQueryPair(pairs, "use_os_player", "1")
		}
		query, headers, err = hgsign.SignPlaybackV5(pairs, now, nil, prof, nil)
		if err != nil {
			return nil, PlaybackAttempt{}, err
		}

	case RouteLegacy:
		method = http.MethodPost
		biz := map[string]any{
			"video_id_type":             idType,
			"need_all_video_definition": true,
			"video_platform":            3,
		}
		if opts.osPlayer {
			biz["device_level"] = 0
			biz["use_os_player"] = true
		}
		bodyBytes, err = json.Marshal(map[string]any{
			"video_id":  episodeID,
			"biz_param": biz,
		})
		if err != nil {
			return nil, PlaybackAttempt{}, err
		}
		pairs := playbackLegacyPairs(dev, versionCode, versionName)
		if opts.osPlayer {
			pairs = setQueryPair(pairs, "player_so_load", "0")
		}
		query, headers = hgsign.SignPlaybackLegacy(path, pairs, now, dev.DeviceID, versionName, bodyBytes, prof, nil)

	default:
		return nil, PlaybackAttempt{}, fmt.Errorf("hg: unsupported playback route %q", route)
	}

	c.mu.RLock()
	base, hc := cmp.Or(c.fallbackBase, accountAPIBase), c.fallbackClient
	direct := c.cfg.Direct
	c.mu.RUnlock()
	if hc == nil {
		hc = newFallbackHTTPClient(direct)
	}

	var bodyReader io.Reader
	if bodyBytes != nil {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path+"?"+query, bodyReader)
	if err != nil {
		return nil, PlaybackAttempt{}, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	d := dev.Device.OrDefault()
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s (Linux; U; Android %s; zh_CN; %s; Build/%s; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)",
		appPackage, versionCode, d.OSVersion, d.Model, d.Build))
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json; charset=utf-8,application/x-protobuf")
	}
	if req.Header.Get("x-xs-from-web") == "" {
		req.Header.Set("x-xs-from-web", "0")
	}
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("x-ss-dp", appAID)
	req.Header.Set("lc", "101")
	req.Header.Set("x-reading-request", strconv.FormatInt(now, 10)+"-"+strconv.FormatInt(int64(mrand.Int32()), 10))
	req.Header.Del("Cookie")
	req.Header.Del("x-tt-token")
	req.Header.Del("Authorization")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, PlaybackAttempt{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, PlaybackAttempt{}, fmt.Errorf("%w: playback HTTP %d", sdk.ErrAuthenticationRequired, resp.StatusCode)
	case http.StatusTooManyRequests:
		return nil, PlaybackAttempt{}, fmt.Errorf("%w: playback HTTP %d", sdk.ErrRateLimited, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, PlaybackAttempt{Route: route, Path: path, HTTPStatus: resp.StatusCode}, fmt.Errorf("hg: playback HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, PlaybackAttempt{}, err
	}
	attempt := PlaybackAttempt{
		Route:        route,
		Path:         path,
		HTTPStatus:   resp.StatusCode,
		BodyLen:      len(raw),
		LogID:        strings.TrimSpace(resp.Header.Get("X-Tt-Logid")),
		ServerTiming: strings.TrimSpace(resp.Header.Get("Server-Timing")),
	}
	return raw, attempt, nil
}

func playbackV5Pairs(id deviceIdentity, versionCode, versionName string) [][2]string {
	d := id.Device.OrDefault()
	kind, pad := "phone", "0"
	if d.Pad {
		kind, pad = "pad", "1"
	}
	return [][2]string{
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"_rticket", ""},
		{"cdid", id.CDID},
		{"channel", d.Channel},
		{"aid", appAID},
		{"app_name", appName},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"manifest_version_code", versionCode},
		{"update_version_code", versionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"ac", "wifi"},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", kind},
		{"pv_player", versionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", pad},
		{"iid", id.InstallID},
		{"device_id", id.DeviceID},
	}
}

func playbackVideoTabPairs(id deviceIdentity, episodeID, idType string, cfg PlaybackConfig) [][2]string {
	d := id.Device.OrDefault()
	versionCode := cmp.Or(cfg.VersionCode, defaultPlaybackVersionCode)
	versionName := cmp.Or(cfg.VersionName, defaultPlaybackVersionName)
	return [][2]string{
		{"aid", appAID},
		{"app_name", appName},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"channel", d.Channel},
		{"device_platform", "android"},
		{"device_type", d.Model},
		{"os_version", d.OSVersion},
		{"update_version_code", versionCode},
		{"iid", id.InstallID},
		{"cdid", id.CDID},
		{"device_id", id.DeviceID},
		{"video_id", episodeID},
		{"video_id_type", idType},
		{"device_level", strconv.Itoa(cfg.DeviceLevelValue())},
		{"need_all_video_definition", "1"},
		{"need_mp4_align", "0"},
		{"use_os_player", "0"},
		{"video_platform", "1024"},
		{"source", "0"},
		{"from_video_id", ""},
	}
}

func playbackLegacyPairs(id deviceIdentity, versionCode, versionName string) [][2]string {
	d := id.Device.OrDefault()
	kind, pad := "phone", "0"
	if d.Pad {
		kind, pad = "pad", "1"
	}
	return [][2]string{
		{"iid", id.InstallID},
		{"device_id", id.DeviceID},
		{"ac", "wifi"},
		{"channel", d.Channel},
		{"aid", appAID},
		{"app_name", appName},
		{"cdid", id.CDID},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"manifest_version_code", versionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"update_version_code", versionCode},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", kind},
		{"pv_player", versionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", pad},
		{"openudid", id.OpenUDID},
	}
}

// fallbackIdentity is the anonymous device the SDK registered, registering
// one first if there is none. The server answers an unregistered made-up
// device with an empty body (measured 2026-12-02).
func (c *Client) fallbackIdentity(ctx context.Context) (deviceIdentity, error) {
	c.mu.RLock()
	store, sc := c.profiles, c.sdk
	c.mu.RUnlock()
	id, err := loadDeviceIdentity(ctx, store, func(ctx context.Context) {
		_, _ = sc.SearchCues(ctx)
	})
	if err != nil && ctx.Err() != nil {
		return deviceIdentity{}, ctx.Err()
	}
	return id, err
}

func classifyPlaybackCode(code string) error {
	switch code {
	case "", "0":
		return nil
	case "101000", "101001", "101104", "101109", "101115", "101121", "101137", "101145":
		return fmt.Errorf("%w: code %s", sdk.ErrContentUnavailable, code)
	case "4001", "101009", "101108", "101123":
		return fmt.Errorf("%w: code %s", sdk.ErrAuthenticationRequired, code)
	case "111":
		return fmt.Errorf("%w: code %s", sdk.ErrChallengeRequired, code)
	case "100", "101143", "101144":
		return fmt.Errorf("%w: code %s", sdk.ErrRateLimited, code)
	default:
		return fmt.Errorf("hg: playback code %s", code)
	}
}

func setQueryPair(pairs [][2]string, key, value string) [][2]string {
	out := append([][2]string(nil), pairs...)
	for i := range out {
		if out[i][0] == key {
			out[i][1] = value
			return out
		}
	}
	return append(out, [2]string{key, value})
}

// resolveFallbackAPI queries the signed ByteDance VOD fallback_api URL
// embedded in a bytevc2 video_model, switching codec_type to 3 (bytevc1/HEVC)
// while keeping all other signed query parameters intact (#486).
func (c *Client) resolveFallbackAPI(ctx context.Context, rawURL, episodeID string) (Playback, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !c.allowedFallbackAPIURL(u) {
		return Playback{}, errors.New("hg: invalid fallback_api url")
	}
	q := u.Query()
	q.Set("codec_type", "3")
	u.RawQuery = q.Encode()

	c.mu.RLock()
	hc := c.fallbackClient
	direct := c.cfg.Direct
	c.mu.RUnlock()
	if hc == nil {
		hc = newFallbackHTTPClient(direct)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Playback{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Del("Cookie")
	req.Header.Del("x-tt-token")
	req.Header.Del("Authorization")

	resp, err := hc.Do(req)
	if err != nil {
		return Playback{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Playback{}, fmt.Errorf("hg: fallback_api HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Playback{}, err
	}
	var env struct {
		VideoInfo struct {
			Data json.RawMessage `json:"data"`
		} `json:"video_info"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return Playback{}, err
	}
	body, err := videoModelObject(env.VideoInfo.Data)
	if err != nil {
		return Playback{}, err
	}
	pb, _, err := parseVideoModel(body, 0, episodeID)
	return pb, err
}

func (c *Client) allowedFallbackAPIURL(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	c.mu.RLock()
	fallbackBase := c.fallbackBase
	c.mu.RUnlock()
	if fallbackBase != "" {
		if base, err := url.Parse(fallbackBase); err == nil && base.Host != "" &&
			strings.EqualFold(u.Host, base.Host) && (u.Scheme == "http" || u.Scheme == "https") {
			return true
		}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range []string{".snssdk.com", ".fqnovel.com", ".bytedance.com", ".bytevcloudapi.com", ".toutiaoapi.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// parseFallbackPlayback reads a playback response the way the SDK's parser
// does, keeping the segment ranges and audio backup it drops.
func parseFallbackPlayback(raw []byte, ctKey, episodeID string) (Playback, error) {
	pb, _, err := parseFallbackPlaybackWithAPI(raw, ctKey, episodeID)
	return pb, err
}

func parseFallbackPlaybackWithAPI(raw []byte, ctKey, episodeID string) (Playback, string, error) {
	models, err := parsePlaybackModels(raw, ctKey)
	if err != nil {
		return Playback{}, "", err
	}
	return models.episode(episodeID, false)
}

type playbackModels struct {
	entries, data map[string]json.RawMessage
}

func parsePlaybackModels(raw []byte, ctKey string) (playbackModels, error) {
	var env struct {
		Code     json.RawMessage            `json:"code"`
		Data     map[string]json.RawMessage `json:"data"`
		Message  string                     `json:"message"`
		BaseResp *struct {
			StatusCode int `json:"StatusCode"`
		} `json:"BaseResp"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return playbackModels{}, err
	}
	if code := strings.Trim(string(bytes.TrimSpace(env.Code)), `"`); code != "" && code != "0" {
		return playbackModels{}, classifyPlaybackCode(code)
	}
	if env.BaseResp != nil && (env.BaseResp.StatusCode == 263175 || env.BaseResp.StatusCode == 263176) {
		return playbackModels{}, fmt.Errorf("%w: base status %d", sdk.ErrDeviceRejected, env.BaseResp.StatusCode)
	}
	entry := env.Data
	if vmd, ok := entry["video_model_data"]; ok && nonEmptyJSON(vmd) != nil {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(vmd, &nested); err != nil {
			return playbackModels{}, fmt.Errorf("hg: playback video_model_data is not an object: %w", err)
		}
		entry = nested
	}
	if ctKey != "" {
		if group, ok := entry[ctKey]; ok && nonEmptyJSON(group) != nil {
			var grouped map[string]json.RawMessage
			if err := json.Unmarshal(group, &grouped); err != nil {
				return playbackModels{}, fmt.Errorf("hg: playback group is not an object: %w", err)
			}
			entry = grouped
		}
	}
	return playbackModels{entries: entry, data: env.Data}, nil
}

func (m playbackModels) episode(episodeID string, requireID bool) (Playback, string, error) {
	entry := m.entries
	if _, ok := entry["video_model"]; !ok || requireID {
		row, ok := entry[episodeID]
		if !ok {
			return Playback{}, "", errors.New("hg: playback model missing for requested episode")
		}
		var selected map[string]json.RawMessage
		if err := json.Unmarshal(row, &selected); err != nil {
			return Playback{}, "", fmt.Errorf("hg: playback entry is not an object: %w", err)
		}
		entry = selected
	}
	var envelopeExpiry int64
	for _, fields := range []map[string]json.RawMessage{entry, m.data} {
		for _, name := range []string{"url_expire", "expire_time"} {
			var v flexNum
			if json.Unmarshal(fields[name], &v) == nil && envelopeExpiry == 0 && v > 0 {
				envelopeExpiry = int64(v)
			}
		}
	}
	body, err := videoModelObject(entry["video_model"])
	if err != nil {
		return Playback{}, "", err
	}
	return parseVideoModel(body, envelopeExpiry, episodeID)
}

func parseVideoModel(body []byte, envelopeExpiry int64, episodeID string) (Playback, string, error) {
	var video struct {
		VideoID     flexText         `json:"video_id"`
		Duration    float64          `json:"video_duration"`
		URLExpire   flexNum          `json:"url_expire"`
		ExpireTime  flexNum          `json:"expire_time"`
		KeySeed     string           `json:"key_seed"`
		VideoList   json.RawMessage  `json:"video_list"`
		Dynamic     json.RawMessage  `json:"dynamic_video"`
		FallbackAPI json.RawMessage  `json:"fallback_api"`
		BigThumbs   []media.BigThumb `json:"big_thumbs"` // as Douyin's: read 2026-12-11, 130 frames for a 2:10 episode
	}
	if err := json.Unmarshal(body, &video); err != nil {
		return Playback{}, "", fmt.Errorf("hg: playback model is not JSON: %w", err)
	}
	items, err := videoListItems(video.VideoList)
	if err != nil {
		return Playback{}, "", err
	}

	out := Playback{
		EpisodeID: episodeID,
		VideoID:   string(video.VideoID),
		Duration:  time.Duration(int(video.Duration+0.5)) * time.Second,
		Frames:    media.BigThumbFrames(video.BigThumbs),
	}
	if exp := cmp.Or(int64(video.URLExpire), int64(video.ExpireTime), envelopeExpiry); exp > 0 {
		out.ExpiresAt = time.Unix(exp, 0)
	}
	collect := func(list []videoItem) (streams []Stream, protected int, keyMaterial string) {
		for _, it := range list {
			s := it.stream(video.KeySeed)
			if s.URL == "" {
				continue
			}
			if s.Protected {
				protected++
			}
			if keyMaterial == "" {
				keyMaterial = it.wrappedKey()
			}
			streams = append(streams, s)
		}
		return streams, protected, keyMaterial
	}
	streams, protected, keyMaterial := collect(items)
	// A nonempty video_list may contain only placeholders or bytevc2.
	// Keep each set's audio and protection metadata with its video streams.
	if raw := nonEmptyJSON(video.Dynamic); raw != nil && !HasDecodableStream(Playback{Streams: streams}) {
		var dynamic struct {
			VideoList []videoItem `json:"dynamic_video_list"`
			AudioList []videoItem `json:"dynamic_audio_list"`
		}
		if err := json.Unmarshal(raw, &dynamic); err != nil {
			if len(streams) == 0 {
				return Playback{}, "", fmt.Errorf("hg: playback dynamic model is not JSON: %w", err)
			}
		} else if alt, count, key := collect(dynamic.VideoList); len(streams) == 0 || HasDecodableStream(Playback{Streams: alt}) {
			streams, protected, keyMaterial = alt, count, key
			if len(dynamic.AudioList) > 0 {
				audio := dynamic.AudioList[0]
				out.AudioURL, out.AudioBackupURL = audio.urls(video.KeySeed)
				out.AudioInitRange, out.AudioIndexRange = string(audio.Range.Init), string(audio.Range.Index)
			}
		}
	}
	if len(streams) == 0 {
		return Playback{}, "", errors.New("hg: playback model unavailable")
	}
	out.Streams = streams
	// gear_des_key and check_info alone mark streams that are clear: PUGC
	// MP4s carrying only those have no encv, tenc or senc box (measured
	// 2026-12-02). Explicit encryption markers require a wrapped key.
	if protected == len(out.Streams) {
		if keyMaterial == "" {
			return Playback{}, "", sdk.ErrDRMProtected
		}
		key, err := sdk.ContentKey(&model.Playback{Protected: true, KeyMaterial: keyMaterial})
		if err != nil {
			return Playback{}, "", err
		}
		out.Protected, out.KeyHex = true, key.Hex
	}
	return out, extractFallbackAPIURL(video.FallbackAPI), nil
}

func extractFallbackAPIURL(raw json.RawMessage) string {
	b := nonEmptyJSON(raw)
	if b == nil {
		return ""
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	var obj struct {
		FallbackAPI string `json:"fallback_api"`
	}
	if json.Unmarshal(b, &obj) == nil {
		return strings.TrimSpace(obj.FallbackAPI)
	}
	return ""
}

// videoModelObject unwraps video_model, sent as a JSON string or an object.
func videoModelObject(raw json.RawMessage) ([]byte, error) {
	b := bytes.TrimSpace(raw)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("hg: playback model is not a string: %w", err)
		}
		b = bytes.TrimSpace([]byte(s))
	}
	if len(b) == 0 || b[0] != '{' {
		return nil, errors.New("hg: playback model missing")
	}
	return b, nil
}

// videoListItems reads video_list as an array, or as an object keyed by
// definition in sorted key order.
func videoListItems(raw json.RawMessage) ([]videoItem, error) {
	b := nonEmptyJSON(raw)
	if b == nil {
		return nil, nil
	}
	var list []videoItem
	if err := json.Unmarshal(b, &list); err == nil {
		return list, nil
	}
	var byKey map[string]videoItem
	if err := json.Unmarshal(b, &byKey); err != nil {
		return nil, fmt.Errorf("hg: playback video_list is invalid: %w", err)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]videoItem, 0, len(keys))
	for _, k := range keys {
		it := byKey[k]
		if it.Definition == "" && it.Meta.Definition == "" {
			it.Definition = k
		}
		out = append(out, it)
	}
	return out, nil
}

type videoMeta struct {
	Definition  string `json:"definition"`
	Quality     string `json:"quality"`
	QualityDesc string `json:"quality_desc"`
	Codec       string `json:"codec_type"`
	Width       int    `json:"vwidth"`
	Height      int    `json:"vheight"`
	Bitrate     int64  `json:"bitrate"`
	Size        int64  `json:"size"`
	VType       string `json:"vtype"`
}

// videoItem is one representation. Its resolution fields sit on the item or
// in video_meta.
type videoItem struct {
	videoMeta
	Meta        videoMeta       `json:"video_meta"`
	MainURL     string          `json:"main_url"`
	BackupURL   string          `json:"backup_url"`
	BackupURL1  string          `json:"backup_url_1"`
	BackupURL2  string          `json:"backup_url_2"`
	HLS         json.RawMessage `json:"hls"`
	M3U8        string          `json:"m3u8"`
	Encrypt     json.RawMessage `json:"encrypt"`
	EncryptInfo json.RawMessage `json:"encrypt_info"`
	GearDESKey  string          `json:"gear_des_key"`
	SpadeA      string          `json:"spade_a"`
	Kid         string          `json:"kid"`
	CheckInfo   json.RawMessage `json:"check_info"`
	Encryption  string          `json:"encryption_method"`
	Range       struct {
		Init  flexText `json:"init_range"`
		Index flexText `json:"index_range"`
	} `json:"base_range_info"`
}

// urls decodes the item's addresses: the first that decodes, then the next
// one that differs from it.
func (it videoItem) urls(seed string) (main, backup string) {
	for _, v := range []string{it.MainURL, it.BackupURL, it.BackupURL1, it.BackupURL2} {
		u, err := decodePlaybackURL(v, seed)
		if err != nil {
			continue
		}
		if main == "" {
			main = u
		} else if u != main {
			return main, u
		}
	}
	return main, ""
}

func (it videoItem) stream(seed string) Stream {
	m := it.Meta
	s := Stream{
		Definition: firstNonEmpty(m.Definition, it.Definition),
		Quality:    firstNonEmpty(m.Quality, it.Quality, it.QualityDesc),
		Codec:      firstNonEmpty(m.Codec, it.Codec),
		Width:      cmp.Or(m.Width, it.Width),
		Height:     cmp.Or(m.Height, it.Height),
		Bitrate:    cmp.Or(m.Bitrate, it.Bitrate),
		Size:       cmp.Or(m.Size, it.Size),
		HLS:        jsonTruthy(it.HLS) || strings.TrimSpace(it.M3U8) != "",
		Dash:       strings.EqualFold(m.VType, "dash") || strings.EqualFold(it.VType, "dash"),
		InitRange:  string(it.Range.Init),
		IndexRange: string(it.Range.Index),
	}
	s.URL, s.BackupURL = it.urls(seed)
	s.Protected, s.Encryption = it.protection()
	if s.Definition == "" && strings.EqualFold(it.VType, "m3u8") {
		s.HLS = true
	}
	return s
}

// wrappedKey is the opaque wrapped content key (spade_a).
func (it videoItem) wrappedKey() string {
	if raw := nonEmptyJSON(it.EncryptInfo); raw != nil && raw[0] == '{' {
		var info struct {
			SpadeA string `json:"spade_a"`
		}
		if json.Unmarshal(raw, &info) == nil && strings.TrimSpace(info.SpadeA) != "" {
			return strings.TrimSpace(info.SpadeA)
		}
	}
	return strings.TrimSpace(it.SpadeA)
}

// protection reads the encryption markers; it returns only the scheme name.
func (it videoItem) protection() (bool, string) {
	method := strings.TrimSpace(it.Encryption)
	if raw := nonEmptyJSON(it.EncryptInfo); raw != nil {
		if raw[0] != '{' {
			return true, method
		}
		var info struct {
			Encrypt bool   `json:"encrypt"`
			Method  string `json:"encryption_method"`
			Kid     string `json:"kid"`
			SpadeA  string `json:"spade_a"`
		}
		if json.Unmarshal(raw, &info) == nil {
			method = cmp.Or(method, strings.TrimSpace(info.Method))
			if info.Encrypt || method != "" || info.Kid != "" || info.SpadeA != "" {
				return true, method
			}
		}
	}
	// gear_des_key and check_info appear on clear PUGC MP4s without encv/tenc/senc.
	protected := it.SpadeA != "" || it.Kid != "" || method != "" || jsonTruthy(it.Encrypt)
	return protected, method
}

// decodePlaybackURL takes a plain address, a base64 one, or a base64
// 0xa8 envelope AES-128-CBC encrypted under a key derived from key_seed.
func decodePlaybackURL(value, seed string) (string, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://") {
		return value, nil
	}
	raw, err := decodeURLBase64(value)
	if err != nil || len(raw) == 0 {
		return "", errors.New("hg: playback URL is not encoded data")
	}
	if raw[0] == 0xa8 {
		if len(raw) < 20 || raw[2] != 1 || raw[3] != 0 || (len(raw)-4)%aes.BlockSize != 0 {
			return "", errors.New("hg: playback URL envelope is invalid")
		}
		seedBytes, err := decodeURLBase64(seed)
		if err != nil || len(seedBytes) == 0 {
			return "", errors.New("hg: playback URL seed is missing or invalid")
		}
		first := sha512.Sum512(seedBytes)
		key := sha512.Sum512(append(first[:], urlSeedConstants...))
		block, err := aes.NewCipher(key[:16])
		if err != nil {
			return "", err
		}
		plain := make([]byte, len(raw)-4)
		cipher.NewCBCDecrypter(block, key[16:32]).CryptBlocks(plain, raw[4:])
		if pad := int(plain[len(plain)-1]); pad > 0 && pad <= aes.BlockSize {
			plain = plain[:len(plain)-pad]
		}
		raw = plain
	}
	decoded := strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
	if !strings.HasPrefix(decoded, "https://") && !strings.HasPrefix(decoded, "http://") {
		return "", errors.New("hg: playback URL has no HTTP(S) address")
	}
	return decoded, nil
}

var urlSeedConstants = []byte{
	0x4d, 0xd4, 0xc2, 0xe6, 0xb8, 0x31, 0x62, 0x09, 0x0e, 0x52, 0xb3, 0xc7, 0xa6, 0x73, 0x3b, 0xa4,
	0x1c, 0xb2, 0x46, 0x2b, 0x82, 0x9a, 0xb5, 0x8a, 0x19, 0x6b, 0x39, 0xdb, 0x57, 0x17, 0x75, 0x24,
	0xf4, 0x9b, 0xaf, 0x7f, 0x08, 0xe8, 0xd6, 0x8d, 0x26, 0xa7, 0x2e, 0x37, 0xc1, 0xa9, 0x5a, 0x2f,
	0x1f, 0x05, 0xa5, 0x18, 0x92, 0xae, 0xf2, 0x94, 0x97, 0x32, 0xb6, 0x2a, 0x38, 0xaa, 0xdd, 0x58,
}

func decodeURLBase64(value string) ([]byte, error) {
	value = strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimSpace(value))
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(value, "="))
}

func nonEmptyJSON(raw json.RawMessage) json.RawMessage {
	b := bytes.TrimSpace(raw)
	switch string(b) {
	case "", "null", `""`, "{}", "[]":
		return nil
	}
	return b
}

// jsonTruthy reads the spellings the model uses for a flag: true, 1, a
// non-blank string, or a non-empty object or array.
func jsonTruthy(raw json.RawMessage) bool {
	b := nonEmptyJSON(raw)
	if b == nil {
		return false
	}
	switch strings.ToLower(string(b)) {
	case "true", "1":
		return true
	}
	if b[0] == '"' {
		var s string
		return json.Unmarshal(b, &s) == nil && strings.TrimSpace(s) != ""
	}
	return b[0] == '{' || b[0] == '['
}

// flexText reads a string or a bare number as text.
type flexText string

func (t *flexText) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = flexText(strings.TrimSpace(s))
	} else if string(b) != "null" {
		*t = flexText(b)
	}
	return nil
}

// flexNum reads a number or a numeric string; anything else is 0.
type flexNum int64

func (n *flexNum) UnmarshalJSON(b []byte) error {
	var f float64
	if json.Unmarshal(bytes.Trim(bytes.TrimSpace(b), `"`), &f) == nil {
		*n = flexNum(f)
	}
	return nil
}
