// Package hub is the layer the five modes share: one item type for what they
// search, one timeline of what was watched, and the searches typed into them.
// It holds no network of its own; each mode brings a Provider.
package hub

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source names one of the app's modes, as the hub lists them.
type Source string

const (
	Douyin   Source = "douyin"
	Hongguo  Source = "hongguo"
	TikTok   Source = "tiktok"
	Bili     Source = "bili"
	YouTube  Source = "youtube"
	Renren   Source = "renren"
	TVBox    Source = "tvbox"
	Fanqie   Source = "fanqie"
	Live     Source = "live"
	Ximalaya Source = "ximalaya"
	Dongpian Source = "dongpian"
	Weread   Source = "weread"
)

var builtinSources = []Source{Douyin, Hongguo, TikTok, Bili, YouTube, Renren, TVBox, Fanqie, Live, Ximalaya, Dongpian, Weread}

var (
	sourceMu       sync.RWMutex
	dynamicSources []Source
	dynamicLabels  = map[Source]string{}
)

// RegisterSource registers or updates a dynamic plugin source and its UI label.
// It is idempotent: re-registering an existing source updates its label without
// duplicating it in Sources().
func RegisterSource(src Source, label string) {
	src = Source(strings.TrimSpace(string(src)))
	label = strings.TrimSpace(label)
	if src == "" {
		return
	}
	sourceMu.Lock()
	defer sourceMu.Unlock()
	if label != "" {
		dynamicLabels[src] = label
	}
	if !slices.Contains(builtinSources, src) && !slices.Contains(dynamicSources, src) {
		dynamicSources = append(dynamicSources, src)
	}
}

// UnregisterSource removes a dynamically registered external plugin source.
// Built-in sources remain in Sources() and revert to their built-in labels.
func UnregisterSource(src Source) {
	src = Source(strings.TrimSpace(string(src)))
	if src == "" {
		return
	}
	sourceMu.Lock()
	defer sourceMu.Unlock()
	delete(dynamicLabels, src)
	dynamicSources = slices.DeleteFunc(dynamicSources, func(s Source) bool { return s == src })
}

// Sources is every mode the hub can list, in the order the UI shows them:
// built-ins followed by dynamically registered plugin sources.
func Sources() []Source {
	sourceMu.RLock()
	defer sourceMu.RUnlock()
	out := make([]Source, 0, len(builtinSources)+len(dynamicSources))
	out = append(out, builtinSources...)
	out = append(out, dynamicSources...)
	return out
}

// Label is the source's name in the app's chrome.
func (s Source) Label() string {
	sourceMu.RLock()
	lbl := dynamicLabels[s]
	sourceMu.RUnlock()
	if lbl != "" {
		return lbl
	}
	switch s {
	case Douyin, "":
		return "抖音"
	case Hongguo:
		return "红果"
	case TikTok:
		return "TikTok"
	case Bili:
		return "B站"
	case YouTube:
		return "YouTube"
	case Renren:
		return "人人视频"
	case TVBox:
		return "影视"
	case Fanqie:
		return "番茄"
	case Live:
		return "直播"
	case Ximalaya:
		return "喜马拉雅"
	case Dongpian:
		return "懂片帝"
	case Weread:
		return "微信读书"
	default:
		return string(s)
	}
}

// Item is one video or series as the hub shows it, whether found by a search
// or watched earlier. ID names it within its source; a series is one item,
// with Episode and Ref saying which of its episodes was last played. A zero
// WatchedAt means the time is unknown: never watched, or a site's history
// that keeps only the order.
type Item struct {
	Source        Source        `json:"src"`
	ID            string        `json:"id"`
	Episode       int           `json:"ep,omitempty"` // episode number within a series
	TotalEpisodes int           `json:"totalEpisodes,omitempty"`
	Ref           int64         `json:"ref,omitempty"` // the site's own id for that episode, as Bilibili's ep id
	Title         string        `json:"title,omitempty"`
	Author        string        `json:"author,omitempty"`
	UID           string        `json:"uid,omitempty"` // Douyin's numeric author id, which its watched report takes
	Cover         string        `json:"cover,omitempty"`
	ContentKind   string        `json:"contentKind,omitempty"`
	Live          bool          `json:"live,omitempty"`
	Duration      time.Duration `json:"dur,omitempty"`
	Progress      time.Duration `json:"pos,omitempty"` // where playback stopped; 0 unknown
	WatchedAt     time.Time     `json:"at,omitempty"`
	// RewoundAt is when a Hongguo drama was last taken back by hand (选集,
	// 从头播放): records from before it do not move it on again.
	RewoundAt time.Time `json:"rewoundAt,omitzero"`
}

// Key identifies the item across local and server lists.
func (i Item) Key() string { return string(i.Source) + ":" + i.ID }

// finishedMargin is how close to the end of a video counts as watched through.
const finishedMargin = 3 * time.Second

// Finished reports whether the item has been watched through (within
// finishedMargin when its duration is known).
func (i Item) Finished() bool {
	return !i.Live && i.Progress > 0 && i.Duration > 0 && i.Progress >= i.Duration-finishedMargin
}

// Unfinished reports whether the item has mid-playback progress that can be
// resumed: not a live stream, played past the start, and not yet finished.
func (i Item) Unfinished() bool {
	return !i.Live && i.Progress > 0 && !i.Finished()
}

// minResume is how far a video must have played for opening it again to go
// on from there rather than from the start.
const minResume = 3 * time.Second

// ResumeAt is where opening the item again goes on from: where it stopped,
// or 0 when it was barely started or watched through.
func (i Item) ResumeAt() time.Duration {
	if !i.Unfinished() || i.Progress < minResume {
		return 0
	}
	return i.Progress
}

// Provider is one mode's way in: its search and, when signed in, its history.
// A mode with neither (or not ready) returns nil, nil from both.
type Provider interface {
	Source() Source
	Recent(ctx context.Context) ([]Item, error)
	Search(ctx context.Context, q string) ([]Item, error)
}

// Section is one source's share of a cross-source search.
type Section struct {
	Source Source
	Items  []Item
	Err    string
}

// ErrTimeout is the section error of a source that did not answer before
// SearchAll's context ended.
const ErrTimeout = "请求超时"

// SearchAll asks every provider at once for up to perSource items, and hands
// each source's section to done as it comes, from that search's goroutine,
// so a slow site holds up only its own. A site whose search does not heed ctx
// (Douyin's and TikTok's take none) still ends when ctx does, as ErrTimeout;
// its late answer is dropped. It returns when every section is done.
func SearchAll(ctx context.Context, ps []Provider, q string, perSource int, done func(Section)) {
	type answer struct {
		items []Item
		err   error
	}
	var wg sync.WaitGroup
	for _, p := range ps {
		wg.Add(1)
		go func(p Provider) {
			defer wg.Done()
			sec := Section{Source: p.Source()}
			got := make(chan answer, 1)
			go func() {
				items, err := p.Search(ctx, q)
				got <- answer{items, err}
			}()
			select {
			case a := <-got:
				if a.err != nil {
					sec.Err = a.err.Error()
				} else {
					sec.Items = clip(a.items, perSource)
				}
			case <-ctx.Done():
				sec.Err = ErrTimeout
			}
			done(sec)
		}(p)
	}
	wg.Wait()
}

// RecentAll collects every provider's history, in provider order and each in
// its own order. A provider that is not ready or fails contributes nothing;
// its error is returned apart so the local timeline still shows.
func RecentAll(ctx context.Context, ps []Provider) ([]Item, []error) {
	got := make([][]Item, len(ps))
	errs := make([]error, len(ps))
	var wg sync.WaitGroup
	for i, p := range ps {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			got[i], errs[i] = p.Recent(ctx)
		}(i, p)
	}
	wg.Wait()
	var items []Item
	var failed []error
	for i := range ps {
		items = append(items, got[i]...)
		if errs[i] != nil {
			failed = append(failed, errs[i])
		}
	}
	return items, failed
}

// Merge folds server lists into the local watch log: one entry per Key, the
// later play's episode and progress, and any metadata one side lacks. Newest
// first; items with no time keep the order their lists gave them, after all
// the timed ones.
func Merge(local, server []Item) []Item {
	at := make(map[string]int, len(local)+len(server))
	out := make([]Item, 0, len(local)+len(server))
	for _, it := range append(append([]Item(nil), local...), server...) {
		if it.ID == "" {
			continue
		}
		if i, ok := at[it.Key()]; ok {
			out[i] = mergeItem(out[i], it)
			continue
		}
		at[it.Key()] = len(out)
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return newer(out[i], out[j]) })
	return out
}

// mergeItem joins two records of one item for cross-source Merge. The later
// play decides which episode and how far; within one episode the further
// progress stands so stale remote snapshots never rewind local playback.
func mergeItem(a, b Item) Item {
	return mergeItemWith(a, b, true)
}

// mergeRecord joins an incoming local record into an existing log entry.
// Within one episode, a positive progress from the newer record directly
// overwrites the old one so seeking backwards is preserved; zero progress
// (unknown) falls back to the earlier known position.
func mergeRecord(old, cur Item) Item {
	return mergeItemWith(old, cur, false)
}

func mergeItemWith(a, b Item, keepMaxProgress bool) Item {
	if a.WatchedAt.After(b.WatchedAt) {
		a, b = b, a
	}
	m := b
	if m.Title == "" {
		m.Title = a.Title
	}
	if m.Author == "" {
		m.Author = a.Author
	}
	if m.UID == "" {
		m.UID = a.UID
	}
	if m.Cover == "" {
		m.Cover = a.Cover
	}
	if m.TotalEpisodes == 0 {
		m.TotalEpisodes = a.TotalEpisodes
	}
	m.Live = a.Live || b.Live
	// A drama goes on from the further of two devices' records, however much
	// newer the other is, unless the newer is a rewind chosen after it (#1026).
	if m.Source == Hongguo && keepMaxProgress && hongguoAhead(a, b) &&
		(b.RewoundAt.IsZero() || b.RewoundAt.Before(a.WatchedAt)) {
		m.Episode, m.Ref, m.Progress, m.Duration, m.RewoundAt = a.Episode, a.Ref, a.Progress, a.Duration, a.RewoundAt
		return m
	}
	sameEpisode := (b.Episode == 0 || a.Episode == 0 || b.Episode == a.Episode) &&
		(b.Ref == 0 || a.Ref == 0 || b.Ref == a.Ref)
	if !sameEpisode {
		return m
	}
	if m.Episode == 0 {
		m.Episode = a.Episode
	}
	if m.Ref == 0 {
		m.Ref = a.Ref
	}
	if m.Duration == 0 {
		m.Duration = a.Duration
	}
	// Hongguo has already reconciled cloud history. A newer seek, including zero, wins.
	if m.Source == Hongguo {
		return m
	}
	if keepMaxProgress {
		m.Progress = max(a.Progress, b.Progress)
	} else if m.Progress == 0 {
		m.Progress = a.Progress
	}
	return m
}

func hongguoAhead(a, b Item) bool {
	return a.Episode > b.Episode || a.Episode == b.Episode && a.Progress > b.Progress
}

// newer orders the timeline: later first, the undated last.
func newer(a, b Item) bool {
	switch {
	case a.WatchedAt.IsZero() || b.WatchedAt.IsZero():
		return !a.WatchedAt.IsZero() && b.WatchedAt.IsZero()
	default:
		return a.WatchedAt.After(b.WatchedAt)
	}
}

func sortNewest(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].WatchedAt.Equal(items[j].WatchedAt) {
			return newer(items[i], items[j])
		}
		return items[i].Key() < items[j].Key()
	})
}

func clip(items []Item, n int) []Item {
	if n <= 0 || len(items) <= n {
		return items
	}
	return items[:n]
}
