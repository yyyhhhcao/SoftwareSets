package app

import (
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/yt"
)

func TestHubBiliProgressThrottleAndFinish(t *testing.T) {
	a := newHubApp(t)
	t.Cleanup(func() { _ = a.hub.Flush() })
	a.ensureBili()

	dur := 2 * time.Minute
	vp := &fakeHGVideoPlayer{playing: true, pos: 5 * time.Second, dur: dur}
	bp := &biliPlayer{
		video: bili.Video{
			AID:      101,
			BVID:     "BV1sync12345",
			CID:      202,
			Title:    "B站进度同步测试",
			Owner:    bili.Author{Name: "UP主"},
			Duration: dur,
		},
		pl: players{vp: vp},
	}
	a.bili.player = bp

	// Simulate 60fps playback ticks within the throttle window: Hub should only
	// be written once on the first tick, not on every frame.
	startRev := a.hubRev
	for i := range 60 {
		at := 5*time.Second + time.Duration(i)*16*time.Millisecond
		vp.pos = at
		a.biliTick(bp, at, dur)
	}
	if got := a.hubRev - startRev; got != 1 {
		t.Fatalf("60 rapid ticks caused %d hub writes, want 1", got)
	}

	// Once biliProgressReportInterval elapses, the next non-forced tick writes.
	bp.lastHubWall = time.Now().Add(-biliProgressReportInterval - time.Second)
	vp.pos = 25 * time.Second
	a.biliTick(bp, 25*time.Second, dur)
	if got := a.hubRev - startRev; got != 2 {
		t.Fatalf("after interval elapsed, hub writes = %d, want 2", got)
	}

	// Reaching the end of the video must force-report completion to Hub so the
	// card shows 已看完 instead of staying at the last throttled timestamp.
	vp.pos = dur - 100*time.Millisecond
	a.biliTick(bp, dur-100*time.Millisecond, dur)
	if !bp.finished {
		t.Fatal("expected bp.finished = true at end of playback")
	}
	items := a.hub.Recent(0)
	if len(items) != 1 {
		t.Fatalf("hub items = %+v, want 1", items)
	}
	it := items[0]
	if it.Source != hub.Bili || it.ID != "BV1sync12345" {
		t.Fatalf("unexpected item = %+v", it)
	}
	if it.Duration != dur || it.Progress != dur {
		t.Fatalf("finished item duration=%v progress=%v, want both %v", it.Duration, it.Progress, dur)
	}
	if txt := hubProgressText(it); txt != "已看完" {
		t.Fatalf("hubProgressText = %q, want 已看完", txt)
	}
}

func TestHubYouTubeCheckpointLiveSeekAndFinish(t *testing.T) {
	a := newHubApp(t)
	t.Cleanup(func() { _ = a.hub.Flush() })
	a.ensureYT()

	// 1. Livestream: must record Live:true with zero Progress/Duration and throttle ticks.
	liveVP := &fakeHGVideoPlayer{playing: true, pos: 45 * time.Second, dur: 0}
	liveYP := &ytPlayer{
		video: yt.Video{
			ID:     "yt-live-1",
			Title:  "YouTube 直播测试",
			Author: "LiveChannel",
			IsLive: true,
		},
		pl: players{vp: liveVP},
	}
	a.yt.player = liveYP

	rev0 := a.hubRev
	for i := range 30 {
		at := 45*time.Second + time.Duration(i)*16*time.Millisecond
		liveVP.pos = at
		a.ytUpdatePlayback(liveYP, at, 0)
	}
	if got := a.hubRev - rev0; got != 1 {
		t.Fatalf("live stream 30 ticks caused %d hub writes, want 1", got)
	}
	items := a.hub.Recent(0)
	if len(items) != 1 {
		t.Fatalf("hub items = %+v, want 1", items)
	}
	if !items[0].Live || items[0].Progress != 0 || items[0].Duration != 0 {
		t.Fatalf("live item leaked VOD progress: %+v", items[0])
	}
	if txt := hubProgressText(items[0]); txt != "直播" {
		t.Fatalf("live hubProgressText = %q, want 直播", txt)
	}

	// 2. VOD: periodic throttle, seek checkpoint, and finish completion.
	dur := 3 * time.Minute
	vodVP := &fakeHGVideoPlayer{playing: true, pos: 10 * time.Second, dur: dur}
	vodYP := &ytPlayer{
		video: yt.Video{
			ID:          "yt-vod-1",
			Title:       "YouTube 点播测试",
			Author:      "Creator",
			DurationSec: int(dur / time.Second),
		},
		pl: players{vp: vodVP},
	}
	a.yt.player = vodYP

	rev1 := a.hubRev
	for i := range 30 {
		at := 10*time.Second + time.Duration(i)*16*time.Millisecond
		vodVP.pos = at
		a.ytUpdatePlayback(vodYP, at, dur)
	}
	if got := a.hubRev - rev1; got != 1 {
		t.Fatalf("vod 30 ticks caused %d hub writes, want 1", got)
	}

	// Periodic checkpoint after ytCheckpointInterval.
	vodYP.lastHubWall = time.Now().Add(-ytCheckpointInterval - time.Second)
	vodVP.pos = 30 * time.Second
	a.ytUpdatePlayback(vodYP, 30*time.Second, dur)
	if got := a.hubRev - rev1; got != 2 {
		t.Fatalf("after interval elapsed, hub writes = %d, want 2", got)
	}

	// Seeking immediately checkpoints the new position.
	a.ytSeekRelative(40 * time.Second)
	if got := a.hubRev - rev1; got != 3 {
		t.Fatalf("seek should checkpoint immediately; writes = %d, want 3", got)
	}
	var vodItem hub.Item
	for _, it := range a.hub.Recent(0) {
		if it.ID == "yt-vod-1" {
			vodItem = it
		}
	}
	if vodItem.Progress != 70*time.Second || vodItem.Duration != dur {
		t.Fatalf("after seek, item progress=%v dur=%v, want 70s / %v", vodItem.Progress, vodItem.Duration, dur)
	}

	// Seeking backwards from 70s to 30s must overwrite Hub progress to 30s (not keep 70s).
	a.ytSeekRelative(-40 * time.Second)
	if got := a.hubRev - rev1; got != 4 {
		t.Fatalf("seek back should checkpoint immediately; writes = %d, want 4", got)
	}
	for _, it := range a.hub.Recent(0) {
		if it.ID == "yt-vod-1" {
			vodItem = it
		}
	}
	if vodItem.Progress != 30*time.Second || vodItem.Duration != dur {
		t.Fatalf("after seek back, item progress=%v dur=%v, want 30s / %v", vodItem.Progress, vodItem.Duration, dur)
	}

	// Clear seeking flag and play to completion.
	vodYP.seeking = false
	vodVP.pos = dur - 200*time.Millisecond
	a.ytUpdatePlayback(vodYP, dur-200*time.Millisecond, dur)
	if !vodYP.finished {
		t.Fatal("expected vodYP.finished = true at end of playback")
	}
	for _, it := range a.hub.Recent(0) {
		if it.ID == "yt-vod-1" {
			vodItem = it
		}
	}
	if vodItem.Progress != dur || vodItem.Duration != dur {
		t.Fatalf("finished vod item progress=%v dur=%v, want both %v", vodItem.Progress, vodItem.Duration, dur)
	}
	if txt := hubProgressText(vodItem); txt != "已看完" {
		t.Fatalf("finished vod hubProgressText = %q, want 已看完", txt)
	}
}

func TestHubHongguoRecordsDuration(t *testing.T) {
	a := newHubApp(t)
	t.Cleanup(func() { _ = a.hub.Flush() })
	h := a.ensureHG()
	t.Cleanup(func() { _ = h.hist.Flush() })

	dur := 90 * time.Second
	vp := &fakeHGVideoPlayer{playing: true, pos: 30 * time.Second, dur: dur}
	series := hg.Series{ID: "hg-s1", Title: "红果测试短剧", CoverURL: "https://example.com/c.jpg"}
	ep := hg.Episode{ID: "ep-1", Index: 1, Title: "第1集"}
	hp := &hgPlayer{
		series:   series,
		episodes: []hg.Episode{ep},
		epIdx:    0,
		pl:       players{vp: vp},
	}
	h.player = hp

	a.hgCheckpoint(true)

	items := a.hub.Recent(0)
	if len(items) != 1 {
		t.Fatalf("hub items = %+v, want 1", items)
	}
	it := items[0]
	if it.Source != hub.Hongguo || it.ID != "hg-s1" || it.Episode != 1 {
		t.Fatalf("unexpected hub item = %+v", it)
	}
	if it.Duration != dur || it.Progress != 30*time.Second {
		t.Fatalf("hub item duration=%v progress=%v, want %v / 30s", it.Duration, it.Progress, dur)
	}
	if txt := hubProgressText(it); txt != "看到 00:30 / 01:30" {
		t.Fatalf("hubProgressText = %q, want 看到 00:30 / 01:30", txt)
	}

	// HistoryStore should also preserve Duration so hgHubItem returns it.
	entry, ok := h.hist.Get("hg-s1")
	if !ok {
		t.Fatal("missing hongguo history entry")
	}
	if got := hgHubItem(entry); got.Duration != dur {
		t.Fatalf("hgHubItem duration = %v, want %v", got.Duration, dur)
	}

	// Finishing the final episode records completion in Hub.
	vp.pos = dur - 100*time.Millisecond
	a.hgTick(hp, dur-100*time.Millisecond, dur)
	if !hp.finished {
		t.Fatal("expected hp.finished = true")
	}
	items = a.hub.Recent(0)
	if len(items) != 1 || items[0].Progress != dur || items[0].Duration != dur {
		t.Fatalf("finished hongguo hub item = %+v, want progress=dur=%v", items, dur)
	}
	if txt := hubProgressText(items[0]); txt != "已看完" {
		t.Fatalf("finished hongguo hubProgressText = %q, want 已看完", txt)
	}
	if err := h.hist.Flush(); err != nil {
		t.Fatalf("flush hongguo history: %v", err)
	}
	if err := a.hub.Flush(); err != nil {
		t.Fatalf("flush hub log: %v", err)
	}
}
