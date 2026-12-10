package app

import (
	_ "embed"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const xhsExploreURL = "https://www.xiaohongshu.com/explore"

//go:embed xiaohongshu_tablet.js
var xhsTabletScript string

// xhsApp hosts Xiaohongshu's own website in a persistent native WebView.
// The site's login and content remain in its own browser session.
type xhsApp struct {
	view *mygo.WebView
	err  string
}

// Keep WebKit identifiable as Safari for the creator site's browser gate.
// Windows retains WebView2's real Chromium/Edge UA (safariUA is empty there).
// This does not emulate APIs or bypass the creator site's capability checks.
func xhsPageOptions() mygo.PageOptions {
	return mygo.PageOptions{
		Session:         mygo.DefaultSession(),
		UserAgentSuffix: safariUA,
		PreloadScript:   embeddedNavigationScript + "\n" + xhsTabletScript,
	}
}

func (a *app) ensureXHS() *xhsApp {
	if a.xhs == nil {
		a.xhs = &xhsApp{}
	}
	x := a.xhs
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
	// Reuse the default persistent store so an existing Xiaohongshu login
	// survives both mode switches and app restarts.
	view, err := a.win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Page: xhsPageOptions()})
	if err != nil {
		x.err = err.Error()
		return x
	}
	x.view, x.err = view, ""
	keepNavigationInPage(view.Page())
	if err := view.Page().LoadURL(xhsExploreURL); err != nil {
		view.Destroy()
		x.view, x.err = nil, err.Error()
		return x
	}
	view.Page().SetZoomFactor(1)
	return x
}

func (a *app) xhsSuspend() {
	if a.xhs != nil && a.xhs.view != nil {
		a.xhs.view.Page().SetAudioMuted(true)
	}
}

func (a *app) xhsClose() {
	if a.xhs != nil && a.xhs.view != nil {
		a.xhs.view.Destroy()
	}
	a.xhs = nil
}

func (a *app) xhsView(c *ui.Context) {
	x := a.ensureXHS()
	ui.Box(c.Key("xhs-root")).Fill().Children(func() {
		ui.Column(c.Key("xhs-main")).Fill().Children(func() {
			ui.Row(c.Key("xhs-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(8).
				AlignItems(ui.Center).DragWindow().Children(func() {
				a.brandSwitcher(c)
				if x.view != nil && iconButton(c.Key("xhs-back"), iconBack, 16, pal.muted, "返回").Clicked() {
					x.view.Page().GoBack()
				}
			})
			if x.view != nil {
				ui.WebView(c.Key("xhs-web"), x.view).Grow(1)
			} else {
				ui.Column(c.Key("xhs-unavailable")).Grow(1).Center().Gap(10).Children(func() {
					ui.Text(c, tl("小红书页面暂时无法打开")).FontSize(16).TextColor(pal.text)
					if x.err != "" {
						ui.Text(c, tl(x.err)).FontSize(12).TextColor(pal.muted)
					}
					if ui.Button(c.Key("xhs-retry"), tl("重试")).Clicked() {
						a.ensureXHS()
					}
				})
			}
		})
		a.topRight(c)
	})
}
