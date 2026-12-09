package app

import (
	"fmt"
	"image"
	"testing"
	"time"

	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/rr"
	"douyin/internal/tvbox"
	"github.com/egoist/mygo/ui"
)

func BenchmarkUIFastpaths(b *testing.B) {
	b.Run("LiveFilter5000", func(b *testing.B) {
		channels := make([]tvbox.LiveChannel, 5000)
		for i := range channels {
			channels[i].Name = fmt.Sprintf("Channel %04d", i)
		}
		t := tvApp{liveGroups: []tvbox.LiveGroup{{Channels: channels}}, liveFilter: "CHANNEL 49"}
		b.ReportAllocs()
		for b.Loop() {
			if got := t.liveChannels(); len(got) != 100 || got[0].Name != "Channel 4900" {
				b.Fatal("wrong filtered channels")
			}
		}
	})
	b.Run("HubHistory2000", func(b *testing.B) {
		a := &app{}
		for i := range 2000 {
			a.hubUI.items = append(a.hubUI.items, hub.Item{Source: hub.Douyin, ID: fmt.Sprint(i), Title: "最近观看", WatchedAt: time.Now().Add(-time.Duration(i) * time.Hour)})
		}
		tt := ui.NewTester(func(c *ui.Context) { a.hubFilters(c); a.hubHistoryBody(c, 960, 2) }, 1100, 760)
		if !tt.HasText("今天") {
			b.Fatal("timeline not displayed")
		}
		b.ReportAllocs()
		for b.Loop() {
			tt.Frame()
		}
	})
	b.Run("HGTrack2000", func(b *testing.B) {
		store, _ := hg.NewHistoryStore("")
		for i := range 2000 {
			series := hg.Series{ID: fmt.Sprint(i), Title: "最近观看剧集"}
			if err := store.RecordProgress(series, hg.Episode{ID: "ep", Index: 1}, time.Minute); err != nil {
				b.Fatal(err)
			}
		}
		h := &hgApp{hist: store, trackTab: 1, trackPicked: true}
		a := &app{hg: h}
		tt := ui.NewTester(func(c *ui.Context) { a.hgTrackView(c, h) }, 1100, 760)
		if !tt.HasText("最近观看剧集") {
			b.Fatal("history not displayed")
		}
		b.ReportAllocs()
		for b.Loop() {
			tt.Frame()
		}
	})
	b.Run("RRDeepGrid240", func(b *testing.B) {
		ch := rr.Channel{ID: "home", Name: "首页"}
		r := &rrApp{channels: []rr.Channel{ch}}
		f := r.homeFeed(rrChannelFeedKey(ch))
		f.loaded, f.hasMore = true, false
		pic := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 160, 240)))
		r.img = &images{m: map[string]*picture{}}
		ds := make([]rr.Drama, 240)
		for i := range ds {
			id := fmt.Sprint(i)
			ds[i] = rr.Drama{ID: id, Title: "剧集 " + id, CoverURL: id}
			r.img.m[id] = &picture{bmp: pic, bytes: 160 * 240 * 4}
			r.img.bytes += 160 * 240 * 4
		}
		f.sections = []rr.Section{{ID: "s", Name: "推荐", Items: ds}}
		a := &app{rr: r}
		tt := ui.NewTester(func(c *ui.Context) { defer r.img.sweep(); a.rrHomeView(c, r) }, 1100, 760)
		for range 12 {
			tt.Wheel(525, 500, 0, 600)
			tt.Advance(300 * time.Millisecond)
		}
		b.ReportAllocs()
		for b.Loop() {
			tt.Frame()
		}
		b.ReportMetric(float64(len(r.img.m)), "pictures")
		b.ReportMetric(float64(r.img.bytes), "tracked-pixel-bytes")
	})
	b.Run("BiliLinks", func(b *testing.B) {
		a := &app{}
		const text = "看 https://www.bilibili.com/video/BV1xx411c7mu 和 BV1xx411c7mu！"
		b.ReportAllocs()
		for b.Loop() {
			if got := a.biliLinkify(nil, text); len(got) != 5 {
				b.Fatalf("wrong links: %v", got)
			}
		}
	})
	b.Run("DanmakuAfter512Comments", func(b *testing.B) {
		a := &app{}
		text := make([]string, 512)
		for i := range text {
			text[i] = fmt.Sprintf("评论 %d", i)
		}
		b.ReportAllocs()
		var stable int
		for b.Loop() {
			original := a.danmakuText("正在飞的弹幕")
			for _, s := range text {
				a.emojiSpans(s, 13, 0)
			}
			if a.danmakuText("正在飞的弹幕") == original {
				stable++
			}
		}
		b.ReportMetric(float64(stable)/float64(b.N), "reused-shape/op")
	})
}
