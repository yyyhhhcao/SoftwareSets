package app

import (
	"fmt"
	"math"
	"testing"
)

func TestFourPlatformSplitAlignsHeadersAndNavigatesIndependently(t *testing.T) {
	for _, width := range []int{1480, 1100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a, tt, _, _, _ := newSplitPickerEnv(t)
			a.fourPlatformsOnly = true
			tt.SetSize(width, 820)
			tt.Frame()
			tt.Frame()
			main, ok := tt.Find("切换模式")
			if !ok {
				t.Fatal("main switch missing")
			}
			side, ok := tt.Find("副栏模式")
			if !ok {
				t.Fatal("side switch missing")
			}
			if math.Abs(float64(main.Y-side.Y)) > 1 || main.H != side.H {
				t.Fatalf("misaligned logos: main=%+v side=%+v", main, side)
			}
			for _, label := range []string{"副栏搜索", "交换主副栏", "副栏全屏", "改为上下分屏", "关闭分屏", "副栏导航 · 真人剧", "副栏导航 · 漫剧"} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X+r.W > float32(width) {
					t.Fatalf("invisible/overflowed %s: %+v", label, r)
				}
			}
			before := a.mode
			click(t, tt, "副栏导航 · 漫剧")
			if a.mode != before || a.split.picker.section != "漫剧" || !a.split.picker.open {
				t.Fatal("navigation affected main or failed")
			}
			waitUntil(t, a, tt, "side recommendations", func() bool { return tt.HasText("推荐的剧") })
			r, ok := tt.Find("推荐的剧")
			if !ok || r.H <= 0 {
				t.Fatalf("collapsed side content: %+v", r)
			}
			shot(t, tt, fmt.Sprintf("four-platform-split-%d.png", width))
		})
	}
}

func TestSideNavigationOpensHistoryDuringPlayback(t *testing.T) {
	s := newSideHongguo(t, true)
	s.a.fourPlatformsOnly = true
	s.tt.Frame()
	// A freshly pinned player has never opened its side picker before.
	click(t, s.tt, "副栏导航 · 历史")
	s.tt.Frame()
	if !s.a.split.picker.open || s.a.split.picker.section != "历史" || s.a.mode != modeDouyin {
		t.Fatal("first navigation from player was reset")
	}
}
