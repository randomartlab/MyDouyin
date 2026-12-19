package yt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestLiveSubscriptionsPreserveLiveShelfAndFeedScope(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	browse := func(cursor, response string) FeedPage {
		t.Helper()
		type result struct {
			page FeedPage
			err  error
		}
		done := make(chan result, 1)
		go func() { p, err := c.LiveSubscriptions(t.Context(), cursor); done <- result{p, err} }()
		req := tr.next(t, "/youtubei/v1/browse")
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if req.Header.Get("Authorization") != "Bearer access-A" || getPath(body, "context", "client", "clientName") != "TVHTML5" || cursor == "" && body["browseId"] != BrowseSubs || cursor != "" && (body["continuation"] != cursor || body["browseId"] != nil) {
			t.Fatalf("authenticated subscriptions request = %+v", body)
		}
		req.respond(http.StatusOK, response)
		got := <-done
		if got.err != nil {
			t.Fatal(got.err)
		}
		return got.page
	}
	page := browse("", `{"contents":{"tvBrowseRenderer":{"content":{"tvSecondaryNavRenderer":{"sections":[{"tvSecondaryNavSectionRenderer":{"tabs":[
		{"tabRenderer":{"title":"All","content":{"tvSurfaceContentRenderer":{"content":{"sectionListRenderer":{"contents":[
			{"shelfRenderer":{"headerRenderer":{"shelfHeaderRenderer":{"title":"Live now"}},"content":{"horizontalListRenderer":{"items":`+liveTestCards+`}}}},
			{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"older"}}}}
		],"recommendations":{"videoRenderer":{"videoId":"outside0001","title":"Not subscribed","badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}}}}}}},
		{"tabRenderer":{"title":"KyleX","endpoint":{"browseEndpoint":{"browseId":"FEsubscriptions","params":"igMaChhVQ05zMGFWNWk3VFJ3UXpPeVVzZVNfd3c%3D"}},"thumbnail":{"thumbnails":[{"url":"//avatar.test/sub"}]},"content":{"sectionListRenderer":{"contents":[{"videoRenderer":{"videoId":"outside0002","title":"Other tab","badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}]}}}}
	]}}]}}}},"frameworkUpdates":{"videoRenderer":{"videoId":"outside0003","title":"Mutation","badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}}`)
	var ids []string
	for _, v := range page.Items {
		ids = append(ids, v.ID)
		if !v.IsLive {
			t.Fatalf("nonlive subscription = %+v", v)
		}
	}
	if !slices.Equal(ids, []string{"live0000001", "live0000002"}) || page.Continuation != "older" || !page.HasMore || len(page.Channels) != 1 || page.Channels[0].ID != "UCNs0aV5i7TRwQzOyUseS_ww" {
		t.Fatalf("live subscriptions = %+v", page)
	}
	page = browse("older", `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[{"richItemRenderer":{"content":{"videoRenderer":{"videoId":"live0000003","title":"Final live","badges":[{"metadataBadgeRenderer":{"label":"LIVE"}}]}}}}]}}],"frameworkUpdates":{"nextContinuationData":{"continuation":"wrong"}}}`)
	if len(page.Items) != 1 || page.Items[0].ID != "live0000003" || page.HasMore {
		t.Fatalf("continuation = %+v", page)
	}
}

func TestLiveSubscriptionsKnownEmptyAndMalformed(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		wantErr        bool
	}{
		{"empty grid", `{"contents":{"richGridRenderer":{"contents":[]}}}`, false},
		{"empty message", `{"contents":{"sectionListRenderer":{"contents":[{"messageRenderer":{"text":"No subscriptions"}}]}}}`, false},
		{"uploads only", `{"contents":{"richGridRenderer":{"contents":[{"videoRenderer":{"videoId":"past0000001","title":"Upload"}}]}}}`, false},
		{"ignore shelf cursor", `{"contents":{"sectionListRenderer":{"contents":[{"shelfRenderer":{"content":{"horizontalListRenderer":{"items":[{"videoRenderer":{"videoId":"past0000001","title":"Upload"}}],"continuations":[{"nextContinuationData":{"continuation":"shelf-only"}}]}}}}]}}}`, false},
		{"empty continuation", `{"continuationContents":{"sectionListContinuation":{"contents":[]}}}`, false},
		{"empty action", `{"onResponseReceivedEndpoints":[{"reloadContinuationItemsCommand":{"continuationItems":[]}}]}`, false},
		{"missing feed", `{}`, true},
		{"partial grid", `{"contents":{"richGridRenderer":{}}}`, true},
		{"unknown renderer", `{"contents":{"richGridRenderer":{"contents":[{"newVideoRenderer":{"videoId":"live0000001"}}]}}}`, true},
		{"framework only", `{"frameworkUpdates":{"richGridRenderer":{"contents":[]}}}`, true},
		{"sidebar only", `{"contents":{"twoColumnBrowseResultsRenderer":{"secondaryContents":{"richGridRenderer":{"contents":[]}}}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, tc.response) }))
			defer srv.Close()
			c := New(Config{ProfileDir: t.TempDir(), BaseURL: srv.URL, HTTPClient: srv.Client()})
			c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
			page, err := c.LiveSubscriptions(t.Context(), "")
			if errors.Is(err, ErrLiveSubscriptionsData) != tc.wantErr || !tc.wantErr && err != nil || len(page.Items) != 0 || page.HasMore {
				t.Fatalf("page=%+v err=%v wantErr=%t", page, err, tc.wantErr)
			}
		})
	}
}

func TestLiveSubscriptionsKeepsAggregateContinuation(t *testing.T) {
	response := `{"continuationContents":{"sectionListContinuation":{"contents":[{"shelfRenderer":{"content":{"horizontalListRenderer":{"items":[{"videoRenderer":{"videoId":"past0000001","title":"Upload"}}],"continuations":[{"nextContinuationData":{"continuation":"shelf-only"}}]}}}}],"continuations":[{"nextContinuationData":{"continuation":"aggregate-next"}}]}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, response) }))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
	page, err := c.LiveSubscriptions(t.Context(), "previous")
	if err != nil || !page.HasMore || page.Continuation != "aggregate-next" {
		t.Fatalf("aggregate cursor=%+v %v", page, err)
	}
}

func TestLiveSubscriptionsLoginCancellationAndLogout(t *testing.T) {
	c, tr := newSessionTestClient(t)
	if _, err := c.LiveSubscriptions(t.Context(), ""); !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("signed out = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.LiveSubscriptions(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled = %v", err)
	}
	tr.login(t, c, "A")
	done := make(chan error, 1)
	go func() { _, err := c.LiveSubscriptions(t.Context(), ""); done <- err }()
	req := tr.next(t, "/youtubei/v1/browse")
	if err := c.Logout(); err != nil {
		t.Fatal(err)
	}
	req.respond(http.StatusOK, `{"contents":{"richGridRenderer":{"contents":[]}}}`)
	if err := <-done; !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("stale account result = %v", err)
	}
}

func subscriptionTestCard(id string, live bool) string {
	badge := ""
	if live {
		badge = `,"badges":[{"metadataBadgeRenderer":{"style":"BADGE_STYLE_TYPE_LIVE_NOW"}}]`
	}
	return `{"videoRenderer":{"videoId":"` + id + `","title":"` + id + `"` + badge + `}}`
}

func subscriptionTestShelf(items, token string) string {
	return `{"shelfRenderer":{"content":{"horizontalListRenderer":{"items":[` + items + `],"continuations":[{"nextContinuationData":{"continuation":"` + token + `"}}]}}}}`
}

func TestLiveSubscriptionsPaginatesLiveShelvesSeparatelyFromAggregate(t *testing.T) {
	first := subscriptionTestCard("live0000001", true)
	second := subscriptionTestCard("live0000002", true)
	third := subscriptionTestCard("live0000003", true)
	responses := map[string]string{
		"": `{"contents":{"sectionListRenderer":{"contents":[` +
			subscriptionTestShelf(first, "live-next") + `,` +
			subscriptionTestShelf(subscriptionTestCard("past0000001", false), "uploads-next") + `,
			{"shelfRenderer":{"tvhtml5ShelfRendererType":"TVHTML5_SHELF_RENDERER_TYPE_SHORTS","content":{"horizontalListRenderer":{"items":[{"reelItemRenderer":{"videoId":"short000001","headline":"Short"}}],"continuations":[{"nextContinuationData":{"continuation":"shorts-next"}}]}}}},
			{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"feed-next"}}}}
		],"recommendations":` + subscriptionTestShelf(second, "recommendation-next") + `}},"frameworkUpdates":` + subscriptionTestShelf(third, "framework-next") + `}`,
		"live-next": `{"continuationContents":{"horizontalListContinuation":{"items":[` + first + `,` + second + `],"continuations":[{"nextContinuationData":{"continuation":"live-last"}}]}}}`,
		"live-last": `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[` + second + `,` + third + `,` + subscriptionTestCard("past0000002", false) + `]}}]}`,
		"feed-next": `{"continuationContents":{"sectionListContinuation":{"contents":[` + subscriptionTestCard("live0000004", true) + `]}}}`,
	}
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/youtubei/v1/browse" || r.Header.Get("Authorization") != "Bearer test" || getPath(body, "context", "client", "clientName") != "TVHTML5" {
			t.Errorf("shelf request does not use existing OAuth: %s %+v", r.URL.Path, body)
		}
		token := asString(body["continuation"])
		calls = append(calls, token)
		if token == "" && body["browseId"] != BrowseSubs || token != "" && body["browseId"] != nil {
			t.Errorf("browse body=%+v", body)
		}
		response, ok := responses[token]
		if !ok {
			t.Errorf("must not request ordinary shelf, recommendation or aggregate cursor automatically: %q", token)
			http.Error(w, "unexpected cursor", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, response)
	}))
	defer srv.Close()
	c := New(Config{ProfileDir: t.TempDir(), BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
	page, err := c.LiveSubscriptions(t.Context(), "")
	var ids []string
	for _, v := range page.Items {
		ids = append(ids, v.ID)
	}
	if err != nil || !slices.Equal(ids, []string{"live0000001", "live0000002", "live0000003"}) || !slices.Equal(calls, []string{"", "live-next", "live-last"}) || page.Continuation != "feed-next" || !page.HasMore {
		t.Fatalf("live shelf pagination page=%+v ids=%v requests=%v err=%v", page, ids, calls, err)
	}
	page, err = c.LiveSubscriptions(t.Context(), page.Continuation)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "live0000004" || page.HasMore || !slices.Equal(calls, []string{"", "live-next", "live-last", "feed-next"}) {
		t.Fatalf("independent aggregate pagination page=%+v calls=%v err=%v", page, calls, err)
	}
}

func TestLiveSubscriptionsShelfPaginationFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response func(string, int) string
		status   int
	}{
		{"repeated token", func(string, int) string {
			return `{"continuationContents":{"horizontalListContinuation":{"items":[],"continuations":[{"nextContinuationData":{"continuation":"live-next"}}]}}}`
		}, http.StatusOK},
		{"unsupported response", func(string, int) string { return `{}` }, http.StatusOK},
		{"unknown shelf item", func(string, int) string {
			return `{"continuationContents":{"horizontalListContinuation":{"items":[{"unknownVideoRenderer":{"videoId":"live0000002"}}]}}}`
		}, http.StatusOK},
		{"page limit", func(_ string, n int) string {
			return fmt.Sprintf(`{"continuationContents":{"horizontalListContinuation":{"items":[],"continuations":[{"nextContinuationData":{"continuation":"page-%d"}}]}}}`, n)
		}, http.StatusOK},
		{"request failure", func(string, int) string { return `unavailable` }, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if token := asString(body["continuation"]); token == "" {
					_, _ = io.WriteString(w, `{"contents":{"sectionListRenderer":{"contents":[`+subscriptionTestShelf(subscriptionTestCard("live0000001", true), "live-next")+`]}}}`)
				} else {
					calls++
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.response(token, calls))
				}
			}))
			defer srv.Close()
			c := New(Config{ProfileDir: t.TempDir(), BaseURL: srv.URL, HTTPClient: srv.Client()})
			c.session.OAuth = &oauthToken{AccessToken: "test", ExpiresAt: time.Now().Add(time.Hour)}
			page, err := c.LiveSubscriptions(t.Context(), "")
			if tc.name == "page limit" {
				if !errors.Is(err, ErrLiveSubscriptionsLimit) || len(page.Items) != 1 || calls+1 != LiveSubscriptionPages {
					t.Fatalf("truncated shelf page=%+v calls=%d err=%v", page, calls, err)
				}
				return
			}
			if err == nil || len(page.Items) != 0 || page.HasMore || calls >= LiveSubscriptionPages {
				t.Fatalf("partial shelf must fail page=%+v calls=%d err=%v", page, calls, err)
			}
			if tc.status == http.StatusOK && !errors.Is(err, ErrLiveSubscriptionsData) {
				t.Fatalf("shelf structural error=%v", err)
			}
			if tc.name == "repeated token" && calls != 1 {
				t.Fatalf("wrong request bound=%d", calls)
			}
		})
	}
}

func TestLiveSubscriptionBatchAccountAndBudget(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	b := NewLiveSubscriptionBatch(c)
	b.remaining = 3
	done := make(chan error, 1)
	go func() { _, err := b.Next(t.Context(), ""); done <- err }()
	tr.next(t, "/youtubei/v1/browse").respond(http.StatusOK, `{"contents":{"sectionListRenderer":{"contents":[`+subscriptionTestShelf(subscriptionTestCard("live0000001", true), "shelf")+`,{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"next"}}}}]}}}`)
	tr.next(t, "/youtubei/v1/browse").respond(http.StatusOK, `{"continuationContents":{"horizontalListContinuation":{"items":[]}}}`)
	if err := <-done; err != nil || b.remaining != 1 {
		t.Fatalf("feed and shelf must share the budget: %v remaining=%d", err, b.remaining)
	}
	go func() { _, err := b.Next(t.Context(), "next"); done <- err }()
	tr.next(t, "/youtubei/v1/browse").respond(http.StatusOK, `{"contents":{"sectionListRenderer":{"contents":[`+subscriptionTestShelf(subscriptionTestCard("live0000002", true), "shelf2")+`]}}}`)
	if err := <-done; !errors.Is(err, ErrLiveSubscriptionsLimit) {
		t.Fatalf("nested page exceeded shared budget: %v", err)
	}
	tr.login(t, c, "B")
	if _, err := b.Next(t.Context(), "later"); !errors.Is(err, ErrNeedLogin) || b.Current() {
		t.Fatalf("stale batch survived saved-account switch: %v", err)
	}
}

func TestLiveSubscriptionsShelfCancellationAndLogout(t *testing.T) {
	for _, logout := range []bool{false, true} {
		t.Run(fmt.Sprint(logout), func(t *testing.T) {
			c, tr := newSessionTestClient(t)
			tr.login(t, c, "A")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := c.LiveSubscriptions(ctx, ""); done <- err }()
			tr.next(t, "/youtubei/v1/browse").respond(http.StatusOK, `{"contents":{"sectionListRenderer":{"contents":[`+subscriptionTestShelf(subscriptionTestCard("live0000001", true), "live-next")+`]}}}`)
			shelf := tr.next(t, "/youtubei/v1/browse")
			want := context.Canceled
			if logout {
				want = ErrNeedLogin
				if err := c.Logout(); err != nil {
					t.Fatal(err)
				}
				shelf.respond(http.StatusOK, `{"continuationContents":{"horizontalListContinuation":{"items":[]}}}`)
			} else {
				cancel()
			}
			if err := <-done; !errors.Is(err, want) {
				t.Fatalf("stale shelf response error=%v want=%v", err, want)
			}
		})
	}
}
