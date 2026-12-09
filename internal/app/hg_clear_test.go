package app

import (
	"context"
	"io"
	"testing"
	"time"

	"douyin/internal/hg"

	"github.com/egoist/mygo/ui"
)

// #330: in 清屏, auto-next to the next episode brings neither the bar nor
// the title strip back; without it the bar still shows for the new episode.
// #357: 全屏 keeps the next episode picture-only too, auto-next or 下一集.
func TestHGAutoNextKeepsClearScreen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ clear, full bool }{{false, false}, {true, false}, {false, true}} {
		clear, quiet := tc.clear, tc.clear || tc.full
		svc := &playerStubHGService{
			resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
				return hg.Playback{EpisodeID: epID, Duration: time.Minute, ExpiresAt: time.Now().Add(10 * time.Minute),
					Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
			},
		}
		a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
		a.switchMode(modeHongguo)
		a.setClear(clear)
		a.setFullScreen(tc.full)
		tt.Frame()
		a.hgOpenPlayer(hg.Series{ID: "ser-clear", Title: "沉浸连播剧", EpisodeCount: 2},
			[]hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}, {ID: "ep-2", Index: 2, Duration: time.Minute}}, 0)
		waitUntil(t, a, tt, "ep-1 ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
		tt.Advance(controlsHideAfter + 500*time.Millisecond)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("进度"); ok {
			t.Fatalf("%+v: controls still up before the episode ends", tc)
		}

		mu.Lock()
		vp1 := (*opened)[0].player
		mu.Unlock()
		vp1.setErr(io.EOF)
		barShown := false
		tt.Frame()
		waitUntil(t, a, tt, "auto-next to ep-2", func() bool {
			if _, ok := tt.Find("进度"); ok {
				barShown = true
			}
			return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		tt.Frame()
		if _, ok := tt.Find("进度"); ok {
			barShown = true
		}
		if a.hg.player.epIdx != 1 {
			t.Fatalf("%+v: did not auto-advance to ep-2", tc)
		}
		if quiet && barShown {
			t.Fatalf("%+v: auto-next popped the controls up", tc)
		}
		if !quiet && !barShown {
			t.Fatal("without 清屏 or 全屏 the new episode no longer shows the controls")
		}
		if !tc.full {
			continue
		}
		a.hg.player.lastNav = time.Time{}
		a.hgStepEpisode(-1)
		waitUntil(t, a, tt, "back to ep-1", func() bool {
			if _, ok := tt.Find("进度"); ok {
				barShown = true
			}
			return a.hg.player.epIdx == 0 && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		tt.Frame()
		if _, ok := tt.Find("进度"); ok || barShown {
			t.Fatal("全屏: switching episode popped the controls up")
		}
	}
}

// #350: in 清屏, the window's buttons hide until hovered while a player
// shows, 红果's and 抖音's alike, and nowhere else.
func TestClearScreenHidesWindowButtonsOverPlayers(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: time.Minute, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.switchMode(modeHongguo)
	a.setClear(true)
	tt.Frame()
	if a.buttonsHide {
		t.Fatal("清屏 on 红果's home, no player: the buttons hid")
	}
	a.hgOpenPlayer(hg.Series{ID: "ser-buttons", Title: "按钮剧", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: time.Minute}}, 0)
	waitUntil(t, a, tt, "ep-1 ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	tt.Frame()
	if !a.buttonsHide {
		t.Fatal("清屏 over 红果's player: the buttons still show")
	}
	a.setClear(false)
	tt.Frame()
	if a.buttonsHide {
		t.Fatal("清屏 off: the buttons stayed hidden")
	}

	p := stub("推荐", 1)
	d := withRoots(&app{pages: []*page{p}})
	dt := newTester(d)
	dt.Frame()
	dt.Key(0, ui.KeyJ)
	dt.Frame()
	if !d.clear || !d.buttonsHide {
		t.Fatalf("清屏 over 抖音's player: clear %v, buttons hidden %v", d.clear, d.buttonsHide)
	}
}
