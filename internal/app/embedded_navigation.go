package app

import (
	_ "embed"
	"net/url"
	"strings"

	"github.com/egoist/mygo"
)

//go:embed embedded_navigation.js
var embeddedNavigationScript string

type embeddedNavigationPage interface {
	URL() string
	LoadURL(string) error
	SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions)
	OnWillNavigate(func(*mygo.NavigateEvent)) func()
}

// Resolve web links without handing mobile/desktop application protocols to the OS.
func embeddedWebURL(base, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		b, err := url.Parse(base)
		if err != nil {
			return ""
		}
		u = b.ResolveReference(u)
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil {
		return u.String()
	}
	if u.Scheme == "blob" {
		origin, err := url.Parse(u.Opaque)
		if err == nil && (origin.Scheme == "http" || origin.Scheme == "https") && origin.Hostname() != "" && origin.User == nil {
			return u.String()
		}
	}
	return ""
}

func keepNavigationInPage(p embeddedNavigationPage) {
	// Without a handler MyGo opens HTTP(S) popups in the system browser.
	p.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if address := embeddedWebURL(p.URL(), req.URL); address != "" {
			_ = p.LoadURL(address)
		}
		return nil
	})
	p.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != "about:blank" && embeddedWebURL(p.URL(), e.URL) == "" {
			e.PreventDefault()
		}
	})
}
