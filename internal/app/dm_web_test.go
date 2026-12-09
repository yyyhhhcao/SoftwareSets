package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDMWebRequiresLocalKeyAndSameOrigin(t *testing.T) {
	p := &dmWeb{key: "secret", origin: "http://127.0.0.1:8766"}
	h := p.routes()
	check := func(method, path, host, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, p.origin+path, strings.NewReader(""))
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := check("GET", "/api/status", "127.0.0.1:8766", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing key: %d", w.Code)
	}
	if w := check("GET", "/?k=secret", "example.com", "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding host: %d", w.Code)
	}
	w := check("GET", "/?k=secret", "127.0.0.1:8766", "", nil)
	if w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 || w.Result().Cookies()[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("key exchange: status=%d cookies=%v", w.Code, w.Result().Cookies())
	}
	ck := w.Result().Cookies()[0]
	if w := check("POST", "/api/login", "127.0.0.1:8766", "http://evil.example", ck); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin post: %d", w.Code)
	}
	if w := check("GET", "/api/image?chat=x&index=0", "127.0.0.1:8766", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("private image without key: %d", w.Code)
	}
	if w := check("GET", "/api/image?chat=x&index=bad", "127.0.0.1:8766", "", ck); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid image index: %d", w.Code)
	}
}
