// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func batchTestChapterHTML(bookID, itemID, title string, paragraphs []string, locked bool) string {
	var body strings.Builder
	for _, p := range paragraphs {
		body.WriteString("<p>")
		body.WriteString(p)
		body.WriteString("</p>")
	}
	raw, _ := json.Marshal(map[string]any{
		"reader": map[string]any{
			"chapterData": map[string]any{
				"bookId":        bookID,
				"itemId":        itemID,
				"title":         title,
				"bookName":      "长夜行",
				"author":        "墨客",
				"isChapterLock": locked,
				"content":       body.String(),
			},
		},
	})
	return fmt.Sprintf(`<html><script>window.__INITIAL_STATE__=%s;</script></html>`, raw)
}

func newBatchTestService(t *testing.T, handler http.HandlerFunc, limitMB int) *Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	cfg := DefaultConfig(t.TempDir())
	cfg.CacheLimitMB = limitMB
	cfg.WebBaseURL = srv.URL
	cfg.SearchBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.DisableAppChannel = true
	cfg.HTTPClient = srv.Client()
	cfg.QPS = 1000
	cfg.Burst = 1000
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func TestBatchCacheSkipsCachedAndLockedAndThrottles(t *testing.T) {
	t.Parallel()
	const bookID = "710001"
	var (
		mu      sync.Mutex
		fetched []string
	)
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/reader/")
		mu.Lock()
		fetched = append(fetched, id)
		mu.Unlock()
		if id == "105" {
			fmt.Fprint(w, batchTestChapterHTML(bookID, id, "第五章 试读", []string{"试读内容"}, true))
			return
		}
		fmt.Fprint(w, batchTestChapterHTML(bookID, id, "第"+id+"章", []string{"第一段 " + id, "第二段 " + id}, false))
	}, 50)

	// Pre-populate chapter 102 in disk cache.
	if err := svc.cache.PutChapter(BuiltinSourceID, bookID, "102", &ChapterContent{
		BookID:     bookID,
		ItemID:     "102",
		Title:      "第二章 已缓存",
		Paragraphs: []string{"本地缓存正文"},
	}); err != nil {
		t.Fatalf("PutChapter: %v", err)
	}

	dir := &Directory{
		BookID: bookID,
		Chapters: []ChapterMeta{
			{ItemID: "101", Title: "第一章 锁定", Locked: true},
			{ItemID: "102", Title: "第二章 已缓存"},
			{ItemID: "103", Title: "第三章"},
			{ItemID: "104", Title: "第四章"},
			{ItemID: "105", Title: "第五章 响应锁定"},
			{ItemID: "106", Title: "第六章"},
			{ItemID: "107", Title: "第七章"},
			{ItemID: "108", Title: "第八章"},
		},
	}

	var sleeps []time.Duration
	var events []BatchCacheProgress
	opts := BatchCacheOptions{
		Delay:           1000 * time.Millisecond,
		Jitter:          600 * time.Millisecond,
		BatchPauseEvery: 2,
		BatchPause:      6 * time.Second,
		RandIntn:        func(int) int { return 250 },
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	}

	res := svc.BatchCacheBook(context.Background(), BuiltinSourceID, bookID, dir, opts, func(p BatchCacheProgress) {
		events = append(events, p)
	})

	if !res.Finished || res.Canceled || res.Err != nil {
		t.Fatalf("unexpected final status: %+v", res)
	}
	if res.Total != 8 || res.Done != 8 || res.Cached != 1 || res.Fetched != 5 || res.SkippedLocked != 2 || res.Failed != 0 {
		t.Fatalf("counts = %+v, want Total=8 Done=8 Cached=1 Fetched=5 SkippedLocked=2 Failed=0", res)
	}

	// Never requests directory-locked (101) or already-cached (102).
	wantFetched := []string{"103", "104", "105", "106", "107", "108"}
	if strings.Join(fetched, ",") != strings.Join(wantFetched, ",") {
		t.Fatalf("fetched = %v, want %v", fetched, wantFetched)
	}

	// 6 network attempts -> 5 throttle sleeps (1250ms each, none before first attempt).
	// Batch pause after Fetched==2 (before 105; NOT repeated before 106 because 105 was locked)
	// and after Fetched==4 (before 108). No pause after last chapter.
	throttleCount, pauseCount := 0, 0
	for _, d := range sleeps {
		switch d {
		case 1250 * time.Millisecond:
			throttleCount++
		case 6 * time.Second:
			pauseCount++
		default:
			t.Fatalf("unexpected sleep duration %v in %v", d, sleeps)
		}
	}
	if throttleCount != 5 || pauseCount != 2 {
		t.Fatalf("throttleCount=%d pauseCount=%d (sleeps=%v), want 5 and 2", throttleCount, pauseCount, sleeps)
	}

	if len(events) == 0 || !events[len(events)-1].Finished {
		t.Fatalf("expected final progress event with Finished=true, got %+v", events)
	}
	// Newly downloaded unlocked chapter is now cached; locked 105 is not.
	if _, ok, _ := svc.cache.GetChapter(BuiltinSourceID, bookID, "108"); !ok {
		t.Fatal("expected chapter 108 to be cached on disk")
	}
	if _, ok, _ := svc.cache.GetChapter(BuiltinSourceID, bookID, "105"); ok {
		t.Fatal("locked chapter 105 must not be cached on disk")
	}
}

func TestBatchCacheDefaultThrottleAndPauseEvery20(t *testing.T) {
	t.Parallel()
	const bookID = "710002"
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/reader/")
		fmt.Fprint(w, batchTestChapterHTML(bookID, id, "章"+id, []string{"正文 " + id}, false))
	}, 50)

	chapters := make([]ChapterMeta, 21)
	for i := range chapters {
		chapters[i] = ChapterMeta{ItemID: fmt.Sprintf("%d", 1000+i), Title: fmt.Sprintf("第%d章", i+1)}
	}
	var throttleCount, pauseCount int
	res := svc.BatchCacheBook(context.Background(), "", bookID, &Directory{BookID: bookID, Chapters: chapters}, BatchCacheOptions{
		RandIntn: func(int) int { return 0 },
		Sleep: func(_ context.Context, d time.Duration) error {
			switch d {
			case DefaultBatchCacheDelay:
				throttleCount++
			case DefaultBatchCachePause:
				pauseCount++
			default:
				t.Errorf("unexpected default sleep duration %v", d)
			}
			return nil
		},
	}, nil)
	if res.Fetched != 21 || res.Err != nil {
		t.Fatalf("res = %+v", res)
	}
	if throttleCount != 20 || pauseCount != 1 {
		t.Fatalf("throttle=%d pause=%d, want 20 and 1", throttleCount, pauseCount)
	}
}

func TestBatchCacheStopsOnCancelImmediately(t *testing.T) {
	t.Parallel()
	const bookID = "710003"
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/reader/")
		fmt.Fprint(w, batchTestChapterHTML(bookID, id, "章"+id, []string{"正文"}, false))
	}, 50)

	ctx, cancel := context.WithCancel(context.Background())
	inSleep := make(chan struct{})
	done := make(chan BatchCacheProgress, 1)

	dir := &Directory{
		BookID: bookID,
		Chapters: []ChapterMeta{
			{ItemID: "1", Title: "第一章"},
			{ItemID: "2", Title: "第二章"},
			{ItemID: "3", Title: "第三章"},
		},
	}

	go func() {
		done <- svc.BatchCacheBook(ctx, BuiltinSourceID, bookID, dir, BatchCacheOptions{
			Delay:  30 * time.Second,
			Jitter: -1,
			Sleep: func(c context.Context, d time.Duration) error {
				close(inSleep)
				return defaultBatchSleep(c, d)
			},
		}, nil)
	}()

	<-inSleep
	cancel()

	select {
	case res := <-done:
		if !res.Finished || !res.Canceled || !errors.Is(res.Err, context.Canceled) {
			t.Fatalf("expected canceled result, got %+v", res)
		}
		if res.Fetched != 1 || res.Done != 1 {
			t.Fatalf("expected 1 chapter fetched before cancel, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BatchCacheBook hung after context cancel")
	}
}

func TestBatchCacheStopsAfter5ConsecutiveErrors(t *testing.T) {
	t.Parallel()
	const bookID = "710004"
	var requests int
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		id := strings.TrimPrefix(r.URL.Path, "/reader/")
		// Chapter 2 succeeds to confirm the consecutive counter resets after chapter 1 fails.
		if id == "2" {
			fmt.Fprint(w, batchTestChapterHTML(bookID, id, "第二章", []string{"正常正文"}, false))
			return
		}
		// Use 404 (non-retried by webClient) so the test asserts exact attempts instantaneously.
		http.Error(w, "missing", http.StatusNotFound)
	}, 50)

	chapters := make([]ChapterMeta, 10)
	for i := range chapters {
		chapters[i] = ChapterMeta{ItemID: fmt.Sprintf("%d", i+1), Title: fmt.Sprintf("第%d章", i+1)}
	}
	res := svc.BatchCacheBook(context.Background(), BuiltinSourceID, bookID, &Directory{BookID: bookID, Chapters: chapters}, BatchCacheOptions{
		Sleep:    func(context.Context, time.Duration) error { return nil },
		RandIntn: func(int) int { return 0 },
	}, nil)

	if !res.Finished || res.Canceled || res.Err == nil {
		t.Fatalf("expected non-canceled stop error, got %+v", res)
	}
	if !strings.Contains(res.Err.Error(), "5 consecutive errors") {
		t.Fatalf("expected consecutive error detail, got %v", res.Err)
	}
	// Ch1 fail (1), Ch2 ok (reset 0), Ch3..Ch7 fail (5 consecutive) -> stops at Done=7.
	if res.Fetched != 1 || res.Failed != 6 || res.Done != 7 || requests != 7 {
		t.Fatalf("res=%+v requests=%d, want Fetched=1 Failed=6 Done=7 requests=7", res, requests)
	}
}

func TestBatchCacheDisabledAndEstimate(t *testing.T) {
	t.Parallel()
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("network must not be called when cache is disabled")
	}, 0)

	res := svc.BatchCacheBook(context.Background(), BuiltinSourceID, "710005", &Directory{
		BookID:   "710005",
		Chapters: []ChapterMeta{{ItemID: "1", Title: "第一章"}},
	}, BatchCacheOptions{}, nil)
	if !res.Finished || !errors.Is(res.Err, ErrCacheDisabled) {
		t.Fatalf("expected ErrCacheDisabled, got %+v", res)
	}

	if got := svc.EstimateBookCacheBytes(0); got != 0 {
		t.Fatalf("EstimateBookCacheBytes(0) = %d, want 0", got)
	}
	if got := svc.EstimateBookCacheBytes(-5); got != 0 {
		t.Fatalf("EstimateBookCacheBytes(-5) = %d, want 0", got)
	}
	if got := svc.EstimateBookCacheBytes(10); got != 10*(12<<10) {
		t.Fatalf("EstimateBookCacheBytes(10) = %d, want %d", got, 10*(12<<10))
	}
}

func TestExportBookTXTOrderAtomicAndEmpty(t *testing.T) {
	t.Parallel()
	const bookID = "710006"
	svc := newBatchTestService(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}, 50)

	dir := &Directory{
		BookID: bookID,
		Chapters: []ChapterMeta{
			{ItemID: "c1", Title: "第一章 启程", VolumeName: "第一卷 少年"},
			{ItemID: "c2", Title: "第二章 锁定", VolumeName: "第一卷 少年", Locked: true},
			{ItemID: "c3", Title: "第三章 未缓存", VolumeName: "第一卷 少年"},
			{ItemID: "c4", Title: "第四章 遇险", VolumeName: "第一卷 少年"},
			{ItemID: "c5", Title: "第五章 新篇", VolumeName: "第二卷 远行"},
		},
	}
	meta := BookSummary{BookID: bookID, Title: "长夜行", Author: "墨客"}
	outDir := t.TempDir()
	dst := filepath.Join(outDir, "book.txt")

	// 0 chapters cached -> ErrNoCachedChapters, no output or .part left behind.
	if n, err := svc.ExportBookTXT(BuiltinSourceID, bookID, meta, dir, dst); !errors.Is(err, ErrNoCachedChapters) || n != 0 {
		t.Fatalf("empty export = (%d, %v), want (0, ErrNoCachedChapters)", n, err)
	}
	for _, p := range []string{dst, dst + ".part"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s not to exist, stat err=%v", p, err)
		}
	}

	// Write chapters out of order to prove directory ordering is respected.
	for _, ch := range []*ChapterContent{
		{BookID: bookID, ItemID: "c5", Title: "第五章 新篇", Paragraphs: []string{"远行第一段。"}},
		{BookID: bookID, ItemID: "c2", Title: "第二章 锁定", Paragraphs: []string{"不应导出。"}},
		{BookID: bookID, ItemID: "c4", Title: "第四章 遇险", Paragraphs: []string{"  遇险第一段。 ", "", "遇险第二段。"}},
		{BookID: bookID, ItemID: "c1", Title: "第一章 启程", Paragraphs: []string{"启程第一段。", "启程第二段。"}},
	} {
		if err := svc.cache.PutChapter(BuiltinSourceID, bookID, ch.ItemID, ch); err != nil {
			t.Fatalf("PutChapter(%s): %v", ch.ItemID, err)
		}
	}

	exported, err := svc.ExportBookTXT(BuiltinSourceID, bookID, meta, dir, dst)
	if err != nil {
		t.Fatalf("ExportBookTXT: %v", err)
	}
	if exported != 3 {
		t.Fatalf("exported = %d, want 3", exported)
	}
	if _, err := os.Stat(dst + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leftover .part file after successful export: err=%v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	want := strings.Join([]string{
		"长夜行",
		"作者：墨客",
		"",
		"第一卷 少年",
		"",
		"第一章 启程",
		"",
		"启程第一段。",
		"",
		"启程第二段。",
		"",
		"第四章 遇险",
		"",
		"遇险第一段。",
		"",
		"遇险第二段。",
		"",
		"第二卷 远行",
		"",
		"第五章 新篇",
		"",
		"远行第一段。",
		"",
	}, "\n")
	if string(raw) != want {
		t.Fatalf("exported TXT mismatch:\ngot:\n%q\nwant:\n%q", string(raw), want)
	}

	// Atomic failure cleanup: when dstPath is an existing directory, os.Rename fails and .part is deleted.
	badDst := filepath.Join(outDir, "existing-dir")
	if err := os.Mkdir(badDst, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExportBookTXT(BuiltinSourceID, bookID, meta, dir, badDst); err == nil {
		t.Fatal("expected error when renaming over a directory")
	}
	if _, err := os.Stat(badDst + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("leftover .part file after rename error: err=%v", err)
	}
}

func TestSanitizeTXTFileName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
	}{
		{"", "novel"},
		{"   ...  ", "novel"},
		{`<>:"/\|?*`, "novel"},
		{"长夜行: 第一卷/测试?. ", "长夜行 第一卷测试"},
		{"hello\x00world\t\n\x7f", "helloworld"},
		{"trailing...", "trailing"},
		{"CON", "novel"},
		{"con", "novel"},
		{"PRN", "novel"},
		{"aux.txt", "novel"},
		{"NUL .backup", "novel"},
		{"COM1", "novel"},
		{"com9", "novel"},
		{"LPT1", "novel"},
		{"lpt9.part", "novel"},
		{"COM10", "COM10"},
		{"CONSOLE", "CONSOLE"},
		{strings.Repeat("书", 100), strings.Repeat("书", 80)},
		{strings.Repeat("a", 79) + ".b", strings.Repeat("a", 79)},
	}
	for _, tc := range cases {
		if got := SanitizeTXTFileName(tc.in); got != tc.want {
			t.Errorf("SanitizeTXTFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
