package app

import (
	_ "embed"
	"log"
	"time"

	"github.com/egoist/mygo"
)

// tray.png is the same gift-box source as the application icon, rendered at
// 32 pixels by go run ./cmd/appicons for Retina/menu-bar and Windows tray use.
//
//go:embed tray.png
var trayPNG []byte

// keepInTray decides what closing the main window does: with 关闭窗口时缩到
// 托盘 on it keeps the app (true), the video paused unless 缩到托盘时继续播放
// is on; off, or once a quit is under way, the window closes and the app
// with it.
func (a *app) keepInTray() bool {
	if !a.closeToTray || a.quitting {
		return false
	}
	a.pauseForTray()
	return true
}

// pauseForTray pauses what plays as the window goes to the tray, unless
// 缩到托盘时继续播放 keeps it playing, as for music (#362).
func (a *app) pauseForTray() {
	if !a.trayKeepsPlaying {
		a.pausePlayback()
	}
}

// minimizedToTray runs as the main window is minimized: with 最小化窗口时缩
// 到托盘 on (#362) the window goes on to the tray, as a close does with 关闭
// 窗口时缩到托盘. 小窗 minimizes the window itself, and 老板键 and a quit
// hide it their own way. Without a tray the window stays minimized.
func (a *app) minimizedToTray() {
	if !a.minimizeToTray || a.pipOn || a.bossHidden || a.quitting || a.inTray {
		return
	}
	if a.hideToTray() {
		a.pauseForTray()
	}
}

// pausePlayback pauses the player showing, if it plays, and returns what
// plays it on again; nil when nothing played.
func (a *app) pausePlayback() func() {
	toggle := a.playToggle()
	if toggle != nil {
		toggle()
	}
	return toggle
}

// playToggle is what pauses the player showing, nil while none plays.
func (a *app) playToggle() func() {
	var toggle func()
	switch {
	case a.isShortVideo():
		if !a.paused {
			toggle = a.toggle
		}
	case a.hgPlaying():
		if hp := a.hg.player; hp != nil && !hp.paused && !hp.finished {
			toggle = a.hgTogglePlay
		}
	case a.biliPlaying():
		if bp := a.bili.player; bp != nil && !bp.paused && !bp.finished {
			toggle = a.biliTogglePlay
		}
	case a.biliLivePlaying():
		if lp := a.bili.live; lp != nil && !lp.paused {
			toggle = a.biliToggleLivePlay
		}
	case a.ytPlaying():
		if yp := a.yt.player; yp != nil && !yp.paused && !yp.finished {
			toggle = a.ytTogglePlay
		}
	case a.rrPlaying():
		if rp := a.rr.player; rp != nil && !rp.paused && !rp.finished {
			toggle = a.rrTogglePlay
		}
	case a.tvPlaying() || a.tvLivePlaying():
		if tp := a.tv.player; tp != nil && !tp.paused && !tp.finished {
			toggle = a.tvTogglePlay
		}
	}
	return toggle
}

// What leaving the app for another's window does to what plays, as
// 切走窗口时 chooses (#220): nothing, a pause, or 小窗.
const (
	blurKeep  = ""
	blurPause = "pause"
	blurPip   = "pip"
)

var blurActions = []struct{ value, label string }{{blurKeep, "不处理"}, {blurPause, "自动暂停"}, {blurPip, "自动小窗播放"}}

// blurSettle is how long after the main window loses the keyboard the app
// looks whether it is still the active one: a window or a menu of its own
// that took the keyboard is not leaving it.
const blurSettle = 150 * time.Millisecond

// leftApp runs as the user goes to another app (#220): with 自动暂停 it
// pauses what plays, with 自动小窗播放 it plays it on in 小窗, where
// there is one. 小窗 open already, 老板键 and a quit are left alone.
func (a *app) leftApp() {
	// The tray has its own say on what plays (缩到托盘时继续播放).
	if a.pipOn || a.bossHidden || a.inTray || a.quitting {
		return
	}
	switch a.blurAction {
	case blurPause:
		if a.blurResume == nil && (!a.isShortVideo() || a.cur().plays()) {
			a.blurResume = a.pausePlayback()
		}
	case blurPip:
		pip := a.isShortVideo() && a.cur().plays() || a.hgPlaying() || a.biliPlaying() || a.biliLivePlaying() // what 小窗 plays
		if pip && a.playToggle() != nil {
			a.setPip(true)
			a.blurPip = a.pipOn
		}
	}
}

// cameBack undoes leftApp as the main window has the keyboard again: what
// it paused plays on, unless it plays already, and the 小窗 it opened
// closes, the video back in the main window. What the user paused stays.
func (a *app) cameBack() {
	if resume := a.blurResume; resume != nil {
		a.blurResume = nil
		if a.playToggle() == nil {
			resume()
		}
	}
	if a.blurPip {
		a.blurPip = false
		a.setPip(false)
	}
}

func (a *app) pauseOnScreenLock() {
	a.screenLocked = true
	a.screenLocks++
	if !a.isShortVideo() || a.cur().plays() {
		a.pausePlayback()
	}
	if sp, ok := a.sidePlayback(); ok && !sp.paused && sp.vp != nil && sp.vp.Playing() {
		sp.toggle()
	}
	a.syncAwake()
	a.redraw()
}

// pauseOnOpen captures whether playback should start paused when a stream
// finishes opening, even if the screen has unlocked by then.
func (a *app) pauseOnOpen() func() bool {
	locked, locks := a.screenLocked, a.screenLocks
	return func() bool { return locked || locks != a.screenLocks }
}

// bossKey is 老板键 (#48): it pauses and hides the window and its Dock or
// taskbar icon at once, behind the tray; pressed again, it brings the
// window back and plays on what it paused.
func (a *app) bossKey() {
	if a.bossHidden {
		resume := a.bossResume
		a.showFromTray()
		mygo.App.Focus() // the app was in the background as the key came
		if resume != nil {
			resume()
		}
		a.redraw()
		return
	}
	a.bossHidden, a.bossResume = true, a.pausePlayback()
	if !a.hideToTray() {
		a.bossHidden, a.bossResume = false, nil
	}
}

// applyBossKey takes 老板键's key system wide, as bound, in place of the
// one it took before.
func (a *app) applyBossKey() {
	if a.win == nil {
		return
	}
	want := ""
	if ks := a.bound(actBoss).combos; len(ks) > 0 {
		want = ks[0].accelerator()
	}
	if want == a.bossAcc && a.bossErr == "" {
		return
	}
	if a.bossAcc != "" {
		mygo.GlobalShortcut.Unregister(a.bossAcc)
	}
	a.bossAcc, a.bossErr = "", ""
	if want == "" {
		return
	}
	if err := mygo.GlobalShortcut.Register(want, a.bossKey); err != nil {
		log.Printf("douyin: 老板键 %s: %v", want, err)
		a.bossErr = "这个键被别的程序占用了，换一个"
		return
	}
	a.bossAcc = want
}

// hideToTray hides the window, and its Dock icon, behind a tray icon whose
// click brings them back and whose menu quits, and reports whether it did:
// without a tray nothing could bring the window back, which stays. What
// plays there is followed as in a minimized window.
func (a *app) hideToTray() bool {
	if !a.makeTray() {
		return false
	}
	a.setPip(false)
	a.win.Hide()
	mygo.App.Dock.Hide()
	a.inTray = true
	a.followAway(true)
	return true
}

// makeTray makes the tray icon once, and reports whether there is one.
func (a *app) makeTray() bool {
	if a.tray != nil {
		return true
	}
	tray, err := mygo.NewTray(mygo.TrayOptions{Icon: trayPNG, ToolTip: "MyEnjoy"})
	if err != nil {
		log.Printf("douyin: tray: %v", err)
		return false
	}
	a.tray = tray
	tray.OnClick(a.showFromTray)
	tray.OnRightClick(func() {
		tray.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{Label: tl("打开 MyEnjoy"), Click: func(*mygo.MenuItem, *mygo.Window) { a.showFromTray() }},
			mygo.Separator(),
			{Label: tl("退出"), Click: func(*mygo.MenuItem, *mygo.Window) { a.quit() }},
		}))
		defer tray.SetMenu(nil)
		tray.PopUpMenu()
	})
	return true
}

// showFromTray brings the window back from the tray, restored if it went
// there minimized.
func (a *app) showFromTray() {
	a.bossHidden, a.bossResume, a.inTray = false, nil, false
	mygo.App.Dock.Show()
	a.win.Show()
	a.win.Restore()
	a.win.Focus()
	a.followAway(a.win.IsMinimized())
}
