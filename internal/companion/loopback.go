package companion

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LoopbackSegment is the path segment under a device's engine route that
// relays the desktop's loopback URLs: <engine>/_loopback/<port>/<path>?<query>
// reaches http://127.0.0.1:<port>/<path>?<query> on the desktop. Spiders in
// the engine hand out such URLs (a chunked download proxy on 19979, the
// engine's own /proxy), which a TV cannot dial itself (#298). tvbox sends a
// TV's loopback requests here (tvbox.LoopbackRelaySegment).
//
// Only ports the engine handed this device are relayed, so a paired TV
// reaches the engine's media and not every service on the desktop's
// loopback, and nothing beyond it.
const LoopbackSegment = "_loopback"

// loopbackGrantTTL is how long a port the engine handed out stays relayed
// after it was last seen.
const loopbackGrantTTL = 12 * time.Hour

// maxGrantScan is how much of a textual response is scanned for ports.
const maxGrantScan = 8 << 20

// loopbackURLRe finds loopback http URLs in a body, also with JSON-escaped
// slashes, as the engine nests spider JSON in strings: the port is group 1.
var loopbackURLRe = regexp.MustCompile(`(?i)http:(?:\\*/){2}(?:127\.0\.0\.1|localhost|\[::1\]):(\d{1,5})`)

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

// parsePort accepts a port in canonical decimal form only.
func parsePort(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != s {
		return 0, false
	}
	return n, true
}

func (s *Server) grantPort(device, port string) {
	n, ok := parsePort(port)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grants[device] == nil {
		s.grants[device] = map[int]time.Time{}
	}
	s.grants[device][n] = time.Now().Add(loopbackGrantTTL)
}

func (s *Server) granted(device string, port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.grants[device][port])
}

// grantFrom grants the loopback ports a response hands out, in its Location
// or its textual body (scanned as the TV reads it). With relative, a
// relative Location is made absolute on the loopback origin, so the TV
// relays it again instead of resolving it against the relay path.
func (s *Server) grantFrom(device string, resp *http.Response, relative bool) {
	if loc := resp.Header.Get("Location"); loc != "" {
		if u, err := url.Parse(loc); err == nil {
			if relative && !u.IsAbs() && resp.Request != nil {
				u = resp.Request.URL.ResolveReference(u)
				resp.Header.Set("Location", u.String())
			}
			if u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
				s.grantPort(device, u.Port())
			}
		}
	}
	if textual(resp.Header.Get("Content-Type")) {
		resp.Body = &grantScanner{ReadCloser: resp.Body, left: maxGrantScan, grant: func(port string) { s.grantPort(device, port) }}
	}
}

// textual reports a body that may carry URLs: JSON, text, playlists, XML.
// Media bodies stream through unscanned.
func textual(contentType string) bool {
	ct := strings.ToLower(contentType)
	if ct == "" {
		return true
	}
	for _, t := range []string{"json", "text/", "mpegurl", "xml", "javascript"} {
		if strings.Contains(ct, t) {
			return true
		}
	}
	return false
}

// grantScanner grants each loopback port in the first left bytes read
// through it. A match running into the end of what was read waits for the
// next read, so a port split across reads is not granted cut short.
type grantScanner struct {
	io.ReadCloser
	tail  []byte
	left  int
	grant func(port string)
}

const grantScanOverlap = 128

func (g *grantScanner) Read(p []byte) (int, error) {
	n, err := g.ReadCloser.Read(p)
	if g.left > 0 && (n > 0 || err != nil) {
		chunk := p[:min(n, g.left)]
		g.left -= len(chunk)
		buf := append(g.tail, chunk...)
		done := err != nil || g.left == 0
		for _, m := range loopbackURLRe.FindAllSubmatchIndex(buf, -1) {
			if m[1] == len(buf) && !done {
				continue
			}
			g.grant(string(buf[m[2]:m[3]]))
		}
		g.tail = bytes.Clone(buf[max(0, len(buf)-grantScanOverlap):])
	}
	return n, err
}

// loopback relays a device's request under <engine>/_loopback/<port>/ to
// that port on 127.0.0.1, headers (Range, Referer, Cookie) and query as
// sent, if the engine handed the device that port.
func (s *Server) loopback(w http.ResponseWriter, r *http.Request, device string) {
	esc := r.URL.EscapedPath()
	i := strings.Index(esc, "/"+LoopbackSegment+"/")
	if i < 0 {
		http.Error(w, "bad loopback path", http.StatusBadRequest)
		return
	}
	portStr, rawPath, _ := strings.Cut(esc[i+len(LoopbackSegment)+2:], "/")
	rawPath = "/" + rawPath
	port, ok := parsePort(portStr)
	path, err := url.PathUnescape(rawPath)
	if !ok || err != nil {
		http.Error(w, "bad loopback path", http.StatusBadRequest)
		return
	}
	if !s.granted(device, port) {
		http.Error(w, "电脑本机的这个端口不是安卓源引擎给出的播放地址", http.StatusForbidden)
		return
	}
	host := net.JoinHostPort("127.0.0.1", portStr)
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", host
			pr.Out.URL.Path, pr.Out.URL.RawPath = path, rawPath
			pr.Out.Host = host
			pr.Out.Header.Set("Accept-Encoding", "identity")
		},
		ModifyResponse: func(resp *http.Response) error {
			s.grantFrom(device, resp, true)
			return nil
		},
		FlushInterval: -1, // chunked media goes out as it arrives
	}
	rp.ServeHTTP(w, r)
}
