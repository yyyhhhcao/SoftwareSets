// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxCacheLimitMB        = math.MaxInt64 >> 20
	defaultNovelCategoryID = "1"
)

// ResolveDefaultCategoryTab picks the tab option matching defaultTab by value
// first (openhongguo returns tab values like 8), falling back to slice index.
func ResolveDefaultCategoryTab(tabs []FilterOption, defaultTab int) string {
	if len(tabs) == 0 {
		return ""
	}
	want := strconv.Itoa(defaultTab)
	for _, t := range tabs {
		if t.Value == want {
			return t.Value
		}
	}
	if defaultTab >= 0 && defaultTab < len(tabs) {
		return tabs[defaultTab].Value
	}
	return tabs[0].Value
}

func cacheLimitMBToBytes(mb int) (int64, error) {
	if mb < 0 || int64(mb) > maxCacheLimitMB {
		return 0, fmt.Errorf("fq: invalid cache limit %d", mb)
	}
	return int64(mb) << 20, nil
}

// Service is the concurrency-safe facade exposing all Fanqie novel backend
// capabilities (discovery, search, SSR reading, PUA font fallback, shelf/bookmarks,
// bounded disk cache, web session auth, external sidecar, and custom book sources).
type Service struct {
	httpClient   *http.Client
	limiter      *HostLimiter
	web          *webClient
	ohg          *OHGCatalog
	app          *appClient
	store        *Store
	cache        *DiskCache
	auth         *AuthManager
	sourceStore  *SourceStore
	sourceClient *SourceClient
	now          func() time.Time

	sidecarMu sync.RWMutex
	sidecar   *SidecarClient
}

// NewService creates a Service from cfg. Call DefaultConfig(dir) to start with
// the recommended 100 MiB disk cache and 1.5 QPS rate limit.
func NewService(cfg Config) (*Service, error) {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = defaultUserAgent
	}
	limiter := NewHostLimiter(cfg.QPS, cfg.Burst)
	customHC := cfg.HTTPClient != nil
	hc := cfg.HTTPClient
	if hc == nil {
		hc = NewHTTPClient(cfg.ProxyFunc, 30*time.Second)
	}

	store, err := NewStore(cfg.Dir, now)
	if err != nil {
		return nil, err
	}
	limitBytes, err := cacheLimitMBToBytes(cfg.CacheLimitMB)
	if err != nil {
		if cfg.CacheLimitMB < 0 {
			limitBytes = 0
		} else {
			return nil, err
		}
	}
	cache, err := NewDiskCache(cfg.Dir, limitBytes, cfg.DirectoryTTL, now)
	if err != nil {
		return nil, err
	}
	auth, err := NewAuthManager(cfg.Secrets, hc, limiter, cfg.WebBaseURL, ua, now)
	if err != nil {
		return nil, err
	}
	sidecar, err := NewSidecarClient(cfg.Sidecar, now)
	if err != nil {
		return nil, err
	}
	sourceStore, err := NewSourceStore(cfg.Dir)
	if err != nil {
		return nil, err
	}
	var app *appClient
	if !cfg.DisableAppChannel {
		var profilePath string
		if cfg.Dir != "" {
			profilePath = filepath.Join(cfg.Dir, "fanqie-app-device.json")
		}
		app = newAppClient(appClientOptions{
			APIOrigin:      cfg.AppAPIOrigin,
			RegisterOrigin: cfg.AppRegisterOrigin,
			ProfilePath:    profilePath,
			Limiter:        limiter,
			HTTPClient:     hc,
			Now:            now,
		})
	}

	var ohg *OHGCatalog
	if !cfg.DisableOHG {
		ohg, err = NewOHGCatalog(OHGOptions{
			Dir:                cfg.Dir,
			Transport:          cfg.OHGTransport,
			APIOrigin:          cfg.OHGAPIOrigin,
			RegisterOrigin:     cfg.OHGRegisterOrigin,
			DistributionOrigin: cfg.OHGDistributionOrigin,
			ProxyFunc:          cfg.ProxyFunc,
			Limiter:            limiter,
		})
		if err != nil {
			return nil, err
		}
	}

	return &Service{
		httpClient:   hc,
		limiter:      limiter,
		web:          newWebClient(cfg.WebBaseURL, cfg.SearchBaseURL, hc, customHC, limiter, auth, ua, now),
		ohg:          ohg,
		app:          app,
		store:        store,
		cache:        cache,
		auth:         auth,
		sourceStore:  sourceStore,
		sourceClient: NewSourceClient(limiter, ua, now),
		now:          now,
		sidecar:      sidecar,
	}, nil
}

// Close releases idle connections held by underlying HTTP transports.
func (s *Service) Close() error {
	if s.httpClient != nil {
		s.httpClient.CloseIdleConnections()
	}
	if s.web != nil {
		s.web.closeIdleConnections()
	}
	if s.ohg != nil {
		s.ohg.closeIdleConnections()
	}
	if s.sourceClient != nil {
		s.sourceClient.CloseIdleConnections()
	}
	if sc := s.getSidecar(); sc != nil {
		sc.CloseIdleConnections()
	}
	return nil
}

func (s *Service) getSidecar() *SidecarClient {
	s.sidecarMu.RLock()
	defer s.sidecarMu.RUnlock()
	return s.sidecar
}

// --- Discovery, Search, Ranks & Categories ---

// Search queries novel.snssdk.com (filtering genre == "0") and falls back to
// the anonymous app book search when web search fails or returns empty, then
// to openhongguo's "小说" search tab if both fail.
func (s *Service) Search(ctx context.Context, query string, offset, count int) (*SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return &SearchResult{SourceName: SourceWeb}, nil
	}
	res, err := s.web.Search(ctx, query, offset, count)
	if err == nil && len(res.Items) > 0 {
		return res, nil
	}
	if s.app != nil && ctx.Err() == nil {
		if afb, aerr := s.app.Search(ctx, query, offset, count); aerr == nil && (err != nil || len(afb.Items) > 0) {
			return afb, nil
		}
	}
	if err == nil {
		return res, nil
	}
	if s.ohg != nil && ctx.Err() == nil {
		cursor := ""
		if offset > 0 {
			cursor = strconv.Itoa(offset)
		}
		if fb, ferr := s.ohg.Search(ctx, query, cursor, count); ferr == nil {
			return fb, nil
		}
	}
	return nil, err
}

// SearchSource routes a search query to the built-in Fanqie source (when sourceID
// is "" or "fanqie") or to an enabled custom declarative BookSource.
func (s *Service) SearchSource(ctx context.Context, sourceID, query string, page int) (*SearchResult, error) {
	if isBuiltinSource(sourceID) {
		if page <= 0 {
			page = 1
		}
		const pageSize = 20
		return s.Search(ctx, query, (page-1)*pageSize, pageSize)
	}
	src, ok := s.sourceStore.Get(sourceID)
	if !ok {
		return nil, ErrNotFound
	}
	return s.sourceClient.Search(ctx, src, query, page)
}

// Discover fetches recommended novels from openhongguo's "小说" channel, falling
// back to Fanqie's web recommend list if openhongguo is unavailable or errors.
func (s *Service) Discover(ctx context.Context, cursor string) (*SearchResult, error) {
	var ohgErr error
	if s.ohg != nil {
		res, err := s.ohg.Discover(ctx, cursor)
		if err == nil {
			return res, nil
		}
		ohgErr = err
	}
	offset := 0
	if cursor != "" {
		if v, err := strconv.Atoi(cursor); err == nil && v >= 0 {
			offset = v
		}
	}
	board, err := s.web.RecommendList(ctx, 20, offset)
	if err != nil {
		if ohgErr != nil {
			return nil, ohgErr
		}
		return nil, err
	}
	return &SearchResult{
		Items:      board.Items,
		Offset:     board.NextOffset,
		Cursor:     strconv.Itoa(board.NextOffset),
		HasMore:    board.HasMore,
		SourceName: board.SourceName,
	}, nil
}

// Ranks fetches Fanqie's /rank boards (decoding PUA titles/authors) and falls back
// to openhongguo's RankGroups when /rank fails.
func (s *Service) Ranks(ctx context.Context) (*RanksResult, error) {
	res, err := s.web.Ranks(ctx)
	if err == nil {
		return res, nil
	}
	if s.ohg != nil && ctx.Err() == nil {
		cats, cerr := s.ohg.RankGroups(ctx)
		if cerr == nil {
			out := &RanksResult{Categories: cats, SourceName: SourceOHG}
			if len(cats) > 0 && cats[0].ID != "" {
				if board, berr := s.ohg.RankRows(ctx, cats[0].ID, 0); berr == nil {
					out.Boards = append(out.Boards, *board)
				}
			}
			return out, nil
		}
	}
	return nil, err
}

// RecommendList queries Fanqie's /api/rank/recommend/list endpoint.
func (s *Service) RecommendList(ctx context.Context, limit, offset int) (*RankBoard, error) {
	return s.web.RecommendList(ctx, limit, offset)
}

// TopBookList queries Fanqie's /api/author/misc/top_book_list/v1/ endpoint.
func (s *Service) TopBookList(ctx context.Context, limit, offset int) (*RankBoard, error) {
	return s.web.TopBookList(ctx, limit, offset)
}

// PublicationList queries Fanqie's /api/node/publication/list endpoint.
func (s *Service) PublicationList(ctx context.Context, pageIndex, pageCount int) (*RankBoard, error) {
	return s.web.PublicationList(ctx, pageIndex, pageCount)
}

// RankGroups returns ranking channels from openhongguo.
func (s *Service) RankGroups(ctx context.Context) ([]RankCategory, error) {
	if s.ohg == nil {
		return nil, ErrUnavailable
	}
	return s.ohg.RankGroups(ctx)
}

// RankRows fetches one openhongguo ranking channel page.
func (s *Service) RankRows(ctx context.Context, cellID string, offset int) (*RankBoard, error) {
	if s.ohg == nil {
		return nil, ErrUnavailable
	}
	return s.ohg.RankRows(ctx, cellID, offset)
}

// CategoryList queries Fanqie's top-level novel categories (/api/author/book/category_list/v0/).
func (s *Service) CategoryList(ctx context.Context, gender string) ([]FilterOption, error) {
	return s.web.CategoryList(ctx, gender)
}

// Categories fetches novel category tabs and default landing rows via openhongguo.
// An empty categoryID defaults to defaultNovelCategoryID ("1", 都市).
func (s *Service) Categories(ctx context.Context, categoryID string) (*CategoryPage, error) {
	if s.ohg == nil {
		return nil, ErrUnavailable
	}
	categoryID = strings.TrimSpace(categoryID)
	if categoryID == "" {
		categoryID = defaultNovelCategoryID
	}
	front, err := s.ohg.Categories(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	if front.CategoryID == "" {
		front.CategoryID = categoryID
	}
	if len(front.Items) == 0 && len(front.Filters) == 0 {
		tab := ResolveDefaultCategoryTab(front.Tabs, front.DefaultTab)
		landing, lerr := s.ohg.CategoryLanding(ctx, categoryID, tab, nil, "")
		if lerr != nil {
			return nil, lerr
		}
		landing.Tabs = front.Tabs
		landing.DefaultTab = front.DefaultTab
		if landing.CategoryID == "" {
			landing.CategoryID = categoryID
		}
		return landing, nil
	}
	return front, nil
}

// CategoryLanding queries a filtered novel category page via openhongguo.
func (s *Service) CategoryLanding(ctx context.Context, categoryID, tab string, filters map[string]string, cursor string) (*CategoryPage, error) {
	if s.ohg == nil {
		return nil, ErrUnavailable
	}
	categoryID = strings.TrimSpace(categoryID)
	if categoryID == "" {
		categoryID = defaultNovelCategoryID
	}
	return s.ohg.CategoryLanding(ctx, categoryID, tab, filters, cursor)
}

// --- Book Detail, Directory, Reading & Font Fallback ---

// BookDetail fetches book metadata from Fanqie SSR (falling back to the
// anonymous app directory metadata when SSR fails or returns an empty title)
// or from a custom source.
func (s *Service) BookDetail(ctx context.Context, sourceID, bookID string) (*BookDetail, error) {
	if isBuiltinSource(sourceID) {
		detail, err := s.web.BookDetail(ctx, bookID)
		if err == nil && detail != nil && strings.TrimSpace(detail.Title) != "" {
			return detail, nil
		}
		if !errors.Is(err, ErrInvalidID) && s.app != nil && ctx.Err() == nil {
			if ad, aerr := s.app.BookDetail(ctx, bookID); aerr == nil {
				return ad, nil
			}
		}
		if err == nil {
			return detail, nil
		}
		return nil, err
	}
	src, ok := s.sourceStore.Get(sourceID)
	if !ok {
		return nil, ErrNotFound
	}
	return s.sourceClient.BookDetail(ctx, src, bookID)
}

// Directory returns a book's chapter list, serving from the 24h TTL disk cache
// unless refresh is true.
func (s *Service) Directory(ctx context.Context, sourceID, bookID string, refresh bool) (*Directory, error) {
	srcID := normalizeSourceID(sourceID)
	if !refresh {
		if cached, ok, err := s.cache.GetDirectory(srcID, bookID); err != nil {
			return nil, err
		} else if ok {
			// Pre-app-channel web snapshots mark free chapters locked behind the
			// QR wall; refetch them once instead of waiting out the TTL.
			if !(srcID == BuiltinSourceID && s.app != nil && cached.SourceName == SourceWeb) {
				return cached, nil
			}
		}
	}
	var (
		dir *Directory
		err error
	)
	if srcID == BuiltinSourceID {
		// The web TOC marks free chapters locked behind the app QR wall, which
		// poisons prefetch decisions in the reader; the app directory reflects
		// the anonymous reading truth.
		if s.app != nil {
			if adir, aerr := s.app.Directory(ctx, bookID); aerr == nil {
				dir = adir
			}
		}
		if dir == nil {
			dir, err = s.web.Directory(ctx, bookID)
		}
	} else {
		src, ok := s.sourceStore.Get(srcID)
		if !ok {
			return nil, ErrNotFound
		}
		dir, err = s.sourceClient.Directory(ctx, src, bookID)
	}
	if err != nil {
		return nil, err
	}
	_ = s.cache.PutDirectory(srcID, bookID, dir)
	return dir, nil
}

// Chapter retrieves sanitized chapter paragraphs using the chain:
// disk cache -> (if built-in & sidecar enabled) sidecar -> anonymous app
// channel -> Web SSR fallback. Locked previews are not written to disk cache
// so signing in or enabling a sidecar takes effect immediately.
func (s *Service) Chapter(ctx context.Context, sourceID, bookID, itemID string, refresh bool) (*ChapterContent, error) {
	srcID := normalizeSourceID(sourceID)
	if srcID == BuiltinSourceID {
		if err := ValidateStrictID(itemID); err != nil {
			return nil, err
		}
		if bookID != "" {
			if err := ValidateStrictID(bookID); err != nil {
				return nil, err
			}
		}
	}

	if !refresh && bookID != "" {
		if cached, ok, err := s.cache.GetChapter(srcID, bookID, itemID); err != nil {
			return nil, err
		} else if ok {
			return cached, nil
		}
	}

	var (
		ch  *ChapterContent
		err error
	)
	if srcID == BuiltinSourceID {
		if sc := s.getSidecar(); sc != nil && sc.Enabled() {
			if sch, serr := sc.FetchChapter(ctx, bookID, itemID); serr == nil && sch != nil {
				ch = sch
			}
		}
		if ch == nil {
			ch, err = s.chapterBuiltin(ctx, bookID, itemID)
		}
	} else {
		src, ok := s.sourceStore.Get(srcID)
		if !ok {
			return nil, ErrNotFound
		}
		ch, err = s.sourceClient.Chapter(ctx, src, bookID, itemID)
	}
	if err != nil {
		return nil, err
	}

	cacheBookID := firstNonEmpty(bookID, ch.BookID)
	if cacheBookID != "" && !ch.Locked && len(ch.Paragraphs) > 0 {
		_ = s.cache.PutChapter(srcID, cacheBookID, itemID, ch)
	}
	return ch, nil
}

// chapterBuiltin reads a built-in chapter. The anonymous app channel is tried
// first because the web pages lock free chapters behind an app-QR wall; the
// web channel (with the user's login cookies) is the fallback for failures and
// for paid chapters the anonymous device cannot read.
func (s *Service) chapterBuiltin(ctx context.Context, bookID, itemID string) (*ChapterContent, error) {
	if s.app == nil {
		return s.web.Chapter(ctx, bookID, itemID)
	}
	ch, appErr := s.app.Chapter(ctx, bookID, itemID)
	if appErr == nil && !ch.Locked {
		return ch, nil
	}
	webCh, webErr := s.web.Chapter(ctx, bookID, itemID)
	if webErr == nil {
		return webCh, nil
	}
	if appErr != nil {
		return nil, errors.Join(appErr, webErr)
	}
	// app 读出但锁定、web 失败：把 app 的试读/锁定结果给上层展示。
	return ch, nil
}

// FetchFontTTF returns unpacked SFNT (TTF/OTF) bytes for an unmapped font,
// checking the disk font cache first by fontID.
func (s *Service) FetchFontTTF(ctx context.Context, fontID, fontURL string) ([]byte, error) {
	fontID = strings.ToLower(strings.TrimSpace(fontID))
	if fontID != "" {
		if err := ValidateStrictID(fontID); err != nil {
			return nil, err
		}
		if raw, ok, err := s.cache.GetFont(fontID, "ttf"); err == nil && ok {
			return raw, nil
		}
	}
	ttf, err := s.web.FetchFontTTF(ctx, fontURL)
	if err != nil {
		return nil, err
	}
	if fontID != "" {
		_ = s.cache.PutFont(fontID, "ttf", ttf)
	}
	return ttf, nil
}

// SearchCachedBook performs a case-insensitive substring search across all
// locally cached chapters of a book.
func (s *Service) SearchCachedBook(sourceID, bookID, query string, maxHits int) ([]CachedSearchHit, error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil, nil
	}
	if maxHits <= 0 {
		maxHits = 100
	}
	chapters, err := s.cache.ListCachedChapters(sourceID, bookID)
	if err != nil {
		return nil, err
	}
	var hits []CachedSearchHit
	for _, ch := range chapters {
		order := ch.Order
		if order == 0 {
			order = ch.RealOrder
		}
		for idx, para := range ch.Paragraphs {
			lower := strings.ToLower(para)
			pos := strings.Index(lower, needle)
			if pos < 0 {
				continue
			}
			hits = append(hits, CachedSearchHit{
				BookID:         ch.BookID,
				ItemID:         ch.ItemID,
				ChapterTitle:   ch.Title,
				Order:          order,
				ParagraphIndex: idx,
				Snippet:        makeSearchSnippet(para, needle, 40),
			})
			if len(hits) >= maxHits {
				return hits, nil
			}
		}
	}
	return hits, nil
}

func makeSearchSnippet(text, lowerNeedle string, radius int) string {
	runes := []rune(text)
	lowerRunes := []rune(strings.ToLower(text))
	needleRunes := []rune(lowerNeedle)
	matchIdx := -1
	for i := 0; i+len(needleRunes) <= len(lowerRunes); i++ {
		matched := true
		for j := range needleRunes {
			if lowerRunes[i+j] != needleRunes[j] {
				matched = false
				break
			}
		}
		if matched {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 {
		if len(runes) <= radius*2 {
			return text
		}
		return string(runes[:radius*2]) + "…"
	}
	start := matchIdx - radius
	end := matchIdx + len(needleRunes) + radius
	prefix, suffix := "", ""
	if start < 0 {
		start = 0
	} else if start > 0 {
		prefix = "…"
	}
	if end > len(runes) {
		end = len(runes)
	} else if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix
}

// --- Shelf, Progress & Bookmarks ---

func (s *Service) AddToShelf(item ShelfItem) (ShelfItem, error) {
	return s.store.AddToShelf(item)
}

func (s *Service) RemoveFromShelf(sourceID, bookID string) error {
	return s.store.RemoveFromShelf(sourceID, bookID)
}

func (s *Service) SetProgress(item ShelfItem) (ShelfItem, error) {
	return s.store.SetProgress(item)
}

func (s *Service) GetShelfItem(sourceID, bookID string) (ShelfItem, bool) {
	return s.store.GetShelfItem(sourceID, bookID)
}

func (s *Service) ListShelf() []ShelfItem {
	return s.store.ListShelf()
}

func (s *Service) ListRecent(limit int) []ShelfItem {
	return s.store.ListRecent(limit)
}

func (s *Service) AddBookmark(bm Bookmark) (Bookmark, error) {
	return s.store.AddBookmark(bm)
}

func (s *Service) DeleteBookmark(id string) error {
	return s.store.DeleteBookmark(id)
}

func (s *Service) ListBookmarks(sourceID, bookID string) []Bookmark {
	return s.store.ListBookmarks(sourceID, bookID)
}

func (s *Service) ExportShelfJSON() ([]byte, error) {
	return s.store.ExportJSON()
}

func (s *Service) ImportShelfJSON(data []byte) (importedItems, importedBookmarks int, err error) {
	return s.store.ImportJSON(data)
}

func (s *Service) FetchCloudShelf(ctx context.Context) ([]ShelfItem, error) {
	items, _, err := s.web.fetchCloudShelf(ctx)
	return items, err
}

func (s *Service) SyncCloudShelf(ctx context.Context) (CloudShelfSyncResult, error) {
	return s.syncCloudShelf(ctx)
}

func (s *Service) AddCloudShelf(ctx context.Context, bookID string) error {
	return s.web.addCloudShelf(ctx, bookID)
}

func (s *Service) RemoveCloudShelf(ctx context.Context, bookID string) error {
	return s.web.removeCloudShelf(ctx, bookID)
}

// --- Web Session Auth ---

func (s *Service) AuthStatus() AuthStatus {
	return s.auth.Status()
}

func (s *Service) SetAuthCookieString(raw string) (AuthStatus, error) {
	return s.auth.SetCookieString(raw)
}

func (s *Service) SetAuthCookies(cookies map[string]string) (AuthStatus, error) {
	return s.auth.SetCookies(cookies)
}

func (s *Service) ClearAuth() error {
	return s.auth.Clear()
}

func (s *Service) MarkAuthExpired() error {
	return s.auth.MarkExpired()
}

func (s *Service) VerifyWebSession(ctx context.Context) (AuthStatus, error) {
	return s.auth.VerifyWebSession(ctx)
}

// --- External HTTP Sidecar ---

func (s *Service) SidecarConfig() SidecarConfig {
	return s.getSidecar().Config()
}

func (s *Service) SetSidecarConfig(cfg SidecarConfig) error {
	next, err := NewSidecarClient(cfg, s.now)
	if err != nil {
		return err
	}
	s.sidecarMu.Lock()
	prev := s.sidecar
	s.sidecar = next
	s.sidecarMu.Unlock()
	if prev != nil {
		prev.CloseIdleConnections()
	}
	return nil
}

func (s *Service) TestSidecar(ctx context.Context) SidecarStatus {
	return s.getSidecar().Health(ctx)
}

// --- Custom Book Sources ---

func (s *Service) ListSources() []BookSource {
	return s.sourceStore.List()
}

func (s *Service) GetSource(id string) (BookSource, bool) {
	return s.sourceStore.Get(id)
}

func (s *Service) SaveSource(src BookSource) error {
	return s.sourceStore.Upsert(src)
}

func (s *Service) DeleteSource(id string) error {
	return s.sourceStore.Delete(id)
}

func (s *Service) SetSourceEnabled(id string, enabled bool) error {
	return s.sourceStore.SetEnabled(id, enabled)
}

func (s *Service) ExportSourcesJSON() ([]byte, error) {
	return s.sourceStore.ExportJSON()
}

func (s *Service) ImportSourcesJSON(data []byte) (int, error) {
	return s.sourceStore.ImportJSON(data)
}

func (s *Service) FetchSourceJSON(ctx context.Context, rawURL string) ([]byte, error) {
	return s.sourceClient.FetchSourceJSON(ctx, rawURL)
}

func (s *Service) ImportSourcesFromURL(ctx context.Context, rawURL string) (int, error) {
	data, err := s.FetchSourceJSON(ctx, rawURL)
	if err != nil {
		return 0, err
	}
	return s.sourceStore.ImportJSON(data)
}

// --- Cache ---

func (s *Service) CacheStats() CacheStats {
	return s.cache.Stats()
}

func (s *Service) ClearCache() error {
	return s.cache.Clear()
}

func (s *Service) SetCacheLimitMB(mb int) error {
	limitBytes, err := cacheLimitMBToBytes(mb)
	if err != nil {
		return err
	}
	return s.cache.SetLimitBytes(limitBytes)
}
