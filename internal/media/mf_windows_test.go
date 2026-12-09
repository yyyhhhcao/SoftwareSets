//go:build windows

package media

import (
	"context"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestWindowsMFOpenAndDecodeSilentMP4(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.W <= 0 || f.H <= 0 || f.Duration < time.Second {
		t.Fatalf("unexpected metadata: %+v", f)
	}
	if _, err := f.Audio(); err == nil {
		t.Fatal("silent.mp4 should not report an audio track")
	}
	vd, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	defer vd.Close()
	first, err := vd.Next()
	if err != nil || first.Image == nil {
		t.Fatalf("first frame: %v", err)
	}
	if err := vd.RewindTo(time.Second); err != nil {
		t.Fatal(err)
	}
	second, err := vd.Next()
	if err != nil || second.Image == nil {
		t.Fatalf("post-seek frame: %v", err)
	}
}

func TestWindowsSourceReaderPlaybackSeeksAndCleansUp(t *testing.T) {
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	l, err := OpenVideoWithOptions(t.Context(), srv.URL+"/clip.mp4", StreamOptions{SourceReader: true})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w, h, err := l.WaitReady()
	if err != nil || w == 0 || h == 0 || l.Duration() < time.Second {
		t.Fatalf("first frame %dx%d, duration %v: %v", w, h, l.Duration(), err)
	}
	seek := 1250 * time.Millisecond
	l.Seek(seek)
	l.Sync()
	if pos := l.Position(); pos < seek || pos > seek+100*time.Millisecond || l.Seeking() || l.Player().Err() != nil {
		t.Fatalf("seek position %v, seeking %t, error %v", pos, l.Seeking(), l.Player().Err())
	}
	l.Close()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files after close: %v, error %v", entries, err)
	}
}

func TestWindowsMFLiveStreamWithHeaders(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.douyin.com/" {
			http.Error(w, "missing referer", http.StatusForbidden)
			return
		}
		http.ServeFile(w, r, path)
	}))
	defer srv.Close()

	if _, err := OpenVideo(t.Context(), srv.URL+"/clip.mp4", map[string]string{"Referer": "x\r\nInjected: 1"}); err == nil {
		t.Fatal("accepted header injection")
	}
	l, err := OpenVideo(t.Context(), srv.URL+"/clip.mp4", map[string]string{"Referer": "https://www.douyin.com/"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Player() == nil {
		t.Fatal("expected mygo/ui/video engine player on Windows")
	}
	l.SetSpeed(1.5)
	l.SetMuted(true)
	l.SetVolume(0.5)
	l.Play()
	l.Pause()
	l.Seek(500 * time.Millisecond)
	if !l.Seeking() {
		t.Fatal("expected seeking state right after Seek")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Frame(); err != io.EOF {
		t.Fatalf("expected EOF after close, got %v", err)
	}
}

// A cancel closes the stream from a goroutine of its own while the one that
// opened it may still set it up: what it calls after Close does nothing.
func TestWindowsLiveCallsAfterCloseDoNothing(t *testing.T) {
	t.Parallel()
	path, err := filepath.Abs("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenVideo(t.Context(), "file://"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	l.SetLoop(true)
	l.SetSpeed(1.5)
	l.SetMuted(false)
	l.SetVolume(0.5)
	l.Seek(time.Second)
	l.Play()
	l.Pause()
	l.Sync()
	if l.Player() != nil || l.Position() != 0 || l.UntilEnd() != time.Hour {
		t.Fatal("a closed stream still answers")
	}
}

// Opening waits for the stream's first answer only as long as ctx lets it.
func TestWindowsOpenVideoStopsWithItsContext(t *testing.T) {
	t.Parallel()
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer stalled.Close()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, err := OpenVideo(ctx, stalled.URL+"/hang.mp4", nil); err == nil {
		t.Fatal("opened a stream that never answered")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("OpenVideo returned %v after its cancel", took)
	}
}

// reenteringDecoder stands in for Media Foundation running the UI thread's
// window messages inside an engine call (#177): the player calls its
// Duration and Seek on the caller's goroutine, where frame draws a frame that
// calls the Live again before the engine call returns.
type reenteringDecoder struct {
	frame func()
	depth int
}

func (d *reenteringDecoder) Next() (ui.VideoFrame, error) {
	return ui.VideoFrame{Image: image.NewRGBA(image.Rect(0, 0, 4, 4)), Duration: time.Second / 30}, nil
}
func (d *reenteringDecoder) Rewind() error { return nil }
func (d *reenteringDecoder) Seek(at time.Duration) (time.Duration, error) {
	d.reenter()
	return at, nil
}
func (d *reenteringDecoder) Duration() time.Duration {
	d.reenter()
	return 10 * time.Second
}
func (d *reenteringDecoder) reenter() {
	if d.frame != nil && d.depth == 0 {
		d.depth++
		d.frame()
		d.depth--
	}
}

func reenteringLive(t *testing.T) (*Live, *reenteringDecoder) {
	t.Helper()
	dec := &reenteringDecoder{}
	vp, err := ui.NewVideoPlayer(dec)
	if err != nil {
		t.Fatal(err)
	}
	l := newLive(vp, nil, true, StreamOptions{LoudnessNorm: true})
	t.Cleanup(func() { l.Close() })
	return l, dec
}

// within fails t when fn does not return in time: the window hangs.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: a frame drawn inside an engine call waits on the Live forever", what)
	}
}

// A frame the engine draws inside a call, as the picture-in-picture view
// does, gets its answers (#177).
func TestWindowsLiveAnswersAFrameDrawnInsideAnEngineCall(t *testing.T) {
	l, dec := reenteringLive(t)
	frames := 0
	dec.frame = func() {
		l.Sync()
		l.Position()
		l.Duration()
		l.Seeking()
		l.SetVolume(0.5)
		frames++
	}
	within(t, "Seek, Sync, Duration, UntilEnd", func() {
		l.Seek(time.Second)
		l.Sync()
		l.Duration()
		l.UntilEnd()
	})
	if frames == 0 {
		t.Fatal("no engine call drew a frame")
	}
}

// A frame drawn inside an engine call may close the Live, as leaving the
// video does: the player stays open until the call on it returns.
func TestWindowsLiveClosedInsideAnEngineCallClosesAfterIt(t *testing.T) {
	l, dec := reenteringLive(t)
	vp := l.Player()
	vp.Play() // a player plays until it ends, which Close makes it
	openInside := false
	dec.frame = func() {
		l.Close()
		openInside = vp.Playing()
	}
	within(t, "Seek", func() { l.Seek(time.Second) })
	if !openInside {
		t.Fatal("Close shut the player while a call on it was under way")
	}
	if vp.Playing() {
		t.Fatal("the player is still open after the call on it returned")
	}
	if l.Player() != nil {
		t.Fatal("a closed stream still answers")
	}
}
