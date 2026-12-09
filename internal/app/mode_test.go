package app

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"douyin/internal/yt"
)

type fakeHGService struct {
	mu          sync.Mutex
	reconfigs   []hg.Config
	resetCalls  int
	reconfigErr error
	resetErr    error
}

func (f *fakeHGService) Discover(context.Context, string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) Search(context.Context, string, string, hg.SearchFilter) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) Suggest(context.Context, string) ([]string, error) { return nil, nil }
func (f *fakeHGService) HotSearch(context.Context) (hg.HotSearch, error)   { return hg.HotSearch{}, nil }
func (f *fakeHGService) ShortRank(context.Context, string, string, string) (hg.ShortRankPage, error) {
	return hg.ShortRankPage{}, nil
}
func (f *fakeHGService) ShortFilterPanel(context.Context, string) ([]hg.FilterRow, error) {
	return nil, nil
}
func (f *fakeHGService) ShortFilter(context.Context, string, map[string]string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) NewReleases(context.Context, string, string) (hg.NewReleasePage, error) {
	return hg.NewReleasePage{}, nil
}
func (f *fakeHGService) GetSeries(context.Context, string) (hg.Series, error) {
	return hg.Series{}, nil
}
func (f *fakeHGService) ListEpisodes(context.Context, string) ([]hg.Episode, error) {
	return nil, nil
}
func (f *fakeHGService) Seasons(context.Context, string) ([]hg.Season, error) { return nil, nil }
func (f *fakeHGService) GetSeriesBatch(context.Context, []string) ([]hg.Series, error) {
	return nil, nil
}
func (f *fakeHGService) SeriesRecommend(context.Context, string) ([]hg.Series, error) {
	return nil, nil
}
func (f *fakeHGService) Person(context.Context, string) (hg.Person, error) { return hg.Person{}, nil }
func (f *fakeHGService) PersonWorks(context.Context, string, string) (hg.Page[hg.Series], error) {
	return hg.Page[hg.Series]{}, nil
}
func (f *fakeHGService) ResolvePlayback(context.Context, string) (hg.Playback, error) {
	return hg.Playback{}, nil
}
func (f *fakeHGService) ListDanmaku(context.Context, string, string, int64, string) (hg.DanmakuPage, error) {
	return hg.DanmakuPage{}, nil
}
func (f *fakeHGService) ListEpisodeComments(context.Context, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListEpisodeReplies(context.Context, string, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListSeriesComments(context.Context, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) ListSeriesReplies(context.Context, string, string, string) (hg.CommentPage, error) {
	return hg.CommentPage{}, nil
}
func (f *fakeHGService) Image(context.Context, string) ([]byte, error) { return nil, nil }
func (f *fakeHGService) MediaClient() *http.Client                     { return nil }

func (f *fakeHGService) Reconfigure(cfg hg.Config) error {
	f.mu.Lock()
	f.reconfigs = append(f.reconfigs, cfg)
	err := f.reconfigErr
	f.mu.Unlock()
	return err
}

func (f *fakeHGService) ResetDevice(context.Context) error {
	f.mu.Lock()
	f.resetCalls++
	err := f.resetErr
	f.mu.Unlock()
	return err
}

func TestModeSwitchLazyHGAndDouyinRelease(t *testing.T) {
	t.Parallel()
	feed := stub("推荐", 2)
	ready(t, feed.list[0])
	heldSlot := &slot{v: dy.Video{ID: "held"}}
	ready(t, heldSlot)

	initCalls := 0
	var fake *fakeHGService
	a := withRoots(&app{
		pages:    []*page{feed},
		held:     heldSlot,
		hgDirect: true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			initCalls++
			fake = &fakeHGService{}
			return fake, nil
		},
	})
	a.sync()
	if !feed.list[0].vp.Playing() {
		t.Fatal("expected Douyin slot to be playing before switching mode")
	}

	tt := newTester(a)
	tt.Frame()
	if a.hg != nil || initCalls != 0 {
		t.Fatalf("expected lazy HG init to stay idle in Douyin mode: hg=%v calls=%d", a.hg, initCalls)
	}

	// Open popover via brand switcher and switch to 红果.
	if err := tt.Click("切换模式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.brandMenuOpen || !tt.HasText("免费短剧 · 漫剧 · 榜单") {
		t.Fatalf("brand popover did not open: open=%v texts=%q", a.brandMenuOpen, tt.Texts())
	}
	if err := tt.Click("切换到 红果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.mode != modeHongguo || a.brandMenuOpen {
		t.Fatalf("after switch to Hongguo: mode=%v menuOpen=%v", a.mode, a.brandMenuOpen)
	}
	if initCalls != 1 || a.hg == nil || a.hg.svc != fake {
		t.Fatalf("expected HG initialized once: calls=%d hg=%+v", initCalls, a.hg)
	}
	if feed.list[0].vp != nil || a.held != nil {
		t.Fatalf("expected Douyin playback released on leave: vp=%v held=%v", feed.list[0].vp, a.held)
	}

	// Guard: sync and fill in modeHongguo must never play Douyin slots.
	ready(t, feed.list[0])
	feed.list[0].vp.Pause()
	a.sync()
	a.fill()
	if feed.list[0].vp.Playing() {
		t.Fatal("Douyin slot started playing while in Hongguo mode")
	}

	// Switch back to Douyin via Cmd+1 / Ctrl+1 shortcut.
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.mode != modeDouyin {
		t.Fatalf("Cmd+1 did not switch back to Douyin: mode=%v", a.mode)
	}
	if !feed.list[0].vp.Playing() {
		t.Fatal("expected Douyin slot to resume playing on returning to Douyin mode")
	}

	// Switch to Hongguo again via Cmd+2 / Ctrl+2: must reuse existing hgApp.
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	if a.mode != modeHongguo || initCalls != 1 {
		t.Fatalf("second switch to Hongguo: mode=%v initCalls=%d", a.mode, initCalls)
	}
}

func TestBrandMenuEscapeAndOutsideClick(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1), stub("搜索：猫", 1)}})
	tt := newTester(a)
	tt.Frame()

	a.brandMenuOpen = true
	tt.Frame()
	if !tt.HasText("刷抖音 · 直播 · 精选") {
		t.Fatalf("expected brand menu visible: %q", tt.Texts())
	}

	// First Escape closes brandMenuOpen without popping the child page.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.brandMenuOpen || len(a.pages) != 2 {
		t.Fatalf("first Escape: menuOpen=%v pages=%d", a.brandMenuOpen, len(a.pages))
	}

	// Second Escape pops the child page as usual.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.pages) != 1 {
		t.Fatalf("second Escape did not pop page: pages=%d", len(a.pages))
	}

	// Clicking outside the popover closes it.
	a.brandMenuOpen = true
	tt.Frame()
	tt.ClickAt(900, 500)
	tt.Frame()
	if a.brandMenuOpen {
		t.Fatal("outside click did not dismiss brand popover")
	}
}

func TestSettingsModeAndHGRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")

	// Backward compatibility: legacy settings.json without mode or hgDirect.
	if err := os.WriteFile(file, []byte(`{"autoNext":true,"volume":0.6}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	if a.mode != modeDouyin || !a.hgDirect || !a.autoNext || a.volume != 0.6 {
		t.Fatalf("legacy load mismatch: mode=%v hgDirect=%v autoNext=%v volume=%v", a.mode, a.hgDirect, a.autoNext, a.volume)
	}

	// Mutate mode and Hongguo settings, save, and reload into a fresh app.
	a.mode = modeHongguo
	a.hgDirect = false
	a.hgSignerURL = "https://signer.example/sign"
	a.hgSignerToken = "secret-token"
	flushTestSettings(t, a)

	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"mode": "hongguo"`, `"hgDirect": false`, `"hgSignerURL": "https://signer.example/sign"`, `"hgSignerToken": "secret-token"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("saved JSON missing %s:\n%s", want, text)
		}
	}

	next := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	next.loadSettings(file)
	if next.mode != modeHongguo || next.hgDirect || next.hgSignerURL != "https://signer.example/sign" || next.hgSignerToken != "secret-token" {
		t.Fatalf("round-trip mismatch: mode=%v hgDirect=%v url=%q tok=%q", next.mode, next.hgDirect, next.hgSignerURL, next.hgSignerToken)
	}
}

func TestHongguoShellViewAndAccentIsolation(t *testing.T) {
	origLightAccent := lightPal.accent
	origDarkAccent := darkPal.accent

	a := &app{
		mode:     modeHongguo,
		c:        &dy.Client{},
		hgDirect: true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return &fakeHGService{}, nil
		},
	}
	tt := newTester(a)
	tt.Frame()

	for _, want := range []string{"红果", "双星", "真人剧", "漫剧", "追剧"} {
		if !tt.HasText(want) {
			t.Fatalf("Hongguo view missing %q: %q", want, tt.Texts())
		}
	}
	// Douyin-only top-right controls must be hidden in 红果 mode.
	texts := tt.Texts()
	for _, forbidden := range []string{"登录", "私信", "通知"} {
		if slices.Contains(texts, forbidden) {
			t.Fatalf("Hongguo view unexpectedly rendered Douyin button %q: %q", forbidden, texts)
		}
		if err := tt.Click(forbidden); err == nil {
			t.Fatalf("Hongguo view unexpectedly allowed clicking Douyin button %q", forbidden)
		}
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("expected shared settings button in Hongguo view: %v", err)
	}
	tt.Frame()
	if !a.settingsOpen {
		t.Fatal("settings dialog did not open from Hongguo view")
	}
	if pal.accent != hongguoAccent {
		t.Fatalf("expected Hongguo accent %v, got %v", hongguoAccent, pal.accent)
	}
	if lightPal.accent != origLightAccent || darkPal.accent != origDarkAccent {
		t.Fatal("mode palette mutated package-level lightPal or darkPal")
	}
}

func TestHGSettingsReconfigureAndReset(t *testing.T) {
	t.Parallel()
	fake := &fakeHGService{}
	a := withRoots(&app{
		pages:    []*page{stub("推荐", 1)},
		mode:     modeHongguo,
		hgDirect: true,
		posted:   make(chan func(), 16),
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return fake, nil
		},
	})
	tt := newTester(a)
	tt.Frame()

	// Open settings from Hongguo top-right controls (opens on 频道与账号).
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen || a.settingsPage != settingsChannels {
		t.Fatalf("settings did not open on 频道与账号: %q", tt.Texts())
	}
	tvClickScrolled(t, a, tt, "高级 · 红果签名与 MyTV 引擎")
	tt.Frame()
	if !tt.HasText("红果绕过系统代理") || !tt.HasText("留空使用内置签名") {
		t.Fatalf("Hongguo advanced settings missing: %q", tt.Texts())
	}

	// Toggling direct switch immediately calls Reconfigure.
	tvClickScrolled(t, a, tt, "红果直连开关")
	tt.Frame()
	fake.mu.Lock()
	if len(fake.reconfigs) != 1 || fake.reconfigs[0].Direct {
		t.Fatalf("expected Reconfigure(Direct=false), got %+v", fake.reconfigs)
	}
	fake.mu.Unlock()

	// The signer URL/Token changed apply as the settings close.
	a.hgSignerURL = "https://sign.local/v1"
	a.hgSignerToken = "abc"
	if err := tt.Click("关闭设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	fake.mu.Lock()
	if len(fake.reconfigs) != 2 || fake.reconfigs[1].SignerURL != "https://sign.local/v1" || fake.reconfigs[1].SignerToken != "abc" {
		t.Fatalf("expected Reconfigure with signer settings, got %+v", fake.reconfigs)
	}
	fake.mu.Unlock()

	// 重置, the settings opened again, invokes ResetDevice asynchronously and posts toast.
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tvClickScrolled(t, a, tt, "重置")
	deadline := time.After(2 * time.Second)
	for a.hgResetBusy {
		select {
		case fn := <-a.posted:
			fn()
		case <-deadline:
			t.Fatal("resetHGDevice did not post completion")
		}
	}
	fake.mu.Lock()
	resets := fake.resetCalls
	fake.mu.Unlock()
	if resets != 1 {
		t.Fatalf("expected 1 ResetDevice call, got %d", resets)
	}
	if a.toast != "已重置红果匿名设备" {
		t.Fatalf("unexpected toast after reset: %q", a.toast)
	}
}

func TestBrandSwitcherPositionUnifiedAcrossModesAndPages(t *testing.T) {
	t.Parallel()
	if got := brandBarLeftFor("windows"); got != 20 {
		t.Fatalf("brandBarLeftFor(windows) = %v, want 20", got)
	}
	if got := brandBarLeftFor("darwin"); got != contentLeft+8 {
		t.Fatalf("brandBarLeftFor(darwin) = %v, want %v", got, contentLeft+8)
	}

	home := &page{title: "引力场", grid: true}
	picks := stub("精选", 2)
	picks.grid = true
	a := &app{
		home:       home,
		picks:      picks,
		orbitPicks: picks,
		feed:       stub("推荐", 1),
		pages:      []*page{home},
		hgDirect:   true,
		newHGService: func(cfg hg.Config) (hg.Service, error) {
			return &fakeHGService{}, nil
		},
	}
	tt := newTester(a)

	measure := func(label string) (float32, float32) {
		tt.Frame()
		box, ok := tt.Find("切换模式")
		if !ok {
			t.Fatalf("%s: brand switcher not found", label)
		}
		if box.X != a.brandMenuLeft() {
			t.Fatalf("%s: brand switcher X=%v != brandMenuLeft=%v", label, box.X, a.brandMenuLeft())
		}
		return box.X, box.Y
	}

	dyOrbitX, dyOrbitY := measure("Douyin 引力场")

	a.root(picks)
	dyPicksX, dyPicksY := measure("Douyin 精选")

	a.switchMode(modeHongguo)
	hgOrbitX, hgOrbitY := measure("Hongguo 引力场")

	a.hgSelectRoot(hgRootDiscover)
	hgDiscX, hgDiscY := measure("Hongguo 发现")

	for _, tc := range []struct {
		name string
		x, y float32
	}{
		{"Douyin 精选", dyPicksX, dyPicksY},
		{"Hongguo 引力场", hgOrbitX, hgOrbitY},
		{"Hongguo 发现", hgDiscX, hgDiscY},
	} {
		if tc.x != dyOrbitX || tc.y != dyOrbitY {
			t.Fatalf("brand switcher jumped on %s: got (%v, %v), want (%v, %v)", tc.name, tc.x, tc.y, dyOrbitX, dyOrbitY)
		}
	}
}

func TestBrandLogoPerMode(t *testing.T) {
	t.Parallel()
	a := &app{}
	cases := []struct {
		mode appMode
		want *ui.Bitmap
	}{
		{modeDouyin, platDouyinLogo},
		{modeHongguo, hongguoOfficialLogo},
		{modeTikTok, tiktokLogo},
		{modeBili, platBiliLogo},
		{modeYouTube, youtubeLogo},
		{modeRenren, renrenLogo},
		{modeTVBox, tvboxLogo},
		{modeFanqie, fanqieLogo},
		{modeLive, liveLogo},
		{modeXiaohongshu, xiaohongshuLogo},
		{modeCustomWeb, customPlatform.logo},
	}
	seen := make(map[*ui.Bitmap]appMode, len(cases))
	for _, tc := range cases {
		a.mode = tc.mode
		got := a.brandLogo()
		if got == nil || got != tc.want {
			t.Fatalf("%s brandLogo = %v, want non-nil %v", tc.mode, got, tc.want)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("%s shares bitmap with %s", tc.mode, prev)
		}
		seen[got] = tc.mode
	}
}

func TestXiaohongshuModeAndDefaultOrder(t *testing.T) {
	first := modeLayout{}.ordered()[:4]
	if want := []appMode{modeDouyin, modeBili, modeHongguo, modeXiaohongshu}; !slices.Equal(first, want) {
		t.Fatalf("first modes = %v, want %v", first, want)
	}
	if parseAppMode("xiaohongshu") != modeXiaohongshu || modeTitle(modeXiaohongshu) != "小红书" {
		t.Fatal("Xiaohongshu mode identity is missing")
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.switchMode(modeXiaohongshu)
	tt := newTester(a)
	tt.Frame()
	if a.xhs == nil || !tt.HasText("小红书") || !tt.HasText("小红书页面暂时无法打开") {
		t.Fatalf("Xiaohongshu page not shown: %q", tt.Texts())
	}
}

func TestModeLogosTransparentCorners(t *testing.T) {
	t.Parallel()
	assets := []struct {
		name string
		raw  []byte
	}{
		{"logo.png", logoPNG},
		{"hongguo_logo.png", hongguoLogoPNG},
		{"tiktok_logo.png", tiktokLogoPNG},
		{"bili_logo.png", biliLogoPNG},
		{"youtube_logo.png", youtubeLogoPNG},
		{"renren_logo.png", renrenLogoPNG},
		{"tvbox_logo.png", tvboxLogoPNG},
		{"fanqie_logo.png", fanqieLogoPNG},
		{"live_logo.png", liveLogoPNG},
	}
	for _, asset := range assets {
		img, err := png.Decode(bytes.NewReader(asset.raw))
		if err != nil {
			t.Fatalf("decode %s: %v", asset.name, err)
		}
		b := img.Bounds()
		if b.Dx() != 128 || b.Dy() != 128 {
			t.Fatalf("%s size = %dx%d, want 128x128", asset.name, b.Dx(), b.Dy())
		}
		corners := [][2]int{
			{b.Min.X, b.Min.Y},
			{b.Max.X - 1, b.Min.Y},
			{b.Min.X, b.Max.Y - 1},
			{b.Max.X - 1, b.Max.Y - 1},
		}
		for _, pt := range corners {
			_, _, _, alpha := img.At(pt[0], pt[1]).RGBA()
			if alpha != 0 {
				t.Fatalf("%s corner (%d,%d) alpha = %d, want 0 (transparent rounded corner)", asset.name, pt[0], pt[1], alpha)
			}
		}
	}
}

// allModesApp is an app on 抖音 whose other modes open on stubs.
func allModesApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // tiktok.New reads TikTok/cookies.json under it
	a := withRoots(&app{
		pages:          []*page{stub("推荐", 1)},
		posted:         make(chan func(), 256),
		hgDirect:       true,
		newHGService:   func(hg.Config) (hg.Service, error) { return &fakeHGService{}, nil },
		newBiliService: func(bili.Config) bili.Service { return &stubBiliService{} },
		newYTService:   func(yt.Config) yt.Service { return &stubYTService{} },
		newRRService:   func(rr.Config) rr.Service { return &stubRRService{} },
		newTVService:   func(tvbox.Config) tvbox.Service { return &fakeTVService{} },
		newFQService:   newOfflineFQService,
	})
	tt := newTester(a)
	tt.Frame()
	return a, tt
}

// 循环切换模式 (#194) goes round the modes in the brand menu's order, from
// any page, and past the one 分屏 plays beside the main pane.
func TestCycleModeKey(t *testing.T) {
	a, tt := allModesApp(t)
	var got []appMode
	for range 5 {
		tt.Key(0, ui.KeyM)
		tt.Frame()
		got = append(got, a.mode)
	}
	if want := []appMode{modeBili, modeHongguo, modeXiaohongshu, modeCustomWeb, modeDouyin}; !slices.Equal(got, want) {
		t.Fatalf("M went %v, want %v", got, want)
	}

	a.split.on, a.split.side = true, modeHongguo
	a.cycleMode()
	if a.mode != modeBili {
		t.Fatalf("with 红果 beside, from 抖音 to %v; want Bili", a.mode)
	}
}

// The modes' order and the ones hidden (#197) load from the settings, a
// damaged list as far as it reads, and go into a backup and out of it.
func TestModeLayoutSettings(t *testing.T) {
	t.Parallel()
	if s := settingsApp(t, `{}`).current(); s.ModeOrder != nil || s.HiddenModes != nil {
		t.Fatalf("a first launch saves order %q hidden %q", s.ModeOrder, s.HiddenModes)
	}
	a := settingsApp(t, `{"modeOrder":["youtube","douyin","bogus","youtube"],
		"hiddenModes":["douyin","hongguo","xiaohongshu","custom-web","tiktok","bilibili","youtube","renren","tvbox","fanqie","live"]}`)
	if got, want := a.modes.ordered(), []appMode{modeYouTube, modeDouyin, modeBili, modeHongguo, modeXiaohongshu, modeCustomWeb, modeTikTok, modeRenren, modeTVBox, modeFanqie, modeLive}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if got := a.modes.shown(); !slices.Equal(got, []appMode{modeYouTube}) {
		t.Fatalf("with every mode hidden the lists show %v, want the first", got)
	}
	s := a.current()
	if !slices.Equal(s.ModeOrder, []string{"youtube", "douyin", "bilibili", "hongguo", "xiaohongshu", "custom-web", "tiktok", "renren", "tvbox", "fanqie", "live"}) ||
		!slices.Equal(s.HiddenModes, []string{"douyin", "bilibili", "hongguo", "xiaohongshu", "custom-web", "tiktok", "renren", "tvbox", "fanqie", "live"}) {
		t.Fatalf("saved order %q hidden %q", s.ModeOrder, s.HiddenModes)
	}

	data, err := a.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	to := settingsApp(t, `{"edgeDockOff":true}`)
	if _, err := to.restoreSettings(data); err != nil {
		t.Fatal(err)
	}
	if to.modes != a.modes || to.dockOff {
		t.Fatalf("restored order %v shown %v dock off %v", to.modes.ordered(), to.modes.shown(), to.dockOff)
	}

	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	a.modes.move(modeYouTube, 1)
	if got := a.modes.ordered(); !slices.Equal(got, modeLayout{}.ordered()) {
		t.Fatalf("YouTube moved back to its default position: %v", got)
	}
	if order, _ := a.modes.names(); order != nil {
		t.Fatalf("back in appMode's order the settings keep %q", order)
	}
}

// The brand menu and 循环切换模式 (#197) list the modes in the order set,
// without the hidden ones.
func TestModeListsFollowLayout(t *testing.T) {
	a, tt := allModesApp(t)
	a.modes.move(modeHongguo, -1)
	a.modes.move(modeHongguo, -1)
	for _, m := range []appMode{modeTikTok, modeBili, modeXiaohongshu, modeCustomWeb, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive} {
		a.modes.hide(m, true)
	}
	if err := tt.Click("切换模式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	hgItem, okHG := tt.Find("切换到 红果")
	dyItem, okDY := tt.Find("切换到 抖音")
	if _, bili := tt.Find("切换到 哔哩哔哩"); !okHG || !okDY || bili || hgItem.Y >= dyItem.Y {
		t.Fatalf("menu: 红果 %v at %v, 抖音 %v at %v, B站 listed %v", okHG, hgItem.Y, okDY, dyItem.Y, bili)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	var got []appMode
	for range 3 {
		tt.Key(0, ui.KeyM)
		tt.Frame()
		got = append(got, a.mode)
	}
	if want := []appMode{modeHongguo, modeDouyin, modeHongguo}; !slices.Equal(got, want) {
		t.Fatalf("M went %v, want %v", got, want)
	}
}

// 设置 → 模式 (#197) moves a mode up, and keeps the last one shown.
func TestModeSettingsPage(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	tt := newTester(a)
	for _, m := range []appMode{modeTikTok, modeBili, modeXiaohongshu, modeCustomWeb, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive} {
		a.modes.hide(m, true)
	}
	a.openSettings(settingsChannels)
	tt.Frame()
	for _, label := range []string{"红果 上移", "红果 上移", "显示 红果", "显示 抖音"} {
		tvClickScrolled(t, a, tt, label)
		tt.Frame()
	}
	if got := a.modes.ordered()[0]; got != modeHongguo {
		t.Fatalf("上移 left %v first", got)
	}
	if got := a.modes.shown(); !slices.Equal(got, []appMode{modeDouyin}) {
		t.Fatalf("after hiding 红果 and then 抖音, the last shown, the lists show %v; want 抖音 kept", got)
	}
}

// The brand menu ends with 退出软件 (#261), under 分屏 or 退出分屏: the
// frameless window has no close button, and it quits as the tray's 退出 does.
func TestBrandMenuQuits(t *testing.T) {
	t.Parallel()
	for _, split := range []bool{false, true} {
		a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
		a.split.on = split
		quits := 0
		a.quit = func() { quits++ }
		tt := newTester(a)
		if err := tt.Click("切换模式"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		above, _ := tt.Find(onOff(split, "退出分屏", "分屏"))
		quit, ok := tt.Find("退出软件")
		if !ok || quit.Y <= above.Y {
			t.Fatalf("split %v: 退出软件 at %+v, under %+v? texts %q", split, quit, above, tt.Texts())
		}
		if err := tt.Click("退出软件"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if quits != 1 || a.brandMenuOpen {
			t.Fatalf("split %v: quit %d times, menu open %v", split, quits, a.brandMenuOpen)
		}
	}
}

// Production navigation cannot reopen modes left in older saved settings or
// reached through a deep link while their source remains in the repository.
func TestProductionOffersBuiltInPlatformsAndWebTemplate(t *testing.T) {
	a := &app{fourPlatformsOnly: true, mode: modeDouyin}
	for _, old := range []appMode{modeTikTok, modeYouTube, modeRenren, modeTVBox, modeFanqie, modeLive} {
		a.switchMode(old)
		if a.mode != modeDouyin {
			t.Fatalf("unsupported mode %s became active", old)
		}
	}
	for _, tc := range []struct {
		mode appMode
		key  string
	}{
		{modeDouyin, "1"}, {modeBili, "2"}, {modeHongguo, "3"}, {modeXiaohongshu, "4"}, {modeCustomWeb, "5"},
	} {
		if got := modeKeyName(tc.mode); !strings.HasSuffix(got, tc.key) {
			t.Errorf("shortcut for %s = %q, want %s", tc.mode, got, tc.key)
		}
	}
}
