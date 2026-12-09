package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/bili"
)

// 分享 under a B 站 video copies its link at once (#359; the part's, past
// the first, #309) and a right click its BV, in 经典 and in 沉浸's 详情; an
// episode of 番剧 with no BV copies its ep link; a live room its room's.
func TestBiliShareCopiesLinks(t *testing.T) {
	var copied []string
	oldCopy := copyText
	copyText = func(s string) error { copied = append(copied, s); return nil }
	defer func() { copyText = oldCopy }()
	last := func() string {
		if len(copied) == 0 {
			return ""
		}
		return copied[len(copied)-1]
	}

	svc := &stubBiliService{}
	svc.livePlayURLFn = func(_ context.Context, roomID int64, _ int) (bili.LivePlayback, error) {
		return bili.LivePlayback{RoomID: roomID, LiveStatus: 1, Quality: 10000, QualityLabel: "原画", URLs: []string{"https://live.example/a.flv"}}, nil
	}
	a, tt := newBiliPlayingApp(t, svc)
	tt.SetSize(1400, 860)
	bp := a.bili.player
	bp.detail.Pages = append(bp.detail.Pages, bili.Page{CID: 3002, Index: 2, Part: "下集", Duration: time.Minute})
	bp.partIdx = 1
	tt.Frame()

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("分享")
	if got := last(); got != "https://www.bilibili.com/video/BV1cm0000001?p=2" || !tt.HasText("已复制视频链接") {
		t.Fatalf("分享 copied %q, texts %q", got, tt.Texts())
	}
	if err := tt.RightClick("分享"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := last(); got != "BV1cm0000001" || !tt.HasText("已复制 BV 号") {
		t.Fatalf("分享's right click copied %q, texts %q", got, tt.Texts())
	}

	click("沉浸布局")
	click("详情")
	click("分享")
	if got := last(); got != "https://www.bilibili.com/video/BV1cm0000001?p=2" {
		t.Fatalf("沉浸 复制链接 copied %q", got)
	}
	click("经典布局")

	// An episode with no video of its own: no 点赞 nor 三连, and 分享 copies
	// the episode's link.
	bp.pgc = &bili.PGCSeason{SeasonID: 33, Title: "测试番剧", Episodes: []bili.PGCEpisode{{EPID: 777, CID: 3001, Title: "1"}}}
	bp.pgcEpIdx = 0
	bp.video.AID, bp.video.BVID = 0, ""
	tt.Frame()
	if _, ok := tt.Access("一键三连"); ok {
		t.Fatal("an episode with no BV shows 一键三连")
	}
	n := len(copied)
	click("分享")
	if len(copied) != n+1 || last() != "https://www.bilibili.com/bangumi/play/ep777" {
		t.Fatalf("番剧 分享 copied %q", copied[n:])
	}

	a.biliOpenLive(bili.LiveRoom{RoomID: 7, Title: "深夜电台", UName: "主播"})
	waitUntil(t, a, tt, "live playing", func() bool { return a.bili.live != nil && a.bili.live.pl.vp != nil && !a.bili.live.loading })
	click("复制直播间链接")
	if got := last(); got != "https://live.bilibili.com/7" || !tt.HasText("已复制直播间链接") {
		t.Fatalf("live copied %q, texts %q", got, tt.Texts())
	}
}
