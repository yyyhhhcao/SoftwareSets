package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

// 刷剧 (#47) plays a random drama from 发现 at once; ↓ and the wheel play
// another one, ↑ the one before, and Back leaves for the root it came from.
func TestHGFeedSwipesDramas(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{
				{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"},
			}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	first := playing()
	if !tt.HasText("滚动或 ↑↓") || !tt.HasText("换一部") {
		t.Fatalf("刷剧 does not say how to move on: %q", tt.Texts())
	}

	tt.Key(0, ui.KeyDown)
	tt.Frame()
	waitUntil(t, a, tt, "another drama after ↓", func() bool { return playing() != "" && playing() != first })
	second := playing()
	if a.hg.player.epIdx != 0 {
		t.Fatalf("↓ moved to episode %d of %s; want another drama from its first episode", a.hg.player.epIdx, second)
	}

	a.hg.feedNav = a.hg.feedNav.Add(-time.Second) // past the wheel's debounce
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	waitUntil(t, a, tt, "the drama before after ↑", func() bool { return playing() == first })

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hg.root != hgRootDiscover || a.hg.top() != nil || a.hg.player != nil {
		t.Fatalf("Back from 刷剧: root %v, page %+v", a.hg.root, a.hg.top())
	}
}

// 刷剧 (#62) stays in 网页全屏 from one drama to the next; its 选集 panel does
// not open by itself on each drama, but stays as the user left it; and set to
// 漫剧 it plays only 漫剧, at once and after, kept for the next launch.
func TestHGFeedKeepsScreenPanelAndScope(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			switch channel {
			case "推荐":
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
			case "漫剧":
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "m1", Title: "修仙漫"}, {ID: "m2", Title: "重生漫"}, {ID: "m3", Title: "系统漫"}}}, nil
			}
			return hg.Page[hg.Series]{}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	next := func(what string) string {
		t.Helper()
		before := playing()
		a.hg.feedNav = time.Time{} // past the wheel's debounce
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		waitUntil(t, a, tt, what, func() bool { return playing() != "" && playing() != before })
		return playing()
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	if a.hg.player.drawerOpen {
		t.Fatal("刷剧 opened 选集 by itself")
	}

	a.toggleTheater()
	next("another drama in 网页全屏")
	if !a.theater || a.hg.player.drawerOpen {
		t.Fatalf("after ↓: 网页全屏 %v, 选集 open %v", a.theater, a.hg.player.drawerOpen)
	}
	a.hg.player.drawerOpen, a.hg.player.drawerTab = true, hgDrawerTabEpisodes // as its 选集 chip opens it
	next("another drama with 选集 open")
	if hp := a.hg.player; !a.theater || !hp.drawerOpen || hp.drawerTab != hgDrawerTabEpisodes {
		t.Fatalf("after ↓ with 选集 open: 网页全屏 %v, open %v tab %d", a.theater, hp.drawerOpen, hp.drawerTab)
	}

	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("刷剧范围：漫剧"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	isComic := func() bool { return len(playing()) > 0 && playing()[0] == 'm' }
	waitUntil(t, a, tt, "a 漫剧 at once", isComic)
	for range 2 {
		if next("the next 漫剧"); !isComic() {
			t.Fatalf("刷剧 set to 漫剧 played %s", playing())
		}
	}
	if a.current().HGFeedScope != "漫剧" {
		t.Fatalf("saved scope %q", a.current().HGFeedScope)
	}
}

// 刷剧 set to 换一集 (#62): the wheel and ↑/↓ go through a drama's episodes,
// past its last to the next drama and before its first back to the one
// before; the choice is kept for the next launch.
func TestHGFeedSwipesEpisodes(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootFeed)
	tt.Frame()
	at := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return fmt.Sprintf("%s#%d", hp.series.ID, hp.epIdx)
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return at() != "" })
	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("刷剧下滑：换一集"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	swipe := func(key ui.Key, what string, want func(before, now string) bool) string {
		t.Helper()
		before := at()
		a.hg.feedNav, a.hg.player.lastNav = time.Time{}, time.Time{} // past the debounces
		tt.Key(0, key)
		tt.Frame()
		waitUntil(t, a, tt, what, func() bool { return at() != "" && at() != before })
		if !want(before, at()) {
			t.Fatalf("%s: %s, then %s", what, before, at())
		}
		return at()
	}
	drama := func(s string) string { return s[:2] }
	first := at()
	swipe(ui.KeyDown, "the next episode", func(b, n string) bool { return drama(n) == drama(b) && n[3:] == "1" })
	swipe(ui.KeyDown, "past the last episode, the next drama", func(b, n string) bool { return drama(n) != drama(b) && n[3:] == "0" })
	swipe(ui.KeyUp, "before the first episode, the drama before", func(b, n string) bool { return drama(n) == drama(first) })
	if !a.current().HGFeedEpisodes {
		t.Fatal("换一集 not kept")
	}
}

// 看完整 (#251) leaves 刷剧 for the drama's 详情, where any episode plays and
// ↓ no longer moves to another drama; Back comes back to 刷剧 on that drama.
func TestHGFeedWatchWholeOpensDetailAndComesBack(t *testing.T) {
	t.Parallel()
	svc := &stubHGService{
		discoverFn: func(_ context.Context, channel, _ string) (hg.Page[hg.Series], error) {
			if channel != "推荐" {
				return hg.Page[hg.Series]{}, nil
			}
			return hg.Page[hg.Series]{Items: []hg.Series{{ID: "s1", Title: "逆袭龙王"}, {ID: "s2", Title: "太奶奶驾到"}, {ID: "s3", Title: "闪婚总裁"}}}, nil
		},
		episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: id + "-1", Index: 1}, {ID: id + "-2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	if err := tt.Click("刷剧"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	playing := func() string {
		if hp := a.hg.player; hp != nil && hp.feed && a.hgPlaying() && len(hp.episodes) > 0 {
			return hp.series.ID
		}
		return ""
	}
	waitUntil(t, a, tt, "a drama playing in 刷剧", func() bool { return playing() != "" })
	drama := playing()

	tt.Move(400, 200) // the top bar shows
	tt.Frame()
	if err := tt.Click("看完整"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if top := a.hg.top(); top == nil || top.kind != hgPageDetail || top.seriesID != drama || a.hg.player != nil {
		t.Fatalf("看完整 on %s: page %+v, player %v", drama, top, a.hg.player != nil)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	waitUntil(t, a, tt, "刷剧 on the same drama after Back", func() bool { return playing() == drama })
	if a.hg.root != hgRootFeed {
		t.Fatalf("Back from 看完整 left 刷剧 for root %v", a.hg.root)
	}
}
