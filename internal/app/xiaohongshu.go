package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const xhsExploreURL = "https://www.xiaohongshu.com/explore"

// xhsApp hosts Xiaohongshu's own website in a persistent native WebView.
// The site's login and content remain in its own browser session.
type xhsApp struct {
	view *mygo.WebView
	err  string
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
	view, err := a.win.NewWebView(mygo.WebViewOptions{URL: xhsExploreURL, Page: mygo.PageOptions{Session: mygo.DefaultSession()}})
	if err != nil {
		x.err = err.Error()
		return x
	}
	x.view, x.err = view, ""
	view.Page().SetZoomFactor(xhsZoom(a.xhsGridDensity))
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

			})
			ui.Row(c.Key("xhs-layout-tools")).Height(42).PaddingX(16).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				before := a.xhsGridDensity
				layoutDensityBar(c, "xhs", &a.xhsGridDensity)
				if before != a.xhsGridDensity && x.view != nil {
					x.view.Page().SetZoomFactor(xhsZoom(a.xhsGridDensity))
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

func xhsZoom(density string) float64 {
	switch density {
	case "medium":
		return 1
	case "compact":
		return 0.8
	default:
		return 1.2
	}
}
