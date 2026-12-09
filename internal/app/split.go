package app

import (
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/yt"
)

// 分屏 (#166) shares the window between two modes. The main pane is a.mode
// with everything it has: its pages, search, settings and shortcuts. The side
// pane is a second mode whose state stays as it was when it left the main
// pane (a.hg, a.bili, …), with only its player and a bar shown. Each mode has
// one state, so the two panes are always two modes, and opening the side's
// mode in the main pane swaps them.
//
// The side holds the long-video modes and MyFanqie, whose books read beside
// a video (#341). 抖音 and TikTok share a.pages, a.paused and the live room,
// which isShortVideo ties to a.mode, so they play in the main pane only.
type splitState struct {
	on        bool
	side      appMode // the mode beside the main pane; modeNone while nothing is. Set with setSide
	sideMuted bool    // the side pane's 静音; the main pane's is a.muted
	// sideVolume is the side pane's volume, 0 to 1, once sideVolumeSet;
	// till then the side plays at the window's, a.volume.
	sideVolume    float64
	sideVolumeSet bool
	sideCover     bool    // 去黑边: the side's picture fills its stage, its edges cut, rather than showing whole
	vertical      bool    // 上下 rather than 左右
	percent       float32 // the main pane's share of the room, 0 for half
	zoomed        bool    // the side pane fills the window until 退出全屏 or Escape
	search        bool    // the side picker's search box takes the focus next frame
	prev          appMode // the mode the main pane showed before a.mode
	picker        splitPicker
	seeking       bool    // the side's progress bar is being dragged
	seekAt        float32 // where along it, 0 to 1

	menu       sideMenuKind // the side bar's open menu, one at a time (split_controls.go)
	reveal     bool         // 选集 scrolls to the episode playing as it opens
	volumeRect ui.Rect      // the side's volume slider as laid out last: one hover target with its button
	volumeHeld bool         // the side's volume slider is being dragged
}

// setSide puts m in the side pane. The side bar's menus and its seek drag
// were for what was there, so they close.
func (s *splitState) setSide(m appMode) {
	s.side, s.menu, s.seeking = m, sideMenuNone, false
}

// modeNone is no mode: the side pane before one is put there.
const modeNone appMode = 255

// splitHorizontal reports whether the main and side panes sit side-by-side
// (main on the left, side at the window's top-right).
func (a *app) splitHorizontal() bool {
	return a.split.on && !a.split.vertical && !a.split.zoomed
}

// windowTitleBarRight returns the width of OS caption buttons at the window's
// top-right corner (Windows/Linux minimize/maximize/close; 0 on macOS).
func windowTitleBarRight(c *ui.Context) float32 {
	if bar := c.TitleBar(); bar.Right > 0 {
		return bar.Right
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		return 138 // three native caption buttons, 46 DIPs each
	}
	return 0
}

// defaultSplitSide chooses a sideable mode distinct from a.mode when opening
// split view without a playing video to pin.
func (a *app) defaultSplitSide() appMode {
	if side := a.split.prev; sideable(side) && side != a.mode && (!a.fourPlatformsOnly || supportedPlatform(side)) {
		return side
	}
	shown := a.modes.shown()
	if a.fourPlatformsOnly {
		shown = a.platformModes()
	}
	for _, m := range shown {
		if sideable(m) && m != a.mode {
			if _, playing := a.playback(m); playing {
				return m
			}
		}
	}
	// Keep the established default side pane when the mode menu is reordered.
	if a.mode != modeHongguo && slices.Contains(shown, modeHongguo) {
		return modeHongguo
	}
	for _, m := range shown {
		if sideable(m) && m != a.mode {
			return m
		}
	}
	if a.fourPlatformsOnly {
		return modeNone
	}
	for _, m := range sideModes {
		if m != a.mode {
			return m
		}
	}
	return modeNone
}

// sideModes are the modes the side pane can show, in the mode menu's order.
var sideModes = []appMode{modeHongguo, modeBili, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive}

// sideable reports whether m can show in the side pane.
func sideable(m appMode) bool {
	return slices.Contains(sideModes, m)
}

// movable reports whether the main pane's m moves beside as it is: a
// long-video mode while it plays, as one playing nothing would only say so
// there (#217), and MyFanqie always, its book open wherever it is (#341).
func (a *app) movable(m appMode) bool {
	if m == modeFanqie {
		return true
	}
	_, playing := a.playback(m)
	return sideable(m) && playing
}

// sound is the gain and the mute m's player plays at: the volume and the
// mute of the pane m shows in.
func (a *app) sound(m appMode) (float64, bool) {
	volume, muted := a.volume, a.muted
	if a.split.on && m == a.split.side {
		volume, muted = a.sideVolume(), a.split.sideMuted
	}
	if muted {
		return 0, true
	}
	return volume, false
}

// sideVolume is the side pane's volume: its own once set, else the window's.
func (a *app) sideVolume() float64 {
	if a.split.sideVolumeSet {
		return a.split.sideVolume
	}
	return a.volume
}

// setSideVolume sets the side pane's sound, muted or at v from 0 to 1; the
// main pane's stays as it is.
func (a *app) setSideVolume(v float64, muted bool) {
	a.split.sideVolume, a.split.sideVolumeSet, a.split.sideMuted = max(0, min(1, v)), true, muted
	a.setVolume(a.volume, a.muted) // each player to the sound of its pane
}

// roomSize is the room the main pane's mode lays out in: the window's, less
// the side pane's while 分屏 shows both. Dialogs over the whole window keep
// c.Size.
func (a *app) roomSize(c *ui.Context) (float32, float32) {
	w, h := c.Size()
	if !a.split.on || a.split.zoomed {
		return w, h
	}
	share := a.split.percent / 100
	if share <= 0 {
		share = 0.5
	}
	if a.split.vertical {
		return w, h * share
	}
	return w * share, h
}

// sideRoom is the room the side pane lays out in: what the main pane leaves
// of the window, or all of it while the side is 全屏.
func (a *app) sideRoom(c *ui.Context) (float32, float32) {
	w, h := c.Size()
	if a.split.zoomed {
		return w, h
	}
	mw, mh := a.roomSize(c)
	if a.split.vertical {
		return w, h - mh
	}
	return w - mw, h
}

// redrawerMode has m's player choose again whether its drawer starts open,
// as it does for the room it first shows in: m has just moved to a pane of
// another size.
func (a *app) redrawerMode(m appMode) {
	switch {
	case m == modeHongguo && a.hg != nil && a.hg.player != nil:
		a.hg.player.drawerInit = false
	case m == modeBili && a.bili != nil:
		if a.bili.player != nil {
			a.bili.player.drawerInit = false
		}
		if a.bili.live != nil {
			a.bili.live.drawerInit = false
		}
	case m == modeYouTube && a.yt != nil && a.yt.player != nil:
		a.yt.player.drawerInit = false
	case m == modeRenren && a.rr != nil && a.rr.player != nil:
		a.rr.player.drawerInit = false
	case m == modeTVBox && a.tv != nil && a.tv.player != nil:
		a.tv.player.drawerInit = false
	}
}

// dropPicture hides the picture of m's player in the pane it shows in.
func (a *app) dropPicture(m appMode) {
	s := &a.mainVideo
	if a.split.on && m == a.split.side {
		s = &a.splitVideo
	}
	s.hide()
	s.player = nil
}

// splitOpen turns 分屏 on. What plays in a long-video mode moves to the side
// and plays on; otherwise the main pane stays as it is (#217) and the side
// takes the long-video mode shown last, which opens again where it was.
func (a *app) splitOpen() {
	if a.split.on {
		return
	}
	a.split.on, a.split.zoomed, a.split.sideMuted, a.split.sideVolumeSet, a.split.picker.open = true, false, false, false, false
	a.split.setSide(modeNone)
	if _, playing := a.playback(a.mode); playing {
		a.splitPin()
		return
	}
	a.splitSetSide(a.defaultSplitSide())
}

// splitKey is 分屏's shortcut (#288): it opens 分屏, moves what the main
// pane plays beside it as 固定到分屏 does, and closes 分屏 when the main
// pane plays nothing to move.
func (a *app) splitKey() {
	_, playing := a.playback(a.mode)
	switch {
	case !a.split.on:
		a.splitOpen()
	case sideable(a.mode) && playing:
		a.splitPin()
	default:
		a.splitClose()
	}
}

// splitKeyName is 分屏's shortcut as a label shows it, "" while it has none.
func (a *app) splitKeyName() string {
	if k := a.bound(actSplit); len(k.combos) > 0 {
		return k.name
	}
	return ""
}

// splitButton is the long-video player bars' 分屏: this player goes beside
// the main pane and plays on there.
func (a *app) splitButton(c *ui.Context) {
	label := onOff(a.split.on, "固定到分屏", "分屏")
	keys := a.splitKeyName()
	if keys != "" {
		keys = "  " + keys
	}
	if iconButton(c.Key("split"), iconLayers, 16, white, label).Tooltip(fmt.Sprintf("%s%s", tl(label), keys)).Clicked() {
		if a.split.on {
			a.splitPin()
		} else {
			a.splitOpen()
		}
	}
}

// splitPin, 固定到分屏, moves the main pane's mode to the side, where it plays
// on, in place of what was there; the main pane goes back to the mode before.
// A mode playing nothing stays in the main pane, where a video can be opened:
// beside, it would only say so (#217).
func (a *app) splitPin() {
	pin := a.mode
	if !a.split.on || !sideable(pin) {
		return
	}
	if !a.movable(pin) {
		a.toast = modeTitle(pin) + " 现在没有在播：先在这里打开视频，再点「固定到分屏」"
		return
	}
	leftYT := false
	if old := a.split.side; old != modeNone && old != pin {
		a.suspendMode(old)
		leftYT = old == modeYouTube
	}
	a.split.setSide(pin) // as loud as it played in the main pane
	a.split.sideMuted, a.split.sideVolumeSet, a.split.picker.open = a.muted, false, false
	if leftYT {
		a.ytWeb.touch()
	}
	back := a.split.prev
	if back == pin || back == modeNone {
		back = modeDouyin
	}
	a.switchMode(back) // leaves pin alone: it is the side now
}

// splitSetSide puts m beside the main pane, opening it where it was.
func (a *app) splitSetSide(m appMode) {
	if !a.split.on || !sideable(m) || m == a.mode || m == a.split.side {
		return
	}
	leftYT := false
	if old := a.split.side; old != modeNone {
		a.suspendMode(old)
		leftYT = old == modeYouTube
	}
	a.split.setSide(m)
	a.split.picker.open = false
	if leftYT {
		a.ytWeb.touch()
	}
	a.enterMode(m)
	a.setVolume(a.volume, a.muted)
}

// splitSwap brings the side's mode to the main pane and the main's beside
// it (switchMode does both). 抖音 and TikTok stay out of the side, which
// waits for 固定到分屏 then.
func (a *app) splitSwap() {
	if a.split.on && a.split.side != modeNone {
		if !sideable(a.mode) {
			a.toast = a.windowTitle() + " 只能放主栏：在这里选好内容后，点「固定到分屏」放回副栏"
		}
		a.switchMode(a.split.side)
	}
}

// splitClose turns 分屏 off, letting the side's player and its stream go.
func (a *app) splitClose() {
	if !a.split.on {
		return
	}
	side := a.split.side
	if side != modeNone {
		a.suspendMode(side) // while it is the side, so its picture goes from the side pane
	}
	a.split.on, a.split.zoomed = false, false
	a.split.setSide(modeNone)
	if side == modeYouTube && a.mode != modeYouTube {
		a.ytWeb.touch()
	}
	a.splitVideo.hide()
	a.splitVideo.player = nil
	a.setVolume(a.volume, a.muted)
	a.redrawerMode(a.mode) // the window's room again
}

// splitSearch, 副栏's 搜索, opens the side's own picker with its search box
// focused, or closes it again over what the side plays. The main pane stays
// as it is.
func (a *app) splitSearch() {
	p := &a.split.picker
	if _, playing := a.sidePlayback(); playing && p.open {
		p.open = false
		return
	}
	p.open, a.split.search = true, true
}

// sidePlay is what the side pane shows of its mode's player, read each frame.
type sidePlay struct {
	vp               videoPlayer
	title, err       string
	paused, loading  bool
	at, dur          time.Duration
	toggle           func()
	seek             func(time.Duration) // nil for a live stream
	step             func(d int)         // nil where the mode has no other episode or part
	canPrev, canNext bool
	tick             func() // what the mode's own player view does each frame

	live      bool                // a live stream: no seek bar or speed, 直播 for the time
	quality   string              // the definition or line playing, "" where the mode offers no other
	qualities func() []sideOption // its menu, built while open
	episodes  func() []sideOption // the title's episodes or parts, nil where it has one
	// dmFly is the bullet comments flying over the picture, as danmakuLayer
	// asks for them; nil where the mode has none. dmLoad loads them once 弹
	// turns them on; nil where they come by themselves.
	dmFly  func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration)
	dmLoad func()
}

// sidePlayback reads the side mode's player; false while it has none.
func (a *app) sidePlayback() (sidePlay, bool) {
	if !a.split.on {
		return sidePlay{}, false
	}
	return a.playback(a.split.side)
}

// playback reads m's player; false while it has none.
func (a *app) playback(m appMode) (sidePlay, bool) {
	follow := func(vp videoPlayer) {
		if s, ok := vp.(*streamPlayer); ok {
			s.update()
		}
	}
	// errText is the mode's error, its player's, or, while it has no player,
	// why its video's detail did not load.
	errText := func(vp videoPlayer, msg, detailErr string) string {
		if msg != "" {
			return msg
		}
		if vp != nil && vp.Err() != nil {
			return vp.Err().Error()
		}
		if vp == nil {
			return detailErr
		}
		return ""
	}
	switch m {
	case modeHongguo:
		if a.hg == nil || a.hg.player == nil {
			break
		}
		hp := a.hg.player
		title := hp.series.Title
		if _, ok := hp.currentEpisode(); ok {
			title += fmt.Sprintf(" · 第%d集", hp.episodeNumber(hp.epIdx))
		}
		return sidePlay{
			vp: hp.pl.vp, title: title, err: errText(hp.pl.vp, hp.errInfo.Message, ""), paused: hp.paused, loading: hp.loading,
			at: hp.at(), dur: hp.duration(), toggle: a.hgTogglePlay,
			seek:    func(t time.Duration) { a.hgSeek(hp, t) },
			step:    func(d int) { a.hgPlayEpisode(hp.epIdx + d) },
			canPrev: hp.epIdx > 0, canNext: hp.epIdx+1 < len(hp.episodes),
			tick:    func() { follow(hp.pl.vp); a.hgTick(hp, hp.at(), hp.duration()) },
			quality: hp.qualityShown(), qualities: a.hgSideQualities(hp), episodes: a.hgSideEpisodes(hp),
			dmFly: func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return a.hgFly(hp, w, h, late, pt)
			},
			dmLoad: func() { a.hgEnsureDanmaku(hp) },
		}, true
	case modeBili:
		if a.bili == nil {
			break
		}
		if top := a.bili.top(); top != nil && top.kind == biliPageLive && a.bili.live != nil {
			lp := a.bili.live
			return sidePlay{
				vp: lp.pl.vp, title: lp.room.Title, err: errText(lp.pl.vp, lp.errMsg, ""), paused: lp.paused, loading: lp.loading,
				toggle: a.biliToggleLivePlay, tick: func() { follow(lp.pl.vp) },
				live: true, quality: biliFirstNonEmpty(lp.pb.QualityLabel, "画质"), qualities: a.biliLiveSideQualities(lp),
				dmFly: func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
					return a.biliLiveFly(lp, w, h, late, pt)
				},
			}, true
		}
		bp := a.bili.player
		if bp == nil {
			break
		}
		idx, n := bp.partIdx, len(bp.detail.Pages)
		if bp.pgc != nil && len(bp.pgc.Episodes) > 1 {
			idx, n = bp.pgcEpIdx, len(bp.pgc.Episodes)
		}
		return sidePlay{
			vp: bp.pl.vp, title: bp.video.Title, err: errText(bp.pl.vp, bp.errMsg, bp.detailErr), paused: bp.paused,
			loading: bp.loading || (bp.detailLoading && bp.pl.vp == nil),
			at:      bp.at(), dur: bp.duration(), toggle: a.biliTogglePlay, step: a.biliStepPart,
			seek:    func(t time.Duration) { a.biliSeek(bp, t) },
			canPrev: n > 1 && idx > 0, canNext: n > 1 && idx+1 < n,
			tick:    func() { follow(bp.pl.vp); a.biliTick(bp, bp.at(), bp.duration()) },
			quality: bp.qualityLabel(), qualities: a.biliSideQualities(bp), episodes: a.biliSideEpisodes(bp),
			dmFly: func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return a.biliFly(bp, w, h, late, pt)
			},
			dmLoad: func() { a.biliEnsureDanmaku(bp) },
		}, true
	case modeYouTube:
		if a.yt == nil || a.yt.player == nil {
			break
		}
		yp := a.yt.player
		return sidePlay{
			vp: yp.pl.vp, title: yp.video.Title, err: errText(yp.pl.vp, yp.errMsg, ""), paused: yp.paused, loading: yp.loading,
			at: yp.at(), dur: yp.duration(), toggle: a.ytTogglePlay,
			seek:    func(t time.Duration) { yp.jump(max(0, t)); a.ytCheckpoint() },
			tick:    func() { follow(yp.pl.vp); a.ytUpdatePlayback(yp, yp.at(), yp.duration()) },
			quality: yt.QualityLabel(yp.curHeight, yp.curFPS), qualities: a.ytSideQualities(yp),
		}, true
	case modeRenren:
		if a.rr == nil || a.rr.player == nil {
			break
		}
		rp := a.rr.player
		eps := len(rp.detail.Episodes)
		episodic := eps > 1 && !rp.playingTrailer
		sp := sidePlay{
			vp: rp.pl.vp, title: rp.detail.Drama.Title, err: errText(rp.pl.vp, rp.errMsg, rp.detailErr), paused: rp.paused,
			loading: rp.loading || (rp.detailLoading && rp.pl.vp == nil),
			at:      rp.at(), dur: rp.duration(), toggle: a.rrTogglePlay, step: a.rrStepEpisode,
			seek:    func(t time.Duration) { a.rrSeek(rp, t) },
			canPrev: episodic && rp.epIdx > 0, canNext: episodic && rp.epIdx+1 < eps,
			tick:    func() { follow(rp.pl.vp); a.rrTick(rp, rp.at(), rp.duration()) },
			quality: rrPlayerActiveQualityLabel(rp.pb), qualities: a.rrSideQualities(rp),
			episodes: onOff(episodic, a.rrSideEpisodes(rp), nil),
		}
		if !rp.playingTrailer {
			sp.dmFly = func(w, h float32, late time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return a.rrFly(rp, w, h, late, pt)
			}
			sp.dmLoad = func() { a.rrEnsureDanmaku(rp) }
		}
		return sp, true
	case modeTVBox:
		if a.tv == nil || a.tv.player == nil {
			break
		}
		tp := a.tv.player
		eps := len(tp.episodes())
		var seek func(time.Duration)
		if !tp.live {
			seek = func(t time.Duration) { a.tvSeek(tp, t) }
		}
		sp := sidePlay{
			vp: tp.pl.vp, title: tp.vod.Title, err: errText(tp.pl.vp, tp.errMsg, tp.detailErr), paused: tp.paused,
			loading: tp.loading || tp.detailLoading,
			at:      tp.at(), dur: tp.duration(), toggle: a.tvTogglePlay, step: a.tvStepEpisode, seek: seek,
			canPrev: !tp.live && tp.epIdx > 0, canNext: !tp.live && tp.epIdx+1 < eps,
			tick: func() { follow(tp.pl.vp); a.tvTick(tp, tp.at(), tp.duration()) },
			live: tp.live, episodes: onOff(!tp.live && eps > 1, a.tvSideEpisodes(tp), nil),
		}
		if labels, cur := tp.streamLabels(); len(labels) > 0 {
			sp.quality, sp.qualities = labels[cur], func() []sideOption {
				return sideOptions(labels, cur, func(i int) { a.tvPickStream(tp, i) })
			}
		}
		return sp, true
	case modeLive:
		return a.liveSidePlayback()
	}
	return sidePlay{}, false
}

// splitView lays the main pane, built by main, beside the side pane, each
// on its own player surface; with the side pane 全屏, the side alone.
func (a *app) splitView(c *ui.Context, main func()) {
	sp, playing := a.sidePlayback()
	if playing && sp.tick != nil {
		sp.tick() // the side's next episode and its retries, though the side pane is not built
	}
	if a.split.percent <= 0 {
		a.split.percent = 50
	}
	sideW, _ := a.sideRoom(c)
	if a.split.zoomed {
		a.sidePane(c, sp, playing, sideW)
		return
	}
	mainPane := func() { ui.Box(c.Key("split-main")).Fill().Children(main) }
	sidePane := func() { a.sidePane(c, sp, playing, sideW) }
	split := ui.SplitPercent
	limits := ui.SplitLimits{FirstMin: 320, SecondMin: 280}
	if a.split.vertical {
		split = ui.SplitVerticalPercent
		limits = ui.SplitLimits{FirstMin: 320, SecondMin: 240}
	}
	split(c, &a.split.percent, mainPane, sidePane).SplitReset(50).
		SplitLimits(limits).Label(tl("分屏分隔条")).Fill()
}

// sidePane is the side mode's player: whose it is, its title and buttons
// above, the picture, and play, the episodes and the time below.
func (a *app) sidePane(c *ui.Context, sp sidePlay, playing bool, sideW float32) {
	surface := &a.splitVideo
	surface.begin(a.win)
	defer surface.end()
	// The side's picture sits above the window's web views: a main-pane dialog
	// with one (a login, YouTube's verification) would show the video in its
	// place (#339). Each modal check is false unless its mode is the main one.
	surface.off = a.settingsOpen || a.hubUI.open || a.picViewer.open || a.loginOpen ||
		a.hgModalOpen() || a.biliModalOpen() || a.ytModalOpen() || a.rrModalOpen() || a.tvModalOpen() || a.fqModalOpen() || a.liveAuthShowsWebView() ||
		a.mode == modeYouTube && a.yt != nil && a.yt.verify != nil
	side := a.split.side
	book := side == modeFanqie // no player: the pane reads, opaque over no picture
	button := func(icon *ui.SVG, label string) bool {
		return iconButton(c, icon, 16, pal.text, label).Tooltip(tl(label)).Clicked()
	}
	// In horizontal split (and side-pane zoomed), the side pane reaches the
	// window's top-right corner. Render an opaque pal.bg top bar matching the
	// main pane's topBarHeight: it prevents transparent-frame ghosting on
	// Windows, keeps OS caption buttons legible in light/dark themes, drags the
	// window, and hosts the window-level controls right beside OS buttons (#204).
	hasTopBar := a.splitHorizontal() || a.split.zoomed
	bar := c.TitleBar()
	topH := max(float32(topBarHeight), bar.Bottom)
	if a.fourPlatformsOnly && side != modeNone {
		p := &a.split.picker
		if p.mode != a.split.side {
			p.gen++
			p.mode, p.query, p.searched, p.results, p.searching, p.searchErr = a.split.side, "", "", nil, false, ""
			p.section = ""
		}
	}
	picking := side != modeNone && !book && (a.split.picker.open || !playing)
	// A mode dragged out of the menu or the dock goes here (split_drag.go),
	// the hint over the picture, which would hide it.
	pane := ui.Column(c.Key("split-side")).Fill().Background(pal.bg)
	dragged, over := ui.DragOver[modeDrag](pane)
	a.dragTrack.see(dragged, over)
	if v, ok := ui.Drop[modeDrag](pane); ok {
		a.dropMode(v.mode)
	}
	surface.off = surface.off || over || picking || book
	if !surface.off && nativePlayer(sp.vp) { // the picture shows through the hole surface.background leaves (#338)
		pane.Background(ui.Color{})
	}
	pane.Children(func() {
		if a.fourPlatformsOnly && side != modeNone && !book {
			defer func() { a.sideNavigation(c, pane.Bounds().H, picking) }()
		}
		if over {
			defer a.dropHint(c, dragged.mode, onOff(!picking && playing && sp.vp != nil, vid, pal), true)
		}
		if a.fourPlatformsOnly {
			a.sideAlignedHeader(c, sideW, topH, hasTopBar, book)
		} else {
			if hasTopBar {
				barRight := windowTitleBarRight(c)
				padLeft := float32(12)
				if a.split.zoomed && bar.Left > 0 {
					padLeft += bar.Left
				}
				compact := sideW-barRight-padLeft < 260
				ui.Row(c.Key("split-side-top")).Height(topH).Padding(0, 12+barRight, 0, padLeft).Gap(6).
					AlignItems(ui.Center).Justify(ui.End).Background(pal.bg).DragWindow().Children(func() {
					a.windowTopControls(c, compact)
				})
				ui.Box(c).Height(1).Background(pal.hairline)
			}
			ui.Row(c.Key("split-side-bar")).Height(44).PaddingX(10).Gap(4).AlignItems(ui.Center).Background(pal.raised).Children(func() {
				a.sideModeSwitcher(c)
				ui.Text(c, tl(sp.title)).FontSize(12.5).TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				if side != modeNone {
					if !book && button(iconSearch, "副栏搜索") { // MyFanqie's search box is in its pane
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
			})
		}
		if book {
			ui.Column(c.Key("split-side-book")).Grow(1).MinHeight(0).Clip().Children(func() { a.fqView(c) })
			return
		}
		ui.Row(c.Key("split-side-body")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			if a.fourPlatformsOnly && side != modeNone {
				ui.Box(c.Key("split-side-nav-space")).Width(contentLeft).Shrink(0)
			}
			stage := ui.ButtonBase(c.Key("split-side-stage")).Grow(1).Clip().FocusRing(false).Label(tl("副栏画面"))
			stageBg := pal.bg
			if !picking && playing && sp.vp != nil {
				stageBg = ui.RGB(0, 0, 0)
			}
			stage.Children(func() {
				surface.background(c, stageBg)
				switch {
				case picking:
					a.sidePicker(c, playing, sideW-onOff(a.fourPlatformsOnly && side != modeNone, contentLeft, 0))
					return
				case playing && sp.vp != nil:
					surface.video(c, sp.vp, a.split.sideCover, ui.Element{}, 0).Fill().Fit(onOff(a.split.sideCover, ui.Cover, ui.Contain))
					a.sideDanmaku(c, sp, stage.Bounds())
					if sp.paused && sp.err == "" {
						ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
							ui.Icon(c, iconPlay).Size(48, 48).TextColor(white).Opacity(0.85)
						})
					}
				default:
					a.sideEmpty(c, sp, playing)
				}
				if sp.err != "" && sp.vp != nil { // without a picture, sideEmpty shows it centred
					ui.Text(c, tl("播放出错："+sp.err)).FontSize(12).TextColor(white).Absolute().Left(12).Right(12).Bottom(12)
				}
			})
			if stage.Clicked() && !picking && sp.toggle != nil && sp.vp != nil {
				sp.toggle()
			}
		})
		if !playing {
			return
		}
		a.sideControls(c, sp, sideW)
		if !sp.paused {
			c.After(250 * time.Millisecond) // the time, and the side's tick while the main pane rests
		}
	})
}

// sideEmpty fills the side pane while its player opens, why it did not open
// with a way to pick another, or while no mode is beside: how to put one
// there, and the long-video modes to show.
func (a *app) sideEmpty(c *ui.Context, sp sidePlay, playing bool) {
	ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(12).Padding(20).Children(func() {
		if playing && sp.err != "" && sp.vp == nil {
			ui.Text(c, tl("播放出错："+sp.err)).FontSize(13).TextColor(pal.text).TextAlign(ui.Center).MaxLines(4)
			if ui.Button(c.Key("split-side-repick"), tl("重新选片")).Clicked() {
				a.split.picker.open = true
			}
			return
		}
		if playing && (sp.loading || sp.vp == nil) {
			ui.Text(c, tl("正在打开…")).FontSize(13).TextColor(pal.muted)
			return
		}
		ui.Text(c, tl("副栏还没有内容")).FontSize(15).FontWeight(600).TextColor(pal.strong)
		// A player page has no mode menu at its top left, so the way there
		// is the player bar's button, the shortcut, or the button below
		// while the main pane plays (#288).
		ui.Text(c, tl("在主栏打开红果、B站、YouTube、人人或影视的视频，点播放栏里的「固定到分屏」放到这里")).
			FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)
		if k := a.splitKeyName(); k != "" {
			ui.Text(c, tl("分屏快捷键："+k)).FontSize(12).TextColor(pal.muted)
		}
		if _, mainPlaying := a.playback(a.mode); mainPlaying && sideable(a.mode) {
			if ui.Button(c.Key("split-pin-main"), tl("把主栏的 "+modeTitle(a.mode)+" 放到副栏")).Clicked() {
				a.splitPin()
			}
		}
		if ui.Button(c.Key("split-side-choose"), tl("选择副栏模式")).Clicked() {
			a.split.menu = sideMenuMode
		}
	})
}
