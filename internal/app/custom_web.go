package app

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Configuration and optional PNG are compiled into both desktop builds.
//
//go:embed webplatform/*
var customWebFiles embed.FS

//go:embed tieba_tablet.js
var tiebaTabletScript string

// Keep platform-specific presentation out of other configurable websites.
func customWebPreload(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "tieba.baidu.com") {
		return tiebaTabletScript
	}
	return ""
}

type webPlatformConfig struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Icon string `json:"icon"`
}

func parseWebPlatformConfig(raw []byte) (webPlatformConfig, error) {
	var cfg webPlatformConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config.json: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return cfg, fmt.Errorf("config.json: expected one JSON object")
	}
	cfg.Name, cfg.URL, cfg.Icon = strings.TrimSpace(cfg.Name), strings.TrimSpace(cfg.URL), strings.TrimSpace(cfg.Icon)
	if cfg.Name == "" {
		cfg.Name = "网页平台"
	}
	if cfg.URL != "" {
		u, err := url.Parse(cfg.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return cfg, fmt.Errorf("url: use a complete HTTP(S) URL without embedded credentials")
		}
	}
	if cfg.Icon != "" && (!fs.ValidPath(cfg.Icon) || strings.Contains(cfg.Icon, "/") || !strings.HasSuffix(strings.ToLower(cfg.Icon), ".png")) {
		return cfg, fmt.Errorf("icon: use a PNG filename in the webplatform directory")
	}
	return cfg, nil
}

type webPlatformDefinition struct {
	config webPlatformConfig
	logo   *ui.Bitmap
	err    error
}

func loadWebPlatform(files fs.FS) webPlatformDefinition {
	def := webPlatformDefinition{config: webPlatformConfig{Name: "网页平台"}, logo: mustDecodeBitmap(logoPNG)}
	raw, err := fs.ReadFile(files, "webplatform/config.json")
	if err != nil {
		def.err = err
		return def
	}
	cfg, err := parseWebPlatformConfig(raw)
	if cfg.Name != "" {
		def.config = cfg
	}
	if err != nil {
		def.err = err
		return def
	}
	if cfg.Icon != "" {
		data, err := fs.ReadFile(files, "webplatform/"+cfg.Icon)
		if err != nil {
			def.err = fmt.Errorf("icon: %w", err)
			return def
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err != nil {
			def.err = fmt.Errorf("icon: %w", err)
			return def
		}
		def.logo = bitmap
	}
	return def
}

var customPlatform = loadWebPlatform(customWebFiles)

type customWebApp struct {
	view *mygo.WebView
	err  string
}

func (a *app) ensureCustomWeb() *customWebApp {
	if a.customWeb == nil {
		a.customWeb = &customWebApp{}
	}
	w := a.customWeb
	if w.view != nil {
		w.view.Page().SetAudioMuted(false)
		return w
	}
	if customPlatform.err != nil {
		w.err = customPlatform.err.Error()
		return w
	}
	if customPlatform.config.URL == "" || a.win == nil {
		return w
	}
	if !mygo.WebViewAvailable() {
		w.err = "当前系统不支持内嵌网页"
		return w
	}
	view, err := a.win.NewWebView(mygo.WebViewOptions{
		URL: "about:blank",
		Page: mygo.PageOptions{
			Session: mygo.DefaultSession(), ZoomFactor: 1,
			PreloadScript: embeddedNavigationScript + "\n" + customWebPreload(customPlatform.config.URL),
		},
	})
	if err != nil {
		w.err = err.Error()
		return w
	}
	w.view, w.err = view, ""
	keepNavigationInPage(view.Page())
	if err := view.Page().LoadURL(customPlatform.config.URL); err != nil {
		view.Destroy()
		w.view, w.err = nil, err.Error()
	}
	return w
}

func (a *app) customWebSuspend() {
	if a.customWeb != nil && a.customWeb.view != nil {
		a.customWeb.view.Page().SetAudioMuted(true)
	}
}
func (a *app) customWebClose() {
	if a.customWeb != nil && a.customWeb.view != nil {
		a.customWeb.view.Destroy()
	}
	a.customWeb = nil
}
func (a *app) customWebView(c *ui.Context) {
	w := a.ensureCustomWeb()
	ui.Box(c.Key("custom-web-root")).Fill().Children(func() {
		ui.Column(c.Key("custom-web-main")).Fill().Children(func() {
			ui.Row(c.Key("custom-web-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
				a.brandSwitcher(c)
				if w.view != nil {
					if iconButton(c.Key("custom-web-back"), iconBack, 16, pal.muted, "返回").Clicked() {
						w.view.Page().GoBack()
					}
					if iconButton(c.Key("custom-web-reload"), iconRefresh, 16, pal.muted, "刷新").Clicked() {
						w.view.Page().Reload()
					}
				}
			})
			if w.view != nil {
				ui.WebView(c.Key("custom-web-page"), w.view).Grow(1)
			} else {
				ui.Column(c.Key("custom-web-empty")).Grow(1).Center().Gap(12).Padding(24).Children(func() {
					ui.Text(c, tl("网页平台配置")).FontSize(18).TextColor(pal.text)
					ui.Text(c, tl("填写配置文件中的网址并重新构建，即可启用网页平台。")).FontSize(13).TextColor(pal.muted)
					ui.Text(c, "internal/app/webplatform/config.json").FontSize(12).TextColor(pal.muted)
					if w.err != "" {
						ui.Text(c, tl(w.err)).FontSize(12).TextColor(pal.muted)
					}
					if customPlatform.config.URL != "" && ui.Button(c.Key("custom-web-retry"), tl("重试")).Clicked() {
						a.ensureCustomWeb()
					}
				})
			}
		})
		a.topRight(c)
	})
}
