// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"douyin/internal/netproxy"
)

// SourceClient executes declarative BookSource rules with strict SSRF protection,
// per-host QPS limiting, bounded 4 MiB responses, and mandatory HTML sanitization.
type SourceClient struct {
	limiter          *HostLimiter
	userAgent        string
	now              func() time.Time
	publicClient     *http.Client
	localClient      *http.Client
	allowLocalImport bool // internal test hook only; production always blocks local/private URLs
}

// NewSourceClient creates a SourceClient with separate HTTP transports for public
// sources (private/loopback/link-local blocked at DNS+dial time) and explicitly
// local-allowed sources (link-local/metadata still blocked).
func NewSourceClient(limiter *HostLimiter, userAgent string, now func() time.Time) *SourceClient {
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	if now == nil {
		now = time.Now
	}
	return &SourceClient{
		limiter:      limiter,
		userAgent:    userAgent,
		now:          now,
		publicClient: buildGuardedSourceHTTPClient(false, userAgent),
		localClient:  buildGuardedSourceHTTPClient(true, userAgent),
	}
}

func buildGuardedSourceHTTPClient(allowLocal bool, userAgent string) *http.Client {
	tr := netproxy.NewTransport(nil)
	tr.DialContext = newGuardedDialContext(func(ip netip.Addr) bool {
		return isSourceIPAllowed(ip, allowLocal)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirects {
				return fmt.Errorf("fq: too many redirects")
			}
			if len(via) > 0 && isHTTPSDowngrade(via[len(via)-1].URL, req.URL) {
				return fmt.Errorf("%w: refused HTTPS to HTTP redirect", ErrInvalidURL)
			}
			if _, err := validateSourceURL(req.URL.String(), allowLocal); err != nil {
				return err
			}
			if len(via) > 0 && !allSameOrigin(via, req.URL) {
				clear(req.Header)
				if userAgent != "" {
					req.Header.Set("User-Agent", userAgent)
				}
			}
			return nil
		},
	}
}

// CloseIdleConnections releases pooled sockets for both source transports.
func (sc *SourceClient) CloseIdleConnections() {
	if sc == nil {
		return
	}
	if sc.publicClient != nil {
		sc.publicClient.CloseIdleConnections()
	}
	if sc.localClient != nil {
		sc.localClient.CloseIdleConnections()
	}
}

// FetchSourceJSON downloads a declarative MyFanqie book source JSON document
// from rawURL using the SSRF-guarded public HTTP client (loopback/LAN/metadata
// blocked at validation and DNS+dial time, HTTPS downgrades refused, redirects
// capped, per-host rate limited, response bounded to 4 MiB).
func (sc *SourceClient) FetchSourceJSON(ctx context.Context, rawURL string) ([]byte, error) {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return nil, &SourceImportError{Kind: SourceErrURL, Index: -1, Field: "url", Reason: "required", Sentinel: ErrInvalidURL}
	}
	allowLocal := sc != nil && sc.allowLocalImport
	if _, err := validateSourceURL(target, allowLocal); err != nil {
		return nil, wrapSourceURLFetchError(err)
	}
	var (
		client  *http.Client
		limiter *HostLimiter
		ua      = defaultUserAgent
	)
	if sc != nil {
		limiter = sc.limiter
		if sc.userAgent != "" {
			ua = sc.userAgent
		}
		if allowLocal {
			client = sc.localClient
		} else {
			client = sc.publicClient
		}
	}
	if client == nil {
		client = buildGuardedSourceHTTPClient(allowLocal, ua)
		defer client.CloseIdleConnections()
	}
	resp, body, err := DoWithRetry(ctx, client, limiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.1")
		return req, nil
	}, maxSourceBytes)
	if err != nil {
		return nil, wrapSourceURLFetchError(err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fq: fetch source URL HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func wrapSourceURLFetchError(err error) error {
	if errors.Is(err, ErrSSRFBlocked) {
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrSSRFBlocked.Error()+": "))
		return &SourceImportError{Kind: SourceErrSSRF, Index: -1, Field: "url", Reason: reason, Sentinel: ErrSSRFBlocked, Cause: err}
	}
	if errors.Is(err, ErrInvalidURL) {
		reason := strings.TrimSpace(strings.TrimPrefix(err.Error(), ErrInvalidURL.Error()+": "))
		if strings.Contains(reason, "refused HTTPS to HTTP redirect") {
			reason = "refused HTTPS to HTTP redirect"
		}
		return &SourceImportError{Kind: SourceErrURL, Index: -1, Field: "url", Reason: reason, Sentinel: ErrInvalidURL, Cause: err}
	}
	if errors.Is(err, ErrPayloadTooLarge) {
		return &SourceImportError{
			Kind:     SourceErrLimit,
			Index:    -1,
			Field:    "size",
			Limit:    maxSourceBytes,
			Reason:   fmt.Sprintf("exceeds %d MiB limit", maxSourceBytes>>20),
			Sentinel: ErrPayloadTooLarge,
			Cause:    err,
		}
	}
	return err
}

func (sc *SourceClient) fetch(ctx context.Context, src BookSource, rawURL string) ([]byte, error) {
	resolved, err := resolveSourceURL(src.BaseURL, rawURL)
	if err != nil {
		return nil, err
	}
	if _, err := validateSourceURL(resolved, src.AllowLocal); err != nil {
		return nil, err
	}
	client := sc.publicClient
	if src.AllowLocal {
		client = sc.localClient
	}
	resp, body, err := DoWithRetry(ctx, client, sc.limiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolved, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", sc.userAgent)
		for k, v := range src.Headers {
			if !strings.EqualFold(k, "host") {
				req.Header.Set(k, v)
			}
		}
		return req, nil
	}, maxSourceBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fq: source %s HTTP %d", src.ID, resp.StatusCode)
	}
	return body, nil
}

func resolveSourceURL(baseURL, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ErrInvalidURL
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Host == "" {
		return "", ErrInvalidURL
	}
	ref, err := url.Parse(target)
	if err != nil {
		return "", ErrInvalidURL
	}
	return base.ResolveReference(ref).String(), nil
}

func decodeJSONWithNumbers(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	return root, nil
}

// Search executes src's declarative search rule.
func (sc *SourceClient) Search(ctx context.Context, src BookSource, query string, page int) (*SearchResult, error) {
	src = normalizeBookSource(src)
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if strings.TrimSpace(src.SearchURL) == "" {
		return nil, fmt.Errorf("%w: source %s has no search_url", ErrInvalidSource, src.ID)
	}
	if page <= 0 {
		page = 1
	}
	target := expandTemplateURL(src.SearchURL, map[string]string{
		"query": query,
		"page":  strconv.Itoa(page),
	})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	var items []BookSummary
	hasMore := false
	switch normalizeRuleMode(src.SearchMode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s search json: %w", src.ID, err)
		}
		if src.Search.HasMore != "" {
			hasMore = jsonValueBool(evalJSONPath(root, src.Search.HasMore))
		}
		listVal := evalJSONPath(root, src.Search.List)
		rows, ok := listVal.([]any)
		if !ok {
			return &SearchResult{SourceName: src.ID}, nil
		}
		items = make([]BookSummary, 0, len(rows))
		for _, row := range rows {
			id := strings.TrimSpace(evalJSONString(row, src.Search.BookID))
			title := StripHTMLText(evalJSONString(row, src.Search.Title))
			if id == "" || title == "" {
				continue
			}
			items = append(items, BookSummary{
				BookID:   id,
				SourceID: src.ID,
				Title:    title,
				Author:   StripHTMLText(evalJSONString(row, src.Search.Author)),
				Abstract: StripHTMLText(evalJSONString(row, src.Search.Abstract)),
				Category: StripHTMLText(evalJSONString(row, src.Search.Category)),
				CoverURL: maybeResolveURL(src.BaseURL, evalJSONString(row, src.Search.CoverURL)),
				PageURL:  maybeResolveURL(src.BaseURL, evalJSONString(row, src.Search.PageURL)),
				Score:    strings.TrimSpace(evalJSONString(row, src.Search.Score)),
			})
		}

	case RuleModeRegex:
		listRe, err := compileOptionalRegex(src.Search.List)
		if err != nil {
			return nil, err
		}
		hasMoreRe, err := compileOptionalRegex(src.Search.HasMore)
		if err != nil {
			return nil, err
		}
		bookIDRe, err := compileOptionalRegex(src.Search.BookID)
		if err != nil {
			return nil, err
		}
		titleRe, err := compileOptionalRegex(src.Search.Title)
		if err != nil {
			return nil, err
		}
		authorRe, err := compileOptionalRegex(src.Search.Author)
		if err != nil {
			return nil, err
		}
		abstractRe, err := compileOptionalRegex(src.Search.Abstract)
		if err != nil {
			return nil, err
		}
		categoryRe, err := compileOptionalRegex(src.Search.Category)
		if err != nil {
			return nil, err
		}
		coverRe, err := compileOptionalRegex(src.Search.CoverURL)
		if err != nil {
			return nil, err
		}
		pageRe, err := compileOptionalRegex(src.Search.PageURL)
		if err != nil {
			return nil, err
		}
		scoreRe, err := compileOptionalRegex(src.Search.Score)
		if err != nil {
			return nil, err
		}
		text := string(body)
		blocks := []string{text}
		if listRe != nil {
			blocks = matchRegexAll(listRe, text)
		}
		if hasMoreRe != nil {
			hasMore = matchRegexFirst(hasMoreRe, text) != ""
		}
		items = make([]BookSummary, 0, len(blocks))
		for _, blk := range blocks {
			id := strings.TrimSpace(matchRegexFirst(bookIDRe, blk))
			title := StripHTMLText(matchRegexFirst(titleRe, blk))
			if id == "" || title == "" {
				continue
			}
			items = append(items, BookSummary{
				BookID:   id,
				SourceID: src.ID,
				Title:    title,
				Author:   StripHTMLText(matchRegexFirst(authorRe, blk)),
				Abstract: StripHTMLText(matchRegexFirst(abstractRe, blk)),
				Category: StripHTMLText(matchRegexFirst(categoryRe, blk)),
				CoverURL: maybeResolveURL(src.BaseURL, matchRegexFirst(coverRe, blk)),
				PageURL:  maybeResolveURL(src.BaseURL, matchRegexFirst(pageRe, blk)),
				Score:    strings.TrimSpace(matchRegexFirst(scoreRe, blk)),
			})
		}
	default:
		return nil, fmt.Errorf("%w: unsupported search_mode %q", ErrInvalidSource, src.SearchMode)
	}

	return &SearchResult{
		Items:      items,
		Offset:     page,
		Cursor:     strconv.Itoa(page + 1),
		HasMore:    hasMore,
		SourceName: src.ID,
	}, nil
}

// BookDetail executes src's declarative detail rule.
func (sc *SourceClient) BookDetail(ctx context.Context, src BookSource, bookID string) (*BookDetail, error) {
	src = normalizeBookSource(src)
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Detail == nil {
		return nil, fmt.Errorf("%w: source %s has no detail rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Detail.URL, map[string]string{"book_id": bookID})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}
	d := &BookDetail{
		BookSummary: BookSummary{
			BookID:   bookID,
			SourceID: src.ID,
			PageURL:  maybeResolveURL(src.BaseURL, target),
		},
		SourceName: src.ID,
	}
	switch normalizeRuleMode(src.Detail.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s detail json: %w", src.ID, err)
		}
		d.Title = StripHTMLText(evalJSONString(root, src.Detail.Title))
		d.Author = StripHTMLText(evalJSONString(root, src.Detail.Author))
		d.Abstract = StripHTMLText(evalJSONString(root, src.Detail.Abstract))
		d.Category = StripHTMLText(evalJSONString(root, src.Detail.Category))
		d.CoverURL = maybeResolveURL(src.BaseURL, evalJSONString(root, src.Detail.CoverURL))
		d.Status = StripHTMLText(evalJSONString(root, src.Detail.Status))
		d.LastChapterTitle = StripHTMLText(evalJSONString(root, src.Detail.LastChapterTitle))
		if wc, err := strconv.ParseInt(strings.TrimSpace(evalJSONString(root, src.Detail.WordCount)), 10, 64); err == nil {
			d.WordCount = wc
		}
	case RuleModeRegex:
		regs, err := compileRegexSlice(
			src.Detail.Title,
			src.Detail.Author,
			src.Detail.Abstract,
			src.Detail.Category,
			src.Detail.CoverURL,
			src.Detail.Status,
			src.Detail.LastChapterTitle,
			src.Detail.WordCount,
		)
		if err != nil {
			return nil, err
		}
		text := string(body)
		d.Title = StripHTMLText(matchRegexFirst(regs[0], text))
		d.Author = StripHTMLText(matchRegexFirst(regs[1], text))
		d.Abstract = StripHTMLText(matchRegexFirst(regs[2], text))
		d.Category = StripHTMLText(matchRegexFirst(regs[3], text))
		d.CoverURL = maybeResolveURL(src.BaseURL, matchRegexFirst(regs[4], text))
		d.Status = StripHTMLText(matchRegexFirst(regs[5], text))
		d.LastChapterTitle = StripHTMLText(matchRegexFirst(regs[6], text))
		if wc, err := strconv.ParseInt(strings.TrimSpace(matchRegexFirst(regs[7], text)), 10, 64); err == nil {
			d.WordCount = wc
		}
	default:
		return nil, fmt.Errorf("%w: unsupported detail.mode %q", ErrInvalidSource, src.Detail.Mode)
	}
	return d, nil
}

// Directory executes src's declarative directory rule.
func (sc *SourceClient) Directory(ctx context.Context, src BookSource, bookID string) (*Directory, error) {
	src = normalizeBookSource(src)
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Directory == nil {
		return nil, fmt.Errorf("%w: source %s has no directory rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Directory.URL, map[string]string{"book_id": bookID})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	var chapters []ChapterMeta
	var allIDs []string
	switch normalizeRuleMode(src.Directory.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s directory json: %w", src.ID, err)
		}
		rows, ok := evalJSONPath(root, src.Directory.List).([]any)
		if !ok {
			rows = nil
		}
		chapters = make([]ChapterMeta, 0, len(rows))
		allIDs = make([]string, 0, len(rows))
		for i, row := range rows {
			id := strings.TrimSpace(evalJSONString(row, src.Directory.ItemID))
			title := StripHTMLText(evalJSONString(row, src.Directory.Title))
			if id == "" || title == "" {
				continue
			}
			chapters = append(chapters, ChapterMeta{
				ItemID:     id,
				BookID:     bookID,
				SourceID:   src.ID,
				Title:      title,
				VolumeName: StripHTMLText(evalJSONString(row, src.Directory.VolumeName)),
				Order:      i + 1,
				RealOrder:  i + 1,
				URL:        maybeResolveURL(src.BaseURL, evalJSONString(row, src.Directory.ChapterURL)),
			})
			allIDs = append(allIDs, id)
		}
	case RuleModeRegex:
		regs, err := compileRegexSlice(
			src.Directory.List,
			src.Directory.ItemID,
			src.Directory.Title,
			src.Directory.VolumeName,
			src.Directory.ChapterURL,
		)
		if err != nil {
			return nil, err
		}
		text := string(body)
		blocks := matchRegexAll(regs[0], text)
		chapters = make([]ChapterMeta, 0, len(blocks))
		allIDs = make([]string, 0, len(blocks))
		for i, blk := range blocks {
			id := strings.TrimSpace(matchRegexFirst(regs[1], blk))
			title := StripHTMLText(matchRegexFirst(regs[2], blk))
			if id == "" || title == "" {
				continue
			}
			chapters = append(chapters, ChapterMeta{
				ItemID:     id,
				BookID:     bookID,
				SourceID:   src.ID,
				Title:      title,
				VolumeName: StripHTMLText(matchRegexFirst(regs[3], blk)),
				Order:      i + 1,
				RealOrder:  i + 1,
				URL:        maybeResolveURL(src.BaseURL, matchRegexFirst(regs[4], blk)),
			})
			allIDs = append(allIDs, id)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported directory.mode %q", ErrInvalidSource, src.Directory.Mode)
	}

	return &Directory{
		BookID:     bookID,
		SourceID:   src.ID,
		AllItemIDs: allIDs,
		Chapters:   chapters,
		FetchedAt:  sc.now().UTC(),
		SourceName: src.ID,
	}, nil
}

// Chapter executes src's declarative chapter rule and sanitizes extracted text.
func (sc *SourceClient) Chapter(ctx context.Context, src BookSource, bookID, itemID string) (*ChapterContent, error) {
	src = normalizeBookSource(src)
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Chapter == nil {
		return nil, fmt.Errorf("%w: source %s has no chapter rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Chapter.URL, map[string]string{
		"book_id": bookID,
		"item_id": itemID,
	})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	ch := &ChapterContent{
		BookID:     bookID,
		ItemID:     itemID,
		SourceID:   src.ID,
		SourceName: src.ID,
		FetchedAt:  sc.now().UTC(),
	}
	switch normalizeRuleMode(src.Chapter.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s chapter json: %w", src.ID, err)
		}
		ch.Title = StripHTMLText(evalJSONString(root, src.Chapter.Title))
		ch.PrevItemID = strings.TrimSpace(evalJSONString(root, src.Chapter.PrevItemID))
		ch.NextItemID = strings.TrimSpace(evalJSONString(root, src.Chapter.NextItemID))
		if src.Chapter.Locked != "" {
			ch.Locked = jsonValueBool(evalJSONPath(root, src.Chapter.Locked))
		}
		if src.Chapter.Paragraphs != "" {
			if arr, ok := evalJSONPath(root, src.Chapter.Paragraphs).([]any); ok {
				for _, el := range arr {
					ch.Paragraphs = append(ch.Paragraphs, SanitizeChapterHTML(jsonValueString(el))...)
				}
			}
		}
		if len(ch.Paragraphs) == 0 && src.Chapter.Content != "" {
			ch.Paragraphs = SanitizeChapterHTML(evalJSONString(root, src.Chapter.Content))
		}
	case RuleModeRegex:
		regs, err := compileRegexSlice(
			src.Chapter.Title,
			src.Chapter.PrevItemID,
			src.Chapter.NextItemID,
			src.Chapter.Locked,
			src.Chapter.Paragraphs,
			src.Chapter.Content,
		)
		if err != nil {
			return nil, err
		}
		text := string(body)
		ch.Title = StripHTMLText(matchRegexFirst(regs[0], text))
		ch.PrevItemID = strings.TrimSpace(matchRegexFirst(regs[1], text))
		ch.NextItemID = strings.TrimSpace(matchRegexFirst(regs[2], text))
		if regs[3] != nil {
			ch.Locked = matchRegexFirst(regs[3], text) != ""
		}
		if regs[4] != nil {
			for _, p := range matchRegexAll(regs[4], text) {
				ch.Paragraphs = append(ch.Paragraphs, SanitizeChapterHTML(p)...)
			}
		}
		if len(ch.Paragraphs) == 0 && regs[5] != nil {
			ch.Paragraphs = SanitizeChapterHTML(matchRegexFirst(regs[5], text))
		}
	default:
		return nil, fmt.Errorf("%w: unsupported chapter.mode %q", ErrInvalidSource, src.Chapter.Mode)
	}
	return ch, nil
}

func compileRegexSlice(patterns ...string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		re, err := compileOptionalRegex(p)
		if err != nil {
			return nil, err
		}
		out[i] = re
	}
	return out, nil
}

func maybeResolveURL(base, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	resolved, err := resolveSourceURL(base, raw)
	if err != nil {
		return ""
	}
	u, err := url.Parse(resolved)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return resolved
}
