package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hg"
	"douyin/internal/hub"
)

// newSplitPickerEnv is 抖音 in the main pane with 红果 beside it playing
// nothing: its home offers 推荐的剧, its log remembers 看过的剧, and a search
// finds 搜到的剧. dyCanceled reports whether 抖音's video was let go.
func newSplitPickerEnv(t *testing.T) (a *app, tt *ui.Tester, svc *playerStubHGService, streams func() []openedStreamRecord, dyCanceled func() bool) {
	t.Helper()
	const dur = 120 * time.Second
	svc = &playerStubHGService{
		stubHGService: stubHGService{
			discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "ser-feed", Title: "推荐的剧"}}}, nil
			},
			searchFn: func(_ context.Context, q, _ string, _ hg.SearchFilter) (hg.Page[hg.Series], error) {
				return hg.Page[hg.Series]{Items: []hg.Series{{ID: "ser-found", Title: "搜到的剧"}}}, nil
			},
			episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
				return []hg.Episode{{ID: id + "-1", Index: 1, Duration: dur}, {ID: id + "-2", Index: 2, Duration: dur}}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: dur, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, dur)
	a.openHubLog()
	a.recordItem(hub.Item{Source: hub.Hongguo, ID: "ser-seen", Title: "看过的剧", Episode: 2, Duration: dur, Progress: 30 * time.Second, WatchedAt: time.Now()})
	canceled := false
	a.pages[0].list[0].cancel = func() { canceled = true }
	streams = func() []openedStreamRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]openedStreamRecord(nil), *opened...)
	}
	tt.Frame()
	a.splitOpen()
	tt.Frame()
	if !a.split.on || a.split.side != modeHongguo || a.mode != modeDouyin {
		t.Fatalf("分屏 from 抖音: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	return a, tt, svc, streams, func() bool { return canceled }
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
	}
	tt.Frame()
}

// The idle side pane offers its own search, what was watched in its mode and
// what its home has, where it used to say only that nothing played.
func TestSplitPickerFillsTheIdleSide(t *testing.T) {
	t.Parallel()
	a, tt, _, _, _ := newSplitPickerEnv(t)
	waitUntil(t, a, tt, "红果's home beside", func() bool { return tt.HasText("推荐的剧") })
	for _, s := range []string{"副栏搜索框", "最近观看", "看过的剧", "副栏模式"} {
		if _, ok := tt.Find(s); !ok {
			t.Fatalf("the idle side lacks %q: %q", s, tt.Texts())
		}
	}
	shot(t, tt, "split-picker.png")
}

// The other modes for the side are in the menu under the side bar's name,
// not a row of buttons over its picks: one click there puts B站 beside.
func TestSplitSideModeMenuPutsAModeBeside(t *testing.T) {
	t.Parallel()
	a, tt, _, _, _ := newSplitPickerEnv(t)
	if tt.HasText("副栏看 哔哩哔哩") {
		t.Fatalf("the side's modes show before their menu opens: %q", tt.Texts())
	}
	click(t, tt, "副栏模式")
	shotThemes(t, a, tt, "split-mode-menu", func() { // the theme button shuts it
		a.split.menu = sideMenuNone
		tt.Frame()
		a.split.menu = sideMenuMode
	})
	click(t, tt, "副栏看 哔哩哔哩")
	if a.split.side != modeBili || a.mode != modeDouyin || a.split.menu != sideMenuNone || tt.HasText("副栏看 MyYouTube") {
		t.Fatalf("副栏看 哔哩哔哩: side %v, main %v, menu %v, texts %q", a.split.side, a.mode, a.split.menu, tt.Texts())
	}
}

// coversIn reports whether im has loaded each cover asked of it.
func coversIn(im *images) bool {
	for _, p := range im.m {
		if p.loading {
			return false
		}
	}
	return len(im.m) > 0
}

var coverHues = []string{"#d9534f", "#5b8def", "#e0a030", "#3fb27f", "#9b59b6", "#e67e22", "#16a085", "#c0392b", "#2c7be5"}

// shotThemes shoots the window as name.png and, dark, as name-dark.png,
// once its covers have faded in and its menus opened, and goes back to light.
// reopen, if any, opens again what the change of theme shut.
func shotThemes(t *testing.T, a *app, tt *ui.Tester, name string, reopen func()) {
	t.Helper()
	if os.Getenv("DY_SPLIT_SHOT") == "" {
		return
	}
	for _, theme := range []string{"light", "dark"} {
		a.orbit.theme = theme
		if reopen != nil {
			reopen()
		}
		tt.Advance(time.Second)
		tt.Frame()
		shot(t, tt, name+onOff(theme == "dark", "-dark", "")+".png")
	}
	a.orbit.theme = "light"
	tt.Frame()
}

// sameRow reports whether the picks a and b sit side by side, a first.
func sameRow(t *testing.T, tt *ui.Tester, a, b string) bool {
	t.Helper()
	ra, okA := tt.Find(a)
	rb, okB := tt.Find(b)
	if !okA || !okB {
		t.Fatalf("no %q or %q: %q", a, b, tt.Texts())
	}
	return ra.Y == rb.Y && rb.X > ra.X+ra.W/2
}

// 红果's dramas beside are posters, several to a row, where they were rows
// of letterboxed thumbnails; what was watched is a row of its own above.
func TestSplitPickerShowsDramaPosters(t *testing.T) {
	t.Parallel()
	var feed []hg.Series
	for i := range 9 {
		feed = append(feed, hg.Series{ID: fmt.Sprintf("ser-%d", i), Title: fmt.Sprintf("剧 %d · 闪婚后豪门老公宠我上天", i), Actors: []string{"王格格"}, CoverURL: "poster:" + coverHues[i%len(coverHues)]})
	}
	svc := &playerStubHGService{stubHGService: stubHGService{
		discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{Items: feed}, nil
		},
	}}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, time.Minute)
	a.openHubLog()
	for i := range 4 {
		a.recordItem(hub.Item{Source: hub.Hongguo, ID: fmt.Sprintf("seen-%d", i), Title: fmt.Sprintf("看过 %d", i), Cover: "poster:" + coverHues[(i+5)%len(coverHues)],
			Episode: 3 + i, Duration: time.Minute, Progress: 20 * time.Second, WatchedAt: time.Now()})
	}
	a.ensureHG().img.fetch = fakeCover
	tt.Frame()
	a.splitOpen()
	waitUntil(t, a, tt, "posters beside", func() bool { return tt.HasText(feed[8].Title) })
	waitUntil(t, a, tt, "the posters", func() bool { return coversIn(a.hg.img) })
	shotThemes(t, a, tt, "split-picker-hongguo", nil)
	if !sameRow(t, tt, feed[0].Title, feed[1].Title) || !sameRow(t, tt, "看过 3", "看过 2") {
		t.Fatalf("the picks are not side by side: %q", tt.Texts())
	}
}

// B站's videos beside are 16:9 covers two or more to a row.
func TestSplitPickerShowsBiliCovers(t *testing.T) {
	t.Parallel()
	var vids []bili.Video
	for i := range 8 {
		v := bili.Video{BVID: fmt.Sprintf("BV%d", i), Title: fmt.Sprintf("视频 %d：没有切换键的中英输入法，居然能丝滑成这样", i), Cover: "wide:" + coverHues[i%len(coverHues)], Duration: time.Duration(80+i*37) * time.Second}
		v.Owner.Name = "figurich_dev"
		vids = append(vids, v)
	}
	svc := &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) { return vids, nil }}
	a, tt, _ := newBiliTestApp(t, svc)
	a.openHubLog()
	a.recordItem(hub.Item{Source: hub.Bili, ID: "BVseen", Title: "凡人修仙传", Author: "哔哩哔哩国创", Cover: "wide:#2c7be5", Episode: 105, Duration: 20 * time.Minute, Progress: 5 * time.Minute, WatchedAt: time.Now()})
	tt.Frame()
	a.splitOpen()
	a.splitSetSide(modeBili)
	a.ensureBili().img.fetch = fakeCover
	waitUntil(t, a, tt, "covers beside", func() bool { return tt.HasText(vids[7].Title) })
	waitUntil(t, a, tt, "the covers", func() bool { return coversIn(a.bili.img) })
	shotThemes(t, a, tt, "split-picker-bili", nil)
	if !sameRow(t, tt, vids[0].Title, vids[1].Title) {
		t.Fatalf("the picks are not side by side: %q", tt.Texts())
	}
}

// Typing in the side's search box is the side's alone: the main pane's query
// and its shortcuts (⌘4 would open B站 there) stay out of it, and the search
// runs in the side's mode.
func TestSplitPickerSearchIsTheSides(t *testing.T) {
	t.Parallel()
	a, tt, _, _, _ := newSplitPickerEnv(t)
	click(t, tt, "副栏搜索")
	tt.Frame()
	if !tt.Focused("副栏搜索框") {
		t.Fatal("副栏搜索 left the side's search box unfocused")
	}
	tt.Type("tian")
	tt.Key(ui.Cmd, ui.Key4)
	tt.Frame()
	if a.split.picker.query != "tian" || a.query != "" || !a.split.on || a.mode != modeDouyin {
		t.Fatalf("typed into the side: its query %q, the main's %q, 分屏 on %v, main %v", a.split.picker.query, a.query, a.split.on, a.mode)
	}
	tt.Key(0, ui.KeyEnter)
	waitUntil(t, a, tt, "the side's results", func() bool { return tt.HasText("搜到的剧") })
	if a.mode != modeDouyin || a.query != "" {
		t.Fatalf("after the side's search: main %v, its query %q", a.mode, a.query)
	}
}

// A pick plays in the side pane while 抖音 plays on in the main pane: no mode
// switches, and its video is not let go.
func TestSplitPickerPlaysBesideDouyin(t *testing.T) {
	t.Parallel()
	a, tt, _, streams, dyCanceled := newSplitPickerEnv(t)
	prev := a.split.prev
	waitUntil(t, a, tt, "红果's home beside", func() bool { return tt.HasText("推荐的剧") })
	click(t, tt, "推荐的剧")
	waitUntil(t, a, tt, "the pick playing beside", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	tt.Frame()
	if a.mode != modeDouyin || a.split.side != modeHongguo || a.split.prev != prev || dyCanceled() {
		t.Fatalf("the pick: main %v, side %v, prev %v→%v, 抖音 let go %v", a.mode, a.split.side, prev, a.split.prev, dyCanceled())
	}
	if s := streams(); len(s) != 1 || !s[0].player.Playing() || !tt.HasText("推荐的剧 · 第1集") || tt.HasText("副栏搜索框") {
		t.Fatalf("the side after the pick: %d streams, texts %q", len(s), tt.Texts())
	}
}

// 副栏搜索 over a side that plays opens the picker there and closes it again;
// the side's stream and 抖音 in the main pane play on throughout.
func TestSplitSearchTogglesThePickerOverPlayback(t *testing.T) {
	t.Parallel()
	a, tt, _, streams, dyCanceled := newSplitPickerEnv(t)
	a.splitPlay(hub.Item{Source: hub.Hongguo, ID: "ser-feed", Title: "推荐的剧"})
	waitUntil(t, a, tt, "playing beside", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	ep := streams()[0].player
	click(t, tt, "副栏搜索")
	if !tt.HasText("副栏搜索框") || !tt.HasText("返回播放") {
		t.Fatalf("副栏搜索 over playback shows %q", tt.Texts())
	}
	click(t, tt, "返回播放")
	if tt.HasText("副栏搜索框") {
		t.Fatalf("返回播放 left the picker: %q", tt.Texts())
	}
	click(t, tt, "副栏搜索")
	click(t, tt, "副栏搜索")
	if tt.HasText("副栏搜索框") {
		t.Fatal("副栏搜索 twice left the picker open")
	}
	if a.mode != modeDouyin || a.split.side != modeHongguo || ep.closed || !ep.Playing() || dyCanceled() {
		t.Fatalf("after the picker: main %v, side %v, side closed %v, playing %v, 抖音 let go %v", a.mode, a.split.side, ep.closed, ep.Playing(), dyCanceled())
	}
}

// A 番剧 that does not open beside (B站 says -404) shows why there and offers
// 重新选片, which opens the side's picker, where it used to say 正在打开… forever.
func TestSplitSideShowsWhyItDidNotOpen(t *testing.T) {
	t.Parallel()
	const why = "该视频或剧集不存在，或暂未开放观看"
	svc := &stubBiliService{pgcDetailFn: func(context.Context, int64, int64) (bili.PGCSeason, error) {
		return bili.PGCSeason{}, errors.New(why)
	}}
	a, tt, _ := newBiliTestApp(t, svc)
	tt.Frame()
	a.splitOpen()
	a.splitSetSide(modeBili)
	tt.Frame()
	a.splitPlay(hub.Item{Source: hub.Bili, ID: "ss1905711884", Ref: 785544, Title: "凡人修仙传"})
	waitUntil(t, a, tt, "the season's error beside", func() bool {
		return a.bili.player != nil && a.bili.player.detailErr != ""
	})
	tt.Frame()
	if a.mode != modeDouyin || a.split.side != modeBili || tt.HasText("正在打开…") || !tt.HasText("播放出错："+why) {
		t.Fatalf("the side after a failed open: main %v, side %v, texts %q", a.mode, a.split.side, tt.Texts())
	}
	click(t, tt, "重新选片")
	if !tt.HasText("副栏搜索框") {
		t.Fatalf("重新选片 left the picker shut: %q", tt.Texts())
	}
}

// A click a quarter along the side's progress bar seeks its player there.
func TestSplitSideSeekBarSeeks(t *testing.T) {
	t.Parallel()
	a, tt, _, streams, _ := newSplitPickerEnv(t)
	a.splitPlay(hub.Item{Source: hub.Hongguo, ID: "ser-feed", Title: "推荐的剧"})
	waitUntil(t, a, tt, "playing beside", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	tt.Frame()
	shot(t, tt, "split-side-seek.png")
	r, ok := tt.Find("副栏进度")
	if !ok {
		t.Fatalf("no progress bar beside: %q", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/4, r.Y+r.H/2)
	tt.Frame()
	fp := streams()[0].player
	fp.mu.Lock()
	seeks := append([]time.Duration(nil), fp.seeks...)
	fp.mu.Unlock()
	if len(seeks) != 1 || seeks[0] < 29*time.Second || seeks[0] > 31*time.Second {
		t.Fatalf("a click a quarter along 2:00 seeked %v", seeks)
	}
}
