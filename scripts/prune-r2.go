//go:build ignore

package main

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type appConfig struct {
	Name    string `json:"name"`
	Slug    string `json:"slug"`
	Version string `json:"version"`
	Updates struct {
		URL    string    `json:"url"`
		Deltas *int      `json:"deltas"`
		S3     *s3Config `json:"s3"`
	} `json:"updates"`
}

type s3Config struct {
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	Region    string `json:"region"`
	Endpoint  string `json:"endpoint"`
	PathStyle *bool  `json:"pathStyle"`
}

type manifestFile struct {
	Version string `json:"version"`
	From    string `json:"from"`
	URL     string `json:"url"`
}

type updateManifest struct {
	Version  string         `json:"version"`
	URL      string         `json:"url"`
	Deltas   []manifestFile `json:"deltas"`
	Previous []manifestFile `json:"previous"`
}

type mobileManifest struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	Assets  map[string]struct {
		SHA256 string `json:"sha256"`
	} `json:"assets"`
}

type packageManifest struct {
	Version  string `json:"version"`
	Packages map[string]struct {
		URL string `json:"url"`
	} `json:"packages"`
}

type pluginIndex struct {
	Plugins []struct {
		ID          string `json:"id"`
		Version     string `json:"version"`
		DownloadURL string `json:"downloadUrl"`
	} `json:"plugins"`
}

type prunePlan struct {
	deleteKeys      []string
	deleteBytes     int64
	keptKeys        []string
	updatedSums     []byte
	removedSumLines int
}

var (
	semverTailRe = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+)-(.+)$`)
	semverOnlyRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	pluginMdpRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+-[0-9]+\.[0-9]+\.[0-9]+\.mdp$`)
	checksumLine = regexp.MustCompile(`^([0-9a-f]{64}) ([ *])(.+)$`)
)

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "prune-r2: "+format+"\n", a...)
	os.Exit(1)
}

func appSlug(cfg appConfig) string {
	if s := strings.TrimSpace(cfg.Slug); s != "" {
		return s
	}
	if s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(cfg.Name), " ", "-")); s != "" {
		return s
	}
	return "mydouyin"
}

func defaultKeepPrevious(cfg appConfig) int {
	if raw := strings.TrimSpace(os.Getenv("MYDOUYIN_R2_KEEP_PREVIOUS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			die("invalid MYDOUYIN_R2_KEEP_PREVIOUS=%q", raw)
		}
		return n
	}
	deltas := 1
	if cfg.Updates.Deltas != nil {
		deltas = *cfg.Updates.Deltas
	}
	return max(deltas-1, 0)
}

func hasArtifactExt(name string) (stem, ext string, ok bool) {
	for _, candidate := range []string{".tar.gz", ".delta", ".exe", ".dmg", ".deb", ".rpm", ".apk", ".ipa", ".zip", ".msi", ".pkg"} {
		if strings.HasSuffix(name, candidate) {
			s := strings.TrimSuffix(name, candidate)
			if s != "" {
				return s, candidate, true
			}
		}
	}
	return "", "", false
}

func parseDesktopReleaseArtifact(relKey, slug string) (ver string, ok bool) {
	if strings.Contains(relKey, "/") || slug == "" {
		return "", false
	}
	if strings.HasPrefix(relKey, slug+"-tv-") ||
		strings.HasPrefix(relKey, slug+"-tv-api22-") ||
		strings.HasPrefix(relKey, slug+"-ios-") ||
		strings.HasPrefix(relKey, slug+"-companion-") ||
		strings.HasPrefix(relKey, "tvbox-engine-") {
		return "", false
	}
	stem, ext, hasExt := hasArtifactExt(relKey)
	if !hasExt || ext == ".apk" || ext == ".ipa" {
		return "", false
	}
	if ext == ".delta" {
		rest, hasPrefix := strings.CutPrefix(stem, slug+"-")
		if !hasPrefix {
			return "", false
		}
		idx := strings.Index(rest, "-to-")
		if idx <= 0 {
			return "", false
		}
		m := semverTailRe.FindStringSubmatch(rest[idx+len("-to-"):])
		if m == nil {
			return "", false
		}
		return m[1], true
	}
	for _, pfx := range []string{slug + "-setup-", slug + "-"} {
		if rest, hasPrefix := strings.CutPrefix(stem, pfx); hasPrefix {
			if m := semverTailRe.FindStringSubmatch(rest); m != nil {
				return m[1], true
			}
		}
	}
	if rest, hasPrefix := strings.CutPrefix(stem, slug+"_"); hasPrefix {
		if v, arch, hasSep := strings.Cut(rest, "_"); hasSep && arch != "" && semverOnlyRe.MatchString(v) {
			return v, true
		}
	}
	return "", false
}

func parseMobileArtifact(relKey, slug string) (ver string, ok bool) {
	if strings.Contains(relKey, "/") || slug == "" {
		return "", false
	}
	stem, ext, hasExt := hasArtifactExt(relKey)
	if !hasExt {
		return "", false
	}
	switch ext {
	case ".apk":
		for _, pfx := range []string{slug + "-tv-api22-", slug + "-tv-"} {
			if rest, hasPrefix := strings.CutPrefix(stem, pfx); hasPrefix {
				if m := semverTailRe.FindStringSubmatch(rest); m != nil {
					return m[1], true
				}
			}
		}
	case ".ipa":
		if rest, hasPrefix := strings.CutPrefix(stem, slug+"-ios-"); hasPrefix {
			if m := semverTailRe.FindStringSubmatch(rest); m != nil {
				return m[1], true
			}
		}
	}
	return "", false
}

func parseCompanionArtifact(relKey, slug string) (ver string, ok bool) {
	if strings.Contains(relKey, "/") || slug == "" {
		return "", false
	}
	stem, _, hasExt := hasArtifactExt(relKey)
	if !hasExt {
		return "", false
	}
	rest, hasPrefix := strings.CutPrefix(stem, slug+"-companion-")
	if !hasPrefix {
		return "", false
	}
	m := semverTailRe.FindStringSubmatch(rest)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func parseTVBoxArtifact(relKey string) (ver string, ok bool) {
	if strings.Contains(relKey, "/") {
		return "", false
	}
	stem, ext, hasExt := hasArtifactExt(relKey)
	if !hasExt || (ext != ".zip" && ext != ".tar.gz") {
		return "", false
	}
	rest, hasPrefix := strings.CutPrefix(stem, "tvbox-engine-")
	if !hasPrefix {
		return "", false
	}
	m := semverTailRe.FindStringSubmatch(rest)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func isReleaseManifest(relKey string) bool {
	return !strings.Contains(relKey, "/") && strings.HasPrefix(relKey, "update-") && strings.HasSuffix(relKey, ".json")
}

func pruneChecksumLines(sumsData []byte, objects map[string]int64, keep map[string]bool, deleteSet map[string]bool, keepVersion string, parseFn func(string) (string, bool)) ([]byte, int) {
	if len(sumsData) == 0 {
		return nil, 0
	}
	var out bytes.Buffer
	removed := 0
	for _, rawLine := range strings.Split(strings.ReplaceAll(string(sumsData), "\r\n", "\n"), "\n") {
		if rawLine == "" {
			continue
		}
		m := checksumLine.FindStringSubmatch(rawLine)
		if m == nil {
			out.WriteString(rawLine)
			out.WriteByte('\n')
			continue
		}
		fileName := m[3]
		if ver, managed := parseFn(fileName); managed {
			_, exists := objects[fileName]
			if (!keep[fileName] && ver != keepVersion) || !exists || deleteSet[fileName] {
				removed++
				continue
			}
		}
		out.WriteString(rawLine)
		out.WriteByte('\n')
	}
	if removed > 0 && !bytes.Equal(out.Bytes(), sumsData) {
		return out.Bytes(), removed
	}
	return nil, 0
}

func planDesktopPrune(objects map[string]int64, manifests map[string][]byte, sumsData []byte, slug, expectedVersion string, keepPrevious int) (prunePlan, error) {
	if len(manifests) == 0 {
		return prunePlan{}, fmt.Errorf("no update-*.json manifests found; refusing to prune desktop release artifacts")
	}
	keep := map[string]bool{}
	for _, mName := range slices.Sorted(maps.Keys(manifests)) {
		var m updateManifest
		if err := json.Unmarshal(manifests[mName], &m); err != nil {
			return prunePlan{}, fmt.Errorf("parsing %s: %w", mName, err)
		}
		if m.Version == "" {
			return prunePlan{}, fmt.Errorf("%s has empty version; refusing to prune", mName)
		}
		if expectedVersion != "" && m.Version != expectedVersion {
			return prunePlan{}, fmt.Errorf("%s is at version %s, want %s; refusing to prune during partial release", mName, m.Version, expectedVersion)
		}
		if expectedVersion == "" {
			expectedVersion = m.Version
		}
		if m.URL == "" {
			return prunePlan{}, fmt.Errorf("%s has empty url; refusing to prune", mName)
		}
		mainAsset := path.Base(m.URL)
		if _, exists := objects[mainAsset]; !exists {
			return prunePlan{}, fmt.Errorf("%s references %s, which is missing from storage; refusing to prune", mName, mainAsset)
		}
		keep[mainAsset] = true
		for _, d := range m.Deltas {
			if d.URL == "" {
				continue
			}
			dAsset := path.Base(d.URL)
			if _, exists := objects[dAsset]; !exists {
				return prunePlan{}, fmt.Errorf("%s delta references %s, which is missing from storage; refusing to prune", mName, dAsset)
			}
			keep[dAsset] = true
		}
		limit := min(max(keepPrevious, 0), len(m.Previous))
		for _, p := range m.Previous[:limit] {
			if p.URL != "" {
				keep[path.Base(p.URL)] = true
			}
		}
	}

	var plan prunePlan
	deleteSet := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		ver, managed := parseDesktopReleaseArtifact(name, slug)
		if !managed {
			continue
		}
		if ver == expectedVersion || keep[name] {
			keep[name] = true
			plan.keptKeys = append(plan.keptKeys, name)
			continue
		}
		plan.deleteKeys = append(plan.deleteKeys, name)
		plan.deleteBytes += objects[name]
		deleteSet[name] = true
	}

	plan.updatedSums, plan.removedSumLines = pruneChecksumLines(sumsData, objects, keep, deleteSet, expectedVersion, func(name string) (string, bool) {
		return parseDesktopReleaseArtifact(name, slug)
	})
	return plan, nil
}

func planMobilePrune(objects map[string]int64, manifestData []byte, sumsData []byte, slug, expectedVersion string) (prunePlan, error) {
	if len(manifestData) == 0 {
		return prunePlan{}, fmt.Errorf("mobile-latest.json not found; refusing to prune mobile artifacts")
	}
	var m mobileManifest
	if err := json.Unmarshal(manifestData, &m); err != nil {
		return prunePlan{}, fmt.Errorf("parsing mobile-latest.json: %w", err)
	}
	if m.Version == "" || len(m.Assets) == 0 {
		return prunePlan{}, fmt.Errorf("mobile-latest.json has empty version or assets; refusing to prune")
	}
	if expectedVersion != "" && m.Version != expectedVersion {
		return prunePlan{}, fmt.Errorf("mobile-latest.json is at version %s, want %s; refusing to prune", m.Version, expectedVersion)
	}
	targetVer := m.Version
	keep := map[string]bool{}
	for _, asset := range slices.Sorted(maps.Keys(m.Assets)) {
		if asset == "" || strings.Contains(asset, "/") {
			return prunePlan{}, fmt.Errorf("mobile-latest.json has invalid asset %q; refusing to prune", asset)
		}
		if _, exists := objects[asset]; !exists {
			return prunePlan{}, fmt.Errorf("mobile-latest.json references %s, which is missing from storage; refusing to prune", asset)
		}
		keep[asset] = true
	}

	var plan prunePlan
	deleteSet := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		ver, managed := parseMobileArtifact(name, slug)
		if !managed {
			continue
		}
		if ver == targetVer || keep[name] {
			keep[name] = true
			plan.keptKeys = append(plan.keptKeys, name)
			continue
		}
		plan.deleteKeys = append(plan.deleteKeys, name)
		plan.deleteBytes += objects[name]
		deleteSet[name] = true
	}

	plan.updatedSums, plan.removedSumLines = pruneChecksumLines(sumsData, objects, keep, deleteSet, targetVer, func(name string) (string, bool) {
		return parseMobileArtifact(name, slug)
	})
	return plan, nil
}

func planPackageManifestPrune(objects map[string]int64, manifestName string, manifestData []byte, expectedVersion string, parseFn func(string) (string, bool)) (prunePlan, error) {
	if len(manifestData) == 0 {
		return prunePlan{}, fmt.Errorf("%s not found; refusing to prune", manifestName)
	}
	var m packageManifest
	if err := json.Unmarshal(manifestData, &m); err != nil {
		return prunePlan{}, fmt.Errorf("parsing %s: %w", manifestName, err)
	}
	if m.Version == "" || len(m.Packages) == 0 {
		return prunePlan{}, fmt.Errorf("%s has empty version or packages; refusing to prune", manifestName)
	}
	if expectedVersion != "" && m.Version != expectedVersion {
		return prunePlan{}, fmt.Errorf("%s is at version %s, want %s; refusing to prune", manifestName, m.Version, expectedVersion)
	}
	keep := map[string]bool{}
	for plat, pkg := range m.Packages {
		if pkg.URL == "" {
			return prunePlan{}, fmt.Errorf("%s package %s has empty url; refusing to prune", manifestName, plat)
		}
		asset := path.Base(pkg.URL)
		if _, exists := objects[asset]; !exists {
			return prunePlan{}, fmt.Errorf("%s references %s, which is missing from storage; refusing to prune", manifestName, asset)
		}
		keep[asset] = true
	}
	var plan prunePlan
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		ver, managed := parseFn(name)
		if !managed {
			continue
		}
		if ver == m.Version || keep[name] {
			plan.keptKeys = append(plan.keptKeys, name)
			continue
		}
		plan.deleteKeys = append(plan.deleteKeys, name)
		plan.deleteBytes += objects[name]
	}
	return plan, nil
}

func planPluginsPrune(objects map[string]int64, indexData []byte) (prunePlan, error) {
	if len(indexData) == 0 {
		return prunePlan{}, fmt.Errorf("plugins/index.json not found; refusing to prune plugins")
	}
	var idx pluginIndex
	if err := json.Unmarshal(indexData, &idx); err != nil {
		return prunePlan{}, fmt.Errorf("parsing plugins/index.json: %w", err)
	}
	if len(idx.Plugins) == 0 {
		return prunePlan{}, fmt.Errorf("plugins/index.json lists zero plugins; refusing to prune")
	}
	keep := map[string]bool{}
	for _, p := range idx.Plugins {
		if p.DownloadURL == "" {
			return prunePlan{}, fmt.Errorf("plugin %q has empty downloadUrl; refusing to prune", p.ID)
		}
		rel := "plugins/dist/" + path.Base(p.DownloadURL)
		if _, exists := objects[rel]; !exists {
			return prunePlan{}, fmt.Errorf("plugins/index.json references %s, which is missing from storage; refusing to prune", rel)
		}
		keep[rel] = true
	}
	var plan prunePlan
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		base, ok := strings.CutPrefix(name, "plugins/dist/")
		if !ok || strings.Contains(base, "/") || !pluginMdpRe.MatchString(base) {
			continue
		}
		if keep[name] {
			plan.keptKeys = append(plan.keptKeys, name)
			continue
		}
		plan.deleteKeys = append(plan.deleteKeys, name)
		plan.deleteBytes += objects[name]
	}
	return plan, nil
}

func loadEnvFileIfNeeded() {
	if os.Getenv("AWS_ACCESS_KEY_ID") != "" && os.Getenv("AWS_SECRET_ACCESS_KEY") != "" {
		return
	}
	envPath := os.Getenv("ALMAGO_R2_ENV")
	if envPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		envPath = filepath.Join(home, ".config", "alma", "secrets", "r2-almago.env")
	}
	data, err := os.ReadFile(envPath)
	if err != nil {
		return
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

type s3Client struct {
	bucket, prefix, region string
	endpoint               *url.URL
	pathStyle              bool
	accessKey, secretKey   string
	sessionToken           string
	httpClient             *http.Client
}

func newS3(cfg *s3Config, bucketOverride, prefixOverride, endpointOverride string) (*s3Client, error) {
	loadEnvFileIfNeeded()
	var bucket, prefix, region, cfgEndpoint string
	var pathStylePtr *bool
	if cfg != nil {
		bucket = cfg.Bucket
		prefix = cfg.Prefix
		region = cfg.Region
		cfgEndpoint = cfg.Endpoint
		pathStylePtr = cfg.PathStyle
	}
	bucket = cmp.Or(strings.TrimSpace(bucketOverride), strings.TrimSpace(os.Getenv("R2_BUCKET")), strings.TrimSpace(bucket))
	if prefixOverride != "" {
		prefix = prefixOverride
	} else if envPfx := os.Getenv("R2_PREFIX"); envPfx != "" {
		prefix = envPfx
	}
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if bucket == "" {
		return nil, fmt.Errorf("missing R2 bucket name")
	}
	ep := cmp.Or(strings.TrimSpace(endpointOverride), strings.TrimSpace(os.Getenv("R2_S3_ENDPOINT")), strings.TrimSpace(cfgEndpoint))
	region = cmp.Or(strings.TrimSpace(region), os.Getenv("AWS_REGION"), os.Getenv("AWS_DEFAULT_REGION"), "auto")
	c := &s3Client{
		bucket:       bucket,
		prefix:       prefix,
		region:       region,
		pathStyle:    ep != "" || strings.Contains(bucket, "."),
		accessKey:    os.Getenv("AWS_ACCESS_KEY_ID"),
		secretKey:    os.Getenv("AWS_SECRET_ACCESS_KEY"),
		sessionToken: os.Getenv("AWS_SESSION_TOKEN"),
		httpClient: &http.Client{
			Timeout: 2 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	if pathStylePtr != nil {
		c.pathStyle = *pathStylePtr
	}
	if c.accessKey == "" || c.secretKey == "" {
		return nil, fmt.Errorf("AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are required")
	}
	u, err := url.Parse(cmp.Or(ep, "https://s3."+c.region+".amazonaws.com"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid S3 endpoint %q", ep)
	}
	c.endpoint = u
	return c, nil
}

func s3Escape(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.' || ch == '_' || ch == '~' || (keepSlash && ch == '/') {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func (c *s3Client) fullKey(rel string) string {
	if c.prefix == "" {
		return rel
	}
	return c.prefix + "/" + rel
}

func (c *s3Client) bucketAndObjectURL(rel string, query url.Values) string {
	host := c.endpoint.Host
	var p string
	if rel == "" {
		if c.pathStyle {
			p = "/" + s3Escape(c.bucket, false)
		} else {
			host = c.bucket + "." + host
			p = "/"
		}
	} else {
		fk := c.fullKey(rel)
		if c.pathStyle {
			p = "/" + s3Escape(c.bucket, false) + "/" + s3Escape(fk, true)
		} else {
			host = c.bucket + "." + host
			p = "/" + s3Escape(fk, true)
		}
	}
	rawQuery := encodeCanonicalQuery(query)
	if rawQuery != "" {
		return c.endpoint.Scheme + "://" + host + p + "?" + rawQuery
	}
	return c.endpoint.Scheme + "://" + host + p
}

func encodeCanonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	type pair struct{ k, v string }
	var pairs []pair
	for k, vals := range q {
		ek := s3Escape(k, false)
		if len(vals) == 0 {
			pairs = append(pairs, pair{ek, ""})
			continue
		}
		for _, v := range vals {
			pairs = append(pairs, pair{ek, s3Escape(v, false)})
		}
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if d := cmp.Compare(a.k, b.k); d != 0 {
			return d
		}
		return cmp.Compare(a.v, b.v)
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c *s3Client) sign(req *http.Request, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if c.sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", c.sessionToken)
	}
	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if c.sessionToken != "" {
		headers["x-amz-security-token"] = c.sessionToken
	}
	keys := slices.Sorted(maps.Keys(headers))
	var canonHeaders, signedHeaders strings.Builder
	for i, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(strings.TrimSpace(headers[k]))
		canonHeaders.WriteByte('\n')
		if i > 0 {
			signedHeaders.WriteByte(';')
		}
		signedHeaders.WriteString(k)
	}
	uri := req.URL.EscapedPath()
	if uri == "" {
		uri = "/"
	}
	canonReq := strings.Join([]string{
		req.Method,
		uri,
		req.URL.RawQuery,
		canonHeaders.String(),
		signedHeaders.String(),
		payloadHash,
	}, "\n")
	scope := dateStamp + "/" + c.region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonReq)),
	}, "\n")
	kDate := hmacSHA256([]byte("AWS4"+c.secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, c.region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.accessKey, scope, signedHeaders.String(), sig)
	req.Header.Set("Authorization", auth)
}

func (c *s3Client) listObjects(subPrefix string, flat bool) (map[string]int64, error) {
	out := map[string]int64{}
	basePrefix := ""
	if c.prefix != "" {
		basePrefix = c.prefix + "/"
	}
	queryPrefix := basePrefix + strings.TrimPrefix(subPrefix, "/")
	token := ""
	for {
		q := url.Values{"list-type": {"2"}}
		if queryPrefix != "" {
			q.Set("prefix", queryPrefix)
		}
		if flat {
			q.Set("delimiter", "/")
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		req, err := http.NewRequest(http.MethodGet, c.bucketAndObjectURL("", q), http.NoBody)
		if err != nil {
			return nil, err
		}
		c.sign(req, sha256Hex(nil), time.Now())
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if rErr != nil {
			return nil, rErr
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("listing s3://%s/%s: %s (%s)", c.bucket, queryPrefix, resp.Status, strings.TrimSpace(string(body)))
		}
		var res struct {
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
			Contents              []struct {
				Key  string `xml:"Key"`
				Size int64  `xml:"Size"`
			} `xml:"Contents"`
		}
		if err := xml.Unmarshal(body, &res); err != nil {
			return nil, fmt.Errorf("decoding ListObjectsV2 XML: %w", err)
		}
		for _, item := range res.Contents {
			rel := item.Key
			if basePrefix != "" {
				var ok bool
				rel, ok = strings.CutPrefix(rel, basePrefix)
				if !ok {
					continue
				}
			}
			if rel == "" {
				continue
			}
			if flat && strings.Contains(strings.TrimPrefix(rel, subPrefix), "/") {
				continue
			}
			out[rel] = item.Size
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			break
		}
		token = res.NextContinuationToken
	}
	return out, nil
}

func (c *s3Client) getObject(rel string) ([]byte, bool, error) {
	req, err := http.NewRequest(http.MethodGet, c.bucketAndObjectURL(rel, nil), http.NoBody)
	if err != nil {
		return nil, false, err
	}
	c.sign(req, sha256Hex(nil), time.Now())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GET s3://%s/%s: %s", c.bucket, c.fullKey(rel), resp.Status)
	}
	return body, true, nil
}

func (c *s3Client) deleteObject(rel string) error {
	req, err := http.NewRequest(http.MethodDelete, c.bucketAndObjectURL(rel, nil), http.NoBody)
	if err != nil {
		return err
	}
	c.sign(req, sha256Hex(nil), time.Now())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("DELETE s3://%s/%s: %s (%s)", c.bucket, c.fullKey(rel), resp.Status, strings.TrimSpace(string(body)))
}

func (c *s3Client) putObject(rel string, data []byte, contentType, cacheControl string) error {
	var body io.Reader = http.NoBody
	if len(data) > 0 {
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(http.MethodPut, c.bucketAndObjectURL(rel, nil), body)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", contentType)
	if cacheControl != "" {
		req.Header.Set("Cache-Control", cacheControl)
	}
	c.sign(req, sha256Hex(data), time.Now())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	return fmt.Errorf("PUT s3://%s/%s: %s (%s)", c.bucket, c.fullKey(rel), resp.Status, strings.TrimSpace(string(respBody)))
}

func applyPlan(client *s3Client, scope string, objects map[string]int64, plan prunePlan, dryRun bool) {
	for _, k := range plan.deleteKeys {
		full := client.fullKey(k)
		if dryRun {
			fmt.Printf("[dry-run] [%s] delete %s (%.2f MiB)\n", scope, full, float64(objects[k])/(1024*1024))
			continue
		}
		if err := client.deleteObject(k); err != nil {
			die("[%s] %v", scope, err)
		}
		fmt.Printf("[%s] deleted %s (%.2f MiB)\n", scope, full, float64(objects[k])/(1024*1024))
		delete(objects, k)
	}
	if plan.updatedSums != nil {
		full := client.fullKey("SHA256SUMS")
		if dryRun {
			fmt.Printf("[dry-run] [%s] prune %s (%d stale lines)\n", scope, full, plan.removedSumLines)
		} else {
			if err := client.putObject("SHA256SUMS", plan.updatedSums, "text/plain; charset=utf-8", "no-cache"); err != nil {
				die("[%s] %v", scope, err)
			}
			fmt.Printf("[%s] updated %s (removed %d stale lines)\n", scope, full, plan.removedSumLines)
		}
	}
	fmt.Printf("prune-r2 [%s]: deleted %d old files (%.2f MiB), kept %d versioned files\n",
		scope, len(plan.deleteKeys), float64(plan.deleteBytes)/(1024*1024), len(plan.keptKeys))
}

func main() {
	configPath := flag.String("config", "mygo.json", "path to mygo.json")
	scopeFlag := flag.String("scope", "desktop", "prune scope: desktop (alias: release), mobile, companion, tvbox, plugins, or all")
	versionFlag := flag.String("version", "", "expected live version for the selected scope")
	keepPrevFlag := flag.Int("keep-previous", -1, "number of previous delta-base archives to retain per platform")
	bucketFlag := flag.String("bucket", "", "override R2 bucket name")
	prefixFlag := flag.String("prefix", "", "override R2 prefix")
	endpointFlag := flag.String("endpoint", "", "override S3 endpoint URL")
	dryRun := flag.Bool("dry-run", false, "print planned deletions without modifying R2")
	flag.Parse()

	cfgBytes, err := os.ReadFile(*configPath)
	if err != nil {
		die("reading %s: %v", *configPath, err)
	}
	var cfg appConfig
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		die("parsing %s: %v", *configPath, err)
	}
	slug := appSlug(cfg)
	keepPrev := *keepPrevFlag
	if keepPrev < 0 {
		keepPrev = defaultKeepPrevious(cfg)
	}

	var scopes []string
	allMode := false
	switch *scopeFlag {
	case "desktop", "release":
		scopes = []string{"desktop"}
	case "mobile", "companion", "tvbox", "plugins":
		scopes = []string{*scopeFlag}
	case "all":
		if strings.TrimSpace(*versionFlag) != "" {
			die("-version cannot be combined with -scope all (versions differ across scopes)")
		}
		allMode = true
		scopes = []string{"desktop", "mobile", "companion", "tvbox", "plugins"}
	default:
		die("unknown -scope %q (want desktop, release, mobile, companion, tvbox, plugins, or all)", *scopeFlag)
	}

	client, err := newS3(cfg.Updates.S3, *bucketFlag, *prefixFlag, *endpointFlag)
	if err != nil {
		die("%v", err)
	}

	needRoot := slices.Contains(scopes, "desktop") || slices.Contains(scopes, "mobile") || slices.Contains(scopes, "companion") || slices.Contains(scopes, "tvbox")
	var rootObjects map[string]int64
	if needRoot {
		rootObjects, err = client.listObjects("", true)
		if err != nil {
			die("%v", err)
		}
	}

	ver := strings.TrimSpace(*versionFlag)
	for _, sc := range scopes {
		switch sc {
		case "desktop":
			manifests := map[string][]byte{}
			for name := range rootObjects {
				if !isReleaseManifest(name) {
					continue
				}
				b, found, gErr := client.getObject(name)
				if gErr != nil {
					die("%v", gErr)
				}
				if found {
					manifests[name] = b
				}
			}
			var sums []byte
			if _, ok := rootObjects["SHA256SUMS"]; ok {
				sums, _, err = client.getObject("SHA256SUMS")
				if err != nil {
					die("%v", err)
				}
			}
			plan, pErr := planDesktopPrune(rootObjects, manifests, sums, slug, ver, keepPrev)
			if pErr != nil {
				die("[desktop] %v", pErr)
			}
			applyPlan(client, "desktop", rootObjects, plan, *dryRun)

		case "mobile":
			b, found, gErr := client.getObject("mobile-latest.json")
			if gErr != nil {
				die("%v", gErr)
			}
			if !found {
				if allMode {
					fmt.Printf("prune-r2 [mobile]: skipped (mobile-latest.json not found in s3://%s/%s)\n", client.bucket, client.prefix)
					continue
				}
				die("[mobile] mobile-latest.json not found in s3://%s/%s", client.bucket, client.prefix)
			}
			var sums []byte
			if _, ok := rootObjects["SHA256SUMS"]; ok {
				sums, _, err = client.getObject("SHA256SUMS")
				if err != nil {
					die("%v", err)
				}
			}
			plan, pErr := planMobilePrune(rootObjects, b, sums, slug, ver)
			if pErr != nil {
				die("[mobile] %v", pErr)
			}
			applyPlan(client, "mobile", rootObjects, plan, *dryRun)

		case "companion":
			b, found, gErr := client.getObject("companion-latest.json")
			if gErr != nil {
				die("%v", gErr)
			}
			if !found {
				die("[companion] companion-latest.json not found in s3://%s/%s", client.bucket, client.prefix)
			}
			plan, pErr := planPackageManifestPrune(rootObjects, "companion-latest.json", b, ver, func(name string) (string, bool) {
				return parseCompanionArtifact(name, slug)
			})
			if pErr != nil {
				die("[companion] %v", pErr)
			}
			applyPlan(client, "companion", rootObjects, plan, *dryRun)

		case "tvbox":
			b, found, gErr := client.getObject("tvbox-engine.json")
			if gErr != nil {
				die("%v", gErr)
			}
			if !found {
				die("[tvbox] tvbox-engine.json not found in s3://%s/%s", client.bucket, client.prefix)
			}
			plan, pErr := planPackageManifestPrune(rootObjects, "tvbox-engine.json", b, ver, parseTVBoxArtifact)
			if pErr != nil {
				die("[tvbox] %v", pErr)
			}
			applyPlan(client, "tvbox", rootObjects, plan, *dryRun)

		case "plugins":
			pluginObjects, lErr := client.listObjects("plugins/", false)
			if lErr != nil {
				die("%v", lErr)
			}
			b, found, gErr := client.getObject("plugins/index.json")
			if gErr != nil {
				die("%v", gErr)
			}
			if !found {
				die("[plugins] plugins/index.json not found in s3://%s/%s", client.bucket, client.prefix)
			}
			plan, pErr := planPluginsPrune(pluginObjects, b)
			if pErr != nil {
				die("[plugins] %v", pErr)
			}
			applyPlan(client, "plugins", pluginObjects, plan, *dryRun)
		}
	}
}
