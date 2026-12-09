package app

import (
	"context"
	"testing"
	"time"

	"douyin/internal/bili"
)

// A B 站 DASH video opens at once, as HLS, and opens again where it is to
// play above 2×, which on macOS waits for its tracks to be read whole
// (#303, #284).
func TestBiliDASHOpensFastAndReopensAbove2x(t *testing.T) {
	if !hlsRateCap {
		t.Skip("only macOS plays DASH as HLS")
	}
	t.Parallel()
	svc := &stubBiliService{playURLFn: func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
		return bili.Playback{BVID: bvid, CID: cid, Quality: 80, Duration: 31 * time.Minute, DASH: &bili.DASHStream{
			Video: bili.DASHMedia{ID: 80, URLs: []string{"https://cdn.example/1080p.m4s"}, InitRange: "0-99", IndexRange: "100-199", Codecs: "avc1.640032"},
		}}, nil
	}}
	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.biliOpenVideo(bili.Video{BVID: "BV1MFCgzKEcs", CID: 1, Title: "31 分钟长片", Duration: 31 * time.Minute})
	waitUntil(t, a, tt, "opened", func() bool { return opened.len() == 1 && a.bili.player.pl.vp != nil && !a.bili.player.loading })
	if opened.at(0).opts.FastRates {
		t.Fatal("opened at 1× waiting for whole tracks")
	}
	bp := a.bili.player
	opened.at(0).setPos(time.Minute)

	a.setSpeed(modeBili, 3)
	waitUntil(t, a, tt, "opened again", func() bool { return opened.len() == 2 && bp.pl.vp != nil && !bp.loading })
	again := opened.at(1)
	again.mu.Lock()
	seeks := again.seeks
	again.mu.Unlock()
	if !again.opts.FastRates || len(seeks) == 0 || seeks[0] != time.Minute {
		t.Fatalf("3× reopened with FastRates %v, seeking %v", again.opts.FastRates, seeks)
	}
	a.setSpeed(modeBili, 1.5)
	tt.Frame()
	if opened.len() != 2 {
		t.Fatal("back under 2× opened again")
	}
}
