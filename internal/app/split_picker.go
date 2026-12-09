package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/tvbox"

	"github.com/egoist/mygo/ui"
)

// splitPicker is the side pane's own way to choose what it plays: a search of
// the side's mode, what was watched there, and what the mode's home offers.
// A pick plays in the side; the main pane, its mode and its search box
// (a.query) stay as they are.
type splitPicker struct {
	section   string
	open      bool    // shown over what the side plays; a side playing nothing shows it anyway
	mode      appMode // the side mode the search below is for
	query     string
	searchBox ui.Handle
	searched  string // the query results answer, "" before a search
	results   []hub.Item
	searching bool
	searchErr string
	gen       int
	hist      map[hub.Source]*splitHist // the site's own history, by source, as last read
}

// splitHist is one source's site history as the picker last read it.
type splitHist struct {
	items   []hub.Item
	loading bool
	at      time.Time
}

const (
	splitPickRecent = 10
	splitPickFeed   = 12

	// A pick is a poster for the portrait sources (红果, 人人, MyTV) and a
	// 16:9 cover for the rest, as many to a row as are this wide, a list
	// row each where two 16:9 covers do not fit.
	splitPickPad    = float32(12)
	splitPickGap    = float32(10)
	splitPosterMin  = float32(104)
	splitWideMin    = float32(168)
	splitShelfPost  = float32(96) // 继续看's, scrolled sideways
	splitShelfWide  = float32(164)
	splitPosterTall = float32(4) / 3
	splitWideTall   = float32(9) / 16
)

// splitPlay starts it in the side pane, from where it stopped: no mode
// switches, and the main pane plays on.
func (a *app) splitPlay(it hub.Item) {
	if !a.split.on || it.ID == "" || modeHubSource(a.split.side) != it.Source {
		return
	}
	a.split.picker.open = false
	a.hubResume(it)
}

// splitPickerSearch searches the side's mode for the picker's query.
func (a *app) splitPickerSearch() {
	p := &a.split.picker
	q := strings.TrimSpace(p.query)
	if q == "" {
		return
	}
	src := modeHubSource(a.split.side)
	if a.hub != nil {
		a.hub.RecordSearch(q, src)
	}
	p.gen++
	gen := p.gen
	p.searched, p.results, p.searching, p.searchErr = q, nil, true, ""
	prov := a.splitProvider(src)
	if prov == nil {
		p.searching, p.searchErr = false, "这个模式还没准备好"
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		items, err := prov.Search(ctx, q)
		cancel()
		a.post(func() {
			if gen != p.gen {
				return
			}
			p.searching, p.results = false, items
			if err != nil {
				p.searchErr = err.Error()
			}
		})
	}()
}

// splitProvider is src's hub provider, its mode set up first.
func (a *app) splitProvider(src hub.Source) hub.Provider {
	a.hubEnsure(src)
	for _, prov := range a.hubProviders() {
		if prov.Source() == src {
			return prov
		}
	}
	return nil
}

// splitRecent is what was watched in src, newest first: the local log at
// once, the site's own history merged in as it comes, read again after a
// minute.
func (a *app) splitRecent(src hub.Source) []hub.Item {
	p := &a.split.picker
	if p.hist == nil {
		p.hist = map[hub.Source]*splitHist{}
	}
	h := p.hist[src]
	if h == nil {
		h = &splitHist{}
		p.hist[src] = h
	}
	if !h.loading && time.Since(h.at) > time.Minute {
		if prov := a.splitProvider(src); prov != nil {
			h.loading = true
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				items, _ := prov.Recent(ctx)
				cancel()
				a.post(func() { h.items, h.loading, h.at = items, false, time.Now() })
			}()
		}
	}
	if a.hub == nil {
		return nil
	}
	var local []hub.Item
	for _, it := range a.hub.Recent(0) {
		if it.Source == src {
			local = append(local, it)
		}
	}
	return a.hub.Visible(hub.Merge(local, h.items))
}

// splitFeed is what m's home offers, loading it the first time: the same
// lists the mode shows in the main pane, whose own loading waits for that.
func (a *app) splitFeed(m appMode) (items []hub.Item, loading bool, errText string) {
	switch m {
	case modeHongguo:
		h := a.ensureHG()
		channel := hgDiscoverChannels[0]
		if a.split.picker.section == "真人剧" || a.split.picker.section == "漫剧" {
			channel = a.split.picker.section
		}
		l := h.discoverList(channel)
		if !l.loaded && !l.loading && l.err.Kind == hg.ErrKindNone {
			a.hgLoadDiscover(channel, true)
		}
		for _, s := range l.items {
			items = append(items, hub.Item{Source: hub.Hongguo, ID: s.ID, Title: s.Title, Author: strings.Join(s.Actors, " "), Cover: s.CoverURL})
		}
		return items, l.loading, l.err.Message
	case modeBili:
		b := a.ensureBili()
		if b == nil {
			return nil, false, ""
		}
		l := b.homeList(0)
		if a.split.picker.section == "热门" {
			l = b.popular
			if !l.loaded && !l.loading && l.err == "" {
				a.biliLoadPopular(false)
			}
		}
		if !l.loaded && !l.loading && l.err == "" {
			if a.split.picker.section != "热门" {
				a.biliLoadHome(0, false)
			}
		}
		for _, v := range l.items {
			items = append(items, hub.Item{Source: hub.Bili, ID: v.BVID, Title: v.Title, Author: v.Owner.Name, Cover: v.Cover, Duration: v.Duration})
		}
		return items, l.loading, l.err
	case modeYouTube:
		y := a.ensureYT()
		if y == nil {
			return nil, false, ""
		}
		if !y.home.loaded && !y.home.loading && y.home.err == "" {
			a.ytLoadHome(true)
		}
		return ytHubItems(y.home.items), y.home.loading, y.home.err
	case modeRenren:
		r := a.ensureRR()
		if r == nil {
			return nil, false, ""
		}
		ch, ok := r.activeChannel()
		if !ok {
			if !r.chanLoaded && !r.chanLoading && r.chanErr == "" {
				a.rrLoadChannels() // and the channel's home after
			}
			return nil, r.chanLoading, r.chanErr
		}
		feed := r.homeFeed(rrChannelFeedKey(ch))
		if !feed.loaded && !feed.loading && feed.err == "" {
			a.rrLoadHome(ch, false)
		}
		for _, sec := range feed.sections {
			for _, d := range sec.Items {
				items = append(items, hub.Item{Source: hub.Renren, ID: d.ID, Title: d.Title, Author: strings.Join(rrNonEmpty(d.Area, d.Year), " · "), Cover: d.CoverURL})
			}
		}
		for _, d := range feed.flowItems {
			items = append(items, hub.Item{Source: hub.Renren, ID: d.ID, Title: d.Title, Cover: d.CoverURL})
		}
		return items, feed.loading, feed.err
	case modeTVBox:
		t := a.ensureTV()
		if t.svc == nil {
			return nil, false, ""
		}
		if t.loaded == nil {
			if !t.configLoading && t.configErr == "" {
				sub, ok := t.initialSub()
				if !ok {
					return nil, false, "先在 MyTV 里添加订阅"
				}
				a.tvActivateSub(sub)
			}
			return nil, t.configLoading, t.configErr
		}
		if !t.homeLoaded && !t.homeLoading && t.homeErr == "" {
			a.tvLoadHome()
		}
		vods := t.homeItems
		if len(vods) == 0 && t.vodList != nil {
			vods = t.vodList.items
		}
		for _, v := range vods {
			if tvPlayable(v) {
				items = append(items, hub.Item{Source: hub.TVBox, ID: tvHubEncodeID(v.SiteKey, v.ID), Title: v.Title, Author: tvJoin(v.Remarks), Cover: v.CoverURL})
			}
		}
		return items, t.homeLoading, t.homeErr
	case modeLive:
		return a.liveSplitFeed()
	}
	return nil, false, ""
}

// tvPlayable reports whether v opens a player: not a folder, an action card
// or a wall entry that only searches.
func tvPlayable(v tvbox.Vod) bool {
	return v.SiteKey != "" && v.ID != "" && v.ID != "msearchdetail" && v.ID != "no_data" && !v.Folder && v.Action == ""
}

// sidePicker fills the side's stage, w wide, with the picker: the search box,
// and below it the search's results or, before one, the main pane's video to
// take, what was watched in the side's mode and what its home offers.
func (a *app) sidePicker(c *ui.Context, playing bool, w float32) {
	m := a.split.side
	p := &a.split.picker
	if p.mode != m { // another mode beside: its search starts afresh
		p.gen++
		p.mode, p.query, p.searched, p.results, p.searching, p.searchErr = m, "", "", nil, false, ""
	}
	ui.Column(c.Key("split-picker")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(pal.bg).Children(func() {
		ui.Row(c.Key("split-picker-head")).Padding(10, 10, 6, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			field := ui.Row(c.Key("split-picker-field")).Grow(1).Shrink(1).MinWidth(0).Height(34).Radius(10).PaddingStart(12).
				AlignItems(ui.Center).Background(pal.searchTint).Border(1, onOff(c.Focused(p.searchBox), pal.focusBorder, pal.searchBorder))
			field.Children(func() {
				ui.Icon(c, iconSearch).Size(13, 13).TextColor(pal.faint)
				in := ui.TextInputBase(c.Key("split-picker-search"), &p.query).Bind(&p.searchBox).Grow(1).Shrink(1).MinWidth(0).Margin(0, 8).
					Placeholder(tl("在 " + modeTitle(m) + " 里搜索")).FontSize(13).Label(tl("副栏搜索框"))
				if in.Submitted() {
					a.splitPickerSearch()
				}
				if p.query != "" && iconButton(c.Key("split-picker-clear"), iconClose, 12, pal.muted, "清空搜索").Clicked() {
					p.query = ""
				}
				ui.Box(c).Width(1).Height(16).Background(pal.hairline)
				if searchButton(c, "split-picker-go", 0).Clicked() {
					a.splitPickerSearch()
				}
			})
			if playing && ui.Button(c.Key("split-picker-back"), tl("返回播放")).Clicked() {
				p.open = false
			}
		})
		ui.Scroll(c.Key("split-picker-body")).Grow(1).Padding(0, 0, 12, 0).Children(func() {
			if p.searched != "" && strings.TrimSpace(p.query) != "" {
				a.sidePickerResults(c, w)
				return
			}
			a.sidePickerHome(c, m, w)
		})
	})
}

func (a *app) sidePickerResults(c *ui.Context, w float32) {
	p := &a.split.picker
	switch {
	case p.searching:
		sidePickerHead(c, "搜索「"+p.searched+"」", "搜索中…")
	case p.searchErr != "":
		sidePickerHead(c, "搜索「"+p.searched+"」", "没搜到："+p.searchErr)
	case len(p.results) == 0:
		sidePickerHead(c, "搜索「"+p.searched+"」", "没有结果")
	default:
		sidePickerHead(c, "搜索「"+p.searched+"」", "")
	}
	a.sidePickerGrid(c, "found", p.results, w)
}

func (a *app) sidePickerHome(c *ui.Context, m appMode, w float32) {
	if a.split.picker.section == "历史" {
		sidePickerHead(c, "历史", "")
		a.sidePickerGrid(c, "history", a.splitRecent(modeHubSource(m)), w)
		return
	}
	if _, mainPlaying := a.playback(a.mode); mainPlaying && sideable(a.mode) {
		b := ui.ButtonBase(c.Key("split-pin-main")).Row().Margin(4, 10).Padding(10, 12).Gap(10).Radius(10).AlignItems(ui.Center).
			FocusRing(false).Background(pal.raised).Border(1, pal.hairline).Label(tl("把主栏的 " + modeTitle(a.mode) + " 放到副栏"))
		if b.Hovered() {
			b.Background(pal.hover)
		}
		b.Children(func() {
			ui.Image(c, modeLogo(a.mode)).Size(20, 20)
			ui.Text(c, tl("把主栏的 "+modeTitle(a.mode)+" 放到副栏")).FontSize(13).FontWeight(600).TextColor(pal.text).Grow(1).Shrink(1).MinWidth(0).SingleLine()
			if k := a.splitKeyName(); k != "" {
				ui.Text(c, tl("分屏快捷键："+k)).FontSize(11.5).TextColor(pal.faint).SingleLine()
			}
		})
		if b.Clicked() {
			a.splitPin()
			return
		}
	}
	if recent := a.splitRecent(modeHubSource(m)); len(recent) > 0 {
		sidePickerHead(c, "最近观看", "")
		a.sidePickerShelf(c, recent[:min(splitPickRecent, len(recent))])
	}
	feed, loading, errText := a.splitFeed(m)
	switch {
	case len(feed) > 0:
		sidePickerHead(c, "推荐", "")
	case loading:
		sidePickerHead(c, "推荐", "正在加载…")
	case errText != "":
		sidePickerHead(c, "推荐", "没加载出来："+errText)
	}
	a.sidePickerGrid(c, "feed", feed[:min(splitPickFeed, len(feed))], w)
}

// sideModeSwitcher is the side bar's name at its top left, which opens the
// menu of what can play beside: one mode is beside, the main pane's goes
// there while it plays, and the rest take the side's place.
func (a *app) sideModeSwitcher(c *ui.Context) {
	side := a.split.side
	b := ui.ButtonBase(c.Key("split-side-mode")).Row().Height(34).Padding(0, 10, 0, 6).Gap(7).Radius(10).Margin(0, 4, 0, 0).
		AlignItems(ui.Center).FocusRing(false).Label(tl("副栏模式"))
	openNow := a.split.menu == sideMenuMode
	switch {
	case openNow:
		b.Background(pal.press)
	case b.Hovered():
		b.Background(pal.hover)
	}
	b.Children(func() {
		if side != modeNone {
			ui.Image(c, modeLogo(side)).Size(22, 22)
		}
		ui.Text(c, tl(onOff(side == modeNone, "选择模式", modeTitle(side)))).FontSize(16).FontWeight(700).TextColor(pal.strong).SingleLine()
		ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(onOff(openNow || b.Hovered(), pal.text, pal.muted))
	})
	if b.Clicked() {
		a.toggleSideMenu(sideMenuMode)
	}
	open := a.split.menu == sideMenuMode
	ui.PopoverBase(c.Key("split-side-mode-menu"), b, &open, func(panel ui.Element) {
		panel.AttachTo(b, ui.AnchorBottomLeft, ui.AnchorTopLeft).Margin(6, 0, 0, 0).Padding(6).Gap(2).Width(272).Radius(12).
			Background(pal.popover).Border(1, pal.popoverBd).Shadow(0, 14, 34, -6, pal.cardShadow).Role(ui.RoleMenu).FocusGroup(ui.Vertical).
			Transition(ui.ElementTransition{Animation: &ui.Snappy, Enter: &ui.Motion{Scale: 0.97, Y: -4}, Exit: &ui.Motion{Scale: 0.98}})
		panel.Children(func() {
			for _, m := range sideModes {
				if a.fourPlatformsOnly && !supportedPlatform(m) {
					continue
				}
				a.sideModeItem(c, m)
			}
		})
	})
	if !open && a.split.menu == sideMenuMode {
		a.split.menu = sideMenuNone
	}
}

// sideModeItem is m in the side's mode menu, ticked while it is beside.
// The main pane's mode goes beside while it plays (固定到分屏), and says
// it is the main pane's while it plays nothing.
func (a *app) sideModeItem(c *ui.Context, m appMode) {
	beside, inMain := m == a.split.side, m == a.mode
	mainPlaying := inMain && a.movable(m)
	book := m == modeFanqie
	sub := modeAbout[m].sub
	switch {
	case beside:
		sub = onOff(book, "在副栏阅读", "在副栏播放")
	case inMain && mainPlaying:
		sub = onOff(book, "主栏在读 · 点这里放到副栏", "主栏在播 · 点这里放到副栏")
	case inMain:
		sub = "主栏在用"
	}
	idle := inMain && !mainPlaying
	b := ui.ButtonBase(c.Key("split-side:"+m.String())).Role(ui.RoleMenuItemRadio).Checked(beside).Disabled(idle).
		Row().Padding(7, 9).Gap(10).Radius(9).AlignItems(ui.Center).FocusRing(false).Label(tl("副栏看 " + modeTitle(m)))
	if !idle && (b.Hovered() || b.FocusVisible()) {
		b.Background(pal.popoverHover)
	}
	b.Children(func() {
		ui.Image(c, modeLogo(m)).Size(26, 26).Opacity(onOff(idle, float32(0.45), 1))
		ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, tl(modeTitle(m))).FontSize(13).FontWeight(onOff(beside, 700, 600)).
				TextColor(onOff(idle, pal.faint, onOff(beside, pal.strong, pal.text))).SingleLine()
			ui.Text(c, tl(sub)).FontSize(11.5).TextColor(onOff(idle, pal.faint, pal.muted)).SingleLine()
		})
		ui.Box(c).Size(14, 14).Center().Children(func() {
			if beside {
				ui.Icon(c, iconCheck).Size(14, 14).TextColor(pal.accent)
			}
		})
	})
	if !b.Clicked() || idle || beside {
		return
	}
	a.split.menu = sideMenuNone
	if inMain {
		a.splitPin()
		return
	}
	a.splitSetSide(m)
}

func sidePickerHead(c *ui.Context, title, note string) {
	ui.Row(c.Key("split-picker-sec:"+title)).Padding(12, 14, 4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl(title)).FontSize(13).FontWeight(700).TextColor(pal.strong).SingleLine().Shrink(1).MinWidth(0)
		if note != "" {
			ui.Text(c, tl(note)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
		}
	})
}

// sidePickerShelf is 继续看: what was watched, in one row that scrolls
// sideways, so the home's picks start near the top.
func (a *app) sidePickerShelf(c *ui.Context, items []hub.Item) {
	items = splitPickable(items)
	if len(items) == 0 {
		return
	}
	portrait := hubPortrait(items[0].Source)
	// Under the cover, two lines of title, and on a 16:9 one who made it.
	w, tall, textH := splitShelfWide, splitWideTall, float32(58)
	if portrait {
		w, tall, textH = splitShelfPost, splitPosterTall, 42
	}
	ui.ScrollHorizontal(c.Key("split-pick-shelf")).Height(w*tall+textH+barGutter).
		Padding(0, splitPickPad, barGutter, splitPickPad).Gap(splitPickGap).AlignItems(ui.Start).Children(func() {
		for _, it := range items {
			a.sidePickerTile(c, "recent", it, w, portrait)
		}
	})
}

// sidePickerGrid lays picks in rows as wide as the side, w: posters or 16:9
// covers, or a list row each where two covers do not fit.
func (a *app) sidePickerGrid(c *ui.Context, section string, items []hub.Item, w float32) {
	items = splitPickable(items)
	if len(items) == 0 {
		return
	}
	portrait := hubPortrait(items[0].Source)
	room := w - 2*splitPickPad - 4 // the divider and rounding
	cols, tileW := splitPickCols(room, portrait)
	if cols < 2 {
		for _, it := range items {
			a.sidePickerCard(c, section, it)
		}
		return
	}
	for i := 0; i < len(items); i += cols {
		ui.Row(c.Key(fmt.Sprintf("split-pick-row:%s:%d", section, i))).Padding(4, splitPickPad, 8, splitPickPad).Gap(splitPickGap).AlignItems(ui.Start).Children(func() {
			for _, it := range items[i:min(i+cols, len(items))] {
				a.sidePickerTile(c, section, it, tileW, portrait)
			}
		})
	}
}

// splitPickCols is how many picks a row room wide holds, and how wide each is.
func splitPickCols(room float32, portrait bool) (int, float32) {
	minW := onOff(portrait, splitPosterMin, splitWideMin)
	cols := max(1, int((room+splitPickGap)/(minW+splitPickGap)))
	return cols, float32(int((room - splitPickGap*float32(cols-1)) / float32(cols)))
}

// splitPickable is items without those that cannot be opened.
func splitPickable(items []hub.Item) []hub.Item {
	out := make([]hub.Item, 0, len(items))
	for _, it := range items {
		if it.ID != "" {
			out = append(out, it)
		}
	}
	return out
}

// sidePickerTile is one pick, w wide: its cover, with the episode (posters)
// or the length (16:9) on it and how far it was watched under it, its title
// and who made it. A click plays it in the side pane.
func (a *app) sidePickerTile(c *ui.Context, section string, it hub.Item, w float32, portrait bool) {
	title := hubItemTitle(it)
	h := w * onOff(portrait, splitPosterTall, splitWideTall)
	b := ui.ButtonBase(c.Key("split-pick:" + section + ":" + it.Key())).Column().Width(w).Shrink(0).Gap(6).AlignItems(ui.Stretch).FocusRing(false).Label(tl(title))
	hot := b.Hovered() || b.FocusVisible()
	b.Children(func() {
		ui.Box(c.Key("thumb")).Width(w).Height(h).Radius(8).Clip().Background(pal.well).Children(func() {
			if bmp := a.hubCover(it.Source, it.Cover, coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
			if hot {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGBA(255, 255, 255, 0.1))
			}
			badge := ""
			switch {
			case portrait && it.Episode > 0:
				badge = fmt.Sprintf("第 %d 集", it.Episode)
			case !portrait && it.Progress <= 0 && it.Duration > 0:
				badge = clock(it.Duration)
			}
			if badge != "" {
				pill := ui.Row(c).Absolute().Padding(1, 5).Radius(4).Background(ui.RGBA(0, 0, 0, 0.62))
				if portrait {
					pill.Top(5).Left(5)
				} else {
					pill.Bottom(5).Right(5)
				}
				pill.Children(func() { ui.Text(c, tl(badge)).FontSize(10.5).FontWeight(600).TextColor(white).SingleLine() })
			}
			if it.Progress > 0 && it.Duration > 0 {
				frac := min(1, float32(it.Progress)/float32(it.Duration))
				ui.Box(c).Absolute().Left(0).Bottom(0).Height(3).Width(w * frac).Background(hubSourceColor(it.Source))
			}
		})
		ui.Text(c, tl(title)).FontSize(12.5).FontWeight(600).TextColor(onOff(hot, pal.strong, pal.text)).TextAlign(ui.Start).MaxLines(2)
		var sub []string
		if s := strings.TrimSpace(it.Author); s != "" && s != strings.TrimSpace(title) {
			sub = append(sub, s)
		}
		if !portrait { // a poster has these on it
			if it.Episode > 0 {
				sub = append(sub, fmt.Sprintf("第 %d 集", it.Episode))
			}
			sub = append(sub, hubProgressText(it))
		}
		if s := strings.Join(rrNonEmpty(sub...), " · "); s != "" {
			ui.Text(c, tl(s)).FontSize(11).TextColor(pal.muted).TextAlign(ui.Start).SingleLine()
		}
	})
	if b.Clicked() {
		a.splitPlay(it)
	}
}

// sidePickerCard is one pick as a list row, where the side is too narrow
// for two covers: its cover, title, and who made it or how far it was
// watched. A click plays it in the side pane.
func (a *app) sidePickerCard(c *ui.Context, section string, it hub.Item) {
	const thumbW, thumbH = float32(104), float32(104 * 9 / 16)
	title := hubItemTitle(it)
	b := ui.ButtonBase(c.Key("split-pick:"+section+":"+it.Key())).Row().Margin(0, 6).Padding(6, 8).Gap(10).Radius(10).
		AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(title))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Box(c.Key("thumb")).Width(thumbW).Height(thumbH).Shrink(0).Radius(7).Clip().Background(pal.well).Children(func() {
			if bmp := a.hubCover(it.Source, it.Cover, coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(onOff(hubPortrait(it.Source), ui.Contain, ui.Cover)).Transition(coverFade)
			}
			if it.Progress > 0 && it.Duration > 0 {
				frac := min(1, float32(it.Progress)/float32(it.Duration))
				ui.Box(c).Absolute().Left(0).Bottom(0).Height(3).Width(thumbW * frac).Background(hubSourceColor(it.Source))
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(c, tl(title)).FontSize(13).FontWeight(600).TextColor(pal.text).MaxLines(2)
			meta := hubProgressText(it)
			if meta == "" && it.Duration > 0 {
				meta = clock(it.Duration)
			}
			if sub := strings.Join(rrNonEmpty(hubItemSub(it), meta), " · "); sub != "" {
				ui.Text(c, tl(sub)).FontSize(11.5).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if b.Clicked() {
		a.splitPlay(it)
	}
}
