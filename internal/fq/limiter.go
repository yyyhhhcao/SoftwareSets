// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/netproxy"
)

const (
	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 250 * time.Millisecond
	maxRetryAfter         = 10 * time.Second
	maxLimiterHosts       = 512
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// HostLimiter enforces a per-host token bucket rate limit.
type HostLimiter struct {
	mu      sync.Mutex
	qps     float64
	burst   float64
	now     func() time.Time
	buckets map[string]*tokenBucket
}

// NewHostLimiter returns a per-host token bucket limiter.
// Non-positive qps or burst fall back to DefaultQPS / DefaultBurst.
func NewHostLimiter(qps float64, burst int) *HostLimiter {
	if math.IsNaN(qps) || math.IsInf(qps, 0) || qps <= 0 {
		qps = DefaultQPS
	}
	if burst <= 0 {
		burst = DefaultBurst
	}
	return &HostLimiter{
		qps:     qps,
		burst:   float64(burst),
		now:     time.Now,
		buckets: make(map[string]*tokenBucket),
	}
}

// Wait blocks until one token is available for host or ctx is done.
func (l *HostLimiter) Wait(ctx context.Context, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l == nil {
		return nil
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return nil
	}

	wait := l.reserve(host)
	if wait <= 0 {
		return nil
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		l.refund(host)
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (l *HostLimiter) reserve(host string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[host]
	if !ok {
		if len(l.buckets) >= maxLimiterHosts {
			l.evictStaleLocked(now)
		}
		b = &tokenBucket{tokens: l.burst, last: now}
		l.buckets[host] = b
	}

	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * l.qps
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}

	b.tokens -= 1
	if b.tokens >= 0 {
		return 0
	}
	deficit := -b.tokens
	waitSec := deficit / l.qps
	if waitSec >= float64(math.MaxInt64/time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(waitSec * float64(time.Second))
}

func (l *HostLimiter) refund(host string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[host]
	if !ok {
		return
	}
	now := l.now()
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * l.qps
		b.last = now
	}
	b.tokens += 1
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
}

func (l *HostLimiter) evictStaleLocked(now time.Time) {
	cutoff := now.Add(-10 * time.Minute)
	for k, b := range l.buckets {
		if b.last.Before(cutoff) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= maxLimiterHosts {
		clear(l.buckets)
	}
}

var (
	defaultHTTPClientOnce sync.Once
	defaultHTTPClientInst *http.Client
)

func sharedDefaultHTTPClient() *http.Client {
	defaultHTTPClientOnce.Do(func() {
		defaultHTTPClientInst = NewHTTPClient(nil, 30*time.Second)
	})
	return defaultHTTPClientInst
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func canonicalOrigin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := effectivePort(u)
	if scheme == "" || host == "" {
		return ""
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]:" + port
	}
	return scheme + "://" + host + ":" + port
}

func sameOrigin(a, b *url.URL) bool {
	oa := canonicalOrigin(a)
	return oa != "" && oa == canonicalOrigin(b)
}

func allSameOrigin(via []*http.Request, target *url.URL) bool {
	for _, v := range via {
		if !sameOrigin(v.URL, target) {
			return false
		}
	}
	return true
}

func isHTTPSDowngrade(prev, next *url.URL) bool {
	return prev != nil && next != nil &&
		strings.EqualFold(prev.Scheme, "https") &&
		strings.EqualFold(next.Scheme, "http")
}

func stripAuthHeaders(h http.Header) {
	h.Del("Cookie")
	h.Del("Authorization")
	h.Del("Proxy-Authorization")
}

func safeCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxHTTPRedirects {
		return fmt.Errorf("fq: too many redirects")
	}
	if req.URL == nil {
		return ErrInvalidURL
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported redirect scheme %q", ErrInvalidURL, req.URL.Scheme)
	}
	if len(via) > 0 {
		if isHTTPSDowngrade(via[len(via)-1].URL, req.URL) {
			return fmt.Errorf("%w: refused HTTPS to HTTP redirect", ErrInvalidURL)
		}
		if !allSameOrigin(via, req.URL) {
			stripAuthHeaders(req.Header)
		}
	}
	return nil
}

// NewHTTPClient creates an HTTP client using internal/netproxy.NewTransport.
// When proxyFn is nil, it defaults to http.ProxyFromEnvironment (direct when
// no proxy environment variables are set). Redirects block HTTPS->HTTP
// downgrades and strip Cookie/Authorization across scheme, host, or port changes.
func NewHTTPClient(proxyFn func(*http.Request) (*url.URL, error), timeout time.Duration) *http.Client {
	if proxyFn == nil {
		proxyFn = http.ProxyFromEnvironment
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{
		Transport:     netproxy.NewTransport(proxyFn),
		Timeout:       timeout,
		CheckRedirect: safeCheckRedirect,
	}
}

type retryOptions struct {
	maxRetries int
	baseDelay  time.Duration
	maxRetry   time.Duration
}

func defaultRetryOptions() retryOptions {
	return retryOptions{
		maxRetries: defaultMaxRetries,
		baseDelay:  defaultRetryBaseDelay,
		maxRetry:   maxRetryAfter,
	}
}

// DoWithRetry performs an HTTP request with per-host rate limiting, bounded body
// reads, and up to 2 retries on network failures, HTTP 429, or 5xx responses.
func DoWithRetry(
	ctx context.Context,
	client *http.Client,
	limiter *HostLimiter,
	buildReq func() (*http.Request, error),
	maxBodyBytes int64,
) (*http.Response, []byte, error) {
	return doWithRetryOpts(ctx, client, limiter, buildReq, maxBodyBytes, defaultRetryOptions())
}

func doWithRetryOpts(
	ctx context.Context,
	client *http.Client,
	limiter *HostLimiter,
	buildReq func() (*http.Request, error),
	maxBodyBytes int64,
	opts retryOptions,
) (*http.Response, []byte, error) {
	if client == nil {
		client = sharedDefaultHTTPClient()
	}
	if opts.maxRetries < 0 {
		opts.maxRetries = 0
	}
	if opts.baseDelay <= 0 {
		opts.baseDelay = defaultRetryBaseDelay
	}
	if opts.maxRetry <= 0 {
		opts.maxRetry = maxRetryAfter
	}

	var lastErr error
	for attempt := 0; attempt <= opts.maxRetries; attempt++ {
		req, err := buildReq()
		if err != nil {
			return nil, nil, err
		}
		if req.URL != nil && limiter != nil {
			if err := limiter.Wait(ctx, req.URL.Host); err != nil {
				return nil, nil, err
			}
		}

		resp, err := client.Do(req)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return nil, nil, err
			}
			if errors.Is(err, ErrSSRFBlocked) || errors.Is(err, ErrInvalidURL) {
				return nil, nil, err
			}
			lastErr = err
			if attempt == opts.maxRetries {
				break
			}
			if err := sleepContext(ctx, backoffDelay(opts.baseDelay, attempt, opts.maxRetry)); err != nil {
				return nil, nil, err
			}
			continue
		}

		if shouldRetryStatus(resp.StatusCode) && attempt < opts.maxRetries {
			delay := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now(), opts.maxRetry)
			if delay <= 0 {
				delay = backoffDelay(opts.baseDelay, attempt, opts.maxRetry)
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("fq: http status %d", resp.StatusCode)
			if err := sleepContext(ctx, delay); err != nil {
				return nil, nil, err
			}
			continue
		}

		body, readErr := readBodyBounded(resp.Body, maxBodyBytes)
		_ = resp.Body.Close()
		if readErr != nil {
			if errors.Is(readErr, ErrPayloadTooLarge) {
				return resp, nil, readErr
			}
			lastErr = readErr
			if attempt == opts.maxRetries || ctx.Err() != nil {
				return resp, nil, readErr
			}
			if err := sleepContext(ctx, backoffDelay(opts.baseDelay, attempt, opts.maxRetry)); err != nil {
				return nil, nil, err
			}
			continue
		}
		return resp, body, nil
	}
	return nil, nil, lastErr
}

func shouldRetryStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

func backoffDelay(base time.Duration, attempt int, capDelay time.Duration) time.Duration {
	d := base << attempt
	if d > capDelay || d <= 0 {
		return capDelay
	}
	return d
}

func parseRetryAfter(val string, now time.Time, capDelay time.Duration) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil {
		if secs <= 0 || capDelay <= 0 {
			return 0
		}
		maxSecs := int64(capDelay / time.Second)
		if secs > maxSecs {
			return capDelay
		}
		d := time.Duration(secs) * time.Second
		if d > capDelay {
			return capDelay
		}
		return d
	} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(val, "-") {
		if capDelay <= 0 {
			return 0
		}
		return capDelay
	}
	if ts, err := http.ParseTime(val); err == nil {
		d := ts.Sub(now)
		if d <= 0 {
			return 0
		}
		if d > capDelay {
			return capDelay
		}
		return d
	}
	return 0
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func readBodyBounded(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		return io.ReadAll(r)
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrPayloadTooLarge
	}
	return data, nil
}
