package app

import (
	"fmt"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/rr"

	"github.com/egoist/mygo/ui"
)

func TestDanmakuFieldPruneBounded(t *testing.T) {
	t.Parallel()
	a := &app{}
	var f dmField

	const total = 10000
	list := make([]dy.Danmaku, total)
	for i := range total {
		list[i] = dy.Danmaku{
			At:   time.Duration(i) * 100 * time.Millisecond,
			Text: fmt.Sprintf("弹幕内容-%d", i),
		}
	}

	const flightDur = 8 * time.Second
	for step := 1; step <= total/10; step++ {
		at := time.Duration(step) * time.Second
		flyDanmakuIn(a, &f, list, sameDanmaku, at, 1280, 720, flightDur, dmPointer{})
		if len(f.lane) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.lane) = %d, want <= %d", at, len(f.lane), dmPruneLaneLimit)
		}
		if len(f.group) > dmPruneLaneLimit {
			t.Fatalf("at %v: len(f.group) = %d, want <= %d", at, len(f.group), dmPruneLaneLimit)
		}
		if len(f.repeat) > dmPruneRepeatLimit {
			t.Fatalf("at %v: len(f.repeat) = %d, want <= %d", at, len(f.repeat), dmPruneRepeatLimit)
		}
	}

	// Verify held comments are preserved by prune until released.
	heldDM := dy.Danmaku{At: 0, Text: "悬停保留弹幕"}
	f.lane[heldDM] = 0
	f.group[heldDM] = &dmGroup{d: dmBullet{At: heldDM.At, Text: heldDM.Text}, n: 1}
	f.held = map[any]*dmHeld{heldDM: {since: time.Second, still: true}}
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.lane")
	}
	if _, ok := f.group[heldDM]; !ok {
		t.Fatal("prune removed held comment from f.group")
	}
	delete(f.held, heldDM)
	f.prune(2000*time.Second, flightDur)
	if _, ok := f.lane[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.lane")
	}
	if _, ok := f.group[heldDM]; ok {
		t.Fatal("prune failed to remove expired unheld comment from f.group")
	}
}

func TestBiliLiveDanmakuTrimPrunesField(t *testing.T) {
	t.Parallel()
	a := &app{}
	lp := &biliLivePlayer{
		startedAt: time.Now().Add(-20 * time.Minute),
	}

	const total = biliLiveMaxMessages * 4
	for i := range total {
		// Advance startedAt backwards so each event has a monotonically increasing `at`.
		lp.startedAt = lp.startedAt.Add(-200 * time.Millisecond)
		a.biliHandleLiveEvent(lp, bili.LiveEvent{
			Kind:  bili.LiveEventDanmaku,
			User:  "观众",
			Text:  fmt.Sprintf("直播弹幕-%d", i),
			Color: 0xFFFFFF,
		})
		if i%20 == 0 {
			a.biliLiveFly(lp, 1280, 720, 0, dmPointer{})
		}
	}

	if len(lp.bullets) > biliLiveMaxMessages {
		t.Fatalf("len(lp.bullets) = %d, want <= %d", len(lp.bullets), biliLiveMaxMessages)
	}
	if len(lp.screenDMs) > biliLiveMaxMessages {
		t.Fatalf("len(lp.screenDMs) = %d, want <= %d", len(lp.screenDMs), biliLiveMaxMessages)
	}
	if len(lp.dm.lane) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.lane) = %d, want <= %d", len(lp.dm.lane), biliLiveMaxMessages)
	}
	if len(lp.dm.group) > biliLiveMaxMessages {
		t.Fatalf("len(lp.dm.group) = %d, want <= %d", len(lp.dm.group), biliLiveMaxMessages)
	}
	if len(lp.dm.repeat) > dmPruneRepeatLimit {
		t.Fatalf("len(lp.dm.repeat) = %d, want <= %d", len(lp.dm.repeat), dmPruneRepeatLimit)
	}
}

func TestDanmakuClearCanvasesOnModeSwitchAndStop(t *testing.T) {
	t.Parallel()
	a, _, _ := newBiliTestApp(t, &stubBiliService{})
	seedCaches := func() {
		sh := a.danmakuText("测试弹幕画布释放")
		if a.dmSprites.m == nil {
			a.dmSprites.m = map[any]*dmSprite{}
		}
		a.dmSprites.m[sh] = &dmSprite{sh: sh}
		a.danmakuBadge(2)
		a.danmakuBadge(12)
		if len(a.dmSprites.m) == 0 || len(a.dmBadges) == 0 {
			t.Fatal("failed to seed dmSprites and dmBadges")
		}
	}
	assertCleared := func(what string) {
		t.Helper()
		if len(a.dmSprites.m) != 0 {
			t.Fatalf("%s left %d dmSprites retained", what, len(a.dmSprites.m))
		}
		if len(a.dmBadges) != 0 {
			t.Fatalf("%s left %d dmBadges retained", what, len(a.dmBadges))
		}
	}

	// Direct clearDanmakuCanvases clears both sprites and badges.
	seedCaches()
	a.clearDanmakuCanvases()
	assertCleared("clearDanmakuCanvases")

	// Switching modes clears both sprites and badges.
	seedCaches()
	a.switchMode(modeBili)
	assertCleared("switchMode")

	// Stopping players clears both sprites and badges.
	seedCaches()
	a.biliStopPlayer()
	assertCleared("biliStopPlayer")

	seedCaches()
	a.biliStopLive()
	assertCleared("biliStopLive")

	seedCaches()
	a.rrStopPlayer()
	assertCleared("rrStopPlayer")

	seedCaches()
	a.hgStopPlayer()
	assertCleared("hgStopPlayer")
}

func TestHGFeedReplacementReleasesDanmakuCanvases(t *testing.T) {
	comments := []hg.Danmaku{
		{At: time.Second, Text: "重叠弹幕"},
		{At: 1100 * time.Millisecond, Text: "重叠弹幕"},
	}
	old := &hgPlayer{
		series:   hg.Series{ID: "old"},
		episodes: []hg.Episode{{ID: "old-ep"}},
		feed:     true,
		pl:       players{vp: &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}},
		danmaku:  comments,
	}
	a := withRoots(&app{mode: modeHongguo, pages: []*page{stub("feed", 1)}, hg: &hgApp{player: old}})
	now := time.Now()
	a.now = func() time.Time { return now }
	tt := ui.NewTesterWith(func(c *ui.Context) { a.hgStage(c, a.hg, a.hg.player) }, 640, 360, ui.TesterOptions{Now: now})
	a.now = tt.Now
	sh := a.danmakuText(comments[0].Text)
	badgeKey := dmBadgeKey{n: 2, size: a.danmakuStyle().Size}
	sprite, badge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if sprite == nil || sprite.cv == nil || badge == nil || badge.cv == nil {
		t.Fatal("first drama did not paint sprite and badge canvases")
	}

	a.hgFeedOpen(hg.Series{ID: "next"})
	next := a.hg.player
	if next == old || next.series.ID != "next" || !next.feed {
		t.Fatal("刷剧 did not replace the drama player")
	}
	if len(a.dmSprites.m) != 0 || len(a.dmBadges) != 0 {
		t.Errorf("replacing the drama retained %d sprites and %d badges", len(a.dmSprites.m), len(a.dmBadges))
	}

	next.episodes = []hg.Episode{{ID: "next-ep"}}
	next.pl.vp = &fakeHGVideoPlayer{dur: time.Minute, pos: 2 * time.Second}
	next.danmaku = comments
	tt.Frame()
	newSprite, newBadge := a.dmSprites.m[sh], a.dmBadges[badgeKey]
	if newSprite == nil || newSprite.cv == nil || newSprite.cv == sprite.cv ||
		newBadge == nil || newBadge.cv == nil || newBadge.cv == badge.cv {
		t.Fatal("the new drama did not paint with fresh sprite and badge canvases")
	}
}

// delayedSeekPlayer keeps the pre-seek clock visible until the test completes the seek.
type delayedSeekPlayer struct{ fakeHGVideoPlayer }

func (p *delayedSeekPlayer) Seek(target time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seeks = append(p.seeks, target)
	p.seeking = true
}

func (p *delayedSeekPlayer) completeSeek() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pos = p.seeks[len(p.seeks)-1]
	p.seeking = false
}

func TestLongVideoReplayResetsDanmakuLanes(t *testing.T) {
	const end = 12 * time.Minute
	opening := dy.Danmaku{At: time.Second, Text: "片头弹幕"}
	comments := []dy.Danmaku{opening}
	for i := range dmLanesMax {
		comments = append(comments, dy.Danmaku{At: end - time.Second, Text: fmt.Sprintf("片尾弹幕-%d", i)})
	}

	for _, name := range []string{"Bilibili", "Hongguo", "Renren"} {
		t.Run(name, func(t *testing.T) {
			vp := &delayedSeekPlayer{fakeHGVideoPlayer: fakeHGVideoPlayer{dur: end}}
			a := withRoots(&app{pages: []*page{stub("feed", 1)}, dmMergeOff: true})
			var dm *dmField
			var replay func()
			var stage func(*ui.Context)
			switch name {
			case "Bilibili":
				bp := &biliPlayer{video: bili.Video{BVID: "BV1replay"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					bp.danmaku = append(bp.danmaku, bili.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.bili = modeBili, &biliApp{player: bp}
				dm, replay = &bp.dm, a.biliTogglePlay
				stage = func(c *ui.Context) { a.biliStage(c, a.bili, bp, false) }
			case "Hongguo":
				hp := &hgPlayer{episodes: []hg.Episode{{ID: "ep1"}}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					hp.danmaku = append(hp.danmaku, hg.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.hg = modeHongguo, &hgApp{player: hp}
				dm, replay = &hp.dm, a.hgTogglePlay
				stage = func(c *ui.Context) { a.hgStage(c, a.hg, hp) }
			case "Renren":
				rp := &rrPlayer{drama: rr.Drama{ID: "rr1"}, pl: players{vp: vp}, finished: true, paused: true}
				for _, d := range comments {
					rp.danmaku = append(rp.danmaku, rr.Danmaku{At: d.At, Text: d.Text})
				}
				a.mode, a.rr = modeRenren, &rrApp{player: rp}
				dm, replay = &rp.dm, a.rrTogglePlay
				stage = func(c *ui.Context) { a.rrStage(c, a.rr, rp, false) }
			}

			now := time.Now()
			a.now = func() time.Time { return now }
			tt := ui.NewTesterWith(stage, 640, 360, ui.TesterOptions{Now: now})
			a.now = tt.Now
			vp.setPos(end)
			tt.Frame()
			if dm.lanes == 0 {
				t.Fatal("ending danmaku never laid out")
			}
			for lane, tail := range dm.tail[:dm.lanes] {
				if !tail.used || tail.at != end-time.Second {
					t.Fatalf("closing comments did not fill lane %d", lane)
				}
			}

			replay()
			if !vp.Seeking() || vp.Position() != end || len(vp.seeks) != 1 || vp.seeks[0] != 0 {
				t.Fatal("replay did not start a pending seek from the end to zero")
			}
			tt.Frame() // The old position is still visible when the overlay paints.
			vp.completeSeek()
			tt.Frame()
			vp.setPos(2 * time.Second)
			tt.Frame()

			lane, placed := dm.lane[opening]
			withDanmaku := tt.Image()
			a.dmOff = true
			tt.Frame()
			withoutDanmaku := tt.Image()
			pixels := 0
			laneY := dmTop + max(0, lane)*a.dmLaneHeight()
			for y := laneY; y < laneY+a.dmLaneHeight(); y++ {
				for x := 0; x < withDanmaku.Bounds().Dx(); x++ {
					if withDanmaku.RGBAAt(x, y) != withoutDanmaku.RGBAAt(x, y) {
						pixels++
					}
				}
			}
			if !placed || lane < 0 || lane >= dm.lanes || pixels == 0 {
				t.Fatalf("opening danmaku after replay: placed=%v lane=%d painted pixels=%d", placed, lane, pixels)
			}
			t.Logf("opening danmaku after replay: lane=%d painted pixels=%d", lane, pixels)
		})
	}
}

func TestDanmakuColorSpritesAndSameColorCount(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeOff: true}
	var f dmField

	// 0 and 0xffffff normalize to the exact same default white sprite cache key.
	whiteBullets := []dmBullet{
		{At: 0, Text: "默认白弹幕", Color: 0, Seq: 1},
		{At: 0, Text: "默认白弹幕", Color: 0xffffff, Seq: 2},
	}
	ttWhite := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-white-key", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return flyDanmakuBullets(a, &f, whiteBullets, 2*time.Second, w, h, pt)
			})
		})
	}, 800, 200)
	_ = ttWhite.Image()
	shWhite := a.danmakuText("默认白弹幕")
	if danmakuSpriteCacheKey(shWhite, 0) != danmakuSpriteCacheKey(shWhite, 0xffffff) {
		t.Fatal("expected Color 0 and 0xffffff to share the default white cache key")
	}
	if len(a.dmSprites.m) != 1 || a.dmSprites.m[shWhite] == nil {
		t.Fatalf("expected 1 shared white sprite in cache, got %d", len(a.dmSprites.m))
	}

	// Distinct RGB colors generate distinct sprite keys and render non-white RGB fills.
	a.clearDanmakuCanvases()
	f = dmField{}
	colored := []dmBullet{
		{At: 0, Text: "彩色弹幕渲染", Color: 0xffffff, Seq: 1},
		{At: 0, Text: "彩色弹幕渲染", Color: 0xff4d4f, Seq: 2},
		{At: 0, Text: "彩色弹幕渲染", Color: 0x38bdf8, Seq: 3},
	}
	ttColor := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
			a.danmakuLayer(c, "dm-rgb", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
				return flyDanmakuBullets(a, &f, colored, 2*time.Second, w, h, pt)
			})
		})
	}, 800, 220)
	img := ttColor.Image()
	shColor := a.danmakuText("彩色弹幕渲染")
	kWhite := danmakuSpriteCacheKey(shColor, 0)
	kRed := danmakuSpriteCacheKey(shColor, 0xff4d4f)
	kBlue := danmakuSpriteCacheKey(shColor, 0x38bdf8)
	if kWhite == kRed || kWhite == kBlue || kRed == kBlue {
		t.Fatalf("expected distinct sprite keys: white=%v red=%v blue=%v", kWhite, kRed, kBlue)
	}
	if len(a.dmSprites.m) != 3 || a.dmSprites.m[kWhite] == nil || a.dmSprites.m[kRed] == nil || a.dmSprites.m[kBlue] == nil {
		t.Fatalf("expected 3 cached color sprites, got %d", len(a.dmSprites.m))
	}

	scale := float32(img.Bounds().Dx()) / 800
	laneH := a.dmLaneHeight()
	countBand := func(lane int) (whitePx, redPx, bluePx int) {
		y0 := int(float32(dmTop+lane*laneH) * scale)
		y1 := min(img.Bounds().Dy(), int(float32(dmTop+(lane+1)*laneH)*scale))
		for y := y0; y < y1; y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				px := img.RGBAAt(x, y)
				switch {
				case px.R > 210 && px.G > 210 && px.B > 210:
					whitePx++
				case px.R > 190 && px.G < 120 && px.B < 120:
					redPx++
				case px.B > 190 && px.G > 130 && px.R < 100:
					bluePx++
				}
			}
		}
		return
	}
	if w0, r0, b0 := countBand(0); w0 == 0 || r0 != 0 || b0 != 0 {
		t.Fatalf("lane 0 (white): white=%d red=%d blue=%d", w0, r0, b0)
	}
	if w1, r1, _ := countBand(1); r1 == 0 || w1 != 0 {
		t.Fatalf("lane 1 (0xff4d4f): expected red text without white fill, got red=%d white=%d", r1, w1)
	}
	if w2, _, b2 := countBand(2); b2 == 0 || w2 != 0 {
		t.Fatalf("lane 2 (0x38bdf8): expected sky-blue text without white fill, got blue=%d white=%d", b2, w2)
	}

	// When dmMergeText (同色括号) is active, the "(3)" suffix inherits the bullet's RGB color.
	countRedPixels := func(bullets []dmBullet) (redPx, whitePx int) {
		ma := &app{dmMergeText: true}
		var mf dmField
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Children(func() {
				ma.danmakuLayer(c, "dm-merge-rgb", false, func(w, h float32, _ time.Duration, pt dmPointer) ([]dmFlying, time.Duration) {
					return flyDanmakuBullets(ma, &mf, bullets, 2*time.Second, w, h, pt)
				})
			})
		}, 800, 140)
		mimg := tt.Image()
		for i := 0; i < len(mimg.Pix); i += 4 {
			r, g, b := mimg.Pix[i], mimg.Pix[i+1], mimg.Pix[i+2]
			if r > 190 && g < 120 && b < 120 {
				redPx++
			} else if r > 210 && g > 210 && b > 210 {
				whitePx++
			}
		}
		return
	}
	mergedRed := []dmBullet{
		{At: 0, Text: "高能", Color: 0xff4d4f, Seq: 1},
		{At: 100 * time.Millisecond, Text: "高能", Color: 0xff4d4f, Seq: 2},
		{At: 200 * time.Millisecond, Text: "高能", Color: 0xff4d4f, Seq: 3},
	}
	singleRedPx, _ := countRedPixels(mergedRed[:1])
	mergedRedPx, mergedWhitePx := countRedPixels(mergedRed)
	if mergedRedPx <= singleRedPx*6/5 || mergedWhitePx != 0 {
		t.Fatalf("expected colored 同色括号 count pixels: singleRed=%d mergedRed=%d white=%d", singleRedPx, mergedRedPx, mergedWhitePx)
	}
}

func TestDanmakuIdenticalAtDistinctSeqNoCollision(t *testing.T) {
	t.Parallel()
	bullets := []dmBullet{
		{At: time.Second, Text: "666", Color: 0xff4d4f, Seq: 1},
		{At: time.Second, Text: "666", Color: 0x38bdf8, Seq: 2},
	}

	// Merge off: both identical-"666" bullets at the exact same At appear on separate lanes.
	aOff := &app{dmMergeOff: true}
	var fOff dmField
	flyingOff, _ := flyDanmakuBullets(aOff, &fOff, bullets, 2*time.Second, 1280, 720, dmPointer{})
	if len(flyingOff) != 2 {
		t.Fatalf("merge off: got %d flying bullets, want 2: %+v", len(flyingOff), flyingOff)
	}
	if flyingOff[0].y == flyingOff[1].y {
		t.Fatalf("merge off: identical-At bullets collided on y=%v", flyingOff[0].y)
	}
	flyingOffLater, _ := flyDanmakuBullets(aOff, &fOff, bullets, 3*time.Second, 1280, 720, dmPointer{})
	if len(flyingOffLater) != 2 || flyingOffLater[0].y != flyingOff[0].y || flyingOffLater[1].y != flyingOff[1].y {
		t.Fatalf("merge off later frame lost separate lanes: %+v", flyingOffLater)
	}

	// Merge on: identical-"666" bullets at the exact same At fold cleanly into ×2.
	aOn := &app{dmMergeOff: false}
	var fOn dmField
	flyingOn, _ := flyDanmakuBullets(aOn, &fOn, bullets, 2*time.Second, 1280, 720, dmPointer{})
	if len(flyingOn) != 1 || flyingOn[0].n != 2 {
		t.Fatalf("merge on: got %+v, want 1 folded bullet with n=2", flyingOn)
	}

	// Bilibili live apply preserves monotonic Seq, Color, and Mode.
	lp := &biliLivePlayer{startedAt: time.Now().Add(-2 * time.Second)}
	aOff.biliLiveApply(lp, bili.Danmaku{At: time.Second, Mode: 5, Color: 0xff4d4f, Text: "666"})
	aOff.biliLiveApply(lp, bili.Danmaku{At: time.Second, Mode: 5, Color: 0x38bdf8, Text: "666"})
	if len(lp.bullets) != 2 || lp.bullets[0].Seq == lp.bullets[1].Seq || lp.bullets[0].Mode != 5 || lp.bullets[0].Color != 0xff4d4f {
		t.Fatalf("biliLiveApply bullets = %+v", lp.bullets)
	}
}

func TestDanmakuPinnedTopAndBottomLanes(t *testing.T) {
	t.Parallel()
	a := &app{dmMergeOff: true}
	var f dmField
	bullets := []dmBullet{
		{At: time.Second, Text: "顶部置顶公告一", Mode: 5, Seq: 1},
		{At: 1500 * time.Millisecond, Text: "顶部置顶公告二", Mode: 5, Seq: 2},
		{At: time.Second, Text: "底部置顶字幕一", Mode: 4, Seq: 3},
		{At: 1500 * time.Millisecond, Text: "底部置顶字幕二", Mode: 4, Seq: 4},
		{At: time.Second, Text: "正常向右向左滚动弹幕", Mode: 1, Seq: 5},
	}

	bySeq := func(at time.Duration) map[uint64]dmFlying {
		flying, _ := flyDanmakuBulletsIn(a, &f, bullets, at, 1280, 720, 8*time.Second, dmPointer{})
		m := make(map[uint64]dmFlying, len(flying))
		for _, fl := range flying {
			m[fl.bullet.Seq] = fl
		}
		return m
	}

	f1 := bySeq(1600 * time.Millisecond)
	f2 := bySeq(2800 * time.Millisecond)
	f3 := bySeq(4900 * time.Millisecond)
	if len(f1) != 5 || len(f2) != 5 {
		t.Fatalf("expected all 5 bullets active during dwell window: at 1.6s=%d at 2.8s=%d", len(f1), len(f2))
	}

	for _, seq := range []uint64{1, 2, 3, 4} {
		wantX := (1280 - a.danmakuText(f1[seq].bullet.Text).w) / 2
		if f1[seq].x != wantX || f2[seq].x != wantX {
			t.Fatalf("seq %d moved horizontally: x(1.6s)=%v x(2.8s)=%v want=%v", seq, f1[seq].x, f2[seq].x, wantX)
		}
	}
	// Top pinned stacks downward from dmTop; scrolling bullet also gets top scrolling lane independently.
	if f1[1].y != float32(dmTop) || f1[2].y <= f1[1].y || f1[5].y != float32(dmTop) {
		t.Fatalf("unexpected top/scroll y layout: top1=%v top2=%v scroll=%v", f1[1].y, f1[2].y, f1[5].y)
	}
	// Bottom pinned sits near bottom of frame and stacks upward.
	if f1[3].y < 720/2 || f1[4].y >= f1[3].y {
		t.Fatalf("unexpected bottom pinned y layout: bot1=%v bot2=%v", f1[3].y, f1[4].y)
	}
	// Scrolling bullet moves right-to-left over time.
	if !(f3[5].x < f2[5].x && f2[5].x < f1[5].x) {
		t.Fatalf("scrolling bullet did not move left: %v -> %v -> %v", f1[5].x, f2[5].x, f3[5].x)
	}
	// At 5.1s (4.1s after At=1s), the 4s dwell of seq 1 and seq 3 has expired while seq 2, 4 (At=1.5s) and scrolling seq 5 remain.
	f4 := bySeq(5100 * time.Millisecond)
	if _, ok := f4[1]; ok {
		t.Fatalf("top pinned seq 1 lingered past 4s dwell: %+v", f4[1])
	}
	if _, ok := f4[3]; ok {
		t.Fatalf("bottom pinned seq 3 lingered past 4s dwell: %+v", f4[3])
	}
	if _, ok := f4[2]; !ok {
		t.Fatal("top pinned seq 2 (age 3.6s) disappeared early")
	}
	if _, ok := f4[4]; !ok {
		t.Fatal("bottom pinned seq 4 (age 3.6s) disappeared early")
	}
	if _, ok := f4[5]; !ok {
		t.Fatal("scrolling seq 5 (age 4.1s of 8s) disappeared early")
	}
}

func TestLiveChatDrawerHeadless(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("feed", 1)}})
	var (
		list    ui.ListState
		draft   string
		box     ui.Handle
		sent    []string
		canSend = true
		hint    = "当前平台暂不支持发送弹幕"
		closed  bool
	)
	items := []liveChatItem{
		{Key: 1, Kind: liveChatMessage, Badge: "粉丝团", BadgeColor: 0x38bdf8, User: "阿珍", UserColor: 0xf472b6, Text: "彩色弹幕来了", Color: 0x4ade80},
		{Key: 2, Kind: liveChatGift, User: "阿强", GiftName: "小电视飞船", GiftNum: 2},
		{Key: 3, Kind: liveChatSuperChat, User: "榜一大哥", Text: "今晚冲上国服第一", Price: 100},
		{Key: 4, Kind: liveChatMessage, User: "斗鱼水友", Text: "[SC] 跨平台醒目留言"},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		a.liveChatDrawer(c, liveChatDrawerSpec{
			Key:          "test-live-chat",
			Connected:    true,
			OnlineLabel:  "人气 8.8万",
			OnClose:      func() { closed = true },
			List:         &list,
			Items:        items,
			CanSend:      func() bool { return canSend },
			OnSend:       func() { sent = append(sent, draft); draft = "" },
			Draft:        &draft,
			Input:        &box,
			ReadOnlyHint: hint,
		})
	}, 360, 560)
	tt.Frame()

	for _, want := range []string{
		"直播互动",
		"弹幕已连接",
		"人气 8.8万",
		"彩色弹幕来了",
		"阿强 投喂了 小电视飞船 ×2",
		"榜一大哥",
		"SC ¥100",
		"今晚冲上国服第一",
		"斗鱼水友",
		"[SC]",
		"跨平台醒目留言",
	} {
		if !tt.HasText(want) {
			t.Fatalf("drawer missing %q in texts %q", want, tt.Texts())
		}
	}

	if err := tt.Click("直播弹幕输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Type("前排打卡")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(sent) != 1 || sent[0] != "前排打卡" || draft != "" {
		t.Fatalf("composer send: sent=%q draft=%q", sent, draft)
	}

	// Read-only platform mode hides composer input/button and displays hint.
	canSend = false
	tt.Frame()
	if _, ok := tt.Access("发送"); ok {
		t.Fatal("expected send button hidden when CanSend() is false")
	}
	if !tt.HasText("当前平台暂不支持发送弹幕") {
		t.Fatalf("expected read-only hint in %q", tt.Texts())
	}

	// Empty hint hides the bottom bar completely; close button triggers OnClose.
	hint = ""
	tt.Frame()
	if tt.HasText("当前平台暂不支持发送弹幕") {
		t.Fatal("expected read-only hint hidden when ReadOnlyHint is empty")
	}
	if err := tt.Click("收起互动栏"); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("expected close button to invoke OnClose")
	}
}
