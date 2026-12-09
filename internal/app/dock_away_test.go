package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// #331: 播放时隐藏侧栏 puts the dock past the window's left edge while a video
// plays, and the video takes its room; the pointer at that edge brings the
// dock back over the page, rather than the mode dock (#197), and leaving it
// puts it away again.
func TestDockAwayWhilePlaying(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 2)}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	settle := func() {
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
	}
	// The dock's 下载列表 as shown: empty while past the window's edge.
	dockButton := func() ui.Rect {
		t.Helper()
		return railButton(t, tt, "下载列表")
	}
	settle()
	caption, _ := tt.Find("@作者")
	if r := dockButton(); r.W == 0 || r.X < dockLeft {
		t.Fatalf("off: the dock at %+v", r)
	}

	for _, label := range []string{"设置", "外观与窗口", "播放时隐藏侧栏开关"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	a.settingsOpen = false
	settle()
	shot(t, tt, "dock-away.png")
	moved, _ := tt.Find("@作者")
	if r := dockButton(); r.W > 0 {
		t.Fatalf("on: the dock still at %+v while the video plays", r)
	}
	if got := caption.X - moved.X; got != contentLeft-dockAwayLeft {
		t.Fatalf("on: the video moved %v px left, want the dock's %v", got, contentLeft-dockAwayLeft)
	}

	tt.Move(4, 400)
	settle()
	tt.Move(4, 400)
	settle()
	shot(t, tt, "dock-peek.png")
	if r := dockButton(); r.W == 0 || r.X < dockLeft {
		t.Fatalf("pointer at the left edge: the dock at %+v", r)
	}
	if a.edge.open {
		t.Fatal("pointer at the left edge: the mode dock came out over the page's dock")
	}
	tt.Move(600, 400)
	settle()
	if r := dockButton(); r.W > 0 {
		t.Fatalf("pointer gone: the dock still at %+v", r)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.dockAwayWhilePlaying {
		t.Fatal("播放时隐藏侧栏 not read back")
	}
}
