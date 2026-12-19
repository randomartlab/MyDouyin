package yt

import (
	"context"
	"errors"
)

// ErrLiveSubscriptionsData distinguishes an unsupported feed from a failed
// request, without retaining server response text or credentials.
var ErrLiveSubscriptionsData = errors.New("无法读取 YouTube 订阅直播列表")

const LiveSubscriptionPages = 10

var ErrLiveSubscriptionsLimit = errors.New("YouTube 订阅列表分页未完成，请稍后刷新")

// LiveSubscriptionBatch is used serially by one account refresh. Feed and
// shelf cursors share a budget, including retries and missing-channel lookups.
type LiveSubscriptionBatch struct {
	svc       Service
	client    *Client
	gen       uint64
	remaining int
	seen      map[string]bool
}

func NewLiveSubscriptionBatch(svc Service) *LiveSubscriptionBatch {
	b := &LiveSubscriptionBatch{svc: svc, remaining: LiveSubscriptionPages, seen: make(map[string]bool)}
	if c, ok := svc.(*Client); ok {
		b.client = c
		_, b.gen = c.oauthSession()
	}
	return b
}

func (b *LiveSubscriptionBatch) Current() bool {
	if b.client == nil {
		return b.svc.HasSession()
	}
	tok, gen := b.client.oauthSession()
	return b.gen == gen && hasOAuthSession(tok)
}

func (b *LiveSubscriptionBatch) Reserve(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !b.Current() {
		return ErrNeedLogin
	}
	if b.remaining == 0 {
		return ErrLiveSubscriptionsLimit
	}
	b.remaining--
	return nil
}

// LiveSubscriptions reads the authenticated subscriptions feed before the
// newest-first upload filter removes headed shelves, including "Live now".
// It intentionally remains optional on Service, as do the other live methods.
func (c *Client) LiveSubscriptions(ctx context.Context, continuation string) (FeedPage, error) {
	return NewLiveSubscriptionBatch(c).Next(ctx, continuation)
}

func (b *LiveSubscriptionBatch) Next(ctx context.Context, continuation string) (FeedPage, error) {
	if b.client == nil {
		if err := b.Reserve(ctx); err != nil {
			return FeedPage{}, err
		}
		if svc, ok := b.svc.(interface {
			LiveSubscriptions(context.Context, string) (FeedPage, error)
		}); ok {
			return svc.LiveSubscriptions(ctx, continuation)
		}
		return b.svc.Subscriptions(ctx, continuation)
	}
	doc, err := b.browse(ctx, continuation)
	if err != nil {
		return FeedPage{}, err
	}
	root := subscriptionResponseRoot(doc, false)
	items, err := subscriptionLiveItems(root)
	if err != nil {
		return FeedPage{}, err
	}
	cont := subscriptionFeedContinuation(root)
	page := FeedPage{Items: items, Continuation: cont, HasMore: cont != "", Channels: parseSubChannels(asMap(doc["contents"]))}
	// A live carousel's pagination is separate from the chronological feed.
	// Finish only shelves whose first page contains actual on-air cards.
	queue := liveSubscriptionShelfContinuations(root)
	seenVideos := make(map[string]bool)
	for _, v := range items {
		seenVideos[v.ID] = true
	}
	for len(queue) > 0 {
		token := queue[0]
		queue = queue[1:]
		if token == cont {
			return FeedPage{}, ErrLiveSubscriptionsData
		}
		shelfDoc, err := b.browse(ctx, token)
		if errors.Is(err, ErrLiveSubscriptionsLimit) {
			return page, err
		}
		if err != nil {
			return FeedPage{}, err
		}
		shelfRoot := subscriptionResponseRoot(shelfDoc, true)
		more, err := subscriptionLiveItems(shelfRoot)
		if err != nil {
			return FeedPage{}, err
		}
		for _, v := range more {
			if !seenVideos[v.ID] {
				seenVideos[v.ID] = true
				page.Items = append(page.Items, v)
			}
		}
		if next := subscriptionFeedContinuation(shelfRoot); next != "" {
			queue = append(queue, next)
		}
		queue = append(queue, liveSubscriptionShelfContinuations(shelfRoot)...)
	}
	return page, nil
}

// Every shelf request belongs to the account that began this operation. Check
// both sides of the request so logout/account switching invalidates the batch.
func (b *LiveSubscriptionBatch) browse(ctx context.Context, continuation string) (map[string]any, error) {
	if b.seen[continuation] {
		return nil, ErrLiveSubscriptionsData
	}
	b.seen[continuation] = true
	access := func(ctx context.Context, force bool) (string, error) {
		if err := b.Reserve(ctx); err != nil {
			return "", err
		}
		tok, gen := b.client.oauthSession()
		if gen != b.gen {
			return "", ErrNeedLogin
		}
		return b.client.accessTokenForSession(ctx, force, tok, gen)
	}
	body := map[string]any{"browseId": BrowseSubs}
	if continuation != "" {
		body = map[string]any{"continuation": continuation}
	}
	doc, err := b.client.postTVWithToken(ctx, "browse", body, access)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !b.Current() {
		return nil, ErrNeedLogin
	}
	return doc, err
}

func subscriptionResponseRoot(doc map[string]any, shelf bool) any {
	root := subscriptionFeedRoot(doc["contents"])
	if root == nil {
		keys := []string{"richGridContinuation", "sectionListContinuation", "gridContinuation", "itemSectionContinuation"}
		if shelf {
			keys = append([]string{"horizontalListContinuation"}, keys...)
		}
		for _, key := range keys {
			if r := getPath(doc, "continuationContents", key); r != nil {
				root = r
				break
			}
		}
	}
	if root == nil {
		for _, key := range []string{"onResponseReceivedActions", "onResponseReceivedEndpoints", "onResponseReceivedCommands"} {
			for _, action := range asSlice(doc[key]) {
				for _, command := range []string{"appendContinuationItemsAction", "reloadContinuationItemsCommand"} {
					if items, ok := getPath(action, command, "continuationItems").([]any); ok {
						root = map[string]any{"contents": items}
						break
					}
				}
				if root != nil {
					break
				}
			}
			if root != nil {
				break
			}
		}
	}
	if root == nil {
		return nil
	}
	return subscriptionFeedContent(root)
}

func subscriptionLiveItems(root any) ([]Video, error) {
	items, known := collectLiveCards(root)
	all, _ := collectVideosAndContinuation(root)
	cont := subscriptionFeedContinuation(root)
	// An ordinary upload/Shorts page, an explicit empty list, and a cursor-only
	// page are valid; an unrecognized nonempty renderer is not an empty account.
	if !known && len(all) == 0 && cont == "" && !emptySubscriptionFeed(root) {
		return nil, ErrLiveSubscriptionsData
	}
	return items, nil
}

func liveSubscriptionShelfContinuations(root any) []string {
	var tokens []string
	seen := make(map[string]bool)
	var walk func(any)
	walk = func(node any) {
		switch x := node.(type) {
		case []any:
			for _, child := range x {
				walk(child)
			}
		case map[string]any:
			for _, key := range []string{"horizontalListRenderer", "shelfRenderer", "richShelfRenderer"} {
				if shelf := x[key]; shelf != nil {
					if cards, _ := collectLiveCards(shelf); len(cards) > 0 {
						if token := subscriptionFeedContinuation(shelf); token != "" && !seen[token] {
							seen[token] = true
							tokens = append(tokens, token)
						}
					}
				}
			}
			// Projected browse structure only. Never descend card payloads.
			for _, key := range []string{"contents", "items", "content", "richGridRenderer", "sectionListRenderer", "itemSectionRenderer", "gridRenderer", "horizontalListRenderer", "shelfRenderer", "richShelfRenderer", "richItemRenderer", "richSectionRenderer"} {
				walk(x[key])
			}
		}
	}
	walk(root)
	return tokens
}

// Follow only browse-feed containers. Account menus, framework mutations and
// recommendations outside the selected aggregate tab are not subscriptions.
func subscriptionFeedRoot(node any) any {
	m := asMap(node)
	if m == nil {
		return nil
	}
	for _, key := range []string{"richGridRenderer", "sectionListRenderer", "gridRenderer", "itemSectionRenderer"} {
		if root := asMap(m[key]); root != nil {
			return root
		}
	}
	if tabs, ok := m["tabs"].([]any); ok {
		for _, tab := range tabs {
			if r := asMap(getPath(tab, "tabRenderer")); r["selected"] == true {
				return subscriptionFeedRoot(r["content"])
			}
		}
		// TVHTML5's aggregate tab comes first and may omit selected entirely.
		if len(tabs) > 0 {
			return subscriptionFeedRoot(getPath(tabs[0], "tabRenderer", "content"))
		}
	}
	for _, key := range []string{"twoColumnBrowseResultsRenderer", "singleColumnBrowseResultsRenderer", "tvBrowseRenderer", "tvSecondaryNavRenderer", "tvSecondaryNavSectionRenderer", "tvSurfaceContentRenderer", "content"} {
		if root := subscriptionFeedRoot(m[key]); root != nil {
			return root
		}
	}
	for _, section := range asSlice(m["sections"]) {
		if root := subscriptionFeedRoot(section); root != nil {
			return root
		}
	}
	return nil
}

// Project only feed structure, keeping card payloads intact for the shared
// parsers. Unknown wrappers and recommendation sidebars cannot add rooms or
// supply a pagination cursor.
func subscriptionFeedContent(node any) any {
	switch x := node.(type) {
	case []any:
		out := make([]any, 0, len(x))
		for _, child := range x {
			out = append(out, subscriptionFeedContent(child))
		}
		return out
	case map[string]any:
		out := make(map[string]any)
		for _, key := range []string{"videoRenderer", "compactVideoRenderer", "gridVideoRenderer", "playlistVideoRenderer", "lockupViewModel", "tileRenderer", "reelItemRenderer", "shortsLockupViewModel", "messageRenderer", "continuationItemRenderer", "nextContinuationData"} {
			if card := x[key]; card != nil {
				out[key] = card
				return out
			}
		}
		for _, key := range []string{"contents", "items", "content", "continuations", "richGridRenderer", "sectionListRenderer", "itemSectionRenderer", "gridRenderer", "horizontalListRenderer", "shelfRenderer", "richShelfRenderer", "richItemRenderer", "richSectionRenderer", "reelShelfRenderer"} {
			if child := x[key]; child != nil {
				out[key] = subscriptionFeedContent(child)
			}
		}
		return out
	}
	return nil
}

func emptySubscriptionFeed(root any) bool {
	m := asMap(root)
	for _, key := range []string{"contents", "items"} {
		if items, ok := m[key].([]any); ok && len(items) == 0 {
			return true
		}
	}
	return false
}

// Shelf carousels have independent continuations. Only advance the aggregate
// subscription feed, never a nested shelf or a card's embedded recommendations.
func subscriptionFeedContinuation(node any) string {
	switch x := node.(type) {
	case []any:
		for _, child := range x {
			if token := subscriptionFeedContinuation(child); token != "" {
				return token
			}
		}
	case map[string]any:
		if token := asString(getPath(x, "continuationItemRenderer", "continuationEndpoint", "continuationCommand", "token")); token != "" {
			return token
		}
		if token := asString(getPath(x, "nextContinuationData", "continuation")); token != "" {
			return token
		}
		for _, key := range []string{"continuations", "contents", "items", "sectionListRenderer", "itemSectionRenderer", "richGridRenderer", "gridRenderer"} {
			if token := subscriptionFeedContinuation(x[key]); token != "" {
				return token
			}
		}
	}
	return ""
}
