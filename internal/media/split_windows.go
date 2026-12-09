//go:build windows

package media

import (
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
)

// splitSource is the timeline of a split stream's audio.ts: a VOD HLS
// stream's segments (hlsSplit) or a DASH stream's audio subsegments
// (dashPlan).
type splitSource interface {
	current() splitState
	locate(t time.Duration) (int, time.Duration)
	length() time.Duration
	leadOf(i int) time.Duration
	setPlayhead(t time.Duration)
	// restore ends audio.ts and has the route serve the stream's own sound
	// again, as restoreNative opens it.
	restore()
}

// splitAudio is the sound of a split stream (StreamOptions.SplitAudio):
// mygo/audio plays it, time-stretched, while Media Foundation plays the
// picture without sound, which then changes speed without a stall (#26).
// The picture keeps the time: the sound follows it, a little faster or
// slower while it is near, from where the picture is when it is not.
type splitAudio struct {
	split splitSource
	base  string // the route's audio.ts
	p     *audio.Player
	dec   *splitDecoder // what p decodes from audio.ts
	mp4   *mp4Sound
	// native is the stream with its sound, which Media Foundation plays
	// once the split one fails (restoreNative); "" for none.
	native string

	// The picture's and the sound's last positions, and when they moved
	// to them.
	lastV, lastA     time.Duration
	lastVAt, lastAAt time.Time
	speed            float64   // what p plays at
	seekAt           time.Time // when p was last sent where the picture is
	// playAt is when p last began to play, from a pause or a seek; stalled,
	// that its sound then stood splitMute while the picture played (#259).
	playAt  time.Time
	stalled bool
	// resumed watches the sound come back after a long pause (#347).
	resumed resumeWatch
}

const (
	splitStall    = 200 * time.Millisecond // the picture stands this long: it waits
	splitResync   = 400 * time.Millisecond // the sound is this far off: it seeks
	splitSettle   = 2 * time.Second        // after a seek, the sound gets this to start
	splitMaxNudge = 0.08                   // the most the sound plays off speed to catch up
	// splitMute is how long the sound may stand while the picture plays
	// before the stream's own sound takes over (restoreNative). A segment
	// audio.ts waits on can take 20–45 s, through the upstream's timeouts,
	// and by then the picture is past what the sound can catch up with: it
	// opens again, and waits again (#259).
	splitMute = 8 * time.Second
)

func (s *splitAudio) state() splitState {
	if s.mp4 != nil {
		return splitOn
	}
	return s.split.current()
}

// syncLocked, from Live.Sync, starts the sound once the proxy split the
// stream, and keeps it with the picture, which is at v.
func (s *splitAudio) syncLocked(l *Live, v time.Duration) {
	if s.p == nil {
		s.dec = &splitDecoder{split: s.split, base: s.base}
		s.p = audio.NewPlayer(s.dec)
		s.p.SetPreservesPitch(true)
		s.p.SetVolume(l.splitVolumeLocked())
		s.speed = 0
	}
	now := time.Now()
	if s.split != nil {
		s.split.setPlayhead(v)
	}
	if v != s.lastV {
		s.lastV, s.lastVAt = v, now
	}
	if l.paused || l.seeking || l.hasPending || now.Sub(s.lastVAt) > splitStall {
		if s.p.Playing() {
			s.p.Pause()
		}
		s.playAt = time.Time{}
		return
	}
	if s.playAt.IsZero() {
		s.playAt = now
	}
	d := v - s.p.Position()
	if !s.p.Playing() {
		if s.mp4 != nil && s.mp4.ended.Load() && v >= s.p.Duration()-splitResync {
			return // the sound finished before the video looped
		}
		// Resumed where it paused, it goes on; after a seek, from there.
		sought := d > splitResync || d < -splitResync
		if sought {
			s.seek(v, now)
		}
		s.setSpeed(l.speed)
		s.p.Play()
		s.resumed.resume(now, v, s.p.Position(), sought)
		return
	}
	if line := s.resumed.report(now, v, s.p.Position()); line != "" {
		log.Print(line)
	}
	if a := s.p.Position(); a != s.lastA {
		s.lastA, s.lastAAt = a, now
	}
	stood := min(now.Sub(s.lastAAt), now.Sub(s.playAt), now.Sub(s.seekAt))
	if end := s.p.Duration(); stood > splitMute && (end == 0 || s.lastA < end-time.Second) && !s.stalled {
		s.stalled = true // failed: the next Sync restores the stream's own sound
		log.Printf("split: the sound stood %v while the picture played, at %v: Media Foundation plays the stream's own", splitMute, v.Round(time.Second))
		return
	}
	// Behind, once it sounds, it skips ahead in what is open, which is
	// quick; ahead, it opens again, and gets time to start.
	sounds := now.Sub(s.lastAAt) < 100*time.Millisecond
	if d > splitResync && sounds || d < -splitResync && now.Sub(s.seekAt) > splitSettle {
		s.seek(v, now)
		return
	}
	nudge := min(max(d.Seconds()*0.5, -splitMaxNudge), splitMaxNudge)
	s.setSpeed(l.speed * (1 + nudge))
}

func (s *splitAudio) seek(v time.Duration, now time.Time) {
	VideoDiagf("split sound to %v from %v", v, s.p.Position())
	s.resumed.sought()
	s.p.Seek(v)
	s.seekAt = now
	s.lastA, s.lastAAt = s.p.Position(), time.Time{}
}

func (s *splitAudio) setSpeed(r float64) {
	if d := r - s.speed; d > 0.002 || d < -0.002 {
		s.p.SetSpeed(r)
		s.speed = r
	}
}

func (s *splitAudio) close() {
	if s.p != nil {
		s.p.Close()
	}
}

// playsAs says for app.log how l plays: the sound with the picture, or
// apart from it, and where the sound is. Call it with l.mu held.
func (l *Live) playsAs() string {
	s := l.split
	if s == nil {
		return "the sound with the picture"
	}
	kind := "segment split"
	if s.mp4 != nil {
		kind = "MP4 split"
	}
	if s.p == nil {
		return kind + ", its sound not started"
	}
	return fmt.Sprintf("%s, the sound at %v", kind, s.p.Position().Round(time.Millisecond))
}

// failed tells the split sound stopped short of its end, or stood while
// the picture played.
func (s *splitAudio) failed() bool {
	if s.stalled {
		return true
	}
	if s.mp4 != nil {
		return s.mp4.failed.Load() || s.mp4.proxy != nil && s.mp4.proxy.failed.Load()
	}
	return s.dec != nil && s.dec.failed.Load()
}

// openDASHSplit plays the picture of the DASH stream at base without its
// sound, and the sound, from audio.ts, through mygo/audio, which keeps its
// pitch at any speed (#223). It returns nil, closing what it opened, when
// either does not start: the muxed stream plays as before.
func openDASHSplit(original, base string, release func(), opts StreamOptions, p *dashPlan) *Live {
	dec := &splitDecoder{split: p, base: base + "audio.ts"}
	sound := make(chan error, 1)
	go func() { sound <- dec.prime() }()
	vp, err := openVideoURL(base + dashSplitVideo)
	if err != nil {
		VideoDiagf("DASH split video open: %v", err)
	}
	if serr := <-sound; serr != nil || err != nil {
		if serr != nil {
			VideoDiagf("DASH split audio: %v", serr)
		}
		dec.Close()
		if vp != nil {
			vp.Close()
		}
		return nil
	}
	l := newLive(vp, release, true, opts)
	l.split = &splitAudio{split: p, dec: dec, p: audio.NewPlayer(dec), native: original}
	l.split.p.SetPreservesPitch(true)
	vp.SetVolume(l.volumeLocked()) // l is not shared yet
	return l
}

// restoreNative, from Sync, has Media Foundation play the stream's own
// sound and picture again once the split ones failed, and reports whether
// it took old, l's player whose error is oldErr, off l.
func (l *Live) restoreNative(old *ui.VideoPlayer, oldErr error) bool {
	l.mu.Lock()
	s := l.split
	if l.vp != old || s == nil || s.native == "" || !s.failed() && audio.Err() == nil && oldErr == nil {
		l.mu.Unlock()
		return false
	}
	l.mu.Unlock()
	VideoDiagf("split sound failed, restoring native playback")
	oldPos := old.Position()
	if s.split != nil {
		s.split.restore() // before the player opens: its segments must have their sound
	}
	vp, err := openVideoURL(s.native)
	if err != nil {
		VideoDiagf("native playback: %v", err)
		l.mu.Lock()
		s.native = "" // once: the player's error goes on to its owner
		l.mu.Unlock()
		return false
	}

	l.mu.Lock()
	if l.closed || l.split != s { // closed, or restored by a frame meanwhile
		l.mu.Unlock()
		vp.Close()
		return true
	}
	if s.mp4 != nil {
		s.mp4.proxy.stopSplit()
	}
	if !l.hasPending {
		l.pendingSeek = oldPos
		if l.seeking {
			l.pendingSeek = l.seekTarget
		}
	}
	l.hasPending = l.pendingSeek > 0
	l.seeking = l.hasPending
	l.vp, l.split = vp, nil
	l.afterPins = append(l.afterPins, func() {
		old.Close()
		s.close()
	})
	loop, muted, paused, speed := l.loop, l.muted, l.paused, l.speed
	vol := l.volumeLocked()
	l.unlockPinned()
	defer l.unpin()
	vp.SetLoop(loop)
	vp.SetMuted(muted)
	vp.SetVolume(vol)
	if !paused {
		vp.SetRate(speed)
		vp.Play()
	}
	return true
}

// splitDecoder decodes audio.ts with Media Foundation, from the segment a
// position is in. It keeps what it decoded last, as the player decodes about
// a second ahead of what it plays: catching up with the picture, a seek
// lands in that, or a little ahead, without opening the stream again.
type splitDecoder struct {
	split splitSource
	base  string
	// failed: the sound stopped short of its end, which, for a stream
	// with a native one to go back to, ends the split (restoreNative).
	failed atomic.Bool

	mu      sync.Mutex
	dec     *AudioDecoder
	pos     int64     // the frame Read gives next, counted from the start
	decNext int64     // the frame dec decodes next
	hist    []float32 // the frames up to decNext, from histAt
	histAt  int64
	pending []float32 // of hist, the frames from pos, given before dec's
	buf     []float32
}

const (
	splitSkipMax = 15 * sampleRate // ahead of what is decoded, a seek decodes to it
	splitHistMax = 3 * sampleRate  // frames kept
)

func (d *splitDecoder) SampleRate() int { return sampleRate }
func (d *splitDecoder) Channels() int   { return 2 }
func (d *splitDecoder) Len() int64 {
	return int64(d.split.length().Seconds() * sampleRate)
}

func (d *splitDecoder) SetPosition(frame int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil && frame >= d.histAt && frame <= d.decNext+splitSkipMax {
		d.pos = frame
		d.pending = nil
		if frame < d.decNext {
			d.pending = append([]float32(nil), d.hist[2*(frame-d.histAt):]...)
		}
		return nil
	}
	return d.openLocked(frame)
}

func (d *splitDecoder) openLocked(frame int64) error {
	if d.dec != nil {
		d.dec.Close()
		d.dec = nil
	}
	ensureMTAAnchor()
	at := time.Duration(frame) * time.Second / sampleRate
	i, start := d.split.locate(at)
	dec, err := openAudioDecoder(fmt.Sprintf("%s?from=%d", d.base, i))
	if err != nil {
		VideoDiagf("split audio open %d: %v", i, err)
		d.failed.Store(true)
		return err
	}
	d.dec = dec
	d.pos = frame
	// The sound may begin before the picture in the segment: what the
	// picture begins with is at at-start past where the sound does.
	d.decNext = frame - max(0, int64((at-start+d.split.leadOf(i)).Seconds()*sampleRate))
	d.hist, d.histAt, d.pending = d.hist[:0], d.decNext, nil
	return nil
}

// decode reads dec into dst, keeping what it read.
func (d *splitDecoder) decode(dst []float32) (int, error) {
	n, err := d.dec.Read(dst)
	d.hist = append(d.hist, dst[:n]...)
	d.decNext += int64(n / 2)
	if over := len(d.hist)/2 - splitHistMax; over > 0 {
		d.hist = append(d.hist[:0], d.hist[2*over:]...)
		d.histAt += int64(over)
	}
	if err != nil && (!errors.Is(err, io.EOF) || d.decNext < d.Len()-sampleRate/4) {
		d.failed.Store(true)
	}
	return n, err
}

// prime decodes the sound's first frames, which tells it plays, and goes
// back to its start.
func (d *splitDecoder) prime() error {
	first := make([]float32, 2*1024)
	if n, err := d.Read(first); n == 0 {
		return fmt.Errorf("no first frames: %v", err)
	}
	return d.SetPosition(0)
}

func (d *splitDecoder) Read(samples []float32) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec == nil {
		if err := d.openLocked(d.pos); err != nil {
			return 0, err
		}
	}
	if len(d.pending) > 0 {
		n := copy(samples, d.pending)
		n -= n % 2
		d.pending = d.pending[n:]
		d.pos += int64(n / 2)
		return n, nil
	}
	for d.decNext < d.pos {
		if len(d.buf) < 4096 {
			d.buf = make([]float32, 4096)
		}
		if _, err := d.decode(d.buf[:min(int64(len(d.buf)), 2*(d.pos-d.decNext))]); err != nil {
			return 0, err
		}
	}
	n, err := d.decode(samples)
	d.pos += int64(n / 2)
	return n, err
}

func (d *splitDecoder) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dec != nil {
		d.dec.Close()
		d.dec = nil
	}
	return nil
}
