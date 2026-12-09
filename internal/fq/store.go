// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	shelfFileName      = "fanqie-shelf.json"
	shelfSchemaVersion = 1
	maxShelfImportSize = 8 << 20
	maxShelfEntries    = 50000
)

type shelfDiskState struct {
	Version   int         `json:"version"`
	Items     []ShelfItem `json:"items"`
	Bookmarks []Bookmark  `json:"bookmarks,omitempty"`
}

// Store persists bookshelf membership, reading progress, and bookmarks to
// fanqie-shelf.json (or stays purely in memory when dir is empty).
type Store struct {
	mu        sync.RWMutex
	path      string
	now       func() time.Time
	items     map[string]ShelfItem
	bookmarks map[string]Bookmark
}

// NewStore opens or initializes a Store under dir (memory-only if dir == "").
func NewStore(dir string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	s := &Store{
		now:       now,
		items:     make(map[string]ShelfItem),
		bookmarks: make(map[string]Bookmark),
	}
	dir = strings.TrimSpace(dir)
	if dir != "" {
		s.path = filepath.Join(dir, shelfFileName)
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func shelfBookKey(sourceID, bookID string) string {
	return normalizeSourceID(sourceID) + "\x00" + strings.TrimSpace(bookID)
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("fq: read shelf: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if len(raw) > maxShelfImportSize {
		return fmt.Errorf("%w: shelf file exceeds limit", ErrPayloadTooLarge)
	}
	var st shelfDiskState
	if err := json.Unmarshal(raw, &st); err != nil {
		return fmt.Errorf("fq: parse shelf: %w", err)
	}
	for _, it := range st.Items {
		it.BookID = strings.TrimSpace(it.BookID)
		if it.BookID == "" {
			continue
		}
		it.SourceID = normalizeSourceID(it.SourceID)
		s.items[shelfBookKey(it.SourceID, it.BookID)] = it
	}
	for _, bm := range st.Bookmarks {
		bm.ID = strings.TrimSpace(bm.ID)
		bm.BookID = strings.TrimSpace(bm.BookID)
		bm.ItemID = strings.TrimSpace(bm.ItemID)
		if bm.ID == "" || bm.BookID == "" || bm.ItemID == "" {
			continue
		}
		bm.SourceID = normalizeSourceID(bm.SourceID)
		s.bookmarks[bm.ID] = bm
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	st := shelfDiskState{
		Version:   shelfSchemaVersion,
		Items:     s.snapshotItemsLocked(),
		Bookmarks: s.snapshotBookmarksLocked(""),
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.path, data, 0o600)
}

func (s *Store) snapshotItemsLocked() []ShelfItem {
	out := make([]ShelfItem, 0, len(s.items))
	for _, it := range s.items {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].SourceID != out[j].SourceID {
			return out[i].SourceID < out[j].SourceID
		}
		return out[i].BookID < out[j].BookID
	})
	return out
}

func (s *Store) snapshotBookmarksLocked(bookKey string) []Bookmark {
	out := make([]Bookmark, 0, len(s.bookmarks))
	for _, bm := range s.bookmarks {
		if bookKey != "" && shelfBookKey(bm.SourceID, bm.BookID) != bookKey {
			continue
		}
		out = append(out, bm)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// AddToShelf adds or updates a book on the user's bookshelf.
func (s *Store) AddToShelf(item ShelfItem) (ShelfItem, error) {
	item.BookID = strings.TrimSpace(item.BookID)
	if item.BookID == "" {
		return ShelfItem{}, ErrInvalidID
	}
	item.SourceID = normalizeSourceID(item.SourceID)
	key := shelfBookKey(item.SourceID, item.BookID)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	existing, exists := s.items[key]
	if exists {
		item = mergeShelfMetadata(existing, item)
	}
	item.InShelf = true
	if item.AddedAt.IsZero() {
		item.AddedAt = now
	}
	item.UpdatedAt = now
	s.items[key] = item
	if err := s.saveLocked(); err != nil {
		if exists {
			s.items[key] = existing
		} else {
			delete(s.items, key)
		}
		return ShelfItem{}, err
	}
	return item, nil
}

// RemoveFromShelf removes a book from the bookshelf while preserving recent
// reading progress if the book has been read.
func (s *Store) RemoveFromShelf(sourceID, bookID string) error {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return ErrInvalidID
	}
	key := shelfBookKey(sourceID, bookID)

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, exists := s.items[key]
	if !exists {
		return nil
	}
	if existing.LastReadAt.IsZero() {
		delete(s.items, key)
	} else {
		updated := existing
		updated.InShelf = false
		updated.UpdatedAt = s.now().UTC()
		s.items[key] = updated
	}
	if err := s.saveLocked(); err != nil {
		s.items[key] = existing
		return err
	}
	return nil
}

// MergeCloudShelf reconciles built-in Fanqie ("fanqie") bookshelf membership
// against a verified cloud snapshot. Custom book sources and all bookmarks are
// strictly untouched, local reading progress is preserved whenever present, and
// removed shelf books with reading history or bookmarks are kept with InShelf=false.
func (s *Store) MergeCloudShelf(cloud []ShelfItem) (added, removed, kept int, err error) {
	cloudMap := make(map[string]ShelfItem, len(cloud))
	for _, it := range cloud {
		it.BookID = strings.TrimSpace(it.BookID)
		if it.BookID == "" || normalizeSourceID(it.SourceID) != BuiltinSourceID {
			continue
		}
		it.SourceID = BuiltinSourceID
		key := shelfBookKey(BuiltinSourceID, it.BookID)
		if prev, dup := cloudMap[key]; dup {
			cloudMap[key] = mergeShelfMetadata(prev, it)
		} else {
			cloudMap[key] = it
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prevItems := make(map[string]ShelfItem, len(s.items))
	for k, v := range s.items {
		prevItems[k] = v
	}
	bookmarkedKeys := make(map[string]bool, len(s.bookmarks))
	for _, bm := range s.bookmarks {
		bookmarkedKeys[shelfBookKey(bm.SourceID, bm.BookID)] = true
	}

	now := s.now().UTC()
	dirty := false

	for key, incoming := range cloudMap {
		existing, exists := s.items[key]
		if !exists {
			next := incoming
			next.SourceID = BuiltinSourceID
			next.InShelf = true
			if next.AddedAt.IsZero() {
				next.AddedAt = now
			} else {
				next.AddedAt = next.AddedAt.UTC()
			}
			if next.UpdatedAt.IsZero() {
				next.UpdatedAt = next.AddedAt
			} else {
				next.UpdatedAt = next.UpdatedAt.UTC()
			}
			if !next.LastReadAt.IsZero() {
				next.LastReadAt = next.LastReadAt.UTC()
			}
			s.items[key] = next
			added++
			dirty = true
			continue
		}

		if existing.InShelf {
			kept++
		} else {
			added++
		}
		next := existing
		next.SourceID = BuiltinSourceID
		next.InShelf = true
		if incoming.Title != "" {
			next.Title = incoming.Title
		}
		if incoming.Author != "" {
			next.Author = incoming.Author
		}
		if incoming.CoverURL != "" {
			next.CoverURL = incoming.CoverURL
		}
		if incoming.Category != "" {
			next.Category = incoming.Category
		}
		if incoming.ChapterTotal > 0 {
			next.ChapterTotal = incoming.ChapterTotal
		}
		hasLocalProgress := existing.LastItemID != "" ||
			existing.LastTitle != "" ||
			existing.LastOrder > 0 ||
			existing.ParagraphIndex > 0 ||
			existing.ScrollOffset != 0 ||
			!existing.LastReadAt.IsZero()
		if !hasLocalProgress {
			if incoming.LastItemID != "" {
				next.LastItemID = incoming.LastItemID
			}
			if incoming.LastTitle != "" {
				next.LastTitle = incoming.LastTitle
			}
			if incoming.LastOrder > 0 {
				next.LastOrder = incoming.LastOrder
			}
			if incoming.ParagraphIndex > 0 {
				next.ParagraphIndex = incoming.ParagraphIndex
			}
			if incoming.ScrollOffset != 0 {
				next.ScrollOffset = incoming.ScrollOffset
			}
			if !incoming.LastReadAt.IsZero() {
				next.LastReadAt = incoming.LastReadAt.UTC()
			}
		}
		if !incoming.AddedAt.IsZero() && (next.AddedAt.IsZero() || incoming.AddedAt.Before(next.AddedAt)) {
			next.AddedAt = incoming.AddedAt.UTC()
		}
		if next.AddedAt.IsZero() {
			next.AddedAt = now
		}
		if !incoming.UpdatedAt.IsZero() && incoming.UpdatedAt.After(next.UpdatedAt) {
			next.UpdatedAt = incoming.UpdatedAt.UTC()
		}
		if !existing.InShelf && next.UpdatedAt.Equal(existing.UpdatedAt) {
			next.UpdatedAt = now
		}
		if !shelfItemEqual(existing, next) {
			s.items[key] = next
			dirty = true
		}
	}

	for key, existing := range s.items {
		if normalizeSourceID(existing.SourceID) != BuiltinSourceID || !existing.InShelf {
			continue
		}
		if _, inCloud := cloudMap[key]; inCloud {
			continue
		}
		removed++
		dirty = true
		if !existing.LastReadAt.IsZero() || existing.LastItemID != "" || bookmarkedKeys[key] {
			updated := existing
			updated.InShelf = false
			updated.UpdatedAt = now
			s.items[key] = updated
		} else {
			delete(s.items, key)
		}
	}

	if dirty {
		if err := s.saveLocked(); err != nil {
			s.items = prevItems
			return 0, 0, 0, err
		}
	}
	return added, removed, kept, nil
}

func shelfItemEqual(a, b ShelfItem) bool {
	return a.BookID == b.BookID &&
		a.SourceID == b.SourceID &&
		a.Title == b.Title &&
		a.Author == b.Author &&
		a.CoverURL == b.CoverURL &&
		a.Category == b.Category &&
		a.ChapterTotal == b.ChapterTotal &&
		a.LastItemID == b.LastItemID &&
		a.LastTitle == b.LastTitle &&
		a.LastOrder == b.LastOrder &&
		a.ParagraphIndex == b.ParagraphIndex &&
		a.ScrollOffset == b.ScrollOffset &&
		a.InShelf == b.InShelf &&
		a.AddedAt.Equal(b.AddedAt) &&
		a.UpdatedAt.Equal(b.UpdatedAt) &&
		a.LastReadAt.Equal(b.LastReadAt)
}

// SetProgress updates a book's reading position and recent-read timestamp.
func (s *Store) SetProgress(item ShelfItem) (ShelfItem, error) {
	item.BookID = strings.TrimSpace(item.BookID)
	if item.BookID == "" {
		return ShelfItem{}, ErrInvalidID
	}
	item.SourceID = normalizeSourceID(item.SourceID)
	key := shelfBookKey(item.SourceID, item.BookID)

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	existing, exists := s.items[key]
	merged := item
	if exists {
		merged = mergeShelfMetadata(existing, item)
		merged.InShelf = existing.InShelf || item.InShelf
		merged.AddedAt = existing.AddedAt
	}
	if item.LastItemID != "" {
		merged.LastItemID = item.LastItemID
	}
	if item.LastTitle != "" {
		merged.LastTitle = item.LastTitle
	}
	if item.LastOrder > 0 || item.LastItemID != "" {
		merged.LastOrder = item.LastOrder
	}
	merged.ParagraphIndex = item.ParagraphIndex
	merged.ScrollOffset = item.ScrollOffset
	if item.LastReadAt.IsZero() {
		merged.LastReadAt = now
	} else {
		merged.LastReadAt = item.LastReadAt.UTC()
	}
	merged.UpdatedAt = now

	s.items[key] = merged
	if err := s.saveLocked(); err != nil {
		if exists {
			s.items[key] = existing
		} else {
			delete(s.items, key)
		}
		return ShelfItem{}, err
	}
	return merged, nil
}

func mergeShelfMetadata(base, patch ShelfItem) ShelfItem {
	out := base
	if patch.Title != "" {
		out.Title = patch.Title
	}
	if patch.Author != "" {
		out.Author = patch.Author
	}
	if patch.CoverURL != "" {
		out.CoverURL = patch.CoverURL
	}
	if patch.Category != "" {
		out.Category = patch.Category
	}
	if patch.ChapterTotal > 0 {
		out.ChapterTotal = patch.ChapterTotal
	}
	if patch.LastItemID != "" {
		out.LastItemID = patch.LastItemID
	}
	if patch.LastTitle != "" {
		out.LastTitle = patch.LastTitle
	}
	if patch.LastOrder > 0 {
		out.LastOrder = patch.LastOrder
	}
	if !patch.LastReadAt.IsZero() && patch.LastReadAt.After(out.LastReadAt) {
		out.LastReadAt = patch.LastReadAt
	}
	if !patch.AddedAt.IsZero() && (out.AddedAt.IsZero() || patch.AddedAt.Before(out.AddedAt)) {
		out.AddedAt = patch.AddedAt
	}
	return out
}

// GetShelfItem returns the stored entry for a book, if any.
func (s *Store) GetShelfItem(sourceID, bookID string) (ShelfItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.items[shelfBookKey(sourceID, bookID)]
	return it, ok
}

// ListShelf returns all books currently on the bookshelf, newest updated first.
func (s *Store) ListShelf() []ShelfItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ShelfItem, 0, len(s.items))
	for _, it := range s.items {
		if it.InShelf {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if !out[i].AddedAt.Equal(out[j].AddedAt) {
			return out[i].AddedAt.After(out[j].AddedAt)
		}
		return out[i].BookID < out[j].BookID
	})
	return out
}

// ListRecent returns recently read books ordered by LastReadAt descending.
func (s *Store) ListRecent(limit int) []ShelfItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ShelfItem, 0, len(s.items))
	for _, it := range s.items {
		if !it.LastReadAt.IsZero() {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastReadAt.Equal(out[j].LastReadAt) {
			return out[i].LastReadAt.After(out[j].LastReadAt)
		}
		return out[i].BookID < out[j].BookID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// AddBookmark saves a bookmark, generating a random ID when empty.
func (s *Store) AddBookmark(bm Bookmark) (Bookmark, error) {
	bm.BookID = strings.TrimSpace(bm.BookID)
	bm.ItemID = strings.TrimSpace(bm.ItemID)
	if bm.BookID == "" || bm.ItemID == "" {
		return Bookmark{}, ErrInvalidID
	}
	if bm.ParagraphIndex < 0 {
		bm.ParagraphIndex = 0
	}
	bm.SourceID = normalizeSourceID(bm.SourceID)
	bm.ID = strings.TrimSpace(bm.ID)
	if bm.ID == "" {
		bm.ID = newRandomID()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	prev, existed := s.bookmarks[bm.ID]
	if bm.CreatedAt.IsZero() {
		if existed && !prev.CreatedAt.IsZero() {
			bm.CreatedAt = prev.CreatedAt
		} else {
			bm.CreatedAt = now
		}
	}
	bm.UpdatedAt = now
	s.bookmarks[bm.ID] = bm
	if err := s.saveLocked(); err != nil {
		if existed {
			s.bookmarks[bm.ID] = prev
		} else {
			delete(s.bookmarks, bm.ID)
		}
		return Bookmark{}, err
	}
	return bm, nil
}

// DeleteBookmark removes a bookmark by ID.
func (s *Store) DeleteBookmark(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, existed := s.bookmarks[id]
	if !existed {
		return nil
	}
	delete(s.bookmarks, id)
	if err := s.saveLocked(); err != nil {
		s.bookmarks[id] = prev
		return err
	}
	return nil
}

// ListBookmarks returns bookmarks for a book (or all bookmarks when bookID is empty).
func (s *Store) ListBookmarks(sourceID, bookID string) []Bookmark {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var key string
	if strings.TrimSpace(bookID) != "" {
		key = shelfBookKey(sourceID, bookID)
	}
	return s.snapshotBookmarksLocked(key)
}

// ExportJSON returns a versioned JSON backup of all shelf items and bookmarks.
func (s *Store) ExportJSON() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	exp := ShelfExport{
		Version:    shelfSchemaVersion,
		ExportedAt: s.now().UTC(),
		Items:      s.snapshotItemsLocked(),
		Bookmarks:  s.snapshotBookmarksLocked(""),
	}
	return json.MarshalIndent(exp, "", "  ")
}

// ImportJSON validates and merges a JSON backup, keeping entries with newer timestamps.
func (s *Store) ImportJSON(data []byte) (importedItems, importedBookmarks int, err error) {
	if len(data) > maxShelfImportSize {
		return 0, 0, fmt.Errorf("%w: shelf backup exceeds %d MiB", ErrPayloadTooLarge, maxShelfImportSize>>20)
	}
	var exp ShelfExport
	if err := json.Unmarshal(data, &exp); err != nil {
		return 0, 0, fmt.Errorf("%w: %v", ErrNotShelfBackup, err)
	}
	// A book source export also carries "version": 1, so the items key is what
	// tells a shelf backup apart; ExportJSON always writes it.
	var keys struct {
		Items json.RawMessage `json:"items"`
	}
	_ = json.Unmarshal(data, &keys)
	if keys.Items == nil {
		return 0, 0, fmt.Errorf("%w: no items field", ErrNotShelfBackup)
	}
	if exp.Version != shelfSchemaVersion {
		return 0, 0, fmt.Errorf("%w: unsupported version %d", ErrNotShelfBackup, exp.Version)
	}
	if len(exp.Items) > maxShelfEntries || len(exp.Bookmarks) > maxShelfEntries {
		return 0, 0, ErrPayloadTooLarge
	}
	for i := range exp.Items {
		exp.Items[i].BookID = strings.TrimSpace(exp.Items[i].BookID)
		if exp.Items[i].BookID == "" {
			return 0, 0, fmt.Errorf("%w: shelf item %d missing book_id", ErrInvalidID, i)
		}
		exp.Items[i].SourceID = normalizeSourceID(exp.Items[i].SourceID)
	}
	for i := range exp.Bookmarks {
		exp.Bookmarks[i].BookID = strings.TrimSpace(exp.Bookmarks[i].BookID)
		exp.Bookmarks[i].ItemID = strings.TrimSpace(exp.Bookmarks[i].ItemID)
		exp.Bookmarks[i].ID = strings.TrimSpace(exp.Bookmarks[i].ID)
		if exp.Bookmarks[i].BookID == "" || exp.Bookmarks[i].ItemID == "" {
			return 0, 0, fmt.Errorf("%w: bookmark %d missing book_id/item_id", ErrInvalidID, i)
		}
		exp.Bookmarks[i].SourceID = normalizeSourceID(exp.Bookmarks[i].SourceID)
		if exp.Bookmarks[i].ID == "" {
			exp.Bookmarks[i].ID = fmt.Sprintf("%s:%s:%s:%d", exp.Bookmarks[i].SourceID, exp.Bookmarks[i].BookID, exp.Bookmarks[i].ItemID, exp.Bookmarks[i].ParagraphIndex)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prevItems := make(map[string]ShelfItem, len(s.items))
	for k, v := range s.items {
		prevItems[k] = v
	}
	prevBookmarks := make(map[string]Bookmark, len(s.bookmarks))
	for k, v := range s.bookmarks {
		prevBookmarks[k] = v
	}

	for _, incoming := range exp.Items {
		key := shelfBookKey(incoming.SourceID, incoming.BookID)
		cur, exists := s.items[key]
		if !exists {
			s.items[key] = incoming
			importedItems++
			continue
		}
		if latestShelfTime(incoming).After(latestShelfTime(cur)) {
			merged := incoming
			if cur.InShelf && incoming.InShelf && !cur.AddedAt.IsZero() && (merged.AddedAt.IsZero() || cur.AddedAt.Before(merged.AddedAt)) {
				merged.AddedAt = cur.AddedAt
			}
			if merged.Title == "" {
				merged.Title = cur.Title
			}
			if merged.Author == "" {
				merged.Author = cur.Author
			}
			if merged.CoverURL == "" {
				merged.CoverURL = cur.CoverURL
			}
			s.items[key] = merged
			importedItems++
		}
	}

	for _, incoming := range exp.Bookmarks {
		cur, exists := s.bookmarks[incoming.ID]
		if !exists || latestBookmarkTime(incoming).After(latestBookmarkTime(cur)) {
			s.bookmarks[incoming.ID] = incoming
			importedBookmarks++
		}
	}

	if importedItems > 0 || importedBookmarks > 0 {
		if err := s.saveLocked(); err != nil {
			s.items = prevItems
			s.bookmarks = prevBookmarks
			return 0, 0, err
		}
	}
	return importedItems, importedBookmarks, nil
}

func latestShelfTime(it ShelfItem) time.Time {
	best := it.UpdatedAt
	if it.LastReadAt.After(best) {
		best = it.LastReadAt
	}
	if it.AddedAt.After(best) {
		best = it.AddedAt
	}
	return best
}

func latestBookmarkTime(bm Bookmark) time.Time {
	if bm.UpdatedAt.After(bm.CreatedAt) {
		return bm.UpdatedAt
	}
	return bm.CreatedAt
}

func newRandomID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("bm_%d", time.Now().UnixNano())
	}
	return "bm_" + hex.EncodeToString(b[:])
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
