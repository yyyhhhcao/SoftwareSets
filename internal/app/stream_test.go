package app

import (
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/media"
	"github.com/egoist/mygo/ui"
)

func TestStreamPlayerDrawsAndLoops(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow playback/wall-clock test in short mode")
	}
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	live, err := media.OpenVideo(t.Context(), "file://"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	p, err := newStreamPlayer(live, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tt := ui.NewTester(func(c *ui.Context) { video(c, p).Fill() }, 160, 90)
	tt.Frame()
	first := tt.Image().RGBAAt(80, 45)
	bitmap := p.bitmap
	changed, looped := false, false
	previous := live.Position()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) && (!changed || !looped) {
		time.Sleep(16 * time.Millisecond)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		at := live.Position()
		changed = changed || tt.Image().RGBAAt(80, 45) != first
		looped = looped || at+500*time.Millisecond < previous
		previous = at
		if p.Err() != nil {
			t.Fatal(p.Err())
		}
		if p.bitmap != bitmap {
			t.Fatal("created a new bitmap while playing")
		}
	}
	if !changed || !looped {
		t.Fatalf("picture changed=%v looped=%v", changed, looped)
	}
	pl := players{vp: p, live: live}
	pl.pause()
	tt.Frame()
	frozen := tt.Image().RGBAAt(80, 45)
	// Looping seeks and their last decoded picture complete asynchronously after Pause.
	stableSince := time.Now()
	end = time.Now().Add(time.Second)
	for time.Now().Before(end) && (live.Seeking() || time.Since(stableSince) < 100*time.Millisecond) {
		time.Sleep(10 * time.Millisecond)
		tt.Advance(10 * time.Millisecond)
		tt.Frame()
		if picture := tt.Image().RGBAAt(80, 45); picture != frozen || live.Seeking() {
			frozen, stableSince = picture, time.Now()
		}
	}
	if live.Seeking() || time.Since(stableSince) < 100*time.Millisecond {
		t.Fatal("paused picture did not settle after the loop")
	}
	time.Sleep(100 * time.Millisecond)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if p.Playing() || tt.Image().RGBAAt(80, 45) != frozen {
		t.Fatal("paused picture kept moving")
	}
	pl.play(false)
	if !p.Playing() {
		t.Fatal("player did not resume")
	}
}

func TestLivePictureTimeoutAfterWindowReturns(t *testing.T) {
	t.Parallel()
	vp, err := ui.NewVideoPlayer(still{})
	if err != nil {
		t.Fatal(err)
	}
	defer vp.Close()
	p := &streamPlayer{room: true, engine: vp}
	now := time.Now()
	p.watchState(now, true, false, true, 0, 0)
	now = now.Add(time.Minute) // no draws while minimized
	for i := 0; i <= 5; i++ {
		p.Play() // a feed sync during playback must not restart the timer
		p.watchState(now.Add(time.Duration(i)*time.Second), true, false, true, time.Duration(i+60)*time.Second, 0)
		if i < 5 && p.Err() != nil {
			t.Fatalf("timed out after %d visible seconds", i)
		}
	}
	if p.Err() != errLivePictureStalled {
		t.Fatalf("frozen picture with advancing audio: %v", p.Err())
	}
}

func TestStreamWatchDoesNotFailWhileAdvancingAndClearsRecoveredTimeout(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	p := &streamPlayer{}

	// Engine reports ready+buffering (e.g. Media Foundation waiting event without
	// a matching playing event), while playback position keeps advancing past 20s.
	for i := 0; i <= 50; i++ {
		now := t0.Add(time.Duration(i) * 500 * time.Millisecond)
		pos := time.Duration(i) * 500 * time.Millisecond
		p.watchState(now, true, true, true, pos, 0)
		if p.Err() != nil {
			t.Fatalf("step %d (%v): false error while position advanced: %v", i, now.Sub(t0), p.Err())
		}
	}

	// Genuine stall (position frozen while buffering for >20s) must still fail.
	stallStart := t0.Add(26 * time.Second)
	for i := 0; i <= 45; i++ {
		now := stallStart.Add(time.Duration(i) * 500 * time.Millisecond)
		p.watchState(now, true, true, true, 25*time.Second, 0)
	}
	if p.Err() != errNoPicture {
		t.Fatalf("expected errNoPicture after genuine stall, got %v", p.Err())
	}

	// Once playback resumes (not buffering, or position advances), the transient
	// timeout error must clear so the error overlay does not stay over playing video.
	p.watchState(stallStart.Add(23*time.Second), true, false, true, 26*time.Second, 0)
	if p.Err() != nil {
		t.Fatalf("expected errNoPicture to clear once playback resumed, got %v", p.Err())
	}
}

// Media Foundation waiting on a stream that stopped sending reports no
// buffering (measured on Windows 11, 2026-11-28): a video with sound whose
// position stands still fails all the same, while a muted one, which MyGo
// may hold still, does not.
func TestStreamWatchFailsAStillVideoWithSoundThatReportsNoBuffering(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	for _, mustAdvance := range []bool{true, false} {
		p := &streamPlayer{}
		for i := 0; i <= 50; i++ {
			p.watchState(t0.Add(time.Duration(i)*500*time.Millisecond), true, false, mustAdvance, 37*time.Second, 0)
		}
		if got := p.Err() == errNoPicture; got != mustAdvance {
			t.Errorf("mustAdvance=%v: still for 25 s gave %v", mustAdvance, p.Err())
		}
	}
}

// #310: a seek Media Foundation never confirms holds the position at its
// target while the video plays on. New pictures keep it playing: it must
// not fail as showing no picture and reopen from the start every 20 s.
func TestStreamWatchKeepsAVideoShowingNewPicturesAtAHeldPosition(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 7, 17, 28, 0, 0, time.UTC)
	p := &streamPlayer{}
	for i := 0; i <= 60; i++ {
		p.watchState(t0.Add(time.Duration(i)*500*time.Millisecond), true, false, true, 42*time.Second, uint64(15*i))
		if p.Err() != nil {
			t.Fatalf("after %v of new pictures at a held position: %v", time.Duration(i)*500*time.Millisecond, p.Err())
		}
	}
}

// stallFor has p play for d with no new picture, drawn every half second
// as the feed draws it.
func stallFor(p *streamPlayer, from time.Time, d time.Duration) {
	for at := time.Duration(0); at <= d; at += 500 * time.Millisecond {
		p.watchState(from.Add(at), false, false, true, 0, 0)
	}
}

// #121: an on-demand stream that stops sending on a reused connection
// waits out timeouts past the 20 s before 重新加载 shows. The feed opens it
// again on its own after 10 s with no picture, once: a reopened stream
// that stalls as well shows 重新加载.
func TestFeedReopensVideoThatShowsNoPicture(t *testing.T) {
	if testing.Short() {
		t.Skip("opens a real stream")
	}
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	p := stub("推荐", 1)
	s := p.list[0]
	s.loading = false
	s.v.PlayURL = "file://" + path
	live, err := media.OpenVideo(t.Context(), s.v.PlayURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	stalled := &streamPlayer{live: live}
	s.live, s.vp = live, stalled
	a := withRoots(&app{pages: []*page{p}, posted: make(chan func(), 16)})
	defer a.release(s)

	t0 := time.Now()
	stallFor(stalled, t0, 9*time.Second)
	if a.switchStream(s) {
		t.Fatal("reopened a video that waited 9 s, within a slow start")
	}
	stallFor(stalled, t0.Add(9500*time.Millisecond), 500*time.Millisecond)
	if !a.switchStream(s) {
		t.Fatal("a video with no picture for 10 s was not reopened")
	}
	for s.vp == nil || s.vp == stalled {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("video was not reopened: vp=%v err=%v", s.vp, s.err)
		}
	}
	if !stalled.closed {
		t.Fatal("the stalled player was left open")
	}

	again, ok := s.vp.(*streamPlayer)
	if !ok {
		t.Fatalf("reopened player %T", s.vp)
	}
	stallFor(again, t0.Add(12*time.Second), 10*time.Second)
	if a.switchStream(s) {
		t.Fatal("reopened again right after a reopen: 重新加载 never shows")
	}
}
