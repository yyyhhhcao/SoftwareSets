// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
)

func TestWebSearchFiltersAudiobooksAndStripsEm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/novel/channel/homepage/search/search/v1/" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("aid") != "13" || r.URL.Query().Get("q") != "斩神" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"has_more": true,
				"offset":   10,
				"ret_data": []map[string]any{
					{
						"book_id":             "6982529841564224526",
						"title":               "我在精神病院学<em>斩神</em>",
						"author":              "三九音域",
						"abstract":            "你是否想过，在霓虹璀璨的都市之下<em>潜藏</em>着危机。",
						"category":            "都市高武",
						"creation_status":     "0",
						"genre":               "0",
						"thumb_url":           "https://img.example/1.jpg",
						"score":               "9.8",
						"add_bookshelf_count": "1200000",
						"page_url":            "https://fanqienovel.com/page/6982529841564224526",
					},
					{
						"book_id": "9999999",
						"title":   "<em>斩神</em>（多人有声剧）",
						"author":  "某主播",
						"genre":   "4",
					},
				},
			},
		})
	}))
	defer srv.Close()

	cfg := DefaultConfig(t.TempDir())
	cfg.SearchBaseURL = srv.URL
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 20

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	res, err := svc.Search(context.Background(), "斩神", 0, 10)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("got %d items, want 1 (audiobook genre==4 filtered)", len(res.Items))
	}
	it := res.Items[0]
	if it.BookID != "6982529841564224526" || it.Title != "我在精神病院学斩神" {
		t.Fatalf("unexpected item: %+v", it)
	}
	if strings.Contains(it.Abstract, "<em>") {
		t.Fatalf("abstract kept raw HTML: %q", it.Abstract)
	}
	if !res.HasMore || res.Offset != 10 {
		t.Fatalf("unexpected pagination: has_more=%v offset=%d", res.HasMore, res.Offset)
	}
}

func TestDirectoryParseAnd24hTTLCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"allItemIds":     []string{"101", "102", "103"},
				"volumeNameList": []string{"第一卷"},
				"chapterListWithVolume": [][]map[string]any{
					{
						{"itemId": "101", "title": "第一章 开端", "needPay": 0, "isChapterLock": false, "volume_name": "第一卷", "realChapterOrder": 1, "firstPassTime": "1700000001"},
						{"itemId": "102", "title": "第二章 锁章", "needPay": 0, "isChapterLock": true, "volume_name": "第一卷", "realChapterOrder": 2, "firstPassTime": "1700000002"},
						{"itemId": "103", "title": "第三章 付费", "needPay": 1, "isChapterLock": false, "volume_name": "第一卷", "realChapterOrder": 3, "firstPassTime": "1700000003"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	// Web-path lock classification test: the app channel would shadow it.
	cfg.DisableAppChannel = true
	cfg.QPS = 100
	cfg.Burst = 20
	cfg.Now = func() time.Time { return now }

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dir1, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if dir1.Cached || len(dir1.Chapters) != 3 {
		t.Fatalf("unexpected first dir: cached=%v len=%d", dir1.Cached, len(dir1.Chapters))
	}
	if dir1.Chapters[1].LockReason != LockReasonWebSVIP || dir1.Chapters[2].LockReason != LockReasonPaid {
		t.Fatalf("unexpected lock classification: ch2=%+v ch3=%+v", dir1.Chapters[1], dir1.Chapters[2])
	}

	// Within 24h TTL -> served from disk cache.
	now = now.Add(23 * time.Hour)
	dir2, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if !dir2.Cached || hits.Load() != 1 {
		t.Fatalf("expected cache hit within 24h: cached=%v hits=%d", dir2.Cached, hits.Load())
	}

	// Past 24h TTL -> refetches from network.
	now = now.Add(2 * time.Hour)
	dir3, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if dir3.Cached || hits.Load() != 2 {
		t.Fatalf("expected refetch past 24h TTL: cached=%v hits=%d", dir3.Cached, hits.Load())
	}
}

func TestSSRBookDetailChapterLocksFontRotationAndRanks(t *testing.T) {
	headData := make([]byte, 54)
	binary.BigEndian.PutUint32(headData[0:4], 0x00010000)
	woffBytes := buildTestWOFF(t, 0x00010000, map[string][]byte{
		"head": headData,
		"name": bytes.Repeat([]byte("RotatedFont"), 8),
	}, true)

	var fontHits atomic.Int32
	var gotReaderCookie atomic.Value
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page/710001":
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"page":{"bookId":"710001","bookName":"\uE3E9\uE3EC\uE3EE","author":"作者\uE3E8","abstract":"简介<br>内容","thumbUri":"https://img/c.jpg","category":"玄幻","creationStatus":"1","status":"1","wordNumber":"123456","readCount":"99万","chapterTotal":2,"lastChapterItemId":"202","lastChapterTitle":"第二章","volumeNameList":["第一卷"],"chapterListWithVolume":[[{"itemId":"201","title":"第一章"}]]}};</script></html>`, srvURL, DefaultFontID)
		case "/reader/201":
			gotReaderCookie.Store(r.Header.Get("Cookie"))
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"201","title":"第一章 \uE3E9\uE3EC","bookName":"书名","author":"作者","order":1,"realChapterOrder":1,"nextItemId":"202","isChapterLock":false,"needPay":0,"content":"<p>\uE3E8\uE3E9\uE3EA<script>evil()</script></p><p>正常段落</p>"}}};</script></html>`, srvURL, DefaultFontID)
		case "/reader/202":
			// Locked web preview (SVIP required).
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"202","title":"第二章","order":2,"isChapterLock":true,"needPay":0,"content":"<p>前200字试读...</p><p>扫码下载APP免费读，SVIP网页畅读</p>"}}};</script></html>`)
		case "/reader/203":
			// Paid publication chapter.
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"203","title":"第三章","order":3,"isChapterLock":false,"needPay":0,"isPaidPublication":true,"content":"<p>付费试读</p>"}}};</script></html>`)
		case "/reader/204":
			// Rotated font ID (must NOT map with dc027189e0ba4cd!).
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/aabbccdd11223344.woff") format("woff")}</style><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"204","title":"第四章","order":4,"content":"<p>\uE3E8\uE3E9</p>"}}};</script></html>`, srvURL)
		case "/awesome-font/c/aabbccdd11223344.woff":
			fontHits.Add(1)
			_, _ = w.Write(woffBytes)
		case "/rank":
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"rank":{"book_list":[{"book_id":"710001","book_name":"\uE3E9\uE3EC","author":"\uE3E8作者"}],"readRankList":[{"book_id":"710002","book_name":"第二本","author":"乙"}],"newRankList":[],"rankCategoryTypeList":[{"id":"1","name":"男频\uE3E9","type":1}]}};</script></html>`, srvURL, DefaultFontID)
		case "/api/rank/recommend/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"has_more":  false,
					"book_list": []map[string]any{{"book_id": "710009", "book_name": "推荐小说", "author": "丙"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 50
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	svc.web.allowTestFontOrigin(srv.URL)

	if _, err := svc.SetAuthCookieString("sessionid=abc123; ignored=xyz"); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.BookDetail(context.Background(), "", "710001")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Title != "在家然" || detail.Author != "作者D" || detail.FontUnmapped || detail.WordCount != 123456 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	ch1, err := svc.Chapter(context.Background(), "", "710001", "201", false)
	if err != nil {
		t.Fatal(err)
	}
	if gotReaderCookie.Load() != "sessionid=abc123" {
		t.Fatalf("reader cookie = %v, want sessionid=abc123", gotReaderCookie.Load())
	}
	if ch1.FontUnmapped || ch1.Title != "第一章 在家" || len(ch1.Paragraphs) != 2 || ch1.Paragraphs[0] != "D在主" {
		t.Fatalf("unexpected ch1: %+v", ch1)
	}

	ch2, err := svc.Chapter(context.Background(), "", "710001", "202", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch2.Locked || ch2.LockReason != LockReasonWebSVIP {
		t.Fatalf("expected web_svip_required, got %+v", ch2)
	}
	// Verify locked chapter is not persisted in disk cache.
	if _, ok, _ := svc.cache.GetChapter("", "710001", "202"); ok {
		t.Fatal("locked preview should not be cached on disk")
	}

	ch3, err := svc.Chapter(context.Background(), "", "710001", "203", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch3.Locked || ch3.LockReason != LockReasonPaid {
		t.Fatalf("expected paid lock reason, got %+v", ch3)
	}

	ch4, err := svc.Chapter(context.Background(), "", "710001", "204", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch4.FontUnmapped || ch4.Paragraphs[0] != "\uE3E8\uE3E9" || !strings.HasSuffix(ch4.RawFontURL, "aabbccdd11223344.woff") {
		t.Fatalf("unexpected rotated font chapter: %+v", ch4)
	}

	ttf1, err := svc.FetchFontTTF(context.Background(), ch4.FontID, ch4.RawFontURL)
	if err != nil || !isRawSFNT(ttf1) {
		t.Fatalf("FetchFontTTF failed: err=%v len=%d", err, len(ttf1))
	}
	ttf2, err := svc.FetchFontTTF(context.Background(), ch4.FontID, ch4.RawFontURL)
	if err != nil || !bytes.Equal(ttf1, ttf2) || fontHits.Load() != 1 {
		t.Fatalf("expected cached TTF on second fetch: hits=%d err=%v", fontHits.Load(), err)
	}

	ranks, err := svc.Ranks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ranks.FontUnmapped || len(ranks.Boards) != 2 || ranks.Boards[0].Items[0].Title != "在家" || ranks.Boards[0].Items[0].Author != "D作者" {
		t.Fatalf("unexpected ranks: %+v", ranks)
	}

	// Discover falls back cleanly to web RecommendList when OHG is disabled.
	disc, err := svc.Discover(context.Background(), "")
	if err != nil || len(disc.Items) != 1 || disc.Items[0].Title != "推荐小说" {
		t.Fatalf("unexpected discover fallback: res=%+v err=%v", disc, err)
	}
}

func TestLimiterAndRetry429(t *testing.T) {
	// Token bucket burst=2, qps=20 => 3rd wait should take ~50ms.
	lim := NewHostLimiter(20, 2)
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := lim.Wait(ctx, "example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 35*time.Millisecond {
		t.Fatalf("expected rate-limit sleep >= 35ms, got %v", elapsed)
	}

	// Context cancel interrupts wait immediately.
	slow := NewHostLimiter(0.1, 1)
	_ = slow.Wait(ctx, "slow.example")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := slow.Wait(cctx, "slow.example"); err == nil {
		t.Fatal("expected deadline exceeded on cancelled Wait")
	}

	// parseRetryAfter honors seconds and caps at 10s.
	now := time.Now()
	if d := parseRetryAfter("3", now, maxRetryAfter); d != 3*time.Second {
		t.Fatalf("Retry-After 3s = %v", d)
	}
	if d := parseRetryAfter("999", now, maxRetryAfter); d != maxRetryAfter {
		t.Fatalf("Retry-After 999s not capped: %v", d)
	}

	// 429 then 503 then 200 succeeds within 2 retries.
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempts.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	resp, body, err := doWithRetryOpts(
		context.Background(),
		srv.Client(),
		nil,
		func() (*http.Request, error) {
			return http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		},
		1024,
		retryOptions{maxRetries: 2, baseDelay: 5 * time.Millisecond, maxRetry: 50 * time.Millisecond},
	)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok" || attempts.Load() != 3 {
		t.Fatalf("retry test failed: err=%v status=%v body=%q attempts=%d", err, resp, string(body), attempts.Load())
	}
}

func TestTopBookListRanksObjectShapeAndCategoryV2(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/author/misc/top_book_list/v1/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"has_more": true,
				"offset":   5,
				"book_list": []map[string]any{
					{
						"book_id":         "7617740782291651646",
						"book_name":       "骇夜：我在恐怖游戏里暴富",
						"author":          "阿一不是阿二",
						"category":        "悬疑脑洞",
						"creation_status": 1,
						"rank_score":      "9.5",
					},
				},
			})
		case "/rank":
			fmt.Fprintf(w, `<html><style>@font-face{src:url("https://lf6-awef.bytetos.com/obj/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"rank":{"serverRendered":true,"book_list":[{"bookId":"7676486220452482072","bookName":"书\uE3E9\uE3EC","author":"作者\uE3E8","abstract":"简介\uE3E9","creationStatus":"1","wordNumber":"343402","readCount":"0","read_count":"295960","thumbUri":"https://p3.example/1.jpg"}],"readRankList":null,"newRankList":null,"rankCategoryTypeList":{"female":[{"id":"1139","name":"古风\uE3E9"}],"male":[{"id":"1141","name":"西方奇幻"}]}}};</script></html>`, DefaultFontID)
		case "/page/7143038691944959011":
			catJSON := `[{"ObjectId":539,"Dim":10,"Name":"悬疑脑洞","Gender":2},{"ObjectId":540,"Name":"无限流"}]`
			payload := map[string]any{
				"page": map[string]any{
					"bookId":           "7143038691944959011",
					"bookName":         "十日终焉",
					"author":           "杀虫队队员",
					"category":         "",
					"categoryV2":       catJSON,
					"creationStatus":   "0",
					"wordNumber":       "3201288",
					"lastChapterTitle": "终章",
				},
			}
			b, _ := json.Marshal(payload)
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__ = %s;</script></html>`, b)
		case "/page/7143038691944959012":
			// Non-string categoryV2 array with PUA + unmapped lastChapterTitle.
			fmt.Fprintf(w, `<html><style>@font-face{src:url("https://lf6-awef.bytetos.com/obj/awesome-font/c/deadbeef1234567.woff")}</style><script>window.__INITIAL_STATE__ = {"page":{"bookId":"7143038691944959012","bookName":"测试","author":"甲","category":"","categoryV2":[{"Name":"分类\uE3E9"}],"lastChapterTitle":"尾章\uE3E8"}};</script></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 50
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	top, err := svc.TopBookList(context.Background(), 5, 0)
	if err != nil {
		t.Fatalf("TopBookList failed: %v", err)
	}
	if len(top.Items) != 1 || top.Items[0].Title != "骇夜：我在恐怖游戏里暴富" || top.Items[0].Score != "9.5" || !top.HasMore || top.NextOffset != 5 {
		t.Fatalf("unexpected TopBookList: %+v", top)
	}

	ranks, err := svc.Ranks(context.Background())
	if err != nil {
		t.Fatalf("Ranks failed: %v", err)
	}
	if ranks.SourceName != SourceWeb || ranks.FontUnmapped || len(ranks.Boards) != 1 || len(ranks.Boards[0].Items) != 1 {
		t.Fatalf("unexpected ranks: %+v", ranks)
	}
	rb := ranks.Boards[0].Items[0]
	if HasPUA(rb.Title) || HasPUA(rb.Author) || HasPUA(rb.Abstract) {
		t.Fatalf("PUA leaked in rank book: %+v", rb)
	}
	if rb.CreationStatus != "1" || rb.WordCount != 343402 || rb.ReadCount != "295960" || rb.Title != "书在家" || rb.Author != "作者D" {
		t.Fatalf("unexpected rank book fields: %+v", rb)
	}
	if len(ranks.Categories) != 2 || ranks.Categories[0].ID != "1141" || ranks.Categories[0].Type != 1 || ranks.Categories[1].ID != "1139" || ranks.Categories[1].Name != "古风在" || ranks.Categories[1].Type != 2 {
		t.Fatalf("unexpected rank categories: %+v", ranks.Categories)
	}

	det, err := svc.BookDetail(context.Background(), "", "7143038691944959011")
	if err != nil {
		t.Fatalf("BookDetail failed: %v", err)
	}
	if det.Category != "悬疑脑洞" {
		t.Fatalf("Category = %q, want 悬疑脑洞", det.Category)
	}
	if !json.Valid([]byte(det.CategoryV2)) {
		t.Fatalf("CategoryV2 should remain intact JSON: %q", det.CategoryV2)
	}

	det2, err := svc.BookDetail(context.Background(), "", "7143038691944959012")
	if err != nil {
		t.Fatalf("BookDetail(unmapped) failed: %v", err)
	}
	if !det2.FontUnmapped || det2.Category != "分类\uE3E9" {
		t.Fatalf("expected unmapped flag from categoryV2/lastChapterTitle: %+v", det2)
	}
}

func TestFetchFontTTFSSRFGuardAndRedirectBlock(t *testing.T) {
	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		_, _ = w.Write([]byte("secret"))
	}))
	defer evilSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilSrv.URL+"/aabbccdd.woff", http.StatusFound)
	}))
	defer redirSrv.Close()

	cfg := DefaultConfig(t.TempDir())
	cfg.DisableOHG = true
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	for _, raw := range []string{
		evilSrv.URL + "/aabbccdd.woff",
		"http://127.0.0.1:8080/aabbccdd.woff",
		"http://10.0.0.1/aabbccdd.woff",
		"http://169.254.169.254/latest/meta-data/",
		"https://evil.example/obj/awesome-font/c/aabbccdd.woff",
		"https://notbytetos.com/aabbccdd.woff",
	} {
		if _, err := svc.FetchFontTTF(context.Background(), "aabbccdd", raw); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("FetchFontTTF(%q): got err=%v, want ErrSSRFBlocked", raw, err)
		}
	}
	if evilHits.Load() != 0 {
		t.Fatalf("evil loopback server was hit %d times", evilHits.Load())
	}

	// Allowlisting redirSrv must still block redirects to another loopback port (evilSrv).
	svc.web.allowTestFontOrigin(redirSrv.URL)
	if _, err := svc.FetchFontTTF(context.Background(), "aabbccdd", redirSrv.URL+"/aabbccdd.woff"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected redirect to non-allowlisted loopback port blocked, got %v", err)
	}
	if evilHits.Load() != 0 {
		t.Fatalf("evil loopback server hit via redirect %d times", evilHits.Load())
	}
}

func TestSafeCheckRedirectStripsCredentialsAndBlocksDowngrade(t *testing.T) {
	// Cross-port redirect must strip Cookie and Authorization.
	var gotCookie, gotAuth string
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer dst.Close()

	var sameOriginCookie string
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cross":
			http.Redirect(w, r, dst.URL+"/land", http.StatusFound)
		case "/same":
			http.Redirect(w, r, "/same-land", http.StatusFound)
		case "/same-land":
			sameOriginCookie = r.Header.Get("Cookie")
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer src.Close()

	hc := NewHTTPClient(nil, 5*time.Second)
	defer hc.CloseIdleConnections()

	req, _ := http.NewRequest(http.MethodGet, src.URL+"/cross", nil)
	req.Header.Set("Cookie", "sessionid=secret")
	req.Header.Set("Authorization", "Bearer topsecret")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("cross redirect request failed: %v", err)
	}
	_ = resp.Body.Close()
	if gotCookie != "" || gotAuth != "" {
		t.Fatalf("credentials leaked across port redirect: cookie=%q auth=%q", gotCookie, gotAuth)
	}

	req2, _ := http.NewRequest(http.MethodGet, src.URL+"/same", nil)
	req2.Header.Set("Cookie", "sessionid=keepme")
	resp2, err := hc.Do(req2)
	if err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	_ = resp2.Body.Close()
	if sameOriginCookie != "sessionid=keepme" {
		t.Fatalf("same-origin cookie lost: got %q", sameOriginCookie)
	}

	// HTTPS -> HTTP downgrade refused.
	prevReq, _ := http.NewRequest(http.MethodGet, "https://fanqienovel.com/reader/1", nil)
	downReq, _ := http.NewRequest(http.MethodGet, "http://fanqienovel.com/reader/1", nil)
	if err := safeCheckRedirect(downReq, []*http.Request{prevReq}); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected HTTPS->HTTP downgrade refused with ErrInvalidURL, got %v", err)
	}

	// Subdomain redirect strips Cookie.
	subReq, _ := http.NewRequest(http.MethodGet, "https://sub.fanqienovel.com/x", nil)
	subReq.Header.Set("Cookie", "sessionid=secret")
	if err := safeCheckRedirect(subReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("subdomain redirect err: %v", err)
	}
	if subReq.Header.Get("Cookie") != "" {
		t.Fatalf("Cookie leaked to subdomain: %q", subReq.Header.Get("Cookie"))
	}

	// Bounce redirect back to origin after cross-origin hop still strips Cookie.
	bounceReq, _ := http.NewRequest(http.MethodGet, "https://fanqienovel.com/back", nil)
	bounceReq.Header.Set("Cookie", "sessionid=secret")
	if err := safeCheckRedirect(bounceReq, []*http.Request{prevReq, subReq}); err != nil {
		t.Fatalf("bounce redirect err: %v", err)
	}
	if bounceReq.Header.Get("Cookie") != "" {
		t.Fatalf("Cookie re-sent after cross-origin bounce: %q", bounceReq.Header.Get("Cookie"))
	}
}

func TestLimiterCancelRefundNaNAndRetryAfterOverflow(t *testing.T) {
	// NaN and Inf fall back to DefaultQPS.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5, 0} {
		lim := NewHostLimiter(bad, 0)
		if lim.qps != DefaultQPS || lim.burst != DefaultBurst {
			t.Fatalf("NewHostLimiter(%v, 0) = (qps=%v, burst=%v), want (%v, %d)", bad, lim.qps, lim.burst, DefaultQPS, DefaultBurst)
		}
	}

	// parseRetryAfter avoids int64 overflow on huge integer values.
	now := time.Now()
	for _, raw := range []string{"10000000000", "9223372037", "99999999999999999999999999"} {
		if d := parseRetryAfter(raw, now, maxRetryAfter); d != maxRetryAfter {
			t.Fatalf("parseRetryAfter(%q) = %v, want %v", raw, d, maxRetryAfter)
		}
	}

	// Already-cancelled ctx does not deduct tokens.
	fixed := now
	lim := NewHostLimiter(0.1, 1)
	lim.now = func() time.Time { return fixed }
	if err := lim.Wait(context.Background(), "api.example"); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 5; i++ {
		if err := lim.Wait(cancelled, "api.example"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	}
	lim.mu.Lock()
	toks := lim.buckets["api.example"].tokens
	lim.mu.Unlock()
	if toks < 0 {
		t.Fatalf("cancelled Wait drained tokens to %v", toks)
	}

	// Mid-wait cancellation refunds the reserved token.
	tctx, tcancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer tcancel()
	if err := lim.Wait(tctx, "api.example"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	lim.mu.Lock()
	toksAfter := lim.buckets["api.example"].tokens
	lim.mu.Unlock()
	if toksAfter < 0 {
		t.Fatalf("timed-out Wait failed to refund token: %v", toksAfter)
	}

	// sharedDefaultHTTPClient returns singleton client with CheckRedirect.
	c1 := sharedDefaultHTTPClient()
	c2 := sharedDefaultHTTPClient()
	if c1 == nil || c1 != c2 || c1.CheckRedirect == nil {
		t.Fatalf("expected shared default HTTP client with CheckRedirect")
	}
}

func TestOHGTransportUsesProxyLimiterAndRefusesCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "ttreq", Value: "v1"})
		w.Header().Set("X-Test", "ok")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	var proxyCalled atomic.Int32
	proxyFn := func(r *http.Request) (*url.URL, error) {
		proxyCalled.Add(1)
		return nil, nil
	}
	lim := NewHostLimiter(100, 10)
	tr := &ohgHTTPTransport{
		client:  NewHTTPClient(proxyFn, 5*time.Second),
		limiter: lim,
	}
	defer tr.client.CloseIdleConnections()

	// Credential headers are refused.
	if _, err := tr.Do(context.Background(), &sdk.Request{
		Method:  http.MethodGet,
		URL:     srv.URL,
		Headers: map[string]string{"Authorization": "Bearer secret"},
	}); !errors.Is(err, sdk.ErrAuthenticationRequired) {
		t.Fatalf("expected ErrAuthenticationRequired for Authorization, got %v", err)
	}
	if _, err := tr.Do(context.Background(), &sdk.Request{
		Method:  http.MethodGet,
		URL:     srv.URL,
		Headers: map[string]string{"Cookie": "sessionid=secret"},
	}); !errors.Is(err, sdk.ErrAuthenticationRequired) {
		t.Fatalf("expected ErrAuthenticationRequired for session Cookie, got %v", err)
	}

	// Normal anonymous request routes through ProxyFunc and HostLimiter.
	resp, err := tr.Do(context.Background(), &sdk.Request{
		Method: http.MethodGet,
		URL:    srv.URL + "/ping",
	})
	if err != nil || resp.StatusCode != 200 || resp.Headers["X-Test"] != "ok" || resp.Cookies["ttreq"] != "v1" {
		t.Fatalf("unexpected ohg transport response: resp=%+v err=%v", resp, err)
	}
	if proxyCalled.Load() == 0 {
		t.Fatal("expected ProxyFunc to be invoked by ohgHTTPTransport")
	}
	u, _ := url.Parse(srv.URL)
	lim.mu.Lock()
	_, seenHost := lim.buckets[strings.ToLower(u.Host)]
	lim.mu.Unlock()
	if !seenHost {
		t.Fatalf("expected HostLimiter to record host %q", u.Host)
	}

	// Service cache limit overflow guard.
	if _, err := cacheLimitMBToBytes(math.MaxInt); err == nil {
		t.Fatal("expected overflow error for math.MaxInt MB")
	}
	cfg := DefaultConfig(t.TempDir())
	cfg.DisableOHG = true
	cfg.CacheLimitMB = math.MaxInt
	if _, err := NewService(cfg); err == nil {
		t.Fatal("expected NewService to reject overflowing CacheLimitMB")
	}
	cfg.CacheLimitMB = 1
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.SetCacheLimitMB(math.MaxInt); err == nil {
		t.Fatal("expected SetCacheLimitMB to reject overflowing value")
	}
}

type stubOHGTransport struct {
	fn func(*sdk.Request) (*sdk.Response, error)
}

func (s stubOHGTransport) Do(_ context.Context, req *sdk.Request) (*sdk.Response, error) {
	return s.fn(req)
}

func TestPublicationListCategoryListAndCategoriesDefaultLanding(t *testing.T) {
	var seenGender []string
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/node/publication/list":
			if r.URL.Query().Get("page_index") == "1" {
				_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"total_count":3,"publication_list":[{"book_id":"6982529841564224528","book_name":"末页出版书","author":"作者丙","book_type":"社会现实","thumb_url":"http://p6-novel.byteimg.com/c.jpg"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"total_count":3,"publication_list":[{"book_id":"6982529841564224526","book_name":"我在精神病院学斩神","author":"三九音域","book_type":"都市脑洞","thumb_url":"https://p3-reading-sign.fqnovelpic.com/a.jpg"},{"book_id":"7237477741191236660","book_name":"以夏天的名义","author":"折枝桂w","book_type":"青春校园","thumb_url":"http://p6-novel.byteimg.com/b.jpg"}]}}`))
		case "/api/rank/recommend/list":
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"total":9,"list":[{"bookId":"7080092010052324352","bookName":"特工易冷","author":"骁骑校","category":"都市日常","thumbUri":"https://p9-novel-sign.byteimg.com/r.jpg"}]}}`))
		case "/api/author/book/category_list/v0/":
			seenGender = append(seenGender, r.URL.Query().Get("gender"))
			_, _ = w.Write([]byte(`{"code":0,"data":[{"category_id":1141,"label":"主分类","name":"西方奇幻"},{"category_id":1141,"label":"主分类","name":"西方奇幻"},{"category_id":68,"label":"主题","name":"末世"},{"category_id":1140,"label":"主分类","name":"东方仙侠"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer webSrv.Close()

	var frontCatID, landingCatID, landingGender string
	ohgTr := stubOHGTransport{fn: func(req *sdk.Request) (*sdk.Response, error) {
		u, _ := url.Parse(req.URL)
		switch u.Path {
		case "/service/2/device_register/":
			return &sdk.Response{StatusCode: 200, Body: []byte(`{"new_user":1,"device_id_str":"7100000000000001","install_id_str":"7100000000000002"}`)}, nil
		case "/reading/bookapi/new_category/front/v1/":
			frontCatID = u.Query().Get("category_id")
			return &sdk.Response{StatusCode: 200, Body: []byte(`{"code":0,"message":"SUCCESS","data":{"category_tab_config":{"tab_type_list":[8,1,0],"tab_name_list":["全部","男生","女生"],"default_tab":8}}}`)}, nil
		case "/reading/bookapi/new_category/landing/v1/":
			landingCatID = u.Query().Get("category_id")
			landingGender = u.Query().Get("query_gender")
			return &sdk.Response{StatusCode: 200, Body: []byte(`{"code":0,"message":"SUCCESS","data":{"offset":10,"has_more":true,"category":{"id":1,"name":"都市","description":""},"rule":{"book_status":[{"name":"全部","value":"2"},{"name":"完结","value":"0"}]},"book_info":[{"book_id":"7087519624329169951","book_name":"都市修仙测试","author":"作者A","category":"都市修真","word_number":"500000","thumb_url":"https://p3-reading-sign.fqnovelpic.com/d.jpg"}]}}`)}, nil
		default:
			return &sdk.Response{StatusCode: 404, Body: []byte(`{}`)}, nil
		}
	}}

	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = webSrv.URL
	cfg.HTTPClient = webSrv.Client()
	cfg.OHGTransport = ohgTr
	cfg.QPS = 100
	cfg.Burst = 100
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub0, err := svc.PublicationList(context.Background(), 0, 2)
	if err != nil {
		t.Fatalf("PublicationList(0) failed: %v", err)
	}
	if len(pub0.Items) != 2 || pub0.Items[0].Title != "我在精神病院学斩神" || pub0.Items[0].Category != "都市脑洞" || !pub0.HasMore || pub0.NextOffset != 1 {
		t.Fatalf("unexpected pub page 0: %+v", pub0)
	}
	pub1, err := svc.PublicationList(context.Background(), 1, 2)
	if err != nil {
		t.Fatalf("PublicationList(1) failed: %v", err)
	}
	if len(pub1.Items) != 1 || pub1.HasMore || pub1.NextOffset != 2 {
		t.Fatalf("unexpected pub page 1: %+v", pub1)
	}

	rec, err := svc.RecommendList(context.Background(), 1, 0)
	if err != nil {
		t.Fatalf("RecommendList failed: %v", err)
	}
	if len(rec.Items) != 1 || rec.Items[0].Title != "特工易冷" || !rec.HasMore {
		t.Fatalf("unexpected RecommendList: %+v", rec)
	}

	catsAll, err := svc.CategoryList(context.Background(), "8")
	if err != nil {
		t.Fatalf("CategoryList(8) failed: %v", err)
	}
	if len(catsAll) != 2 || catsAll[0].Value != "1141" || catsAll[0].Name != "西方奇幻" || catsAll[1].Value != "1140" {
		t.Fatalf("unexpected CategoryList(8): %+v", catsAll)
	}
	if _, err := svc.CategoryList(context.Background(), "1"); err != nil {
		t.Fatalf("CategoryList(1) failed: %v", err)
	}
	if len(seenGender) != 2 || seenGender[0] != "" || seenGender[1] != "1" {
		t.Fatalf("unexpected gender queries: %v", seenGender)
	}

	pg, err := svc.Categories(context.Background(), "")
	if err != nil {
		t.Fatalf("Categories(\"\") failed: %v", err)
	}
	if frontCatID != defaultNovelCategoryID || landingCatID != defaultNovelCategoryID || landingGender != "" {
		t.Fatalf("unexpected OHG calls: front=%q landing=%q gender=%q", frontCatID, landingCatID, landingGender)
	}
	if len(pg.Tabs) != 3 || ResolveDefaultCategoryTab(pg.Tabs, pg.DefaultTab) != "8" {
		t.Fatalf("unexpected tabs: %+v default=%d", pg.Tabs, pg.DefaultTab)
	}
	if len(pg.Filters) != 1 || len(pg.Items) != 1 || pg.Items[0].Title != "都市修仙测试" || !pg.HasMore || pg.NextOffset != 10 {
		t.Fatalf("unexpected merged CategoryPage: %+v", pg)
	}
}
