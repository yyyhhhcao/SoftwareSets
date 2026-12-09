package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hg"
)

// newModeDragEnv is a window on 抖音 at 1100×760 whose 红果 plays dramas
// from stub streams and whose B站 has a stub service, so modes go beside
// without the network.
func newModeDragEnv(t *testing.T) (*app, *ui.Tester, func() []openedStreamRecord) {
	t.Helper()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 120 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	tt.Frame()
	return a, tt, func() []openedStreamRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]openedStreamRecord(nil), *opened...)
	}
}

// dragOver presses the item labeled label and moves the pointer, a step a
// frame, to (x, y), where it stays pressed.
func dragOver(t *testing.T, tt *ui.Tester, label string, x, y float32) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %s to drag: %q", label, tt.Texts())
	}
	fx, fy := r.X+r.W/2, r.Y+r.H/2
	tt.Press(fx, fy)
	tt.Frame()
	for k := float32(1); k <= 6; k++ {
		tt.Move(fx+(x-fx)*k/6, fy+(y-fy)*k/6)
		tt.Frame()
	}
}

func dropAt(tt *ui.Tester, x, y float32) {
	tt.Release(x, y)
	tt.Frame()
	tt.Frame()
}

// A click on a mode in the menu still switches to it: dragging is a press
// that moves.
func TestModeMenuClickStillSwitches(t *testing.T) {
	t.Parallel()
	a, tt, _ := newModeDragEnv(t)
	for _, label := range []string{"切换模式", "切换到 红果"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	if a.mode != modeHongguo || a.brandMenuOpen || a.split.on {
		t.Fatalf("after the click: main %v, menu open %v, split %v", a.mode, a.brandMenuOpen, a.split.on)
	}
}

// With 分屏 on, B站 dragged from the menu onto the side pane goes there; the
// menu closes as the drag starts, its backdrop no longer in the way.
func TestSplitDragModeOntoSidePane(t *testing.T) {
	t.Parallel()
	a, tt, _ := newModeDragEnv(t)
	a.splitOpen()
	a.brandMenuOpen = true
	tt.Frame()
	if a.split.side != modeHongguo {
		t.Fatalf("setup: side %v", a.split.side)
	}
	dragOver(t, tt, "切换到 哔哩哔哩", 825, 400) // the side pane, the right half
	if a.brandMenuOpen {
		t.Fatal("the menu stayed open while its mode was dragged")
	}
	if !tt.HasText("放到副栏 · 哔哩哔哩") || !tt.HasText("副栏换成 哔哩哔哩") {
		t.Fatalf("the side pane does not say what the drop does: %q", tt.Texts())
	}
	shot(t, tt, "drag-side.png")
	dropAt(tt, 825, 400)
	if !a.split.on || a.split.side != modeBili || a.mode != modeDouyin {
		t.Fatalf("after the drop: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	if tt.HasText("副栏换成 哔哩哔哩") {
		t.Fatal("the drop hint outlived the drop")
	}
}

// With 分屏 off, the window's right side takes a mode dragged there, and
// opens 分屏 with it beside 抖音, which stays in the main pane. The zone is
// there only while the drag lasts.
func TestSplitDragModeOpensSplit(t *testing.T) {
	t.Parallel()
	a, tt, _ := newModeDragEnv(t)
	if _, ok := tt.Find("分屏放置区"); ok {
		t.Fatal("the drop zone shows with nothing dragged")
	}
	a.brandMenuOpen = true
	tt.Frame()
	dragOver(t, tt, "切换到 哔哩哔哩", 950, 400)
	if !tt.HasText("拖到这里开启分屏 · 哔哩哔哩") {
		t.Fatalf("no drop zone on the right: %q", tt.Texts())
	}
	shot(t, tt, "drag-zone.png")
	dropAt(tt, 950, 400)
	if !a.split.on || a.split.side != modeBili || a.mode != modeDouyin {
		t.Fatalf("after the drop: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	if _, ok := tt.Find("分屏放置区"); ok {
		t.Fatal("the drop zone outlived the drop")
	}

	// Escape gives the drag up, and the zone goes with it.
	a.splitClose()
	a.brandMenuOpen = true
	tt.Frame()
	dragOver(t, tt, "切换到 哔哩哔哩", 950, 400)
	tt.Key(0, ui.KeyEscape)
	dropAt(tt, 950, 400)
	if a.split.on {
		t.Fatal("a drag given up opened 分屏")
	}
	if _, ok := tt.Find("分屏放置区"); ok {
		t.Fatal("the drop zone outlived a drag given up")
	}
}

// 抖音, dragged from the edge dock beside a 红果 drama playing in the
// main pane, takes the main pane and moves the drama beside, where it plays
// on in the stream it had.
func TestSplitDragShortVideoSwapsWithLongVideo(t *testing.T) {
	t.Parallel()
	a, tt, streams := newModeDragEnv(t)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-d", Title: "拖拽短剧", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 120 * time.Second}}, 0)
	waitUntil(t, a, tt, "drama playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	ep := streams()[0].player
	a.edge = modeDock{open: true}
	tt.Move(30, 400)
	tt.Frame()
	dragOver(t, tt, "切换到 抖音", 950, 400)
	if a.edge.open {
		t.Fatal("the dock stayed out while its mode was dragged")
	}
	if !tt.HasText("抖音 放主栏，红果 移入副栏") {
		t.Fatalf("the drop zone does not say what the drop does: %q", tt.Texts())
	}
	dropAt(tt, 950, 400)
	if a.mode != modeDouyin || !a.split.on || a.split.side != modeHongguo {
		t.Fatalf("after the drop: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	if n := len(streams()); n != 1 || ep.closed || !ep.Playing() {
		t.Fatalf("the drama moving beside: %d streams, closed %v, playing %v", n, ep.closed, ep.Playing())
	}
}

// Retired modes are absent from the four-platform switcher.
func TestSplitDragRefusesTwoShortVideos(t *testing.T) {
	t.Parallel()
	a, tt, _ := newModeDragEnv(t)
	a.brandMenuOpen = true
	tt.Frame()
	if _, ok := tt.Find("切换到 MyTikTok"); ok {
		t.Fatal("TikTok is still offered in the four-platform menu")
	}
	for _, label := range []string{"切换到 抖音", "切换到 哔哩哔哩", "切换到 红果", "切换到 小红书"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("four-platform menu is missing %q", label)
		}
	}
}
