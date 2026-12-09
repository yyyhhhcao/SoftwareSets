package app

import "github.com/egoist/mygo/ui"

func (a *app) sideAlignedHeader(c *ui.Context, width, height float32, windowBar, book bool) {
	tools := func() {
		button := func(icon *ui.SVG, label string) bool {
			return iconButton(c, icon, 16, pal.muted, label).Tooltip(tl(label)).Clicked()
		}
		if a.split.side != modeNone {
			if !book && button(iconSearch, "副栏搜索") {
				a.splitSearch()
			}
			if button(iconShuffle, "交换主副栏") {
				a.splitSwap()
			}
		}
		if button(onOff(a.split.zoomed, iconShrink, iconExpand), onOff(a.split.zoomed, "退出副栏全屏", "副栏全屏")) {
			a.split.zoomed = !a.split.zoomed
		}
		if !a.split.zoomed && button(iconLayers, onOff(a.split.vertical, "改为左右分屏", "改为上下分屏")) {
			a.split.vertical = !a.split.vertical
		}
		if button(iconClose, "关闭分屏") {
			a.splitClose()
		}
	}
	narrow := windowBar && width < 600
	right, left := float32(12), float32(10)
	if windowBar {
		right += windowTitleBarRight(c)
	}
	if a.split.zoomed {
		left += c.TitleBar().Left
	}
	ui.Row(c.Key("split-aligned-top")).Height(height).Padding(0, right, 0, left).Gap(4).AlignItems(ui.Center).Background(pal.bg).DragWindow().Children(func() {
		a.sideModeSwitcher(c)
		if !narrow {
			tools()
		}
		ui.Spacer(c)
		if windowBar {
			a.windowTopControls(c, narrow)
		}
	})
	if narrow {
		ui.Row(c.Key("split-side-actions")).Height(36).PaddingX(10).Gap(4).AlignItems(ui.Center).Children(tools)
	}
}

// The side pane's section is independent of the main mode and its navigation.
func (a *app) sideNavigation(c *ui.Context, height float32, picking bool) {
	p := &a.split.picker

	rows := 3
	if a.split.side == modeHongguo {
		rows = 4
	}
	// Share the main dock's capsule, hover expansion and button styling.
	// Its position and visibility belong to this pane, not the main player.
	dock, look := a.dockFrameWithAutoHide(c, "split-side-nav", height, rows, 1, false)
	dock.Children(func() {
		item := func(key, label string, icon *ui.SVG) {
			active := p.section == key && picking
			if dockRow(c, "side-nav-"+key, icon, label, active, pal.strong, look, "", "副栏导航 · "+tl(label)) {
				p.section = key
				p.query = ""
				p.searched = ""
				p.gen++
				p.open = true
			}
		}
		item("历史", "历史", iconHistory)
		ui.Box(c.Key("side-nav-divider")).Height(1).Margin(2, 10).Background(pal.hairline)
		item("", "发现", iconCompass)
		switch a.split.side {
		case modeHongguo:
			item("真人剧", "真人剧", iconPlay)
			item("漫剧", "漫剧", iconGrid)
		case modeBili:
			item("热门", "热门", iconGrid)
		}
	})
}
