package webclient_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"douyin/internal/core"
	"douyin/internal/webclient"
)

const coreToken = "test-only-core-credential"

func server(t *testing.T, h http.Handler) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func request(t *testing.T, method, addr, body string, headers http.Header, want int) *http.Response {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, addr, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if headers != nil {
		r.Header = headers.Clone()
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d", method, r.URL.Path, resp.StatusCode, want)
	}
	return resp
}

func read(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Contains(string(b), coreToken) {
		t.Fatal("core credential leaked in the response")
	}
	return string(b)
}

func login(t *testing.T, base string) http.Header {
	t.Helper()
	resp := request(t, "POST", base+"/login", `{"password":"demo"}`, nil, 204)
	cookies := resp.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" || cookies[0].Value == "" {
		t.Fatal("expected one HttpOnly, SameSite=Lax cookie for /")
	}
	return http.Header{"Cookie": {cookies[0].Name + "=" + cookies[0].Value}}
}

func TestWebVersion(t *testing.T) {
	base := server(t, webclient.New(core.Info{}, "demo"))
	var health struct {
		OK      bool
		Version string
	}
	resp := request(t, "GET", base+"/healthz", "", nil, 200)
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil || !health.OK || health.Version == "" || health.Version != webclient.Version {
		t.Fatalf("health = %+v, err = %v", health, err)
	}
	request(t, "GET", base+"/api/v1/web-update?force=1", "", nil, 401)
}

func TestSession(t *testing.T) {
	api := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+coreToken || r.Header.Get("Cookie") != "" {
			t.Error("expected only the gateway's core authorization")
		}
		w.Write([]byte("ok"))
	}))
	media := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials reached the media server")
		}
		w.Write([]byte("ok"))
	}))
	info := core.Info{APIBaseURL: api, MediaBaseURL: media, Token: coreToken}
	base := server(t, webclient.New(info, "demo"))
	open := server(t, webclient.New(info, ""))
	page := read(t, request(t, "GET", base+"/", "", nil, 200))
	if !strings.Contains(page, `type="password"`) || strings.Contains(page, "/app.js") {
		t.Fatal("expected only the login page")
	}
	for _, path := range []string{"/healthz", "/login.js", "/style.css", "/icon.svg"} {
		request(t, "GET", base+path, "", nil, 200)
	}
	request(t, "POST", base+"/login", `{"password":"wrong"}`, nil, 401)
	cross := http.Header{"Origin": {"https://other.example"}}
	request(t, "POST", base+"/login", `{"password":"demo"}`, cross, 403)
	headers := login(t, base)
	headers.Set("Authorization", "Bearer bogus")
	if !strings.Contains(read(t, request(t, "GET", base+"/", "", headers, 200)), "/app.js") {
		t.Fatal("login did not unlock the application")
	}
	if resp := request(t, "GET", base+"/playback.js", "", headers, 200); !strings.Contains(resp.Header.Get("Content-Type"), "javascript") ||
		!strings.Contains(read(t, resp), "export function keepPrefs") {
		t.Fatal("the player's playback module is not served as a script")
	}
	for _, path := range []string{"/api/v1/modes", "/media/s/id/stream.mp4"} {
		request(t, "GET", open+path, "", nil, 200)
		resp := request(t, "GET", base+path, "", nil, 401)
		if resp.Header.Get("X-Web-Login") != "required" {
			t.Error("gateway did not identify a missing session")
		}
		request(t, "GET", base+path, "", headers, 200)
	}
	request(t, "GET", base+"/index.html", "", nil, 401)
	request(t, "GET", base+"/api/v1/events", "", nil, 401)
	headers.Set("Origin", "https://other.example")
	request(t, "POST", base+"/api/v1/play", "", headers, 403)
	request(t, "GET", base+"/api/v1/danmaku/ws", "", headers, 403)
	headers.Del("Origin")
	request(t, "POST", base+"/logout", "", headers, 204)
	request(t, "GET", base+"/api/v1/modes", "", headers, 401)
	request(t, "GET", base+"/media/s/id/stream.mp4", "", headers, 401)
}

// A gateway without a password never pairs its core with a companion; one
// with a password pairs after login as before.
func TestCompanionNeedsPassword(t *testing.T) {
	var paired int
	api := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/companion/") {
			paired++
		}
		w.Write([]byte("{}"))
	}))
	info := core.Info{APIBaseURL: api, MediaBaseURL: api, Token: coreToken}
	open := server(t, webclient.New(info, ""))
	for _, call := range [][2]string{{"POST", "/api/v1/companion/pair"}, {"POST", "/api/v1/companion/sync"},
		{"POST", "/api/v1/companion/activate"}, {"DELETE", "/api/v1/companion/pair"}, {"GET", "/api/v1/companion/discover"},
		{"GET", "/api/v1/companion/status"}, {"DELETE", "/api/v1/companion/saved/x"}} {
		body := read(t, request(t, call[0], open+call[1], `{"host":"10.0.0.9:43220","code":"123456"}`, nil, 403))
		if !strings.Contains(body, "MYDOUYIN_WEB_PASSWORD") {
			t.Fatalf("%s %s: %q does not say how to enable it", call[0], call[1], body)
		}
	}
	request(t, "GET", open+"/api/v1/modes", "", nil, 200)
	if paired != 0 {
		t.Fatalf("passwordless gateway reached the core's companion routes %d times", paired)
	}
	base := server(t, webclient.New(info, "demo"))
	request(t, "POST", base+"/api/v1/companion/pair", `{}`, nil, 401)
	request(t, "POST", base+"/api/v1/companion/pair", `{"host":"10.0.0.9:43220","code":"123456"}`, login(t, base), 200)
	if paired != 1 {
		t.Fatalf("signed-in pair reached the core %d times, want 1", paired)
	}
}

func TestPlay(t *testing.T) {
	media := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/s/audio/stream.m4a" || r.URL.RawQuery != "u=a%2Fb&s=abc" {
			t.Error("incorrect media target")
		}
		http.ServeContent(w, r, "stream.m4a", time.Time{}, strings.NewReader("0123456789"))
	}))
	api := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+coreToken {
			t.Error("missing bearer credential")
		}
		switch r.URL.Path {
		case "/api/v1/play":
			payload, err := io.ReadAll(r.Body)
			if err != nil || r.Method != "POST" || string(payload) != `{"source":"bili"}` {
				t.Error("play request changed")
			}
			api := "http://" + r.Host
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			json.NewEncoder(w).Encode(core.PlaySession{
				StreamURL: media + "/s/video/stream.mp4",
				AudioURL:  media + "/s/audio/stream.m4a?u=a%2Fb&s=abc",
				Cover:     api + "/api/v1/image?token=" + coreToken + "&url=" + url.QueryEscape("https://cdn.example/?token=keep&x=1"),
				Subtitles: []core.Subtitle{{URL: api + "/api/v1/subtitle?id=17&token=" + coreToken}},
				Danmaku:   core.DanmakuInfo{WSEndpoint: "ws://" + r.Host + "/api/v1/danmaku/ws?token=" + coreToken + "&source=bili"},
				Title:     "not a URL: " + media + "/s/test",
				NextCard:  &core.MediaCard{Ref: 9007199254740993, Cover: media + "@evil.example/image"},
			})
		case "/api/v1/image":
			if r.URL.Query().Get("url") != "https://cdn.example/?token=keep&x=1" {
				t.Error("external image URL changed")
			}
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Write([]byte("<svg/>"))
		case "/api/v1/subtitle":
			w.Header().Set("Content-Type", "text/vtt")
			w.Write([]byte("WEBVTT\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	base := server(t, webclient.New(core.Info{APIBaseURL: api, MediaBaseURL: media, Token: coreToken}, ""))
	var play core.PlaySession
	body := read(t, request(t, "POST", base+"/api/v1/play", `{"source":"bili"}`, nil, 200))
	if err := json.Unmarshal([]byte(body), &play); err != nil {
		t.Fatal(err)
	}
	if play.StreamURL != "/media/s/video/stream.mp4" || play.AudioURL != "/media/s/audio/stream.m4a?u=a%2Fb&s=abc" ||
		play.Danmaku.WSEndpoint != "/api/v1/danmaku/ws?source=bili" || len(play.Subtitles) != 1 || play.Subtitles[0].URL != "/api/v1/subtitle?id=17" || !strings.HasPrefix(play.Cover, "/api/v1/image?") {
		t.Fatal("expected same-origin play URLs")
	}
	if play.NextCard == nil || play.NextCard.Ref != 9007199254740993 || play.NextCard.Cover != media+"@evil.example/image" || play.Title != "not a URL: "+media+"/s/test" {
		t.Fatal("unrelated data changed")
	}
	resp := request(t, "GET", base+play.AudioURL, "", http.Header{"Range": {"bytes=2-4"}}, 206)
	if resp.Header.Get("Content-Range") != "bytes 2-4/10" || read(t, resp) != "234" {
		t.Error("incorrect byte range")
	}
	img := request(t, "GET", base+play.Cover, "", nil, 200)
	if read(t, img) != "<svg/>" || !strings.Contains(img.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Error("cover must render with active content disabled")
	}
	if read(t, request(t, "GET", base+play.Subtitles[0].URL, "", nil, 200)) != "WEBVTT\n" {
		t.Error("subtitle changed")
	}
}

func TestMediaStreamsBeforeEOF(t *testing.T) {
	resume := make(chan struct{})
	defer close(resume)
	media := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "2")
		io.WriteString(w, "a")
		w.(http.Flusher).Flush()
		select {
		case <-resume:
			io.WriteString(w, "b")
		case <-r.Context().Done():
		}
	}))
	base := server(t, webclient.New(core.Info{APIBaseURL: "http://127.0.0.1:8081", MediaBaseURL: media, Token: coreToken}, ""))
	resp := request(t, "GET", base+"/media/s/id/stream.mp4", "", nil, 200)
	var first [1]byte
	if _, err := io.ReadFull(resp.Body, first[:]); err != nil || first[0] != 'a' {
		t.Fatalf("expected the first chunk before EOF: %v", err)
	}
	resume <- struct{}{}
	if read(t, resp) != "b" {
		t.Error("missing final chunk")
	}
}

func TestNestedHLS(t *testing.T) {
	media := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		root := "http://" + r.Host + "/s/id/"
		switch r.URL.RequestURI() {
		case "/s/id/stream.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,URI=\""+root+"audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=600000\n"+root+"seg.ts?u=abc&s=def\n")
		case "/s/id/seg.ts?u=abc&s=def":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/s/id/key\"\n#EXT-X-MAP:URI=\"init.mp4\"\n"+root+"part.m4s\nhttps://cdn.example/end.ts\n")
		case "/s/id/part.m4s":
			io.WriteString(w, "segment")
		default:
			http.NotFound(w, r)
		}
	}))
	base := server(t, webclient.New(core.Info{APIBaseURL: "http://127.0.0.1:8081", MediaBaseURL: media, Token: coreToken}, ""))
	fetch := func(path string) string { return read(t, request(t, "GET", base+path, "", nil, 200)) }
	master := fetch("/media/s/id/stream.m3u8")
	if master != "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,URI=\"/media/s/id/audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=600000\n/media/s/id/seg.ts?u=abc&s=def\n" {
		t.Fatal("wrong master playlist")
	}
	child := fetch(strings.Split(master, "\n")[3])
	if child != "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/media/s/id/key\"\n#EXT-X-MAP:URI=\"init.mp4\"\n/media/s/id/part.m4s\nhttps://cdn.example/end.ts\n" {
		t.Fatal("wrong media playlist")
	}
	if fetch(strings.Split(child, "\n")[3]) != "segment" {
		t.Fatal("segment not reachable")
	}
}

func TestWebSockets(t *testing.T) {
	api := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+coreToken || r.Header.Get("Cookie") != "" {
			t.Error("wrong websocket credentials")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		data := `{"text":"hello"}`
		if r.URL.Path == "/api/v1/events" {
			data = `{"fileUrl":"http://` + r.Host + `/api/v1/downloads/d/file?token=` + coreToken + `"}`
		} else if r.URL.Query().Get("roomId") != "live:3" {
			t.Error("lost room ID")
		}
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(data)); err != nil {
			t.Error(err)
		}
	}))
	base := server(t, webclient.New(core.Info{APIBaseURL: api, MediaBaseURL: "http://127.0.0.1:8082", Token: coreToken}, "demo"))
	cookies := login(t, base)
	cookies.Set("Origin", base)
	for path, want := range map[string]string{
		"/api/v1/events":                     `{"fileUrl":"/api/v1/downloads/d/file"}`,
		"/api/v1/danmaku/ws?roomId=live%3A3": `{"text":"hello"}`,
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		conn, _, err := websocket.Dial(ctx, base+path, &websocket.DialOptions{HTTPHeader: cookies})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		_, b, err := conn.Read(ctx)
		conn.CloseNow()
		cancel()
		if err != nil || strings.TrimSpace(string(b)) != want {
			t.Fatalf("%s: incorrect websocket payload (read error %v)", path, err)
		}
	}
}
