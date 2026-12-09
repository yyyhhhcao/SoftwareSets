package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
)

const (
	mp4MetadataLimit = 8 << 20
	mp4FetchChunk    = 64 << 10
	mp4BoxLimit      = 128
	maxClientRanges  = 16
	mp4ContentType   = "video/mp4"
)

// byteSpan describes a half-open range. The HTTP wire format uses inclusive
// endpoints, so converting at the boundary keeps size and split math simple.
type byteSpan struct{ start, end int64 }

func (span byteSpan) length() int64 { return span.end - span.start }

func (span byteSpan) contentRange(size int64) string {
	return fmt.Sprintf("bytes %d-%d/%d", span.start, span.end-1, size)
}

func fetchMP4Prefix(ctx context.Context, client *http.Client, url string) ([]byte, int64, error) {
	var prefix []byte
	var totalSize int64
	read := func(end int64) error {
		if end > mp4MetadataLimit {
			return errors.New("MP4 prefix exceeds metadata limit")
		}
		if totalSize != 0 && end > totalSize {
			return errors.New("truncated MP4 prefix")
		}
		for int64(len(prefix)) < end {
			start := int64(len(prefix))
			span := byteSpan{start, min(end, start+mp4FetchChunk)}
			body, total, err := openUpstreamRange(ctx, client, url, span, totalSize)
			if err != nil {
				return err
			}
			totalSize = total
			prefix = append(prefix, make([]byte, span.length())...)
			_, err = io.ReadFull(body, prefix[start:])
			body.Close()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("truncated upstream MP4 prefix response")
			}
		}
		return nil
	}

	seenFTYP := false
	for range mp4BoxLimit {
		start := int64(len(prefix))
		if err := read(start + 8); err != nil {
			return nil, 0, err
		}
		if binary.BigEndian.Uint32(prefix[start:]) == 1 {
			if err := read(start + 16); err != nil {
				return nil, 0, err
			}
		}
		header, err := boxHeader(prefix[start:])
		if err != nil {
			return nil, 0, err
		}
		if header.kind == "mdat" {
			return nil, 0, errors.New("MP4 is not faststart: mdat precedes moov")
		}
		if header.size == 0 || header.size > uint64(totalSize-start) {
			return nil, 0, fmt.Errorf("invalid %s box size in MP4 prefix", header.kind)
		}
		if header.kind == "moov" && !seenFTYP {
			return nil, 0, errors.New("MP4 prefix missing ftyp before moov")
		}
		if err := read(start + int64(header.size)); err != nil {
			return nil, 0, err
		}
		switch header.kind {
		case "ftyp":
			seenFTYP = true
		case "moov":
			return prefix, totalSize, nil
		}
	}
	return nil, 0, errors.New("too many boxes before MP4 moov")
}

func openUpstreamRange(ctx context.Context, client *http.Client, url string, span byteSpan, expectedTotal int64) (io.ReadCloser, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, errors.New("invalid upstream MP4 request")
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", span.start, span.end-1))
	req.Header.Set("Accept-Encoding", "identity")
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		// Transport errors can contain the signed URL.
		return nil, 0, errors.New("upstream MP4 range request failed")
	}
	if resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("upstream MP4 returned HTTP %d for a byte range", resp.StatusCode)
	}
	unit, value, ok := strings.Cut(resp.Header.Get("Content-Range"), " ")
	bounds, size, hasSize := strings.Cut(value, "/")
	start, end, hasEnd := strings.Cut(bounds, "-")
	first, firstErr := parseDecimal(start)
	last, lastErr := parseDecimal(end)
	total, totalErr := parseDecimal(size)
	encoding := resp.Header.Get("Content-Encoding")
	if !ok || !strings.EqualFold(unit, "bytes") || !hasSize || !hasEnd || firstErr != nil || lastErr != nil || totalErr != nil ||
		first != span.start || last != span.end-1 || total < span.end || (expectedTotal != 0 && total != expectedTotal) ||
		(resp.ContentLength >= 0 && resp.ContentLength != span.length()) || resp.Uncompressed ||
		(encoding != "" && !strings.EqualFold(encoding, "identity")) {
		resp.Body.Close()
		return nil, 0, errors.New("upstream MP4 returned an inconsistent byte range")
	}
	return resp.Body, total, nil
}

type rangeProxy struct {
	client      *http.Client
	upstream    string
	prefix      []byte
	oldPrefix   int64
	sourceSize  int64
	patchedSize int64
}

func patchedRangeServer(client *http.Client, upstream string, oldPrefixLen, totalSize int64, newPrefix []byte) http.Handler {
	if oldPrefixLen < 0 || totalSize < oldPrefixLen || int64(len(newPrefix)) > math.MaxInt64-(totalSize-oldPrefixLen) {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "invalid MP4 range server size", http.StatusInternalServerError)
		})
	}
	return rangeProxy{
		client: client, upstream: upstream, prefix: newPrefix,
		oldPrefix: oldPrefixLen, sourceSize: totalSize,
		patchedSize: int64(len(newPrefix)) + (totalSize - oldPrefixLen),
	}
}

func (proxy rangeProxy) upstreamSpan(span byteSpan) byteSpan {
	prefixEnd := int64(len(proxy.prefix))
	return byteSpan{
		start: max(span.start, prefixEnd) - prefixEnd + proxy.oldPrefix,
		end:   max(span.end, prefixEnd) - prefixEnd + proxy.oldPrefix,
	}
}

func (proxy rangeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	header := w.Header()
	header.Set("Accept-Ranges", "bytes")
	if r.Method == http.MethodHead {
		header.Set("Content-Type", mp4ContentType)
		header.Set("Content-Length", strconv.FormatInt(proxy.patchedSize, 10))
		return
	}

	var spans []byteSpan
	if r.Header.Get("If-Range") == "" {
		var err error
		spans, err = parseMP4Ranges(r.Header.Get("Range"), proxy.patchedSize)
		if err != nil {
			header.Set("Content-Range", fmt.Sprintf("bytes */%d", proxy.patchedSize))
			http.Error(w, "invalid or unsatisfiable byte range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
	}
	status := http.StatusPartialContent
	if len(spans) == 0 {
		status = http.StatusOK
		spans = []byteSpan{{0, proxy.patchedSize}}
	}

	// Open the first media span before sending headers. Later parts open one
	// at a time so even a client with a single connection can stream them.
	var firstBody io.ReadCloser
	var firstBodyIndex int
	for idx, span := range spans {
		upstreamSpan := proxy.upstreamSpan(span)
		if upstreamSpan.length() == 0 {
			continue
		}
		body, _, err := openUpstreamRange(r.Context(), proxy.client, proxy.upstream, upstreamSpan, proxy.sourceSize)
		if err != nil {
			http.Error(w, "upstream MP4 byte range unavailable", http.StatusBadGateway)
			return
		}
		firstBody, firstBodyIndex = body, idx
		defer func() {
			if firstBody != nil {
				firstBody.Close()
			}
		}()
		break
	}

	if len(spans) == 1 {
		span := spans[0]
		header.Set("Content-Type", mp4ContentType)
		header.Set("Content-Length", strconv.FormatInt(span.length(), 10))
		if status == http.StatusPartialContent {
			header.Set("Content-Range", span.contentRange(proxy.patchedSize))
		}
		w.WriteHeader(status)
		_ = proxy.writeSpan(r.Context(), w, span, firstBody)
		return
	}

	writer := multipart.NewWriter(w)
	length, err := multipartRangeLength(spans, proxy.patchedSize, writer.Boundary())
	if err != nil {
		http.Error(w, "invalid multipart byte range size", http.StatusInternalServerError)
		return
	}
	header.Set("Content-Type", "multipart/byteranges; boundary="+writer.Boundary())
	header.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	for idx, span := range spans {
		part, err := writer.CreatePart(rangePartHeader(span, proxy.patchedSize))
		if err != nil {
			return
		}
		var body io.ReadCloser
		if idx == firstBodyIndex {
			body = firstBody
		}
		writeErr := proxy.writeSpan(r.Context(), part, span, body)
		if body != nil {
			body.Close()
			firstBody = nil
		}
		if writeErr != nil {
			return
		}
	}
	writer.Close()
}

func (proxy rangeProxy) writeSpan(ctx context.Context, w io.Writer, span byteSpan, body io.ReadCloser) error {
	prefixEnd := int64(len(proxy.prefix))
	if span.start < prefixEnd {
		if _, err := w.Write(proxy.prefix[span.start:min(span.end, prefixEnd)]); err != nil {
			return err
		}
	}
	upstreamSpan := proxy.upstreamSpan(span)
	if upstreamSpan.length() == 0 {
		return nil
	}
	if body == nil {
		var err error
		body, _, err = openUpstreamRange(ctx, proxy.client, proxy.upstream, upstreamSpan, proxy.sourceSize)
		if err != nil {
			return err
		}
		defer body.Close()
	}
	_, err := io.CopyN(w, body, upstreamSpan.length())
	return err
}

func rangePartHeader(span byteSpan, total int64) textproto.MIMEHeader {
	return textproto.MIMEHeader{
		"Content-Type":  {mp4ContentType},
		"Content-Range": {span.contentRange(total)},
	}
}

type byteCounter int64

func (count *byteCounter) Write(p []byte) (int, error) {
	if int64(len(p)) > math.MaxInt64-int64(*count) {
		return 0, errors.New("multipart byte range length overflow")
	}
	*count += byteCounter(len(p))
	return len(p), nil
}

func multipartRangeLength(spans []byteSpan, total int64, boundary string) (int64, error) {
	var count byteCounter
	writer := multipart.NewWriter(&count)
	if err := writer.SetBoundary(boundary); err != nil {
		return 0, err
	}
	for _, span := range spans {
		if _, err := writer.CreatePart(rangePartHeader(span, total)); err != nil {
			return 0, err
		}
		if span.length() > math.MaxInt64-int64(count) {
			return 0, errors.New("multipart byte range length overflow")
		}
		count += byteCounter(span.length())
	}
	if err := writer.Close(); err != nil {
		return 0, err
	}
	return int64(count), nil
}

var errMP4Range = errors.New("invalid or unsatisfiable byte range")

func parseMP4Ranges(header string, total int64) ([]byteSpan, error) {
	unit, items, ok := strings.Cut(header, "=")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return nil, nil
	}
	if strings.Count(items, ",") >= maxClientRanges {
		return nil, nil
	}
	var spans []byteSpan
	var sum int64
	for item := range strings.SplitSeq(items, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		first, last, ok := strings.Cut(item, "-")
		if !ok {
			return nil, errMP4Range
		}
		span := byteSpan{0, total}
		if first == "" {
			length, err := parseRangeNumber(last)
			if err != nil {
				return nil, err
			}
			span.start = total - min(length, total)
		} else {
			start, err := parseRangeNumber(first)
			if err != nil {
				return nil, err
			}
			if last != "" {
				end, err := parseRangeNumber(last)
				if err != nil || end < start {
					return nil, errMP4Range
				}
				if end < total {
					span.end = end + 1
				}
			}
			span.start = start
		}
		if span.start >= span.end {
			continue
		}
		if span.length() > total-sum {
			return nil, nil
		}
		sum += span.length()
		spans = append(spans, span)
	}
	if len(spans) == 0 {
		return nil, errMP4Range
	}
	return spans, nil
}

func parseRangeNumber(s string) (int64, error) {
	value, err := parseDecimal(s)
	if errors.Is(err, strconv.ErrRange) {
		return math.MaxInt64, nil
	}
	return value, err
}

func parseDecimal(s string) (int64, error) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, errMP4Range
	}
	return strconv.ParseInt(s, 10, 64)
}
