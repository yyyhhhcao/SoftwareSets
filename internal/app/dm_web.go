package app

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	_ "golang.org/x/image/webp"
)

//go:embed dm_web.html
var dmWebHTML []byte

// dmWeb keeps the local browser's messages on the same signed Douyin page as
// the desktop UI. It only listens on loopback and requires a one-time URL key.
type dmWeb struct {
	a      *app
	key    string
	origin string
	mu     sync.Mutex
	chats  map[string]*dy.Chat
}

func (a *app) startDMWeb(port string) (*http.Server, string, error) {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, "", errors.New("MYDOUYIN_DM_PORT 必须是 1 到 65535 的端口")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, "", err
	}
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	p := &dmWeb{a: a, key: hex.EncodeToString(secret[:]), origin: "http://127.0.0.1:" + port, chats: map[string]*dy.Chat{}}
	srv := &http.Server{Handler: p.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("douyin: private message web: %v", err)
		}
	}()
	return srv, p.origin + "/?k=" + p.key, nil
}

func (p *dmWeb) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", p.home)
	mux.HandleFunc("GET /api/status", p.status)
	mux.HandleFunc("POST /api/login", p.login)
	mux.HandleFunc("GET /api/chats", p.listChats)
	mux.HandleFunc("GET /api/image", p.image)
	mux.HandleFunc("POST /api/text", p.sendText)
	mux.HandleFunc("POST /api/image", p.sendImage)
	mux.HandleFunc("GET /api/sharees", p.sharees)
	mux.HandleFunc("POST /api/share", p.share)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != strings.TrimPrefix(p.origin, "http://") {
			http.Error(w, "host rejected", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func (p *dmWeb) authorized(r *http.Request) bool {
	c, err := r.Cookie("mydouyin_dm")
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.key)) == 1
}

func (p *dmWeb) guard(w http.ResponseWriter, r *http.Request) bool {
	if !p.authorized(r) {
		http.Error(w, "请从启动日志中的本机链接打开页面", http.StatusUnauthorized)
		return false
	}
	if r.Method == http.MethodPost && r.Header.Get("Origin") != p.origin {
		http.Error(w, "origin rejected", http.StatusForbidden)
		return false
	}
	return true
}

func (p *dmWeb) home(w http.ResponseWriter, r *http.Request) {
	if k := r.URL.Query().Get("k"); k != "" && subtle.ConstantTimeCompare([]byte(k), []byte(p.key)) == 1 {
		http.SetCookie(w, &http.Cookie{Name: "mydouyin_dm", Value: p.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !p.guard(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(dmWebHTML)
}

func jsonReply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}

func jsonFailure(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func (p *dmWeb) status(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	var signedIn, verifying bool
	var qr, hint string
	p.a.call(func() {
		signedIn = p.a.signedIn
		if p.a.loginOpen {
			qr, hint, verifying = p.a.login.src, p.a.login.status, p.a.login.verify
		}
	})
	jsonReply(w, map[string]any{"signedIn": signedIn, "qr": qr, "hint": hint, "verify": verifying})
}

func (p *dmWeb) login(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	p.a.call(func() { p.a.openLogin() })
	jsonReply(w, map[string]bool{"ok": true})
}

type dmWebMessage struct {
	Text      string    `json:"text"`
	Mine      bool      `json:"mine"`
	Time      time.Time `json:"time"`
	ShareID   string    `json:"shareId,omitempty"`
	ImageURL  string    `json:"imageUrl,omitempty"`
	ImageFull string    `json:"imageFull,omitempty"`
}
type dmWebChat struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Group    bool           `json:"group"`
	Messages []dmWebMessage `json:"messages"`
}

func (p *dmWeb) listChats(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	chats, err := p.a.c.Chats()
	if err != nil {
		log.Printf("douyin: dm web list chats: %v", err)
		jsonFailure(w, err)
		return
	}
	p.chats = make(map[string]*dy.Chat, len(chats))
	out := make([]dmWebChat, 0, len(chats))
	for i := range chats {
		ch := &chats[i]
		p.chats[ch.ID] = ch
		row := dmWebChat{ID: ch.ID, Name: ch.Peer.Name, Group: ch.Group, Messages: make([]dmWebMessage, 0, len(ch.Msgs))}
		for j, m := range ch.Msgs {
			item := dmWebMessage{Text: m.Text, Mine: m.Mine, Time: m.Time, ShareID: m.Share.ID}
			if m.Image != nil {
				if m.Image.SKey != "" && m.Image.Thumb != "" {
					base := "/api/image?chat=" + url.QueryEscape(ch.ID) + "&index=" + strconv.Itoa(j)
					item.ImageURL, item.ImageFull = base, base+"&full=1"
				} else {
					item.ImageURL, item.ImageFull = m.Image.Thumb, m.Image.Full
				}
			}
			row.Messages = append(row.Messages, item)
		}
		out = append(out, row)
	}
	jsonReply(w, out)
}

func (p *dmWeb) image(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil || index < 0 {
		http.Error(w, "图片编号无效", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	ch := p.chats[r.URL.Query().Get("chat")]
	var img *dy.MessageImage
	if ch != nil && index < len(ch.Msgs) {
		img = ch.Msgs[index].Image
	}
	p.mu.Unlock()
	if img == nil || img.SKey == "" {
		http.Error(w, "图片不存在", http.StatusNotFound)
		return
	}
	raw := img.Thumb
	if r.URL.Query().Get("full") == "1" && img.Full != "" {
		raw = img.Full
	}
	data, err := p.a.c.DMImage(raw, img.SKey)
	if err != nil {
		log.Printf("douyin: dm web image: %v", err)
		http.Error(w, "图片暂时无法预览", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	_, _ = w.Write(data)
}

func (p *dmWeb) chat(id string) (*dy.Chat, error) {
	ch := p.chats[id]
	if ch == nil {
		return nil, errors.New("会话不存在，请刷新列表")
	}
	return ch, nil
}

func (p *dmWeb) sendText(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	var in struct {
		ChatID string `json:"chatId"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		http.Error(w, "请求格式不对", 400)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, err := p.chat(in.ChatID)
	if err == nil {
		_, err = p.a.c.SendText(ch, in.Text)
	}
	if err != nil {
		log.Printf("douyin: dm web text send: %v", err)
		jsonFailure(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (p *dmWeb) sendImage(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 21<<20)
	if err := r.ParseMultipartForm(20 << 20); err != nil {
		http.Error(w, "图片太大或格式不对", 400)
		return
	}
	f, header, err := r.FormFile("image")
	if err != nil {
		http.Error(w, "请选择图片", 400)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 20<<20+1))
	if err != nil || len(data) > 20<<20 {
		http.Error(w, "图片超过 20 MB", 400)
		return
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 {
		http.Error(w, "不支持的图片格式", 400)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, err := p.chat(r.FormValue("chatId"))
	if err == nil {
		_, err = p.a.c.SendImage(ch, data, header.Filename, config.Width, config.Height)
	}
	if err != nil {
		log.Printf("douyin: dm web image send: %v", err)
		jsonFailure(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (p *dmWeb) sharees(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	us, err := p.a.c.ShareFriends()
	if err != nil {
		jsonFailure(w, err)
		return
	}
	jsonReply(w, us)
}

func (p *dmWeb) share(w http.ResponseWriter, r *http.Request) {
	if !p.guard(w, r) {
		return
	}
	var in struct {
		VideoID  string `json:"videoId"`
		ShareeID string `json:"shareeId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		http.Error(w, "请求格式不对", 400)
		return
	}
	if len(in.VideoID) < 8 || len(in.VideoID) > 30 {
		http.Error(w, "请输入抖音视频 ID", 400)
		return
	}
	if _, err := strconv.ParseUint(in.VideoID, 10, 64); err != nil {
		http.Error(w, "视频 ID 格式不对", 400)
		return
	}
	us, err := p.a.c.ShareFriends()
	if err != nil {
		jsonFailure(w, err)
		return
	}
	var to *dy.Sharee
	for i := range us {
		if us[i].ID == in.ShareeID {
			to = &us[i]
			break
		}
	}
	if to == nil {
		http.Error(w, "分享对象不在抖音列表中", 400)
		return
	}
	v, err := p.a.c.Video(in.VideoID)
	if err == nil {
		err = p.a.c.ShareTo(v, *to, false)
	}
	if err != nil {
		jsonFailure(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}
