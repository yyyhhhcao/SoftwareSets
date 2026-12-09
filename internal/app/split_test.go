package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

// #166: 分屏 in the player's bar moves the drama playing in 红果 beside 抖音, where it plays on
// with its own mute, pause and episodes; opening 红果 in the main pane swaps
// them, 固定到分屏 puts it back, and 关闭分屏 lets its stream go. The player
// is never opened again on the way.
func TestSplitKeepsHongguoPlayingBesideDouyin(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 120 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	streams := func() []openedStreamRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]openedStreamRecord(nil), *opened...)
	}
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-s", Title: "分屏短剧", EpisodeCount: 3}, []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 120 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 120 * time.Second},
		{ID: "ep-3", Index: 3, Duration: 120 * time.Second},
	}, 0)
	waitUntil(t, a, tt, "episode 1 playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	ep1 := streams()[0].player

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Move(400, 400)
	tt.Frame()
	shot(t, tt, "hg-single.png")
	click("分屏") // in the player's bar
	if !a.split.on || a.split.side != modeHongguo || a.mode != modeDouyin {
		t.Fatalf("分屏: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	if n := len(streams()); n != 1 || ep1.closed || !ep1.Playing() {
		t.Fatalf("the drama moving beside 抖音: %d streams opened, closed %v, playing %v", n, ep1.closed, ep1.Playing())
	}
	if !tt.HasText("分屏短剧 · 第1集") || !tt.HasText("红果") {
		t.Fatalf("the side pane shows %q", tt.Texts())
	}
	if _, ok := tt.Find("分屏分隔条"); !ok {
		t.Fatal("no divider between the panes")
	}
	shot(t, tt, "split.png")

	// Each pane's mute is its own: the main pane's leaves the side playing aloud.
	click("副栏静音")
	if !ep1.muted || a.muted {
		t.Fatalf("副栏静音: side muted %v, main muted %v", ep1.muted, a.muted)
	}
	a.setVolume(a.volume, true)
	click("副栏取消静音")
	if ep1.muted || !a.muted {
		t.Fatalf("main muted, side unmuted: side muted %v, main muted %v", ep1.muted, a.muted)
	}
	a.setVolume(a.volume, false)

	// The side's episodes and pause are its own; the main pane stays 抖音.
	click("副栏下一集")
	waitUntil(t, a, tt, "episode 2 playing beside", func() bool {
		return len(streams()) == 2 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if !ep1.closed || a.hg.player.epIdx != 1 || a.mode != modeDouyin || !tt.HasText("分屏短剧 · 第2集") {
		t.Fatalf("副栏下一集: episode 1 closed %v, episode %d, main %v, texts %q", ep1.closed, a.hg.player.epIdx, a.mode, tt.Texts())
	}
	ep2 := streams()[1].player
	click("副栏暂停")
	if !a.hg.player.paused || ep2.Playing() {
		t.Fatalf("副栏暂停: paused %v, playing %v", a.hg.player.paused, ep2.Playing())
	}
	click("副栏播放")

	// A double click on the divider puts it back at half.
	a.split.percent = 70
	tt.Frame()
	tt.ClickAt(1100*0.7, 380) // the divider, 70% along the window's 1100
	tt.ClickAt(1100*0.7, 380)
	tt.Frame()
	if a.split.percent != 50 {
		t.Fatalf("after a double click the main pane has %v%%", a.split.percent)
	}

	// 副栏全屏 shows the side alone until Escape.
	click("副栏全屏")
	if _, ok := tt.Find("分屏分隔条"); ok || !tt.HasText("分屏短剧 · 第2集") {
		t.Fatalf("副栏全屏 shows %q", tt.Texts())
	}
	a.escape()
	tt.Frame()
	if a.split.zoomed {
		t.Fatal("Escape left the side pane filling the window")
	}

	// 红果 in the main pane plays on there; 抖音 stays out of the side.
	click("切换模式")
	click("切换到 红果")
	if a.mode != modeHongguo || a.split.side != modeNone || len(streams()) != 2 || ep2.closed {
		t.Fatalf("红果 to the main pane: main %v, side %v, %d streams, closed %v", a.mode, a.split.side, len(streams()), ep2.closed)
	}
	shot(t, tt, "split-hg-main.png")
	tt.Move(250, 400) // the bar shows under the pointer
	tt.Frame()
	click("固定到分屏") // in the player's bar
	if a.mode != modeDouyin || a.split.side != modeHongguo || len(streams()) != 2 || ep2.closed {
		t.Fatalf("固定到分屏: main %v, side %v, %d streams, closed %v", a.mode, a.split.side, len(streams()), ep2.closed)
	}

	click("关闭分屏")
	if a.split.on || !ep2.closed || a.hg.player.pl.vp != nil {
		t.Fatalf("关闭分屏: on %v, stream closed %v, player %v", a.split.on, ep2.closed, a.hg.player.pl.vp)
	}
	if _, ok := tt.Find("分屏分隔条"); ok || tt.HasText("分屏短剧 · 第2集") {
		t.Fatalf("after 关闭分屏 the window shows %q", tt.Texts())
	}
}

// #217: in 红果 with nothing playing, the menu's 分屏 and 固定到分屏 leave
// 红果 in the main pane, where a drama can be opened; moving it beside left
// the side saying 红果 plays nothing and the main pane back on 抖音.
func TestSplitLeavesAnIdleModeInTheMainPane(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	a.switchMode(modeHongguo)
	tt.Frame()
	menu := func(label string) {
		t.Helper()
		a.brandMenuOpen = true
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	menu("分屏")
	if !a.split.on || a.mode != modeHongguo || a.split.side == modeHongguo {
		t.Fatalf("分屏 from an idle 红果: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	menu("固定到分屏")
	if a.mode != modeHongguo || a.split.side == modeHongguo {
		t.Fatalf("固定到分屏 from an idle 红果: side %v, main %v", a.split.side, a.mode)
	}
	if !slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.Contains(s, "先在这里打开视频") }) {
		t.Fatalf("固定到分屏 with nothing playing said nothing: %q", tt.Texts())
	}
}

// #204, #209: the window's own buttons sit over the side pane's top where it
// reaches the window's top corners: Windows' at the right beside the main
// pane, at any width the divider leaves it, and macOS's too once it fills the
// window. The side bar keeps clear of them, so 关闭分屏 stays in reach; the
// bottom pane of 上下 is nowhere near them and keeps its place.
func TestSplitSideBarClearsWindowButtons(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	const winW = 1100
	tt.Frame()
	a.splitOpen()
	labels := []string{"红果", "副栏搜索", "副栏静音", "交换主副栏", "副栏全屏", "退出副栏全屏", "改为上下分屏", "关闭分屏", "切换浅色主题", "切换深色主题", "窗口置顶", "设置"}
	clearOf := func(name string, bar ui.TitleBar) {
		t.Helper()
		tt.SetTitleBar(bar)
		buttons := []ui.Rect{{X: 0, Y: 0, W: bar.Left, H: bar.Bottom}, {X: winW - bar.Right, Y: 0, W: bar.Right, H: bar.Bottom}}
		for _, l := range labels {
			r, ok := tt.Find(l)
			if !ok {
				continue
			}
			for _, b := range buttons {
				if r.W > 0 && b.W > 0 && r.X < b.X+b.W && b.X < r.X+r.W && r.Y < b.Y+b.H && b.Y < r.Y+r.H {
					t.Errorf("%s: %s at %+v, under the window's buttons at %+v", name, l, r, b)
				}
			}
		}
	}
	windows := ui.TitleBar{Height: 56, Right: 138, Bottom: 56}
	macOS := ui.TitleBar{Height: 50, Left: 78, Bottom: 32}

	clearOf("左右, Windows", windows)
	a.split.percent = float32(100*(winW-280)) / winW // the side as narrow as the divider goes
	clearOf("左右 at its narrowest, Windows", windows)
	a.split.percent = 50
	clearOf("左右, macOS", macOS)
	a.split.zoomed = true
	clearOf("副栏全屏, Windows", windows)
	clearOf("副栏全屏, macOS", macOS)
	a.split.zoomed = false

	a.split.vertical = true
	clearOf("上下, Windows", windows)
	tt.SetTitleBar(ui.TitleBar{})
	plain, _ := tt.Find("关闭分屏")
	tt.SetTitleBar(windows)
	if r, _ := tt.Find("关闭分屏"); r != plain {
		t.Errorf("上下: the window's buttons moved the bottom pane's 关闭分屏 from %+v to %+v", plain, r)
	}
	a.split.vertical = false

	tt.Frame()
	if err := tt.Click("关闭分屏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.split.on {
		t.Fatal("关闭分屏 left 分屏 on")
	}
}

// shot saves what tt shows to DY_SPLIT_SHOT, for a look by eye.
func shot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("DY_SPLIT_SHOT")
	if dir == "" {
		return
	}
	img := tt.Image()
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// #217: each mode keeps its own speed. 红果 at 2x stays at 2x beside 抖音 at
// 1.5x in 分屏 and across launches; a settings file from before keeps its
// one speed for every mode.
func TestEachModeKeepsItsOwnSpeed(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 120 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-sp", Title: "倍速短剧", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 120 * time.Second}}, 0)
	waitUntil(t, a, tt, "episode playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	mu.Lock()
	ep := (*opened)[0].player
	mu.Unlock()
	speedOf := func() float64 {
		ep.mu.Lock()
		defer ep.mu.Unlock()
		return ep.speed
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Move(400, 400)
	tt.Frame()
	click("倍速：倍速")
	click("2x")
	if speedOf() != 2 {
		t.Fatalf("红果 at 2x plays at %v", speedOf())
	}

	click("分屏")
	if a.mode != modeDouyin || a.split.side != modeHongguo || a.playSpeed() != 1 {
		t.Fatalf("抖音 beside 红果: main %v, side %v, 抖音 at %v", a.mode, a.split.side, a.playSpeed())
	}
	a.setSpeed(a.mode, 1.5) // 抖音's own bar
	if speedOf() != 2 || a.playSpeed() != 1.5 {
		t.Fatalf("抖音 at 1.5x: 红果 beside plays at %v, 抖音 at %v", speedOf(), a.playSpeed())
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.speedOf(modeHongguo) != 2 || next.speedOf(modeDouyin) != 1.5 || next.speedOf(modeBili) != 1 {
		t.Fatalf("read back: 红果 %v, 抖音 %v, B站 %v", next.speedOf(modeHongguo), next.speedOf(modeDouyin), next.speedOf(modeBili))
	}

	old := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(old, []byte(`{"playbackSpeed":1.25}`), 0o600); err != nil {
		t.Fatal(err)
	}
	before := &app{}
	before.loadSettings(old)
	for i := range modeCount {
		if sp := before.speedOf(appMode(i)); sp != 1.25 {
			t.Fatalf("a settings file from before #217: %v at %v", appMode(i), sp)
		}
	}
}

func TestSplitYouTubeWebViewIdleTimeout(t *testing.T) {
	t.Parallel()
	a := &app{mode: modeDouyin}
	a.ytWeb.a = a
	a.split = splitState{on: true, side: modeYouTube}

	if got := a.ytWeb.idleTimeout(); got != ytWebIdleInYT {
		t.Fatalf("YouTube in split side idleTimeout = %v, want %v", got, ytWebIdleInYT)
	}

	genBefore := a.ytWeb.idleGen
	a.splitClose()
	if a.ytWeb.idleGen == genBefore {
		t.Fatal("splitClose did not reschedule ytWeb idle timer")
	}
	if got := a.ytWeb.idleTimeout(); got != ytWebIdleAway {
		t.Fatalf("after splitClose idleTimeout = %v, want %v", got, ytWebIdleAway)
	}

	// Switching the side pane away from YouTube also shortens idle timeout.
	a.split = splitState{on: true, side: modeYouTube}
	a.hg = &hgApp{}
	genBefore = a.ytWeb.idleGen
	a.splitSetSide(modeHongguo)
	if a.ytWeb.idleGen == genBefore {
		t.Fatal("splitSetSide did not reschedule ytWeb idle timer")
	}
	if got := a.ytWeb.idleTimeout(); got != ytWebIdleAway {
		t.Fatalf("after splitSetSide idleTimeout = %v, want %v", got, ytWebIdleAway)
	}
}

// #288: with 红果 beside and a B 站 video playing in the main pane, as the
// report's screenshot has it, the player page has no mode menu at its top
// left. The empty side pane offers to take the video and names 分屏's key,
// which moves it beside, and closes 分屏 once the main pane plays nothing.
func TestSplitTakesTheMainPanesBiliVideo(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.switchMode(modeDouyin)
	a.splitOpen()
	a.splitSetSide(modeHongguo)
	a.switchMode(modeBili)
	tt.Frame()
	if !a.split.on || a.split.side != modeHongguo || a.mode != modeBili || !a.biliPlaying() {
		t.Fatalf("setup: on %v, side %v, main %v, B 站 playing %v", a.split.on, a.split.side, a.mode, a.biliPlaying())
	}
	shot(t, tt, "split-bili-main.png")
	if !tt.HasText("分屏快捷键：T") {
		t.Fatalf("the empty side names no key: %q", tt.Texts())
	}
	if err := tt.Click("把主栏的 哔哩哔哩 放到副栏"); err != nil {
		t.Fatalf("no way to move the B 站 video beside: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if a.split.side != modeBili || a.mode == modeBili {
		t.Fatalf("after the button: side %v, main %v", a.split.side, a.mode)
	}

	a.splitClose()
	a.switchMode(modeBili)
	tt.Frame()
	tt.Key(0, ui.KeyT)
	tt.Frame()
	if !a.split.on || a.split.side != modeBili || a.mode == modeBili {
		t.Fatalf("T with B 站 playing: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	tt.Key(0, ui.KeyT)
	tt.Frame()
	if a.split.on {
		t.Fatalf("T with nothing to move should close 分屏: side %v, main %v", a.split.side, a.mode)
	}
}

func TestSplitTopBarLayoutAndOpaqueTheme(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	const winW = 1100
	windows := ui.TitleBar{Height: 56, Right: 138, Bottom: 56}
	tt.SetTitleBar(windows)
	a.splitOpen()
	tt.Frame()
	tt.Frame() // let measured() settle topLeftEnd/topRightX

	// Horizontal split puts window-scoped controls in the side pane's top bar
	// (right beside Windows caption buttons), freeing the main pane from the
	// bogus 138px gap.
	settingsRect, ok := tt.Find("设置")
	if !ok {
		t.Fatalf("missing 设置 in horizontal split: %q", tt.Texts())
	}
	if settingsRect.X < winW/2 || settingsRect.X+settingsRect.W > winW-windows.Right {
		t.Fatalf("设置 at %+v, want inside side top bar [%v, %v]", settingsRect, float32(winW/2), float32(winW)-windows.Right)
	}
	bellRect, ok := tt.Find("通知")
	if !ok {
		t.Fatalf("missing 通知 in main pane: %q", tt.Texts())
	}
	if gap := float32(winW/2) - (bellRect.X + bellRect.W); gap > 100 {
		t.Fatalf("main pane top-right still reserves Windows caption width: 通知=%+v gap-to-divider=%v", bellRect, gap)
	}
	if refreshRect, ok := tt.Find("刷新推荐"); ok {
		if searchRect, ok := tt.Find("搜索"); ok && searchRect.X < refreshRect.X+refreshRect.W {
			t.Fatalf("search box overlaps 刷新推荐 in horizontal split: refresh=%+v search=%+v", refreshRect, searchRect)
		}
	}

	// Verify both light and dark themes paint the side pane's top bar opaquely
	// with matching polarity so Windows caption buttons stay legible and old
	// frames never ghost through.
	if a.orbitIsDark() {
		a.toggleOrbitTheme()
		tt.Frame()
	}
	lightPx := tt.Image().RGBAAt(winW-40, 20)
	if lightPx.A != 255 || lightPx.R < 200 || lightPx.G < 200 || lightPx.B < 200 {
		t.Fatalf("side top bar in light theme = %+v, want opaque light bg", lightPx)
	}
	shot(t, tt, "split-topbar-light.png")

	a.toggleOrbitTheme()
	tt.Frame()
	darkPx := tt.Image().RGBAAt(winW-40, 20)
	if darkPx.A != 255 || darkPx.R > 60 || darkPx.G > 60 || darkPx.B > 60 {
		t.Fatalf("side top bar in dark theme = %+v, want opaque dark bg", darkPx)
	}
	shot(t, tt, "split-topbar-dark.png")
}

func TestSplitOpenFromIdleHongguoPicksAnotherMode(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	a.switchMode(modeHongguo) // prev is modeDouyin (not sideable)
	tt.Frame()
	a.splitOpen()
	tt.Frame()
	if !a.split.on || a.mode != modeHongguo || !sideable(a.split.side) || a.split.side == modeHongguo {
		t.Fatalf("splitOpen from idle 红果: on=%v main=%v side=%v", a.split.on, a.mode, a.split.side)
	}
}

// #339: the side's picture sits above the window's web views, so a dialog of
// the main pane's mode, 红果's login say, hides it while open.
func TestSplitSideHidesUnderMainPaneDialogs(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.splitOpen()
	tt.Frame()
	if !a.split.on || a.split.side != modeBili {
		t.Fatalf("setup: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	a.switchMode(modeHongguo)
	tt.Frame()
	if a.splitVideo.off {
		t.Fatal("the side's picture is hidden with no dialog over it")
	}
	a.hg.auth.loginOpen = true
	tt.Frame()
	if !a.splitVideo.off {
		t.Fatal("红果's login over the main pane left the side's picture showing")
	}
	a.hgCloseLogin()
	tt.Frame()
	if a.splitVideo.off {
		t.Fatal("the side's picture stayed hidden after the login closed")
	}
}
