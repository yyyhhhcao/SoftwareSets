// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

const (
	fqStatusBarHeight      = 30
	fqProgressDebounce     = 1500 * time.Millisecond
	fqBookmarkExcerptRunes = 60
	fqCachedSearchMaxHits  = 100
	fqFontStep             = 1
	fqLineHeightStepPct    = 5
	fqPageWidthStep        = 40
	fqMinPageStepPx        = 120
)

var (
	fqIconTOC = strokeIcon(`<path d="M4 6h16"/><path d="M4 12h12"/><path d="M4 18h16"/>`)
	fqIconBM  = strokeIcon(`<path d="m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z"/>`)
	fqIconBMF = strokeIcon(`<path d="m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z" fill="currentColor"/>`)
	fqIconAa  = strokeIcon(`<path d="M3 18 7.5 6 12 18"/><path d="M4.8 14h5.4"/><path d="M15 12.5c.6-1 1.7-1.5 3-1.5 1.9 0 3 1 3 2.8V18"/><path d="M21 15.2c-.8-.4-1.8-.6-2.8-.6-1.8 0-3 .7-3 1.8s1.1 1.7 2.5 1.7c1.6 0 2.7-.8 3.3-2"/>`)
	fqIconLoc = strokeIcon(`<circle cx="12" cy="12" r="7"/><circle cx="12" cy="12" r="2"/><path d="M12 2v3"/><path d="M12 19v3"/><path d="M2 12h3"/><path d="M19 12h3"/>`)
	fqIconMin = strokeIcon(`<path d="M5 12h14"/>`)

	fqRegisteredFontsMu sync.Mutex
	fqRegisteredFonts   = map[string]bool{}
)

// fqReaderThemeMeta defines the 5 paper theme swatches shown inside the reader's
// typography popover. Values match normalizeFQPaperTheme in fq_state.go.
var fqReaderThemeSwatches = []struct {
	value  string
	label  string
	swatch ui.Color
	ink    ui.Color
}{
	{"follow", "跟随", ui.Hex("#E8ECF4"), ui.Hex("#1E2430")},
	{"paper", "素纸", ui.Hex("#FAF8F4"), ui.Hex("#24211E")},
	{"sepia", "羊皮", ui.Hex("#F3E9D2"), ui.Hex("#3B2E1E")},
	{"green", "护眼", ui.Hex("#E3EDCD"), ui.Hex("#203020")},
	{"night", "夜间", ui.Hex("#15171A"), ui.Hex("#C8CDD3")},
}

// fqReaderPalette holds reader-local colors so paper themes never mutate the
// global lightPal / darkPal / pal palettes.
type fqReaderPalette struct {
	dark     bool
	bg       ui.Color
	chrome   ui.Color
	popover  ui.Color
	text     ui.Color
	strong   ui.Color
	muted    ui.Color
	faint    ui.Color
	hairline ui.Color
	hover    ui.Color
	press    ui.Color
	accent   ui.Color
	matchBg  ui.Color
	activeBg ui.Color
	activeFg ui.Color
	shadow   ui.Color
	scrim    ui.Color
}

func fqReaderPaletteFor(theme string, base palette) fqReaderPalette {
	accent := base.accent
	if accent == (ui.Color{}) {
		accent = fanqieAccent
	}
	switch normalizeFQPaperTheme(theme) {
	case "paper":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#FAF8F4"),
			chrome:   ui.Hex("#F2EFE9"),
			popover:  ui.Hex("#FCFBF8"),
			text:     ui.Hex("#24211E"),
			strong:   ui.Hex("#161412"),
			muted:    ui.Hex("#6E6860"),
			faint:    ui.Hex("#968F86"),
			hairline: ui.RGBA(36, 33, 30, 0.09),
			hover:    ui.RGBA(36, 33, 30, 0.055),
			press:    ui.RGBA(36, 33, 30, 0.11),
			accent:   accent,
			matchBg:  ui.RGBA(245, 190, 50, 0.36),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(28, 24, 18, 0.16),
			scrim:    ui.RGBA(20, 18, 15, 0.24),
		}
	case "sepia":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#F3E9D2"),
			chrome:   ui.Hex("#EAE0C6"),
			popover:  ui.Hex("#F7EFE0"),
			text:     ui.Hex("#3B2E1E"),
			strong:   ui.Hex("#271D11"),
			muted:    ui.Hex("#78654E"),
			faint:    ui.Hex("#9B8870"),
			hairline: ui.RGBA(59, 46, 30, 0.11),
			hover:    ui.RGBA(59, 46, 30, 0.06),
			press:    ui.RGBA(59, 46, 30, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(230, 168, 35, 0.38),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(42, 30, 16, 0.18),
			scrim:    ui.RGBA(30, 22, 12, 0.26),
		}
	case "green":
		return fqReaderPalette{
			dark:     false,
			bg:       ui.Hex("#E3EDCD"),
			chrome:   ui.Hex("#D7E4BE"),
			popover:  ui.Hex("#EBF2DB"),
			text:     ui.Hex("#203020"),
			strong:   ui.Hex("#132013"),
			muted:    ui.Hex("#556855"),
			faint:    ui.Hex("#768B76"),
			hairline: ui.RGBA(32, 48, 32, 0.11),
			hover:    ui.RGBA(32, 48, 32, 0.06),
			press:    ui.RGBA(32, 48, 32, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(238, 194, 48, 0.40),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(18, 32, 18, 0.16),
			scrim:    ui.RGBA(15, 25, 15, 0.24),
		}
	case "night":
		return fqReaderPalette{
			dark:     true,
			bg:       ui.Hex("#15171A"),
			chrome:   ui.Hex("#1D2024"),
			popover:  ui.Hex("#23272D"),
			text:     ui.Hex("#C8CDD3"),
			strong:   ui.Hex("#E6E9EE"),
			muted:    ui.Hex("#7A828C"),
			faint:    ui.Hex("#565E68"),
			hairline: ui.RGBA(255, 255, 255, 0.08),
			hover:    ui.RGBA(255, 255, 255, 0.065),
			press:    ui.RGBA(255, 255, 255, 0.12),
			accent:   accent,
			matchBg:  ui.RGBA(245, 190, 60, 0.28),
			activeBg: accent,
			activeFg: white,
			shadow:   ui.RGBA(0, 0, 0, 0.48),
			scrim:    ui.RGBA(0, 0, 0, 0.48),
		}
	default: // "follow"
		scrim := ui.RGBA(15, 20, 30, 0.24)
		matchBg := ui.RGBA(245, 190, 50, 0.34)
		shadow := ui.RGBA(15, 20, 30, 0.16)
		if base.dark {
			scrim = ui.RGBA(0, 0, 0, 0.46)
			matchBg = ui.RGBA(245, 190, 60, 0.28)
			shadow = ui.RGBA(0, 0, 0, 0.45)
		}
		chrome := base.raised
		if chrome == (ui.Color{}) {
			chrome = base.bg
		}
		popover := base.popover
		if popover == (ui.Color{}) {
			popover = chrome
		}
		return fqReaderPalette{
			dark:     base.dark,
			bg:       base.bg,
			chrome:   chrome,
			popover:  popover,
			text:     base.text,
			strong:   base.strong,
			muted:    base.muted,
			faint:    base.faint,
			hairline: base.hairline,
			hover:    base.hover,
			press:    base.press,
			accent:   accent,
			matchBg:  matchBg,
			activeBg: accent,
			activeFg: white,
			shadow:   shadow,
			scrim:    scrim,
		}
	}
}

// rawRichText builds a ui.RichText directly without tl(), preserving external
// novel prose verbatim in English UI. Allowlisted in i18n_audit_test.go.
func rawRichText(c *ui.Context, spans ...ui.Span) ui.Element {
	return ui.RichText(c, spans...)
}

type fqByteSpan struct {
	start int
	end   int
}

type fqSearchMatch struct {
	paraIdx int
	start   int
	end     int
}

type fqMatchRange struct {
	lo int
	hi int // exclusive into matches
}

// fqReaderState holds active chapter-reader state inside fqApp.
type fqReaderState struct {
	sourceID string
	bookID   string
	itemID   string
	order    int
	chapter  *fq.ChapterContent
	loading  bool
	err      string
	gen      int

	// Prepared chapter cache (computed once per loaded chapter)
	preparedItemID   string
	preparedParaLen  int
	trimmedParas     []string
	chapterWordCount int

	// Scroll & paged layout state
	scroll       ui.ScrollState
	prevScrollY  float32
	paraY        []float32
	paraMeasured bool
	layoutDone   bool
	viewportH    float32
	pageIdx      int
	totalPages   int
	pageStep     float32
	pageSnap     bool
	lastPageMode string
	lastWinW     float32
	lastWinH     float32

	// Typography local option (default false => indent CJK paragraphs with 2em)
	noIndent bool

	// Progress restore & debounced checkpointing
	pendingPara         int
	pendingRestoreRatio float64
	pendingJumpCenter   bool
	pendingMeasureTries int
	lastObservedY       float32
	lastMoveAt          time.Time
	dirtyProgress       bool
	lastSavedPara       int
	lastSavedRatio      float64

	// Slide-over TOC drawer (mirrors detailFor or auto-loads via svc.Directory)
	tocOpen      bool
	toc          *fqDetailState
	maxReadOrder int

	// Typography popover
	typoOpen bool

	// In-chapter & cached-book search bar
	searchOpen         bool
	searchBookMode     bool
	searchQuery        string
	searchBox          ui.Handle
	searchFocusPending bool
	matchQuery         string
	matchItemID        string
	matches            []fqSearchMatch
	paraMatchRange     []fqMatchRange
	matchIdx           int
	bookHitsQuery      string
	bookHitsBookKey    string
	bookHits           []fq.CachedSearchHit
	bookHitsErr        string
	bookHitsScroll     ui.ScrollState

	// Bookmarks drawer & quick-toggle index
	bookmarksOpen   bool
	bookmarks       []fq.Bookmark
	bookmarkedParas map[int]string // paragraphIndex -> bookmark ID for current itemID
	bmNote          string
	bmNoteBox       ui.Handle
	bmScroll        ui.ScrollState

	// Dynamic unmapped WOFF->TTF font fallback
	fontFamily    string
	fontLoadingID string
	fontLoaded    bool
	fontErr       string

	// Prefetch de-duplication ("sourceID:itemID" -> true)
	prefetched map[string]bool
}

// fqOpenChapter opens itemID of (sourceID, bookID) in the chapter reader.
func (a *app) fqOpenChapter(sourceID, bookID, itemID string, order int) {
	a.fqOpenChapterAt(sourceID, bookID, itemID, order, -1, false, false)
}

func (a *app) fqOpenChapterAt(sourceID, bookID, itemID string, order, targetPara int, centerTarget, refresh bool) {
	f := a.ensureFQ()
	if f == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	srcID := fqNormSource(sourceID)
	bookID = strings.TrimSpace(bookID)
	itemID = strings.TrimSpace(itemID)

	rd := &f.reader
	sameBook := rd.sourceID == srcID && rd.bookID == bookID && bookID != ""
	sameChapter := sameBook && rd.itemID == itemID

	// Flush progress of the outgoing chapter before replacing reader state.
	if rd.chapter != nil && rd.itemID != "" && !sameChapter {
		a.fqReaderCheckpoint()
	}
	if !sameChapter {
		a.fqTTSOnChapterChanging(srcID, bookID, itemID)
	}

	var refreshPara int
	var refreshRatio float64
	if refresh && sameChapter && rd.chapter != nil {
		refreshPara = rd.currentParagraphIndex()
		refreshRatio = rd.currentScrollRatio()
	}

	if top := f.top(); top == nil || top.kind != fqPageReader {
		f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	}

	rd.gen++
	gen := rd.gen
	rd.sourceID = srcID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = order
	rd.chapter = nil
	rd.err = ""
	rd.preparedItemID = ""
	rd.preparedParaLen = 0
	rd.trimmedParas = rd.trimmedParas[:0]
	rd.chapterWordCount = 0

	rd.scroll = ui.ScrollState{}
	rd.prevScrollY = 0
	rd.paraY = rd.paraY[:0]
	rd.paraMeasured = false
	rd.layoutDone = false
	rd.pageIdx = 0
	rd.totalPages = 1
	rd.pageSnap = false
	rd.dirtyProgress = false
	rd.lastObservedY = 0
	rd.lastMoveAt = time.Time{}

	rd.fontFamily = ""
	rd.fontLoadingID = ""
	rd.fontLoaded = false
	rd.fontErr = ""

	rd.matches = nil
	rd.paraMatchRange = nil
	rd.matchQuery = ""
	rd.matchItemID = ""
	rd.matchIdx = 0

	if !sameBook {
		rd.toc = newFQDetailState(fq.BookSummary{SourceID: srcID, BookID: bookID})
		if d := f.detailFor(srcID, bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
			rd.toc.applyVolumes(d.volumes, d.chapters)
		}
		rd.maxReadOrder = 0
		rd.bookmarks = nil
		rd.bookmarkedParas = nil
		rd.bmNote = ""
		rd.bookHits = nil
		rd.bookHitsQuery = ""
		rd.bookHitsBookKey = ""
		rd.bookHitsErr = ""
		rd.prefetched = map[string]bool{}
	} else {
		if rd.toc == nil {
			rd.toc = newFQDetailState(fq.BookSummary{SourceID: srcID, BookID: bookID})
		}
		if len(rd.toc.chapters) == 0 {
			if d := f.detailFor(srcID, bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
				rd.toc.applyVolumes(d.volumes, d.chapters)
			}
		}
	}
	if order > rd.maxReadOrder {
		rd.maxReadOrder = order
	}

	// Capture restore target BEFORE loading/recording progress so reopening the
	// same chapter never resets its saved ParagraphIndex / ScrollOffset to 0.
	rd.pendingPara = -1
	rd.pendingRestoreRatio = -1
	rd.pendingJumpCenter = centerTarget
	rd.pendingMeasureTries = 0
	switch {
	case targetPara >= 0:
		rd.pendingPara = targetPara
	case refresh && sameChapter && (refreshPara > 0 || refreshRatio > 0):
		rd.pendingPara = refreshPara
		rd.pendingRestoreRatio = fqClampRatio(refreshRatio)
	case bookID != "":
		if saved, ok := f.shelfLookup(srcID, bookID); ok {
			if saved.LastOrder > rd.maxReadOrder {
				rd.maxReadOrder = saved.LastOrder
			}
			if saved.LastItemID == itemID && (saved.ParagraphIndex > 0 || saved.ScrollOffset > 0) {
				rd.pendingPara = max(0, saved.ParagraphIndex)
				rd.pendingRestoreRatio = fqClampRatio(saved.ScrollOffset)
			}
		}
	}

	if f.svc == nil {
		rd.loading = false
		rd.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	rd.reloadBookmarks(f.svc)
	rd.loading = true
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		ch, err := svc.Chapter(ctx, srcID, bookID, itemID, refresh)
		a.post(func() {
			if a.fq != f || f.reader.gen != gen {
				return
			}
			rd := &f.reader
			rd.loading = false
			if err != nil {
				rd.err = err.Error()
				a.fqTTSOnChapterLoadError()
				return
			}
			rd.chapter = ch
			rd.scroll = ui.ScrollState{}
			rd.prevScrollY = 0
			rd.layoutDone = false
			if rd.bookID == "" && ch.BookID != "" {
				rd.bookID = ch.BookID
				if rd.toc != nil && rd.toc.bookID == "" {
					rd.toc.bookID = ch.BookID
				}
				rd.reloadBookmarks(svc)
			}
			rd.prepareChapter(ch)
			effOrder := order
			if effOrder <= 0 {
				effOrder = fqChapterOrder(ch.Order, ch.RealOrder, 0)
			}
			if effOrder <= 0 {
				effOrder = fqLookupChapterOrder(f, rd, itemID)
			}
			rd.order = effOrder
			if effOrder > rd.maxReadOrder {
				rd.maxReadOrder = effOrder
			}

			initPara := 0
			initRatio := 0.0
			if rd.pendingPara >= 0 {
				initPara = min(rd.pendingPara, max(0, len(ch.Paragraphs)-1))
			}
			if rd.pendingRestoreRatio > 0 {
				initRatio = fqClampRatio(rd.pendingRestoreRatio)
			}
			if a.fqRecordHistoryEnabled() && rd.bookID != "" {
				a.fqRecordReadProgress(srcID, rd.bookID, itemID, ch.Title, effOrder, initPara, initRatio)
			}
			rd.lastSavedPara = initPara
			rd.lastSavedRatio = initRatio
			rd.dirtyProgress = false

			if f.svc != nil {
				f.cacheStats = f.svc.CacheStats()
			}
			if ch.FontUnmapped && ch.RawFontURL != "" {
				a.fqReaderLoadFont(f, gen, ch.FontID, ch.RawFontURL)
			}
			if rd.searchOpen && !rd.searchBookMode && strings.TrimSpace(rd.searchQuery) != "" {
				rd.ensureChapterMatches()
				if rd.pendingPara >= 0 {
					for i, m := range rd.matches {
						if m.paraIdx == rd.pendingPara {
							rd.matchIdx = i
							break
						}
					}
				}
			}
			if rd.tocOpen && (rd.toc == nil || len(rd.toc.chapters) == 0) {
				a.fqReaderEnsureTOC(false)
			}
			a.fqReaderPrefetchNext(f, ch)
			a.fqTTSOnChapterLoaded(f, rd)
		})
	}()
}

func (rd *fqReaderState) prepareChapter(ch *fq.ChapterContent) {
	if ch == nil {
		rd.preparedItemID = ""
		rd.preparedParaLen = 0
		rd.trimmedParas = rd.trimmedParas[:0]
		rd.chapterWordCount = 0
		return
	}
	n := len(ch.Paragraphs)
	if cap(rd.trimmedParas) < n {
		rd.trimmedParas = make([]string, n)
	} else {
		rd.trimmedParas = rd.trimmedParas[:n]
	}
	words := 0
	for i, raw := range ch.Paragraphs {
		t := strings.TrimSpace(raw)
		rd.trimmedParas[i] = t
		for _, r := range t {
			if !unicode.IsSpace(r) {
				words++
			}
		}
	}
	if cap(rd.paraY) < n {
		rd.paraY = make([]float32, n)
	} else {
		rd.paraY = rd.paraY[:n]
	}
	for i := range rd.paraY {
		rd.paraY[i] = -1
	}
	rd.paraMeasured = false
	rd.chapterWordCount = words
	rd.preparedItemID = ch.ItemID
	rd.preparedParaLen = n
}

func (a *app) fqReaderEnsureTOC(refresh bool) {
	f := a.fq
	if f == nil || f.svc == nil {
		return
	}
	rd := &f.reader
	if rd.bookID == "" {
		return
	}
	if rd.toc == nil || rd.toc.sourceID != rd.sourceID || rd.toc.bookID != rd.bookID {
		rd.toc = newFQDetailState(fq.BookSummary{SourceID: rd.sourceID, BookID: rd.bookID})
	}
	toc := rd.toc
	if !refresh && len(toc.chapters) == 0 {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
			toc.applyVolumes(d.volumes, d.chapters)
			return
		}
	}
	if toc.dirLoading && !refresh {
		return
	}
	toc.gen++
	gen := toc.gen
	toc.dirLoading = true
	toc.dirErr = ""
	srcID, bookID := toc.sourceID, toc.bookID
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		dir, err := svc.Directory(ctx, srcID, bookID, refresh)
		a.post(func() {
			if a.fq != f || f.reader.toc != toc || toc.gen != gen {
				return
			}
			toc.dirLoading = false
			if err != nil {
				toc.dirErr = err.Error()
				return
			}
			toc.dir = dir
			toc.applyVolumes(dir.Volumes, dir.Chapters)
			if f.reader.order <= 0 {
				if ord := fqLookupChapterOrder(f, &f.reader, f.reader.itemID); ord > 0 {
					f.reader.order = ord
					if ord > f.reader.maxReadOrder {
						f.reader.maxReadOrder = ord
					}
				}
			}
			if f.svc != nil {
				f.cacheStats = f.svc.CacheStats()
			}
		})
	}()
}

func (a *app) fqReaderLoadFont(f *fqApp, gen int, fontID, rawURL string) {
	if f == nil || f.svc == nil || strings.TrimSpace(rawURL) == "" {
		return
	}
	rd := &f.reader
	cleanID := strings.ToLower(strings.TrimSpace(fontID))
	family := "fq-fallback"
	if cleanID != "" {
		family = "fq-" + cleanID
	}
	fqRegisteredFontsMu.Lock()
	already := fqRegisteredFonts[family]
	fqRegisteredFontsMu.Unlock()
	if already {
		rd.fontFamily = family
		rd.fontLoaded = true
		rd.fontLoadingID = ""
		rd.fontErr = ""
		return
	}
	if rd.fontLoadingID == family {
		return
	}
	rd.fontLoadingID = family
	rd.fontLoaded = false
	rd.fontErr = ""
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		ttf, err := svc.FetchFontTTF(ctx, cleanID, rawURL)
		a.post(func() {
			if a.fq != f || f.reader.gen != gen {
				return
			}
			f.reader.fontLoadingID = ""
			if err != nil {
				f.reader.fontErr = err.Error()
				return
			}
			if len(ttf) == 0 {
				f.reader.fontErr = "empty font"
				return
			}
			fqRegisteredFontsMu.Lock()
			reg := fqRegisteredFonts[family]
			if !reg {
				if rerr := ui.RegisterFont(ttf, family); rerr != nil {
					fqRegisteredFontsMu.Unlock()
					f.reader.fontErr = rerr.Error()
					return
				}
				fqRegisteredFonts[family] = true
			}
			fqRegisteredFontsMu.Unlock()
			f.reader.fontFamily = family
			f.reader.fontLoaded = true
			f.reader.fontErr = ""
		})
	}()
}

func (a *app) fqReaderPrefetchNext(f *fqApp, ch *fq.ChapterContent) {
	if f == nil || f.svc == nil || ch == nil || ch.Locked {
		return
	}
	rd := &f.reader
	nb := fqReaderNeighbors(f, rd)
	if nb.nextID == "" {
		return
	}
	srcID := fqNormSource(rd.sourceID)
	bookID := fqFirstNonEmpty(rd.bookID, ch.BookID)
	if bookID == "" {
		return
	}
	sidecarEnabled := strings.TrimSpace(f.svc.SidecarConfig().BaseURL) != ""
	// NEVER prefetch a chapter known to be locked on built-in Fanqie web without a sidecar.
	if srcID == fq.BuiltinSourceID && nb.nextKnownLocked && !sidecarEnabled {
		return
	}
	if rd.prefetched == nil {
		rd.prefetched = map[string]bool{}
	}
	key := fqBookKey(srcID, nb.nextID)
	if rd.prefetched[key] {
		return
	}
	rd.prefetched[key] = true
	svc := f.svc
	nextID := nb.nextID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		_, _ = svc.Chapter(ctx, srcID, bookID, nextID, false)
	}()
}

type fqNeighborInfo struct {
	prevID          string
	prevTitle       string
	prevOrder       int
	nextID          string
	nextTitle       string
	nextOrder       int
	nextKnownLocked bool
	totalChapters   int
}

func fqReaderActiveTOC(f *fqApp, rd *fqReaderState) *fqDetailState {
	if rd == nil {
		return nil
	}
	if rd.toc != nil && rd.toc.sourceID == rd.sourceID && rd.toc.bookID == rd.bookID {
		if len(rd.toc.chapters) == 0 && f != nil {
			if d := f.detailFor(rd.sourceID, rd.bookID); d != nil && (len(d.volumes) > 0 || len(d.chapters) > 0) {
				rd.toc.applyVolumes(d.volumes, d.chapters)
			}
		}
		return rd.toc
	}
	if f != nil {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil {
			return d
		}
	}
	return nil
}

func fqLookupChapterOrder(f *fqApp, rd *fqReaderState, itemID string) int {
	if itemID == "" {
		return 0
	}
	if toc := fqReaderActiveTOC(f, rd); toc != nil {
		for i, c := range toc.chapters {
			if c.ItemID == itemID {
				return fqChapterOrder(c.Order, c.RealOrder, i+1)
			}
		}
	}
	return 0
}

func fqReaderNeighbors(f *fqApp, rd *fqReaderState) fqNeighborInfo {
	var out fqNeighborInfo
	if f != nil {
		out.prevID, out.prevOrder, out.nextID, out.nextOrder = f.fqNeighborChapters(rd.sourceID, rd.bookID, rd.itemID, rd.chapter)
	} else if rd.chapter != nil {
		out.prevID = strings.TrimSpace(rd.chapter.PrevItemID)
		out.nextID = strings.TrimSpace(rd.chapter.NextItemID)
	}
	toc := fqReaderActiveTOC(f, rd)
	if toc != nil && len(toc.chapters) > 0 {
		out.totalChapters = len(toc.chapters)
		for i, c := range toc.chapters {
			if c.ItemID == rd.itemID {
				if i > 0 {
					prev := toc.chapters[i-1]
					if out.prevID == "" || out.prevID == prev.ItemID {
						out.prevID = prev.ItemID
						out.prevTitle = prev.Title
						out.prevOrder = fqChapterOrder(prev.Order, prev.RealOrder, i)
					}
				}
				if i+1 < len(toc.chapters) {
					next := toc.chapters[i+1]
					if out.nextID == "" || out.nextID == next.ItemID {
						out.nextID = next.ItemID
						out.nextTitle = next.Title
						out.nextOrder = fqChapterOrder(next.Order, next.RealOrder, i+2)
						out.nextKnownLocked = next.Locked || next.NeedPay > 0
					}
				}
			}
			if out.prevID != "" && out.prevTitle == "" && c.ItemID == out.prevID {
				out.prevTitle = c.Title
				if out.prevOrder <= 0 {
					out.prevOrder = fqChapterOrder(c.Order, c.RealOrder, i+1)
				}
			}
			if out.nextID != "" && c.ItemID == out.nextID {
				if out.nextTitle == "" {
					out.nextTitle = c.Title
				}
				if out.nextOrder <= 0 {
					out.nextOrder = fqChapterOrder(c.Order, c.RealOrder, i+1)
				}
				if c.Locked || c.NeedPay > 0 {
					out.nextKnownLocked = true
				}
			}
		}
	}
	if out.totalChapters == 0 && f != nil {
		if d := f.detailFor(rd.sourceID, rd.bookID); d != nil {
			out.totalChapters = d.chapterTotal()
		}
		if out.totalChapters == 0 && rd.bookID != "" {
			if si, ok := f.shelfLookup(rd.sourceID, rd.bookID); ok {
				out.totalChapters = si.ChapterTotal
			}
		}
	}
	return out
}

// --- Scroll / paged / paragraph position helpers ---

func fqClampRatio(r float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0
	}
	if r >= 1 {
		return 1
	}
	return r
}

func fqReaderPageStep(viewportH, fontSize, lineH float32) float32 {
	linePx := fontSize * lineH
	return max(float32(fqMinPageStepPx), viewportH-linePx*1.5)
}

func fqReaderTotalPages(maxY, step float32) int {
	if maxY <= 0.5 || step <= 0 {
		return 1
	}
	return int(math.Ceil(float64(maxY)/float64(step))) + 1
}

func (rd *fqReaderState) currentScrollRatio() float64 {
	if rd.scroll.MaxY <= 0.5 {
		return 0
	}
	return fqClampRatio(float64(rd.scroll.Y) / float64(rd.scroll.MaxY))
}

func (rd *fqReaderState) currentParagraphIndex() int {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return 0
	}
	n := len(rd.chapter.Paragraphs)
	if rd.paraMeasured && len(rd.paraY) == n {
		probe := rd.scroll.Y + 24
		best := -1
		for i, y := range rd.paraY {
			if y < 0 {
				continue
			}
			if y <= probe {
				best = i
			} else if best >= 0 {
				break
			}
		}
		if best >= 0 {
			return best
		}
	}
	if rd.scroll.MaxY <= 0.5 {
		return 0
	}
	idx := int(math.Round(rd.currentScrollRatio() * float64(n-1)))
	return max(0, min(n-1, idx))
}

func (rd *fqReaderState) jumpToParagraph(paraIdx int, center, paged bool) {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return
	}
	paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	if rd.paraMeasured && paraIdx < len(rd.paraY) && rd.paraY[paraIdx] >= 0 && rd.scroll.MaxY > 0 {
		targetY := rd.paraY[paraIdx] - 20
		if center && rd.viewportH > 0 {
			targetY = rd.paraY[paraIdx] - rd.viewportH*0.36
		}
		targetY = max(float32(0), min(rd.scroll.MaxY, targetY))
		if paged && rd.pageStep > 0 {
			rd.pageIdx = max(0, min(max(1, rd.totalPages)-1, int(targetY/rd.pageStep)))
			rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
			rd.pageSnap = true
		} else {
			rd.scroll.Y = targetY
		}
		rd.pendingPara = -1
		rd.pendingRestoreRatio = -1
		return
	}
	rd.pendingPara = paraIdx
	rd.pendingRestoreRatio = -1
	rd.pendingJumpCenter = center
}

func (a *app) fqReaderStepPage(delta int) {
	f := a.fq
	if f == nil || f.reader.chapter == nil {
		return
	}
	rd := &f.reader
	nb := fqReaderNeighbors(f, rd)
	total := max(1, rd.totalPages)
	next := rd.pageIdx + delta
	if next < 0 {
		if nb.prevID != "" {
			a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
		} else {
			rd.pageIdx = 0
			rd.scroll.Y = 0
			rd.pageSnap = true
		}
		return
	}
	if next >= total {
		if nb.nextID != "" {
			a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
		} else {
			rd.pageIdx = total - 1
			rd.scroll.Y = rd.scroll.MaxY
			rd.pageSnap = true
		}
		return
	}
	rd.pageIdx = next
	if rd.pageStep > 0 {
		rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
	}
	rd.pageSnap = true
}

func (a *app) fqReaderSetPageMode(mode string) {
	mode = normalizeFQPageMode(mode)
	if a.fqPageModeValue() == mode {
		return
	}
	a.fqPageMode = mode
	if a.fq == nil {
		return
	}
	rd := &a.fq.reader
	if mode == "paged" && rd.pageStep > 0 {
		total := fqReaderTotalPages(rd.scroll.MaxY, rd.pageStep)
		rd.totalPages = total
		rd.pageIdx = max(0, min(total-1, int(math.Round(float64(rd.scroll.Y)/float64(rd.pageStep)))))
		rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
		rd.pageSnap = true
	}
	rd.lastPageMode = mode
}

// --- Search helpers ---

func fqFindMatches(text, query string) []fqByteSpan {
	q := strings.TrimSpace(query)
	if q == "" || text == "" {
		return nil
	}
	needle := []rune(strings.ToLower(q))
	nLen := len(needle)
	if nLen == 0 {
		return nil
	}
	type rpos struct {
		lo    rune
		start int
		end   int
	}
	buf := make([]rpos, 0, utf8.RuneCountInString(text))
	for i, r := range text {
		buf = append(buf, rpos{lo: unicode.ToLower(r), start: i, end: i + utf8.RuneLen(r)})
	}
	if len(buf) < nLen {
		return nil
	}
	var out []fqByteSpan
	for i := 0; i <= len(buf)-nLen; {
		matched := true
		for j := range nLen {
			if buf[i+j].lo != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, fqByteSpan{start: buf[i].start, end: buf[i+nLen-1].end})
			i += nLen
		} else {
			i++
		}
	}
	return out
}

func (rd *fqReaderState) ensureChapterMatches() {
	q := strings.TrimSpace(rd.searchQuery)
	itemID := ""
	if rd.chapter != nil {
		itemID = rd.chapter.ItemID
	}
	if rd.matchQuery == q && rd.matchItemID == itemID {
		return
	}
	rd.matchQuery = q
	rd.matchItemID = itemID
	rd.matches = rd.matches[:0]
	rd.matchIdx = 0
	if rd.chapter == nil || rd.chapter.FontUnmapped || q == "" {
		rd.paraMatchRange = nil
		return
	}
	if rd.preparedItemID != rd.chapter.ItemID || rd.preparedParaLen != len(rd.chapter.Paragraphs) {
		rd.prepareChapter(rd.chapter)
	}
	n := len(rd.trimmedParas)
	if cap(rd.paraMatchRange) < n {
		rd.paraMatchRange = make([]fqMatchRange, n)
	} else {
		rd.paraMatchRange = rd.paraMatchRange[:n]
	}
	for i, p := range rd.trimmedParas {
		lo := len(rd.matches)
		if p != "" {
			for _, sp := range fqFindMatches(p, q) {
				rd.matches = append(rd.matches, fqSearchMatch{paraIdx: i, start: sp.start, end: sp.end})
			}
		}
		rd.paraMatchRange[i] = fqMatchRange{lo: lo, hi: len(rd.matches)}
	}
}

func (rd *fqReaderState) stepMatch(delta int, paged bool) {
	rd.ensureChapterMatches()
	n := len(rd.matches)
	if n == 0 {
		return
	}
	rd.matchIdx = (rd.matchIdx + delta%n + n) % n
	rd.jumpToParagraph(rd.matches[rd.matchIdx].paraIdx, true, paged)
}

func (rd *fqReaderState) ensureCachedBookHits(svc *fq.Service) {
	q := strings.TrimSpace(rd.searchQuery)
	bk := fqBookKey(rd.sourceID, rd.bookID)
	if rd.bookHitsQuery == q && rd.bookHitsBookKey == bk {
		return
	}
	rd.bookHitsQuery = q
	rd.bookHitsBookKey = bk
	rd.bookHits = nil
	rd.bookHitsErr = ""
	rd.bookHitsScroll = ui.ScrollState{}
	if svc == nil || rd.bookID == "" || q == "" {
		return
	}
	hits, err := svc.SearchCachedBook(rd.sourceID, rd.bookID, q, fqCachedSearchMaxHits)
	if err != nil {
		rd.bookHitsErr = err.Error()
		return
	}
	rd.bookHits = hits
}

func (a *app) fqReaderJumpCachedHit(hit fq.CachedSearchHit) {
	f := a.fq
	if f == nil || hit.ItemID == "" {
		return
	}
	rd := &f.reader
	paged := a.fqPageModeValue() == "paged"
	rd.searchBookMode = false
	if hit.ItemID == rd.itemID && rd.chapter != nil {
		rd.ensureChapterMatches()
		for i, m := range rd.matches {
			if m.paraIdx == hit.ParagraphIndex {
				rd.matchIdx = i
				break
			}
		}
		rd.jumpToParagraph(hit.ParagraphIndex, true, paged)
		return
	}
	a.fqOpenChapterAt(rd.sourceID, rd.bookID, hit.ItemID, hit.Order, hit.ParagraphIndex, true, false)
}

// --- Bookmark helpers ---

func fqTrimExcerpt(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if maxRunes <= 0 || s == "" {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func (rd *fqReaderState) reloadBookmarks(svc *fq.Service) {
	if svc == nil || rd.bookID == "" {
		rd.bookmarks = nil
		rd.bookmarkedParas = nil
		return
	}
	rd.bookmarks = svc.ListBookmarks(rd.sourceID, rd.bookID)
	if rd.bookmarkedParas == nil {
		rd.bookmarkedParas = map[int]string{}
	} else {
		clear(rd.bookmarkedParas)
	}
	for _, bm := range rd.bookmarks {
		if bm.ItemID == rd.itemID {
			if _, exists := rd.bookmarkedParas[bm.ParagraphIndex]; !exists {
				rd.bookmarkedParas[bm.ParagraphIndex] = bm.ID
			}
		}
	}
}

func (rd *fqReaderState) paragraphExcerpt(paraIdx int) string {
	if rd.chapter == nil || len(rd.chapter.Paragraphs) == 0 {
		return ""
	}
	paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	if paraIdx < len(rd.trimmedParas) && rd.trimmedParas[paraIdx] != "" {
		return fqTrimExcerpt(rd.trimmedParas[paraIdx], fqBookmarkExcerptRunes)
	}
	return fqTrimExcerpt(rd.chapter.Paragraphs[paraIdx], fqBookmarkExcerptRunes)
}

func (a *app) fqReaderAddBookmark(paraIdx int, note string) bool {
	f := a.fq
	if f == nil || f.svc == nil || f.reader.chapter == nil || f.reader.bookID == "" {
		return false
	}
	rd := &f.reader
	if len(rd.chapter.Paragraphs) > 0 {
		paraIdx = max(0, min(len(rd.chapter.Paragraphs)-1, paraIdx))
	} else {
		paraIdx = 0
	}
	bm := fq.Bookmark{
		SourceID:       rd.sourceID,
		BookID:         rd.bookID,
		ItemID:         rd.itemID,
		ChapterTitle:   rd.chapter.Title,
		ParagraphIndex: paraIdx,
		Snippet:        fqFirstNonEmpty(rd.paragraphExcerpt(paraIdx), rd.chapter.Title),
		Note:           strings.TrimSpace(note),
	}
	if _, err := f.svc.AddBookmark(bm); err != nil {
		a.toast = "添加书签失败：" + err.Error()
		return false
	}
	rd.reloadBookmarks(f.svc)
	a.toast = "已添加书签"
	return true
}

func (a *app) fqReaderDeleteBookmark(id string) bool {
	f := a.fq
	if f == nil || f.svc == nil || id == "" {
		return false
	}
	if err := f.svc.DeleteBookmark(id); err != nil {
		a.toast = "删除书签失败：" + err.Error()
		return false
	}
	f.reader.reloadBookmarks(f.svc)
	a.toast = "已移除书签"
	return true
}

func (a *app) fqReaderToggleQuickBookmark() {
	f := a.fq
	if f == nil || f.svc == nil || f.reader.chapter == nil || f.reader.bookID == "" {
		return
	}
	rd := &f.reader
	cur := rd.currentParagraphIndex()
	if id, ok := rd.bookmarkedParas[cur]; ok && id != "" {
		a.fqReaderDeleteBookmark(id)
		return
	}
	a.fqReaderAddBookmark(cur, "")
}

func (a *app) fqReaderJumpBookmark(bm fq.Bookmark) {
	f := a.fq
	if f == nil || bm.ItemID == "" {
		return
	}
	rd := &f.reader
	rd.bookmarksOpen = false
	rd.bmNoteBox.CancelFocus()
	paged := a.fqPageModeValue() == "paged"
	if bm.ItemID == rd.itemID && rd.chapter != nil {
		rd.jumpToParagraph(bm.ParagraphIndex, false, paged)
		return
	}
	ord := fqLookupChapterOrder(f, rd, bm.ItemID)
	a.fqOpenChapterAt(rd.sourceID, rd.bookID, bm.ItemID, ord, bm.ParagraphIndex, false, false)
}

func (a *app) fqReaderOpenTOC() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.tocOpen = !rd.tocOpen
	if rd.tocOpen {
		rd.typoOpen = false
		rd.bookmarksOpen = false
		if toc := fqReaderActiveTOC(f, rd); toc == nil || len(toc.chapters) == 0 {
			a.fqReaderEnsureTOC(false)
		} else {
			rd.locateCurrentInTOC(toc)
		}
	}
}

func (rd *fqReaderState) locateCurrentInTOC(toc *fqDetailState) {
	if toc == nil || rd.itemID == "" || len(toc.volumes) == 0 {
		return
	}
	// Expand volume containing current chapter if collapsed.
	for vi, v := range toc.volumes {
		for _, ch := range v.Chapters {
			if ch.ItemID == rd.itemID {
				if toc.collapsed[vi] {
					toc.collapsed[vi] = false
					toc.rebuildTOCRows()
				}
				break
			}
		}
	}
	for i, r := range toc.tocRows {
		if !r.isVolume && r.chapter.ItemID == rd.itemID {
			toc.tocList.ScrollTo(i, ui.Center)
			return
		}
	}
}

func (a *app) fqReaderOpenBookmarks() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.bookmarksOpen = !rd.bookmarksOpen
	if rd.bookmarksOpen {
		rd.tocOpen = false
		rd.typoOpen = false
		rd.reloadBookmarks(f.svc)
	} else {
		rd.bmNoteBox.CancelFocus()
	}
}

func (a *app) fqReaderOpenTypo() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.typoOpen = !rd.typoOpen
	if rd.typoOpen {
		rd.tocOpen = false
		rd.bookmarksOpen = false
	}
}

func (a *app) fqReaderOpenSearch() {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	rd.searchOpen = true
	rd.searchFocusPending = true
	rd.typoOpen = false
}

func fqNeedsIndent(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(trimmed)
	if unicode.IsSpace(r) {
		return false
	}
	if unicode.Is(unicode.Han, r) || (r >= 0xE000 && r <= 0xF8FF) {
		return true
	}
	switch r {
	case '“', '‘', '「', '『', '（', '《', '〈', '【', '〔', '—', '…':
		return true
	}
	return false
}

func fqSourceBadge(f *fqApp, rd *fqReaderState, ch *fq.ChapterContent) (label string, raw bool) {
	if ch == nil {
		return "", false
	}
	if ch.Cached || ch.SourceName == fq.SourceCache {
		return "缓存", false
	}
	if ch.SourceName == fq.SourceSidecar {
		return "Sidecar", true
	}
	if fqNormSource(rd.sourceID) != fq.BuiltinSourceID {
		return f.sourceLabel(rd.sourceID), true
	}
	if ch.SourceName == fq.SourceApp {
		if ch.Locked {
			return "试读", false
		}
		return "番茄正文", false
	}
	if ch.Locked {
		return "网页试读", false
	}
	return "网页正文", false
}

func (a *app) fqReaderModalBlocked() bool {
	return a.settingsOpen || a.brandMenuOpen || a.fqModalOpen() || a.hubUI.open
}

// --- Main Reader View ---

// fqReaderView renders the active chapter inside a full-canvas pane respecting
// a.fqRoom(c): the main pane's beside a side video, or the side pane's (#341).
func (a *app) fqReaderView(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	winW, winH := a.fqRoom(c)
	beside := a.fqBeside()
	rp := fqReaderPaletteFor(a.fqPaperThemeValue(), pal)

	fontSize := float32(a.fqFontSizeValue())
	lineH := a.fqLineHeightFloat()
	pageMode := a.fqPageModeValue()
	paged := pageMode == "paged"
	pageW := min(float32(a.fqPageWidthValue()), max(280, winW-48))
	sidePad := max(20, (winW-pageW)/2)
	// Beside, the side pane's own bars hold the window's corners.
	leftInset := onOff(beside, float32(12), brandBarLeft())
	rightInset := float32(16)
	if !a.splitHorizontal() && !beside {
		rightInset += windowTitleBarRight(c)
	}

	if rd.chapter != nil && (rd.preparedItemID != rd.chapter.ItemID || rd.preparedParaLen != len(rd.chapter.Paragraphs)) {
		rd.prepareChapter(rd.chapter)
	}

	// Capture committed viewport height from previous frame via ScrollState's Handle.
	prevViewportH := max(float32(120), winH-topBarHeight-fqStatusBarHeight)
	scrollLaidOut := false
	if sb := rd.scroll.Bounds(c); sb.H > 40 {
		prevViewportH = sb.H
		scrollLaidOut = true
	}
	rd.viewportH = prevViewportH
	rd.pageStep = fqReaderPageStep(prevViewportH, fontSize, lineH)
	rd.totalPages = fqReaderTotalPages(rd.scroll.MaxY, rd.pageStep)

	// Detect page-mode changes initiated from Settings dialog.
	if rd.lastPageMode != "" && rd.lastPageMode != pageMode && paged {
		rd.pageIdx = max(0, min(rd.totalPages-1, int(math.Round(float64(rd.scroll.Y)/float64(rd.pageStep)))))
		rd.pageSnap = true
	}
	rd.lastPageMode = pageMode

	// Detect window resize so paged mode clamps cleanly to the new layout bounds.
	resized := rd.lastWinW > 0 && rd.lastWinH > 0 && (math.Abs(float64(winW-rd.lastWinW)) > 0.5 || math.Abs(float64(winH-rd.lastWinH)) > 0.5)
	rd.lastWinW, rd.lastWinH = winW, winH

	// Apply pending progress restoration or explicit paragraph jump once laid out.
	// Guard on scrollLaidOut (ScrollState Handle has committed Bounds().H > 0) so
	// a same-frame rebuild pass before layout runs cannot clear pendingPara early.
	if rd.chapter != nil && (rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0) {
		switch {
		case scrollLaidOut && rd.scroll.MaxY > 0.5 && rd.pendingRestoreRatio < 0 && rd.pendingPara > 0 && !rd.paraMeasured && rd.pendingMeasureTries < 2:
			// Wait one layout pass so paragraph Bounds() populate exact paraY.
			rd.pendingMeasureTries++
			c.AnimationFrame()
		case scrollLaidOut && rd.scroll.MaxY > 0.5:
			var targetY float32
			if rd.pendingRestoreRatio > 0 {
				targetY = float32(rd.pendingRestoreRatio) * rd.scroll.MaxY
			} else if rd.pendingPara >= 0 && rd.paraMeasured && rd.pendingPara < len(rd.paraY) && rd.paraY[rd.pendingPara] >= 0 {
				targetY = rd.paraY[rd.pendingPara] - 20
				if rd.pendingJumpCenter {
					targetY = rd.paraY[rd.pendingPara] - rd.viewportH*0.36
				}
			} else if rd.pendingPara > 0 && len(rd.chapter.Paragraphs) > 1 {
				frac := float32(rd.pendingPara) / float32(len(rd.chapter.Paragraphs)-1)
				targetY = frac * rd.scroll.MaxY
			}
			targetY = max(float32(0), min(rd.scroll.MaxY, targetY))
			if paged {
				rd.pageIdx = max(0, min(rd.totalPages-1, int(targetY/rd.pageStep)))
				rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
			} else {
				rd.scroll.Y = targetY
			}
			rd.lastObservedY = rd.scroll.Y
			rd.dirtyProgress = false
			rd.pendingPara = -1
			rd.pendingRestoreRatio = -1
			rd.pendingJumpCenter = false
			rd.pendingMeasureTries = 0
		case scrollLaidOut && rd.layoutDone:
			// Entire chapter genuinely fits in one viewport; nothing further to scroll.
			rd.pendingPara = -1
			rd.pendingRestoreRatio = -1
			rd.pendingJumpCenter = false
			rd.pendingMeasureTries = 0
		default:
			c.AnimationFrame()
		}
	}

	// Keep paged index clamped and synced with scroll.Y.
	if paged {
		if rd.pageIdx >= rd.totalPages {
			rd.pageIdx = rd.totalPages - 1
			rd.pageSnap = true
		}
		if rd.pageIdx < 0 {
			rd.pageIdx = 0
			rd.pageSnap = true
		}
		if rd.pageSnap {
			rd.scroll.Y = min(rd.scroll.MaxY, float32(rd.pageIdx)*rd.pageStep)
			rd.pageSnap = false
		} else if rd.scroll.MaxY > 0.5 && math.Abs(float64(rd.scroll.Y-rd.prevScrollY)) > 1 {
			// User scrolled via wheel/trackpad; update displayed page index.
			rd.pageIdx = max(0, min(rd.totalPages-1, int(math.Round(float64(rd.scroll.Y)/float64(rd.pageStep)))))
		}
	}

	if resized && paged {
		c.AnimationFrame()
	}

	// Keyboard shortcuts when global modals are closed and the reader owns the
	// window (main pane, or zoomed split side pane). Skip in unzoomed split
	// side pane so reader shortcuts never steal keys from the main pane.
	// Use OnWindowShortcut because fqReaderView renders inside fqView's Box
	// subtree while focus may sit elsewhere or nowhere.
	nb := fqReaderNeighbors(f, rd)
	if !a.fqReaderModalBlocked() && (!a.fqBeside() || a.split.zoomed) {
		inputActive := f.inputFocused(c) || c.FocusTakesText()
		for _, k := range a.bound(actFQFind).combos {
			if !inputActive || k.mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
				c.OnWindowShortcut(k.mods, k.key, func() {
					a.fqReaderOpenSearch()
				})
			}
		}
		bindFQ := func(id keyActionID, noRepeat bool, fn func()) {
			for _, k := range a.bound(id).combos {
				c.OnWindowShortcut(k.mods, k.key, func() {
					if !noRepeat || !c.ShortcutRepeated() {
						fn()
					}
				})
			}
		}
		if !inputActive && !rd.bookmarksOpen {
			bindFQ(actFQTOC, true, func() { a.fqReaderOpenTOC() })
		}
		drawerBlocking := rd.tocOpen || rd.bookmarksOpen
		if !inputActive && !drawerBlocking && rd.chapter != nil {
			prevChapter := func() {
				if nb.prevID != "" {
					a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
				}
			}
			nextChapter := func() {
				if nb.nextID != "" {
					a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
				}
			}
			if paged {
				if !a.fqShortcutBound(keyCombo{0, ui.KeyLeft}) {
					c.OnWindowShortcut(0, ui.KeyLeft, func() { a.fqReaderStepPage(-1) })
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeyRight}) {
					c.OnWindowShortcut(0, ui.KeyRight, func() { a.fqReaderStepPage(1) })
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeySpace}) {
					c.OnWindowShortcut(0, ui.KeySpace, func() { a.fqReaderStepPage(1) })
				}
				bindFQ(actFQPrevPage, false, func() { a.fqReaderStepPage(-1) })
				bindFQ(actFQNextPage, false, func() { a.fqReaderStepPage(1) })
			} else {
				if !a.fqShortcutBound(keyCombo{0, ui.KeyLeft}) {
					c.OnWindowShortcut(0, ui.KeyLeft, prevChapter)
				}
				if !a.fqShortcutBound(keyCombo{0, ui.KeyRight}) {
					c.OnWindowShortcut(0, ui.KeyRight, nextChapter)
				}
				bindFQ(actFQPrevPage, false, func() {
					rd.scroll.Y = max(float32(0), rd.scroll.Y-rd.pageStep)
				})
				bindFQ(actFQNextPage, false, func() {
					rd.scroll.Y = min(rd.scroll.MaxY, rd.scroll.Y+rd.pageStep)
				})
			}
			bindFQ(actFQPrevChapter, true, prevChapter)
			bindFQ(actFQNextChapter, true, nextChapter)
			bindFQ(actFQBookmark, true, func() { a.fqReaderToggleQuickBookmark() })
			bindFQ(actFQTTSToggle, true, func() { a.fqTTSToggle() })
		}
	}

	// Track scroll position for debounced progress checkpointing.
	if rd.chapter != nil && rd.pendingPara < 0 && rd.pendingRestoreRatio < 0 {
		now := c.Now()
		if now.IsZero() {
			now = time.Now()
		}
		if math.Abs(float64(rd.scroll.Y-rd.lastObservedY)) > 1 {
			rd.lastObservedY = rd.scroll.Y
			rd.lastMoveAt = now
			rd.dirtyProgress = true
		}
		if rd.dirtyProgress {
			elapsed := now.Sub(rd.lastMoveAt)
			if elapsed >= fqProgressDebounce {
				a.fqReaderCheckpoint()
			} else {
				c.After(fqProgressDebounce - elapsed)
			}
		}
	}

	// Keep search match caches current when search bar is visible.
	if rd.searchOpen {
		if rd.searchBookMode {
			rd.ensureCachedBookHits(f.svc)
		} else {
			rd.ensureChapterMatches()
		}
	}

	ui.Box(c.Key("fq-reader-root")).Fill().Background(rp.bg).Children(func() {
		ui.Column(c.Key("fq-reader-frame")).Fill().Children(func() {
			a.fqReaderTopBar(c, f, rd, rp, winW, leftInset, rightInset)
			ui.Box(c).Height(1).Background(rp.hairline)

			// Main chapter body region.
			ui.Box(c.Key("fq-reader-stage")).Grow(1).MinHeight(0).Clip().Children(func() {
				switch {
				case rd.loading:
					ui.Column(c.Key("fq-reader-loading")).Fill().Center().Gap(8).Children(func() {
						ui.Text(c, tl("正在加载章节…")).FontSize(13.5).TextColor(rp.muted)
					})
				case rd.err != "":
					ui.Column(c.Key("fq-reader-err")).Fill().Center().Gap(10).Padding(24).Children(func() {
						a.fqReaderErrorCard(c, rp, rd.err, func() {
							a.fqOpenChapterAt(rd.sourceID, rd.bookID, rd.itemID, rd.order, -1, false, true)
						})
					})
				case rd.chapter == nil:
					ui.Column(c.Key("fq-reader-empty")).Fill().Center().Children(func() {
						ui.Text(c, tl("暂无章节内容")).FontSize(13.5).TextColor(rp.muted)
					})
				default:
					a.fqReaderBody(c, f, rd, rp, nb, sidePad, fontSize, lineH, paged)
					if paged {
						a.fqReaderPageEdgeZones(c, rd, rp, nb, sidePad)
					}
				}
				a.fqTTSFloatingBar(c, f, rd, rp, nb, winW)
			})

			ui.Box(c).Height(1).Background(rp.hairline)
			a.fqReaderStatusStrip(c, f, rd, rp, nb, paged, leftInset)
		})

		// Overlays (scrims + drawers + popovers + search bar)
		if rd.tocOpen {
			a.fqReaderTOCDrawer(c, f, rd, rp, winW)
		}
		if rd.bookmarksOpen {
			a.fqReaderBookmarksDrawer(c, f, rd, rp, winW)
		}
		if rd.typoOpen {
			a.fqReaderTypoPopover(c, rd, rp, rightInset)
		}
		if rd.searchOpen {
			a.fqReaderSearchBar(c, f, rd, rp, winW, winH, rightInset, paged)
		}
	})
}

func (a *app) fqReaderTopBar(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW, leftInset, rightInset float32) {
	compact := winW < 780
	showBook := winW >= 680 && rd.chapter != nil && strings.TrimSpace(rd.chapter.BookName) != ""
	curPara := rd.currentParagraphIndex()
	_, isBookmarked := rd.bookmarkedParas[curPara]

	ui.Row(c.Key("fq-reader-bar")).Height(topBarHeight).Padding(0, rightInset, 0, leftInset).Gap(6).
		AlignItems(ui.Center).Background(rp.chrome).DragWindow().Children(func() {
		back := fqReaderIconBtn(c.Key("fq-reader-back"), rp, iconBack, 17, false, "返回")
		if back.Clicked() {
			a.fqPop()
		}

		// Chapter title + book name
		ui.Row(c.Key("fq-reader-title-wrap")).Gap(8).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			if rd.chapter != nil && strings.TrimSpace(rd.chapter.Title) != "" {
				rawText(c, rd.chapter.Title).FontSize(14).FontWeight(600).TextColor(rp.strong).
					SingleLine().Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, tl("阅读")).FontSize(14).FontWeight(600).TextColor(rp.strong).SingleLine()
			}
			if showBook {
				ui.Text(c, "·").FontSize(12).TextColor(rp.faint).SingleLine().Shrink(0)
				rawText(c, rd.chapter.BookName).FontSize(12).TextColor(rp.muted).
					SingleLine().MaxWidth(180).Shrink(1).MinWidth(0)
			}
		})

		// Action pills: 听书, 目录, 查找, 快速书签, 书签, 排版
		a.fqTTSBarButton(c, f, rd, rp, compact)
		if fqReaderBarBtn(c.Key("fq-rd-btn-toc"), rp, fqIconTOC, "目录", rd.tocOpen, compact).Clicked() {
			a.fqReaderOpenTOC()
		}
		if fqReaderBarBtn(c.Key("fq-rd-btn-search"), rp, iconSearch, "查找", rd.searchOpen, compact).Clicked() {
			if rd.searchOpen {
				rd.searchOpen = false
				rd.searchBox.CancelFocus()
			} else {
				a.fqReaderOpenSearch()
			}
		}
		if rd.chapter != nil && rd.bookID != "" {
			qLabel := onOff(isBookmarked, "移除书签", "快速书签")
			qIcon := onOff(isBookmarked, fqIconBMF, fqIconBM)
			if fqReaderIconBtn(c.Key("fq-rd-btn-qbm"), rp, qIcon, 14.5, isBookmarked, qLabel).Clicked() {
				a.fqReaderToggleQuickBookmark()
			}
		}
		if fqReaderBarBtn(c.Key("fq-rd-btn-bm"), rp, fqIconBM, "书签", rd.bookmarksOpen, compact).Clicked() {
			a.fqReaderOpenBookmarks()
		}
		if fqReaderBarBtn(c.Key("fq-rd-btn-typo"), rp, fqIconAa, "排版", rd.typoOpen, compact).Clicked() {
			a.fqReaderOpenTypo()
		}
	})
}

func (a *app) fqReaderBody(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, sidePad, fontSize, lineH float32, paged bool) {
	ch := rd.chapter
	prevScrollY := rd.prevScrollY

	sc := ui.Scroll(c.Key("fq-reader-scroll:"+ch.ItemID)).Fill().TrackScroll(&rd.scroll).
		AlignItems(ui.Stretch).Padding(0, sidePad, 0, sidePad)
	if paged {
		sc.Scrollbars(false)
	}
	var prevScrollTop float32
	hasScrollTop := false
	if sb := sc.Bounds(); sb.H > 0 {
		prevScrollTop = sb.Y
		hasScrollTop = true
	}

	selColor := rp.accent.Alpha(0.28)
	highlightActive := rd.searchOpen && !rd.searchBookMode && len(rd.matches) > 0 && len(rd.paraMatchRange) == len(rd.trimmedParas)
	ttsPara, ttsHighlighted := a.fqTTSHighlightPara(f, rd)
	ttsBarOpen := a.fqTTSActiveForReader(f, rd)
	customFont := rd.fontFamily
	selectable := !ch.FontUnmapped
	indentOn := !rd.noIndent
	paraGap := fontSize * 0.72
	measuredAny := false

	sc.Children(func() {
		// Editorial chapter header
		ui.Column(c.Key("fq-rd-hdr")).Padding(36, 0, 24, 0).Gap(10).Children(func() {
			if rd.order > 0 {
				var eyebrow string
				if nb.totalChapters > 0 {
					eyebrow = fmt.Sprintf("第 %d / %d 章", rd.order, nb.totalChapters)
				} else {
					eyebrow = fmt.Sprintf("第 %d 章", rd.order)
				}
				ui.Text(c, tl(eyebrow)).FontSize(11.5).FontWeight(600).TextColor(rp.accent).SingleLine()
			}
			if strings.TrimSpace(ch.Title) != "" {
				t := rawText(c, ch.Title).FontSize(fontSize + 7).FontWeight(700).TextColor(rp.strong).LineHeight(1.32)
				if selectable {
					t.Selectable().SelectionColor(selColor)
				}
			}
			if ch.BookName != "" || ch.Author != "" || rd.chapterWordCount > 0 {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					hasPrev := false
					if ch.BookName != "" {
						rawText(c, ch.BookName).FontSize(12).TextColor(rp.muted).SingleLine()
						hasPrev = true
					}
					if ch.Author != "" {
						if hasPrev {
							ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
						}
						rawText(c, ch.Author).FontSize(12).TextColor(rp.muted).SingleLine()
						hasPrev = true
					}
					if rd.chapterWordCount > 0 {
						if hasPrev {
							ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
						}
						ui.Text(c, tl(fmt.Sprintf("%d 字", rd.chapterWordCount))).FontSize(12).TextColor(rp.faint).SingleLine()
					}
				})
			}
			ui.Box(c).Width(42).Height(2).Radius(1).Margin(6, 0, 0, 0).Background(rp.accent.Alpha(0.45))
		})

		// Dynamic unmapped font fallback inline notice
		if ch.FontUnmapped {
			a.fqReaderFontBanner(c, f, rd, rp, ch)
		}

		// Chapter paragraphs
		for i, p := range rd.trimmedParas {
			row := ui.Box(c.Key(i)).Padding(0, 0, paraGap, 0)
			if hasScrollTop {
				if pb := row.Bounds(); pb.H > 0 {
					rd.paraY[i] = pb.Y - prevScrollTop + prevScrollY
					measuredAny = true
				}
			}
			if p == "" {
				row.Height(fontSize * 0.5)
				continue
			}
			_, paraMarked := rd.bookmarkedParas[i]
			isTTSPara := ttsHighlighted && i == ttsPara
			renderPara := func() {
				if paraMarked && !isTTSPara {
					ui.Box(c).Absolute().Left(-12).Top(fontSize * 0.28).Width(3).Height(fontSize * 1.05).
						Radius(1.5).Background(rp.accent.Alpha(0.75))
				}
				indented := indentOn && fqNeedsIndent(p)
				if highlightActive {
					mr := rd.paraMatchRange[i]
					if mr.hi > mr.lo {
						spans := fqBuildHighlightSpans(p, rd.matches[mr.lo:mr.hi], mr.lo, rd.matchIdx, indented, rp)
						el := rawRichText(c, spans...).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text).Label(rawStr(p))
						if customFont != "" {
							el.Font(customFont)
						}
						if selectable {
							el.Selectable().SelectionColor(selColor)
						}
						return
					}
				}
				shown := p
				if indented {
					shown = "\u3000\u3000" + p
				}
				el := rawText(c, shown).FontSize(fontSize).LineHeight(lineH).TextColor(rp.text)
				if customFont != "" {
					el.Font(customFont)
				}
				if selectable {
					el.Selectable().SelectionColor(selColor)
				}
			}
			row.Children(func() {
				if isTTSPara {
					ui.Box(c.Key("fq-tts-active-para")).Padding(6, 10, 6, 12).Radius(6).
						Background(rp.accent.Alpha(onOff[float32](rp.dark, 0.16, 0.10))).Children(func() {
						ui.Box(c).Absolute().Left(0).Top(5).Bottom(5).Width(3).Radius(1.5).Background(rp.accent)
						renderPara()
					})
					return
				}
				renderPara()
			})
		}

		// Friendly locked-chapter card (never triggers toast error)
		if ch.Locked {
			a.fqReaderLockedCard(c, rd, rp, ch)
		}

		// Editorial end-of-chapter card
		a.fqReaderEndCard(c, rd, rp, nb, ch)
		if ttsBarOpen {
			ui.Box(c).Height(fqTTSBarBottomMargin)
		}
	})

	if measuredAny {
		rd.paraMeasured = true
	}
	rd.prevScrollY = rd.scroll.Y
	rd.layoutDone = true
}

func fqBuildHighlightSpans(p string, matches []fqSearchMatch, baseIdx, activeIdx int, indent bool, rp fqReaderPalette) []ui.Span {
	extra := 0
	if indent {
		extra = 1
	}
	spans := make([]ui.Span, 0, len(matches)*2+1+extra)
	if indent {
		spans = append(spans, ui.Span{Text: "\u3000\u3000"})
	}
	cursor := 0
	for j, m := range matches {
		if m.start < cursor || m.end > len(p) || m.start >= m.end {
			continue
		}
		if m.start > cursor {
			spans = append(spans, ui.Span{Text: p[cursor:m.start]})
		}
		isActive := baseIdx+j == activeIdx
		sp := ui.Span{
			Text:       p[m.start:m.end],
			Background: onOff(isActive, rp.activeBg, rp.matchBg),
			Radius:     3,
		}
		if isActive {
			sp.Color = rp.activeFg
		}
		spans = append(spans, sp)
		cursor = m.end
	}
	if cursor < len(p) {
		spans = append(spans, ui.Span{Text: p[cursor:]})
	}
	return spans
}

func (a *app) fqReaderFontBanner(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, ch *fq.ChapterContent) {
	msg := "检测到新字体（已自动加载字形显示），复制与书内查找暂不可用"
	switch {
	case rd.fontLoadingID != "":
		msg = "检测到新字体，正在加载字形显示…"
	case rd.fontErr != "":
		msg = "检测到新字体，字形加载失败"
	}
	ui.Row(c.Key("fq-rd-font-banner")).Margin(0, 0, 18, 0).Padding(9, 13).Gap(10).Radius(10).
		AlignItems(ui.Center).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
		ui.Icon(c, iconInfo).Size(14, 14).TextColor(rp.accent).Shrink(0)
		ui.Text(c, tl(msg)).FontSize(12).TextColor(rp.muted).LineHeight(1.4).Grow(1).Shrink(1).MinWidth(0)
		if rd.fontErr != "" && ch.RawFontURL != "" {
			if fqReaderSmallBtn(c.Key("fq-rd-font-retry"), rp, "重试", false).Clicked() {
				a.fqReaderLoadFont(f, rd.gen, ch.FontID, ch.RawFontURL)
			}
		}
	})
}

func (a *app) fqReaderLockedCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, ch *fq.ChapterContent) {
	isPaid := ch.LockReason == fq.LockReasonPaid || ch.PaidPublication || ch.PaidStory
	title := "试读结束"
	if len(rd.trimmedParas) == 0 {
		title = "受限章节"
	}
	body := "默认阅读通道暂不可用，当前已回退网页试读；可点击重新加载，或登录 SVIP 网页账号 / 配置外部解析"
	if isPaid {
		title = "付费章节"
		body = "当前为付费章节，仅支持阅读已授权内容"
	}

	ui.Column(c.Key("fq-rd-locked")).Margin(6, 0, 20, 0).AlignItems(ui.Stretch).Children(func() {
		if len(rd.trimmedParas) > 0 {
			ui.Box(c).Height(32).Margin(-32, 0, 0, 0).
				Gradient(rp.bg.Alpha(0), rp.bg, 180)
		}
		ui.Column(c).Padding(24, 24, 22, 24).Gap(12).Radius(14).AlignItems(ui.Center).
			Background(rp.chrome).Border(1, rp.accent.Alpha(0.28)).Children(func() {
			ui.Box(c).Size(40, 40).Radius(20).Center().Background(rp.accent.Alpha(0.12)).Children(func() {
				ui.Icon(c, fqIconLock).Size(18, 18).TextColor(rp.accent)
			})
			ui.Text(c, tl(title)).FontSize(15).FontWeight(700).TextColor(rp.strong)
			ui.Text(c, tl(body)).FontSize(13).LineHeight(1.55).TextColor(rp.muted).TextAlign(ui.Center).MaxWidth(440)
			ui.Row(c).Margin(4, 0, 0, 0).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
				if fqReaderPrimaryBtn(c.Key("fq-rd-lock-login"), rp, iconUser, "登录网页账号").Clicked() {
					a.fqOpenAuthDialog()
				}
				if !isPaid {
					if fqReaderOutlineBtn(c.Key("fq-rd-lock-src"), rp, iconLayers, "配置外部解析 / 书源").Clicked() {
						a.fqOpenSourcesDialog()
					}
				}
				if fqReaderOutlineBtn(c.Key("fq-rd-lock-reload"), rp, nil, "重新加载").Clicked() {
					a.fqOpenChapterAt(rd.sourceID, rd.bookID, rd.itemID, rd.order, -1, false, true)
				}
			})
		})
	})
}

func (a *app) fqReaderEndCard(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, ch *fq.ChapterContent) {
	ui.Column(c.Key("fq-rd-end")).Padding(28, 0, 56, 0).Gap(16).AlignItems(ui.Stretch).Children(func() {
		// Editorial "本章完" divider
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Height(1).Grow(1).Background(rp.hairline)
			ui.Box(c).Size(4, 4).Radius(2).Background(rp.accent.Alpha(0.55))
			ui.Text(c, tl("本章完")).FontSize(12).FontWeight(600).TextColor(rp.muted).SingleLine()
			ui.Box(c).Size(4, 4).Radius(2).Background(rp.accent.Alpha(0.55))
			ui.Box(c).Height(1).Grow(1).Background(rp.hairline)
		})

		if ch.BookName != "" || ch.Title != "" {
			ui.Row(c).Gap(6).Justify(ui.Center).AlignItems(ui.Center).Wrap().Children(func() {
				if ch.BookName != "" {
					rawText(c, ch.BookName).FontSize(11.5).TextColor(rp.faint).SingleLine()
				}
				if ch.BookName != "" && ch.Title != "" {
					ui.Text(c, "·").FontSize(11).TextColor(rp.faint).SingleLine()
				}
				if ch.Title != "" {
					rawText(c, ch.Title).FontSize(11.5).TextColor(rp.faint).SingleLine().MaxWidth(320)
				}
			})
		}

		// Large primary "下一章" button showing next chapter title if known
		if nb.nextID != "" {
			nextBtn := ui.ButtonBase(c.Key("fq-next-ch")).Column().Padding(13, 22).Gap(3).Radius(12).
				Center().FocusRing(false).Background(rp.accent).Label(tl("下一章"))
			if nextBtn.Hovered() {
				nextBtn.Opacity(0.92)
			}
			nextBtn.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("下一章")).FontSize(14.5).FontWeight(700).TextColor(white).SingleLine()
					ui.Icon(c, iconNext).Size(14, 14).TextColor(white)
				})
				if strings.TrimSpace(nb.nextTitle) != "" {
					rawText(c, nb.nextTitle).FontSize(12).TextColor(white.Alpha(0.86)).SingleLine().MaxWidth(420)
				}
			})
			if nextBtn.Clicked() {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.nextID, nb.nextOrder)
			}
		} else {
			ui.Box(c.Key("fq-next-ch-done")).Padding(12, 20).Radius(12).Center().
				Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				ui.Text(c, tl("已是最新章节")).FontSize(13).TextColor(rp.muted).SingleLine()
			})
		}

		// Secondary row: 上一章 / 返回目录
		ui.Row(c).Gap(10).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			prevBtn := ui.ButtonBase(c.Key("fq-prev-ch")).Row().Height(36).PaddingX(18).Gap(6).Radius(10).
				Center().FocusRing(false).Border(1, rp.hairline).Disabled(nb.prevID == "").Label(tl("上一章"))
			prevBtn.Background(onOff(prevBtn.Hovered() && nb.prevID != "", rp.hover, rp.chrome))
			prevBtn.Children(func() {
				ui.Icon(c, iconBack).Size(13.5, 13.5).TextColor(onOff(nb.prevID == "", rp.faint, rp.muted))
				ui.Text(c, tl("上一章")).FontSize(13).FontWeight(500).TextColor(onOff(nb.prevID == "", rp.faint, rp.text)).SingleLine()
			})
			if prevBtn.Clicked() && nb.prevID != "" {
				a.fqOpenChapter(rd.sourceID, rd.bookID, nb.prevID, nb.prevOrder)
			}

			tocBtn := ui.ButtonBase(c.Key("fq-toc-back")).Row().Height(36).PaddingX(18).Gap(6).Radius(10).
				Center().FocusRing(false).Border(1, rp.hairline).Label(tl("返回目录"))
			tocBtn.Background(onOff(tocBtn.Hovered(), rp.hover, rp.chrome))
			tocBtn.Children(func() {
				ui.Icon(c, fqIconTOC).Size(13.5, 13.5).TextColor(rp.muted)
				ui.Text(c, tl("返回目录")).FontSize(13).FontWeight(500).TextColor(rp.text).SingleLine()
			})
			if tocBtn.Clicked() {
				a.fqReaderOpenTOC()
			}
		})
	})
}

func (a *app) fqReaderPageEdgeZones(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, sidePad float32) {
	zoneW := max(float32(36), min(sidePad, 72))
	canPrev := rd.pageIdx > 0 || nb.prevID != ""
	canNext := rd.pageIdx+1 < max(1, rd.totalPages) || nb.nextID != ""

	if canPrev {
		left := ui.ButtonBase(c.Key("fq-rd-page-prev")).Absolute().Top(0).Bottom(0).Left(0).Width(zoneW).
			Center().FocusRing(false).Label(tl("上一页")).Tooltip(tl("上一页"))
		if left.Hovered() {
			left.Children(func() {
				ui.Box(c).Size(32, 48).Radius(16).Center().Background(rp.chrome.Alpha(0.88)).
					Border(1, rp.hairline).Children(func() {
					ui.Icon(c, iconBack).Size(15, 15).TextColor(rp.strong)
				})
			})
		}
		if left.Clicked() {
			a.fqReaderStepPage(-1)
		}
	}
	if canNext {
		right := ui.ButtonBase(c.Key("fq-rd-page-next")).Absolute().Top(0).Bottom(0).Right(0).Width(zoneW).
			Center().FocusRing(false).Label(tl("下一页")).Tooltip(tl("下一页"))
		if right.Hovered() {
			right.Children(func() {
				ui.Box(c).Size(32, 48).Radius(16).Center().Background(rp.chrome.Alpha(0.88)).
					Border(1, rp.hairline).Children(func() {
					ui.Icon(c, iconNext).Size(15, 15).TextColor(rp.strong)
				})
			})
		}
		if right.Clicked() {
			a.fqReaderStepPage(1)
		}
	}
}

func (a *app) fqReaderStatusStrip(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, nb fqNeighborInfo, paged bool, leftInset float32) {
	ratio := rd.currentScrollRatio()
	var leftProgress string
	pct := int(math.Round(ratio * 100))
	if nb.totalChapters > 0 && rd.order > 0 {
		bookRatio := (float64(rd.order-1) + ratio) / float64(nb.totalChapters)
		pct = max(0, min(100, int(math.Round(bookRatio*100))))
		leftProgress = fmt.Sprintf("第 %d / %d 章", rd.order, nb.totalChapters)
	} else if rd.order > 0 {
		leftProgress = fmt.Sprintf("第 %d 章", rd.order)
	}

	ui.Row(c.Key("fq-reader-status")).Height(fqStatusBarHeight).Padding(0, 18, 0, max(18, leftInset*0.25)).
		Gap(12).AlignItems(ui.Center).Background(rp.chrome).Children(func() {
		// Left: chapter progress + percent
		ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if leftProgress != "" {
				ui.Text(c, tl(leftProgress)).FontSize(11).TextColor(rp.muted).SingleLine()
				ui.Text(c, "·").FontSize(10).TextColor(rp.faint).SingleLine()
			}
			ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(11).TextColor(rp.faint).SingleLine()
		})

		// Center: page indicator in paged mode
		ui.Row(c).Justify(ui.Center).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if rd.chapter != nil {
				if paged {
					total := max(1, rd.totalPages)
					cur := max(1, min(total, rd.pageIdx+1))
					ui.Text(c, tl(fmt.Sprintf("第 %d / %d 页", cur, total))).FontSize(11).FontWeight(500).TextColor(rp.muted).SingleLine()
				} else if rd.chapterWordCount > 0 {
					ui.Text(c, tl(fmt.Sprintf("%d 字", rd.chapterWordCount))).FontSize(11).TextColor(rp.faint).SingleLine()
				}
			}
		})

		// Right: source badge
		ui.Row(c).Justify(ui.End).AlignItems(ui.Center).Grow(1).Basis(0).MinWidth(0).Children(func() {
			if badge, isRaw := fqSourceBadge(f, rd, rd.chapter); badge != "" {
				ui.Row(c).Height(19).PaddingX(7).Radius(5).AlignItems(ui.Center).
					Background(rp.hover).Border(1, rp.hairline).Children(func() {
					if isRaw {
						rawText(c, badge).FontSize(10).FontWeight(500).TextColor(rp.muted).SingleLine().MaxWidth(120)
					} else {
						ui.Text(c, tl(badge)).FontSize(10).FontWeight(500).TextColor(rp.muted).SingleLine()
					}
				})
			}
		})
	})
}

// --- Typography popover (排版) ---

func (a *app) fqReaderTypoPopover(c *ui.Context, rd *fqReaderState, rp fqReaderPalette, rightInset float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-typo-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		ZIndex(45).FocusRing(false).Label(tl("关闭排版"))
	if scrim.Clicked() {
		rd.typoOpen = false
	}

	fontSize := a.fqFontSizeValue()
	linePct := a.fqLineHeightPctValue()
	pageW := a.fqPageWidthValue()
	curTheme := a.fqPaperThemeValue()
	curMode := a.fqPageModeValue()

	ui.Column(c.Key("fq-rd-typo-pop")).Absolute().Top(topBarHeight+6).Right(rightInset).Width(316).
		Padding(16).Gap(14).Radius(14).ZIndex(50).
		Background(rp.popover).Border(1, rp.hairline).Shadow(0, 14, 34, -8, rp.shadow).Children(func() {
		// Header
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("排版")).FontSize(14).FontWeight(700).TextColor(rp.strong)
			ui.Spacer(c)
			reset := ui.ButtonBase(c.Key("fq-rd-typo-reset")).Height(24).PaddingX(8).Radius(6).Center().
				FocusRing(false).Label(tl("恢复默认"))
			if reset.Hovered() {
				reset.Background(rp.hover)
			}
			reset.Children(func() {
				ui.Text(c, tl("恢复默认")).FontSize(11.5).TextColor(rp.muted).SingleLine()
			})
			if reset.Clicked() {
				a.fqFontSize = fqDefaultFontSize
				a.fqLineHeightPct = fqDefaultLineHeightPct
				a.fqPageWidth = fqDefaultPageWidth
				rd.noIndent = false
			}
		})

		// Font size stepper (13..32)
		fqReaderStepperRow(c, rp, "font", "字号", fmt.Sprintf("%dpx", fontSize),
			fontSize <= fqMinFontSize, fontSize >= fqMaxFontSize,
			"缩小字号", "增大字号",
			func() { a.fqFontSize = clampFQFontSize(fontSize - fqFontStep) },
			func() { a.fqFontSize = clampFQFontSize(fontSize + fqFontStep) },
		)

		// Line height stepper (1.30..2.40)
		fqReaderStepperRow(c, rp, "line", "行距", fmt.Sprintf("%.2f", float64(linePct)/100),
			linePct <= fqMinLineHeightPct, linePct >= fqMaxLineHeightPct,
			"减小行距", "增大行距",
			func() { a.fqLineHeightPct = clampFQLineHeightPct(linePct - fqLineHeightStepPct) },
			func() { a.fqLineHeightPct = clampFQLineHeightPct(linePct + fqLineHeightStepPct) },
		)

		// Page width stepper (520..1200)
		fqReaderStepperRow(c, rp, "width", "版心宽度", fmt.Sprintf("%dpx", pageW),
			pageW <= fqMinPageWidth, pageW >= fqMaxPageWidth,
			"收窄版心", "加宽版心",
			func() { a.fqPageWidth = clampFQPageWidth(pageW - fqPageWidthStep) },
			func() { a.fqPageWidth = clampFQPageWidth(pageW + fqPageWidthStep) },
		)

		// First-line indent (2em)
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("首行缩进")).FontSize(12.5).TextColor(rp.text)
			ui.Spacer(c)
			indentOn := !rd.noIndent
			btn := ui.ButtonBase(c.Key("fq-rd-indent-toggle")).Row().Height(28).PaddingX(11).Gap(6).Radius(8).
				AlignItems(ui.Center).FocusRing(false).AccessSelected(indentOn).Label(tl("开关首行缩进"))
			if indentOn {
				btn.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.45))
			} else {
				btn.Background(onOff(btn.Hovered(), rp.hover, rp.chrome)).Border(1, rp.hairline)
			}
			btn.Children(func() {
				ui.Text(c, tl(onOff(indentOn, "已开启", "已关闭"))).FontSize(11.5).FontWeight(onOff(indentOn, 600, 500)).
					TextColor(onOff(indentOn, rp.accent, rp.muted)).SingleLine()
			})
			if btn.Clicked() {
				rd.noIndent = !rd.noIndent
			}
		})

		ui.Box(c).Height(1).Background(rp.hairline)

		// 5 Paper theme swatches
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, tl("纸张主题")).FontSize(12.5).TextColor(rp.text)
			ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
				for _, sw := range fqReaderThemeSwatches {
					active := curTheme == sw.value
					fill := sw.swatch
					ink := sw.ink
					if sw.value == "follow" {
						fill = pal.bg
						ink = pal.strong
					}
					item := ui.ButtonBase(c.Key("fq-rd-theme:"+sw.value)).Column().Gap(4).Center().
						Grow(1).Basis(0).Padding(4, 0).Radius(8).FocusRing(false).AccessSelected(active).
						Label(tl(sw.label))
					if item.Hovered() && !active {
						item.Background(rp.hover)
					}
					item.Children(func() {
						ring := ui.Box(c).Size(34, 34).Radius(17).Center().Background(fill)
						if active {
							ring.Border(2, rp.accent)
						} else {
							ring.Border(1, rp.hairline)
						}
						ring.Children(func() {
							if active {
								ui.Icon(c, iconCheck).Size(14, 14).TextColor(rp.accent)
							} else {
								ui.Text(c, "Aa").FontSize(10).FontWeight(600).TextColor(ink.Alpha(0.75))
							}
						})
						ui.Text(c, tl(sw.label)).FontSize(10.5).FontWeight(onOff(active, 600, 400)).
							TextColor(onOff(active, rp.accent, rp.muted)).SingleLine()
					})
					if item.Clicked() {
						a.fqPaperTheme = sw.value
					}
				}
			})
		})

		// Page mode segmented toggle (滚动 / 翻页)
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("翻页模式")).FontSize(12.5).TextColor(rp.text)
			ui.Spacer(c)
			ui.Row(c.Key("fq-rd-mode-seg")).Padding(2).Gap(2).Radius(9).Background(rp.chrome).
				Border(1, rp.hairline).Children(func() {
				modes := []struct{ val, lbl string }{
					{"scroll", "滚动"},
					{"paged", "翻页"},
				}
				for _, m := range modes {
					active := curMode == m.val
					b := ui.ButtonBase(c.Key("fq-rd-mode:" + m.val)).Height(26).PaddingX(14).Radius(7).Center().
						FocusRing(false).AccessSelected(active).Label(tl(m.lbl))
					if active {
						b.Background(rp.accent)
					} else if b.Hovered() {
						b.Background(rp.hover)
					}
					b.Children(func() {
						ui.Text(c, tl(m.lbl)).FontSize(12).FontWeight(onOff(active, 600, 500)).
							TextColor(onOff(active, white, rp.muted)).SingleLine()
					})
					if b.Clicked() {
						a.fqReaderSetPageMode(m.val)
					}
				}
			})
		})
	})
}

func fqReaderStepperRow(c *ui.Context, rp fqReaderPalette, id, title, value string, atMin, atMax bool, decLabel, incLabel string, onDec, onInc func()) {
	ui.Row(c.Key("fq-rd-step:" + id)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(title)).FontSize(12.5).TextColor(rp.text)
		ui.Spacer(c)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			dec := ui.ButtonBase(c.Key("fq-rd-dec:"+id)).Size(30, 28).Radius(8).Center().
				FocusRing(false).Border(1, rp.hairline).Disabled(atMin).Label(tl(decLabel))
			dec.Background(onOff(dec.Hovered() && !atMin, rp.hover, rp.chrome))
			dec.Children(func() {
				ui.Icon(c, fqIconMin).Size(12, 12).TextColor(onOff(atMin, rp.faint, rp.text))
			})
			if dec.Clicked() && !atMin {
				onDec()
			}

			ui.Box(c).Width(56).Center().Children(func() {
				ui.Text(c, rawStr(value)).FontSize(12.5).FontWeight(600).TextColor(rp.strong).SingleLine()
			})

			inc := ui.ButtonBase(c.Key("fq-rd-inc:"+id)).Size(30, 28).Radius(8).Center().
				FocusRing(false).Border(1, rp.hairline).Disabled(atMax).Label(tl(incLabel))
			inc.Background(onOff(inc.Hovered() && !atMax, rp.hover, rp.chrome))
			inc.Children(func() {
				ui.Icon(c, fqIconPlus).Size(12, 12).TextColor(onOff(atMax, rp.faint, rp.text))
			})
			if inc.Clicked() && !atMax {
				onInc()
			}
		})
	})
}

// --- Slide-over TOC drawer (目录) ---

func (a *app) fqReaderTOCDrawer(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-toc-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(45).FocusRing(false).Label(tl("收起目录"))
	if scrim.Clicked() {
		rd.tocOpen = false
	}

	drawerW := min(float32(360), max(260, winW-48))
	toc := fqReaderActiveTOC(f, rd)
	maxRead := rd.maxReadOrder
	if rd.order > maxRead {
		maxRead = rd.order
	}
	if rd.bookID != "" {
		if si, ok := f.shelfLookup(rd.sourceID, rd.bookID); ok && si.LastOrder > maxRead {
			maxRead = si.LastOrder
		}
	}

	ui.Column(c.Key("fq-rd-toc-drawer")).Absolute().Top(topBarHeight).Bottom(0).Left(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(10, 0, 32, -8, rp.shadow).ZIndex(50).Children(func() {
		// Header
		ui.Row(c).Padding(14, 14, 10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("目录")).FontSize(15).FontWeight(700).TextColor(rp.strong)
			if toc != nil && len(toc.chapters) > 0 {
				cnt := fmt.Sprintf("共 %d 章", len(toc.chapters))
				if len(toc.volumes) > 1 {
					cnt = fmt.Sprintf("%d 卷 · %d 章", len(toc.volumes), len(toc.chapters))
				}
				ui.Text(c, tl(cnt)).FontSize(11.5).TextColor(rp.faint).SingleLine()
			}
			ui.Spacer(c)
			if fqReaderIconBtn(c.Key("fq-rd-toc-close"), rp, iconClose, 13, false, "关闭").Clicked() {
				rd.tocOpen = false
			}
		})

		// Sub-toolbar: 定位当前, 正序/倒序, 刷新目录
		ui.Row(c).Padding(0, 14, 10, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			if toc != nil && len(toc.chapters) > 0 {
				loc := ui.ButtonBase(c.Key("fq-rd-toc-locate")).Row().Height(26).PaddingX(9).Gap(4).Radius(7).
					AlignItems(ui.Center).FocusRing(false).Border(1, rp.hairline).Label(tl("定位当前"))
				loc.Background(onOff(loc.Hovered(), rp.hover, rp.chrome))
				loc.Children(func() {
					ui.Icon(c, fqIconLoc).Size(11.5, 11.5).TextColor(rp.accent)
					ui.Text(c, tl("定位当前")).FontSize(11.5).FontWeight(500).TextColor(rp.text).SingleLine()
				})
				if loc.Clicked() {
					rd.locateCurrentInTOC(toc)
				}

				orderLbl := onOff(toc.reverse, "倒序", "正序")
				rev := ui.ButtonBase(c.Key("fq-rd-toc-rev")).Row().Height(26).PaddingX(9).Gap(4).Radius(7).
					AlignItems(ui.Center).FocusRing(false).Border(1, rp.hairline).Label(tl(orderLbl))
				rev.Background(onOff(rev.Hovered(), rp.hover, rp.chrome))
				rev.Children(func() {
					ui.Icon(c, fqIconSort).Size(11.5, 11.5).TextColor(onOff(toc.reverse, rp.accent, rp.muted))
					ui.Text(c, tl(orderLbl)).FontSize(11.5).FontWeight(500).TextColor(onOff(toc.reverse, rp.accent, rp.text)).SingleLine()
				})
				if rev.Clicked() {
					toc.toggleReverse()
				}
			}
			ui.Spacer(c)
			if refreshIconButton(c.Key("fq-rd-toc-ref"), 12.5, rp.muted, "刷新目录").Clicked() {
				a.fqReaderEnsureTOC(true)
			}
		})
		ui.Box(c).Height(1).Background(rp.hairline)

		switch {
		case toc == nil || (toc.dirLoading && len(toc.tocRows) == 0):
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tl("正在加载目录…")).FontSize(12.5).TextColor(rp.muted)
			})
		case toc.dirErr != "" && len(toc.tocRows) == 0:
			ui.Column(c).Grow(1).Center().Padding(20).Gap(10).Children(func() {
				rawText(c, toc.dirErr).FontSize(12).TextColor(rp.muted).TextAlign(ui.Center).MaxLines(3)
				if fqReaderSmallBtn(c.Key("fq-rd-toc-retry"), rp, "重试", true).Clicked() {
					a.fqReaderEnsureTOC(true)
				}
			})
		case len(toc.tocRows) == 0:
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, tl("暂无目录信息")).FontSize(12.5).TextColor(rp.faint)
			})
		default:
			toc.tocList.KeepOffset = true
			toc.tocList.Key = func(i int) any {
				r := toc.tocRows[i]
				if r.isVolume {
					return fmt.Sprintf("rvol:%d", r.volIdx)
				}
				return "rch:" + r.chapter.ItemID
			}
			ui.List(c.Key("fq-rd-toc-list:"+fqBookKey(rd.sourceID, rd.bookID)), &toc.tocList, len(toc.tocRows), func(i int) {
				r := toc.tocRows[i]
				if r.isVolume {
					ui.Box(c).Padding(4, 10, 2, 10).Children(func() {
						vb := ui.ButtonBase(c.Key(fmt.Sprintf("rv:%d", r.volIdx))).Row().Height(32).PaddingX(10).Gap(6).
							Radius(7).AlignItems(ui.Center).FocusRing(false)
						if r.volName != "" {
							vb.Label(rawStr(r.volName))
						} else {
							vb.Label(tl("正文"))
						}
						vb.Background(onOff(vb.Hovered(), rp.press, rp.chrome))
						vb.Children(func() {
							ui.Icon(c, onOff(r.volExpanded, iconChevronDown, iconNext)).Size(11.5, 11.5).TextColor(rp.muted)
							if r.volName != "" {
								rawText(c, r.volName).FontSize(12.5).FontWeight(600).TextColor(rp.strong).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
							} else {
								ui.Text(c, tl("正文")).FontSize(12.5).FontWeight(600).TextColor(rp.strong).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
							}
							ui.Text(c, tl(fmt.Sprintf("%d 章", r.volCount))).FontSize(10.5).TextColor(rp.faint).SingleLine()
						})
						if vb.Clicked() {
							toc.toggleVolume(r.volIdx)
						}
					})
					return
				}
				ch := r.chapter
				isCurrent := ch.ItemID == rd.itemID
				isRead := !isCurrent && maxRead > 0 && r.order > 0 && r.order < maxRead
				isLocked := ch.Locked || ch.NeedPay > 0
				ui.Box(c).Padding(1, 10, 1, 10).Children(func() {
					cb := ui.ButtonBase(c.Key("rc:"+ch.ItemID)).Row().Height(36).Padding(0, 10, 0, 14).Gap(8).
						Radius(7).AlignItems(ui.Center).FocusRing(false).Label(rawStr(fqFirstNonEmpty(ch.Title, ch.ItemID)))
					switch {
					case isCurrent:
						cb.Background(rp.accent.Alpha(onOff[float32](cb.Hovered(), 0.20, 0.13)))
					case cb.Hovered():
						cb.Background(rp.hover)
					}
					cb.Children(func() {
						if isCurrent {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(rp.accent).Shrink(0)
						}
						titleColor := rp.text
						switch {
						case isCurrent:
							titleColor = rp.accent
						case isRead:
							titleColor = rp.muted
						}
						rawText(c, fqFirstNonEmpty(ch.Title, ch.ItemID)).FontSize(12.5).
							FontWeight(onOff(isCurrent, 600, 400)).TextColor(titleColor).
							SingleLine().Grow(1).Shrink(1).MinWidth(0)
						if isLocked {
							ui.Icon(c, fqIconLock).Size(11, 11).TextColor(rp.faint).Shrink(0)
						}
					})
					if cb.Clicked() {
						rd.tocOpen = false
						a.fqOpenChapter(rd.sourceID, rd.bookID, ch.ItemID, r.order)
					}
				})
			}).Grow(1)
		}
	})
}

// --- In-chapter & cached-book search floating bar (查找, ⌘F / Ctrl+F) ---

func (a *app) fqReaderSearchBar(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW, winH, rightInset float32, paged bool) {
	barW := min(float32(412), max(280, winW-24))

	ui.Column(c.Key("fq-rd-search-bar")).Absolute().Top(topBarHeight+8).Right(rightInset).Width(barW).
		Padding(10, 12).Gap(8).Radius(12).ZIndex(55).
		Background(rp.popover).Border(1, rp.hairline).Shadow(0, 12, 30, -6, rp.shadow).Children(func() {
		// Scope toggle row: 本章 / 已缓存全书 + close
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2).Gap(2).Radius(7).Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				scopes := []struct {
					book  bool
					label string
				}{
					{false, "本章"},
					{true, "已缓存全书"},
				}
				for _, sc := range scopes {
					active := rd.searchBookMode == sc.book
					sb := ui.ButtonBase(c.Key(fmt.Sprintf("fq-rd-sc:%v", sc.book))).Height(22).PaddingX(10).Radius(5).
						Center().FocusRing(false).AccessSelected(active).Label(tl(sc.label))
					if active {
						sb.Background(rp.accent)
					} else if sb.Hovered() {
						sb.Background(rp.hover)
					}
					sb.Children(func() {
						ui.Text(c, tl(sc.label)).FontSize(11).FontWeight(onOff(active, 600, 500)).
							TextColor(onOff(active, white, rp.muted)).SingleLine()
					})
					if sb.Clicked() && rd.searchBookMode != sc.book {
						rd.searchBookMode = sc.book
						if sc.book {
							rd.ensureCachedBookHits(f.svc)
						} else {
							rd.ensureChapterMatches()
						}
					}
				}
			})
			ui.Spacer(c)
			qTrim := strings.TrimSpace(rd.searchQuery)
			if qTrim != "" {
				if rd.searchBookMode {
					ui.Text(c, tl(fmt.Sprintf("%d 条结果", len(rd.bookHits)))).FontSize(11).TextColor(rp.muted).SingleLine()
				} else if rd.chapter != nil && !rd.chapter.FontUnmapped {
					cnt := "0 / 0"
					if len(rd.matches) > 0 {
						cnt = fmt.Sprintf("%d / %d", rd.matchIdx+1, len(rd.matches))
					}
					ui.Text(c, rawStr(cnt)).FontSize(11).FontWeight(600).
						TextColor(onOff(len(rd.matches) > 0, rp.strong, rp.faint)).SingleLine()
				}
			}
			if fqReaderIconBtn(c.Key("fq-rd-search-x"), rp, iconClose, 12, false, "关闭查找").Clicked() {
				rd.searchOpen = false
				rd.searchBox.CancelFocus()
			}
		})

		// Input row + prev/next controls
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			focused := c.Focused(rd.searchBox)
			placeholder := onOff(rd.searchBookMode, "查找已缓存章节…", "查找正文…")
			ui.Row(c).Height(32).Padding(0, 6, 0, 10).Gap(6).Radius(8).AlignItems(ui.Center).
				Grow(1).MinWidth(0).Background(rp.chrome).
				Border(1, onOff(focused, rp.accent.Alpha(0.65), rp.hairline)).Children(func() {
				ui.Icon(c, iconSearch).Size(13, 13).TextColor(rp.faint).Shrink(0)
				in := ui.TextInputBase(c.Key("fq-rd-search-in"), &rd.searchQuery).Bind(&rd.searchBox).
					Grow(1).MinWidth(0).FontSize(12.5).TextColor(rp.text).PlaceholderColor(rp.faint).
					CaretColor(rp.accent).SelectionColor(rp.accent.Alpha(0.32)).
					Placeholder(tl(placeholder)).Label(tl("查找章节内容…")).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter {
							return false
						}
						rd.searchQuery = k.Text()
						if rd.searchBookMode {
							rd.ensureCachedBookHits(f.svc)
							if len(rd.bookHits) > 0 {
								a.fqReaderJumpCachedHit(rd.bookHits[0])
							}
							return true
						}
						if k.Mods&ui.Shift != 0 {
							rd.stepMatch(-1, paged)
						} else {
							rd.stepMatch(1, paged)
						}
						return true
					})
				if rd.searchFocusPending {
					rd.searchFocusPending = false
					rd.searchBox.RequestFocus(c)
					if rd.searchQuery != "" {
						rd.searchBox.SelectAll(c)
					}
				}
				if in.Changed() {
					if rd.searchBookMode {
						rd.ensureCachedBookHits(f.svc)
					} else {
						rd.ensureChapterMatches()
						if len(rd.matches) > 0 {
							rd.jumpToParagraph(rd.matches[0].paraIdx, true, paged)
						}
					}
				}
				if rd.searchQuery != "" {
					clr := ui.ButtonBase(c.Key("fq-rd-search-clr")).Size(20, 20).Radius(10).Center().
						FocusRing(false).Label(tl("清空查找"))
					if clr.Hovered() {
						clr.Background(rp.hover)
					}
					clr.Children(func() {
						ui.Icon(c, iconClose).Size(10, 10).TextColor(rp.muted)
					})
					if clr.Clicked() {
						rd.searchQuery = ""
						rd.ensureChapterMatches()
						rd.ensureCachedBookHits(f.svc)
					}
				}
			})

			if !rd.searchBookMode {
				hasHits := len(rd.matches) > 0
				prev := ui.ButtonBase(c.Key("fq-rd-match-prev")).Size(30, 30).Radius(7).Center().
					FocusRing(false).Border(1, rp.hairline).Disabled(!hasHits).
					Label(tl("上一处匹配")).Tooltip(tl("上一处匹配"))
				prev.Background(onOff(prev.Hovered() && hasHits, rp.hover, rp.chrome))
				prev.Children(func() {
					ui.Icon(c, iconChevronDown).Size(12.5, 12.5).Rotate(180).TextColor(onOff(hasHits, rp.text, rp.faint))
				})
				if prev.Clicked() && hasHits {
					rd.stepMatch(-1, paged)
				}

				next := ui.ButtonBase(c.Key("fq-rd-match-next")).Size(30, 30).Radius(7).Center().
					FocusRing(false).Border(1, rp.hairline).Disabled(!hasHits).
					Label(tl("下一处匹配")).Tooltip(tl("下一处匹配"))
				next.Background(onOff(next.Hovered() && hasHits, rp.hover, rp.chrome))
				next.Children(func() {
					ui.Icon(c, iconChevronDown).Size(12.5, 12.5).TextColor(onOff(hasHits, rp.text, rp.faint))
				})
				if next.Clicked() && hasHits {
					rd.stepMatch(1, paged)
				}
			}
		})

		// Unmapped font note for in-chapter search
		if !rd.searchBookMode && rd.chapter != nil && rd.chapter.FontUnmapped {
			ui.Text(c, tl("当前字体未映射，本章查找暂不可用")).FontSize(11).TextColor(rp.muted)
		}

		// Cached-book search hit list
		if rd.searchBookMode && strings.TrimSpace(rd.searchQuery) != "" {
			switch {
			case rd.bookHitsErr != "":
				rawText(c, rd.bookHitsErr).FontSize(11.5).TextColor(rp.muted).MaxLines(2)
			case len(rd.bookHits) == 0:
				ui.Box(c).Padding(12, 0).Center().Children(func() {
					ui.Text(c, tl("无匹配结果")).FontSize(12).TextColor(rp.faint)
				})
			default:
				maxH := min(float32(320), max(120, winH-topBarHeight-140))
				ui.Box(c).Height(1).Background(rp.hairline)
				ui.Scroll(c.Key("fq-rd-bhits")).MaxHeight(maxH).TrackScroll(&rd.bookHitsScroll).Gap(4).Children(func() {
					for i, hit := range rd.bookHits {
						row := ui.ButtonBase(c.Key(fmt.Sprintf("bh:%d:%s:%d", i, hit.ItemID, hit.ParagraphIndex))).
							Column().AlignItems(ui.Stretch).Padding(7, 8).Gap(3).Radius(8).
							FocusRing(false).Label(rawStr(fqFirstNonEmpty(hit.ChapterTitle, hit.ItemID)))
						row.Background(onOff(row.Hovered(), rp.hover, ui.Transparent))
						row.Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								rawText(c, fqFirstNonEmpty(hit.ChapterTitle, hit.ItemID)).FontSize(11.5).FontWeight(600).
									TextColor(onOff(hit.ItemID == rd.itemID, rp.accent, rp.strong)).
									SingleLine().Grow(1).Shrink(1).MinWidth(0)
								ui.Text(c, tl(fmt.Sprintf("第 %d 段", hit.ParagraphIndex+1))).FontSize(10).TextColor(rp.faint).SingleLine()
							})
							snipSpans := fqSnippetHighlightSpans(hit.Snippet, rd.searchQuery, rp)
							if len(snipSpans) > 0 {
								rawRichText(c, snipSpans...).FontSize(11.5).LineHeight(1.4).TextColor(rp.muted).
									MaxLines(2).Label(rawStr(hit.Snippet))
							} else {
								rawText(c, hit.Snippet).FontSize(11.5).LineHeight(1.4).TextColor(rp.muted).MaxLines(2)
							}
						})
						if row.Clicked() {
							a.fqReaderJumpCachedHit(hit)
						}
					}
				})
			}
		}
	})
}

func fqSnippetHighlightSpans(snippet, query string, rp fqReaderPalette) []ui.Span {
	found := fqFindMatches(snippet, query)
	if len(found) == 0 {
		return nil
	}
	spans := make([]ui.Span, 0, len(found)*2+1)
	cursor := 0
	for _, sp := range found {
		if sp.start > cursor {
			spans = append(spans, ui.Span{Text: snippet[cursor:sp.start]})
		}
		spans = append(spans, ui.Span{Text: snippet[sp.start:sp.end], Background: rp.matchBg, Color: rp.strong, Radius: 2})
		cursor = sp.end
	}
	if cursor < len(snippet) {
		spans = append(spans, ui.Span{Text: snippet[cursor:]})
	}
	return spans
}

// --- Slide-over bookmarks drawer (书签) ---

func (a *app) fqReaderBookmarksDrawer(c *ui.Context, f *fqApp, rd *fqReaderState, rp fqReaderPalette, winW float32) {
	scrim := ui.ButtonBase(c.Key("fq-rd-bm-scrim")).Absolute().Top(topBarHeight).Left(0).Right(0).Bottom(0).
		Background(rp.scrim).ZIndex(45).FocusRing(false).Label(tl("收起书签"))
	if scrim.Clicked() {
		rd.bookmarksOpen = false
		rd.bmNoteBox.CancelFocus()
	}

	drawerW := min(float32(360), max(260, winW-48))
	curPara := rd.currentParagraphIndex()
	now := c.Now()
	if now.IsZero() {
		now = time.Now()
	}

	ui.Column(c.Key("fq-rd-bm-drawer")).Absolute().Top(topBarHeight).Bottom(0).Right(0).Width(drawerW).
		Background(rp.popover).Border(1, rp.hairline).Shadow(-10, 0, 32, -8, rp.shadow).ZIndex(50).Children(func() {
		// Header
		ui.Row(c).Padding(14, 14, 10, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("书签")).FontSize(15).FontWeight(700).TextColor(rp.strong)
			if len(rd.bookmarks) > 0 {
				ui.Text(c, tl(fmt.Sprintf("共 %d 条", len(rd.bookmarks)))).FontSize(11.5).TextColor(rp.faint).SingleLine()
			}
			ui.Spacer(c)
			if fqReaderIconBtn(c.Key("fq-rd-bm-close"), rp, iconClose, 13, false, "关闭").Clicked() {
				rd.bookmarksOpen = false
				rd.bmNoteBox.CancelFocus()
			}
		})

		// Quick add composer card for current paragraph
		if rd.chapter != nil && rd.bookID != "" {
			excerpt := fqFirstNonEmpty(rd.paragraphExcerpt(curPara), rd.chapter.Title)
			ui.Column(c.Key("fq-rd-bm-add-card")).Margin(0, 12, 12, 12).Padding(12).Gap(8).Radius(10).
				Background(rp.chrome).Border(1, rp.hairline).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, fqIconBM).Size(12.5, 12.5).TextColor(rp.accent)
					ui.Text(c, tl(fmt.Sprintf("第 %d 段", curPara+1))).FontSize(11).FontWeight(600).TextColor(rp.accent).SingleLine()
					if rd.chapter.Title != "" {
						rawText(c, rd.chapter.Title).FontSize(11).TextColor(rp.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					}
				})
				if excerpt != "" {
					rawText(c, excerpt).FontSize(12).LineHeight(1.42).TextColor(rp.text).MaxLines(2)
				}
				focused := c.Focused(rd.bmNoteBox)
				ui.Row(c).Height(30).PaddingX(9).Radius(7).AlignItems(ui.Center).
					Background(rp.popover).Border(1, onOff(focused, rp.accent.Alpha(0.6), rp.hairline)).Children(func() {
					noteIn := ui.TextInputBase(c.Key("fq-rd-bm-note"), &rd.bmNote).Bind(&rd.bmNoteBox).
						Grow(1).MinWidth(0).FontSize(12).TextColor(rp.text).PlaceholderColor(rp.faint).
						CaretColor(rp.accent).SelectionColor(rp.accent.Alpha(0.32)).
						Placeholder(tl("添加备注（可选）")).Label(tl("添加备注（可选）"))
					if noteIn.Submitted() && !noteIn.Composing() {
						if a.fqReaderAddBookmark(curPara, rd.bmNote) {
							rd.bmNote = ""
						}
					}
				})
				if fqReaderPrimaryBtn(c.Key("fq-rd-bm-add"), rp, fqIconPlus, "添加书签").Clicked() {
					if a.fqReaderAddBookmark(curPara, rd.bmNote) {
						rd.bmNote = ""
					}
				}
			})
		}

		ui.Box(c).Height(1).Background(rp.hairline)

		if len(rd.bookmarks) == 0 {
			ui.Column(c.Key("fq-rd-bm-empty")).Grow(1).Center().Gap(8).Padding(24).Children(func() {
				ui.Icon(c, fqIconBM).Size(24, 24).TextColor(rp.faint)
				ui.Text(c, tl("还没有书签")).FontSize(13.5).FontWeight(600).TextColor(rp.muted)
				ui.Text(c, tl("点击上方按钮保存当前段落")).FontSize(11.5).TextColor(rp.faint).TextAlign(ui.Center)
			})
			return
		}

		ui.Scroll(c.Key("fq-rd-bm-list")).Grow(1).TrackScroll(&rd.bmScroll).Padding(10, 12, 20, 12).Gap(8).Children(func() {
			for _, bm := range rd.bookmarks {
				bm := bm
				isHere := bm.ItemID == rd.itemID
				card := ui.Row(c.Key("fq-bm:"+bm.ID)).Padding(10, 10, 10, 12).Gap(8).Radius(10).
					AlignItems(ui.Start).Background(rp.chrome).
					Border(1, onOff(isHere, rp.accent.Alpha(0.32), rp.hairline))
				card.Children(func() {
					jump := ui.ButtonBase(c.Key("j")).Column().AlignItems(ui.Stretch).Gap(4).
						Grow(1).Shrink(1).MinWidth(0).FocusRing(false).
						Label(rawStr(fqFirstNonEmpty(bm.Snippet, bm.ChapterTitle, bm.ItemID)))
					jump.Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							rawText(c, fqFirstNonEmpty(bm.ChapterTitle, bm.ItemID)).FontSize(12).FontWeight(600).
								TextColor(onOff(isHere, rp.accent, rp.strong)).SingleLine().Grow(1).Shrink(1).MinWidth(0)
							ui.Text(c, tl(fmt.Sprintf("第 %d 段", bm.ParagraphIndex+1))).FontSize(10.5).TextColor(rp.faint).SingleLine()
						})
						if bm.Snippet != "" {
							rawText(c, bm.Snippet).FontSize(12).LineHeight(1.42).TextColor(rp.text).MaxLines(2)
						}
						if strings.TrimSpace(bm.Note) != "" {
							ui.Row(c).Gap(6).AlignItems(ui.Stretch).Children(func() {
								ui.Box(c).Width(2).Radius(1).Background(rp.accent.Alpha(0.6))
								rawText(c, bm.Note).FontSize(11.5).LineHeight(1.38).TextColor(rp.muted).
									MaxLines(2).Grow(1).Shrink(1).MinWidth(0)
							})
						}
						if !bm.CreatedAt.IsZero() {
							if when := ago(bm.CreatedAt, now); when != "" {
								ui.Text(c, tl(when)).FontSize(10).TextColor(rp.faint).SingleLine()
							}
						}
					})
					if jump.Clicked() {
						a.fqReaderJumpBookmark(bm)
					}

					del := ui.ButtonBase(c.Key("d")).Size(26, 26).Radius(7).Center().Shrink(0).
						FocusRing(false).Label(tl("删除书签")).Tooltip(tl("删除书签"))
					if del.Hovered() {
						del.Background(rp.hover)
					}
					del.Children(func() {
						ui.Icon(c, iconTrash).Size(12.5, 12.5).TextColor(onOff(del.Hovered(), rp.accent, rp.faint))
					})
					if del.Clicked() {
						a.fqReaderDeleteBookmark(bm.ID)
					}
				})
			}
		})
	})
}

func (a *app) fqReaderErrorCard(c *ui.Context, rp fqReaderPalette, msg string, onRetry func()) {
	ui.Row(c.Key("fq-rd-err-card")).Padding(12, 16).Gap(12).Radius(12).AlignItems(ui.Center).MaxWidth(520).
		Background(rp.chrome).Border(1, rp.hairline).Children(func() {
		rawText(c, msg).FontSize(12.5).TextColor(rp.muted).Grow(1).Shrink(1).MinWidth(0).MaxLines(3)
		if onRetry != nil {
			if fqReaderSmallBtn(c.Key("fq-rd-err-retry"), rp, "重试", true).Clicked() {
				onRetry()
			}
		}
	})
}

// --- Local themed button primitives ---

func fqReaderIconBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, size float32, active bool, label string) ui.Element {
	b := ui.ButtonBase(c).Size(30, 30).Radius(8).Center().FocusRing(false).
		AccessSelected(active).Label(tl(label)).Tooltip(tl(label))
	switch {
	case active:
		b.Background(rp.accent.Alpha(0.14))
	case b.Hovered():
		b.Background(rp.hover)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(size, size).TextColor(onOff(active, rp.accent, onOff(b.Hovered(), rp.strong, rp.muted)))
	})
	return b
}

func fqReaderBarBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string, active, compact bool) ui.Element {
	b := ui.ButtonBase(c).Row().Height(30).Radius(8).Center().FocusRing(false).
		AccessSelected(active).Label(tl(label)).Tooltip(tl(label))
	if compact {
		b.Width(30)
	} else {
		b.PaddingX(10).Gap(5)
	}
	switch {
	case active:
		b.Background(rp.accent.Alpha(0.14)).Border(1, rp.accent.Alpha(0.36))
	case b.Hovered():
		b.Background(rp.hover).Border(1, rp.hairline)
	default:
		b.Border(1, ui.Transparent)
	}
	tc := onOff(active, rp.accent, onOff(b.Hovered(), rp.strong, rp.text))
	b.Children(func() {
		ui.Icon(c, icon).Size(13.5, 13.5).TextColor(tc)
		if !compact {
			ui.Text(c, tl(label)).FontSize(12).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
		}
	})
	return b
}

func fqReaderPrimaryBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Row().Height(32).PaddingX(14).Gap(6).Radius(9).Center().
		FocusRing(false).Background(rp.accent).Label(tl(label))
	if b.Hovered() {
		b.Opacity(0.92)
	}
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(white)
		}
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
	})
	return b
}

func fqReaderOutlineBtn(c *ui.Context, rp fqReaderPalette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Row().Height(32).PaddingX(13).Gap(6).Radius(9).Center().
		FocusRing(false).Border(1, rp.hairline).Label(tl(label))
	b.Background(onOff(b.Hovered(), rp.hover, rp.popover))
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(13, 13).TextColor(rp.muted)
		}
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(500).TextColor(rp.text).SingleLine()
	})
	return b
}

func fqReaderSmallBtn(c *ui.Context, rp fqReaderPalette, label string, accent bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).PaddingX(10).Radius(7).Center().FocusRing(false).Label(tl(label))
	if accent {
		b.Background(rp.accent)
		if b.Hovered() {
			b.Opacity(0.92)
		}
	} else {
		b.Background(onOff(b.Hovered(), rp.hover, rp.popover)).Border(1, rp.hairline)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(11.5).FontWeight(onOff(accent, 600, 500)).
			TextColor(onOff(accent, white, rp.text)).SingleLine()
	})
	return b
}

// --- Reader lifecycle & overlay seams called by fq_state.go / mode.go ---

// fqReaderEscape closes active reader overlays in order:
// search -> typography -> bookmarks -> TOC drawer.
func (a *app) fqReaderEscape() bool {
	if a.fq == nil {
		return false
	}
	rd := &a.fq.reader
	switch {
	case rd.searchOpen:
		rd.searchOpen = false
		rd.searchFocusPending = false
		rd.searchBox.CancelFocus()
		return true
	case rd.typoOpen:
		rd.typoOpen = false
		return true
	case rd.bookmarksOpen:
		rd.bookmarksOpen = false
		rd.bmNoteBox.CancelFocus()
		return true
	case rd.tocOpen:
		rd.tocOpen = false
		return true
	default:
		return false
	}
}

// fqReaderCheckpoint persists the active chapter's paragraph index and scroll
// ratio immediately if reading history is enabled and position moved.
func (a *app) fqReaderCheckpoint() {
	f := a.fq
	if f == nil || f.svc == nil || !a.fqRecordHistoryEnabled() {
		return
	}
	rd := &f.reader
	if rd.chapter == nil || rd.bookID == "" || rd.itemID == "" {
		return
	}
	// Do not clobber a saved position before initial layout has restored it.
	if rd.pendingPara >= 0 || rd.pendingRestoreRatio >= 0 {
		return
	}
	paraIdx := rd.currentParagraphIndex()
	ratio := rd.currentScrollRatio()
	if !rd.dirtyProgress && paraIdx == rd.lastSavedPara && math.Abs(ratio-rd.lastSavedRatio) < 0.005 {
		return
	}
	a.fqRecordReadProgress(rd.sourceID, rd.bookID, rd.itemID, rd.chapter.Title, rd.order, paraIdx, ratio)
	rd.dirtyProgress = false
	rd.lastSavedPara = paraIdx
	rd.lastSavedRatio = ratio
}

// fqReaderHasOverlay reports whether any reader drawer, popover, or search bar is open.
func (a *app) fqReaderHasOverlay() bool {
	if a.fq == nil {
		return false
	}
	rd := &a.fq.reader
	return rd.searchOpen || rd.typoOpen || rd.bookmarksOpen || rd.tocOpen
}

// fqReaderInputFocused reports whether a reader text input currently holds focus.
func (f *fqApp) fqReaderInputFocused(c *ui.Context) bool {
	if f == nil {
		return false
	}
	return (f.reader.searchOpen && c.Focused(f.reader.searchBox)) ||
		(f.reader.bookmarksOpen && c.Focused(f.reader.bmNoteBox))
}
