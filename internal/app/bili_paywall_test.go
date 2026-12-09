package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/bili"
)

// #317: a 充电专属 video is labelled on its home card, its page says only a
// preview plays, and a stream ending at the preview's end says so.
func TestBiliPaywallNotice(t *testing.T) {
	t.Parallel()
	const note = "充电专属视频：未给 UP 主充电只能试看前一部分，试看完会停止播放"
	svc := &stubBiliService{}
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{AID: 1, BVID: "BV1qDWg6HE9j", CID: 10, Title: "充电试看片", Duration: 804 * time.Second, PayBadge: "充电专属"}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		v := bili.Video{AID: 1, BVID: bvid, CID: 10, Title: "充电试看片", Duration: 804 * time.Second, PayBadge: "充电专属"}
		return bili.VideoDetail{Video: v, UpowerPreview: true, Pages: []bili.Page{{CID: 10, Index: 1, Duration: 804 * time.Second}}}, nil
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	tt.Frame()
	if !tt.HasText("充电专属") {
		t.Fatal("home card carries no 充电专属 label")
	}
	shot := os.Getenv("DY_PAYWALL_SHOT")
	if shot != "" {
		shoot(t, tt, filepath.Join(shot, "bili-paywall-card.png"))
	}
	if err := tt.Click("充电试看片"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "notice shown", func() bool { return a.bili.player != nil && a.bili.player.detailLoaded && tt.HasText(note) })
	if shot != "" {
		shoot(t, tt, filepath.Join(shot, "bili-paywall-watch.png"))
	}

	bp := a.bili.player
	if !biliPreviewCut(bp, 6*time.Minute, 6*time.Minute) {
		t.Fatal("a 6-minute stream of a 13-minute preview video is not reported as cut")
	}
	if biliPreviewCut(bp, 804*time.Second, 804*time.Second) {
		t.Fatal("reaching the real end reported as a cut preview")
	}
	charged := bp.detail
	charged.UpowerPlay = true
	if n := biliPaywallNotice(charged); n != "" {
		t.Fatalf("an account that charged the UP is still warned: %q", n)
	}
}
