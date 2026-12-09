// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestCloudService(t *testing.T, srv *httptest.Server, now func() time.Time) *Service {
	t.Helper()
	cfg := DefaultConfig(t.TempDir())
	cfg.DisableOHG = true
	cfg.DisableAppChannel = true
	cfg.QPS = 1000
	cfg.Burst = 1000
	cfg.Now = now
	cfg.Secrets = NewMemorySecretStore()
	if srv != nil {
		cfg.WebBaseURL = srv.URL
		cfg.SearchBaseURL = srv.URL
		cfg.HTTPClient = srv.Client()
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func TestAuthVerifyWebSessionParsesDataIDAndAllowlist(t *testing.T) {
	parsed, err := ParseCookieString(
		"sessionid=s1; csrf_session_id=c1; passport_csrf_token_default=p1; Hm_lvt_123=drop; Hm_lpvt_123=drop; HMACCOUNT=drop; gfkadpd=drop",
	)
	if err != nil {
		t.Fatalf("ParseCookieString: %v", err)
	}
	if parsed["sessionid"] != "s1" || parsed["csrf_session_id"] != "c1" || parsed["passport_csrf_token_default"] != "p1" {
		t.Fatalf("missing allowlisted cookies: %+v", parsed)
	}
	for _, blocked := range []string{"Hm_lvt_123", "Hm_lpvt_123", "HMACCOUNT", "gfkadpd"} {
		if _, ok := parsed[blocked]; ok {
			t.Fatalf("analytics cookie %q must not be allowlisted", blocked)
		}
	}

	// CSRF cookies alone must not count as an authenticated session.
	csrfOnly, err := NewAuthManager(NewMemorySecretStore(), nil, nil, "", "", nil)
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	st, err := csrfOnly.SetCookieString("csrf_session_id=c1; passport_csrf_token_default=p1")
	if err != nil {
		t.Fatalf("SetCookieString csrf-only: %v", err)
	}
	if st.Authenticated || csrfOnly.CookieHeader() != "" {
		t.Fatalf("csrf-only cookies unexpectedly authenticated: %+v", st)
	}

	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reader/user/info" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if mode.Load() == 0 {
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"id":"99887766","name":"番茄读者","avatar":"https://example.com/a.png","isVip":true}}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"userId":"554433","nickname":"旧字段读者"}}`)
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, nil)
	if _, err := svc.SetAuthCookieString("sessionid=tok-secret; csrf_session_id=c1"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}
	got, err := svc.VerifyWebSession(context.Background())
	if err != nil {
		t.Fatalf("VerifyWebSession data.id: %v", err)
	}
	if !got.Authenticated || got.UserID != "99887766" || got.Nickname != "番茄读者" || !got.IsVIP {
		t.Fatalf("unexpected AuthStatus from data.id: %+v", got)
	}

	mode.Store(1)
	got2, err := svc.VerifyWebSession(context.Background())
	if err != nil {
		t.Fatalf("VerifyWebSession fallback userId: %v", err)
	}
	if got2.UserID != "554433" || got2.Nickname != "旧字段读者" {
		t.Fatalf("unexpected fallback AuthStatus: %+v", got2)
	}
}

func TestCloudShelfFetchAndHydrate(t *testing.T) {
	var multiCalls, simpleCalls atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Cookie"); !strings.Contains(got, "sessionid=valid-sess") {
			t.Errorf("%s missing Cookie header: %q", r.URL.Path, got)
		}
		if r.Header.Get("Referer") != srvURL+"/" {
			t.Errorf("%s Referer = %q, want %q", r.URL.Path, r.Header.Get("Referer"), srvURL+"/")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("%s Accept = %q", r.URL.Path, r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")

		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			if r.Method != http.MethodGet {
				t.Errorf("info method = %s", r.Method)
			}
			if r.URL.RawQuery != cloudShelfCommonQuery {
				t.Errorf("info query = %q, want %q", r.URL.RawQuery, cloudShelfCommonQuery)
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "SUCCESS",
				"data": {
					"book_shelf_info": [
						{"book_id":"7143038691944959011","book_type":0,"add_shelf_time":1796697462,"last_operate_time":1796697500,"modify_time":1796697500123,"asterisked":false},
						{"book_id":"7000000000000000002","book_type":"0","add_shelf_time":1796697000,"last_operate_time":1796697000,"modify_time":1796697000000},
						{"book_id":"7000000000000000003","book_type":1,"add_shelf_time":1796697000},
						{"book_id":"7000000000000000004","book_type":"2","add_shelf_time":1796697000}
					]
				}
			}`)
		case "/api/bookshelf/multidetail":
			multiCalls.Add(1)
			if r.Method != http.MethodPost || r.Header.Get("Origin") != srvURL || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("multidetail headers/method bad: method=%s origin=%q ct=%q", r.Method, r.Header.Get("Origin"), r.Header.Get("Content-Type"))
			}
			var req struct {
				Books []struct {
					BookID string `json:"book_id"`
					ItemID string `json:"item_id"`
				} `json:"books"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode multidetail req: %v", err)
			}
			if len(req.Books) != 2 || req.Books[0].BookID != "7143038691944959011" || req.Books[0].ItemID != "0" {
				t.Errorf("unexpected multidetail req: %+v", req.Books)
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "success",
				"data": {
					"detail_list": [
						{
							"book_id": "7143038691944959011",
							"book_name": "<b>十日终焉</b><script>x()</script>",
							"thumb_url": "https://img.example.com/1.jpg",
							"serial_count": "1496",
							"item_id": "9999999999999999999",
							"order": "1",
							"title": "第一章 不应写入阅读进度"
						}
					]
				}
			}`)
		case "/api/book/simple/info":
			simpleCalls.Add(1)
			if r.Method != http.MethodPost || r.Header.Get("Origin") != srvURL || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("simple/info headers/method bad: method=%s origin=%q ct=%q", r.Method, r.Header.Get("Origin"), r.Header.Get("Content-Type"))
			}
			var req struct {
				BookIDs []string `json:"book_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode simple/info req: %v", err)
			}
			if len(req.BookIDs) != 2 || req.BookIDs[1] != "7000000000000000002" {
				t.Errorf("unexpected simple/info req: %+v", req.BookIDs)
			}
			_, _ = io.WriteString(w, `{
				"code": 0,
				"message": "success",
				"data": {
					"bookList": [
						{
							"book_id": "7143038691944959011",
							"book_name": "备用名不覆盖",
							"author": "<em>杀虫队队员</em>",
							"book_type": "0",
							"genre": "0",
							"thumb_url": "https://img.example.com/fallback.jpg"
						},
						{
							"book_id": "7000000000000000002",
							"book_name": "三体I",
							"book_type": "0",
							"genre": "6",
							"thumb_url": "https://img.example.com/2.jpg"
						}
					]
				}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	svc := newTestCloudService(t, srv, nil)
	if _, err := svc.SetAuthCookieString("sessionid=valid-sess"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}

	items, err := svc.FetchCloudShelf(context.Background())
	if err != nil {
		t.Fatalf("FetchCloudShelf: %v", err)
	}
	if multiCalls.Load() != 1 || simpleCalls.Load() != 1 {
		t.Fatalf("expected 1 multidetail + 1 simple/info call, got %d / %d", multiCalls.Load(), simpleCalls.Load())
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 novel items (audio/video filtered out), got %d: %+v", len(items), items)
	}
	first := items[0]
	if first.BookID != "7143038691944959011" || first.SourceID != BuiltinSourceID || !first.InShelf {
		t.Fatalf("unexpected first item identity: %+v", first)
	}
	if first.Title != "十日终焉" || first.Author != "杀虫队队员" || first.CoverURL != "https://img.example.com/1.jpg" || first.ChapterTotal != 1496 {
		t.Fatalf("unexpected merged metadata: %+v", first)
	}
	if first.LastItemID != "" || first.LastOrder != 0 || first.LastTitle != "" {
		t.Fatalf("chapter 1 preview from multidetail leaked into reading progress: %+v", first)
	}
	if got := first.AddedAt.Unix(); got != 1796697462 {
		t.Fatalf("AddedAt.Unix() = %d, want 1796697462", got)
	}
	if got := first.UpdatedAt.UnixMilli(); got != 1796697500123 {
		t.Fatalf("UpdatedAt.UnixMilli() = %d, want 1796697500123", got)
	}
	second := items[1]
	if second.BookID != "7000000000000000002" || second.Title != "三体I" || second.CoverURL != "https://img.example.com/2.jpg" {
		t.Fatalf("unexpected second item from simple/info fallback: %+v", second)
	}
}

func TestCloudShelfBatchChunkingAndPartialHydration(t *testing.T) {
	var multiSizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-tt-agw-login", "1")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			var rows []string
			for i := 0; i < 55; i++ {
				rows = append(rows, fmt.Sprintf(`{"book_id":"%d","book_type":0,"add_shelf_time":1700000000}`, 7100000000+i))
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[`+strings.Join(rows, ",")+`]}}`)
		case "/api/bookshelf/multidetail":
			var req struct {
				Books []struct {
					BookID string `json:"book_id"`
				} `json:"books"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			multiSizes = append(multiSizes, len(req.Books))
			var details []string
			for _, b := range req.Books {
				details = append(details, fmt.Sprintf(`{"book_id":%q,"book_name":"书%s","serial_count":"10"}`, b.BookID, b.BookID[len(b.BookID)-2:]))
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"success","data":{"detail_list":[`+strings.Join(details, ",")+`]}}`)
		case "/api/book/simple/info":
			// Non-auth partial hydration failure: book IDs and multidetail fields must still persist with a warning.
			_, _ = io.WriteString(w, `{"code":5001,"message":"partial backend error","data":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTestCloudService(t, srv, nil)
	if _, err := svc.SetAuthCookieString("sessionid=valid-sess"); err != nil {
		t.Fatalf("SetAuthCookieString: %v", err)
	}
	res, err := svc.SyncCloudShelf(context.Background())
	if err != nil {
		t.Fatalf("SyncCloudShelf partial hydration should succeed with warnings, got err: %v", err)
	}
	if len(multiSizes) != 2 || multiSizes[0] != 50 || multiSizes[1] != 5 {
		t.Fatalf("expected chunk sizes [50 5], got %v", multiSizes)
	}
	if res.Added != 55 || res.Total != 55 || len(res.Warnings) != 2 {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if got := len(svc.ListShelf()); got != 55 {
		t.Fatalf("ListShelf len = %d, want 55", got)
	}
}

func TestCloudShelfEmptyVsUnauthNoLocalWipe(t *testing.T) {
	var respMode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/info/v:version/":
			switch respMode.Load() {
			case 0: // unauth 101119
				w.Header().Set("x-tt-agw-login", "0")
				_, _ = io.WriteString(w, `{"code":101119,"message":"BOOKSHELF_GET_ERROR","data":null}`)
			case 1: // unauth via gateway header despite code 0
				w.Header().Set("x-tt-agw-login", "0")
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
			case 2: // list ok, hydration returns code -1 "请先登录"
				w.Header().Set("x-tt-agw-login", "1")
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[{"book_id":"7143038691944959011","book_type":0}]}}`)
			case 3: // verified empty cloud shelf
				w.Header().Set("x-tt-agw-login", "1")
				_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":{"book_shelf_info":[]}}`)
			}
		case "/api/bookshelf/multidetail":
			_, _ = io.WriteString(w, `{"code":-1,"message":"请先登录","data":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	svc := newTestCloudService(t, srv, func() time.Time { return now })

	if _, err := svc.AddToShelf(ShelfItem{BookID: "7143038691944959011", SourceID: BuiltinSourceID, Title: "未读内置书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddToShelf(ShelfItem{BookID: "7000000000000000099", SourceID: BuiltinSourceID, Title: "已读内置书"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetProgress(ShelfItem{BookID: "7000000000000000099", SourceID: BuiltinSourceID, LastItemID: "901", LastOrder: 5, LastReadAt: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddToShelf(ShelfItem{BookID: "custom-1", SourceID: "my-src", Title: "自定义书源书"}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		mode int32
	}{
		{"code 101119", 0},
		{"gateway header 0", 1},
		{"hydration code -1 login", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.SetAuthCookieString("sessionid=super-secret-cookie"); err != nil {
				t.Fatal(err)
			}
			respMode.Store(tc.mode)
			_, err := svc.SyncCloudShelf(context.Background())
			if !errors.Is(err, ErrSessionExpired) {
				t.Fatalf("got err=%v, want ErrSessionExpired", err)
			}
			if strings.Contains(err.Error(), "super-secret-cookie") {
				t.Fatalf("cookie leaked in error: %v", err)
			}
			if !svc.AuthStatus().Expired {
				t.Fatalf("expected auth marked expired, got %+v", svc.AuthStatus())
			}
			if got := len(svc.ListShelf()); got != 3 {
				t.Fatalf("local shelf mutated on unauth error: len=%d, want 3", got)
			}
		})
	}

	// Verified code: 0 empty shelf removes unread built-in, demotes read built-in to history, keeps custom book.
	if _, err := svc.SetAuthCookieString("sessionid=fresh-sess"); err != nil {
		t.Fatal(err)
	}
	respMode.Store(3)
	res, err := svc.SyncCloudShelf(context.Background())
	if err != nil {
		t.Fatalf("empty cloud sync failed: %v", err)
	}
	if res.Added != 0 || res.Removed != 2 || res.Kept != 0 || res.Total != 0 {
		t.Fatalf("unexpected empty sync counts: %+v", res)
	}
	shelf := svc.ListShelf()
	if len(shelf) != 1 || shelf[0].SourceID != "my-src" || shelf[0].BookID != "custom-1" {
		t.Fatalf("expected only custom book left on shelf, got %+v", shelf)
	}
	if _, ok := svc.GetShelfItem(BuiltinSourceID, "7143038691944959011"); ok {
		t.Fatal("expected unread built-in book deleted after removal from cloud")
	}
	hist, ok := svc.GetShelfItem(BuiltinSourceID, "7000000000000000099")
	if !ok || hist.InShelf || hist.LastItemID != "901" || hist.LastOrder != 5 {
		t.Fatalf("expected read built-in book preserved as history, got ok=%v item=%+v", ok, hist)
	}
}

func TestCloudShelfAddAndRemoveContracts(t *testing.T) {
	fixedNow := time.UnixMilli(1796697462210).UTC()
	var addAttempts atomic.Int32
	var mode atomic.Int32 // 0=ok (first add returns 502 to test retry body replay), 1=101108 unauth, 2=100103 error, 3=HTTP 401
	var gotAddBody, gotDelBody map[string]any
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("%s method = %s, want POST", r.URL.Path, r.Method)
		}
		if r.URL.RawQuery != cloudShelfCommonQuery {
			t.Errorf("%s query = %q, want %q", r.URL.Path, r.URL.RawQuery, cloudShelfCommonQuery)
		}
		if r.Header.Get("Origin") != srvURL || r.Header.Get("Referer") != srvURL+"/" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s headers mismatch: origin=%q referer=%q ct=%q", r.URL.Path, r.Header.Get("Origin"), r.Header.Get("Referer"), r.Header.Get("Content-Type"))
		}
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")

		switch mode.Load() {
		case 1:
			_, _ = io.WriteString(w, `{"code":101108,"message":"无用户信息","data":null}`)
			return
		case 2:
			_, _ = io.WriteString(w, `{"code":100103,"message":"PARAM_INVALID","data":null}`)
			return
		case 3:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/reading/bookapi/bookshelf/add/v:version":
			if addAttempts.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			gotAddBody = nil
			if err := json.Unmarshal(raw, &gotAddBody); err != nil {
				t.Errorf("unmarshal add body on retry: %v raw=%q", err, string(raw))
			}
			_, _ = io.WriteString(w, `{"identify_data":null,"code":0,"message":"SUCCESS","data":null}`)
		case "/reading/bookapi/bookshelf/delete/v:version":
			gotDelBody = nil
			if err := json.Unmarshal(raw, &gotDelBody); err != nil {
				t.Errorf("unmarshal delete body: %v raw=%q", err, string(raw))
			}
			_, _ = io.WriteString(w, `{"code":0,"message":"SUCCESS","data":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	svc := newTestCloudService(t, srv, func() time.Time { return fixedNow })
	if _, err := svc.SetAuthCookieString("sessionid=tok"); err != nil {
		t.Fatal(err)
	}

	// Reject non-numeric/invalid IDs before sending any HTTP request.
	for _, bad := range []string{"", "abc", "7143/038", "book-1"} {
		if err := svc.AddCloudShelf(context.Background(), bad); !errors.Is(err, ErrInvalidID) {
			t.Fatalf("AddCloudShelf(%q) err=%v, want ErrInvalidID", bad, err)
		}
		if err := svc.RemoveCloudShelf(context.Background(), bad); !errors.Is(err, ErrInvalidID) {
			t.Fatalf("RemoveCloudShelf(%q) err=%v, want ErrInvalidID", bad, err)
		}
	}
	if addAttempts.Load() != 0 {
		t.Fatalf("invalid IDs triggered HTTP calls: %d", addAttempts.Load())
	}

	// Verify Add payload verbatim (including retry body replay after HTTP 502).
	if err := svc.AddCloudShelf(context.Background(), "7143038691944959011"); err != nil {
		t.Fatalf("AddCloudShelf: %v", err)
	}
	if addAttempts.Load() != 2 {
		t.Fatalf("expected 2 add attempts (502 -> 200), got %d", addAttempts.Load())
	}
	if len(gotAddBody) != 2 || gotAddBody["add_book_source"] != float64(0) {
		t.Fatalf("unexpected add top-level payload: %#v", gotAddBody)
	}
	addIDs, ok := gotAddBody["identify_data"].([]any)
	if !ok || len(addIDs) != 1 {
		t.Fatalf("unexpected add identify_data: %#v", gotAddBody["identify_data"])
	}
	addRow := addIDs[0].(map[string]any)
	if addRow["book_id"] != "7143038691944959011" || addRow["book_type"] != float64(0) ||
		addRow["asterisked"] != false || int64(addRow["modify_time"].(float64)) != fixedNow.UnixMilli() {
		t.Fatalf("add identify_data row mismatch: %#v", addRow)
	}

	// Verify Delete payload verbatim (no add_book_source).
	if err := svc.RemoveCloudShelf(context.Background(), "7143038691944959011"); err != nil {
		t.Fatalf("RemoveCloudShelf: %v", err)
	}
	if len(gotDelBody) != 1 {
		t.Fatalf("delete payload should contain only identify_data, got %#v", gotDelBody)
	}
	delRow := gotDelBody["identify_data"].([]any)[0].(map[string]any)
	if delRow["book_id"] != "7143038691944959011" || delRow["book_type"] != float64(0) ||
		delRow["asterisked"] != false || int64(delRow["modify_time"].(float64)) != fixedNow.UnixMilli() {
		t.Fatalf("delete identify_data row mismatch: %#v", delRow)
	}

	// Non-zero error code returns descriptive error without expiring session.
	mode.Store(2)
	err := svc.AddCloudShelf(context.Background(), "7143038691944959011")
	if err == nil || errors.Is(err, ErrSessionExpired) || !strings.Contains(err.Error(), "100103") {
		t.Fatalf("unexpected non-zero add err: %v", err)
	}
	if svc.AuthStatus().Expired {
		t.Fatal("non-auth error code 100103 must not mark session expired")
	}

	// Unauth 101108 marks session expired and returns ErrSessionExpired.
	mode.Store(1)
	if err := svc.RemoveCloudShelf(context.Background(), "7143038691944959011"); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("code 101108 err=%v, want ErrSessionExpired", err)
	}
	if !svc.AuthStatus().Expired {
		t.Fatal("code 101108 should mark session expired")
	}

	// HTTP 401 marks session expired.
	if _, err := svc.SetAuthCookieString("sessionid=tok2"); err != nil {
		t.Fatal(err)
	}
	mode.Store(3)
	if err := svc.AddCloudShelf(context.Background(), "7143038691944959011"); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("HTTP 401 err=%v, want ErrSessionExpired", err)
	}
	if !svc.AuthStatus().Expired {
		t.Fatal("HTTP 401 should mark session expired")
	}
}

func TestStoreMergeCloudShelf(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	st, err := NewStore(t.TempDir(), func() time.Time { return base })
	if err != nil {
		t.Fatal(err)
	}

	olderCloudAdd := base.Add(-48 * time.Hour)
	localReadAt := base.Add(-2 * time.Hour)

	// Kept built-in book with rich local metadata and reading progress.
	if _, err := st.AddToShelf(ShelfItem{
		BookID:   "1001",
		SourceID: BuiltinSourceID,
		Title:    "旧标题",
		Author:   "本地作者",
		Category: "悬疑",
		AddedAt:  base.Add(-24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProgress(ShelfItem{
		BookID:         "1001",
		SourceID:       BuiltinSourceID,
		LastItemID:     "ch-10",
		LastTitle:      "第十章",
		LastOrder:      10,
		ParagraphIndex: 7,
		ScrollOffset:   0.42,
		LastReadAt:     localReadAt,
	}); err != nil {
		t.Fatal(err)
	}

	// Removed built-in book WITH reading history -> kept with InShelf=false.
	if _, err := st.AddToShelf(ShelfItem{BookID: "1002", SourceID: BuiltinSourceID, Title: "已读被移出"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProgress(ShelfItem{BookID: "1002", SourceID: BuiltinSourceID, LastItemID: "ch-2", LastOrder: 2, LastReadAt: localReadAt}); err != nil {
		t.Fatal(err)
	}

	// Removed built-in book WITHOUT reading history, WITH bookmark -> kept with InShelf=false, bookmark untouched.
	if _, err := st.AddToShelf(ShelfItem{BookID: "1003", SourceID: BuiltinSourceID, Title: "有书签被移出"}); err != nil {
		t.Fatal(err)
	}
	bm, err := st.AddBookmark(Bookmark{BookID: "1003", SourceID: BuiltinSourceID, ItemID: "ch-1", ParagraphIndex: 3, Snippet: "重要片段"})
	if err != nil {
		t.Fatal(err)
	}

	// Removed built-in book WITHOUT reading history or bookmarks -> deleted.
	if _, err := st.AddToShelf(ShelfItem{BookID: "1004", SourceID: BuiltinSourceID, Title: "未读被移出"}); err != nil {
		t.Fatal(err)
	}

	// History-only built-in book re-added by cloud -> flips InShelf=true, preserves progress.
	if _, err := st.SetProgress(ShelfItem{
		BookID:         "1005",
		SourceID:       BuiltinSourceID,
		Title:          "历史回归",
		LastItemID:     "ch-8",
		LastOrder:      8,
		ParagraphIndex: 4,
		ScrollOffset:   0.75,
		LastReadAt:     localReadAt,
	}); err != nil {
		t.Fatal(err)
	}

	// Custom source book -> MUST remain completely untouched.
	if _, err := st.AddToShelf(ShelfItem{BookID: "ext-42", SourceID: "custom-src", Title: "第三方书", Author: "外部作者"}); err != nil {
		t.Fatal(err)
	}

	added, removed, kept, err := st.MergeCloudShelf([]ShelfItem{
		{
			BookID:       "1001",
			SourceID:     BuiltinSourceID,
			Title:        "新标题",
			CoverURL:     "https://img.example.com/1001.jpg",
			ChapterTotal: 320,
			AddedAt:      olderCloudAdd,
			// Even if a caller passed bogus progress, local progress must win.
			LastItemID: "ch-1",
			LastOrder:  1,
		},
		{
			BookID:   "1005",
			SourceID: BuiltinSourceID,
			Title:    "历史回归（新版）",
		},
		{
			BookID:       "1006",
			SourceID:     BuiltinSourceID,
			Title:        "云端新书",
			ChapterTotal: 88,
			AddedAt:      olderCloudAdd,
		},
		// Custom source row in cloud slice must be ignored.
		{
			BookID:   "ext-ignored",
			SourceID: "custom-src",
			Title:    "不应合入",
		},
	})
	if err != nil {
		t.Fatalf("MergeCloudShelf: %v", err)
	}
	if added != 2 || removed != 3 || kept != 1 {
		t.Fatalf("counts = (added=%d removed=%d kept=%d), want (2, 3, 1)", added, removed, kept)
	}

	it1, ok := st.GetShelfItem(BuiltinSourceID, "1001")
	if !ok || !it1.InShelf || it1.Title != "新标题" || it1.Author != "本地作者" || it1.Category != "悬疑" || it1.ChapterTotal != 320 {
		t.Fatalf("kept book metadata wrong: %+v", it1)
	}
	if it1.LastItemID != "ch-10" || it1.LastTitle != "第十章" || it1.LastOrder != 10 || it1.ParagraphIndex != 7 || it1.ScrollOffset != 0.42 || !it1.LastReadAt.Equal(localReadAt) {
		t.Fatalf("kept book reading progress overwritten: %+v", it1)
	}
	if !it1.AddedAt.Equal(olderCloudAdd) {
		t.Fatalf("expected older cloud AddedAt %v, got %v", olderCloudAdd, it1.AddedAt)
	}

	it2, ok := st.GetShelfItem(BuiltinSourceID, "1002")
	if !ok || it2.InShelf || it2.LastItemID != "ch-2" || !it2.LastReadAt.Equal(localReadAt) {
		t.Fatalf("removed read book should stay as history: ok=%v %+v", ok, it2)
	}

	it3, ok := st.GetShelfItem(BuiltinSourceID, "1003")
	if !ok || it3.InShelf {
		t.Fatalf("removed bookmarked book should stay with InShelf=false: ok=%v %+v", ok, it3)
	}
	bms := st.ListBookmarks(BuiltinSourceID, "1003")
	if len(bms) != 1 || bms[0].ID != bm.ID || bms[0].Snippet != "重要片段" {
		t.Fatalf("bookmarks were mutated: %+v", bms)
	}

	if _, ok := st.GetShelfItem(BuiltinSourceID, "1004"); ok {
		t.Fatal("unread unbookmarked removed book should have been deleted")
	}

	it5, ok := st.GetShelfItem(BuiltinSourceID, "1005")
	if !ok || !it5.InShelf || it5.Title != "历史回归（新版）" || it5.LastItemID != "ch-8" || it5.ParagraphIndex != 4 || it5.ScrollOffset != 0.75 {
		t.Fatalf("re-added history book wrong: ok=%v %+v", ok, it5)
	}

	it6, ok := st.GetShelfItem(BuiltinSourceID, "1006")
	if !ok || !it6.InShelf || it6.Title != "云端新书" || it6.ChapterTotal != 88 {
		t.Fatalf("newly added cloud book wrong: ok=%v %+v", ok, it6)
	}

	ext, ok := st.GetShelfItem("custom-src", "ext-42")
	if !ok || !ext.InShelf || ext.Title != "第三方书" {
		t.Fatalf("custom source book was touched: ok=%v %+v", ok, ext)
	}
	if _, ok := st.GetShelfItem("custom-src", "ext-ignored"); ok {
		t.Fatal("custom source entry from cloud slice must be ignored")
	}

	// Verify persistence round-trip from disk.
	reloaded, err := NewStore(filepath.Dir(st.path), nil)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	if len(reloaded.ListShelf()) != 4 {
		t.Fatalf("reloaded shelf len = %d, want 4 (1001,1005,1006,ext-42)", len(reloaded.ListShelf()))
	}
}
