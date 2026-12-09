package app

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"douyin/internal/dy"
)

// 正在播放 pressed with the video playing far down an author's videos asks
// Douyin once, from its publish time, and the grid then begins at it, with
// 回到最新作品 above; not there, it says so and leaves the grid alone.
func TestWorksPlayingJumpsToVideo(t *testing.T) {
	t.Parallel()
	created := time.Unix(1786357800, 0)
	from := fmt.Sprint(created.UnixMilli() + 1000)
	for _, tc := range []struct {
		name  string
		reply string
		found bool
	}{
		{"found", awemes("v324", "v325", "v326"), true},
		{"gone", awemes("v900"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("max_cursor") == from {
					fmt.Fprint(w, tc.reply)
					return
				}
				http.Error(w, "unexpected", http.StatusTeapot)
			})
			a := withRoots(&app{c: c, me: dy.User{ID: "me"}, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
			sh := &sheet{v: dy.Video{ID: "v324", AuthorID: "au", Created: created}}
			f := sh.feed(sheetTabAuthor)
			newest := []dy.Video{{ID: "v1"}, {ID: "v2"}, {ID: "v3"}}
			f.items = newest
			f.seeking = true

			a.locatePlaying(sh, f, f.items, false, false, "")
			drain(t, a, func() bool { return !f.busy })

			if n := len(asked()); n != 1 {
				t.Fatalf("asked Douyin %d times, want once", n)
			}
			if q := asked()[0].Query(); q.Get("max_cursor") != from || q.Get("sec_user_id") != "au" {
				t.Fatalf("asked %v, want max_cursor=%s for au", q, from)
			}
			if f.seeking {
				t.Fatal("still seeking")
			}
			if !tc.found {
				if f.startCursor != 0 || len(f.items) != len(newest) || a.toast == "" {
					t.Fatalf("not found: begins at %d, items %d, toast %q", f.startCursor, len(f.items), a.toast)
				}
				return
			}
			if fmt.Sprint(f.startCursor) != from || len(f.items) != 3 || f.items[0].ID != "v324" || f.next == nil || f.done {
				t.Fatalf("found: begins at %d, items %+v, next %v, done %v", f.startCursor, f.items, f.next != nil, f.done)
			}
		})
	}
}

// Binge-watching: TA的作品 jumped to episode 113, then 114 plays next and
// shares the author's grid (followSheet). 114 is newer, above where the grid
// begins: 正在播放 asks Douyin once more, from 114's publish time, rather than
// paging further down to older videos.
func TestWorksPlayingJumpsAgainForANewerVideo(t *testing.T) {
	t.Parallel()
	ep113, ep114 := time.Unix(1786357800, 0), time.Unix(1786444200, 0)
	from113, from114 := fmt.Sprint(ep113.UnixMilli()+1000), fmt.Sprint(ep114.UnixMilli()+1000)
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("max_cursor") {
		case from113:
			fmt.Fprint(w, awemes("ep113", "ep112"))
		case from114:
			fmt.Fprint(w, awemes("ep114", "ep113", "ep112"))
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	a := withRoots(&app{c: c, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	prev := &sheet{v: dy.Video{ID: "ep113", AuthorID: "au", Created: ep113}}
	f := prev.feed(sheetTabAuthor)
	f.items, f.seeking = []dy.Video{{ID: "ep200"}}, true
	a.locatePlaying(prev, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })

	sh := &sheet{v: dy.Video{ID: "ep114", AuthorID: "au", Created: ep114}, author: f}
	f.seeking = true
	a.locatePlaying(sh, f, f.items, false, false, "")
	drain(t, a, func() bool { return !f.busy })

	if n := len(asked()); n != 2 {
		t.Fatalf("asked Douyin %d times, want twice", n)
	}
	if got := asked()[1].Query().Get("max_cursor"); got != from114 {
		t.Fatalf("second ask from %s, want 114's %s", got, from114)
	}
	if f.seeking || len(f.items) == 0 || f.items[0].ID != "ep114" || a.toast != "" {
		t.Fatalf("seeking %v, items %+v, toast %q", f.seeking, f.items, a.toast)
	}
}

// The video playing already among the loaded ones is scrolled to without
// asking Douyin anything.
func TestWorksPlayingLoadedAsksNothing(t *testing.T) {
	t.Parallel()
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unexpected", http.StatusTeapot) })
	a := withRoots(&app{c: c, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	sh := &sheet{v: dy.Video{ID: "v5", AuthorID: "au", Created: time.Unix(1786357800, 0)}}
	f := sh.feed(sheetTabAuthor)
	for i := 1; i <= 40; i++ {
		f.items = append(f.items, dy.Video{ID: fmt.Sprint("v", i)})
	}
	f.done, f.seeking = true, true
	a.locatePlaying(sh, f, f.items, false, true, "")
	if f.seeking || f.startCursor != 0 || f.busy || len(asked()) != 0 {
		t.Fatalf("seeking %v, begins at %d, busy %v, asked %d", f.seeking, f.startCursor, f.busy, len(asked()))
	}
}

// In the panel, 正在播放 floats over TA的作品 only while the video playing is
// out of sight, and a press brings the grid to it.
func TestWorksPlayingPill(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 1)
	a := withRoots(&app{pages: []*page{p}})
	tt := newTester(a)
	works := make([]dy.Video, 90)
	for i := range works {
		works[i] = dy.Video{ID: fmt.Sprint("w", i), AuthorID: "au", Author: "作者"}
	}
	show := func(playing int) {
		t.Helper()
		sh := &sheet{done: true, v: works[playing], tab: sheetTabAuthor}
		f := sh.feed(sheetTabAuthor)
		f.items, f.done, f.profile = works, true, &dy.User{}
		a.sheet = sh
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Frame()
		tt.Advance(videoSheetMotion.Duration)
		tt.Frame()
	}
	show(0)
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 shows with the video playing in sight")
	}
	show(80)
	shot(t, tt, "works-pill.png")
	pill, ok := tt.Find("正在播放")
	if !ok {
		t.Fatalf("no 正在播放 with the video playing far down: %q", tt.Texts())
	}
	tt.ClickAt(pill.X+pill.W/2, pill.Y+pill.H/2)
	for i := 0; i < 4; i++ {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}
	if first, last := a.sheet.author.list.Visible(); 1+80/3 < first || 1+80/3 > last {
		t.Fatalf("pressed, rows %d-%d show; the video playing is on row %d", first, last, 1+80/3)
	}
	if _, ok := tt.Find("正在播放"); ok {
		t.Fatal("正在播放 still shows with the video playing in sight")
	}
}
