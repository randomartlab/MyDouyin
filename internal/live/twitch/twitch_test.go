package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"douyin/internal/live"
)

// A master playlist as Usher serves it (2026-12), URLs shortened.
const masterFixture = `#EXTM3U
#EXT-X-TWITCH-INFO:NODE="video-edge",MANIFEST-NODE-TYPE="weaver_cluster"
#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="chunked",NAME="1080p60 (source)",AUTOSELECT=YES,DEFAULT=YES
#EXT-X-STREAM-INF:BANDWIDTH=6142508,RESOLUTION=1920x1080,CODECS="avc1.64002A,mp4a.40.2",VIDEO="chunked",FRAME-RATE=60.000
https://edge.example/v1/playlist/source.m3u8
#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="480p30",NAME="480p",AUTOSELECT=YES,DEFAULT=YES
#EXT-X-STREAM-INF:BANDWIDTH=1427999,RESOLUTION=852x480,CODECS="avc1.4D401F,mp4a.40.2",VIDEO="480p30",FRAME-RATE=30.000
https://edge.example/v1/playlist/480.m3u8
#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="720p60",NAME="720p60",AUTOSELECT=YES,DEFAULT=YES
#EXT-X-STREAM-INF:BANDWIDTH=3422999,RESOLUTION=1280x720,CODECS="avc1.4D4020,mp4a.40.2",VIDEO="720p60",FRAME-RATE=60.000
https://edge.example/v1/playlist/720.m3u8
#EXT-X-MEDIA:TYPE=VIDEO,GROUP-ID="audio_only",NAME="audio_only",AUTOSELECT=NO,DEFAULT=NO
#EXT-X-STREAM-INF:BANDWIDTH=160000,CODECS="mp4a.40.2",VIDEO="audio_only"
https://edge.example/v1/playlist/audio.m3u8
`

func TestParseMasterBestFirstWithoutAudioOnly(t *testing.T) {
	vs := parseMaster(masterFixture)
	var got []string
	for _, v := range vs {
		got = append(got, v.ID+"="+v.Name)
	}
	if strings.Join(got, ",") != "chunked=1080p60 (source),720p60=720p60,480p30=480p" {
		t.Fatalf("variants %v", got)
	}
	if vs[1].URL != "https://edge.example/v1/playlist/720.m3u8" || vs[1].Height != 720 {
		t.Fatalf("720p variant %+v", vs[1])
	}
	for _, tc := range []struct {
		id          string
		autoHighest bool
		want        string
	}{
		{"480p30", true, "480p30"}, // asked for wins
		{"", true, "chunked"},      // the source
		{"", false, "720p60"},      // the best at most 720p
		{"gone", false, "chunked"}, // an ID no longer listed: the best
	} {
		if v := vs[pickVariant(vs, tc.id, tc.autoHighest)]; v.ID != tc.want {
			t.Errorf("pick(%q, %v) = %s, want %s", tc.id, tc.autoHighest, v.ID, tc.want)
		}
	}
}

// fakeTwitch serves /gql and Usher for the channels it knows.
type fakeTwitch struct {
	channels  map[string]string // login -> its user JSON
	forbidden bool
	usher     func(login string) (int, string)

	mu        sync.Mutex
	usherHits []string
}

func (f *fakeTwitch) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/gql" {
		if r.Header.Get("Client-ID") != webClientID {
			http.Error(w, "no client id", http.StatusBadRequest)
			return
		}
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		login, _ := body.Variables["login"].(string)
		user := f.channels[login]
		if user == "" {
			user = "null"
		}
		data := map[string]json.RawMessage{}
		switch {
		case strings.Contains(body.Query, "searchFor"):
			var items []string
			for _, u := range f.channels {
				items = append(items, u)
			}
			data["searchFor"] = json.RawMessage(`{"channels":{"items":[` + strings.Join(items, ",") + `]}}`)
			data["exact"] = json.RawMessage(user)
		case strings.Contains(body.Query, "streamPlaybackAccessToken"):
			data["user"] = json.RawMessage(user)
			data["streamPlaybackAccessToken"] = json.RawMessage(`{"value":"{\"channel\":\"` + login + `\"}","signature":"SIG",` +
				`"authorization":{"isForbidden":` + map[bool]string{true: "true", false: "false"}[f.forbidden] + `,"forbiddenReasonCode":"GEOBLOCKED"}}`)
		default:
			data["user"] = json.RawMessage(user)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		return
	}
	if login, ok := strings.CutPrefix(r.URL.Path, "/api/channel/hls/"); ok {
		login = strings.TrimSuffix(login, ".m3u8")
		f.mu.Lock()
		f.usherHits = append(f.usherHits, login+"?sig="+r.URL.Query().Get("sig")+"&token="+r.URL.Query().Get("token"))
		f.mu.Unlock()
		code, body := http.StatusOK, masterFixture
		if f.usher != nil {
			code, body = f.usher(login)
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
		return
	}
	http.NotFound(w, r)
}

const (
	liveUser    = `{"login":"bigstream","displayName":"BigStream","profileImageURL":"https://img/a.png","stream":{"title":"Ranked grind","viewersCount":4321,"game":{"displayName":"VALORANT"},"previewImageURL":"https://img/p.jpg"},"broadcastSettings":{"title":"Ranked grind","game":{"displayName":"VALORANT"}}}`
	offlineUser = `{"login":"sleepy","displayName":"Sleepy","profileImageURL":"https://img/s.png","stream":null,"broadcastSettings":{"title":"Back tomorrow","game":{"displayName":"Just Chatting"}}}`
)

func newFakeClient(t *testing.T, f *fakeTwitch) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	c := NewClient(srv.Client())
	c.GQLURL, c.UsherURL = srv.URL+"/gql", srv.URL
	return c
}

func TestResolveStreamLiveOfflineAndMissing(t *testing.T) {
	f := &fakeTwitch{channels: map[string]string{"bigstream": liveUser, "sleepy": offlineUser}}
	c := newFakeClient(t, f)
	ctx := t.Context()

	plan, err := c.ResolveStream(ctx, live.StreamRequest{Platform: live.PlatformTwitch, RoomID: "BigStream"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.State != live.StateLive || plan.RoomID != "bigstream" || plan.Anchor != "BigStream" ||
		plan.Title != "Ranked grind" || plan.Category != "VALORANT" {
		t.Fatalf("plan %+v", plan)
	}
	// Not asked for the highest: 720p; the HLS URL is that variant's.
	if plan.HlsURL != "https://edge.example/v1/playlist/720.m3u8" || plan.FlvURL != "" || len(plan.Qualities) != 3 || !plan.Qualities[1].Active {
		t.Fatalf("plan stream %q %+v", plan.HlsURL, plan.Qualities)
	}
	if f.usherHits[0] != `bigstream?sig=SIG&token={"channel":"bigstream"}` {
		t.Fatalf("usher asked %q", f.usherHits[0])
	}
	plan, err = c.ResolveStream(ctx, live.StreamRequest{Platform: live.PlatformTwitch, RoomID: "bigstream", QualityID: "480p30"})
	if err != nil || plan.HlsURL != "https://edge.example/v1/playlist/480.m3u8" {
		t.Fatalf("480p: %q %v", plan.HlsURL, err)
	}

	hits := len(f.usherHits)
	plan, err = c.ResolveStream(ctx, live.StreamRequest{Platform: live.PlatformTwitch, RoomID: "sleepy"})
	if err != nil || plan.State != live.StateOffline || plan.Title != "Back tomorrow" || len(f.usherHits) != hits {
		t.Fatalf("offline: %+v %v (usher asked %d)", plan, err, len(f.usherHits)-hits)
	}

	if _, err := c.ResolveStream(ctx, live.StreamRequest{RoomID: "nobody"}); !errors.Is(err, ErrChannelNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.ResolveStream(ctx, live.StreamRequest{RoomID: "not a login!"}); !errors.Is(err, ErrChannelNotFound) {
		t.Fatalf("bad login: %v", err)
	}
}

func TestResolveStreamUsherEndedAndForbidden(t *testing.T) {
	f := &fakeTwitch{channels: map[string]string{"bigstream": liveUser},
		usher: func(string) (int, string) { return http.StatusNotFound, `[{"error":"Can not find channel"}]` }}
	plan, err := newFakeClient(t, f).ResolveStream(t.Context(), live.StreamRequest{RoomID: "bigstream"})
	if err != nil || plan.State != live.StateOffline {
		t.Fatalf("ended between the calls: %+v %v", plan, err)
	}

	f = &fakeTwitch{channels: map[string]string{"bigstream": liveUser}, forbidden: true}
	if _, err := newFakeClient(t, f).ResolveStream(t.Context(), live.StreamRequest{RoomID: "bigstream"}); err == nil || !strings.Contains(err.Error(), "GEOBLOCKED") {
		t.Fatalf("forbidden: %v", err)
	}
}

func TestCheckStatusAndSearchExactFirst(t *testing.T) {
	f := &fakeTwitch{channels: map[string]string{"bigstream": liveUser, "sleepy": offlineUser}}
	c := newFakeClient(t, f)
	st, err := c.CheckStatus(t.Context(), "bigstream")
	if err != nil || st.State != live.StateLive || st.Cover != "https://img/p.jpg" || st.Avatar != "https://img/a.png" {
		t.Fatalf("status %+v %v", st, err)
	}

	rooms, err := c.SearchRooms(t.Context(), "Sleepy", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 2 || rooms[0].RoomID != "sleepy" || rooms[0].State != live.StateOffline || rooms[0].Title != "Back tomorrow" {
		t.Fatalf("search %+v", rooms)
	}
	if rooms[1].RoomID != "bigstream" || rooms[1].Online != 4321 || rooms[1].Platform != live.PlatformTwitch {
		t.Fatalf("second result %+v", rooms[1])
	}
}

func TestParseIRCChatMessage(t *testing.T) {
	raw := `@badge-info=;color=#1E90FF;display-name=Cool\sGuy;id=abc-123;mod=0 :coolguy!coolguy@coolguy.tmi.twitch.tv PRIVMSG #bigstream :gg wp :)`
	m, ok := parseIRC(raw + "\r")
	if !ok {
		t.Fatal("not parsed")
	}
	msg, ok := m.chatMessage(time.Unix(1, 0))
	if !ok || msg.ID != "abc-123" || msg.User != "Cool Guy" || msg.Text != "gg wp :)" || msg.Color != 0x1e90ff {
		t.Fatalf("msg %+v", msg)
	}
	m, _ = parseIRC(":someone!someone@x PRIVMSG #bigstream :\x01ACTION waves\x01")
	if msg, ok := m.chatMessage(time.Time{}); !ok || msg.Text != "waves" || msg.User != "someone" {
		t.Fatalf("action %+v", msg)
	}
	m, _ = parseIRC(":tmi.twitch.tv 001 justinfan123 :Welcome, GLHF!")
	if _, ok := m.chatMessage(time.Time{}); ok {
		t.Fatal("a numeric reply is no chat message")
	}
}

func TestConnectDanmakuJoinsAnonymouslyAndAnswersPing(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			line := strings.TrimSpace(string(data))
			mu.Lock()
			lines = append(lines, line)
			mu.Unlock()
			switch {
			case strings.HasPrefix(line, "JOIN "):
				_ = conn.Write(ctx, websocket.MessageText, []byte(":justinfan1!justinfan1@x JOIN #bigstream\r\nPING :tmi.twitch.tv\r\n"))
			case strings.HasPrefix(line, "PONG "):
				_ = conn.Write(ctx, websocket.MessageText, []byte("@display-name=Viewer;id=m1 :viewer!viewer@x PRIVMSG #bigstream :hello\r\n"))
			}
		}
	}))
	defer srv.Close()
	c := NewClient(nil)
	c.IRCURL = "ws" + strings.TrimPrefix(srv.URL, "http")

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	online := false
	ctx = live.WithDanmakuStatus(ctx, func(on bool, _ error) { online = online || on })
	var got live.DanmakuMsg
	_ = c.ConnectDanmaku(ctx, "BigStream", func(m live.DanmakuMsg) { got = m; cancel() })

	if got.Text != "hello" || got.User != "Viewer" || got.ID != "m1" || !online {
		t.Fatalf("got %+v online=%v", got, online)
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"PASS SCHMOOPIIE", "NICK justinfan", "JOIN #bigstream", "PONG :tmi.twitch.tv"} {
		if !strings.Contains(joined, want) {
			t.Errorf("client never sent %q in:\n%s", want, joined)
		}
	}
}
