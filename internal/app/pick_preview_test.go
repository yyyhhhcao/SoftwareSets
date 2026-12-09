package app

import (
	"fmt"
	"testing"
	"time"
)

// #210: 精选's big card plays silent; the pointer resting on another card
// plays that one instead, the big card's player let go, and passing over
// cards plays none of them. The card playing has 暂停 at its bottom left and
// 声音 at its bottom right, which leave the covers as they are; once the
// pointer leaves the cards, the big card plays again.
func TestPicksHoverPreview(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.picks = stub("精选", 9)
	a.picks.grid = true
	for i, s := range a.picks.list {
		s.v.ID, s.v.Desc = fmt.Sprint(i), fmt.Sprint("精选视频", i)
		s.loading = false
	}
	a.root(a.picks)
	tt := newTesterSized(a, 1100, 1400)
	ready(t, a.picks.list[0])
	a.sync()
	tt.Frame()
	shot(t, tt, "picks-big.png")
	if !a.picks.list[0].vp.Playing() || !tt.HasText("预览打开声音") {
		t.Fatalf("the big card: playing %v, texts %q", a.picks.list[0].vp.Playing(), tt.Texts())
	}

	rest := func(desc string, d time.Duration) {
		t.Helper()
		r, ok := tt.Find(desc)
		if !ok {
			t.Fatalf("no card %s: %q", desc, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
		tt.Advance(d)
		tt.Frame()
	}
	rest("精选视频4", 100*time.Millisecond)
	rest("精选视频5", 100*time.Millisecond)
	if a.pickPrev.idx != 0 || a.picks.list[0].vp == nil {
		t.Fatalf("passing over two cards: card %d plays, the big card's player kept %v", a.pickPrev.idx, a.picks.list[0].vp != nil)
	}

	rest("精选视频3", pickHoverDelay+50*time.Millisecond)
	if a.pickPrev.idx != 3 || a.picks.list[0].vp != nil {
		t.Fatalf("resting on card 3: card %d plays, the big card's player kept %v", a.pickPrev.idx, a.picks.list[0].vp != nil)
	}
	ready(t, a.picks.list[3])
	a.sync()
	tt.Frame()
	s := a.picks.list[3]
	shot(t, tt, "picks-card3.png")
	if !s.vp.Playing() {
		t.Fatal("card 3 does not play")
	}
	if err := tt.Click("暂停预览"); err != nil {
		t.Fatalf("暂停预览: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if s.vp.Playing() || !a.pickPrev.paused || a.picks.plays() {
		t.Fatalf("暂停预览: playing %v, paused %v, the video opened %v", s.vp.Playing(), a.pickPrev.paused, a.picks.plays())
	}
	if err := tt.Click("预览打开声音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.pickPrev.sound || a.picks.plays() || !tt.HasText("预览静音") {
		t.Fatalf("声音: on %v, the video opened %v", a.pickPrev.sound, a.picks.plays())
	}

	tt.Move(4, 1380) // off the cards
	tt.Frame()
	tt.Advance(pickHoverDelay + 50*time.Millisecond)
	tt.Frame()
	if a.pickPrev.idx != 0 || s.vp != nil {
		t.Fatalf("the pointer gone: card %d plays, card 3's player kept %v", a.pickPrev.idx, s.vp != nil)
	}
}
