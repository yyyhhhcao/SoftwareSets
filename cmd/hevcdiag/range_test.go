package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFetchMP4Prefix(t *testing.T) {
	movie, start, err := movieBox(standardMP4)
	if err != nil {
		t.Fatal(err)
	}
	padding := binary.BigEndian.AppendUint32(nil, 1)
	padding = append(padding, "free"...)
	padding = binary.BigEndian.AppendUint64(padding, 2*mp4FetchChunk+16)
	padding = append(padding, make([]byte, 2*mp4FetchChunk)...)
	withPadding := bytes.Join([][]byte{standardMP4[:start], padding, standardMP4[start:]}, nil)
	end := int64(start + len(padding) + len(movie.raw))
	upstream, readRanges := testRangeOrigin(t, withPadding)
	prefix, total, err := fetchMP4Prefix(t.Context(), upstream.Client(), upstream.URL)
	if err != nil || total != int64(len(withPadding)) || !bytes.Equal(prefix, withPadding[:end]) {
		t.Fatalf("prefix size=%d, total=%d, err=%v, want %d and %d", len(prefix), total, err, end, len(withPadding))
	}
	var next int64
	for _, header := range readRanges() {
		start, finish := testWireRange(t, header)
		if start != next || finish-start+1 > mp4FetchChunk || finish >= end {
			t.Fatalf("unexpected metadata read %q, next byte %d, prefix length %d", header, next, end)
		}
		next = finish + 1
	}
	if next != end {
		t.Fatalf("upstream metadata bytes = %d, want %d", next, end)
	}
}

func TestFetchMP4PrefixRejected(t *testing.T) {
	ftyp := fixtureBox("ftyp", []byte("isom\x00\x00\x00\x00"))
	late := bytes.Join([][]byte{ftyp, fixtureBox("mdat", make([]byte, 1024)), fixtureBox("moov", nil)}, nil)
	upstream, readRanges := testRangeOrigin(t, late)
	if _, _, err := fetchMP4Prefix(t.Context(), upstream.Client(), upstream.URL); err == nil || !strings.Contains(err.Error(), "not faststart") {
		t.Fatalf("late moov error = %v", err)
	}
	for _, header := range readRanges() {
		_, end := testWireRange(t, header)
		if end >= int64(len(ftyp)+8) {
			t.Fatalf("fetched mdat payload with %q", header)
		}
	}

	oversize := binary.BigEndian.AppendUint32(bytes.Clone(ftyp), mp4MetadataLimit+8)
	oversize = append(oversize, "moov"...)
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := testWireRange(t, r.Header.Get("Range"))
		if end >= int64(len(oversize)) {
			t.Errorf("requested a payload beyond the metadata limit: %s", r.Header.Get("Range"))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(ftyp)+mp4MetadataLimit+8))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(oversize[start : end+1])
	}))
	t.Cleanup(limited.Close)
	if _, _, err := fetchMP4Prefix(t.Context(), limited.Client(), limited.URL); err == nil || !strings.Contains(err.Error(), "metadata limit") {
		t.Fatalf("metadata cap error = %v", err)
	}
}

func TestPatchedRangeServer(t *testing.T) {
	original := []byte("ORIGINALabcdefghij")
	newPrefix := []byte("new!")
	want := []byte("new!abcdefghij")
	upstream, readRanges := testRangeOrigin(t, original)
	client := upstream.Client()
	transport := client.Transport.(*http.Transport)
	transport.MaxConnsPerHost = 1
	client.Timeout = 5 * time.Second
	proxy := httptest.NewServer(patchedRangeServer(client, upstream.URL, 8, int64(len(original)), newPrefix))
	t.Cleanup(proxy.Close)
	for _, tc := range []struct {
		name, method, header, contentRange, body, upstreamRange string
		status                                                  int
	}{
		{"head", "HEAD", "bytes=2-5", "", "", "", 200},
		{"full", "GET", "", "", string(want), "bytes=8-17", 200},
		{"prefix-only", "GET", "bytes=0-1", "bytes 0-1/14", "ne", "", 206},
		{"boundary", "GET", "bytes=2-5", "bytes 2-5/14", "w!ab", "bytes=8-9", 206},
		{"media-only", "GET", "bytes=5-7", "bytes 5-7/14", "bcd", "bytes=9-11", 206},
		{"suffix", "GET", "bytes=-2", "bytes 12-13/14", "ij", "bytes=16-17", 206},
		{"long-suffix", "GET", "bytes=-9999999999999999999999999", "bytes 0-13/14", string(want), "bytes=8-17", 206},
		{"open-ended", "GET", "bytes=11-", "bytes 11-13/14", "hij", "bytes=15-17", 206},
		{"clamped", "GET", "bytes=11-9999999999999999999999999", "bytes 11-13/14", "hij", "bytes=15-17", 206},
		{"unsatisfiable", "GET", "bytes=14-17", "bytes */14", "invalid or unsatisfiable byte range\n", "", 416},
		{"malformed", "GET", "bytes=11-4", "bytes */14", "invalid or unsatisfiable byte range\n", "", 416},
		{"partly-satisfiable", "GET", "bytes=19-20, 0-1", "bytes 0-1/14", "ne", "", 206},
		{"unknown-unit", "GET", "items=0-1", "", string(want), "bytes=8-17", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := testPatchedRequest(t, proxy, tc.method, tc.header)
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(body) != tc.body || resp.StatusCode != tc.status || resp.Header.Get("Content-Range") != tc.contentRange {
				t.Fatalf("response status=%d, range=%q, body=%q, err=%v", resp.StatusCode, resp.Header.Get("Content-Range"), body, err)
			}
			length := int64(len(tc.body))
			if tc.method == "HEAD" {
				length = int64(len(want))
			}
			if resp.ContentLength != length || resp.Header.Get("Accept-Ranges") != "bytes" {
				t.Fatalf("response length=%d, Accept-Ranges=%q", resp.ContentLength, resp.Header.Get("Accept-Ranges"))
			}
			if got := strings.Join(readRanges(), ","); got != tc.upstreamRange {
				t.Fatalf("upstream ranges = %q, want %q", got, tc.upstreamRange)
			}
		})
	}

	resp := testPatchedRequest(t, proxy, "GET", "bytes=0-1,3-5,10-12")
	contentType, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || contentType != "multipart/byteranges" || resp.StatusCode != 206 || resp.Header.Get("Content-Range") != "" {
		t.Fatalf("multipart response status=%d, type=%q, err=%v", resp.StatusCode, resp.Header.Get("Content-Type"), err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || int64(len(body)) != resp.ContentLength {
		t.Fatalf("multipart response size=%d, length=%d, err=%v", len(body), resp.ContentLength, err)
	}
	parts := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for _, want := range []struct{ contentRange, body string }{
		{"bytes 0-1/14", "ne"}, {"bytes 3-5/14", "!ab"}, {"bytes 10-12/14", "ghi"},
	} {
		p, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		part, err := io.ReadAll(p)
		if err != nil || string(part) != want.body || p.Header.Get("Content-Range") != want.contentRange || p.Header.Get("Content-Type") != "video/mp4" {
			t.Fatalf("part range=%q, body=%q, err=%v", p.Header.Get("Content-Range"), part, err)
		}
	}
	if _, err := parts.NextPart(); err != io.EOF {
		t.Fatalf("multipart terminator error = %v", err)
	}
	if got := strings.Join(readRanges(), ","); got != "bytes=8-9,bytes=14-16" {
		t.Fatalf("upstream multipart ranges = %q", got)
	}
}

func TestPatchedRangeServerServesEditedMP4(t *testing.T) {
	upstream, readRanges := testRangeOrigin(t, standardMP4)
	prefix, total, err := fetchMP4Prefix(t.Context(), upstream.Client(), upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	readRanges()
	injected, err := injectStsdFreeBox(prefix)
	if err != nil {
		t.Fatal(err)
	}
	full, err := injectStsdFreeBox(standardMP4)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(patchedRangeServer(upstream.Client(), upstream.URL, int64(len(prefix)), total, injected))
	t.Cleanup(proxy.Close)
	start, end := len(injected)-4, len(injected)+5
	resp := testPatchedRequest(t, proxy, "GET", fmt.Sprintf("bytes=%d-%d", start, end-1))
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 206 || !bytes.Equal(body, full[start:end]) {
		t.Fatalf("cross-boundary MP4 response status=%d, body=%x, err=%v", resp.StatusCode, body, err)
	}
	if got := strings.Join(readRanges(), ","); got != fmt.Sprintf("bytes=%d-%d", len(prefix), len(prefix)+4) {
		t.Fatalf("upstream cross-boundary MP4 range = %q", got)
	}
}

func TestUpstreamRangeResponseValidation(t *testing.T) {
	for _, tc := range []struct {
		name, contentRange, length, encoding string
		status                               int
	}{
		{"ignored", "", "", "", 200},
		{"wrong-start", "bytes 2-8/12", "7", "", 206},
		{"wrong-end", "bytes 0-6/12", "7", "", 206},
		{"wildcard-size", "bytes 0-7/*", "8", "", 206},
		{"wrong-length", "bytes 0-7/12", "7", "", 206},
		{"encoded", "bytes 0-7/12", "8", "gzip", 206},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", tc.contentRange)
				w.Header().Set("Content-Length", tc.length)
				w.Header().Set("Content-Encoding", tc.encoding)
				w.WriteHeader(tc.status)
				w.Write([]byte("junk"))
			}))
			t.Cleanup(upstream.Close)
			if _, _, err := fetchMP4Prefix(t.Context(), upstream.Client(), upstream.URL); err == nil {
				t.Fatal("accepted invalid metadata range response")
			}
			proxy := patchedRangeServer(upstream.Client(), upstream.URL, 0, 12, []byte("prefix"))
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.Header.Set("Range", "bytes=3-13")
			rec := httptest.NewRecorder()
			proxy.ServeHTTP(rec, req)
			if rec.Code != 502 || rec.Header().Get("Content-Range") != "" || strings.Contains(rec.Body.String(), "prefix") {
				t.Fatalf("invalid upstream response leaked as downstream status=%d, range=%q, body=%q", rec.Code, rec.Header().Get("Content-Range"), rec.Body.String())
			}
		})
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := testWireRange(t, r.Header.Get("Range"))
		if start == 0 {
			w.Header().Set("Content-Range", "bytes 0-7/16")
			w.WriteHeader(206)
			w.Write([]byte{0, 0, 0, 16, 'f', 't', 'y', 'p'})
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/17", start, end))
		w.WriteHeader(206)
		w.Write(make([]byte, end-start+1))
	}))
	t.Cleanup(upstream.Close)
	if _, _, err := fetchMP4Prefix(t.Context(), upstream.Client(), upstream.URL); err == nil {
		t.Fatal("accepted changing upstream resource length")
	}
}

func testRangeOrigin(t *testing.T, data []byte) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var ranges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("upstream Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
		}
		http.ServeContent(w, r, "fixture.mp4", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		result := ranges
		ranges = nil
		return result
	}
}

func testWireRange(t *testing.T, header string) (int64, int64) {
	t.Helper()
	first, last, ok := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
	start, startErr := strconv.ParseInt(first, 10, 64)
	end, endErr := strconv.ParseInt(last, 10, 64)
	if !strings.HasPrefix(header, "bytes=") || !ok || startErr != nil || endErr != nil || start < 0 || end < start {
		t.Errorf("invalid upstream wire range = %q", header)
		return 0, -1
	}
	return start, end
}

func testPatchedRequest(t *testing.T, server *httptest.Server, method, header string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if header != "" {
		req.Header.Set("Range", header)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
