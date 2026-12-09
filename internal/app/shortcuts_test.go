package app

import (
	"math"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
	"douyin/internal/tvbox"
)

// The player's keys are Douyin's web player's: → or D tapped goes on 5 s;
// held past the keyboard's repeat, it plays at 2x until let go of, and the
// speed chosen stays as it was; Z likes.
func TestPlayerKeys(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)
	a.setLiked = func(string, bool) error { return nil }

	for _, key := range []ui.Key{ui.KeyRight, ui.KeyD} {
		s.seeking, s.seekTarget = false, 0
		tt.Key(0, key)
		tt.Frame()
		tt.Frame()
		if !s.seeking || s.seekTarget != 5*time.Second || a.rate() != 1.5 {
			t.Fatalf("%v tapped: seeking %v to %v at %gx; want to 5s at 1.5x", key, s.seeking, s.seekTarget, a.rate())
		}

		s.seeking, s.seekTarget = false, 0
		tt.KeyDown(key)
		tt.Frame()
		tt.KeyRepeat(0, key)
		tt.Frame()
		if a.rate() != 2 || math.Float64frombits(a.speedBits.Load()) != 2 || a.playSpeed() != 1.5 {
			t.Fatalf("%v held: playing at %gx (decoders %g), speed chosen %g; want 2x over 1.5", key, a.rate(), math.Float64frombits(a.speedBits.Load()), a.playSpeed())
		}
		tt.KeyUp(key)
		tt.Frame()
		if a.rate() != 1.5 || math.Float64frombits(a.speedBits.Load()) != 1.5 || s.seeking {
			t.Fatalf("%v let go of: playing at %gx, seeking %v; want 1.5x where it was", key, a.rate(), s.seeking)
		}
	}

	tt.Key(0, ui.KeyZ)
	tt.Frame()
	if !s.v.Liked {
		t.Fatal("Z did not like the video")
	}
}

// newPlayingShortVideo is 推荐 playing a short video at 1.5x.
func newPlayingShortVideo(t *testing.T) (*app, *ui.Tester, *slot) {
	t.Helper()
	if runtime.GOOS == "linux" {
		t.Skip("offline media.Open decoding is not implemented on Linux")
	}
	f, err := media.Open("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	vd, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	var speed atomic.Uint64
	s := &slot{v: dy.Video{ID: "a", Duration: time.Minute}, players: players{dec: &paced{VideoDecoder: vd, speed: &speed}}}
	t.Cleanup(func() { s.dec.Close() })
	ready(t, s)
	p := &page{title: "推荐", done: true, list: []*slot{s}}
	a := withRoots(&app{pages: []*page{p}, speeds: [modeCount]float64{modeDouyin: 1.5}})
	tt := newTester(a)
	tt.Frame()
	return a, tt, s
}

// Keys bound in 快捷键 replace the defaults: 播放/暂停 on P, and 前进 on .,
// which keeps 前进's hold to play at 2x.
func TestReboundPlayerKeys(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)
	a.bindKey(actPlayPause, keyCombo{0, ui.KeyP})
	a.bindKey(actSeekForward, keyCombo{0, ui.KeyPeriod})

	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if a.paused {
		t.Fatal("Space still pauses")
	}
	tt.Key(0, ui.KeyP)
	tt.Frame()
	if !a.paused {
		t.Fatal("P did not pause")
	}
	tt.Key(0, ui.KeyP)
	tt.Frame()

	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if s.seeking {
		t.Fatal("→ still seeks")
	}
	tt.Key(0, ui.KeyPeriod)
	tt.Frame()
	tt.Frame()
	if !s.seeking || s.seekTarget != 5*time.Second {
		t.Fatalf(". tapped: seeking %v to %v", s.seeking, s.seekTarget)
	}
	s.seeking, s.seekTarget = false, 0
	tt.KeyDown(ui.KeyPeriod)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 2 {
		t.Fatalf(". held: %gx", a.rate())
	}
	tt.KeyUp(ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 1.5 || s.seeking {
		t.Fatalf(". let go of: %gx, seeking %v", a.rate(), s.seeking)
	}
}

func TestRecommendDefaultPreservesCustomP(t *testing.T) {
	t.Parallel()
	b := resolveKeys(map[string]string{"playPause": "P"})
	if b[actPlayPause].name != "P" || len(b[actRecommend].combos) != 0 {
		t.Fatalf("custom P = %q, recommend = %q", b[actPlayPause].name, b[actRecommend].name)
	}
}

// MyTV's player takes rebound keys: 播放/暂停, 网页全屏 and 加速.
func TestReboundKeysMyTV(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, _ := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	a.bindKey(actPlayPause, keyCombo{0, ui.KeyP})
	a.bindKey(actTheater, keyCombo{0, ui.KeyT})
	a.bindKey(actSpeedUp, keyCombo{0, ui.KeyEqual})
	for _, k := range []ui.Key{ui.KeyP, ui.KeyT, ui.KeyEqual} {
		tt.Key(0, k)
		tt.Frame()
	}
	if !a.tv.player.paused || !a.theater || a.playSpeed() != 1.25 {
		t.Fatalf("P, T, =: paused %v, 网页全屏 %v, %gx", a.tv.player.paused, a.theater, a.playSpeed())
	}
}

// 哔哩哔哩's player seeks with 前进's keys too, and holding one plays at 2x.
func TestReboundSeekBili(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.bindKey(actSeekForward, keyCombo{0, ui.KeyPeriod})
	tt.KeyDown(ui.KeyPeriod)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 2 {
		t.Fatalf(". held in 哔哩哔哩: %gx", a.rate())
	}
	tt.KeyUp(ui.KeyPeriod)
	tt.Frame()
	if a.rate() != 1 {
		t.Fatalf(". let go of: %gx", a.rate())
	}
}

// ] and [ change the speed by 调速步进 within 0.25x to 4x and \ goes back to
// 1x, each saying so; a live room keeps to 1x; ⌘⇧[ stays 透明度's.
func TestSpeedKeys(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}})
	a.speedStep = 0.1
	tt := newTester(a)
	tt.Frame()
	// The stage's indicator: its label alone, the speed button's being "倍速：…".
	says := func(value string) bool { return tt.HasText("倍速") && tt.HasText(value) }

	before := a.speedBits.Load()
	for range 3 {
		tt.Key(0, ui.KeyBracketRight)
		tt.Frame()
	}
	// The indicator says each press at once; the players wait for the last.
	if a.playSpeed() != 1.3 || a.speedBits.Load() != before || !says("1.3x") {
		t.Fatalf("] ×3 by 0.1, pressing: %gx, players at %gx", a.playSpeed(), math.Float64frombits(a.speedBits.Load()))
	}
	time.Sleep(speedSettle)
	tt.Frame()
	if a.playSpeed() != 1.3 || math.Float64frombits(a.speedBits.Load()) != 1.3 || !says("1.3x") {
		t.Fatalf("] ×3 by 0.1: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
	tt.Key(0, ui.KeyBackslash)
	tt.Frame()
	if a.playSpeed() != 1 || !says("1x") {
		t.Fatalf("\\: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
	a.speedStep = 0.5
	for range 10 {
		tt.Key(0, ui.KeyBracketLeft)
		tt.Frame()
	}
	if a.playSpeed() != minSpeed {
		t.Fatalf("[ ×10 by 0.5: %gx, want %g", a.playSpeed(), minSpeed)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	tt.Frame()
	if a.playSpeed() != minSpeed || a.seeThrough == 0 {
		t.Fatalf("⌘⇧]: speed %g, 透明度 %g", a.playSpeed(), a.seeThrough)
	}

	a.cur().list[0].v.Live = &dy.Live{}
	tt.Key(0, ui.KeyBracketRight)
	tt.Frame()
	if a.playSpeed() != minSpeed || !tt.HasText("直播不能调倍速") {
		t.Fatalf("] on a live room: %gx, texts %q", a.playSpeed(), tt.Texts())
	}
}

// MyTV's player takes the speed keys too, down to 0.5x, which its menu
// offers; its live channels keep to 1x.
func TestSpeedKeysMyTV(t *testing.T) {
	t.Parallel()
	svc := newFakeTVService()
	svc.play.Subs = nil
	a, tt, opened := newTVTestApp(t, svc)
	a.switchMode(modeTVBox)
	a.tvAddSubscription("", "http://nas/t4/tok")
	waitTV(t, a, tt, "config", func() bool { return a.tv.loaded != nil })
	a.tvOpenVod(tvbox.Vod{SiteKey: "alist", ID: "v1"})
	waitTV(t, a, tt, "playing", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	_, _, _, fp := opened.last()
	for range 2 {
		tt.Key(0, ui.KeyBracketLeft)
		tt.Frame()
	}
	fp.mu.Lock()
	got := fp.speed
	fp.mu.Unlock()
	if got != 1 {
		t.Fatalf("[ ×2 in MyTV, pressing: player at %g; want 1 until the presses stop", got)
	}
	time.Sleep(speedSettle)
	tt.Frame()
	fp.mu.Lock()
	got = fp.speed
	fp.mu.Unlock()
	if a.playSpeed() != 0.5 || got != 0.5 {
		t.Fatalf("[ ×2 in MyTV: speed %g, player at %g; want 0.5", a.playSpeed(), got)
	}

	a.tvPop()
	a.tvSelectRoot(tvRootLive)
	waitTV(t, a, tt, "live groups", func() bool { return a.tv.liveLoaded })
	a.tvOpenLive(tvbox.LiveChannel{Name: "浙江卫视", URLs: []string{"http://good/zj.m3u8"}})
	waitTV(t, a, tt, "live", func() bool { return a.tv.player != nil && a.tv.player.pl.vp != nil })
	tt.Key(0, ui.KeyBackslash)
	tt.Frame()
	if a.playSpeed() != 0.5 || !tt.HasText("直播不能调倍速") {
		t.Fatalf("\\ on live: speed %g, texts %q", a.playSpeed(), tt.Texts())
	}
}

// S and W go to the next and previous video as ↓ and ↑ do, and type in the
// search box rather than switching under it.
func TestWASDSteps(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	tt := newTester(a)
	tt.Frame()
	p := a.cur()

	tt.Key(0, ui.KeyS)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("S: at video %d; want 1", p.idx)
	}
	a.lastNav = time.Time{}
	tt.Key(0, ui.KeyW)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("W: at video %d; want 0", p.idx)
	}

	a.lastNav = time.Time{}
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("ws")
	tt.Frame()
	if p.idx != 0 || a.query != "ws" {
		t.Fatalf("typing ws in the search box: at video %d, query %q; want 0 and ws", p.idx, a.query)
	}
}

func TestSeekKeysIndicator(t *testing.T) {
	t.Parallel()
	a, tt, s := newPlayingShortVideo(t)

	// Short tap → seeks +5s and shows 快进 +5秒 indicator.
	s.seeking, s.seekTarget = false, 0
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if !s.seeking || s.seekTarget != 5*time.Second {
		t.Fatalf("→ tapped: seeking %v to %v; want 5s", s.seeking, s.seekTarget)
	}
	if !tt.HasText("快进") || !tt.HasText("+5秒") {
		t.Fatalf("→ tapped: expected 快进 +5秒 indicator, texts %q", tt.Texts())
	}

	// Short tap ← seeks -5s and shows 快退 -5秒 indicator.
	beforeGen := s.dmGen
	s.seeking, s.seekTarget = false, time.Second
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if s.dmGen <= beforeGen || s.seekTarget != 0 {
		t.Fatalf("← tapped: dmGen %d (want > %d), seekTarget %v (want 0)", s.dmGen, beforeGen, s.seekTarget)
	}
	tt.Frame()
	if !tt.HasText("快退") || !tt.HasText("-5秒") {
		t.Fatalf("← tapped: expected 快退 -5秒 indicator, texts %q", tt.Texts())
	}

	// Holding → for 2x boost and releasing should not trigger 快进 +5秒 indicator.
	a.indicator = indicator{}
	s.seeking, s.seekTarget = false, 0
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyRight)
	tt.Frame()
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if s.seeking || a.indicator.label != "" {
		t.Fatalf("→ held release: seeking %v, indicator %+v; want no seek/indicator", s.seeking, a.indicator)
	}
}

func TestShortVideoShortcutsBlockedByModals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		open func(a *app)
	}{
		{"settings", func(a *app) { a.settingsOpen = true }},
		{"hub", func(a *app) { a.hubUI.open = true }},
		{"login", func(a *app) { a.loginOpen = true }},
		{"group", func(a *app) { a.group = groupPreview{open: true, data: &groupDetails{loading: true}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
			tt := newTester(a)
			tt.Frame()
			tc.open(a)
			tt.Frame()

			p := a.cur()
			a.lastNav = time.Time{}
			tt.Key(0, ui.KeyDown)
			tt.Frame()
			if p.idx != 1-1 {
				t.Fatalf("%s open: Down stepped to idx %d, want 0", tc.name, p.idx)
			}

			a.lastNav = time.Time{}
			tt.Key(0, ui.KeyUp)
			tt.Frame()
			if p.idx != 0 {
				t.Fatalf("%s open: Up stepped to idx %d, want 0", tc.name, p.idx)
			}

			wasPaused := a.paused
			tt.Key(0, ui.KeySpace)
			tt.Frame()
			if a.paused != wasPaused {
				t.Fatalf("%s open: Space toggled paused %v -> %v", tc.name, wasPaused, a.paused)
			}
		})
	}
}

// 红果's keys and 循环切换模式, added later (#194), take no key a user had
// already bound elsewhere.
func TestNewDefaultsYieldToCustomKeys(t *testing.T) {
	t.Parallel()
	b := resolveKeys(map[string]string{"clear": "N", "theater": "M"})
	if b[actClear].name != "N" || len(b[actHGNextDrama].combos) != 0 || b[actTheater].name != "M" || len(b[actCycleMode].combos) != 0 {
		t.Fatalf("clear %q 换一部 %q theater %q 循环切换模式 %q", b[actClear].name, b[actHGNextDrama].name, b[actTheater].name, b[actCycleMode].name)
	}
	if d := resolveKeys(nil); d[actHGNextDrama].name != "N" || d[actCycleMode].name != "M" || d[actSplit].name != "T" {
		t.Fatalf("defaults: 换一部 %q 循环切换模式 %q 分屏 %q", d[actHGNextDrama].name, d[actCycleMode].name, d[actSplit].name)
	}
	if b := resolveKeys(map[string]string{"like": "T"}); b[actLike].name != "T" || len(b[actSplit].combos) != 0 { // #288
		t.Fatalf("T bound to 点赞 before 分屏 had it: 点赞 %q 分屏 %q", b[actLike].name, b[actSplit].name)
	}
}

// #331: a mouse's side button binds in 快捷键 as a key does, and then does
// its action rather than going back; the settings read it back.
func TestMouseSideButtonBinds(t *testing.T) {
	t.Parallel()
	a, tt, _ := newPlayingShortVideo(t)
	a.settingsFile = filepath.Join(t.TempDir(), "settings.json")
	a.pages = append(a.pages, stub("@作者", 1))
	a.pages[1].list = a.pages[0].list
	a.openSettings(settingsKeys)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改打开/关闭评论的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.keyRec != nil || !a.settingsOpen || a.bound(actComments).name != "鼠标侧键（后退）" {
		t.Fatalf("side button while recording: recording %v, 设置 open %v, 评论 %q", a.keyRec, a.settingsOpen, a.bound(actComments).name)
	}
	a.settingsOpen = false
	tt.Frame()
	tt.Key(0, ui.KeyBack)
	tt.Frame()
	if a.sheet == nil || len(a.pages) != 2 {
		t.Fatalf("side button bound to 评论: comments open %v, %d pages; want them open, nothing gone back", a.sheet != nil, len(a.pages))
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if next.bound(actComments).name != "鼠标侧键（后退）" {
		t.Fatalf("read back: %v", next.keyOverrides)
	}
}
