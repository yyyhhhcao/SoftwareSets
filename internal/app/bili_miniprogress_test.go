package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #335: when the controls hide, a thin progress line stays at the foot of
// the video; it goes when the controls come back and in 清屏.
func TestBiliMiniProgressWhenControlsHide(t *testing.T) {
	svc := &stubBiliService{}
	a, tt := newBiliPlayingApp(t, svc)
	waitUntil(t, a, tt, "stream", func() bool { return a.bili.player.pl.vp != nil })
	bp := a.bili.player
	if fp, ok := bp.pl.vp.(*fakeHGVideoPlayer); ok {
		fp.mu.Lock()
		fp.pos, fp.dur = 30*time.Second, time.Minute
		fp.mu.Unlock()
	}
	tt.SetSize(1100, 760)
	tt.Frame()
	tt.Move(300, 300) // over the stage: the controls show
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("进度"); !ok {
		t.Fatal("controls not shown at first")
	}
	if _, ok := tt.Find("迷你进度条"); ok {
		t.Fatal("mini progress drawn under the full controls")
	}

	tt.Advance(controlsHideAfter + 500*time.Millisecond)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Find("进度"); ok {
		t.Fatal("controls did not hide")
	}
	if _, ok := tt.Find("迷你进度条"); !ok {
		t.Fatal("no mini progress with the controls hidden")
	}
	if dir := os.Getenv("DY_PAYWALL_SHOT"); dir != "" {
		shoot(t, tt, filepath.Join(dir, "bili-mini-progress.png"))
	}

	a.clear = true
	tt.Frame()
	if _, ok := tt.Find("迷你进度条"); ok {
		t.Fatal("mini progress drawn in 清屏")
	}
}
