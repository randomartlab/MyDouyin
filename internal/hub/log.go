package hub

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxWatched  = 2000
	maxSearches = 60 // per source on disk and per dropdown when shared
)

// hubSaveDelay is the debounce window for coalescing hub log saves.
var hubSaveDelay = 1500 * time.Millisecond

// Query is one search typed into the app, and the mode it was typed in.
type Query struct {
	Text   string    `json:"q"`
	Source Source    `json:"src,omitempty"`
	At     time.Time `json:"at"`
}

// Log is the watch timeline and recent searches kept on this machine, one
// file for both. Writes coalesce on a timer so the UI thread never waits on
// the disk; Flush on the way out.
type Log struct {
	path     string
	baseDir  string
	mu       sync.Mutex
	saveMu   sync.Mutex
	watched  map[string]Item
	searches []Query
	// cleared is when each source's history was last cleared: what its
	// site still lists from before then stays hidden.
	cleared map[Source]time.Time
	// hidden is when individual items were deleted: a site copy from
	// before then stays hidden until watched again.
	hidden map[string]time.Time
	// forgottenAt remembers the in-memory (episode, progress) of an item
	// when it was forgotten so a passive checkpoint at the same position
	// (e.g. a paused player) does not clear its tombstone until playback
	// actually moves on.
	forgottenAt map[string]forgottenPos
	dirty       bool
	timer       *time.Timer
	timerGen    uint64
	now         func() time.Time
	writeFn     func(path string, data []byte) error
}

type forgottenPos struct {
	episode  int
	progress time.Duration
}

type logFile struct {
	Version  int                  `json:"version"`
	Watched  []Item               `json:"watched"`
	Searches []Query              `json:"searches,omitempty"`
	Cleared  map[Source]time.Time `json:"cleared,omitempty"`
	Hidden   map[string]time.Time `json:"hidden,omitempty"`
}

// OpenLog reads path, or starts an empty log when it is missing. An empty
// path keeps the log in memory only, as tests and a settings-less run do.
func OpenLog(path string) (*Log, error) {
	l := &Log{
		path:        path,
		watched:     map[string]Item{},
		cleared:     map[Source]time.Time{},
		hidden:      map[string]time.Time{},
		forgottenAt: map[string]forgottenPos{},
		now:         time.Now,
		writeFn:     writeAtomic,
	}
	if path == "" {
		return l, nil
	}
	l.baseDir = existingAncestorDir(filepath.Dir(path))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	var f logFile
	if err := json.Unmarshal(data, &f); err != nil {
		// Keep the original path so the next record starts a clean history.
		if moveErr := os.Rename(path, path+".corrupt"); moveErr != nil {
			log.Printf("douyin: hub history: %v; could not save damaged file: %v", err, moveErr)
		} else {
			log.Printf("douyin: hub history: %v; saved damaged file as %s.corrupt", err, path)
		}
		return l, nil
	}
	for _, it := range f.Watched {
		if it.ID == "" {
			continue
		}
		l.watched[it.Key()] = it
	}
	l.searches = f.Searches
	sort.SliceStable(l.searches, func(i, j int) bool { return l.searches[i].At.After(l.searches[j].At) })
	for src, t := range f.Cleared {
		l.cleared[src] = t
	}
	for k, t := range f.Hidden {
		if k != "" && !t.IsZero() {
			l.hidden[k] = t
		}
	}
	return l, nil
}

// Record puts it on the timeline, timestamped now unless it carries its own.
// A key recorded again takes this play's episode and progress (falling back to
// the earlier progress only when this record has none), plus any metadata the
// earlier record had and this lacks.
func (l *Log) Record(it Item) {
	l.record([]Item{it}, false)
}

// RecordBatch merges another device's timeline and trims it once. Unlike a
// play here, a drama's record there does not take it back (#1026).
func (l *Log) RecordBatch(items []Item) {
	l.record(items, true)
}

func (l *Log) record(items []Item, synced bool) {
	if l == nil || len(items) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	changed := false
	for _, it := range items {
		if it.ID != "" && l.recordLocked(it, synced) {
			changed = true
		}
	}
	if changed {
		l.pruneLocked()
		l.scheduleLocked()
	}
}

func (l *Log) recordLocked(it Item, synced bool) bool {
	if it.WatchedAt.IsZero() {
		it.WatchedAt = l.now()
	}
	key := it.Key()
	if _, hidden := l.hidden[key]; hidden {
		if fp, ok := l.forgottenAt[key]; ok &&
			it.Episode == fp.episode &&
			(it.Progress-fp.progress).Abs() < time.Second {
			return false
		}
	}
	if old, ok := l.watched[key]; ok {
		if synced && it.Source == Hongguo {
			it = mergeItem(old, it)
		} else {
			it = mergeRecord(old, it)
		}
	}
	l.watched[key] = it
	delete(l.hidden, key)
	delete(l.forgottenAt, key)
	return true
}

// Get returns the current record for a source and ID.
func (l *Log) Get(source Source, id string) (Item, bool) {
	if l == nil {
		return Item{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	it, ok := l.watched[Item{Source: source, ID: id}.Key()]
	return it, ok
}

// Recent is the timeline, newest first, up to limit (all when 0).
func (l *Log) Recent(limit int) []Item {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	out := make([]Item, 0, len(l.watched))
	for _, it := range l.watched {
		out = append(out, it)
	}
	l.mu.Unlock()
	sortNewest(out)
	return clip(out, limit)
}

// RecordSearch remembers a search typed in source. Repeating one moves it to
// the front instead of listing it twice.
func (l *Log) RecordSearch(q string, source Source) {
	q = strings.TrimSpace(q)
	if l == nil || q == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, old := range l.searches {
		if old.Source == source && strings.EqualFold(old.Text, q) {
			l.searches = append(l.searches[:i], l.searches[i+1:]...)
			break
		}
	}
	query := Query{Text: q, Source: source, At: l.now()}
	i := sort.Search(len(l.searches), func(i int) bool { return !l.searches[i].At.After(query.At) })
	l.searches = append(l.searches, Query{})
	copy(l.searches[i+1:], l.searches[i:])
	l.searches[i] = query
	count := 0
	for i, entry := range l.searches {
		if entry.Source == source {
			count++
			if count > maxSearches {
				l.searches = append(l.searches[:i], l.searches[i+1:]...)
				break
			}
		}
	}
	l.scheduleLocked()
}

// Clear empties src's watch history, or every source's when src is "": its
// records here go, and Visible hides what its site lists from before now.
// The sites' own histories are not touched.
func (l *Log) Clear(src Source) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, s := range Sources() {
		if src == "" || s == src {
			l.cleared[s] = now
		}
	}
	if src != "" {
		l.cleared[src] = now
	}
	for k, it := range l.watched {
		if src == "" || it.Source == src {
			delete(l.watched, k)
		}
	}
	for k := range l.hidden {
		if src == "" || strings.HasPrefix(k, string(src)+":") {
			delete(l.hidden, k)
		}
	}
	for k := range l.forgottenAt {
		if src == "" || strings.HasPrefix(k, string(src)+":") {
			delete(l.forgottenAt, k)
		}
	}
	l.scheduleLocked()
}

// Forget removes one item from the local timeline and records a tombstone so
// copies from a site's own history watched at or before now stay hidden until
// the item is watched again.
func (l *Log) Forget(src Source, id string) bool {
	if l == nil || id == "" {
		return false
	}
	key := Item{Source: src, ID: id}.Key()
	l.mu.Lock()
	defer l.mu.Unlock()
	if old, ok := l.watched[key]; ok && old.Progress > 0 {
		l.forgottenAt[key] = forgottenPos{episode: old.Episode, progress: old.Progress}
	} else {
		delete(l.forgottenAt, key)
	}
	delete(l.watched, key)
	l.hidden[key] = l.now()
	l.scheduleLocked()
	return true
}

// Visible drops from items what was watched before its source was cleared or
// the item was forgotten, as well as undated copies which may be as old.
func (l *Log) Visible(items []Item) []Item {
	if l == nil {
		return items
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := items[:0:0]
	for _, it := range items {
		if t, ok := l.cleared[it.Source]; ok && !it.WatchedAt.After(t) {
			continue
		}
		if t, ok := l.hidden[it.Key()]; ok && !it.WatchedAt.After(t) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// SearchHistory is a view over the log. Isolation applies equally to reads,
// deletion and clearing, even for a term typed in more than one mode.
type SearchHistory struct {
	Log      *Log
	Source   Source
	Isolated map[Source]bool
}

func (h SearchHistory) includes(src Source) bool {
	return src == h.Source || !h.Isolated[h.Source] && !h.Isolated[src]
}

func (l *Log) ForgetSearch(q string) {
	SearchHistory{Log: l}.ForgetSearch(q)
}

// ForgetSearch drops q, or the whole visible group when q is empty.
func (h SearchHistory) ForgetSearch(q string) {
	l := h.Log
	if l == nil {
		return
	}
	q = strings.TrimSpace(q)
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.searches[:0]
	for _, s := range l.searches {
		if !h.includes(s.Source) || q != "" && !strings.EqualFold(s.Text, q) {
			kept = append(kept, s)
		}
	}
	l.searches = kept
	l.scheduleLocked()
}

// Searches is the recent searches, newest first.
func (l *Log) Searches(limit int) []Query {
	return SearchHistory{Log: l}.Searches(limit)
}

// Searches folds shared duplicates only after filtering, newest spelling first.
func (h SearchHistory) Searches(limit int) []Query {
	l := h.Log
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 || limit > maxSearches {
		limit = maxSearches
	}
	var out []Query
	for _, q := range l.searches {
		if !h.includes(q.Source) || slices.ContainsFunc(out, func(prev Query) bool { return strings.EqualFold(prev.Text, q.Text) }) {
			continue
		}
		out = append(out, q)
		if len(out) == limit {
			break
		}
	}
	return out
}

// Flush writes anything still owed to disk.
func (l *Log) Flush() error {
	if l == nil || l.path == "" {
		return nil
	}
	l.mu.Lock()
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.timerGen++
	l.mu.Unlock()
	return l.write()
}

func (l *Log) scheduleLocked() {
	l.dirty = true
	if l.path == "" || l.timer != nil {
		return
	}
	l.timerGen++
	gen := l.timerGen
	l.timer = time.AfterFunc(hubSaveDelay, func() {
		l.mu.Lock()
		if l.timer == nil || l.timerGen != gen {
			l.mu.Unlock()
			return
		}
		l.timer = nil
		l.timerGen++
		l.mu.Unlock()
		_ = l.writeScheduled()
	})
}

func (l *Log) write() error          { return l.writeWithMode(false) }
func (l *Log) writeScheduled() error { return l.writeWithMode(true) }

func (l *Log) writeWithMode(scheduled bool) error {
	l.saveMu.Lock()
	defer l.saveMu.Unlock()

	l.mu.Lock()
	if !l.dirty {
		l.mu.Unlock()
		return nil
	}
	items := make([]Item, 0, len(l.watched))
	for _, it := range l.watched {
		items = append(items, it)
	}
	sortNewest(items)
	searches := append([]Query(nil), l.searches...)
	cleared := make(map[Source]time.Time, len(l.cleared))
	for src, t := range l.cleared {
		cleared[src] = t
	}
	hidden := make(map[string]time.Time, len(l.hidden))
	for k, t := range l.hidden {
		hidden[k] = t
	}
	l.dirty = false
	path, baseDir, writeFn := l.path, l.baseDir, l.writeFn
	l.mu.Unlock()

	if scheduled && baseDir != "" {
		if _, err := os.Stat(baseDir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}

	data, err := json.Marshal(logFile{Version: 1, Watched: items, Searches: searches, Cleared: cleared, Hidden: hidden})
	if err != nil {
		return err
	}
	if werr := writeFn(path, data); werr != nil {
		l.mu.Lock()
		l.dirty = true // still owed
		l.mu.Unlock()
		return werr
	}
	return nil
}

func (l *Log) pruneLocked() {
	if len(l.watched) <= maxWatched {
		return
	}
	items := make([]Item, 0, len(l.watched))
	for _, it := range l.watched {
		items = append(items, it)
	}
	sortNewest(items)
	for _, drop := range items[maxWatched:] {
		delete(l.watched, drop.Key())
	}
}

func existingAncestorDir(dir string) string {
	for cur := filepath.Clean(dir); cur != ""; {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".hub-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
