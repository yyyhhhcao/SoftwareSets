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

type WatchEntry struct {
	SeriesID     string        `json:"series_id"`
	Title        string        `json:"title"`
	CoverURL     string        `json:"cover_url,omitempty"`
	EpisodeCount int           `json:"episode_count,omitempty"`
	EpisodeID    string        `json:"episode_id,omitempty"`
	EpisodeIndex int           `json:"episode_index,omitempty"`
	Duration     time.Duration `json:"duration,omitempty"`
	Position     time.Duration `json:"position,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at,omitempty"`
	Favorited    bool          `json:"favorited,omitempty"`
	// Finished is set when EpisodeID, the series' last episode, played to
	// its end; recording another episode clears it.
	Finished  bool                     `json:"finished,omitempty"`
	Positions map[string]time.Duration `json:"positions,omitempty"`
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
		if e.Positions == nil {
			e.Positions = map[string]time.Duration{}
		}
		s.entries[e.SeriesID] = e
	}
	for id, at := range payload.Hidden {
		s.hidden[id] = at
	}
	return s, nil
}

func (s *HistoryStore) RecordProgress(series Series, ep Episode, pos time.Duration) error {
	if err := s.recordProgressMemory(series, ep, pos, false); err != nil {
		return err
	}
	return s.flushOnce()
}

// RecordProgressAsync updates in-memory watch progress immediately and flushes
// to disk on a single coalesced background writer so UI-thread checkpoints
// never stall on filesystem or antivirus I/O.
func (s *HistoryStore) RecordProgressAsync(series Series, ep Episode, pos time.Duration) error {
	return s.recordProgressMemory(series, ep, pos, true)
}

func (s *HistoryStore) recordProgressMemory(series Series, ep Episode, pos time.Duration, async bool) error {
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
	if ep.Duration > 0 {
		entry.Duration = ep.Duration
	} else if entry.EpisodeID != ep.ID {
		entry.Duration = 0
	}
	if entry.EpisodeID != ep.ID {
		entry.Finished = false
	}
	entry.EpisodeID = ep.ID
	entry.EpisodeIndex = ep.Index
	entry.Position = pos
	entry.UpdatedAt = s.now()
	delete(s.hidden, series.ID)
	if entry.Positions == nil {
		entry.Positions = map[string]time.Duration{}
	}
	if ep.ID != "" {
		entry.Positions[ep.ID] = pos
	}
	s.entries[series.ID] = entry
	s.pruneLocked()
	if async {
		s.scheduleSaveLocked()
	} else {
		s.dirty = true
	}
	return nil
}

func (s *HistoryStore) ClearEpisodePosition(seriesID, episodeID string) error {
	if !s.clearEpisodePositionMemory(seriesID, episodeID, false, false) {
		return nil
	}
	return s.flushOnce()
}

// ClearEpisodePositionAsync clears an episode's saved resume position in memory
// immediately and schedules a coalesced background flush to disk.
func (s *HistoryStore) ClearEpisodePositionAsync(seriesID, episodeID string) {
	s.clearEpisodePositionMemory(seriesID, episodeID, false, true)
}

// FinishSeriesAsync is ClearEpisodePositionAsync for the series' last
// episode played to its end: the entry is marked Finished as well.
func (s *HistoryStore) FinishSeriesAsync(seriesID, episodeID string) {
	s.clearEpisodePositionMemory(seriesID, episodeID, true, true)
}

func (s *HistoryStore) clearEpisodePositionMemory(seriesID, episodeID string, finish, async bool) bool {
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
	entry.UpdatedAt = s.now()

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
	sortEntriesNewestFirst(out)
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
