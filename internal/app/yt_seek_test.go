package app

import (
	"testing"
	"time"
)

func TestYTPlayerResolveLivePosClearsSeekingOnKeyframeOffset(t *testing.T) {
	t.Parallel()
	yp := &ytPlayer{
		seeking: true,
		seekTo:  30 * time.Second,
	}

	// While the underlying player is still seeking, hold at seekTo.
	if got := yp.resolveLivePos(10*time.Second, true); got != 30*time.Second || !yp.seeking {
		t.Fatalf("while seeking: got %v (seeking=%v), want 30s (seeking=true)", got, yp.seeking)
	}

	// Once seeking completes at a keyframe >= 2s away from seekTo (e.g. 27s),
	// seeking must clear instead of freezing permanently at 30s.
	if got := yp.resolveLivePos(27*time.Second, false); got != 27*time.Second || yp.seeking {
		t.Fatalf("after keyframe-offset seek: got %v (seeking=%v), want 27s (seeking=false)", got, yp.seeking)
	}

	// Subsequent playback advances normally.
	if got := yp.resolveLivePos(33*time.Second, false); got != 33*time.Second {
		t.Fatalf("subsequent pos: got %v, want 33s", got)
	}
}
