package hg

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func writePerfProfile(t testing.TB, dir, id string) {
	t.Helper()
	path := filepath.Join(dir, defaultProfileFile)
	data := fmt.Sprintf(`{"device_id_str":%q,"install_id_str":"2234567890123456","cdid":"fixture"}`, id)
	if err := os.WriteFile(path+".new", []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

func TestAccountDeviceRefresh(t *testing.T) {
	cfg := Config{Direct: true, ProfileDir: t.TempDir()}
	writePerfProfile(t, cfg.ProfileDir, "1234567890123456")
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := NewAccountService(c)
	check := func(want string) {
		t.Helper()
		id, err := s.device(t.Context())
		if err != nil || id.DeviceID != want {
			t.Fatalf("device = %q, err = %v, want %q", id.DeviceID, err, want)
		}
	}
	check("1234567890123456")
	writePerfProfile(t, cfg.ProfileDir, "1234567890123457")
	check("1234567890123457")
	cfg.ProfileDir = t.TempDir()
	writePerfProfile(t, cfg.ProfileDir, "1234567890123458")
	if err := c.Reconfigure(cfg); err != nil {
		t.Fatal(err)
	}
	s.Reconfigure(cfg)
	check("1234567890123458")
}

func BenchmarkAccountRPC(b *testing.B) {
	cfg := Config{Direct: true, ProfileDir: b.TempDir()}
	writePerfProfile(b, cfg.ProfileDir, "1234567890123456")
	var reqs, conns, handshakes atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		if r.URL.Query().Get("device_id") != "1234567890123456" {
			http.Error(w, "bad device", http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"code":0,"data":{"ok":true}}`)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	original := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = original }()
	c, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	s := NewAccountService(c)
	s.apiBase = server.URL
	var started time.Time
	var firstByte atomic.Int64
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		TLSHandshakeStart:    func() { handshakes.Add(1) },
		GotFirstResponseByte: func() { firstByte.Add(time.Since(started).Nanoseconds()) },
	})
	const calls = 16
	before := runtime.NumGoroutine()
	var rpcTime time.Duration
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < calls; j++ {
			started = time.Now()
			obj, err := s.callWith(ctx, &accountSession{}, http.MethodGet, "/rpc", nil, nil, nil)
			rpcTime += time.Since(started)
			if err != nil || mapField(obj, "data")["ok"] != true {
				b.Fatalf("RPC failed: %v, %v", obj, err)
			}
		}
	}
	b.StopTimer()
	n := float64(b.N)
	b.ReportMetric(float64(reqs.Load())/n, "HTTP/op")
	b.ReportMetric(float64(conns.Load())/n, "TCP/op")
	b.ReportMetric(float64(handshakes.Load())/n, "TLS/op")
	b.ReportMetric(float64(rpcTime.Microseconds())/(n*calls), "us/RPC")
	b.ReportMetric(float64(firstByte.Load())/(1000*n*calls), "us/TTFB")
	b.ReportMetric(float64(runtime.NumGoroutine()-before), "extra-goroutines")
}
