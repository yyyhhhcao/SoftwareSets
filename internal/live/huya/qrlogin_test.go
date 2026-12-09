package huya

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A code scanned and confirmed brings the login's cookies; one tryQrLogin
// refuses is expired.
func TestQRLoginConfirmsWithCookies(t *testing.T) {
	stage, code := 0, "0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/qrLgn/getQrId":
			http.SetCookie(w, &http.Cookie{Name: "web_qrlogin_confirm_id", Value: "c1", Path: "/"})
			w.Write([]byte(`{"returnCode":0,"data":{"qrId":"Q1"}}`))
		case "/qrLgn/getQrImg":
			w.Write([]byte("\x89PNG\r\n\x1a\n"))
		case "/qrLgn/tryQrLogin":
			if ck, err := r.Cookie("web_qrlogin_confirm_id"); err != nil || ck.Value != "c1" {
				t.Errorf("tryQrLogin without getQrId's cookie: %v", err)
			}
			if stage == 2 {
				http.SetCookie(w, &http.Cookie{Name: "udb_biztoken", Value: "tok", Domain: "huya.com", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "yyuid", Value: "42", Domain: "huya.com", Path: "/"})
			}
			w.Write([]byte(`{"returnCode":` + code + `,"data":{"stage":` + string(rune('0'+stage)) + `,"domainUrlList":null}}`))
		}
	}))
	defer srv.Close()

	q := NewQRLogin(srv.URL)
	if _, err := q.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, cs, err := q.Poll(context.Background()); err != nil || st != QRWaiting || cs != nil {
		t.Fatalf("waiting: stage %d, %d cookies, %v", st, len(cs), err)
	}
	stage = 2
	st, cs, err := q.Poll(context.Background())
	if err != nil || st != QRConfirmed {
		t.Fatalf("confirmed: stage %d, %v", st, err)
	}
	got := map[string]string{}
	for _, ck := range cs {
		got[ck.Name] = ck.Value
	}
	if got["udb_biztoken"] != "tok" || got["yyuid"] != "42" {
		t.Fatalf("cookies %v", got)
	}

	code = "10039"
	if _, _, err := q.Poll(context.Background()); !errors.Is(err, ErrQRExpired) {
		t.Fatalf("refused code: %v, want ErrQRExpired", err)
	}
}
