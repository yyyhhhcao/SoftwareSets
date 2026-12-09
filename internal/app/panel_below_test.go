package app

import (
	"fmt"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/rr"
	"douyin/internal/yt"

	"github.com/egoist/mygo/ui"
)

// #325: 互动面板位置 下方 puts every mode's comments or live chat under the
// video, in 网页全屏 as out of it, and closing the panel gives the video its
// room back. Beside the video stays the default. 抖音's live chat shows in
// neither place in 网页全屏, so it is checked out of it only.
func TestPanelBelowTheVideoInEveryMode(t *testing.T) {
	t.Parallel()
	type setup struct {
		view  func(c *ui.Context)
		head  string // the name of a control in the panel's head
		close func()
	}
	modes := []struct {
		name string
		open func(a *app, theater bool) setup
	}{
		{"抖音直播", func(a *app, _ bool) setup {
			p := stub("直播", 1)
			p.list[0].v.Live = &dy.Live{WebRID: "123"}
			a.pages, a.feed, a.picks = []*page{p}, p, stub("精选", 1)
			a.liveChat = &liveRoomView{room: p.list[0].v.Live}
			return setup{a.view, "关闭直播互动", func() { a.liveChat.hidden = true }}
		}},
		{"B 站直播", func(a *app, theater bool) setup {
			b := &biliApp{live: &biliLivePlayer{room: bili.LiveRoom{RoomID: 7, UName: "主播乙"}, drawerOpen: true, drawerInit: true}}
			a.bili = b
			return setup{func(c *ui.Context) { a.biliLivePlayerView(c, b, &biliPage{}) }, onOff(theater, "主播乙", "收起互动栏"), func() { b.live.drawerOpen = false }}
		}},
		{"YouTube", func(a *app, _ bool) setup {
			y := &ytApp{player: &ytPlayer{video: yt.Video{ID: "v1", Author: "频道丙"}, drawerOpen: true, drawerInit: true}}
			a.yt = y
			return setup{func(c *ui.Context) { a.ytPlayerView(c, y, &ytPage{}) }, "收起侧栏", func() { y.player.drawerOpen = false }}
		}},
		{"红果", func(a *app, _ bool) setup {
			h := &hgApp{player: &hgPlayer{series: hg.Series{ID: "s1", Title: "短剧丁"}, episodes: []hg.Episode{{ID: "e1", Index: 1}}, drawerOpen: true, drawerInit: true}}
			a.hg = h
			return setup{func(c *ui.Context) { a.hgPlayerView(c, h, &hgPage{}) }, "收起选集", func() { h.player.drawerOpen = false }}
		}},
		{"人人", func(a *app, _ bool) setup {
			r := &rrApp{player: &rrPlayer{drama: rr.Drama{ID: "d1", Title: "美剧戊"}, drawerOpen: true, drawerInit: true}}
			a.rr = r
			return setup{func(c *ui.Context) { a.rrPlayerView(c, r, nil) }, "收起侧栏", func() { r.player.drawerOpen = false }}
		}},
	}
	for _, m := range modes {
		name := m.name
		for _, theater := range []bool{false, true} {
			if theater && name == "抖音直播" {
				continue
			}
			a := &app{commentsBelow: true, theater: theater}
			s := m.open(a, theater)
			tt := ui.NewTester(func(c *ui.Context) {
				testViewMu.Lock()
				defer testViewMu.Unlock()
				ui.Column(c).Fill().Children(func() { s.view(c) })
			}, 1100, 760)
			tt.Frame()
			tt.Frame()
			shot(t, tt, fmt.Sprintf("below-%s-%v.png", name, theater))
			split, ok := tt.Access("互动面板分隔条")
			if !ok {
				t.Fatalf("%s (网页全屏 %v): no divider, the panel is not under the video; texts %q", name, theater, tt.Texts())
			}
			divY := split.Bounds.Y + split.Bounds.H - a.commentsH - 6
			info, ok := tt.Access(s.head)
			head := info.Bounds
			if !ok || head.Y <= divY {
				t.Fatalf("%s (网页全屏 %v): divider at %v, panel head %q at %+v (%v): want it under the video", name, theater, divY, s.head, head, ok)
			}
			if head.X+head.W < 1100-200 && s.head != "主播乙" {
				t.Fatalf("%s (网页全屏 %v): the panel's close button at x %v: the panel does not span the window", name, theater, head.X)
			}
			s.close()
			tt.Frame()
			if _, ok := tt.Access("互动面板分隔条"); ok {
				t.Fatalf("%s (网页全屏 %v): closed, the panel still splits the room", name, theater)
			}
		}
	}
}

// Under the video 红果's 选集 grid holds more episodes a row than beside it;
// ↓ while 选集 picks still moves to the episode right under the one picked.
func TestHGPickDownUnderTheVideo(t *testing.T) {
	t.Parallel()
	eps := make([]hg.Episode, 40)
	for i := range eps {
		eps[i] = hg.Episode{ID: fmt.Sprintf("e%d", i), Index: i + 1}
	}
	hp := &hgPlayer{series: hg.Series{ID: "s1", Title: "短剧丁"}, episodes: eps}
	a := &app{commentsBelow: true, hg: &hgApp{player: hp}}
	hp.togglePicker()
	tt := ui.NewTester(func(c *ui.Context) {
		testViewMu.Lock()
		defer testViewMu.Unlock()
		a.hgPickerKeys(c)
		ui.Column(c).Fill().Children(func() { a.hgPlayerView(c, a.hg, &hgPage{}) })
	}, 1100, 760)
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	first, _ := tt.Access("第1集")
	picked, ok := tt.Access(fmt.Sprintf("第%d集", hp.pick+1))
	if !ok || hp.pick <= hgPickCols || picked.Bounds.X != first.Bounds.X || picked.Bounds.Y <= first.Bounds.Y {
		t.Fatalf("↓ picked episode %d at %+v, want the one right under 第1集 at %+v", hp.pick+1, picked.Bounds, first.Bounds)
	}
}
