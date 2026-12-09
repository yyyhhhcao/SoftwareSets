package yt

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"douyin/internal/netproxy"
)

// #191: with the proxy set in the app and none in the system, everything
// playback signs and streams with from Go goes through the app's proxy.
func TestAppProxyCarriesSigningAndMedia(t *testing.T) {
	// The system's and the environment's proxies lead nowhere, and the
	// .invalid hosts resolve nowhere: only the app's proxy reaches them.
	dead := "http://127.0.0.1:1"
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(k, dead)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	if err := netproxy.SetRuntimeSystemProxy(dead); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = netproxy.SetRuntimeSystemProxy("") })

	var mu sync.Mutex
	var seen []string
	appProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() {
			http.Error(w, "not a proxy request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		seen = append(seen, r.URL.Host+r.URL.Path)
		mu.Unlock()
		switch r.URL.Host + r.URL.Path {
		case "www.youtube.invalid/api/jnn/v1/Create":
			io.WriteString(w, `[[null,[],["http://www.google.invalid/js/bg/vm.js"],null,"program","globalName"]]`)
		case "www.google.invalid/js/bg/vm.js":
			io.WriteString(w, "var vm=1")
		case "www.youtube.invalid/api/jnn/v1/GenerateIT":
			io.WriteString(w, `["integrity-token",43200]`)
		case "rr1---sn.googlevideo.invalid/videoplayback":
			io.WriteString(w, "media")
		default:
			http.NotFound(w, r)
		}
	}))
	defer appProxy.Close()

	c := New(Config{BaseURL: "http://www.youtube.invalid", ProfileDir: t.TempDir()})
	// As the settings page applies it, after the client is made.
	if err := c.SetProxy(appProxy.URL); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	ch, err := c.WaaCreate(ctx)
	if err != nil {
		t.Fatalf("WaaCreate: %v", err)
	}
	if js, err := c.FetchText(ctx, ch.InterpreterURL); err != nil || js != "var vm=1" {
		t.Fatalf("FetchText(BotGuard) = %q, %v", js, err)
	}
	if tok, _, err := c.WaaGenerateIT(ctx, "snapshot", DefaultUA); err != nil || tok != "integrity-token" {
		t.Fatalf("WaaGenerateIT = %q, %v", tok, err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://rr1---sn.googlevideo.invalid/videoplayback", nil)
	resp, err := c.MediaClient().Do(req)
	if err != nil {
		t.Fatalf("media: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "media" {
		t.Fatalf("media body = %q", body)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{
		"www.youtube.invalid/api/jnn/v1/Create",
		"www.google.invalid/js/bg/vm.js",
		"www.youtube.invalid/api/jnn/v1/GenerateIT",
		"rr1---sn.googlevideo.invalid/videoplayback",
	} {
		if !slices.Contains(seen, want) {
			t.Errorf("app proxy never saw %s; saw %v", want, seen)
		}
	}
}
