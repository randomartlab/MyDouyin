package yt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLiveChatPolling(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "SID=test" {
			t.Error("missing configured WEB cookie")
		}
		if r.Method == http.MethodGet {
			if r.URL.Path != "/live_chat" || r.URL.Query().Get("v") != "publicid001" || r.URL.Query().Get("is_popout") != "1" {
				t.Error("incorrect init path")
			}
			fmt.Fprint(w, `<script>ytcfg.set({"INNERTUBE_CLIENT_VERSION":"chat-version","VISITOR_DATA":"chat-visitor"});window["ytInitialData"] = {"contents":{"liveChatRenderer":{"header":{"liveChatHeaderRenderer":{"viewSelector":{"sortFilterSubMenuRenderer":{"subMenuItems":[{"selected":true,"continuation":{"reloadContinuationData":{"continuation":"top"}}},{"selected":false,"continuation":{"reloadContinuationData":{"continuation":"first"}}}]}}}},"continuations":[{"timedContinuationData":{"continuation":"top","timeoutMs":1}}]}}};</script>`)
			return
		}
		polls++
		if r.URL.Path != "/youtubei/v1/live_chat/get_live_chat" {
			t.Error("incorrect poll path")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if getPath(body, "context", "client", "clientVersion") != "chat-version" || getPath(body, "context", "client", "visitorData") != "chat-visitor" || body["continuation"] != "first" {
			t.Error("incorrect per-chat context", body)
		}
		if r.Header.Get("X-Goog-Visitor-Id") != "chat-visitor" {
			t.Error("missing chat visitor")
		}
		fmt.Fprint(w, `{"continuationContents":{"liveChatContinuation":{"continuations":[{"timedContinuationData":{"continuation":"second","timeoutMs":1000}}],"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{"id":"one","authorName":{"simpleText":"Alice"},"message":{"runs":[{"text":"hello "},{"emoji":{"emojiId":"😀"}}]},"timestampUsec":"1700000000000000"}}}},{"replaceChatItemAction":{"replacementItem":{"liveChatTextMessageRenderer":{"id":"one","message":{"simpleText":"duplicate"}}}}},{"addChatItemAction":{"item":{"liveChatPaidMessageRenderer":{"id":"two","authorName":{"simpleText":"Bob"},"message":{"simpleText":"thanks"},"purchaseAmountText":{"simpleText":"$2"}}}}},{"markChatItemsByAuthorAsDeletedAction":{"externalChannelId":"x"}}]}}}`)
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client(), WebCookies: func() string { return "SID=test" }})
	c.visitorData = "playback-visitor"
	c.clientVersion = "playback-version"
	var messages []LiveChatMessage
	var statuses []bool
	err := c.LiveChat(ctx, "publicid001", func(m LiveChatMessage) {
		messages = append(messages, m)
		if len(messages) == 2 {
			cancel()
		}
	}, func(ok bool, err error) { statuses = append(statuses, ok) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	if polls != 1 || len(messages) != 2 {
		t.Fatalf("polls=%d messages=%+v", polls, messages)
	}
	if messages[0].Text != "hello 😀" || messages[0].User != "Alice" || messages[0].At.Unix() != 1700000000 || !messages[1].Paid || messages[1].Amount != "$2" {
		t.Fatalf("messages=%+v", messages)
	}
	if !reflect.DeepEqual(statuses, []bool{true}) {
		t.Fatalf("statuses=%v", statuses)
	}
	if c.visitorData != "playback-visitor" || c.clientVersion != "playback-version" {
		t.Fatal("modified playback context")
	}
}

func TestLiveChatUnavailable(t *testing.T) {
	for _, page := range []string{
		`<script>var ytInitialData = {"contents":{"liveChatRenderer":{"isReplay":true,"continuations":[{"reloadContinuationData":{"continuation":"replay"}}]}}};</script>`,
		`<script>var ytInitialData = {"contents":{"messageRenderer":{"text":{"simpleText":"Chat disabled"}}}};</script>`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, page) }))
		c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
		statuses := 0
		err := c.LiveChat(context.Background(), "publicid001", nil, func(ok bool, err error) {
			statuses++
			if ok || !errors.Is(err, ErrLiveChatUnavailable) {
				t.Errorf("status=%v,%v", ok, err)
			}
		})
		srv.Close()
		if !errors.Is(err, ErrLiveChatUnavailable) || statuses != 1 {
			t.Fatalf("err=%v statuses=%d", err, statuses)
		}
	}
}

func TestLiveChatRejectsInvalidVideoID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid IDs must not make requests")
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	for _, id := range []string{"", "id", "../publicid001", "publicid001&x=1", " publicid001"} {
		if err := c.LiveChat(context.Background(), id, nil, nil); err != ErrLiveChatUnavailable {
			t.Fatalf("id=%q err=%v", id, err)
		}
	}
}

func TestLiveChatCancellationInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	done := make(chan error, 1)
	go func() { done <- c.LiveChat(ctx, "publicid001", nil, nil) }()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not cancel")
	}
}

func TestLiveChatRetryRecoveryAndTerminal(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `<script>var ytInitialData = {"contents":{"liveChatRenderer":{"continuations":[{"reloadContinuationData":{"continuation":"a"}}]}}};</script>`)
			return
		}
		polls++
		if polls == 1 {
			http.Error(w, "private-token", http.StatusServiceUnavailable)
			return
		}
		if polls == 2 {
			fmt.Fprint(w, `{"continuationContents":{"liveChatContinuation":{"continuations":[{"invalidationContinuationData":{"continuation":"b","timeoutMs":1}}]}}}`)
			return
		}
		fmt.Fprint(w, `{"continuationContents":{"liveChatContinuation":{"actions":[]}}}`)
	}))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	var statuses []string
	err := c.LiveChat(ctx, "publicid001", nil, func(ok bool, err error) { statuses = append(statuses, fmt.Sprint(ok, ":", err)) })
	if err != ErrLiveChatUnavailable || polls != 3 {
		t.Fatalf("err=%v polls=%d", err, polls)
	}
	expected := []string{"false:" + ErrLiveChatRequest.Error(), "true:<nil>", "false:" + ErrLiveChatUnavailable.Error()}
	if !reflect.DeepEqual(statuses, expected) {
		t.Fatalf("statuses=%v", statuses)
	}
}

func TestLiveChatContinuationAndMessages(t *testing.T) {
	for _, tc := range []struct {
		ms   int
		want time.Duration
	}{{0, time.Second}, {500, time.Second}, {2000, 2 * time.Second}, {90000, 15 * time.Second}} {
		token, delay := liveChatContinuation(map[string]any{"continuations": []any{map[string]any{"timedContinuationData": map[string]any{"continuation": "t", "timeoutMs": tc.ms}}}})
		if token != "t" || delay != tc.want {
			t.Fatalf("token=%q delay=%v", token, delay)
		}
	}
	var r map[string]any
	if err := json.Unmarshal([]byte(`{"actions":[{"addChatItemAction":{"item":{"liveChatMembershipItemRenderer":{"id":"m","headerSubtext":{"runs":[{"text":"Member "},{"emoji":{"shortcuts":[":wave:"]}}]}}}}},{"replayChatItemAction":{"actions":[{"addChatItemAction":{"item":{"liveChatTextMessageRenderer":{"id":"replay","message":{"simpleText":"skip"}}}}}]}},{"removeChatItemAction":{"targetItemId":"m"}}]}`), &r); err != nil {
		t.Fatal(err)
	}
	messages := liveChatMessages(r, time.Now())
	if len(messages) != 1 || messages[0].Text != "Member :wave:" {
		t.Fatalf("messages=%+v", messages)
	}
}

func TestLiveChatPollSafeErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"error":{"message":"secret-token"}}`) }))
	defer srv.Close()
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	_, err := c.liveChatPoll(context.Background(), liveChatSession{version: "v"}, "secret-token")
	if err != ErrLiveChatRequest || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe error: %v", err)
	}
}
