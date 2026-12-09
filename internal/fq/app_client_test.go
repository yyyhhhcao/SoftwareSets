// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

// Offline end-to-end test of the anonymous app channel: a fake fanqie app API
// that really registers devices, encrypts chapter content with the key it
// hands out, and answers reader/full with crypt_status flips. It exercises the
// client signing, key negotiation, decryption and directory mapping without
// touching the network.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAppServer struct {
	t *testing.T

	mu             sync.Mutex
	contentKey     []byte
	keyRegistered  bool
	sawGorgon      bool
	sawMedusa      bool
	readerRequests int
	paidBook       bool
	webDetailHTML  string
	webSearchJSON  string
	lastSearchQ    string
	lastSearchTab  string
}

func newFakeAppServer(t *testing.T) (*fakeAppServer, *httptest.Server) {
	f := &fakeAppServer{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/service/2/device_register/", f.register)
	mux.HandleFunc("/reading/crypt/registerkey", f.registerKey)
	mux.HandleFunc("/reading/reader/full/v", f.readerFull)
	mux.HandleFunc("/reading/bookapi/directory/all_items/v", f.directory)
	mux.HandleFunc("/reading/bookapi/search/tab/v", f.searchTab)
	mux.HandleFunc("/page/", f.webDetail)
	mux.HandleFunc("/api/novel/channel/homepage/search/search/v1/", f.webSearch)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeAppServer) register(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) < 64 {
		f.t.Errorf("register body too short: %v len=%d", err, len(body))
	}
	// tt-data magic + prefix
	if !bytes.Equal(body[:2], []byte{0x74, 0x63}) {
		f.t.Errorf("register body missing tt-data magic: %x", body[:2])
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/octet-stream") {
		f.t.Errorf("register content-type = %q", r.Header.Get("Content-Type"))
	}
	if r.Header.Get("log-encode-type") != "gzip" {
		f.t.Errorf("log-encode-type = %q", r.Header.Get("log-encode-type"))
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Add("Set-Cookie", "ttreq=1%3Afake-token; Path=/")
	w.Header().Add("Set-Cookie", "store-region=cn-bj; Path=/")
	w.Header().Add("Set-Cookie", "store-region-src=uid; Path=/")
	fmt.Fprint(w, `{"device_id_str":"987654321012345678","install_id_str":"876543210987654321","device_id":987654321012345678,"install_id":876543210987654321}`)
}

func (f *fakeAppServer) checkSignHeaders(r *http.Request) {
	q := r.URL.Query()
	if q.Get("iid") != "876543210987654321" {
		f.t.Errorf("iid = %q", q.Get("iid"))
	}
	if q.Get("device_id") != "987654321012345678" {
		f.t.Errorf("device_id = %q", q.Get("device_id"))
	}
	if q.Get("aid") != appAid {
		f.t.Errorf("aid = %q", q.Get("aid"))
	}
	if q.Get("ts") == "" || q.Get("_rticket") == "" {
		f.t.Errorf("ts/_rticket missing")
	}
	f.mu.Lock()
	if len(r.Header.Get("x-gorgon")) >= 40 {
		f.sawGorgon = true
	}
	if len(r.Header.Get("x-medusa")) > 100 {
		f.sawMedusa = true
	}
	f.mu.Unlock()
	if !strings.Contains(r.Header.Get("Cookie"), "install_id=876543210987654321") {
		f.t.Errorf("guest cookie missing install_id: %q", r.Header.Get("Cookie"))
	}
}

func (f *fakeAppServer) registerKey(w http.ResponseWriter, r *http.Request) {
	f.checkSignHeaders(r)
	var payload struct {
		Content string `json:"content"`
		Keyver  int64  `json:"keyver"`
	}
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &payload); err != nil {
		f.t.Errorf("registerkey payload not json: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(payload.Content)
	if err != nil || len(raw) != 32 {
		f.t.Errorf("registerkey content len = %d err=%v", len(raw), err)
	}
	iv, ct := raw[:16], raw[16:]
	key := mustHexFQ(registerContentKeyStatic)
	plain, err := aesCBCCrypt(false, key, iv, ct)
	if err != nil {
		f.t.Errorf("registerkey decrypt: %v", err)
	}
	if len(plain) != 16 {
		f.t.Errorf("registerkey plain len=%d", len(plain))
	}
	var did int64
	for i := 0; i < 8; i++ {
		did |= int64(plain[i]) << uint(8*i)
	}
	if did != 987654321012345678 {
		f.t.Errorf("registerkey device id = %d", did)
	}
	// 生成内容密钥并以服务端格式回发。
	f.mu.Lock()
	f.contentKey = mustHexFQ("0123456789abcdeffedcba9876543210")
	ck := f.contentKey
	f.keyRegistered = true
	f.mu.Unlock()
	ckIV := make([]byte, 16)
	for i := range ckIV {
		ckIV[i] = byte(i + 1)
	}
	ckCipher, err := aesCBCCrypt(true, key, ckIV, pkcs7Pad(ck))
	if err != nil {
		f.t.Errorf("content key encrypt: %v", err)
	}
	resp := map[string]any{
		"data": map[string]any{
			"key":    base64.StdEncoding.EncodeToString(append(ckIV, ckCipher...)),
			"keyver": 0,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func gzipBytes(data []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(data)
	_ = w.Close()
	return buf.Bytes()
}

func (f *fakeAppServer) encryptChapter(markup []byte) string {
	f.mu.Lock()
	ck := f.contentKey
	f.mu.Unlock()
	if ck == nil {
		return "Invalid"
	}
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = byte(0xa0 + i)
	}
	plain := pkcs7Pad(gzipBytes(markup))
	ct, err := aesCBCCrypt(true, ck, iv, plain)
	if err != nil {
		f.t.Errorf("chapter encrypt: %v", err)
	}
	return base64.StdEncoding.EncodeToString(append(iv, ct...))
}

func (f *fakeAppServer) readerFull(w http.ResponseWriter, r *http.Request) {
	f.checkSignHeaders(r)
	f.mu.Lock()
	f.readerRequests++
	n := f.readerRequests
	registered := f.keyRegistered
	f.mu.Unlock()

	itemID := r.URL.Query().Get("item_id")
	needPay := 0
	if f.paidBook && itemID != "prewarm" {
		needPay = 1
	}
	novel := map[string]any{
		"book_id":            r.URL.Query().Get("book_id"),
		"item_id":            itemID,
		"book_name":          "测试之书",
		"author":             "匿名作者",
		"title":              "第" + itemID + "章",
		"order":              1,
		"real_chapter_order": 1,
		"pre_item_id":        "100",
		"next_item_id":       "102",
		"need_pay":           needPay,
	}
	if f.paidBook {
		// 付费章：只发试读段；未注册密钥时同样先给占位。
		content := f.encryptChapter([]byte("<p>试读第一段</p>"))
		crypt := int64(0)
		if !registered && n == 1 {
			content = "Invalid"
			crypt = 2
		}
		resp := map[string]any{
			"data": map[string]any{
				"title":           "付费章",
				"content":         content,
				"crypt_status":    crypt,
				"compress_status": 1,
				"free_para_nums":  1,
				"paragraphs_num":  30,
				"novel_data":      novel,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	if n == 1 && !registered {
		// 首轮未注册密钥：crypt_status=2 + Invalid 占位。
		resp := map[string]any{
			"data": map[string]any{
				"title":        "占位",
				"content":      "Invalid",
				"crypt_status": 2,
				"novel_data":   novel,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	markup := `<p>第一段：他醒来了。</p><p>第二段：窗外在下&amp;雨。</p><p>第三段结尾。</p>`
	resp := map[string]any{
		"data": map[string]any{
			"title":           "测试章节",
			"content":         f.encryptChapter([]byte(markup)),
			"crypt_status":    0,
			"compress_status": 1,
			"paragraphs_num":  3,
			"novel_data":      novel,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeAppServer) directory(w http.ResponseWriter, r *http.Request) {
	f.checkSignHeaders(r)
	resp := map[string]any{
		"data": map[string]any{
			"item_data_list": []map[string]any{
				{"item_id": "100", "title": "第一章", "volume_name": "正文", "first_pass_time": 1700000000},
				{"item_id": "101", "title": "第二章", "volume_name": "正文", "first_pass_time": 1700000100},
				{"item_id": "102", "title": "第三章", "volume_name": "正文", "first_pass_time": 1700000200},
			},
			"book_info": map[string]any{
				"book_id":             r.URL.Query().Get("book_id"),
				"book_name":           "测试之书",
				"author":              "匿名作者",
				"abstract":            "短简介",
				"book_abstract_v2":    "完整<em>简介</em>内容",
				"thumb_url":           "https://img.example.com/cover.heic",
				"category_v2":         `[{"Name":"都市脑洞"}]`,
				"creation_status":     1,
				"update_status":       "连载中",
				"word_number":         123456,
				"serial_count":        3,
				"score":               "9.4",
				"read_cnt_text":       "12.3万人正在读",
				"add_bookshelf_count": 4567,
				"tags":                "都市,脑洞",
				"vip_book":            0,
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeAppServer) searchTab(w http.ResponseWriter, r *http.Request) {
	f.checkSignHeaders(r)
	q := r.URL.Query()
	f.mu.Lock()
	f.lastSearchQ = q.Get("query")
	f.lastSearchTab = q.Get("tab_type")
	f.mu.Unlock()
	resp := map[string]any{
		"data": map[string]any{
			"search_tabs": []map[string]any{
				{
					"tab_type": 1,
					"title":    "综合",
					"data": []map[string]any{
						{"book_data": []map[string]any{{"book_id": "wrong", "book_name": "综合条目"}}},
					},
				},
				{
					"tab_type": 3,
					"title":    "书籍",
					"has_more": true,
					"offset":   20,
					"data": []map[string]any{
						{
							"book_data": []map[string]any{
								{
									"book_id":          "7143038691944959011",
									"book_name":        "<em>十日</em>终焉",
									"author":           "杀虫队队员",
									"book_abstract_v2": "完整悬疑简介",
									"category":         "悬疑脑洞",
									"word_number":      2800000,
									"score":            9.8,
									"creation_status":  0,
									"thumb_url":        "https://img.example.com/srz.heic",
								},
							},
						},
						{
							"cell_data": []map[string]any{
								{
									"bookData": []map[string]any{
										// Duplicate book_id should be deduplicated.
										{"book_id": "7143038691944959011", "book_name": "十日终焉"},
										{"book_id": "7143038691944959022", "book_name": "嵌套结果", "author": "作者乙", "tags": "科幻"},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeAppServer) webDetail(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	html := f.webDetailHTML
	f.mu.Unlock()
	if html == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, html)
}

func (f *fakeAppServer) webSearch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	raw := f.webSearchJSON
	f.mu.Unlock()
	if raw == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, raw)
}

func newAppTestService(t *testing.T, srv *httptest.Server) *Service {
	t.Helper()
	cfg := DefaultConfig(t.TempDir())
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 100
	cfg.AppAPIOrigin = srv.URL
	cfg.AppRegisterOrigin = srv.URL
	cfg.WebBaseURL = srv.URL
	cfg.SearchBaseURL = srv.URL
	cfg.HTTPClient = srv.Client()
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func TestAppChannelEndToEndOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	f, srv := newFakeAppServer(t)
	svc := newAppTestService(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dir, err := svc.app.Directory(ctx, "999")
	if err != nil {
		t.Fatalf("app directory: %v", err)
	}
	if len(dir.Chapters) != 3 || dir.Chapters[1].ItemID != "101" {
		t.Fatalf("directory chapters = %+v", dir.Chapters)
	}
	for _, c := range dir.Chapters {
		if c.Locked {
			t.Fatalf("free directory chapter locked: %+v", c)
		}
	}
	if dir.VolumeNames == nil || dir.VolumeNames[0] != "正文" {
		t.Fatalf("volume names = %v", dir.VolumeNames)
	}

	ch, err := svc.Chapter(ctx, BuiltinSourceID, "999", "101", true)
	if err != nil {
		t.Fatalf("chapter: %v", err)
	}
	if ch.SourceName != SourceApp {
		t.Fatalf("SourceName = %q want %q", ch.SourceName, SourceApp)
	}
	if ch.Locked {
		t.Fatalf("free chapter locked: %+v", ch)
	}
	if len(ch.Paragraphs) != 3 {
		t.Fatalf("paragraphs = %v", ch.Paragraphs)
	}
	if ch.Paragraphs[1] != "第二段：窗外在下&雨。" {
		t.Fatalf("entity decode mismatch: %q", ch.Paragraphs[1])
	}
	if ch.PrevItemID != "100" || ch.NextItemID != "102" {
		t.Fatalf("nav ids = %q/%q", ch.PrevItemID, ch.NextItemID)
	}
	if ch.BookName != "测试之书" || ch.Author != "匿名作者" {
		t.Fatalf("meta mismatch: %q %q", ch.BookName, ch.Author)
	}

	f.mu.Lock()
	if !f.sawGorgon || !f.sawMedusa {
		t.Errorf("signing headers missing: gorgon=%v medusa=%v", f.sawGorgon, f.sawMedusa)
	}
	// crypt_status=2 → registerkey → 二次拉取：reader/full 至少 2 次
	if f.readerRequests < 2 {
		t.Errorf("reader requests = %d, want >= 2 (crypt retry)", f.readerRequests)
	}
	f.mu.Unlock()
}

func TestAppChannelPaidChapterLockedOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	f, srv := newFakeAppServer(t)
	f.paidBook = true
	svc := newAppTestService(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 预热密钥注册（真实 app 在启动时做），再读付费章。
	if _, err := svc.app.Chapter(ctx, "999", "prewarm"); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	// web 端也 404（fake server 没有 /reader/ 路由）→ chapterBuiltin 应把 app
	// 的试读锁定结果交回而不是报错。
	ch, err := svc.app.Chapter(ctx, "999", "777")
	if err != nil {
		t.Fatalf("paid chapter: %v", err)
	}
	if !ch.Locked || ch.LockReason != LockReasonPaid {
		t.Fatalf("paid chapter must be locked as paid: locked=%v reason=%q", ch.Locked, ch.LockReason)
	}
	if len(ch.Paragraphs) != 1 || ch.Paragraphs[0] != "试读第一段" {
		t.Fatalf("trial paragraphs = %v", ch.Paragraphs)
	}
}

func TestDirectoryCacheWebSnapshotInvalidatedWithAppChannel(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	// 先用 web-only 服务缓存一份带锁污染的 web 目录，再换 app 通道服务，
	// 应废弃快照改走 app（fake app server 目录 SourceName 是 fanqie-app）。
	f, srv := newFakeAppServer(t)
	dir := t.TempDir()

	cfg := DefaultConfig(dir)
	cfg.DisableOHG = true
	cfg.DisableAppChannel = true
	cfg.QPS = 100
	cfg.Burst = 100
	cfg.WebBaseURL = srv.URL
	cfg.SearchBaseURL = srv.URL
	cfg.HTTPClient = srv.Client()
	svc1, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// fake server 没有 web 目录接口——直接手写一份 web 快照进缓存。
	webDir := &Directory{
		BookID:     "999",
		SourceID:   BuiltinSourceID,
		SourceName: SourceWeb,
		Chapters: []ChapterMeta{
			{ItemID: "100", Title: "第一章", Locked: true, LockReason: LockReasonWebSVIP},
		},
	}
	if err := svc1.cache.PutDirectory(BuiltinSourceID, "999", webDir); err != nil {
		t.Fatal(err)
	}
	_ = svc1.Close()

	cfg2 := DefaultConfig(dir)
	cfg2.DisableOHG = true
	cfg2.QPS = 100
	cfg2.Burst = 100
	cfg2.AppAPIOrigin = srv.URL
	cfg2.AppRegisterOrigin = srv.URL
	cfg2.WebBaseURL = srv.URL
	cfg2.SearchBaseURL = srv.URL
	cfg2.HTTPClient = srv.Client()
	svc2, err := NewService(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	got, err := svc2.Directory(context.Background(), BuiltinSourceID, "999", false)
	if err != nil {
		t.Fatalf("directory: %v", err)
	}
	if got.SourceName != SourceApp {
		t.Fatalf("stale web snapshot must be dropped in favor of app directory, got source=%q", got.SourceName)
	}
	if len(got.Chapters) != 3 {
		t.Fatalf("app directory chapters = %d", len(got.Chapters))
	}
	_ = f
}

func TestAppClientSaveProfileCreatesParentDir(t *testing.T) {
	profilePath := filepath.Join(t.TempDir(), "nested", "dir", "fanqie-app-device.json")
	c := newAppClient(appClientOptions{ProfilePath: profilePath})
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.loadProfileLocked(); err != nil {
		t.Fatalf("loadProfileLocked: %v", err)
	}
	if err := c.saveProfileLocked(); err != nil {
		t.Fatalf("saveProfileLocked with missing parent dir: %v", err)
	}
	if _, err := os.Stat(profilePath); err != nil {
		t.Fatalf("profile not written: %v", err)
	}
}

func TestAppClientBookDetailAndServiceFallbackOffline(t *testing.T) {
	f, srv := newFakeAppServer(t)
	svc := newAppTestService(t, srv)
	ctx := context.Background()

	// Invalid ID fails fast without falling back.
	if _, err := svc.BookDetail(ctx, BuiltinSourceID, "../bad"); !errors.Is(err, ErrInvalidID) {
		t.Fatalf("invalid bookID err=%v, want ErrInvalidID", err)
	}

	// Web 404 falls back to appClient.BookDetail.
	det, err := svc.BookDetail(ctx, BuiltinSourceID, "999")
	if err != nil {
		t.Fatalf("BookDetail fallback on 404: %v", err)
	}
	if det.SourceName != SourceApp || det.Title != "测试之书" || det.Author != "匿名作者" {
		t.Fatalf("unexpected detail header: %+v", det)
	}
	if det.Abstract != "完整简介内容" || det.Category != "都市脑洞" || det.WordCount != 123456 {
		t.Fatalf("unexpected detail body: abstract=%q cat=%q words=%d", det.Abstract, det.Category, det.WordCount)
	}
	if det.CreationStatus != "1" || det.Status != "连载中" || det.Score != "9.4" || det.ReadCount != "12.3万人正在读" {
		t.Fatalf("unexpected detail stats: %+v", det)
	}
	if det.ChapterCount != 3 || len(det.Chapters) != 3 || det.LastChapterID != "102" || det.LastChapterTitle != "第三章" {
		t.Fatalf("unexpected detail chapters: count=%d len=%d last=%s/%s", det.ChapterCount, len(det.Chapters), det.LastChapterID, det.LastChapterTitle)
	}

	// Empty web SSR title also falls back to appClient.BookDetail.
	f.mu.Lock()
	f.webDetailHTML = `<html><script>window.__INITIAL_STATE__={"page":{"bookId":"999","bookName":""}};</script></html>`
	f.mu.Unlock()
	det, err = svc.BookDetail(ctx, BuiltinSourceID, "999")
	if err != nil || det.SourceName != SourceApp || det.Title != "测试之书" {
		t.Fatalf("BookDetail fallback on empty web title: det=%+v err=%v", det, err)
	}

	// Valid web SSR stays preferred.
	f.mu.Lock()
	f.webDetailHTML = `<html><script>window.__INITIAL_STATE__={"page":{"bookId":"999","bookName":"网页书名","author":"网页作者"}};</script></html>`
	f.mu.Unlock()
	det, err = svc.BookDetail(ctx, BuiltinSourceID, "999")
	if err != nil || det.SourceName != SourceWeb || det.Title != "网页书名" {
		t.Fatalf("expected web BookDetail preferred: det=%+v err=%v", det, err)
	}
}

func TestAppClientSearchAndServiceFallbackOffline(t *testing.T) {
	f, srv := newFakeAppServer(t)
	svc := newAppTestService(t, srv)
	ctx := context.Background()

	// Web 404 falls back to appClient.Search (tab_type=3, nested cell_data flattened & deduped).
	res, err := svc.Search(ctx, "十日终焉", 0, 10)
	if err != nil {
		t.Fatalf("Search fallback on 404: %v", err)
	}
	f.mu.Lock()
	gotQ, gotTab := f.lastSearchQ, f.lastSearchTab
	f.mu.Unlock()
	if gotQ != "十日终焉" || gotTab != "3" {
		t.Fatalf("app search params: query=%q tab_type=%q, want 十日终焉 / 3", gotQ, gotTab)
	}
	if res.SourceName != SourceApp || !res.HasMore || res.Offset != 20 || res.Cursor != "20" {
		t.Fatalf("unexpected search envelope: %+v", res)
	}
	if len(res.Items) != 2 {
		t.Fatalf("got %d items (want 2 deduped): %+v", len(res.Items), res.Items)
	}
	if res.Items[0].BookID != "7143038691944959011" || res.Items[0].Title != "十日终焉" || res.Items[0].Abstract != "完整悬疑简介" || res.Items[0].Score != "9.8" {
		t.Fatalf("unexpected first item: %+v", res.Items[0])
	}
	if res.Items[1].BookID != "7143038691944959022" || res.Items[1].Category != "科幻" {
		t.Fatalf("unexpected nested item: %+v", res.Items[1])
	}

	// Empty web search result falls back to appClient.Search.
	f.mu.Lock()
	f.webSearchJSON = `{"code":0,"data":{"has_more":false,"offset":0,"ret_data":[]}}`
	f.mu.Unlock()
	res, err = svc.Search(ctx, "十日终焉", 0, 10)
	if err != nil || res.SourceName != SourceApp || len(res.Items) != 2 {
		t.Fatalf("Search fallback on empty web result: res=%+v err=%v", res, err)
	}

	// Non-empty web search result stays preferred.
	f.mu.Lock()
	f.webSearchJSON = `{"code":0,"data":{"has_more":false,"offset":1,"ret_data":[{"book_id":"123","title":"网页结果","genre":"0"}]}}`
	f.mu.Unlock()
	res, err = svc.Search(ctx, "十日终焉", 0, 10)
	if err != nil || res.SourceName != SourceWeb || len(res.Items) != 1 || res.Items[0].Title != "网页结果" {
		t.Fatalf("expected web Search preferred: res=%+v err=%v", res, err)
	}
}
