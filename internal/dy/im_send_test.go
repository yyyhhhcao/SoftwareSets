package dy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func imTestReply(cmd int, body pb) []byte {
	return pb(nil).uint(3, 0).str(4, "OK").bytes(6, pb(nil).bytes(cmd, body))
}

func imTestRequest(t *testing.T, r *http.Request, cmd int) []byte {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	env, err := fields(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range env {
		if f.n != 8 {
			continue
		}
		inner, err := fields(f.raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range inner {
			if g.n == cmd {
				return g.raw
			}
		}
	}
	t.Fatalf("request has no cmd %d", cmd)
	return nil
}

// A text message's body is the web IM's: the conversation, its type and
// short ID, the text card, the message type, the ticket and a client ID,
// and the app adds the sent message to the chat.
func TestSendText(t *testing.T) {
	var sent []byte
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/message/send" {
			t.Errorf("asked %s", r.URL.Path)
		}
		sent = imTestRequest(t, r, 100)
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{},
			Body: io.NopCloser(bytes.NewReader(imTestReply(100, pb(nil).uint(3, 0))))}, nil
	})}}
	c.login.Store(&login{cookie: "sessionid=s"})
	ch := &Chat{ID: "0:1:1:2", Type: 1, ShortID: 9, Ticket: "ticket"}
	m, err := c.SendText(ch, "你好")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Mine || m.Text != "你好" {
		t.Fatalf("message %+v", m)
	}
	fs, _ := fields(sent)
	var conv, content, ticket, cid string
	var typ, short uint64
	for _, f := range fs {
		switch f.n {
		case 1:
			conv = string(f.raw)
		case 2:
			typ = f.v
		case 3:
			short = f.v
		case 4:
			content = string(f.raw)
		case 5:
			kv, _ := fields(f.raw)
			for _, k := range kv {
				if k.n == 1 && string(k.raw) == "s:client_message_id" {
					for _, v := range kv {
						if v.n == 2 {
							cid = string(v.raw)
						}
					}
				}
			}
		case 6:
			if f.v != 7 {
				t.Errorf("message type %d, want 7", f.v)
			}
		case 7:
			ticket = string(f.raw)
		case 8:
			if cid == "" {
				cid = string(f.raw)
			}
		}
	}
	if conv != "0:1:1:2" || typ != 1 || short != 9 || ticket != "ticket" || len(cid) != 32 {
		t.Fatalf("body conv=%q type=%d short=%d ticket=%q cid=%q", conv, typ, short, ticket, cid)
	}
	var card struct {
		Text string
		Awe  int                           `json:"aweType"`
		Rich []struct{ Type, Text string } `json:"richTextInfos"`
	}
	if err := json.Unmarshal([]byte(content), &card); err != nil {
		t.Fatal(err)
	}
	if card.Text != "你好" || card.Awe != 700 || len(card.Rich) != 1 || card.Rich[0].Text != "你好" {
		t.Fatalf("content %s", content)
	}
}

// The signed page must receive the entire base64 envelope. Destructuring a
// JSON string takes its first character, which atob rejects before fetch.
func TestSendTextViaWebUsesWholeEnvelope(t *testing.T) {
	reply := imTestReply(100, pb(nil).uint(3, 0))
	w := &fakeWeb{replies: []string{`{"http":200,"b64":"` + base64.StdEncoding.EncodeToString(reply) + `"}`}}
	c := &Client{}
	c.SetWeb(w)
	ch := &Chat{ID: "0:1:1:2", Type: 1, Ticket: "ticket"}
	if _, err := c.SendText(ch, "你好"); err != nil {
		t.Fatal(err)
	}
	if len(w.scripts) != 1 || !strings.HasPrefix(w.scripts[0], `const b64 = "`) {
		t.Fatalf("bad signed-page request: %q", w.scripts)
	}
	raw, _, ok := strings.Cut(strings.TrimPrefix(w.scripts[0], "const b64 = "), ";")
	if !ok {
		t.Fatal("missing base64 assignment")
	}
	var encoded string
	if err := json.Unmarshal([]byte(raw), &encoded); err != nil {
		t.Fatal(err)
	}
	envelope, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(envelope) < 100 {
		t.Fatalf("page received only part of the envelope: size=%d err=%v", len(envelope), err)
	}
}

// A chat whose ticket the inbox left out reads one first, then sends.
func TestSendTextReadsTicket(t *testing.T) {
	var paths []string
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/conversation/get_ticket":
			imTestRequest(t, r, 2005)
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{},
				Body: io.NopCloser(bytes.NewReader(imTestReply(2005, pb(nil).str(1, "fresh"))))}, nil
		case "/v1/message/send":
			body := imTestRequest(t, r, 100)
			fs, _ := fields(body)
			for _, f := range fs {
				if f.n == 7 && string(f.raw) != "fresh" {
					t.Errorf("ticket %q", f.raw)
				}
			}
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{},
				Body: io.NopCloser(bytes.NewReader(imTestReply(100, pb(nil).uint(3, 0))))}, nil
		}
		t.Errorf("asked %s", r.URL.Path)
		return &http.Response{StatusCode: 500, Status: "500", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}}
	c.login.Store(&login{cookie: "sessionid=s"})
	ch := &Chat{ID: "0:1:1:2", Type: 1}
	if _, err := c.SendText(ch, "在吗"); err != nil {
		t.Fatal(err)
	}
	if ch.Ticket != "fresh" || len(paths) != 2 || paths[0] != "/v1/conversation/get_ticket" {
		t.Fatalf("ticket %q, paths %v", ch.Ticket, paths)
	}
}

// An image goes through the DM upload space and leaves as message type 27,
// its content carrying the object, the secret key and the plaintext MD5.
func TestSendImage(t *testing.T) {
	var sent []byte
	const convBody = `{"status_code":0,"data":{"public_image_config":{"access_key_id":"ak","secret_access_key":"sk","session_token":"st","space_name":"zhenzhen"}}}`
	const applyBody = `{"Result":{"UploadAddress":{"UploadHosts":["up.example.com"],"SessionKey":"session","StoreInfos":[{"StoreUri":"store/uri","Auth":"auth"}]}},"AdvanceOption":{"EncryptionKey":"enckey"}}`
	const commitBody = `{"Result":{"Encryption":{"Uri":"dm/object","SecretKey":"skey","SourceMd5":"md5"}}}`
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		reply := func(s string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(s))}, nil
		}
		switch {
		case r.URL.Host == "www.douyin.com" && strings.Contains(r.URL.Path, "im/upload/config"):
			return reply(convBody)
		case r.URL.Host == imVODHost:
			q := r.URL.Query()
			switch q.Get("Action") {
			case "ApplyUploadInner":
				if q.Get("FileType") != "image" || q.Get("SpaceName") != "zhenzhen" {
					t.Errorf("apply %v", q)
				}
				return reply(applyBody)
			case "CommitUploadInner":
				if q.Get("EncryptionKey") != "enckey" || q.Get("EncryptionMode") != "3" {
					t.Errorf("commit %v", q)
				}
				return reply(commitBody)
			}
			t.Errorf("vod action %q", q.Get("Action"))
		case r.URL.Host == "up.example.com":
			if r.URL.Path != "/upload/v1/store/uri" || r.Header.Get("Content-CRC32") != "1e86d94b" ||
				r.Header.Get("X-Upload-Server-Gcm-Encryption-Key") != "enckey" {
				t.Errorf("put %s %v", r.URL.Path, r.Header)
			}
			return reply(`{"code":2000,"message":"Success"}`)
		case r.URL.Path == "/v1/message/send":
			sent = imTestRequest(t, r, 100)
			return reply(string(imTestReply(100, pb(nil).uint(3, 0))))
		}
		t.Errorf("asked %s%s", r.URL.Host, r.URL.Path)
		return reply(`{}`)
	})}}
	c.login.Store(&login{cookie: "sessionid=s"})
	ch := &Chat{ID: "0:1:1:2", Type: 1, ShortID: 3, Ticket: "ticket"}
	m, err := c.SendImage(ch, []byte("imagebytes"), "a.jpg", 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Mine || m.Text != "[图片]" {
		t.Fatalf("message %+v", m)
	}
	fs, _ := fields(sent)
	var content string
	for _, f := range fs {
		if f.n == 4 {
			content = string(f.raw)
		}
		if f.n == 6 && f.v != 27 {
			t.Fatalf("message type %d, want 27", f.v)
		}
	}
	var card struct {
		Awe int `json:"aweType"`
		Res struct {
			OID  string `json:"oid"`
			Skey string `json:"skey"`
			MD5  string `json:"md5"`
			Size int    `json:"data_size"`
		} `json:"resource_url"`
	}
	if err := json.Unmarshal([]byte(content), &card); err != nil {
		t.Fatal(err)
	}
	if card.Awe != 2702 || card.Res.OID != "dm/object" || card.Res.Skey != "skey" || card.Res.MD5 != "md5" || card.Res.Size != len("imagebytes") {
		t.Fatalf("content %s", content)
	}
}

// A send Douyin answers with an expired ticket (check 2) is tried again with
// a fresh one.
func TestSendRetriesExpiredTicket(t *testing.T) {
	sends := 0
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		reply := func(body []byte) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
		switch r.URL.Path {
		case "/v1/conversation/get_ticket":
			return reply(imTestReply(2005, pb(nil).str(1, "fresh")))
		case "/v1/message/send":
			sends++
			body := imTestRequest(t, r, 100)
			fs, _ := fields(body)
			var ticket string
			for _, f := range fs {
				if f.n == 7 {
					ticket = string(f.raw)
				}
			}
			if ticket != "fresh" {
				return reply(imTestReply(100, pb(nil).uint(3, 1).uint(5, 2)))
			}
			return reply(imTestReply(100, pb(nil).uint(3, 0)))
		}
		return reply(nil)
	})}}
	c.login.Store(&login{cookie: "sessionid=s"})
	ch := &Chat{ID: "0:1:1:2", Type: 1, Ticket: "stale"}
	if _, err := c.SendText(ch, "哈喽"); err != nil {
		t.Fatal(err)
	}
	if sends != 2 || ch.Ticket != "fresh" {
		t.Fatalf("sends %d, ticket %q", sends, ch.Ticket)
	}
}

// parseQuery is a small helper for tests that read what a request carried.
func parseQuery(t *testing.T, r *http.Request) url.Values {
	t.Helper()
	return r.URL.Query()
}
