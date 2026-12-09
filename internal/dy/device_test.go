package dy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #147: logged out, the next run keeps the device the run before registered,
// so the recommend feed leaves out what it already served it.
func TestAnonymousKeepsDevice(t *testing.T) {
	registered := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		registered++
		http.SetCookie(w, &http.Cookie{Name: "ttwid", Value: "device-1", MaxAge: 31536000})
	}))
	defer srv.Close()
	old := ttwidRegister
	ttwidRegister = srv.URL
	defer func() { ttwidRegister = old }()

	dir := t.TempDir()
	var cookies []string
	for range 2 {
		c, err := NewAt(dir, &http.Transport{})
		if err != nil {
			t.Fatal(err)
		}
		cookies = append(cookies, c.requestCookies().cookie)
	}
	if registered != 1 || cookies[0] != "ttwid=device-1" || cookies[1] != cookies[0] {
		t.Fatalf("registered %d times, cookies %q: want one device for both runs", registered, cookies)
	}
}

// #324: a fresh install must not block or fail startup when ttwid registration
// is unreachable, slow, or cookies.json is damaged.
func TestNewAtOfflineAndDamagedCookiesDoNotBlockStartup(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer srv.Close()
	old := ttwidRegister
	ttwidRegister = srv.URL
	defer func() { ttwidRegister = old }()

	t.Run("slow ttwid server does not block NewAt", func(t *testing.T) {
		start := time.Now()
		c, err := NewAt(t.TempDir(), &http.Transport{})
		if err != nil || c == nil {
			t.Fatalf("NewAt failed: c=%v err=%v", c, err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("NewAt blocked for %v waiting on ttwid", elapsed)
		}
	})

	t.Run("offline transport does not fail NewAt", func(t *testing.T) {
		tr := &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) { return nil, errors.New("offline") },
		}
		c, err := NewAt(t.TempDir(), tr)
		if err != nil || c == nil {
			t.Fatalf("NewAt failed offline: c=%v err=%v", c, err)
		}
	})

	t.Run("damaged cookies.json does not fail NewAt", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "cookies.json"), []byte("{not-json"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := NewAt(dir, &http.Transport{})
		if err != nil || c == nil {
			t.Fatalf("NewAt failed with damaged cookies.json: c=%v err=%v", c, err)
		}
	})
}
