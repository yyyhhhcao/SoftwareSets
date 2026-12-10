package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const douyinCreatorURL = "https://creator.douyin.com/creator-micro/content/upload"

// A separate page prevents background signing/DM requests from navigating away
// from an upload. It shares only the active Douyin account's persistent session.
type douyinCreator struct {
	view *mygo.WebView
	open bool
	err  string
}

func creatorPageOptions(session *mygo.Session) mygo.PageOptions {
	return mygo.PageOptions{Session: session, UserAgentSuffix: safariUA, PreloadScript: embeddedNavigationScript, ZoomFactor: 1}
}

func (a *app) openDouyinCreator() {
	if a.mode != modeDouyin || a.accountBusy() {
		return
	}
	a.pausePlayback()
	a.dyCreator.open = true
	a.ensureDouyinCreator()
}

func (a *app) ensureDouyinCreator() {
	d := &a.dyCreator
	if d.view != nil {
		d.view.Page().SetAudioMuted(false)
		return
	}
	if a.win == nil {
		return
	}
	v, err := a.win.NewWebView(mygo.WebViewOptions{URL: "about:blank", Page: creatorPageOptions(a.web.session.Load())})
	if err != nil {
		d.err = err.Error()
		return
	}
	keepNavigationInPage(v.Page())
	v.Page().OnDidFailLoad(func(err *mygo.LoadError) {
		a.post(func() {
			if a.dyCreator.view == v {
				a.dyCreator.err = err.Description
			}
		})
	})
	if err := v.Page().LoadURL(douyinCreatorURL); err != nil {
		v.Destroy()
		d.err = err.Error()
		return
	}
	d.view, d.err = v, ""
}

// Returning to browsing retains the live document and any upload in progress.
func (a *app) hideDouyinCreator() {
	a.dyCreator.open = false
	a.suspendDouyinCreator()
}
func (a *app) suspendDouyinCreator() {
	if a.dyCreator.view != nil {
		a.dyCreator.view.Page().SetAudioMuted(true)
	}
}
func (a *app) closeDouyinCreator() {
	if a.dyCreator.view != nil {
		a.dyCreator.view.Destroy()
	}
	a.dyCreator = douyinCreator{}
}

func (a *app) douyinCreatorView(c *ui.Context) {
	d := &a.dyCreator
	ui.Column(c.Key("dy-creator")).Fill().Children(func() {
		ui.Row(c.Key("dy-creator-bar")).Height(topBarHeight).Padding(0, 12, 0, brandBarLeft()).Gap(12).AlignItems(ui.Center).DragWindow().Children(func() {
			a.brandSwitcher(c)
			if ui.Button(c.Key("dy-creator-return"), tl("返回浏览")).Clicked() {
				a.hideDouyinCreator()
			}
			ui.Text(c, tl("抖音投稿 · 官方创作者中心")).FontSize(14).TextColor(pal.text)
		})
		if d.view != nil {
			if d.err != "" {
				ui.Row(c.Key("dy-creator-load-error")).Padding(8).Gap(12).Children(func() {
					ui.Text(c, tl("页面加载失败："+d.err)).TextColor(pal.muted).Grow(1)
					if ui.Button(c.Key("dy-creator-reload"), tl("重试加载")).Clicked() {
						d.err = ""
						d.view.Page().Reload()
					}
				})
			}
			ui.WebView(c.Key("dy-creator-page"), d.view).Grow(1)
		} else {
			ui.Column(c.Key("dy-creator-error")).Grow(1).Center().Gap(12).Children(func() {
				ui.Text(c, tl("投稿页面暂时无法打开")).TextColor(pal.text)
				ui.Text(c, tl(d.err)).TextColor(pal.muted)
				if ui.Button(c.Key("dy-creator-retry"), tl("重试")).Clicked() {
					a.ensureDouyinCreator()
				}
			})
		}
	})
}
