package hg

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/beilunyang/openhongguo/adapters/memstore"
	"github.com/beilunyang/openhongguo/sdk"
)

func (c *Client) Discover(ctx context.Context, channel, cursor string) (Page[Series], error) {
	c.mu.RLock()
	account, guest, profiles := c.account, c.sdk, c.profiles
	c.mu.RUnlock()
	opts := sdk.DiscoverOptions{Channel: channel, Cursor: cursor}
	// A cell/change cursor belongs to the feed session that issued it. After
	// fallback, keep paging as a guest until the next refresh.
	if strings.HasPrefix(cursor, "account.") {
		opts.Cursor = ""
	}
	if account != nil && opts.Cursor == "" {
		sess, gen := account.snapshot()
		if sess != nil {
			prefix := "account." + strconv.FormatUint(gen, 10) + "."
			request := opts
			if next, ok := strings.CutPrefix(cursor, prefix); ok {
				request.Cursor = next
			}
			page, err := account.discover(ctx, profiles, sess, request)
			if ctx.Err() != nil {
				return Page[Series]{}, ctx.Err()
			}
			if _, current := account.snapshot(); current != gen {
				return Page[Series]{}, context.Canceled
			}
			if err == nil && len(page.Items) > 0 {
				if page.Cursor != "" {
					page.Cursor = prefix + page.Cursor
				}
				return page, nil
			}
		}
	}
	page, err := guest.Discover(ctx, opts)
	return mapSummaryPage(page), err
}

func (s *AccountService) discover(ctx context.Context, profiles sdk.ProfileStore, sess *accountSession, opts sdk.DiscoverOptions) (Page[Series], error) {
	// Reserve time for a guest request if the account endpoint stalls.
	budget := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if _, err := s.device(ctx); err != nil {
		return Page[Series]{}, err
	}
	profile, err := profiles.Load(ctx)
	if err != nil {
		return Page[Series]{}, err
	}
	// Reuse the SDK's signed queries, tab parser and cursor codec. A failed
	// account read must never reset or overwrite the shared guest device.
	store := memstore.New()
	if err := store.Save(ctx, profile); err != nil {
		return Page[Series]{}, err
	}
	client, err := sdk.NewClient(sdk.Options{
		ProfileStore: store, DeviceResets: new(int),
		APIOrigin: s.apiBase, Transport: discoverTransport{s, sess},
	})
	if err != nil {
		return Page[Series]{}, err
	}
	page, err := client.Discover(ctx, opts)
	return mapSummaryPage(page), err
}

type discoverTransport struct {
	account *AccountService
	session *accountSession
}

func (t discoverTransport) Do(ctx context.Context, r *sdk.Request) (*sdk.Response, error) {
	// Only send credentials to the fixed account origin. The account HTTP
	// client also refuses redirects. Never forward the guest Cookie.
	endpoint, _, _ := strings.Cut(r.URL, "?")
	base := t.account.apiBase + "/reading/bookapi/bookmall/"
	if r.Method != http.MethodGet || (endpoint != base+"tab/v" && endpoint != base+"cell/change/v") {
		return nil, sdk.ErrAuthenticationRequired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, err
	}
	for name, value := range r.Headers {
		if !strings.EqualFold(name, "Cookie") {
			req.Header.Set(name, value)
		}
	}
	t.session.apply(req)
	resp, err := t.account.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	return &sdk.Response{StatusCode: resp.StatusCode, Body: body}, nil
}
