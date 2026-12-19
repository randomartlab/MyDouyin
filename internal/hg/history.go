package hg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const maxNonFavoriteHistory = 200

// Ahead reports whether episode ep at pos is further into a series than
// episode otherEp at otherPos: a later episode, or further into the same one.
func Ahead(ep int, pos time.Duration, otherEp int, otherPos time.Duration) bool {
	return ep > otherEp || ep == otherEp && pos > otherPos
}

// ShouldPreferCloudProgress reports whether a cloud watch record should
// replace the device's local WatchEntry. Sync only moves a series forward,
// whichever record is newer (#1026): a device continuing from a stale record
// must not pull the others back. The one way back is a rewind chosen here
// (Rewind), which records made before it do not undo.
func ShouldPreferCloudProgress(local WatchEntry, hasLocal bool, cloud CloudProgress) bool {
	if cloud.Series.ID == "" || cloud.EpisodeIndex <= 0 {
		return false
	}
	if !hasLocal || !hasWatchHistory(local) {
		return true
	}
	if !Ahead(cloud.EpisodeIndex, cloud.Position, local.EpisodeIndex, local.Position) {
		return false
	}
	return local.RewoundAt.IsZero() || cloud.UpdatedAt.After(local.RewoundAt)
}

// MergeCloudHistory writes further-ahead cloud watch records into the
// local store and schedules persistence to disk. Entries removed locally via
// RemoveHistory stay hidden until cloud has a strictly newer watch (#348).
func (s *HistoryStore) MergeCloudHistory(items []CloudProgress) int {
	if s == nil || len(items) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := 0
	for _, p := range items {
		id := p.Series.ID
		if id == "" || p.EpisodeIndex <= 0 {
			continue
		}
		if gone, hidden := s.hidden[id]; hidden && !p.UpdatedAt.After(gone) {
			continue
		}
		local, hasLocal := s.entries[id]
		if ShouldPreferCloudProgress(local, hasLocal, p) {
			entry := local
			entry.SeriesID = id
			mergeSeriesMeta(&entry, p.Series)
			if entry.EpisodeCount == 0 && p.EpisodeCount > 0 {
				entry.EpisodeCount = p.EpisodeCount
			}
			if p.EpisodeID != local.EpisodeID || p.EpisodeIndex != local.EpisodeIndex {
				entry.Finished = false
				entry.Duration = 0
			}
			if p.Duration > 0 {
				entry.Duration = p.Duration
			}
			entry.MarkCloudProgress(p.EpisodeIndex, p.Position, p.Duration)
			entry.SetEpisodeProgress(p.EpisodeID, p.EpisodeIndex, p.Position)
			if p.UpdatedAt.After(entry.UpdatedAt) {
				entry.UpdatedAt = p.UpdatedAt
			} else if entry.UpdatedAt.IsZero() {
				entry.UpdatedAt = s.now()
			}
			delete(s.hidden, id)
			s.entries[id] = entry
			changed++
			continue
		}
		if hasLocal {
			before := local
			mergeSeriesMeta(&local, p.Series)
			if local.EpisodeCount == 0 && p.EpisodeCount > 0 {
				local.EpisodeCount = p.EpisodeCount
			}
			if local.AlbumID != before.AlbumID || local.Title != before.Title || local.CoverURL != before.CoverURL || local.EpisodeCount != before.EpisodeCount {
				s.entries[id] = local
				changed++
			}
		}
	}
	if changed > 0 {
		s.pruneLocked()
		s.scheduleSaveLocked()
	}
	return changed
}

type WatchEntry struct {
	SeriesID     string        `json:"series_id"`
	AlbumID      string        `json:"album_id,omitempty"`
	Title        string        `json:"title"`
	CoverURL     string        `json:"cover_url,omitempty"`
	EpisodeCount int           `json:"episode_count,omitempty"`
	EpisodeID    string        `json:"episode_id,omitempty"`
	EpisodeIndex int           `json:"episode_index,omitempty"`
	Duration     time.Duration `json:"duration,omitempty"`
	Position     time.Duration `json:"position,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at,omitempty"`
	// RewoundAt is when the user here last chose an earlier point than the
	// series had reached (选集, 从头播放); records from before it stay behind.
	RewoundAt time.Time `json:"rewound_at,omitzero"`
	Favorited bool      `json:"favorited,omitempty"`
	// FavoritedAt is when the series was followed here; zero for one followed
	// before it was kept, which is older than any it dates (#841).
	FavoritedAt time.Time `json:"favorited_at,omitzero"`
	// Finished is set when EpisodeID, the series' last episode, played to
	// its end; recording another episode clears it.
	Finished  bool                     `json:"finished,omitempty"`
	Positions map[string]time.Duration `json:"positions,omitempty"`
	// Done is the episodes, by index, this device saw played through
	// (PlayedThrough), nil while it has recorded none of its own (#745).
	Done map[int]bool `json:"done"`
	// WatchedThrough is the episode up to which all count as watched, from a
	// record without Done: the account's, or one from before Done.
	WatchedThrough int `json:"watched_through,omitempty"`
	// Watched is the episodes opened, as recorded before Done, read only:
	// one whose end cleared its resume position was played through.
	Watched map[int]bool `json:"watched,omitempty"`
}

// EpisodeTail is how near its end an episode counts as played through, as
// Bilibili's 番剧 count theirs. A short drama's episode runs a minute or two
// with no credits to skip, so one left earlier was left midway (#745).
const EpisodeTail = 5 * time.Second

// PlayedThrough reports whether pos, into an episode dur long, is within
// EpisodeTail of its end.
func PlayedThrough(pos, dur time.Duration) bool {
	return dur > 0 && pos >= dur-EpisodeTail
}

// SetEpisodeProgress keeps the actual position in the series summary, but
// only unfinished playback needs a resume point after switching episodes.
func (e *WatchEntry) SetEpisodeProgress(id string, index int, pos time.Duration) {
	e.EpisodeID, e.EpisodeIndex, e.Position = id, index, pos
	if id == "" {
		return
	}
	if PlayedThrough(pos, e.Duration) {
		delete(e.Positions, id)
		return
	}
	if e.Positions == nil {
		e.Positions = map[string]time.Duration{}
	}
	e.Positions[id] = pos
}

// ResumePosition also handles older saved positions and account records without an episode ID.
func (e WatchEntry) ResumePosition(ep Episode) time.Duration {
	pos := e.Positions[ep.ID]
	if ep.ID != "" && e.EpisodeID == ep.ID || e.EpisodeID == "" && ep.Index > 0 && ep.Index == e.EpisodeIndex {
		if PlayedThrough(e.Position, e.Duration) {
			return 0
		}
		pos = e.Position
	}
	if PlayedThrough(pos, ep.Duration) {
		return 0
	}
	return pos
}

// recordLocally starts e's own record of the episodes played through,
// keeping what a record from before it knew: the episodes before the one it
// was at, and that one if it played through.
func (e *WatchEntry) recordLocally() {
	if e.Done != nil {
		return
	}
	e.Done = map[int]bool{}
	if e.Watched == nil && e.EpisodeIndex > 0 {
		e.WatchedThrough = max(e.WatchedThrough, e.EpisodeIndex-1)
		if e.Finished || PlayedThrough(e.Position, e.Duration) {
			e.Done[e.EpisodeIndex] = true
		}
	}
}

// MarkCloudProgress takes in the account's record that the series is at
// episode index, pos into its dur. The account keeps only that, so without a
// record of its own e counts the episodes before it as watched, and it too
// once played through; with one, only it once played through.
func (e *WatchEntry) MarkCloudProgress(index int, pos, dur time.Duration) {
	if index <= 0 {
		return
	}
	done := PlayedThrough(pos, dur)
	if e.Done == nil && e.Watched == nil {
		through := index - 1
		if done {
			through = index
		}
		e.WatchedThrough = max(e.WatchedThrough, e.EpisodeIndex-1, through)
		return
	}
	if done {
		if e.Done == nil {
			e.Done = map[int]bool{}
		}
		e.Done[index] = true
	}
}

// HasWatched reports whether the episode id, number index, played through:
// opened and left midway, it is not watched (#745).
func (e WatchEntry) HasWatched(id string, index int) bool {
	if index <= 0 {
		return false
	}
	if e.Done[index] || index <= e.WatchedThrough {
		return true
	}
	if e.Watched[index] {
		_, resumes := e.Positions[id]
		return id != "" && !resumes
	}
	if e.Done == nil && e.Watched == nil {
		return index < e.EpisodeIndex || index == e.EpisodeIndex && (e.Finished || PlayedThrough(e.Position, e.Duration))
	}
	return false
}

type historyFile struct {
	Entries []WatchEntry         `json:"entries"`
	Hidden  map[string]time.Time `json:"hidden,omitempty"`
}

type HistoryStore struct {
	mu      sync.RWMutex
	saveMu  sync.Mutex
	path    string
	entries map[string]WatchEntry
	// hidden is when RemoveHistory took each series out of history, so the
	// account's record of it from before stays out too (#348). Recording
	// the series again lifts it.
	hidden   map[string]time.Time
	now      func() time.Time
	dirty    bool
	saving   bool
	saveDone chan struct{}
	writeFn  func(path string, data []byte) error
}

func NewHistoryStore(path string) (*HistoryStore, error) {
	s := &HistoryStore{
		path:    path,
		entries: map[string]WatchEntry{},
		hidden:  map[string]time.Time{},
		now:     time.Now,
		writeFn: atomicWriteFile,
	}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var payload historyFile
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	for _, e := range payload.Entries {
		if e.SeriesID == "" {
			continue
		}
		if e.Positions == nil && e.Position > 0 {
			e.SetEpisodeProgress(e.EpisodeID, e.EpisodeIndex, e.Position)
		}
		s.entries[e.SeriesID] = e
	}
	for id, at := range payload.Hidden {
		s.hidden[id] = at
	}
	return s, nil
}

func (s *HistoryStore) RecordProgress(series Series, ep Episode, pos time.Duration) error {
	if err := s.recordProgressMemory(series, ep, pos, false, false); err != nil {
		return err
	}
	return s.flushOnce()
}

// Rewind records the user choosing ep at pos, behind where the series was:
// the one way its progress goes back, which sync then keeps (#1026).
func (s *HistoryStore) Rewind(series Series, ep Episode, pos time.Duration) error {
	return s.recordProgressMemory(series, ep, pos, true, true)
}

// RecordProgressAsync updates in-memory watch progress immediately and flushes
// to disk on a single coalesced background writer so UI-thread checkpoints
// never stall on filesystem or antivirus I/O.
func (s *HistoryStore) RecordProgressAsync(series Series, ep Episode, pos time.Duration) error {
	return s.recordProgressMemory(series, ep, pos, true, false)
}

func (s *HistoryStore) recordProgressMemory(series Series, ep Episode, pos time.Duration, async, rewind bool) error {
	if series.ID == "" {
		return fmt.Errorf("hg: missing series id")
	}
	if pos < 0 {
		pos = 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry := s.entries[series.ID]
	entry.SeriesID = series.ID
	mergeSeriesMeta(&entry, series)
	entry.recordLocally()
	if ep.Duration > 0 {
		entry.Duration = ep.Duration
	} else if entry.EpisodeID != ep.ID {
		entry.Duration = 0
	}
	if entry.EpisodeID != ep.ID {
		entry.Finished = false
	}
	if ep.Index > 0 && entry.Watched[ep.Index] {
		if _, resumes := entry.Positions[ep.ID]; !resumes && ep.ID != "" {
			entry.Done[ep.Index] = true
		}
		delete(entry.Watched, ep.Index)
	}
	if ep.Index > 0 && PlayedThrough(pos, entry.Duration) {
		entry.Done[ep.Index] = true
	}
	entry.SetEpisodeProgress(ep.ID, ep.Index, pos)
	entry.UpdatedAt = s.now()
	if rewind {
		entry.RewoundAt = entry.UpdatedAt
	}
	delete(s.hidden, series.ID)
	s.entries[series.ID] = entry
	s.pruneLocked()
	if async {
		s.scheduleSaveLocked()
	} else {
		s.dirty = true
	}
	return nil
}

// FinishEpisode records ep played to its end: watched, its resume position
// cleared.
func (s *HistoryStore) FinishEpisode(seriesID string, ep Episode) error {
	if !s.finishEpisodeMemory(seriesID, ep, false, false) {
		return nil
	}
	return s.flushOnce()
}

// FinishEpisodeAsync is FinishEpisode in memory at once, written to disk by
// a coalesced background flush.
func (s *HistoryStore) FinishEpisodeAsync(seriesID string, ep Episode) {
	s.finishEpisodeMemory(seriesID, ep, false, true)
}

// FinishSeriesAsync is FinishEpisodeAsync for the series' last episode: the
// entry is marked Finished as well.
func (s *HistoryStore) FinishSeriesAsync(seriesID string, ep Episode) {
	s.finishEpisodeMemory(seriesID, ep, true, true)
}

func (s *HistoryStore) finishEpisodeMemory(seriesID string, ep Episode, finish, async bool) bool {
	episodeID := ep.ID
	if seriesID == "" || episodeID == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[seriesID]
	if !ok {
		return false
	}
	changed := false
	if ep.Index > 0 && !entry.Done[ep.Index] {
		entry.recordLocally()
		entry.Done[ep.Index] = true
		changed = true
	}
	if _, has := entry.Positions[episodeID]; has {
		delete(entry.Positions, episodeID)
		changed = true
	}
	if entry.EpisodeID == episodeID && entry.Position != 0 {
		entry.Position = 0
		changed = true
	}
	if finish && entry.EpisodeID == episodeID && !entry.Finished {
		entry.Finished = true
		changed = true
	}
	if !changed {
		return false
	}
	s.entries[seriesID] = entry
	if async {
		s.scheduleSaveLocked()
	} else {
		s.dirty = true
	}
	return true
}

func (s *HistoryStore) ToggleFavorite(series Series) (bool, error) {
	if series.ID == "" {
		return false, fmt.Errorf("hg: missing series id")
	}

	s.mu.Lock()
	entry := s.entries[series.ID]
	entry.SeriesID = series.ID
	mergeSeriesMeta(&entry, series)
	entry.Favorited = !entry.Favorited
	if entry.Favorited {
		entry.FavoritedAt = s.now()
		if !hasWatchHistory(entry) || entry.UpdatedAt.IsZero() {
			entry.UpdatedAt = entry.FavoritedAt
		}
	} else {
		entry.FavoritedAt = time.Time{}
	}

	if !entry.Favorited && !hasWatchHistory(entry) {
		delete(s.entries, series.ID)
	} else {
		if entry.Positions == nil {
			entry.Positions = map[string]time.Duration{}
		}
		s.entries[series.ID] = entry
		s.pruneLocked()
	}
	s.dirty = true
	favorited := entry.Favorited
	s.mu.Unlock()

	if err := s.flushOnce(); err != nil {
		return false, err
	}
	return favorited, nil
}

func (s *HistoryStore) IsFavorited(seriesID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.entries[seriesID].Favorited
}

func (s *HistoryStore) Get(seriesID string) (WatchEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.entries[seriesID]
	if !ok {
		return WatchEntry{}, false
	}
	return cloneWatchEntry(entry), true
}

func (s *HistoryStore) Favorites() []WatchEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]WatchEntry, 0)
	for _, entry := range s.entries {
		if entry.Favorited {
			out = append(out, cloneWatchEntry(entry))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FavoritedAt.Equal(out[j].FavoritedAt) {
			return out[i].SeriesID < out[j].SeriesID
		}
		return out[i].FavoritedAt.After(out[j].FavoritedAt)
	})
	return out
}

func (s *HistoryStore) Recent() []WatchEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]WatchEntry, 0)
	for _, entry := range s.entries {
		if hasWatchHistory(entry) {
			out = append(out, cloneWatchEntry(entry))
		}
	}
	sortEntriesNewestFirst(out)
	return out
}

// HiddenAt is when RemoveHistory took seriesID out of history, if it did
// and the series was not recorded since.
func (s *HistoryStore) HiddenAt(seriesID string) (time.Time, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	at, ok := s.hidden[seriesID]
	return at, ok
}

// RemoveHistory takes seriesID out of history: its progress here goes, a
// favorite staying favorited, and HiddenAt keeps the account's record of
// it out of 最近观看 until the series is recorded again.
func (s *HistoryStore) RemoveHistory(seriesID string) error {
	if seriesID == "" {
		return nil
	}

	s.mu.Lock()
	s.hidden[seriesID] = s.now()
	if entry := s.entries[seriesID]; entry.Favorited {
		entry.EpisodeID = ""
		entry.EpisodeIndex = 0
		entry.Duration = 0
		entry.Position = 0
		entry.Finished = false
		entry.Done, entry.Watched, entry.WatchedThrough = nil, nil, 0
		entry.Positions = map[string]time.Duration{}
		s.entries[seriesID] = entry
	} else {
		delete(s.entries, seriesID)
	}
	s.dirty = true
	s.mu.Unlock()

	return s.flushOnce()
}

// Flush waits for any in-flight asynchronous save and writes any remaining
// dirty state to disk synchronously.
func (s *HistoryStore) Flush() error {
	if s == nil || s.path == "" {
		return nil
	}
	for {
		s.mu.Lock()
		done := s.saveDone
		dirty := s.dirty
		s.mu.Unlock()
		if done != nil {
			<-done
			continue
		}
		if !dirty {
			return nil
		}
		return s.flushOnce()
	}
}

func (s *HistoryStore) scheduleSaveLocked() {
	if s.path == "" {
		return
	}
	s.dirty = true
	if s.saving {
		return
	}
	s.saving = true
	done := make(chan struct{})
	s.saveDone = done
	go s.flushLoop(done)
}

func (s *HistoryStore) flushLoop(done chan struct{}) {
	defer close(done)
	for {
		err := s.flushOnce()
		s.mu.Lock()
		// A failed write leaves dirty set and stops here instead of spinning
		// on a disk that keeps refusing: the next checkpoint or Flush retries.
		if err != nil || !s.dirty {
			s.saving = false
			s.saveDone = nil
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}

// flushOnce serializes disk writes under saveMu before snapshotting entries
// under mu so an older snapshot can never overwrite a newer one.
func (s *HistoryStore) flushOnce() error {
	if s.path == "" {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	entries := make([]WatchEntry, 0, len(s.entries))
	for _, entry := range s.entries {
		entries = append(entries, cloneWatchEntry(entry))
	}
	hidden := maps.Clone(s.hidden)
	s.dirty = false
	writeFn := s.writeFn
	s.mu.Unlock()

	sortEntriesNewestFirst(entries)
	data, err := json.Marshal(historyFile{Entries: entries, Hidden: hidden})
	if err != nil {
		return err
	}
	if writeFn == nil {
		writeFn = atomicWriteFile
	}
	if err := writeFn(s.path, data); err != nil {
		s.mu.Lock()
		s.dirty = true // still owed to disk
		s.mu.Unlock()
		return err
	}
	return nil
}

func atomicWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".hg-history-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (s *HistoryStore) pruneLocked() {
	nonFav := make([]WatchEntry, 0)
	for _, entry := range s.entries {
		if !entry.Favorited {
			nonFav = append(nonFav, entry)
		}
	}
	if len(nonFav) <= maxNonFavoriteHistory {
		return
	}
	sortEntriesNewestFirst(nonFav)
	for _, drop := range nonFav[maxNonFavoriteHistory:] {
		delete(s.entries, drop.SeriesID)
	}
}

func mergeSeriesMeta(entry *WatchEntry, series Series) {
	if series.AlbumID != "" && series.AlbumID != "0" {
		entry.AlbumID = series.AlbumID
	}
	if series.Title != "" {
		entry.Title = series.Title
	}
	if series.CoverURL != "" {
		entry.CoverURL = series.CoverURL
	}
	if series.EpisodeCount > 0 {
		entry.EpisodeCount = series.EpisodeCount
	}
}

func hasWatchHistory(entry WatchEntry) bool {
	return entry.EpisodeID != "" || entry.EpisodeIndex > 0 || len(entry.Positions) > 0
}

func cloneWatchEntry(entry WatchEntry) WatchEntry {
	cp := entry
	cp.Done = maps.Clone(entry.Done)
	cp.Watched = maps.Clone(entry.Watched)
	if len(entry.Positions) > 0 {
		cp.Positions = make(map[string]time.Duration, len(entry.Positions))
		for k, v := range entry.Positions {
			cp.Positions[k] = v
		}
	} else {
		cp.Positions = nil
	}
	return cp
}

func sortEntriesNewestFirst(entries []WatchEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].UpdatedAt.Equal(entries[j].UpdatedAt) {
			return entries[i].UpdatedAt.After(entries[j].UpdatedAt)
		}
		return entries[i].SeriesID < entries[j].SeriesID
	})
}
