// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/netproxy"
)

type webClient struct {
	webBaseURL       string
	searchBaseURL    string
	httpClient       *http.Client
	customHTTPClient bool
	fontClient       *http.Client
	limiter          *HostLimiter
	auth             *AuthManager
	userAgent        string
	now              func() time.Time

	testFontMu      sync.RWMutex
	testFontOrigins map[string]bool
	testFontClient  *http.Client
}

func newWebClient(webBase, searchBase string, hc *http.Client, customHC bool, lim *HostLimiter, auth *AuthManager, ua string, now func() time.Time) *webClient {
	if strings.TrimSpace(webBase) == "" {
		webBase = defaultWebBaseURL
	}
	if strings.TrimSpace(searchBase) == "" {
		searchBase = defaultSearchBaseURL
	}
	if strings.TrimSpace(ua) == "" {
		ua = defaultUserAgent
	}
	if now == nil {
		now = time.Now
	}
	w := &webClient{
		webBaseURL:       strings.TrimRight(webBase, "/"),
		searchBaseURL:    strings.TrimRight(searchBase, "/"),
		httpClient:       hc,
		customHTTPClient: customHC,
		limiter:          lim,
		auth:             auth,
		userAgent:        ua,
		now:              now,
	}
	w.fontClient = w.buildGuardedFontClient(func(ip netip.Addr) bool {
		return isSourceIPAllowed(ip, false)
	})
	return w
}

func (w *webClient) buildGuardedFontClient(allowIP func(netip.Addr) bool) *http.Client {
	tr := netproxy.NewTransport(nil)
	tr.DialContext = newGuardedDialContext(allowIP)
	return &http.Client{
		Transport:     tr,
		Timeout:       30 * time.Second,
		CheckRedirect: w.checkFontRedirect,
	}
}

func (w *webClient) checkFontRedirect(req *http.Request, via []*http.Request) error {
	if err := safeCheckRedirect(req, via); err != nil {
		return err
	}
	stripAuthHeaders(req.Header)
	_, err := w.validateFontURL(req.URL.String())
	return err
}

func (w *webClient) allowTestFontOrigin(rawURL string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return
	}
	origin := canonicalOrigin(u)
	if origin == "" {
		return
	}
	w.testFontMu.Lock()
	defer w.testFontMu.Unlock()
	if w.testFontOrigins == nil {
		w.testFontOrigins = make(map[string]bool)
	}
	w.testFontOrigins[origin] = true
	if w.testFontClient == nil {
		w.testFontClient = w.buildGuardedFontClient(func(ip netip.Addr) bool {
			return isSidecarIPAllowed(ip, false)
		})
	}
}

func (w *webClient) isAllowedTestFontOrigin(u *url.URL) bool {
	origin := canonicalOrigin(u)
	if origin == "" {
		return false
	}
	w.testFontMu.RLock()
	defer w.testFontMu.RUnlock()
	return w.testFontOrigins[origin]
}

func (w *webClient) validateFontURL(raw string) (isTestOrigin bool, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false, ErrInvalidURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false, ErrInvalidURL
	}
	if u.User != nil {
		return false, fmt.Errorf("%w: userinfo not allowed in font URL", ErrInvalidURL)
	}
	host := u.Hostname()
	if host == "" {
		return false, ErrInvalidURL
	}
	if isTrustedFontHost(host) {
		if ip, err := netip.ParseAddr(host); err == nil && !isSourceIPAllowed(ip, false) {
			return false, fmt.Errorf("%w: %s", ErrSSRFBlocked, host)
		}
		return false, nil
	}
	if w.isAllowedTestFontOrigin(u) {
		if ip, err := netip.ParseAddr(host); err == nil && isAlwaysBlockedIP(ip) {
			return false, fmt.Errorf("%w: %s", ErrSSRFBlocked, host)
		}
		return true, nil
	}
	return false, fmt.Errorf("%w: untrusted font host %q", ErrSSRFBlocked, host)
}

func (w *webClient) closeIdleConnections() {
	if w == nil {
		return
	}
	if w.fontClient != nil {
		w.fontClient.CloseIdleConnections()
	}
	w.testFontMu.RLock()
	tc := w.testFontClient
	w.testFontMu.RUnlock()
	if tc != nil {
		tc.CloseIdleConnections()
	}
}

func (w *webClient) get(ctx context.Context, targetURL string, withAuth bool, maxBytes int64) ([]byte, error) {
	return w.getWithClient(ctx, w.httpClient, targetURL, withAuth, maxBytes)
}

func (w *webClient) getWithClient(ctx context.Context, client *http.Client, targetURL string, withAuth bool, maxBytes int64) ([]byte, error) {
	resp, body, err := DoWithRetry(ctx, client, w.limiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", w.userAgent)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		if withAuth && w.auth != nil {
			if ck := w.auth.CookieHeader(); ck != "" {
				req.Header.Set("Cookie", ck)
			}
		}
		return req, nil
	}, maxBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fq: GET %s returned HTTP %d", resp.Request.URL.Path, resp.StatusCode)
	}
	return body, nil
}

// Search queries novel.snssdk.com and keeps only novel rows (genre == "0").
func (w *webClient) Search(ctx context.Context, query string, offset, count int) (*SearchResult, error) {
	if offset < 0 {
		offset = 0
	}
	if count <= 0 {
		count = 20
	}
	q := url.Values{}
	q.Set("aid", "13")
	q.Set("q", query)
	q.Set("offset", strconv.Itoa(offset))
	q.Set("count", strconv.Itoa(count))
	endpoint := w.searchBaseURL + "/api/novel/channel/homepage/search/search/v1/?" + q.Encode()

	body, err := w.get(ctx, endpoint, false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code flexInt `json:"code"`
		Msg  string  `json:"message"`
		Data struct {
			HasMore flexBool `json:"has_more"`
			Offset  flexInt  `json:"offset"`
			RetData []struct {
				BookID            flexString `json:"book_id"`
				Title             string     `json:"title"`
				Author            string     `json:"author"`
				Abstract          string     `json:"abstract"`
				Category          string     `json:"category"`
				CreationStatus    flexString `json:"creation_status"`
				Genre             flexString `json:"genre"`
				ThumbURL          string     `json:"thumb_url"`
				Score             flexString `json:"score"`
				AddBookshelfCount flexString `json:"add_bookshelf_count"`
				PageURL           string     `json:"page_url"`
				WordNumber        flexInt64  `json:"word_number"`
				ReadCount         flexString `json:"read_count"`
			} `json:"ret_data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("fq: parse search json: %w", err)
	}
	if env.Code.Int() != 0 {
		return nil, fmt.Errorf("fq: search error code %d: %s", env.Code.Int(), env.Msg)
	}
	items := make([]BookSummary, 0, len(env.Data.RetData))
	for _, r := range env.Data.RetData {
		if r.Genre.String() != "0" {
			continue
		}
		id := strings.TrimSpace(r.BookID.String())
		if id == "" {
			continue
		}
		items = append(items, BookSummary{
			BookID:         id,
			SourceID:       BuiltinSourceID,
			Title:          StripHTMLText(r.Title),
			Author:         StripHTMLText(r.Author),
			Abstract:       StripHTMLText(r.Abstract),
			Category:       StripHTMLText(r.Category),
			CreationStatus: r.CreationStatus.String(),
			Genre:          r.Genre.String(),
			CoverURL:       strings.TrimSpace(r.ThumbURL),
			Score:          r.Score.String(),
			ShelfCount:     r.AddBookshelfCount.String(),
			PageURL:        strings.TrimSpace(r.PageURL),
			WordCount:      r.WordNumber.Int64(),
			ReadCount:      r.ReadCount.String(),
		})
	}
	nextOffset := env.Data.Offset.Int()
	if nextOffset == 0 && len(env.Data.RetData) > 0 {
		nextOffset = offset + len(env.Data.RetData)
	}
	return &SearchResult{
		Items:      items,
		Offset:     nextOffset,
		Cursor:     strconv.Itoa(nextOffset),
		HasMore:    env.Data.HasMore.Bool(),
		SourceName: SourceWeb,
	}, nil
}

type rawDirectoryChapter struct {
	ItemID            flexString `json:"itemId"`
	Title             string     `json:"title"`
	NeedPay           flexInt    `json:"needPay"`
	IsChapterLock     flexBool   `json:"isChapterLock"`
	IsPaidPublication flexBool   `json:"isPaidPublication"`
	IsPaidStory       flexBool   `json:"isPaidStory"`
	VolumeName        string     `json:"volume_name"`
	RealChapterOrder  flexInt    `json:"realChapterOrder"`
	FirstPassTime     flexString `json:"firstPassTime"`
}

// ParseDirectoryJSON decodes /api/reader/directory/detail JSON into a Directory.
func ParseDirectoryJSON(bookID string, body []byte, fetchedAt time.Time) (*Directory, error) {
	var env struct {
		Code flexInt `json:"code"`
		Msg  string  `json:"message"`
		Data struct {
			AllItemIDs            []flexString            `json:"allItemIds"`
			VolumeNameList        []string                `json:"volumeNameList"`
			ChapterListWithVolume [][]rawDirectoryChapter `json:"chapterListWithVolume"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("fq: parse directory json: %w", err)
	}
	if env.Code.Int() != 0 {
		return nil, fmt.Errorf("fq: directory error code %d: %s", env.Code.Int(), env.Msg)
	}
	allIDs := make([]string, 0, len(env.Data.AllItemIDs))
	for _, id := range env.Data.AllItemIDs {
		if s := strings.TrimSpace(id.String()); s != "" {
			allIDs = append(allIDs, s)
		}
	}
	volNames, volumes, chapters, _ := buildVolumes(bookID, env.Data.VolumeNameList, env.Data.ChapterListWithVolume, "")
	if len(allIDs) == 0 && len(chapters) > 0 {
		allIDs = make([]string, len(chapters))
		for i, ch := range chapters {
			allIDs[i] = ch.ItemID
		}
	}
	return &Directory{
		BookID:      bookID,
		SourceID:    BuiltinSourceID,
		AllItemIDs:  allIDs,
		VolumeNames: volNames,
		Volumes:     volumes,
		Chapters:    chapters,
		FetchedAt:   fetchedAt.UTC(),
		SourceName:  SourceWeb,
	}, nil
}

func (w *webClient) Directory(ctx context.Context, bookID string) (*Directory, error) {
	if err := ValidateStrictID(bookID); err != nil {
		return nil, err
	}
	endpoint := w.webBaseURL + "/api/reader/directory/detail?bookId=" + url.QueryEscape(bookID)
	body, err := w.get(ctx, endpoint, false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	return ParseDirectoryJSON(bookID, body, w.now())
}

// BookDetail fetches and parses the SSR book detail page /page/<bookId>.
func (w *webClient) BookDetail(ctx context.Context, bookID string) (*BookDetail, error) {
	if err := ValidateStrictID(bookID); err != nil {
		return nil, err
	}
	endpoint := w.webBaseURL + "/page/" + url.PathEscape(bookID)
	body, err := w.get(ctx, endpoint, false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	doc := string(body)
	fontID, fontURL := ExtractFontInfo(doc)
	rawState, err := extractInitialState(doc)
	if err != nil {
		return nil, err
	}

	var state struct {
		Page struct {
			BookID                flexString              `json:"bookId"`
			BookName              string                  `json:"bookName"`
			Author                string                  `json:"author"`
			Abstract              string                  `json:"abstract"`
			ThumbURI              string                  `json:"thumbUri"`
			Category              string                  `json:"category"`
			CategoryV2            json.RawMessage         `json:"categoryV2"`
			CreationStatus        flexString              `json:"creationStatus"`
			Status                flexString              `json:"status"`
			WordNumber            flexInt64               `json:"wordNumber"`
			ReadCount             flexString              `json:"readCount"`
			ChapterTotal          flexInt                 `json:"chapterTotal"`
			LastChapterItemID     flexString              `json:"lastChapterItemId"`
			LastChapterTitle      string                  `json:"lastChapterTitle"`
			LastPublishTime       flexString              `json:"lastPublishTime"`
			VolumeNameList        []string                `json:"volumeNameList"`
			ChapterListWithVolume [][]rawDirectoryChapter `json:"chapterListWithVolume"`
		} `json:"page"`
	}
	if err := json.Unmarshal(rawState, &state); err != nil {
		return nil, fmt.Errorf("fq: parse book detail state: %w", err)
	}
	p := state.Page
	unmapped := false
	dec := func(s string) string {
		s = StripHTMLText(s)
		d, u := DecodePUA(s, fontID)
		if u {
			unmapped = true
		}
		return d
	}

	resolvedID := firstNonEmpty(p.BookID.String(), bookID)
	volNames, volumes, chapters, volUnmapped := buildVolumes(resolvedID, p.VolumeNameList, p.ChapterListWithVolume, fontID)
	if volUnmapped {
		unmapped = true
	}

	catV2, catV2Unmapped := decodeCategoryV2(p.CategoryV2, fontID)
	if catV2Unmapped {
		unmapped = true
	}
	cat := dec(p.Category)
	if cat == "" && catV2 != "" {
		cat = extractPrimaryCategoryV2(catV2)
	}
	title := dec(p.BookName)
	author := dec(p.Author)
	abstract := dec(p.Abstract)
	lastChapterTitle := dec(p.LastChapterTitle)

	detail := &BookDetail{
		BookSummary: BookSummary{
			BookID:         resolvedID,
			SourceID:       BuiltinSourceID,
			Title:          title,
			Author:         author,
			Abstract:       abstract,
			Category:       cat,
			CreationStatus: p.CreationStatus.String(),
			CoverURL:       strings.TrimSpace(p.ThumbURI),
			WordCount:      p.WordNumber.Int64(),
			ReadCount:      p.ReadCount.String(),
			ChapterCount:   p.ChapterTotal.Int(),
			PageURL:        endpoint,
			FontUnmapped:   unmapped,
		},
		CategoryV2:       catV2,
		Status:           p.Status.String(),
		LastChapterID:    p.LastChapterItemID.String(),
		LastChapterTitle: lastChapterTitle,
		LastPublishTime:  p.LastPublishTime.String(),
		VolumeNames:      volNames,
		Volumes:          volumes,
		Chapters:         chapters,
		SourceName:       SourceWeb,
	}
	if unmapped {
		detail.RawFontURL = fontURL
	}
	if detail.ChapterCount == 0 && len(chapters) > 0 {
		detail.ChapterCount = len(chapters)
	}
	return detail, nil
}

// Chapter fetches and parses the SSR chapter page /reader/<itemId>.
func (w *webClient) Chapter(ctx context.Context, bookID, itemID string) (*ChapterContent, error) {
	if err := ValidateStrictID(itemID); err != nil {
		return nil, err
	}
	endpoint := w.webBaseURL + "/reader/" + url.PathEscape(itemID)
	body, err := w.get(ctx, endpoint, true, maxPageBytes)
	if err != nil {
		return nil, err
	}
	doc := string(body)
	fontID, fontURL := ExtractFontInfo(doc)
	rawState, err := extractInitialState(doc)
	if err != nil {
		return nil, err
	}

	var state struct {
		Reader struct {
			ChapterData struct {
				BookID            flexString `json:"bookId"`
				ItemID            flexString `json:"itemId"`
				Title             string     `json:"title"`
				BookName          string     `json:"bookName"`
				Author            string     `json:"author"`
				Order             flexInt    `json:"order"`
				RealChapterOrder  flexInt    `json:"realChapterOrder"`
				PreItemID         flexString `json:"preItemId"`
				NextItemID        flexString `json:"nextItemId"`
				IsChapterLock     flexBool   `json:"isChapterLock"`
				NeedPay           flexInt    `json:"needPay"`
				IsPaidPublication flexBool   `json:"isPaidPublication"`
				IsPaidStory       flexBool   `json:"isPaidStory"`
				Content           string     `json:"content"`
			} `json:"chapterData"`
		} `json:"reader"`
	}
	if err := json.Unmarshal(rawState, &state); err != nil {
		return nil, fmt.Errorf("fq: parse chapter state: %w", err)
	}
	cd := state.Reader.ChapterData
	unmapped := false
	dec := func(s string) string {
		d, u := DecodePUA(s, fontID)
		if u {
			unmapped = true
		}
		return d
	}

	rawParas := SanitizeChapterHTML(cd.Content)
	paras := make([]string, 0, len(rawParas))
	hasWebSVIPPrompt := false
	for _, p := range rawParas {
		dp := dec(p)
		if strings.Contains(dp, "扫码下载APP免费读") || strings.Contains(dp, "SVIP网页畅读") {
			hasWebSVIPPrompt = true
		}
		if dp != "" {
			paras = append(paras, dp)
		}
	}

	locked, lockReason := classifyChapterLock(
		cd.IsChapterLock.Bool() || hasWebSVIPPrompt,
		cd.NeedPay.Int(),
		cd.IsPaidPublication.Bool(),
		cd.IsPaidStory.Bool(),
	)

	ch := &ChapterContent{
		BookID:          firstNonEmpty(cd.BookID.String(), bookID),
		ItemID:          firstNonEmpty(cd.ItemID.String(), itemID),
		SourceID:        BuiltinSourceID,
		Title:           dec(StripHTMLText(cd.Title)),
		BookName:        dec(StripHTMLText(cd.BookName)),
		Author:          dec(StripHTMLText(cd.Author)),
		Order:           cd.Order.Int(),
		RealOrder:       cd.RealChapterOrder.Int(),
		PrevItemID:      strings.TrimSpace(cd.PreItemID.String()),
		NextItemID:      strings.TrimSpace(cd.NextItemID.String()),
		Paragraphs:      paras,
		Locked:          locked,
		NeedPay:         cd.NeedPay.Int(),
		PaidPublication: cd.IsPaidPublication.Bool(),
		PaidStory:       cd.IsPaidStory.Bool(),
		LockReason:      lockReason,
		FontID:          fontID,
		FontUnmapped:    unmapped,
		SourceName:      SourceWeb,
		FetchedAt:       w.now().UTC(),
	}
	if unmapped {
		ch.RawFontURL = fontURL
	}
	return ch, nil
}

type rawRankBook struct {
	BookID            flexString      `json:"book_id"`
	BookIDCam         flexString      `json:"bookId"`
	BookName          string          `json:"book_name"`
	BookNameCam       string          `json:"bookName"`
	Title             string          `json:"title"`
	Author            string          `json:"author"`
	Abstract          string          `json:"abstract"`
	Desc              string          `json:"desc"`
	Category          string          `json:"category"`
	BookType          string          `json:"book_type"`
	CategoryV2        json.RawMessage `json:"categoryV2"`
	ThumbURL          string          `json:"thumb_url"`
	ThumbURICam       string          `json:"thumbUri"`
	CoverURL          string          `json:"cover_url"`
	Score             flexString      `json:"score"`
	RankScore         flexString      `json:"rank_score"`
	WordNumber        flexInt64       `json:"word_number"`
	WordNumberCam     flexInt64       `json:"wordNumber"`
	ReadCount         flexString      `json:"read_count"`
	ReadCountCam      flexString      `json:"readCount"`
	CreationStatus    flexString      `json:"creation_status"`
	CreationStatusCam flexString      `json:"creationStatus"`
}

func mapRankBooks(rows []rawRankBook, fontID, fontURL string) ([]BookSummary, bool) {
	items := make([]BookSummary, 0, len(rows))
	anyUnmapped := false
	for _, r := range rows {
		id := firstNonEmpty(r.BookID.String(), r.BookIDCam.String())
		rawTitle := firstNonEmpty(r.BookName, r.BookNameCam, r.Title)
		if id == "" && rawTitle == "" {
			continue
		}
		rowUnmapped := false
		dec := func(s string) string {
			d, u := DecodePUA(StripHTMLText(s), fontID)
			if u {
				rowUnmapped = true
				anyUnmapped = true
			}
			return d
		}
		words := r.WordNumber.Int64()
		if words == 0 {
			words = r.WordNumberCam.Int64()
		}
		cat := dec(firstNonEmpty(r.Category, r.BookType))
		if cat == "" {
			catV2, u := decodeCategoryV2(r.CategoryV2, fontID)
			if u {
				rowUnmapped = true
				anyUnmapped = true
			}
			cat = extractPrimaryCategoryV2(catV2)
		}
		title := dec(rawTitle)
		author := dec(r.Author)
		abstract := dec(firstNonEmpty(r.Abstract, r.Desc))
		b := BookSummary{
			BookID:         id,
			SourceID:       BuiltinSourceID,
			Title:          title,
			Author:         author,
			Abstract:       abstract,
			Category:       cat,
			CreationStatus: firstNonEmpty(r.CreationStatus.String(), r.CreationStatusCam.String()),
			CoverURL:       firstNonEmpty(r.ThumbURL, r.ThumbURICam, r.CoverURL),
			Score:          firstNonEmpty(r.Score.String(), r.RankScore.String()),
			WordCount:      words,
			ReadCount:      firstNonEmpty(r.ReadCount.String(), r.ReadCountCam.String()),
			FontUnmapped:   rowUnmapped,
		}
		if rowUnmapped {
			b.RawFontURL = fontURL
		}
		items = append(items, b)
	}
	return items, anyUnmapped
}

type rawRankCategory struct {
	ID      flexString `json:"id"`
	Type    flexInt    `json:"type"`
	TypeID  flexString `json:"type_id"`
	Name    string     `json:"name"`
	CatName string     `json:"category_name"`
}

func parseRankCategories(raw json.RawMessage) ([]rawRankCategory, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []rawRankCategory
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	if trimmed[0] == '{' {
		var grouped map[string][]rawRankCategory
		if err := json.Unmarshal(trimmed, &grouped); err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(grouped))
		for k := range grouped {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ri, rj := rankGroupOrder(keys[i]), rankGroupOrder(keys[j])
			if ri != rj {
				return ri < rj
			}
			return keys[i] < keys[j]
		})
		var out []rawRankCategory
		for _, k := range keys {
			defaultType := rankGroupDefaultType(k)
			for _, c := range grouped[k] {
				if c.Type == 0 && defaultType != 0 {
					c.Type = flexInt(defaultType)
				}
				out = append(out, c)
			}
		}
		return out, nil
	}
	return nil, nil
}

func rankGroupOrder(key string) int {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "male":
		return 0
	case "female":
		return 1
	default:
		return 2
	}
}

func rankGroupDefaultType(key string) int {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "male":
		return 1
	case "female":
		return 2
	default:
		return 0
	}
}

func decodeCategoryV2(raw json.RawMessage, fontID string) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return DecodePUA(strings.TrimSpace(s), fontID)
	}
	return DecodePUA(string(trimmed), fontID)
}

func extractPrimaryCategoryV2(catV2 string) string {
	trimmed := strings.TrimSpace(catV2)
	if trimmed == "" {
		return ""
	}
	type catEntry struct {
		Name         string `json:"Name"`
		CategoryName string `json:"category_name"`
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []catEntry
		if json.Unmarshal([]byte(trimmed), &list) == nil {
			for _, item := range list {
				if name := StripHTMLText(firstNonEmpty(item.Name, item.CategoryName)); name != "" {
					return name
				}
			}
		}
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var item catEntry
		if json.Unmarshal([]byte(trimmed), &item) == nil {
			return StripHTMLText(firstNonEmpty(item.Name, item.CategoryName))
		}
		return ""
	}
	return StripHTMLText(trimmed)
}

// Ranks fetches and parses SSR /rank (decoding PUA book titles & authors).
func (w *webClient) Ranks(ctx context.Context) (*RanksResult, error) {
	body, err := w.get(ctx, w.webBaseURL+"/rank", false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	doc := string(body)
	fontID, fontURL := ExtractFontInfo(doc)
	rawState, err := extractInitialState(doc)
	if err != nil {
		return nil, err
	}
	var state struct {
		Rank struct {
			BookList             []rawRankBook   `json:"book_list"`
			ReadRankList         []rawRankBook   `json:"readRankList"`
			NewRankList          []rawRankBook   `json:"newRankList"`
			RankCategoryTypeList json.RawMessage `json:"rankCategoryTypeList"`
		} `json:"rank"`
	}
	if err := json.Unmarshal(rawState, &state); err != nil {
		return nil, fmt.Errorf("fq: parse rank state: %w", err)
	}
	rawCats, err := parseRankCategories(state.Rank.RankCategoryTypeList)
	if err != nil {
		return nil, fmt.Errorf("fq: parse rank categories: %w", err)
	}

	res := &RanksResult{SourceName: SourceWeb}
	addBoard := func(id, name string, rows []rawRankBook) {
		if len(rows) == 0 {
			return
		}
		items, unmapped := mapRankBooks(rows, fontID, fontURL)
		board := RankBoard{
			ID:           id,
			Name:         name,
			Items:        items,
			FontUnmapped: unmapped,
			SourceName:   SourceWeb,
		}
		if unmapped {
			board.RawFontURL = fontURL
			res.FontUnmapped = true
			res.RawFontURL = fontURL
		}
		res.Boards = append(res.Boards, board)
	}
	addBoard("book_list", "总榜", state.Rank.BookList)
	addBoard("read_rank", "阅读榜", state.Rank.ReadRankList)
	addBoard("new_rank", "新书榜", state.Rank.NewRankList)

	for _, c := range rawCats {
		name, u := DecodePUA(StripHTMLText(firstNonEmpty(c.Name, c.CatName)), fontID)
		if u {
			res.FontUnmapped = true
			res.RawFontURL = fontURL
		}
		res.Categories = append(res.Categories, RankCategory{
			ID:   firstNonEmpty(c.ID.String(), c.TypeID.String(), strconv.Itoa(c.Type.Int())),
			Name: name,
			Type: c.Type.Int(),
		})
	}
	return res, nil
}

// RecommendList queries /api/rank/recommend/list.
func (w *webClient) RecommendList(ctx context.Context, limit, offset int) (*RankBoard, error) {
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	endpoint := fmt.Sprintf("%s/api/rank/recommend/list?limit=%d&offset=%d", w.webBaseURL, limit, offset)
	return w.fetchBookListAPI(ctx, "recommend", "推荐榜", endpoint, offset, offset)
}

// TopBookList queries /api/author/misc/top_book_list/v1/.
func (w *webClient) TopBookList(ctx context.Context, limit, offset int) (*RankBoard, error) {
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	endpoint := fmt.Sprintf("%s/api/author/misc/top_book_list/v1/?limit=%d&offset=%d", w.webBaseURL, limit, offset)
	return w.fetchBookListAPI(ctx, "top_books", "热门榜", endpoint, offset, offset)
}

// PublicationList queries /api/node/publication/list.
func (w *webClient) PublicationList(ctx context.Context, pageIndex, pageCount int) (*RankBoard, error) {
	if pageIndex < 0 {
		pageIndex = 0
	}
	if pageCount <= 0 {
		pageCount = 20
	}
	endpoint := fmt.Sprintf("%s/api/node/publication/list?page_index=%d&page_count=%d", w.webBaseURL, pageIndex, pageCount)
	return w.fetchBookListAPI(ctx, "publication", "出版书单", endpoint, pageIndex*pageCount, pageIndex+1)
}

func (w *webClient) fetchBookListAPI(ctx context.Context, id, name, endpoint string, pageOffset, nextBase int) (*RankBoard, error) {
	body, err := w.get(ctx, endpoint, false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code            flexInt       `json:"code"`
		Msg             string        `json:"message"`
		BookList        []rawRankBook `json:"book_list"`
		PublicationList []rawRankBook `json:"publication_list"`
		DataList        []rawRankBook `json:"data_list"`
		List            []rawRankBook `json:"list"`
		HasMore         flexBool      `json:"has_more"`
		Offset          flexInt       `json:"offset"`
		TotalCount      flexInt       `json:"total_count"`
		Total           flexInt       `json:"total"`
		Data            struct {
			BookList        []rawRankBook `json:"book_list"`
			PublicationList []rawRankBook `json:"publication_list"`
			DataList        []rawRankBook `json:"data_list"`
			List            []rawRankBook `json:"list"`
			HasMore         flexBool      `json:"has_more"`
			Offset          flexInt       `json:"offset"`
			TotalCount      flexInt       `json:"total_count"`
			Total           flexInt       `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("fq: parse %s json: %w", id, err)
	}
	if env.Code.Int() != 0 {
		return nil, fmt.Errorf("fq: %s error code %d: %s", id, env.Code.Int(), env.Msg)
	}
	rows := env.Data.BookList
	if len(rows) == 0 {
		rows = env.Data.PublicationList
	}
	if len(rows) == 0 {
		rows = env.Data.DataList
	}
	if len(rows) == 0 {
		rows = env.Data.List
	}
	if len(rows) == 0 {
		rows = env.BookList
	}
	if len(rows) == 0 {
		rows = env.PublicationList
	}
	if len(rows) == 0 {
		rows = env.DataList
	}
	if len(rows) == 0 {
		rows = env.List
	}
	items, unmapped := mapRankBooks(rows, "", "")
	nextOffset := env.Data.Offset.Int()
	if nextOffset == 0 {
		nextOffset = env.Offset.Int()
	}
	if nextOffset == 0 {
		if id == "publication" {
			nextOffset = nextBase
		} else {
			nextOffset = nextBase + len(rows)
		}
	}
	hasMore := env.Data.HasMore.Bool() || env.HasMore.Bool()
	if !hasMore && len(rows) > 0 {
		total := env.Data.TotalCount.Int()
		if total <= 0 {
			total = env.Data.Total.Int()
		}
		if total <= 0 {
			total = env.TotalCount.Int()
		}
		if total <= 0 {
			total = env.Total.Int()
		}
		if total > 0 && pageOffset+len(rows) < total {
			hasMore = true
		}
	}
	return &RankBoard{
		ID:           id,
		Name:         name,
		Items:        items,
		HasMore:      hasMore,
		NextOffset:   nextOffset,
		FontUnmapped: unmapped,
		SourceName:   SourceWeb,
	}, nil
}

// CategoryList fetches Fanqie's top-level novel categories from
// /api/author/book/category_list/v0/. gender accepts "1" (male), "0" (female),
// or "" / "8" (all).
func (w *webClient) CategoryList(ctx context.Context, gender string) ([]FilterOption, error) {
	endpoint := w.webBaseURL + "/api/author/book/category_list/v0/"
	if g := strings.TrimSpace(gender); g == "0" || g == "1" {
		endpoint += "?gender=" + g
	}
	body, err := w.get(ctx, endpoint, false, maxPageBytes)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code flexInt `json:"code"`
		Msg  string  `json:"message"`
		Data []struct {
			CategoryID flexString `json:"category_id"`
			Label      string     `json:"label"`
			Name       string     `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("fq: parse category_list json: %w", err)
	}
	if env.Code.Int() != 0 {
		return nil, fmt.Errorf("fq: category_list error code %d: %s", env.Code.Int(), env.Msg)
	}
	var mainCats, allCats []FilterOption
	seenMain := make(map[string]bool)
	seenAll := make(map[string]bool)
	for _, row := range env.Data {
		id := strings.TrimSpace(row.CategoryID.String())
		name := StripHTMLText(row.Name)
		if id == "" || name == "" {
			continue
		}
		if !seenAll[id] {
			seenAll[id] = true
			allCats = append(allCats, FilterOption{Name: name, Value: id})
		}
		if strings.TrimSpace(row.Label) == "主分类" && !seenMain[id] {
			seenMain[id] = true
			mainCats = append(mainCats, FilterOption{Name: name, Value: id})
		}
	}
	if len(mainCats) > 0 {
		return mainCats, nil
	}
	return allCats, nil
}

// FetchFontTTF downloads a WOFF or TTF font URL from a trusted ByteDance CDN
// (enforcing SSRF IP/redirect guards) and returns raw SFNT (TTF/OTF) bytes.
func (w *webClient) FetchFontTTF(ctx context.Context, fontURL string) ([]byte, error) {
	fontURL = normalizeFontURL(fontURL)
	isTestOrigin, err := w.validateFontURL(fontURL)
	if err != nil {
		return nil, err
	}
	client := w.fontClient
	if isTestOrigin {
		w.testFontMu.RLock()
		client = w.testFontClient
		w.testFontMu.RUnlock()
	} else if w.customHTTPClient && w.httpClient != nil {
		cp := *w.httpClient
		cp.CheckRedirect = w.checkFontRedirect
		client = &cp
	}
	body, err := w.getWithClient(ctx, client, fontURL, false, maxFontBytes)
	if err != nil {
		return nil, err
	}
	if isRawSFNT(body) {
		return body, nil
	}
	return UnpackWOFFToTTF(body)
}

func buildVolumes(bookID string, rawVolNames []string, grouped [][]rawDirectoryChapter, fontID string) ([]string, []Volume, []ChapterMeta, bool) {
	volNames := make([]string, 0, len(rawVolNames))
	unmapped := false
	dec := func(s string) string {
		s = StripHTMLText(s)
		if fontID == "" {
			return s
		}
		d, u := DecodePUA(s, fontID)
		if u {
			unmapped = true
		}
		return d
	}
	for _, vn := range rawVolNames {
		volNames = append(volNames, dec(vn))
	}

	total := 0
	for _, g := range grouped {
		total += len(g)
	}
	volumes := make([]Volume, 0, len(grouped))
	chapters := make([]ChapterMeta, 0, total)
	seq := 0
	for vi, g := range grouped {
		vName := ""
		if vi < len(volNames) {
			vName = volNames[vi]
		}
		volChs := make([]ChapterMeta, 0, len(g))
		for _, rc := range g {
			seq++
			itemID := strings.TrimSpace(rc.ItemID.String())
			if itemID == "" {
				continue
			}
			cnVol := dec(rc.VolumeName)
			if cnVol == "" {
				cnVol = vName
			}
			if vName == "" && cnVol != "" {
				vName = cnVol
			}
			locked, reason := classifyChapterLock(
				rc.IsChapterLock.Bool(),
				rc.NeedPay.Int(),
				rc.IsPaidPublication.Bool(),
				rc.IsPaidStory.Bool(),
			)
			cm := ChapterMeta{
				ItemID:          itemID,
				BookID:          bookID,
				SourceID:        BuiltinSourceID,
				Title:           dec(rc.Title),
				VolumeName:      cnVol,
				Order:           seq,
				RealOrder:       rc.RealChapterOrder.Int(),
				NeedPay:         rc.NeedPay.Int(),
				Locked:          locked,
				LockReason:      reason,
				PaidPublication: rc.IsPaidPublication.Bool(),
				PaidStory:       rc.IsPaidStory.Bool(),
				FirstPassTime:   rc.FirstPassTime.String(),
			}
			volChs = append(volChs, cm)
			chapters = append(chapters, cm)
		}
		volumes = append(volumes, Volume{Name: vName, Chapters: volChs})
	}
	return volNames, volumes, chapters, unmapped
}

func classifyChapterLock(isLock bool, needPay int, paidPub, paidStory bool) (bool, string) {
	if needPay != 0 || paidPub || paidStory {
		return true, LockReasonPaid
	}
	if isLock {
		return true, LockReasonWebSVIP
	}
	return false, ""
}

func extractInitialState(doc string) (json.RawMessage, error) {
	const marker = "window.__INITIAL_STATE__"
	search := doc
	for {
		idx := strings.Index(search, marker)
		if idx < 0 {
			return nil, fmt.Errorf("fq: missing window.__INITIAL_STATE__")
		}
		tail := strings.TrimLeft(search[idx+len(marker):], " \t\r\n")
		if !strings.HasPrefix(tail, "=") {
			search = search[idx+len(marker):]
			continue
		}
		tail = strings.TrimLeft(tail[1:], " \t\r\n")
		if !strings.HasPrefix(tail, "{") {
			search = tail
			continue
		}
		dec := json.NewDecoder(strings.NewReader(tail))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("fq: decode window.__INITIAL_STATE__: %w", err)
		}
		return raw, nil
	}
}

// Flexible JSON scalar helpers for ByteDance APIs that mix strings and numbers.

type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(string(b))
	return nil
}

func (f flexString) String() string { return string(f) }

type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.Atoi(s)
		if err != nil {
			fv, ferr := strconv.ParseFloat(s, 64)
			if ferr != nil {
				return err
			}
			*f = flexInt(int(fv))
			return nil
		}
		*f = flexInt(v)
		return nil
	}
	var v int
	if err := json.Unmarshal(b, &v); err == nil {
		*f = flexInt(v)
		return nil
	}
	var fv float64
	if err := json.Unmarshal(b, &fv); err != nil {
		return err
	}
	*f = flexInt(int(fv))
	return nil
}

func (f flexInt) Int() int { return int(f) }

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			fv, ferr := strconv.ParseFloat(s, 64)
			if ferr != nil {
				return err
			}
			*f = flexInt64(int64(fv))
			return nil
		}
		*f = flexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(b, &v); err == nil {
		*f = flexInt64(v)
		return nil
	}
	var fv float64
	if err := json.Unmarshal(b, &fv); err != nil {
		return err
	}
	*f = flexInt64(int64(fv))
	return nil
}

func (f flexInt64) Int64() int64 { return int64(f) }

type flexBool bool

func (f *flexBool) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = false
		return nil
	}
	switch string(b) {
	case "true", "1", `"true"`, `"1"`:
		*f = true
		return nil
	case "false", "0", `"false"`, `"0"`, `""`:
		*f = false
		return nil
	}
	var v bool
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*f = flexBool(v)
	return nil
}

func (f flexBool) Bool() bool { return bool(f) }
