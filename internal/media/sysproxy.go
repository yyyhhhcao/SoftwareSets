package media

import (
	"net"
	"path"
	"strings"
)

// proxyWhere tells whether the proxies of a ProxyServer value ("host:port",
// or "http=host:port;https=host:port") are on this machine.
func proxyWhere(server string) string {
	for _, p := range strings.Split(server, ";") {
		if _, v, ok := strings.Cut(p, "="); ok {
			p = v
		}
		p = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "http://"), "https://"))
		host, _, err := net.SplitHostPort(p)
		if err != nil {
			host = p
		}
		if ip := net.ParseIP(host); !(strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()) {
			return "remote"
		}
	}
	return "local"
}

// bypassesLoopback tells whether a ProxyOverride list takes 127.0.0.1 past
// the proxy: <local> does not, it is for names without a dot.
func bypassesLoopback(override string) bool {
	for _, e := range strings.Split(override, ";") {
		if ok, _ := path.Match(strings.ToLower(strings.TrimSpace(e)), "127.0.0.1"); ok {
			return true
		}
	}
	return false
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
