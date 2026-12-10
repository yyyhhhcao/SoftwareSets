package app

import (
	_ "embed"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const zhihuExploreURL = "https://www.zhihu.com/"

//go:embed zhihu_tablet.js
var zhihuTabletScript string

// zhihuApp hosts Zhihu's own website in a persistent native WebView.
// The site's login and content remain in its own browser session.
type zhihuApp struct {
	view *mygo.WebView
	err  string
}

// Identify WebKit as Safari without replacing the system browser engine.
// Windows retains WebView2's real Chromium/Edge UA (safariUA is empty there).
// Keep official login and content scripts on their native browser APIs.
func zhihuPageOptions() mygo.PageOptions {
	return mygo.PageOptions{
		Session:         mygo.DefaultSession(),
		UserAgentSuffix: safariUA,
		PreloadScript:   embeddedNavigationScript + "\n" + zhihuTabletScript,
	}
}

func (a *app) ensureZhihu() *zhihuApp {
	if a.zhihu == nil {
		a.zhihu = &zhihuApp{}
	}
	x := a.zhihu
	if x.view != nil {
		x.view.Page().SetAudioMuted(false)
		return x
	}
	if a.win == nil {
		return x
	}
	if !mygo.WebViewAvailable() {
		x.err = "当前系统不支持内嵌网页"
		return x
	}
	// Reuse the default persistent store so an existing Zhihu login
	// survives both mode switches and app restarts.
	view, err := a.win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Page: zhihuPageOptions()})
	if err != nil {
		x.err = err.Error()
		return x
	}
	x.view, x.err = view, ""
	keepNavigationInPage(view.Page())
	if err := view.Page().LoadURL(zhihuExploreURL); err != nil {
		view.Destroy()
		x.view, x.err = nil, err.Error()
		return x
	}
	view.Page().SetZoomFactor(1)
	return x
}

func (a *app) zhihuSuspend() {
	if a.zhihu != nil && a.zhihu.view != nil {
		a.zhihu.view.Page().SetAudioMuted(true)
	}
}

func (a *app) zhihuClose() {
	if a.zhihu != nil && a.zhihu.view != nil {
		a.zhihu.view.Destroy()
	}
	a.zhihu = nil
}

func (a *app) zhihuView(c *ui.Context) {
	x := a.ensureZhihu()
	ui.Box(c.Key("zhihu-root")).Fill().Children(func() {
		ui.Column(c.Key("zhihu-main")).Fill().Children(func() {
			ui.Row(c.Key("zhihu-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(8).
				AlignItems(ui.Center).DragWindow().Children(func() {
				a.brandSwitcher(c)
				if x.view != nil && iconButton(c.Key("zhihu-back"), iconBack, 16, pal.muted, "返回").Clicked() {
					x.view.Page().GoBack()
				}
			})
			if x.view != nil {
				ui.WebView(c.Key("zhihu-web"), x.view).Grow(1)
			} else {
				ui.Column(c.Key("zhihu-unavailable")).Grow(1).Center().Gap(10).Children(func() {
					ui.Text(c, tl("知乎页面暂时无法打开")).FontSize(16).TextColor(pal.text)
					if x.err != "" {
						ui.Text(c, tl(x.err)).FontSize(12).TextColor(pal.muted)
					}
					if ui.Button(c.Key("zhihu-retry"), tl("重试")).Clicked() {
						a.ensureZhihu()
					}
				})
			}
		})
		a.topRight(c)
	})
}
