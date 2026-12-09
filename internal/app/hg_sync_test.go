package app

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/hg"
)

func TestHGProgressUploadKeepsPUGCAsSingleVideo(t *testing.T) {
	t.Parallel()
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}}
	a, _ := newHGAuthTestApp(t, acct)
	waitForUploads := func(n int) []hg.CloudProgress {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if ups, _, _ := acct.snapshot(); len(ups) >= n {
				return ups
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d uploads", n)
			}
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	// Opened from search: absent from the cloud history, typed by its detail.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000101", ContentType: hg.ContentTypePUGC}, hg.Episode{ID: "7300000000000000101", Index: 1}, 10*time.Second, time.Minute, true)
	waitForUploads(1)
	// Typed only by its episode listing.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000102"}, hg.Episode{ID: "7300000000000000102", Index: 1, ContentType: hg.ContentTypePUGC}, 10*time.Second, time.Minute, true)
	// A drama stays a series.
	a.hgSyncProgress(hg.Series{ID: "7300000000000000103"}, hg.Episode{ID: "7400000000000000103", Index: 2}, 10*time.Second, time.Minute, true)
	ups := waitForUploads(3)
	for i, want := range []int{hg.BookTypeSingle, hg.BookTypeSingle, 0} {
		if ups[i].BookType != want {
			t.Fatalf("upload %d BookType = %d, want %d", i, ups[i].BookType, want)
		}
	}
}

func TestHGProgressUploadQueuesDistinctSeriesAndCoalescesPerSeries(t *testing.T) {
	t.Parallel()
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, uploadGo: make(chan struct{})}
	a, _ := newHGAuthTestApp(t, acct)
	waitForUploads := func(n int) []hg.CloudProgress {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if ups, _, _ := acct.snapshot(); len(ups) >= n {
				return ups
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d uploads", n)
			}
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	sA := hg.Series{ID: "7300000000000000201", EpisodeCount: 20}
	sB := hg.Series{ID: "7300000000000000202", EpisodeCount: 30}
	sC := hg.Series{ID: "7300000000000000203", EpisodeCount: 40}

	// Upload #1 for series A stays in flight while B (updated twice) and C are queued.
	a.hgSyncProgress(sA, hg.Episode{ID: "epA1", Index: 1}, 10*time.Second, time.Minute, true)
	waitForUploads(1)
	a.hgSyncProgress(sB, hg.Episode{ID: "epB1", Index: 2}, 15*time.Second, time.Minute, true)
	a.hgSyncProgress(sB, hg.Episode{ID: "epB1", Index: 2}, 25*time.Second, time.Minute, true)
	a.hgSyncProgress(sC, hg.Episode{ID: "epC1", Index: 3}, 30*time.Second, time.Minute, true)

	acct.uploadGo <- struct{}{}
	waitForUploads(2)
	acct.uploadGo <- struct{}{}
	waitForUploads(3)
	acct.uploadGo <- struct{}{}

	ups, _, _ := acct.snapshot()
	if len(ups) != 3 {
		t.Fatalf("len(uploads) = %d, want 3: %+v", len(ups), ups)
	}
	if ups[0].Series.ID != sA.ID || ups[0].Position != 10*time.Second {
		t.Fatalf("upload[0] = %+v, want %s @ 10s", ups[0], sA.ID)
	}
	if ups[1].Series.ID != sB.ID || ups[1].Position != 25*time.Second {
		t.Fatalf("upload[1] = %+v, want %s @ 25s", ups[1], sB.ID)
	}
	if ups[2].Series.ID != sC.ID || ups[2].Position != 30*time.Second {
		t.Fatalf("upload[2] = %+v, want %s @ 30s", ups[2], sC.ID)
	}
}

// #343: 全部 / 未看完 / 已看完 over 我的追剧 and 最近观看. A series of several
// episodes is 已看完 once its record, here or in the account, is at the last
// episode, however far into it; replaying that episode from its start keeps
// it there and going back to an earlier one makes it 未看完 again (#346). A
// single episode is 已看完 only once played to its end. Added but not
// started, part way, and an unknown episode count are 未看完.
func TestHGTrackFiltersByWatchedToTheEnd(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	earlier := time.Now().Add(-time.Hour)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{
		{Series: hg.Series{ID: "9006", Title: "手机看完"}, EpisodeID: "c60", EpisodeIndex: 60, EpisodeCount: 60,
			Position: 118 * time.Second, Duration: 2 * time.Minute, UpdatedAt: earlier},
		{Series: hg.Series{ID: "9007", Title: "单集刚看"}, EpisodeIndex: 1, EpisodeCount: 1,
			Position: 5 * time.Second, BookType: hg.BookTypeSingle, UpdatedAt: earlier},
	}}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "cloud history", func() bool { return a.hg.auth.histLoaded })

	hist := a.hg.hist
	for _, s := range []hg.Series{{ID: "9001", Title: "刚追", EpisodeCount: 80}, {ID: "9002", Title: "看到第五集", EpisodeCount: 80}} {
		if _, err := hist.ToggleFavorite(s); err != nil {
			t.Fatal(err)
		}
	}
	_ = hist.RecordProgress(hg.Series{ID: "9002", EpisodeCount: 80}, hg.Episode{ID: "e5", Index: 5}, 30*time.Second)
	_ = hist.RecordProgress(hg.Series{ID: "9004", Title: "集数未知"}, hg.Episode{ID: "x3", Index: 3}, 10*time.Second)
	_ = hist.RecordProgress(hg.Series{ID: "9005", Title: "最后一集刚开始", EpisodeCount: 80}, hg.Episode{ID: "e80", Index: 80, Duration: 2 * time.Minute}, 40*time.Second)
	a.hg.trackRev++

	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v; texts=%q", err, tt.Texts())
		}
		tt.Frame()
	}
	shows := func(want, not []string) {
		t.Helper()
		for _, s := range want {
			if !tt.HasText(s) {
				t.Fatalf("lacks %q: %q", s, tt.Texts())
			}
		}
		for _, s := range not {
			if tt.HasText(s) {
				t.Fatalf("shows %q: %q", s, tt.Texts())
			}
		}
	}
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	click("我的追剧 (2)")
	shows([]string{"全部 (2)", "未看完 (2)", "已看完 (0)"}, nil)
	click("已看完 (0)")
	shows([]string{"还没有看完的剧集", "未看完 (2)"}, []string{"刚追"})

	// Watch both episodes of 看完了 to the end, and follow it.
	done := hg.Series{ID: "9003", Title: "看完了", EpisodeCount: 2}
	a.hgOpenPlayer(done, []hg.Episode{{ID: "d1", Index: 1, Duration: time.Minute}, {ID: "d2", Index: 2, Duration: time.Minute}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "d1 playing", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	last := func() *fakeHGVideoPlayer {
		mu.Lock()
		defer mu.Unlock()
		return (*opened)[len(*opened)-1].player
	}
	last().setErr(io.EOF)
	tt.Frame()
	waitUntil(t, a, tt, "d2 playing", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	last().setPos(20 * time.Second)
	a.hgCheckpoint(true)
	if e, _ := hist.Get("9003"); e.Finished || !hgSeriesDone(e) {
		t.Fatalf("part way into the last episode is not done: %+v", e)
	}
	last().setErr(io.EOF)
	tt.Frame()
	if !a.hg.player.finished {
		t.Fatal("last episode did not finish")
	}
	waitUntil(t, a, tt, "end reported to the account", func() bool {
		acct.mu.Lock()
		defer acct.mu.Unlock()
		n := len(acct.uploads)
		return n > 0 && acct.uploads[n-1].EpisodeIndex == 2 && acct.uploads[n-1].Position == time.Minute
	})
	a.hgStopPlayer()
	if _, err := hist.ToggleFavorite(done); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	shows([]string{"全部 (3)", "未看完 (2)", "已看完 (1)", "看完了"}, []string{"刚追", "看到第五集"})
	click("未看完 (2)")
	shows([]string{"刚追", "看到第五集"}, []string{"看完了"})

	click("最近观看 (6)")
	shows([]string{"全部 (6)", "未看完 (3)", "已看完 (3)", "看到第五集", "集数未知", "单集刚看"}, []string{"看完了", "手机看完", "最后一集刚开始"})
	click("已看完 (3)")
	shows([]string{"看完了", "手机看完", "最后一集刚开始"}, []string{"集数未知", "单集刚看"})

	// #346: 继续播放 replays the last episode of 手机看完, finished on the
	// phone, from its start; the series stays 已看完. Playing an earlier
	// episode makes it 未看完.
	phone := hg.Series{ID: "9006", Title: "手机看完", EpisodeCount: 60}
	a.hgOpenPlayer(phone, []hg.Episode{{ID: "c59", Index: 59, Duration: time.Minute}, {ID: "c60", Index: 60, Duration: time.Minute}}, 1)
	tt.Frame()
	waitUntil(t, a, tt, "c60 replaying", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
	last().setPos(3 * time.Second)
	a.hgCheckpoint(true)
	waitUntil(t, a, tt, "replay reported to the account", func() bool { return a.hg.auth.histBy["9006"].Position == 3*time.Second })
	a.hgStopPlayer()
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	shows([]string{"已看完 (3)", "手机看完"}, nil)

	_ = hist.RecordProgress(phone, hg.Episode{ID: "c59", Index: 59, Duration: time.Minute}, 2*time.Second)
	a.hg.trackRev++
	tt.Frame()
	shows([]string{"已看完 (2)"}, []string{"手机看完"})
}

// #348: a 最近观看 card the account keeps too (its progress synced, so no
// 仅本机) can be removed as well. It stays out after a restart, the series
// stays in 我的追剧, and playing it again brings the card back.
func TestHGRemoveHistoryTheAccountKeeps(t *testing.T) {
	t.Parallel()
	earlier := time.Now().Add(-time.Hour)
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, hist: []hg.CloudProgress{
		{Series: hg.Series{ID: "9101", Title: "误点刷剧"}, EpisodeID: "m2", EpisodeIndex: 2, EpisodeCount: 40, Position: 9 * time.Second, UpdatedAt: earlier},
		{Series: hg.Series{ID: "9102", Title: "追着的剧"}, EpisodeID: "f3", EpisodeIndex: 3, EpisodeCount: 40, Position: 9 * time.Second, UpdatedAt: earlier.Add(-time.Minute)},
	}}
	a, tt, _, _ := newHGPlayerTestEnv(t, &playerStubHGService{}, time.Minute)
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "cloud history", func() bool { return a.hg.auth.histLoaded })
	if _, err := a.hg.hist.ToggleFavorite(hg.Series{ID: "9102", Title: "追着的剧", EpisodeCount: 40}); err != nil {
		t.Fatal(err)
	}
	a.hg.trackRev++
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()

	remove := func(title string) {
		t.Helper()
		if err := tt.Click("最近观看 (2)"); err != nil {
			t.Fatalf("%v; texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if tt.HasText("仅本机") {
			t.Fatalf("an account record shows 仅本机: %q", tt.Texts())
		}
		if r, ok := tt.Find(title); !ok || tt.Click("删除记录") != nil {
			t.Fatalf("no 删除记录 for %q (%v): %q", title, r, tt.Texts())
		}
		tt.Frame()
	}
	remove("误点刷剧")
	if !tt.HasText("最近观看 (1)") || tt.HasText("误点刷剧") {
		t.Fatalf("removed card still listed: %q", tt.Texts())
	}

	reopened, err := hg.NewHistoryStore(filepath.Join(a.hgDir(), "hongguo-history.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.hg.hist = reopened
	a.hgRefreshCloud()
	waitUntil(t, a, tt, "account reread", func() bool { au := &a.hg.auth; return !au.histLoading && !au.favLoading && !au.resvLoading })
	a.hg.trackRev++
	tt.Frame()
	if tt.HasText("误点刷剧") {
		t.Fatalf("removed card back after a restart: %q", tt.Texts())
	}

	// 删除记录 on a followed series leaves it followed.
	if err := tt.Click("删除记录"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("暂无观看历史") || !reopened.IsFavorited("9102") || !tt.HasText("我的追剧 (1)") {
		t.Fatalf("removing a followed series' card: fav=%v texts=%q", reopened.IsFavorited("9102"), tt.Texts())
	}

	_ = reopened.RecordProgress(hg.Series{ID: "9101", Title: "误点刷剧", EpisodeCount: 40}, hg.Episode{ID: "m3", Index: 3}, 4*time.Second)
	a.hg.trackRev++
	tt.Frame()
	if !tt.HasText("误点刷剧") {
		t.Fatalf("played again but not listed: %q", tt.Texts())
	}
}
