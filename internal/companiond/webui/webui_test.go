package webui_test

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"douyin/internal/companiond/webui"
)

func TestHandlerRoutesAndSecurityHeaders(t *testing.T) {
	h := webui.Handler()
	raw := webui.HTML()
	if len(raw) == 0 {
		t.Fatal("HTML() returned empty document")
	}

	for _, route := range []string{"/", "/index.html"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		res := rec.Result()
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			t.Fatalf("GET %s read body: %v", route, err)
		}
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, res.StatusCode)
		}
		wantHeaders := map[string]string{
			"Content-Type":           "text/html; charset=utf-8",
			"Cache-Control":          "no-store",
			"X-Content-Type-Options": "nosniff",
			"X-Frame-Options":        "DENY",
		}
		for k, want := range wantHeaders {
			if got := res.Header.Get(k); got != want {
				t.Errorf("GET %s header %s = %q, want %q", route, k, got, want)
			}
		}
		if !bytes.Equal(body, raw) {
			t.Errorf("GET %s body length = %d, want exact match with HTML() (%d)", route, len(body), len(raw))
		}
	}

	// Mutating the slice returned by HTML() must not corrupt future responses.
	mutated := webui.HTML()
	mutated[0] = 'X'
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.Bytes()[0] == 'X' {
		t.Fatal("HTML() exposed mutable backing array")
	}

	// HEAD / returns headers without body.
	headRec := httptest.NewRecorder()
	h.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/", nil))
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD / status = %d, want 200", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD / body length = %d, want 0", headRec.Body.Len())
	}

	// Non-GET/HEAD on / returns 405.
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", postRec.Code)
	}

	// Unknown routes return 404 with security headers.
	for _, unknown := range []string{"/unknown", "/favicon.ico", "/admin", "/index.htm"} {
		notFound := httptest.NewRecorder()
		h.ServeHTTP(notFound, httptest.NewRequest(http.MethodGet, unknown, nil))
		if notFound.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", unknown, notFound.Code)
		}
		if got := notFound.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("GET %s X-Frame-Options = %q, want DENY", unknown, got)
		}
	}
}

func TestPureStdlibImportsOnly(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "webui.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse webui.go: %v", err)
	}
	allowed := []string{`"embed"`, `"net/http"`}
	for _, imp := range f.Imports {
		if !slices.Contains(allowed, imp.Path.Value) {
			t.Errorf("webui.go has unexpected import %s (allowed: %v)", imp.Path.Value, allowed)
		}
	}
}

func TestZeroExternalDependencies(t *testing.T) {
	doc := string(webui.HTML())

	forbiddenPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)<script\b[^>]*\bsrc\s*=`),
		regexp.MustCompile(`(?i)<link\b[^>]*\bhref\s*=\s*["']?\s*(https?:)?//`),
		regexp.MustCompile(`(?i)<img\b[^>]*\bsrc\s*=\s*["']?\s*(https?:)?//`),
		regexp.MustCompile(`(?i)@import\s+`),
		regexp.MustCompile(`(?i)url\(\s*["']?\s*(https?:)?//`),
		regexp.MustCompile(`(?i)(unpkg\.com|jsdelivr\.net|cdnjs\.cloudflare\.com|fonts\.googleapis\.com|fonts\.gstatic\.com)`),
	}
	for _, re := range forbiddenPatterns {
		if loc := re.FindString(doc); loc != "" {
			t.Errorf("index.html contains forbidden external dependency pattern %q (matched %q)", re.String(), loc)
		}
	}
}

func TestAdminAPIContractAndUXWiring(t *testing.T) {
	doc := string(webui.HTML())

	requiredEndpoints := []string{
		"/admin/api/session",
		"/admin/api/login",
		"/admin/api/logout",
		"/admin/api/status",
		"/admin/api/pair/code",
		"/admin/api/devices/",
		"/admin/api/tvbox",
		"/admin/api/tvbox/sources",
		"/admin/api/tvbox/sources/activate",
		"/admin/api/tvbox/tmdb",
		"/admin/api/tvbox/engine",
		"/admin/api/tvbox/probe",
		"/admin/api/plugins",
		"/verify",
		"/admin/api/accounts",
		"/qr/start",
		"/qr/poll?qrId=",
		"/cookie",
		"/admin/api/settings",
		"/admin/api/backup/export",
		"/admin/api/backup/import",
		"/admin/api/webdav",
		"/admin/api/webdav/test",
		"/admin/api/webdav/push",
		"/admin/api/webdav/pull",
	}
	for _, ep := range requiredEndpoints {
		if !strings.Contains(doc, ep) {
			t.Errorf("index.html missing required backend route %q", ep)
		}
	}

	requiredTokens := []string{
		"same-origin",
		"application/json",
		"encodeURIComponent",
		"退出管理",
		"伴侣配对",
		"片源与扩展",
		"平台账号",
		"网络与 TTS",
		"在 Android TV 端「设置 → 客厅伴侣 → 手动输入地址」填写上方 IP:端口 与 6 位配对码即可跨网段连接",
		"生成新配对码",
		"配置与登录同步",
		"观看历史同步",
		"TVBox 源引擎",
		"解除配对",
		"设为当前",
		"测速",
		"一键检测",
		"动态插件管理",
		"安装 / 更新插件",
		"测试可用性",
		"卸载",
		"下载安装引擎",
		"启动引擎",
		"停止引擎",
		"扫码登录",
		"刷新二维码",
		"导入 Cookie",
		"退出账号",
		"配置备份与 WebDAV 同步",
		"导出备份 JSON",
		"导入还原备份",
		"上传到云端",
		"从云端同步还原",
		"edge-tts",
		"__clear__",
	}
	for _, tok := range requiredTokens {
		if !strings.Contains(doc, tok) {
			t.Errorf("index.html missing required UI/protocol token %q", tok)
		}
	}
}

func TestDOMReferencesAndLabelsConsistent(t *testing.T) {
	doc := string(webui.HTML())
	scriptStart := strings.Index(doc, "<script>")
	scriptEnd := strings.LastIndex(doc, "</script>")
	if scriptStart == -1 || scriptEnd <= scriptStart {
		t.Fatal("missing inline <script> block")
	}
	markup := doc[:scriptStart]
	script := doc[scriptStart+len("<script>") : scriptEnd]

	htmlIDs := make(map[string]bool)
	for _, m := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(markup, -1) {
		htmlIDs[m[1]] = true
	}

	for _, m := range regexp.MustCompile(`\$\(\s*['"]([^'"]+)['"]\s*\)`).FindAllStringSubmatch(script, -1) {
		if !htmlIDs[m[1]] {
			t.Errorf("inline JS references missing DOM id %q", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`\bfor="([^"]+)"`).FindAllStringSubmatch(markup, -1) {
		if !htmlIDs[m[1]] {
			t.Errorf("<label for=%q> targets missing DOM id", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`\baria-labelledby="([^"]+)"`).FindAllStringSubmatch(markup, -1) {
		if !htmlIDs[m[1]] {
			t.Errorf("aria-labelledby=%q targets missing DOM id", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`\bdata-tab="([^"]+)"`).FindAllStringSubmatch(markup, -1) {
		if !htmlIDs["tab-"+m[1]] {
			t.Errorf("tab button data-tab=%q missing panel id %q", m[1], "tab-"+m[1])
		}
	}
}

func TestInlineScriptBalancedAndValidSyntax(t *testing.T) {
	doc := string(webui.HTML())
	startIdx := strings.Index(doc, "<script>")
	endIdx := strings.LastIndex(doc, "</script>")
	if startIdx == -1 || endIdx == -1 || endIdx <= startIdx {
		t.Fatal("missing inline <script>...</script> block")
	}
	script := doc[startIdx+len("<script>") : endIdx]
	if strings.TrimSpace(script) == "" {
		t.Fatal("inline <script> block is empty")
	}

	assertBalancedJS(t, script)

	if nodePath, err := exec.LookPath("node"); err == nil {
		jsFile := filepath.Join(t.TempDir(), "webui.js")
		if err := os.WriteFile(jsFile, []byte(script), 0o600); err != nil {
			t.Fatalf("write temp js: %v", err)
		}
		out, err := exec.Command(nodePath, "--check", jsFile).CombinedOutput()
		if err != nil {
			t.Fatalf("node --check failed: %v\n%s", err, string(out))
		}
	}
}

func assertBalancedJS(t *testing.T, src string) {
	t.Helper()
	type opener struct {
		ch  byte
		pos int
	}
	var stack []opener
	var prevNonSpace byte

	canStartRegex := func(prev byte) bool {
		if prev == 0 {
			return true
		}
		return strings.IndexByte("=(,[!:?&|;{}+-*~^%<>", prev) != -1
	}

	for i := 0; i < len(src); i++ {
		c := src[i]
		// Line comment
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			closed := false
			for i+1 < len(src) {
				if src[i] == '*' && src[i+1] == '/' {
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				t.Fatal("unclosed /* block comment in inline script")
			}
			continue
		}
		// String literals
		if c == '\'' || c == '"' || c == '`' {
			quote := c
			i++
			closed := false
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if quote != '`' && (src[i] == '\n' || src[i] == '\r') {
					t.Fatalf("unclosed %c string literal before newline at byte %d", quote, i)
				}
				if src[i] == quote {
					closed = true
					break
				}
				i++
			}
			if !closed {
				t.Fatalf("unclosed %c string literal in inline script", quote)
			}
			prevNonSpace = quote
			continue
		}
		// Regex literal
		if c == '/' && canStartRegex(prevNonSpace) {
			i++
			inClass := false
			closed := false
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					closed = true
					break
				} else if src[i] == '\n' {
					break
				}
				i++
			}
			if !closed {
				t.Fatalf("unclosed regex literal around byte %d", i)
			}
			prevNonSpace = '/'
			continue
		}

		switch c {
		case '{', '(', '[':
			stack = append(stack, opener{ch: c, pos: i})
		case '}', ')', ']':
			if len(stack) == 0 {
				t.Fatalf("unmatched closing %q at byte %d", c, i)
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			want := byte('{')
			if c == ')' {
				want = '('
			} else if c == ']' {
				want = '['
			}
			if top.ch != want {
				t.Fatalf("mismatched closing %q at byte %d (opened %q at byte %d)", c, i, top.ch, top.pos)
			}
		}

		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			prevNonSpace = c
		}
	}

	if len(stack) != 0 {
		last := stack[len(stack)-1]
		t.Fatalf("unclosed %q opened at byte %d", last.ch, last.pos)
	}
}

// The TVBox tab manages OpenList / WebDAV libraries through their API (#872).
func TestTVBoxLibrariesWired(t *testing.T) {
	doc := string(webui.HTML())
	for _, tok := range []string{"网盘影库（OpenList / WebDAV）", "/admin/api/tvbox/libraries", "'/admin/api/tvbox/libraries?id=' + encodeURIComponent(lib.id)",
		`<option value="webdav">`, "renderLibraries(", "留空则保留原值"} {
		if !strings.Contains(doc, tok) {
			t.Errorf("index.html missing %q", tok)
		}
	}
}
