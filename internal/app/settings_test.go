package app

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
)

func TestVideoSheetKeepsReboundFullscreen(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	previous := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	previous.loadSettings(file)
	previous.bindKey(actFullscreen, keyCombo{0, ui.KeyF})
	if err := previous.flushSettings(); err != nil {
		t.Fatal(err)
	}

	p := stub("推荐", 1)
	s := p.list[0]
	s.v = dy.Video{ID: "video", AuthorID: "author"}
	s.comments = &sheet{v: s.v, done: true}
	ready(t, s)
	a := withRoots(&app{pages: []*page{p}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Frame()
	tt.Key(0, ui.KeyF)
	tt.Frame()
	if !a.theater || a.sheet != nil {
		t.Fatal("F should enter fullscreen without opening the author panel")
	}
	tt.Key(0, ui.KeyH)
	tt.Frame()
	if a.sheet == nil || a.sheet.tab != sheetTabAuthor {
		t.Fatal("the swapped author key H did not open the panel")
	}
	tt.Key(0, ui.KeyH)
	tt.Frame()
	if a.sheet != nil || !a.theater {
		t.Fatal("H should close the panel and keep the player fullscreen")
	}
}

// The settings start from the defaults, open from the dock, take a
// switch, and are written once changed, as the bar's changes are; the next
// launch reads them back.
func TestSettings(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.autoNext || a.dmOff || a.volume != 1 || a.playSpeed() != 1 {
		t.Fatalf("defaults: %+v", a.current())
	}
	tt := newTester(a)
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || !tt.HasText("播完自动连播") || !tt.HasText("跳过直播间") || !tt.HasText("音量均衡") {
		t.Fatalf("dialog: %q", tt.Texts())
	}
	// Each page shows alone, chosen at the side.
	if err := tt.Click("通用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("开发版") || !tt.HasText("本项目由 margbug01 原创开发") || tt.HasText("播完自动连播") {
		t.Fatalf("通用 page: %q", tt.Texts())
	}
	if err := tt.Click("观影"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("连播开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.setSpeed(a.mode, 2)
	if a.playSpeed() != 2 || math.Float64frombits(a.speedBits.Load()) != 2 {
		t.Fatalf("抖音 playback speed: %v", a.playSpeed())
	}
	a.setVolume(0.4, false) // as the bar's volume
	a.setDanmakuStyle(danmakuStyle{Speed: 0.75, Size: 21, Weight: dmWeightNormal, Stroke: dmStrokeThick, Opacity: 0.75, Area: 0.75})
	tt.Frame()
	flushTestSettings(t, a)
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), `"autoNext": true`) || !strings.Contains(string(b), `"volume": 0.4`) || !strings.Contains(string(b), `"danmakuStroke": "thick"`) || !strings.Contains(string(b), `"danmakuWeight": 500`) || !strings.Contains(string(b), `"danmakuArea": 0.75`) {
		t.Fatalf("written: %s, %v", b, err)
	}
	next := &app{}
	next.loadSettings(file)
	if !next.autoNext || next.volume != 0.4 || next.playSpeed() != 2 || next.dmOff {
		t.Fatalf("read back: %+v", next.current())
	}
	if got := next.danmakuStyle(); got.Speed != 0.75 || got.Size != 21 || got.Weight != dmWeightNormal || got.Stroke != dmStrokeThick || got.Opacity != 0.75 || got.Area != 0.75 {
		t.Fatalf("danmaku style read back: %+v", got)
	}
}

// ⌘⇧] makes the window see-through for watching over other work (#15),
// pinning it, up to 70%; ⌘⇧[ takes it back; the next launch has it again.
func TestSeeThroughKeys(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	tt.Frame()
	if !a.alwaysOnTop || !tt.HasText("透明度 10%") {
		t.Fatalf("after ⌘⇧]: pinned %v, texts %q", a.alwaysOnTop, tt.Texts())
	}
	for range 9 {
		tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketRight)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	tt.Frame()
	if !tt.HasText("透明度 60%") {
		t.Fatalf("past the most see-through and one back: texts %q, want 透明度 60%%", tt.Texts())
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.seeThrough != 0.6 {
		t.Fatalf("read back: %v, want 0.6", next.seeThrough)
	}
}

// The pin button's context menu picks a 透明度 and pins the window; 不透明
// takes it back. The settings' slider sets it without pinning.
func TestSeeThroughMenuAndSlider(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	if err := tt.RightClick("窗口置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := fmt.Sprint(tt.Menu()); got != "[不透明 透明度 20% 透明度 40% 透明度 60%]" {
		t.Fatalf("pin menu: %s", got)
	}
	if err := tt.ChooseMenuItem("透明度 40%"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !a.alwaysOnTop || a.seeThrough != 0.4 {
		t.Fatalf("after 透明度 40%%: pinned %v, see-through %v", a.alwaysOnTop, a.seeThrough)
	}
	if err := tt.RightClick("取消置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("不透明"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.seeThrough != 0 {
		t.Fatalf("after 不透明: see-through %v", a.seeThrough)
	}

	a.alwaysOnTop = false
	a.openSettings(settingsLook)
	tt.Frame()
	if !tt.HasText("透明度") || !tt.HasText("0%") {
		t.Fatalf("settings 外观与窗口: %q", tt.Texts())
	}
	tvClickScrolled(t, a, tt, "窗口透明度")
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	if a.seeThrough != maxSeeThrough || a.alwaysOnTop || !tt.HasText("70%") {
		t.Fatalf("slider at its end: see-through %v, pinned %v", a.seeThrough, a.alwaysOnTop)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.seeThrough != maxSeeThrough {
		t.Fatalf("read back: %v", next.seeThrough)
	}
}

func flushTestSettings(t *testing.T, a *app) {
	t.Helper()
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
}

// Changing only the bar's playback speed must save it for the next launch,
// including returning to normal speed after choosing 2x.
func TestPlaybackSpeedSettings(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := &app{}
	a.loadSettings(file)
	for _, speed := range speeds {
		a.setSpeed(a.mode, speed)
		flushTestSettings(t, a)
		next := &app{}
		next.loadSettings(file)
		if next.playSpeed() != speed || math.Float64frombits(next.speedBits.Load()) != speed {
			t.Fatalf("speed %v read back as %v", speed, next.playSpeed())
		}
	}
}

// 调速步进 is chosen in 设置 → 播放 and kept for the next launch; a speed the
// keys set between the presets shows in 倍速 as it is.
func TestSpeedStepSetting(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.playSpeedStep() != 0.25 {
		t.Fatalf("default step %g", a.playSpeedStep())
	}
	a.setSpeed(a.mode, 1.1)
	a.openSettings(settingsWatch)
	tt := newTester(a)
	tt.Frame()
	tvClickScrolled(t, a, tt, "0.5x")
	tt.Frame()
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.playSpeedStep() != 0.5 || next.playSpeed() != 1.1 {
		t.Fatalf("read back: step %g speed %g", next.playSpeedStep(), next.playSpeed())
	}
	if err := os.WriteFile(file, []byte(`{"speedStep":0.3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	next.loadSettings(file)
	if next.playSpeedStep() != 0.25 {
		t.Fatalf("unknown step read as %g", next.playSpeedStep())
	}
}

// 快捷键 binds a key as it is pressed: a modifier alone waits, a key the app
// keeps is refused, one another action has asks to 交换, and Esc cancels
// without closing 设置. Only the changed keys are saved, read back on the next
// launch, until 恢复默认.
func TestKeyBindingSettings(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"keyBindings":{"fullscreen":"Bogus+H","theater":"T","gone":"K"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if got := a.bound(actTheater).combos; len(got) != 1 || got[0] != (keyCombo{0, ui.KeyT}) {
		t.Fatalf("theater read as %v", got)
	}
	if got := a.bound(actFullscreen).combos; got[0] != (keyCombo{0, ui.KeyH}) || a.keyOverrides["fullscreen"] != "" {
		t.Fatalf("an invalid binding: fullscreen %v, overrides %v", got, a.keyOverrides)
	}
	if len(a.bound(actSplit).combos) != 0 { // T was the user's before 分屏 had it (#288)
		t.Fatalf("分屏 took the user's T: overrides %v", a.keyOverrides)
	}

	a.openSettings(settingsKeys)
	tt := newTester(a)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改加速的快捷键")
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyUnknown)
	tt.Key(0, ui.KeyW)
	tt.Frame()
	if a.keyRec == nil || !tt.HasText("W 留给了「上一个/下一个」") {
		t.Fatalf("W while recording: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyJ)
	tt.Frame()
	if !tt.HasText("J 已用于「清屏」") {
		t.Fatalf("J while recording: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.keyRec != nil || !a.settingsOpen || a.bound(actSpeedUp).name != "]" {
		t.Fatalf("Esc at 交换: recording %v, 设置 open %v", a.keyRec, a.settingsOpen)
	}
	tvClickScrolled(t, a, tt, "修改加速的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyJ)
	tt.Frame()
	if err := tt.Click("交换"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.keyRec != nil || a.bound(actSpeedUp).name != "J" || a.bound(actClear).name != "]" {
		t.Fatalf("after 交换: 加速 %q, 清屏 %q", a.bound(actSpeedUp).name, a.bound(actClear).name)
	}

	tvClickScrolled(t, a, tt, "修改减速的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.keyRec != nil || !a.settingsOpen || a.bound(actSpeedDown).name != "[" {
		t.Fatalf("Esc: recording %v, 设置 open %v", a.keyRec, a.settingsOpen)
	}

	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(file)
	if next.bound(actSpeedUp).name != "J" || next.bound(actClear).name != "]" || next.bound(actTheater).name != "T" {
		t.Fatalf("read back: %v", next.keyOverrides)
	}

	tvClickScrolled(t, a, tt, "恢复默认")
	tt.Frame()
	flushTestSettings(t, a)
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "keyBindings") || a.bound(actSpeedUp).name != "]" {
		t.Fatalf("after 恢复默认: %s", b)
	}

	// Keys with ⌘ (Ctrl off macOS) can be bound, but for the window's and
	// the system's own (#48).
	tt.Scroll(550, 200, 0, -5000) // back to the top of 快捷键
	tt.Advance(time.Second)
	tt.Frame()
	tvClickScrolled(t, a, tt, "修改清屏的快捷键")
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if !tt.HasText("留给了「窗口快捷键」") {
		t.Fatalf("⌘1 while recording: %q", tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyJ)
	tt.Frame()
	if a.keyRec != nil || a.bound(actClear).combos[0] != (keyCombo{ui.Cmd | ui.Shift, ui.KeyJ}) {
		t.Fatalf("⌘⇧J while recording: 清屏 %q, %q", a.bound(actClear).name, tt.Texts())
	}

	// 老板键 has no key until one is bound, and only one another app's
	// typing cannot need: with Ctrl, Alt or ⌘, or an F key.
	if a.bound(actBoss).name != "未设置" {
		t.Fatalf("老板键 by default: %q", a.bound(actBoss).name)
	}
	tvClickScrolled(t, a, tt, "修改老板键的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if a.keyRec == nil || !tt.HasText("老板键在别的程序里也生效") {
		t.Fatalf("B for 老板键: %q", tt.Texts())
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyB)
	tt.Frame()
	if a.keyRec != nil || a.bound(actBoss).combos[0].accelerator() != "Ctrl+Alt+B" {
		t.Fatalf("Ctrl+Alt+B for 老板键: %v", a.bound(actBoss).combos)
	}
	flushTestSettings(t, a)
	again := &app{}
	again.loadSettings(file)
	if again.bound(actBoss).name != a.bound(actBoss).name {
		t.Fatalf("老板键 read back as %q", again.bound(actBoss).name)
	}
	tvClickScrolled(t, a, tt, "修改老板键的快捷键")
	tt.Frame()
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if a.keyRec != nil || a.bound(actBoss).name != "未设置" {
		t.Fatalf("⌫ for 老板键: %q", a.bound(actBoss).name)
	}
	tvClickScrolled(t, a, tt, "恢复默认")
	tt.Frame()

	// Rebinding a global player key onto X must swap both Douyin's X and
	// Hongguo's X so neither disjoint mode stays in conflict with it.
	a.bindKey(actSpeedUp, keyCombo{0, ui.KeyX})
	if a.bound(actSpeedUp).name != "X" || a.bound(actComments).name != "]" || a.bound(actHGComments).name != "]" {
		t.Fatalf("swap across disjoint scopes: speedUp=%q comments=%q hgComments=%q",
			a.bound(actSpeedUp).name, a.bound(actComments).name, a.bound(actHGComments).name)
	}
}

// Existing settings without a speed stay at 1x; invalid values cannot reach
// the audio/video players, and any other speed is kept within 0.25x to 4x.
func TestLoadPlaybackSpeed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		json string
		want float64
	}{
		{"legacy", `{}`, 1},
		{"zero", `{"playbackSpeed":0}`, 1},
		{"negative", `{"playbackSpeed":-2}`, 1},
		{"between presets", `{"playbackSpeed":3}`, 3},
		{"half", `{"playbackSpeed":0.5}`, 0.5},
		{"too fast", `{"playbackSpeed":9}`, maxSpeed},
		{"too slow", `{"playbackSpeed":0.1}`, minSpeed},
		{"hundredths", `{"playbackSpeed":1.234}`, 1.23},
		{"double", `{"playbackSpeed":2}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(file, []byte(tc.json), 0o600); err != nil {
				t.Fatal(err)
			}
			a := &app{}
			a.loadSettings(file)
			if a.playSpeed() != tc.want || math.Float64frombits(a.speedBits.Load()) != tc.want || a.current().PlaybackSpeed != tc.want {
				t.Fatalf("speed: got %v, want %v", a.playSpeed(), tc.want)
			}
		})
	}
	for _, speed := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		t.Run(fmt.Sprint(speed), func(t *testing.T) {
			a := &app{}
			a.setSpeed(a.mode, speed)
			if a.playSpeed() != 1 || math.Float64frombits(a.speedBits.Load()) != 1 {
				t.Fatalf("invalid speed reached players: %v", a.playSpeed())
			}
		})
	}
}

// Logged out, the dock and the settings offer the login; logged in, the
// settings name the account and offer to log out, and the dock does not.
func TestLoginEntries(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, c: &dy.Client{}})
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("登录") {
		t.Fatalf("logged out dock: %q", tt.Texts())
	}
	openAccount := func() {
		a.settingsOpen = true
		tt.Frame()
		if err := tt.Click("频道与账号"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	openAccount()
	if !tt.HasText("没登录") || !tt.HasText("扫码登录") {
		t.Fatalf("logged out settings: %q", tt.Texts())
	}
	a.signedIn, a.me, a.settingsOpen = true, dy.User{Name: "小明"}, false
	tt.Frame()
	if tt.HasText("登录") {
		t.Fatalf("logged in dock: %q", tt.Texts())
	}
	openAccount()
	if !tt.HasText("小明") || !tt.HasText("退出登录") || tt.HasText("扫码登录") {
		t.Fatalf("logged in settings: %q", tt.Texts())
	}
}

// The login shows natively: the code's place and how the scan goes, a way
// out, and no page of Douyin's.
func TestLoginPanel(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, c: &dy.Client{}})
	a.loginOpen, a.login = true, login{status: "已扫码，请在手机上确认登录"}
	tt := newTester(a)
	tt.Frame()
	if !tt.HasText("扫码登录抖音") || !tt.HasText("已扫码，请在手机上确认登录") {
		t.Fatalf("panel: %q", tt.Texts())
	}
	if err := tt.Click("以后再说"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.loginOpen || tt.HasText("扫码登录抖音") {
		t.Fatal("以后再说 left it open")
	}
}

// Settings dropdown popups must paint an opaque panel background even though
// the window theme leaves Background transparent for the native video layer.
func TestSettingsSelectPopupBackgroundOpaque(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			a := withRoots(&app{pages: []*page{stub("推荐", 1)}, settingsOpen: true})
			a.orbit.theme = theme
			tt := newTester(a)
			tt.Frame()
			if err := tt.Click("频道与账号"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("TikTok 区域选择"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("JP") || !tt.HasText("TW") {
				t.Fatalf("select popup did not open: %q", tt.Texts())
			}
			r, ok := tt.Find("TW")
			if !ok {
				t.Fatal("missing TW option")
			}
			want := paletteFor(theme == "dark", modeDouyin).popover
			img := tt.Image()
			px := img.RGBAAt(int(r.X+r.W+24), int(r.Y+r.H/2))
			diff := func(a, b uint8) int {
				if a > b {
					return int(a - b)
				}
				return int(b - a)
			}
			if diff(px.R, want.R) > 3 || diff(px.G, want.G) > 3 || diff(px.B, want.B) > 3 || px.A != 255 {
				t.Fatalf("theme=%s select popup pixel at (%d,%d) = rgba(%d,%d,%d,%d), want opaque popover rgb(%d,%d,%d)",
					theme, int(r.X+r.W+24), int(r.Y+r.H/2), px.R, px.G, px.B, px.A, want.R, want.G, want.B)
			}
		})
	}
}

// In 红果, 频道与账号 shows 红果账号.
func TestHongguoSettingsAccount(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, c: &dy.Client{}, mode: modeHongguo})
	tt := newTester(a)
	a.openSettings(settingsChannels)
	tt.Frame()
	if !tt.HasText("红果账号") {
		t.Fatalf("红果 channels page: %q", tt.Texts())
	}
}

// #151: 侧栏显示文字 puts each dock entry's name under its icon with the
// pointer away, the dock no wider than at rest, and it stays on after a restart.
func TestDockLabelsSetting(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	tt := newTester(a)
	tt.Frame()
	names := func() int { return strings.Count(strings.Join(tt.Texts(), "\n"), "精选") }
	if n := names(); n != 1 {
		t.Fatalf("dock at rest should name 精选 once, for its button: %d in %q", n, tt.Texts())
	}
	rest, _ := tt.Find("精选")

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("外观与窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("侧栏显示文字开关"); err != nil {
		t.Fatalf("settings missing 侧栏显示文字: %v; %q", err, tt.Texts())
	}
	a.settingsOpen = false
	tt.Move(600, 400)
	tt.Frame()
	if n := names(); n != 2 {
		t.Fatalf("侧栏显示文字 on: 精选 should show as text under its icon: %d in %q", n, tt.Texts())
	}
	if on, _ := tt.Find("精选"); on.W > rest.W+0.5 {
		t.Fatalf("侧栏显示文字 widened the dock: %v, at rest %v", on.W, rest.W)
	}

	flushTestSettings(t, a)
	reloaded := &app{}
	reloaded.loadSettings(file)
	if !reloaded.dockLabels {
		t.Fatal("reloaded settings lost 侧栏显示文字")
	}
}

// 抖音启动页 (#257), chosen in 设置, is the root 抖音 opens on at the next
// launch; settings written before it open on 引力场 as they did.
func TestLaunchPageSetting(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(`{"autoNext":true,"mode":"douyin"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := withRoots(&app{pages: []*page{stub("推荐", 1)}, home: &page{title: "引力场"}})
	old.loadSettings(file)
	if old.launchRoot() != old.home {
		t.Fatalf("settings from before #257 open on %q", old.launchRoot().title)
	}

	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, settingsFile: file})
	a.openSettings(settingsChannels)
	tt := newTester(a)
	tt.Frame()
	tvClickScrolled(t, a, tt, "抖音启动页")
	tt.Scroll(550, 200, 0, 120)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	r, ok := tt.Find("抖音启动页选择")
	if !ok {
		t.Fatalf("missing 抖音启动页选择: %q", tt.Texts())
	}
	tt.ClickAt(r.X+r.W*0.56, r.Y+r.H/2)
	tt.Frame()
	if a.launchPage != "picks" {
		t.Fatalf("launchPage = %q after clicking 精选 (rect=%+v)", a.launchPage, r)
	}
	flushTestSettings(t, a)
	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if next.launchRoot() != next.picks {
		t.Fatalf("精选 chosen: the next launch opens on %q", next.launchRoot().title)
	}
}
