package app

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"douyin/internal/bili"

	"github.com/egoist/mygo/ui"
)

func TestBiliWatchImmersiveToggleAndDockHide(t *testing.T) {
	t.Parallel()
	var (
		mu        sync.Mutex
		laterBVID string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 1, Name: "测试号"},
		addWatchLaterFn: func(_ context.Context, bvid string) error {
			mu.Lock()
			laterBVID = bvid
			mu.Unlock()
			return nil
		},
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	a, tt := newBiliPlayingApp(t, svc)
	a.settingsFile = cfgPath
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{
			AID: 300, BVID: bvid, CID: 3001,
			Title:    "沉浸布局测试片",
			Desc:     "这是第一行简介\n这是第二行简介\n这是第三行简介\n这是第四行简介\n这是第五行简介",
			Duration: 10 * time.Minute,
			Owner:    bili.Author{MID: 9, Name: "央视新闻"},
			Stat:     bili.Stat{View: 202000, Danmaku: 947, Like: 10000, Coin: 573, Favorite: 1709},
		}
		return bili.VideoDetail{
			Video: v,
			Pages: []bili.Page{{CID: 3001, Index: 1, Duration: 10 * time.Minute}},
			Tags:  []string{"世界周刊", "国际观察"},
		}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "detail loaded", func() bool { return tt.HasText("沉浸布局测试片") && tt.HasText("世界周刊") })

	// Wide 1920x1080 in default classic mode keeps dock visible and uses wide watch inset
	// (no legacy 1500px centered wings), while leaving biliPageInset untouched.
	if got := biliPageInset(2560); got <= 400 {
		t.Fatalf("biliPageInset(2560) = %v, expected legacy cap preserved", got)
	}
	tt.SetSize(1920, 1080)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock visible in classic watch mode")
	}
	classicDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatalf("classic danmaku input missing")
	}
	if classicDm.Bounds.X > 320 {
		t.Fatalf("classic watch mode still overly inset at X=%v", classicDm.Bounds.X)
	}

	// Switch to immersive layout via top-bar segmented pill.
	if err := tt.Click("沉浸布局"); err != nil {
		t.Fatalf("click 沉浸布局: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !a.biliImmersiveWatch() {
		t.Fatalf("biliWatchLayout = %q, want immersive", a.biliWatchLayout)
	}
	// Left dock is auto-hidden in immersive watch mode, letting the stage & danmaku bar
	// reclaim the left edge and stretch taller down to the bottom of the window.
	if _, ok := tt.Access("首页"); ok {
		t.Fatalf("left dock should hide in immersive watch mode")
	}
	immDm, ok := tt.Access("弹幕输入框")
	if !ok {
		t.Fatalf("immersive danmaku input missing")
	}
	if immDm.Bounds.X >= classicDm.Bounds.X {
		t.Fatalf("immersive mode should reclaim left dock space: immX=%v classicX=%v", immDm.Bounds.X, classicDm.Bounds.X)
	}
	if immDm.Bounds.Y <= classicDm.Bounds.Y+40 {
		t.Fatalf("immersive stage should sit taller above bottom danmaku bar: immY=%v classicY=%v", immDm.Bounds.Y, classicDm.Bounds.Y)
	}

	// #295: the side panel opens on 评论 with no meta block over it; the title
	// shows once, in the top bar. 详情 holds the actions, synopsis and tags.
	if a.bili.player.drawerTab != biliDrawerTabComments {
		t.Fatalf("immersive panel opens on tab %d, want 评论", a.bili.player.drawerTab)
	}
	if n := countText(tt, "沉浸布局测试片"); n != 1 {
		t.Fatalf("immersive title shown %d times, want 1 (the top bar): %q", n, tt.Texts())
	}
	if _, ok := tt.Access("稍后再看"); ok {
		t.Fatal("稍后再看 shows over the comments, want it in 详情")
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("click 详情: %v", err)
	}
	tt.Frame()
	if n := countText(tt, "沉浸布局测试片"); n != 2 {
		t.Fatalf("详情 with the top bar shows the title %d times, want 2", n)
	}
	if !tt.HasText("世界周刊") {
		t.Fatalf("详情 has no tags: %q", tt.Texts())
	}
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatalf("immersive sidebar 稍后再看 click failed: %v", err)
	}
	waitUntil(t, a, tt, "watch later added from immersive sidebar", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return laterBVID != ""
	})
	if err := tt.Click("展开"); err != nil {
		t.Fatalf("immersive 展开 click failed: %v", err)
	}
	tt.Frame()
	if !a.bili.player.descOpen {
		t.Fatalf("expected immersive 简介 to expand on click")
	}

	// Portrait / commentsBelow (#207) hides the layout toggle and preserves the left dock.
	a.commentsBelow = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("沉浸布局"); ok {
		t.Fatalf("expected layout toggle hidden when commentsBelow is enabled")
	}
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock kept visible when commentsBelow is enabled")
	}
	a.commentsBelow = false
	tt.Frame()
	tt.Frame()

	// Closing the sidebar keeps the title accessible in the top bar and exposes 展开侧栏 in the danmaku bar.
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatalf("收起侧栏 failed: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.bili.player.drawerOpen {
		t.Fatalf("expected sidebar closed")
	}
	if !tt.HasText("沉浸布局测试片") {
		t.Fatalf("expected top bar fallback title when immersive sidebar is closed")
	}
	if err := tt.Click("展开侧栏"); err != nil {
		t.Fatalf("展开侧栏 from danmaku bar failed: %v", err)
	}
	tt.Frame()
	if !a.bili.player.drawerOpen {
		t.Fatalf("expected sidebar reopened")
	}

	// Layout choice persists through settings save/reload.
	if err := a.flushSettings(); err != nil {
		t.Fatalf("flushSettings: %v", err)
	}
	reloaded := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16)})
	reloaded.loadSettings(cfgPath)
	if !reloaded.biliImmersiveWatch() {
		t.Fatalf("reloaded biliWatchLayout = %q, want immersive", reloaded.biliWatchLayout)
	}

	// Clicking 经典布局 restores classic mode and brings back the left dock.
	if err := tt.Click("经典布局"); err != nil {
		t.Fatalf("click 经典布局: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.biliImmersiveWatch() {
		t.Fatalf("expected classic layout restored")
	}
	if _, ok := tt.Access("首页"); !ok {
		t.Fatalf("expected left dock restored in classic mode")
	}
	// Classic has no 详情: the panel left on it falls back to 评论, under the UP card.
	if a.bili.player.drawerTab != biliDrawerTabComments {
		t.Fatalf("classic panel on tab %d, want 评论", a.bili.player.drawerTab)
	}
	if _, ok := tt.Access("详情"); ok {
		t.Fatal("classic panel shows 详情")
	}
	if _, ok := tt.Access("相关推荐"); !ok {
		t.Fatalf("classic panel lost 相关推荐: %q", tt.Texts())
	}
}

func countText(tt interface{ Texts() []string }, want string) int {
	n := 0
	for _, s := range tt.Texts() {
		if s == want {
			n++
		}
	}
	return n
}

// #295: in 沉浸 the panel's five tabs and its × sit on one line inside the
// narrowest panel, 选集 among them for a video in parts.
func TestBiliImmersiveTabsFitThePanel(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "分P沉浸测试", Duration: time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Part: "上"}, {CID: 3002, Index: 2, Part: "下"}}}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "parts loaded", func() bool { return len(a.bili.player.detail.Pages) == 2 })
	a.bili.player.comments.total = 12345
	a.biliWatchLayout = "immersive"
	tt.SetSize(1100, 760) // sideW's narrowest panel, 340
	tt.Frame()
	tt.Frame()
	const winW = 1100
	left, right := float32(winW-14-sideW(winW)), float32(winW-14) // the row's right padding
	close, ok := tt.Access("收起侧栏")
	if !ok {
		t.Fatalf("no × on the immersive tabs: %q", tt.Texts())
	}
	lineY := close.Bounds.Y + close.Bounds.H/2
	for _, name := range []string{"详情", "选集 2", "评论 1.2万", "推荐", "弹幕", "收起侧栏"} {
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%s missing from the immersive tabs: %q", name, tt.Texts())
		}
		b := ai.Bounds
		if b.X < left || b.X+b.W > right+0.5 || b.Y > lineY || b.Y+b.H < lineY {
			t.Fatalf("%s at %+v, off the panel's tab line (x %v..%v, y %v)", name, b, left, right, lineY)
		}
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.bili.player.drawerOpen {
		t.Fatal("× left the panel open")
	}
}

// #296: out of 网页全屏 the bar under the video has no 收起栏 / 展开栏 (the
// panel's × and 展开侧栏 under the video do that); in it, the bar keeps it.
func TestBiliBarDrawerToggleOnlyInTheater(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	waitUntil(t, a, tt, "stream", func() bool { return a.bili.player.pl.vp != nil })
	a.bili.player.paused = true // the bar stays
	tt.SetSize(1400, 860)
	for _, immersive := range []string{"", "immersive"} {
		a.biliWatchLayout = immersive
		a.bili.player.drawerOpen = true
		tt.Frame()
		tt.Frame()
		if _, ok := tt.Access("切换侧栏"); ok {
			t.Fatalf("layout %q: the bar has 收起栏 beside the panel's ×", immersive)
		}
		if err := tt.Click("收起侧栏"); err != nil {
			t.Fatalf("layout %q: %v", immersive, err)
		}
		tt.Frame()
		if _, ok := tt.Access("切换侧栏"); ok {
			t.Fatalf("layout %q: the bar has 展开栏 with the panel closed", immersive)
		}
		openBtn, ok := tt.Access("展开侧栏")
		if !ok {
			t.Fatalf("layout %q: 展开侧栏 missing", immersive)
		}
		dmIn, ok := tt.Access("弹幕输入框")
		if !ok {
			t.Fatalf("layout %q: 弹幕输入框 missing", immersive)
		}
		openMid := openBtn.Bounds.Y + openBtn.Bounds.H/2
		dmMid := dmIn.Bounds.Y + dmIn.Bounds.H/2
		if dy := openMid - dmMid; dy < -4 || dy > 4 || openBtn.Bounds.X <= dmIn.Bounds.X {
			t.Fatalf("layout %q: 展开侧栏 (%+v) should sit beside 弹幕输入框 (%+v) in the danmaku bar", immersive, openBtn.Bounds, dmIn.Bounds)
		}
		if err := tt.Click("展开侧栏"); err != nil {
			t.Fatalf("layout %q: %v", immersive, err)
		}
		tt.Frame()
		if !a.bili.player.drawerOpen {
			t.Fatalf("layout %q: 展开侧栏 left the panel closed", immersive)
		}
	}
	a.theater = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("切换侧栏"); !ok {
		t.Fatal("网页全屏's bar lost 收起栏")
	}
}

// biliPipApp is a B 站 video in two parts playing at 10s, its bullet comments
// due then, as 小窗 is to take it.
func biliPipApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 300, BVID: bvid, CID: 3001, Title: "小窗测试片", Duration: 3 * time.Minute}
		return bili.VideoDetail{Video: v, Pages: []bili.Page{{CID: 3001, Index: 1, Part: "上", Duration: 3 * time.Minute}, {CID: 3002, Index: 2, Part: "下", Duration: 3 * time.Minute}}}, nil
	}
	a.biliLoadDetail(a.bili.player)
	waitUntil(t, a, tt, "parts and stream", func() bool {
		bp := a.bili.player
		return len(bp.detail.Pages) == 2 && bp.pl.vp != nil && !bp.loading
	})
	biliAt(a.bili.player, 10*time.Second)
	return a, tt
}

func biliAt(bp *biliPlayer, at time.Duration) {
	fp := bp.pl.vp.(*fakeHGVideoPlayer)
	fp.mu.Lock()
	fp.pos, fp.playing = at, true
	fp.mu.Unlock()
	bp.paused, bp.dmLoading, bp.dmLoaded = false, false, true
	bp.danmaku = []bili.Danmaku{{At: 9500 * time.Millisecond, Text: "前方高能"}, {At: 9800 * time.Millisecond, Text: "好看"}}
	bp.dm = dmField{}
}

// #297: the bar's 小窗 takes the video there, with its progress, 上一集 and
// 下一集 for a video in parts, and its bullet comments, which the main
// window, showing 小窗播放中, flies no more; 下一集 keeps 小窗 open.
func TestBiliPipPlaysTheVideo(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	bp := a.bili.player
	bp.paused = true // the bar stays
	tt.Frame()
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("小窗: %v", err)
	}
	if !a.pipOn {
		t.Fatal("小窗 did not open")
	}
	biliAt(bp, 10*time.Second)
	tt.Frame()
	if !tt.HasText("小窗播放中") {
		t.Fatalf("the main window shows no 小窗播放中: %q", tt.Texts())
	}
	if _, ok := tt.Access("旋转画面"); ok {
		t.Fatal("旋转画面 over 小窗播放中")
	}
	if n := len(bp.dm.lane); n != 0 {
		t.Fatalf("the main window flies %d comments with 小窗 on", n)
	}

	pt := newPipTester(a, 480, 270)
	pt.Move(240, 100)
	pt.Frame()
	if n := len(bp.dm.lane); n != 2 {
		t.Fatalf("小窗 flies %d comments, want 2", n)
	}
	if !pt.HasText("小窗测试片 · P1") {
		t.Fatalf("小窗's title: %q", pt.Texts())
	}
	if _, ok := pt.Find("进度"); !ok {
		t.Fatalf("no progress in 小窗: %q", pt.Texts())
	}
	if ai, ok := pt.Access("上一集"); !ok || !ai.Disabled {
		t.Fatalf("上一集 on P1: %+v, found %v", ai, ok)
	}
	if err := pt.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	if !bp.paused {
		t.Fatal("小窗's 暂停 left the video playing")
	}
	if err := pt.Click("下一集"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if a.bili.player.partIdx != 1 || !a.pipOn {
		t.Fatalf("下一集: part %d, 小窗 %v", a.bili.player.partIdx, a.pipOn)
	}
	if a.bili.player.pl.vp == nil && !pt.HasText("正在解析 B 站播放流…") {
		t.Fatalf("小窗 loading P2: %q", pt.Texts())
	}
	waitUntil(t, a, tt, "P2 streams", func() bool { return a.bili.player.pl.vp != nil && !a.bili.player.loading })
	pt.Frame()
	if !pt.HasText("小窗测试片 · P2") || pt.HasText("在主窗口里选一个视频播放") {
		t.Fatalf("小窗 on P2: %q", pt.Texts())
	}

	if err := tt.Click("回到这里播放"); err != nil {
		t.Fatal(err)
	}
	if a.pipOn {
		t.Fatal("回到这里播放 left 小窗 open")
	}
}

// #297: with the main window minimized under 小窗, the video moves on to its
// next part as one ends, as its stage would.
func TestBiliPipFollowsWhileMinimized(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	a.setPip(true)
	bp := a.bili.player
	biliAt(bp, bp.duration())
	a.followVideo()
	if !bp.finished {
		t.Fatal("followVideo did not see P1 end")
	}
	waitUntil(t, a, tt, "P2 under 小窗", func() bool { return a.bili.player.partIdx == 1 && a.pipOn })
}

// #297: 小窗 closes as the player goes (back, another mode), and 自动小窗播放
// takes a B 站 video there as the user leaves the app.
func TestBiliPipLeavesWithThePlayer(t *testing.T) {
	t.Parallel()
	a, tt := biliPipApp(t)
	a.blurAction = blurPip
	a.leftApp()
	if !a.pipOn {
		t.Fatal("left the app with 自动小窗播放, 小窗 did not open")
	}
	a.cameBack()
	if a.pipOn {
		t.Fatal("came back, 小窗 stays")
	}

	a.setPip(true)
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.pipOn {
		t.Fatal("back from the player, 小窗 stays")
	}

	a.biliOpenVideo(bili.Video{AID: 301, BVID: "BV1cm0000002", CID: 3011, Title: "第二个", Duration: time.Minute})
	tt.Frame()
	a.setPip(true)
	a.switchMode(modeDouyin)
	if a.pipOn {
		t.Fatal("left B 站, 小窗 stays")
	}
}

// #297: a live room plays in 小窗 too, with its bullet comments and no
// progress or episodes; leaving the room closes it.
func TestBiliLivePip(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.livePlayURLFn = func(_ context.Context, roomID int64, _ int) (bili.LivePlayback, error) {
		return bili.LivePlayback{RoomID: roomID, LiveStatus: 1, Quality: 10000, QualityLabel: "原画", URLs: []string{"https://live.example/a.flv"}}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "深夜电台", UName: "主播"})
	waitUntil(t, a, tt, "live playing", func() bool { return a.bili.live != nil && a.bili.live.pl.vp != nil && !a.bili.live.loading })
	lp := a.bili.live
	lp.paused = true // the bar stays
	tt.SetSize(1400, 860)
	tt.Frame()
	if _, ok := tt.Access("切换侧栏"); ok {
		t.Fatal("#296: the live bar has 收起栏 out of 网页全屏")
	}
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("live 小窗: %v", err)
	}
	if !a.pipOn {
		t.Fatal("live 小窗 did not open")
	}
	lp.paused = false
	lp.startedAt = time.Now().Add(-10 * time.Second)
	lp.screenDMs = []bili.Danmaku{{At: 9500 * time.Millisecond, Text: "晚上好"}}
	lp.dm = dmField{}
	tt.Frame()
	if !tt.HasText("小窗播放中") || len(lp.dm.lane) != 0 {
		t.Fatalf("main window under live 小窗: %d comments, %q", len(lp.dm.lane), tt.Texts())
	}
	pt := newPipTester(a, 480, 270)
	pt.Move(240, 100)
	pt.Frame()
	if len(lp.dm.lane) != 1 || !pt.HasText("深夜电台") {
		t.Fatalf("live 小窗: %d comments, %q", len(lp.dm.lane), pt.Texts())
	}
	for _, gone := range []string{"进度", "上一集", "下一集"} {
		if _, ok := pt.Access(gone); ok {
			t.Fatalf("live 小窗 has %s", gone)
		}
	}
	if err := pt.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	if !lp.paused {
		t.Fatal("live 小窗's 暂停 left it playing")
	}
	a.biliPop()
	if a.pipOn {
		t.Fatal("left the live room, 小窗 stays")
	}
}
