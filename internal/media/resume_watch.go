package media

import (
	"fmt"
	"time"
)

const (
	resumeWatchPause = 10 * time.Second // a pause this long is watched as it ends
	resumeWatchFor   = 2 * time.Second  // for this long after it ends
)

// resumeWatch tells app.log how a split stream's sound came back after a
// long pause: whether it played on with the picture, which a silent start
// then is the output device's (mygo closes it after 5 s with nothing
// playing, and a device waking from idle may drop what comes first), or
// stood, or was sought ahead, which is the sound's data coming late (#347).
type resumeWatch struct {
	pausedAt time.Time // when the pause began, zero while playing
	since    time.Time // when the watched resume began, zero for none
	paused   time.Duration
	v, a     time.Duration // the picture's and the sound's positions then
	seeks    int
}

// pause notes the stream paused at now, unless it already was.
func (w *resumeWatch) pause(now time.Time) {
	if w.pausedAt.IsZero() {
		w.pausedAt = now
	}
}

// resume notes the stream plays again at now, the picture at v and the
// sound at a, sought there as it resumed or not.
func (w *resumeWatch) resume(now time.Time, v, a time.Duration, sought bool) {
	if !w.pausedAt.IsZero() && now.Sub(w.pausedAt) >= resumeWatchPause {
		w.since, w.paused, w.v, w.a, w.seeks = now, now.Sub(w.pausedAt), v, a, 0
		if sought {
			w.seeks = 1
		}
	}
	w.pausedAt = time.Time{}
}

// sought notes the sound was sought to the picture.
func (w *resumeWatch) sought() {
	if !w.since.IsZero() {
		w.seeks++
	}
}

// report returns the line for app.log once the watch is over, the picture
// at v and the sound at a, and "" before then or with no watch.
func (w *resumeWatch) report(now time.Time, v, a time.Duration) string {
	took := now.Sub(w.since)
	if w.since.IsZero() || took < resumeWatchFor {
		return ""
	}
	w.since = time.Time{}
	ms := func(d time.Duration) time.Duration { return d.Round(time.Millisecond) }
	return fmt.Sprintf("split: resumed after %v paused: in %v the picture moved %v and the sound %v, the sound sought %d times",
		w.paused.Round(time.Second), ms(took), ms(v-w.v), ms(a-w.a), w.seeks)
}
