package companion

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"douyin/internal/hub"
)

func startPair(t *testing.T, h Handlers) (*Server, *Client) {
	t.Helper()
	s := NewServer(ServerConfig{StateDir: t.TempDir(), Name: "书房电脑"}, h)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	c := NewClient(filepath.Join(t.TempDir(), "pair.json"), "tv-1", "客厅电视")
	code, _ := s.NewCode()
	ctx := context.Background()
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	if _, err := c.Pair(ctx, "127.0.0.1", s.Port(), wrong); err == nil {
		t.Fatal("a wrong code paired")
	}
	if _, err := c.Pair(ctx, "127.0.0.1", s.Port(), code); err != nil {
		t.Fatalf("pair: %v", err)
	}
	if _, err := c.Pair(ctx, "127.0.0.1", s.Port(), code); err == nil {
		t.Fatal("a spent code paired again")
	}
	return s, c
}

func TestPairExportAndSealedBody(t *testing.T) {
	_, c := startPair(t, Handlers{Export: func(_ context.Context, parts []string) (Export, error) {
		return Export{Files: []File{{Path: "Douyin/bilibili-session.json", Data: []byte(`{"sess":"` + strings.Join(parts, "+") + `"}`)}}}, nil
	}})
	ping, err := c.Ping(context.Background())
	if err != nil || ping.PeerName != "书房电脑" {
		t.Fatalf("ping = %+v, %v", ping, err)
	}
	exp, err := c.Export(context.Background(), PartSessions)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Files) != 1 || string(exp.Files[0].Data) != `{"sess":"sessions"}` {
		t.Fatalf("export = %+v", exp)
	}
}

func TestWebEvalPreservesSessionAttributes(t *testing.T) {
	session := WebCookie{Name: "sessionid", Value: "test", Domain: ".douyin.com", Path: "/", Secure: true, HTTPOnly: true, Expires: 2000000000}
	_, c := startPair(t, Handlers{WebEval: func(_ context.Context, req WebEvalRequest) (WebEvalResult, error) {
		if req.Op != OpCookies || req.Platform != "douyin" {
			return WebEvalResult{}, errors.New("wrong page")
		}
		return WebEvalResult{Cookies: []WebCookie{session}}, nil
	}})
	result, err := c.WebEval(t.Context(), WebEvalRequest{Platform: "douyin", Op: OpCookies})
	if err != nil || len(result.Cookies) != 1 || result.Cookies[0] != session {
		t.Fatalf("lost desktop cookie attributes: %v", err)
	}
}

func TestSignedRequestsRejectStrangersAndReplays(t *testing.T) {
	s, c := startPair(t, Handlers{})
	base := "http://127.0.0.1:" + strconv.Itoa(s.Port())
	resp, err := http.Get(base + "/companion/v1/ping")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned ping = %d", resp.StatusCode)
	}
	p, key, _ := c.current()
	auth := authHeader(key, p.DeviceID, http.MethodGet, "/companion/v1/ping", nil, time.Now())
	for i, want := range []int{http.StatusOK, http.StatusUnauthorized} {
		req, _ := http.NewRequest(http.MethodGet, base+"/companion/v1/ping", nil)
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("request %d = %d, want %d", i, resp.StatusCode, want)
		}
		if i == 0 && strings.Contains(string(body), "书房电脑") {
			t.Fatal("the answer is not sealed")
		}
	}
}

func TestHistorySyncIsLastWriteWins(t *testing.T) {
	desk, _ := hub.OpenLog("")
	t0 := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	desk.Record(hub.Item{Source: hub.Bili, ID: "BV1", Episode: 2, Progress: 300 * time.Second, WatchedAt: t0.Add(time.Hour)})
	desk.Record(hub.Item{Source: hub.TVBox, ID: "v1", Episode: 1, Progress: 60 * time.Second, WatchedAt: t0})
	_, c := startPair(t, Handlers{History: desk})
	tv := []hub.Item{
		{Source: hub.Bili, ID: "BV1", Episode: 1, Progress: 900 * time.Second, WatchedAt: t0},                   // older: loses
		{Source: hub.TVBox, ID: "v1", Episode: 3, Progress: 30 * time.Second, WatchedAt: t0.Add(2 * time.Hour)}, // newer: wins
	}
	for range 2 { // idempotent
		merged, err := c.SyncHistory(context.Background(), tv)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]hub.Item{}
		for _, it := range merged {
			got[it.Key()] = it
		}
		if b := got["bili:BV1"]; b.Episode != 2 || b.Progress != 300*time.Second {
			t.Fatalf("bili = %+v, want the desktop's later play", b)
		}
		if v := got["tvbox:v1"]; v.Episode != 3 || v.Progress != 30*time.Second {
			t.Fatalf("tvbox = %+v, want the TV's later play", v)
		}
		if len(merged) != 2 {
			t.Fatalf("merged %d items", len(merged))
		}
	}
}

func TestHandoffReachesTheTV(t *testing.T) {
	s, c := startPair(t, Handlers{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Event, 1)
	online := make(chan bool, 4)
	go c.Run(ctx, func(ev Event) { got <- ev }, func(on bool) { online <- on })
	select {
	case on := <-online:
		if !on {
			t.Fatal("went offline first")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("event stream never came up")
	}
	if n := s.Handoff(Handoff{Item: hub.Item{Source: hub.Bili, ID: "BV9"}, PositionSec: 42, Episode: 1}); n != 1 {
		t.Fatalf("handoff sent to %d TVs", n)
	}
	select {
	case ev := <-got:
		var h Handoff
		if ev.Type != EvHandoff || json.Unmarshal(ev.Payload, &h) != nil || h.Item.ID != "BV9" || h.PositionSec != 42 {
			t.Fatalf("event = %s %s", ev.Type, ev.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handoff never arrived")
	}
}

func TestEngineRouteForwardsWithTheDeviceKey(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "engine:"+r.URL.Path)
	}))
	defer engine.Close()
	_, c := startPair(t, Handlers{EngineURL: func(context.Context) (string, error) { return engine.URL, nil }})
	resp, err := http.Get(c.EngineURL() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "engine:/health" {
		t.Fatalf("engine answered %q", body)
	}
	bad := strings.Replace(c.EngineURL(), "/engine/", "/engine/0", 1)
	resp, err = http.Get(bad + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a wrong engine key = %d", resp.StatusCode)
	}
}

func TestMDNSAnswerRoundTrip(t *testing.T) {
	b, err := mdnsAnswer(7, Peer{ID: "abc", Name: "书房 电脑", Version: Version, Host: "192.168.1.5", Port: 4321})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := parseMDNS(b, &net.UDPAddr{IP: net.IPv4(10, 0, 0, 1)})
	if !ok || p.ID != "abc" || p.Host != "192.168.1.5" || p.Port != 4321 || p.Name != "书房 电脑" {
		t.Fatalf("parsed %+v %v", p, ok)
	}
}

func TestAuthedMapsStatusAndUnpairedErrors(t *testing.T) {
	s, c := startPair(t, Handlers{})
	p, key, err := c.current()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"bad_request", statusError{status: http.StatusBadRequest, err: errors.New("bad input")}, http.StatusBadRequest},
		{"unpaired", errUnpaired, http.StatusUnauthorized},
		{"upstream", errors.New("boom"), http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := s.authed(func(*http.Request, Device, []byte) (any, error) {
				return nil, tc.err
			})
			req := httptest.NewRequest(http.MethodPost, "/companion/v1/test", nil)
			req.Header.Set("Authorization", authHeader(key, p.DeviceID, http.MethodPost, "/companion/v1/test", nil, time.Now()))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestServerPersistsAndRebindsPortAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	wantPort := freeTCPPort(t)

	s1 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑", Port: wantPort}, Handlers{})
	if err := s1.Start(); err != nil {
		t.Fatalf("first Start(%d): %v", wantPort, err)
	}
	if s1.Port() != wantPort {
		s1.Close()
		t.Fatalf("first Port() = %d, want %d", s1.Port(), wantPort)
	}
	s1.Close()

	// Restart with Port: 0 must load and rebind the exact persisted port.
	s2 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑"}, Handlers{})
	if err := s2.Start(); err != nil {
		t.Fatalf("second Start(): %v", err)
	}
	defer s2.Close()
	if s2.Port() != wantPort {
		t.Fatalf("restarted Port() = %d, want %d", s2.Port(), wantPort)
	}
}

func TestServerDefaultPortAndOccupiedFallback(t *testing.T) {
	// Occupy a known port and seed companion.json with it.
	occupy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	occupiedPort := occupy.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { occupy.Close() })

	dir := t.TempDir()
	raw, err := json.Marshal(serverState{PeerID: "peer1", Port: occupiedPort, Devices: map[string]Device{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "companion.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	s1 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑"}, Handlers{})
	if err := s1.Start(); err != nil {
		t.Fatalf("Start with occupied preferred port: %v", err)
	}
	if s1.Port() <= 0 || s1.Port() == occupiedPort {
		s1.Close()
		t.Fatalf("fallback Port() = %d, want non-zero port different from occupied %d", s1.Port(), occupiedPort)
	}
	s1.Close()

	// Fallback must NOT overwrite the saved preferred port in companion.json.
	b, err := os.ReadFile(filepath.Join(dir, "companion.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st serverState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if st.Port != occupiedPort {
		t.Fatalf("persisted port = %d after fallback, want preserved %d", st.Port, occupiedPort)
	}

	// Once the preferred port frees up, restarting rebinds it.
	occupy.Close()
	s2 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑"}, Handlers{})
	if err := s2.Start(); err != nil {
		t.Fatalf("Start after port freed: %v", err)
	}
	defer s2.Close()
	if s2.Port() != occupiedPort {
		t.Fatalf("rebound Port() = %d, want %d", s2.Port(), occupiedPort)
	}
}

func TestServerBindsDefaultPortWhenFree(t *testing.T) {
	probe, err := net.Listen("tcp", ":"+strconv.Itoa(DefaultPort))
	if err != nil {
		t.Skipf("DefaultPort %d is busy on this host: %v", DefaultPort, err)
	}
	probe.Close()

	dir := t.TempDir()
	s1 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑"}, Handlers{})
	if err := s1.Start(); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if s1.Port() != DefaultPort {
		s1.Close()
		t.Fatalf("Port() = %d, want DefaultPort %d", s1.Port(), DefaultPort)
	}
	s1.Close()

	// Verify DefaultPort was persisted and is rebound on restart.
	s2 := NewServer(ServerConfig{StateDir: dir, Name: "书房电脑"}, Handlers{})
	if err := s2.Start(); err != nil {
		t.Fatalf("restart Start(): %v", err)
	}
	defer s2.Close()
	if s2.Port() != DefaultPort {
		t.Fatalf("restarted Port() = %d, want DefaultPort %d", s2.Port(), DefaultPort)
	}
}
