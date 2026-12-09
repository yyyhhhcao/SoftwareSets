package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
	"douyin/internal/media"
)

type fakeHGVideoPlayer struct {
	mu      sync.Mutex
	url     string
	opts    media.StreamOptions
	playing bool
	closed  bool
	err     error
	pos     time.Duration
	dur     time.Duration
	seeking bool
	volume  float64
	muted   bool
	speed   float64
	seeks   []time.Duration
}

func (f *fakeHGVideoPlayer) Play() {
	f.mu.Lock()
	f.playing = true
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) Pause() {
	f.mu.Lock()
	f.playing = false
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) Playing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.playing && !f.closed && f.err == nil
}

func (f *fakeHGVideoPlayer) Close() {
	f.mu.Lock()
	f.closed = true
	f.playing = false
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

func (f *fakeHGVideoPlayer) Size() (int, int) { return 720, 1280 }

func (f *fakeHGVideoPlayer) Position() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pos
}

func (f *fakeHGVideoPlayer) Duration() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dur
}

func (f *fakeHGVideoPlayer) Seeking() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seeking
}

func (f *fakeHGVideoPlayer) Seek(t time.Duration) {
	f.mu.Lock()
	f.pos = t
	f.seeks = append(f.seeks, t)
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) SetVolume(v float64) {
	f.mu.Lock()
	f.volume = v
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) SetMuted(m bool) {
	f.mu.Lock()
	f.muted = m
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) SetSpeed(s float64) {
	f.mu.Lock()
	f.speed = s
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) setPos(d time.Duration) {
	f.mu.Lock()
	f.pos = d
	f.mu.Unlock()
}

func (f *fakeHGVideoPlayer) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

type playerStubHGService struct {
	stubHGService

	resolveFn func(ctx context.Context, epID string) (hg.Playback, error)
	danmakuFn func(ctx context.Context, seriesID, epID string, startMs int64, cursor string) (hg.DanmakuPage, error)

	pmu          sync.Mutex
	resolveCalls []string
	danmakuCalls int
}

func (s *playerStubHGService) ResolvePlayback(ctx context.Context, epID string) (hg.Playback, error) {
	s.pmu.Lock()
	s.resolveCalls = append(s.resolveCalls, epID)
	fn := s.resolveFn
	s.pmu.Unlock()
	if fn != nil {
		return fn(ctx, epID)
	}
	return hg.Playback{}, nil
}

func (s *playerStubHGService) ListDanmaku(ctx context.Context, seriesID, epID string, startMs int64, cursor string) (hg.DanmakuPage, error) {
	s.pmu.Lock()
	s.danmakuCalls++
	fn := s.danmakuFn
	s.pmu.Unlock()
	if fn != nil {
		return fn(ctx, seriesID, epID, startMs, cursor)
	}
	return hg.DanmakuPage{}, nil
}

func (s *playerStubHGService) resolveCount(epID string) int {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	n := 0
	for _, id := range s.resolveCalls {
		if id == epID {
			n++
		}
	}
	return n
}

func (s *playerStubHGService) totalResolves() int {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return len(s.resolveCalls)
}

type openedStreamRecord struct {
	url    string
	opts   media.StreamOptions
	player *fakeHGVideoPlayer
}

func newHGPlayerTestEnv(t *testing.T, svc *playerStubHGService, dur time.Duration) (*app, *ui.Tester, *[]openedStreamRecord, *sync.Mutex) {
	t.Helper()
	dir := t.TempDir()
	var mu sync.Mutex
	var opened []openedStreamRecord

	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(dir, "settings.json"),
		hgDirect:     true,
		volume:       0.8,
		newHGService: func(hg.Config) (hg.Service, error) {
			return svc, nil
		},
		openHGStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: dur}
			mu.Lock()
			opened = append(opened, openedStreamRecord{url: rawURL, opts: opts, player: fp})
			mu.Unlock()
			return players{vp: fp}, nil
		},
	})
	t.Cleanup(func() {
		if a.hg != nil && a.hg.hist != nil {
			_ = a.hg.hist.Flush()
		}
	})
	return a, newTester(a), &opened, &mu
}

func TestScreenLockPausesHongguoAndPendingEpisode(t *testing.T) {
	const duration = 2 * time.Minute
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: duration,
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4"}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, duration)
	a.switchMode(modeHongguo)
	a.hgOpenPlayer(hg.Series{ID: "lock-series", Title: "锁屏短剧", EpisodeCount: 2}, []hg.Episode{
		{ID: "lock-1", Index: 1, Duration: duration},
		{ID: "lock-2", Index: 2, Duration: duration},
	}, 0)
	hp := a.hg.player
	opened := func() bool { return hp.pl.vp != nil && !hp.loading }
	waitUntil(t, a, tt, "episode playing", opened)
	if !hp.pl.vp.Playing() {
		t.Fatal("episode did not start before locking")
	}
	a.pauseOnScreenLock()
	if !hp.paused || hp.pl.vp.Playing() {
		t.Fatal("lock did not pause the main player")
	}
	a.pauseOnScreenLock()
	a.screenLocked = false // The unlock event clears the lock flag only.
	tt.Frame()
	if !hp.paused || hp.pl.vp.Playing() {
		t.Fatal("a second lock or unlocking resumed the player")
	}
	a.hgTogglePlay()
	if !hp.pl.vp.Playing() {
		t.Fatal("explicit play did not resume the player")
	}

	a.splitOpen()
	if a.split.side != modeHongguo {
		t.Fatal("Hongguo is not in the side pane")
	}
	a.pauseOnScreenLock()
	if !hp.paused || hp.pl.vp.Playing() {
		t.Fatal("lock did not pause the side player")
	}
	a.screenLocked = false
	a.hgPlayEpisode(1)
	if !hp.loading {
		t.Fatal("the second episode did not start loading")
	}
	a.pauseOnScreenLock()
	a.screenLocked = false
	waitUntil(t, a, tt, "pending episode opened", opened)
	if !hp.paused || hp.pl.vp.Playing() {
		t.Fatal("the episode opened during the lock started playing after unlock")
	}
}

func TestHGPlayerEncryptedStreamDecryptKeyAndStart(t *testing.T) {
	t.Parallel()
	const keyHex = "00112233445566778899aabbccddeeff"
	wantKey, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}

	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Protected: true,
				KeyHex:    keyHex,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "1080p", Codec: "h264", URL: "https://cdn.example/ep1-1080p.mp4", Height: 1080},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-1", Title: "加密短剧", EpisodeCount: 2}
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 90 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 90 * time.Second},
	}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()

	waitUntil(t, a, tt, "encrypted episode playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	if len(*opened) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 openHGStream call, got %d", len(*opened))
	}
	rec := (*opened)[0]
	mu.Unlock()

	if rec.url != "https://cdn.example/ep1-1080p.mp4" {
		t.Fatalf("unexpected stream URL: %q", rec.url)
	}
	if !bytes.Equal(rec.opts.DecryptKey, wantKey) {
		t.Fatalf("DecryptKey = %x, want %x", rec.opts.DecryptKey, wantKey)
	}
	// Most episodes are encrypted single MP4s: they split too (#223).
	if !rec.opts.SplitMP4Audio || rec.opts.SplitAudio {
		t.Fatalf("encrypted single file SplitMP4Audio = %v, SplitAudio = %v; want the MP4 split (#223)", rec.opts.SplitMP4Audio, rec.opts.SplitAudio)
	}
	if !rec.player.Playing() {
		t.Fatal("expected encrypted episode player to be playing")
	}
}

func TestHGPlayerDrawerSwitchCheckpointsAndClosesOutgoing(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  120 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-2", Title: "切换选集测试", EpisodeCount: 3}
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 120 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 120 * time.Second},
		{ID: "ep-3", Index: 3, Duration: 120 * time.Second},
	}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()

	waitUntil(t, a, tt, "ep 1 started", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()

	// Advance playback to 18s then click 第2集 in the episode drawer.
	vp1.setPos(18 * time.Second)
	tt.Frame()

	if err := tt.Click("第2集"); err != nil {
		t.Fatalf("click 第2集 in drawer: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()

	waitUntil(t, a, tt, "ep 2 started", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	vp1.mu.Lock()
	closed1 := vp1.closed
	vp1.mu.Unlock()
	if !closed1 {
		t.Fatal("outgoing episode player was not closed on drawer switch")
	}

	entry, ok := a.hg.hist.Get("ser-2")
	if !ok {
		t.Fatal("expected history entry for ser-2")
	}
	if entry.Positions["ep-1"] != 18*time.Second {
		t.Fatalf("ep-1 checkpoint position = %v, want 18s", entry.Positions["ep-1"])
	}
	if a.hg.player.epIdx != 1 {
		t.Fatalf("active epIdx = %d, want 1", a.hg.player.epIdx)
	}
}

func TestHGPlayerPrefetchAt75PercentAndCacheReuse(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  100 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 100*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	// Browsing Discover must never trigger ResolvePlayback.
	if svc.totalResolves() != 0 {
		t.Fatalf("expected 0 ResolvePlayback calls on browse grid, got %d", svc.totalResolves())
	}

	series := hg.Series{ID: "ser-pref", Title: "预解析剧", EpisodeCount: 2}
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 100 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 100 * time.Second},
	}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep 1 loaded", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()

	// Below 75%: no prefetch for ep-2.
	vp1.setPos(50 * time.Second)
	tt.Frame()
	if svc.resolveCount("ep-2") != 0 {
		t.Fatalf("prefetched ep-2 too early at 50%%: calls=%d", svc.resolveCount("ep-2"))
	}

	// Cross 75%: triggers exactly ONE background ResolvePlayback for ep-2.
	vp1.setPos(76 * time.Second)
	tt.Frame()
	vp1.setPos(80 * time.Second)
	tt.Frame()

	waitUntil(t, a, tt, "ep-2 prefetch completed", func() bool {
		return a.hg.player.prefetchEpID == "ep-2" && a.hg.player.prefetchPB != nil && !a.hg.player.prefetchBusy
	})

	if svc.resolveCount("ep-2") != 1 {
		t.Fatalf("expected exactly 1 prefetch ResolvePlayback for ep-2, got %d", svc.resolveCount("ep-2"))
	}

	// Advance to ep-2: must reuse cached prefetchPB without calling ResolvePlayback again.
	a.hgPlayEpisode(1)
	tt.Frame()
	waitUntil(t, a, tt, "ep-2 started from prefetch", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	if svc.resolveCount("ep-2") != 1 {
		t.Fatalf("advancing to prefetched ep-2 made extra ResolvePlayback call: count=%d", svc.resolveCount("ep-2"))
	}
}

func TestHGDetailPreResolvesTargetEpisodeAndCachesDetail(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
				return hg.Series{ID: id, Title: "秒开短剧", EpisodeCount: 2}, nil
			},
			episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
				return []hg.Episode{
					{ID: "ep-detail-1", Index: 1, Duration: 90 * time.Second},
					{ID: "ep-detail-2", Index: 2, Duration: 90 * time.Second},
				}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720},
				},
			}, nil
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	// Opening detail page loads episodes and pre-resolves episode 1 in background.
	a.hgOpenDetail(hg.Series{ID: "ser-instant", Title: "秒开短剧"})
	tt.Frame()
	waitUntil(t, a, tt, "detail pre-resolved ep-1", func() bool {
		top := a.hg.top()
		return top != nil && top.kind == hgPageDetail && top.prefetchEpID == "ep-detail-1" && top.prefetchPB != nil && !top.prefetchBusy
	})
	if got := svc.resolveCount("ep-detail-1"); got != 1 {
		t.Fatalf("detail pre-resolve count = %d, want 1", got)
	}

	// Clicking Play consumes the detail pre-resolve with zero additional ResolvePlayback calls.
	top := a.hg.top()
	a.hgOpenPlayer(top.series, top.episodes, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 started from detail prefetch", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if got := svc.resolveCount("ep-detail-1"); got != 1 {
		t.Fatalf("Play after detail pre-resolve triggered extra ResolvePlayback: count=%d, want 1", got)
	}

	// Pop player and detail, then reopen detail -> episodes must be populated synchronously from detailCache.
	a.hgPop()
	a.hgPop()
	a.hgOpenDetail(hg.Series{ID: "ser-instant", Title: "秒开短剧"})
	reopened := a.hg.top()
	if reopened == nil || len(reopened.episodes) != 2 {
		t.Fatalf("reopened detail page did not hydrate episodes synchronously from cache: %+v", reopened)
	}
}

func TestHGPlayerEOFAutoNextAndFinalEpisodeToast(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-eof", Title: "自动连播剧", EpisodeCount: 2}
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 60 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 60 * time.Second},
	}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()

	// Record progress on ep-1, then trigger EOF.
	vp1.setPos(30 * time.Second)
	a.hgCheckpoint(true)
	if entry, ok := a.hg.hist.Get("ser-eof"); !ok || entry.Positions["ep-1"] != 30*time.Second {
		t.Fatalf("expected ep-1 position saved before EOF: %+v", entry)
	}

	vp1.setErr(io.EOF)
	tt.Frame()

	waitUntil(t, a, tt, "auto-advanced to ep-2", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	// Completed ep-1 position must be cleared from HistoryStore.
	entry, ok := a.hg.hist.Get("ser-eof")
	if !ok {
		t.Fatal("expected history entry")
	}
	if _, stillHas := entry.Positions["ep-1"]; stillHas {
		t.Fatalf("expected ep-1 position cleared on EOF, got %v", entry.Positions)
	}

	// Now trigger EOF on final episode (ep-2).
	mu.Lock()
	vp2 := (*opened)[len(*opened)-1].player
	mu.Unlock()
	vp2.setErr(io.EOF)
	tt.Frame()

	if !a.hg.player.paused || !a.hg.player.finished {
		t.Fatalf("expected final episode to pause at end: paused=%v finished=%v", a.hg.player.paused, a.hg.player.finished)
	}
	if !tt.HasText("全剧播放完毕") && a.toast != "全剧播放完毕" {
		t.Fatalf("expected toast 全剧播放完毕, toast=%q texts=%q", a.toast, tt.Texts())
	}
}

// #189: a season's last episode goes on to the next season's first episode,
// even where history left that season further on; it stops at a season not
// yet out, and does not switch in 刷剧 or with the setting off.
func TestHGPlayerLastEpisodeGoesOnToNextSeason(t *testing.T) {
	t.Parallel()
	seasons := []hg.Season{
		{SeriesID: "ser-s1", Title: "长剧 第一季", Label: "第1季", EpisodeCount: 1, ReleaseStatus: hg.ReleaseFinished, Current: true},
		{SeriesID: "ser-s2", Title: "长剧 第二季", Label: "第2季", EpisodeCount: 2, ReleaseStatus: hg.ReleaseReleased},
		{SeriesID: "ser-s3", Title: "长剧 第三季", Label: "第3季", ReleaseStatus: hg.ReleaseUpcoming, StatusText: "待上线"},
	}
	open := func(t *testing.T) (*app, *ui.Tester, *playerStubHGService, func()) {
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
		svc.seasonsFn = func(context.Context, string) ([]hg.Season, error) { return slices.Clone(seasons), nil }
		svc.episodesFn = func(_ context.Context, id string) ([]hg.Episode, error) {
			if id != "ser-s2" {
				return nil, nil
			}
			return []hg.Episode{{ID: "s2-ep-1", Index: 1}, {ID: "s2-ep-2", Index: 2}}, nil
		}
		a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 60*time.Second)
		a.switchMode(modeHongguo)
		tt.Frame()
		a.hgOpenPlayer(hg.Series{ID: "ser-s1", Title: "长剧 第一季", EpisodeCount: 1}, []hg.Episode{{ID: "s1-ep-1", Index: 1}}, 0)
		waitUntil(t, a, tt, "season 1 playing with its seasons", func() bool {
			return a.hg.player.pl.vp != nil && len(a.hg.player.seasons) == 3
		})
		end := func() {
			mu.Lock()
			vp := (*opened)[len(*opened)-1].player
			mu.Unlock()
			vp.setErr(io.EOF)
			tt.Frame()
		}
		return a, tt, svc, end
	}

	t.Run("next season", func(t *testing.T) {
		t.Parallel()
		a, tt, svc, end := open(t)
		if err := a.hg.hist.RecordProgress(hg.Series{ID: "ser-s2", Title: "长剧 第二季"}, hg.Episode{ID: "s2-ep-2", Index: 2}, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		end()
		waitUntil(t, a, tt, "season 2 episode 1 playing", func() bool {
			hp := a.hg.player
			return hp.series.ID == "ser-s2" && hp.listLoaded && hp.pl.vp != nil && !hp.loading
		})
		if hp := a.hg.player; hp.epIdx != 0 || svc.resolveCount("s2-ep-1") != 1 || svc.resolveCount("s2-ep-2") != 0 {
			t.Fatalf("season 2 started at episode index %d, resolves ep1=%d ep2=%d", hp.epIdx, svc.resolveCount("s2-ep-1"), svc.resolveCount("s2-ep-2"))
		}
		if !toasted(a, tt, "已自动连播下一季：第2季") {
			t.Fatalf("no toast for season 2: %q", tt.Texts())
		}

		end() // s2-ep-1 → s2-ep-2
		waitUntil(t, a, tt, "season 2 episode 2 playing", func() bool {
			return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
		})
		end() // the next season is not out yet
		if hp := a.hg.player; hp.series.ID != "ser-s2" || !hp.paused || !toasted(a, tt, "本季播放完毕，第3季暂未上线") {
			t.Fatalf("after season 2: series=%s paused=%v texts=%q", hp.series.ID, hp.paused, tt.Texts())
		}
	})

	for _, tc := range []struct {
		name string
		set  func(*app)
	}{
		{"刷剧", func(a *app) { a.hg.player.feed = true }},
		{"setting off", func(a *app) { a.hgNextSeasonOff = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, tt, svc, end := open(t)
			tc.set(a)
			end()
			for range 5 {
				tt.Frame()
			}
			if hp := a.hg.player; hp.series.ID != "ser-s1" || !hp.paused || !toasted(a, tt, "全剧播放完毕") || svc.resolveCount("s2-ep-1") != 0 {
				t.Fatalf("series=%s paused=%v texts=%q", hp.series.ID, hp.paused, tt.Texts())
			}
		})
	}
}

// toasted is whether msg is the toast to show or one shown.
func toasted(a *app, tt *ui.Tester, msg string) bool {
	tt.Frame()
	return a.toast == msg || tt.HasText(msg)
}

func TestHGPlayerExpiredPrefetchAndFailedOpenReResolves(t *testing.T) {
	t.Parallel()
	var rmu sync.Mutex
	ep1Attempt := 0
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			rmu.Lock()
			defer rmu.Unlock()
			if epID == "ep-1" {
				ep1Attempt++
				url := "https://cdn.example/ep1-stale.mp4"
				if ep1Attempt >= 2 {
					url = "https://cdn.example/ep1-fresh.mp4"
				}
				return hg.Playback{
					EpisodeID: epID,
					Duration:  60 * time.Second,
					ExpiresAt: time.Now().Add(10 * time.Minute),
					Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: url, Height: 720}},
				}, nil
			}
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/ep2-fresh.mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 60*time.Second)
	var omu sync.Mutex
	var openURLs []string
	a.openHGStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		omu.Lock()
		openURLs = append(openURLs, rawURL)
		omu.Unlock()
		if rawURL == "https://cdn.example/ep1-stale.mp4" {
			return players{}, errors.New("media: HTTP 403")
		}
		return players{vp: &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 60 * time.Second}}, nil
	}

	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-exp", Title: "过期重解析", EpisodeCount: 2}
	eps := []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 60 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 60 * time.Second},
	}

	// Case 1: Initial stream URL fails (403) -> automatically re-resolves once and succeeds.
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 recovered via fresh ResolvePlayback", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if svc.resolveCount("ep-1") != 2 {
		t.Fatalf("expected 2 ResolvePlayback calls for ep-1 (initial + retry), got %d", svc.resolveCount("ep-1"))
	}

	// Case 2: Expired cached prefetch (ExpiresAt in the past) must trigger fresh ResolvePlayback.
	expiredPB := hg.Playback{
		EpisodeID: "ep-2",
		ExpiresAt: time.Now().Add(-5 * time.Minute),
		Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/ep2-expired.mp4", Height: 720}},
	}
	a.hg.player.prefetchEpID = "ep-2"
	a.hg.player.prefetchPB = &expiredPB

	a.hgPlayEpisode(1)
	tt.Frame()
	waitUntil(t, a, tt, "ep-2 re-resolved after expired cache", func() bool {
		return a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	if svc.resolveCount("ep-2") != 1 {
		t.Fatalf("expected fresh ResolvePlayback for expired ep-2 prefetch, got %d", svc.resolveCount("ep-2"))
	}
	omu.Lock()
	lastURL := openURLs[len(openURLs)-1]
	omu.Unlock()
	if lastURL != "https://cdn.example/ep2-fresh.mp4" {
		t.Fatalf("expected fresh URL for ep-2, got %q", lastURL)
	}
}

func TestHGPlayerModeSwitchSuspendsReleasesAndResumes(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  120 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-mode", Title: "模式切换续播", EpisodeCount: 2}
	eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: 120 * time.Second}}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()
	vp1.setPos(42 * time.Second)
	tt.Frame()

	// Switch to Douyin -> checkpoints 42s and releases active player.
	a.switchMode(modeDouyin)
	tt.Frame()

	vp1.mu.Lock()
	closed1 := vp1.closed
	vp1.mu.Unlock()
	if !closed1 {
		t.Fatal("expected Hongguo player to close on switching to Douyin")
	}
	if a.hg.player == nil || a.hg.player.pl.vp != nil {
		t.Fatalf("expected player released while in Douyin: player=%+v", a.hg.player)
	}
	entry, ok := a.hg.hist.Get("ser-mode")
	if !ok || entry.Position != 42*time.Second {
		t.Fatalf("expected 42s checkpointed on leave, got %+v", entry)
	}

	// Switch back to Hongguo -> automatically reopens and seeks to 42s.
	a.switchMode(modeHongguo)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 resumed after returning to Hongguo", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	if len(*opened) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 total openHGStream calls across suspend/resume, got %d", len(*opened))
	}
	vp2 := (*opened)[1].player
	mu.Unlock()

	if vp2.Position() != 42*time.Second || !vp2.Playing() {
		t.Fatalf("expected resumed player at 42s playing, got pos=%v playing=%v", vp2.Position(), vp2.Playing())
	}
}

func TestHGPlayerDashDualTrackBridgesToMediaDASH(t *testing.T) {
	t.Parallel()
	const keyHex = "00112233445566778899aabbccddeeff"
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID:       epID,
				AudioURL:        "https://cdn.example/audio.m4a",
				AudioBackupURL:  "https://cdn2.example/audio.m4a",
				AudioInitRange:  "0-1022",
				AudioIndexRange: "1023-2048",
				Duration:        3600 * time.Second,
				Protected:       true,
				KeyHex:          keyHex,
				Streams: []hg.Stream{
					{Definition: "720p", Codec: "bytevc2", URL: "https://cdn.example/v720.m4s", Height: 720, Dash: true},
					{Definition: "1080p", Codec: "bytevc1", URL: "https://cdn.example/v1080.m4s", BackupURL: "https://cdn2.example/v1080.m4s", Height: 1080, Width: 1920, Bitrate: 1200000, Dash: true, InitRange: "0-1518", IndexRange: "1519-4096"},
				},
			}, nil
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 3600*time.Second)
	var (
		gotMu   sync.Mutex
		gotOpts []media.StreamOptions
		gotURLs []string
	)
	origOpen := a.openHGStream
	a.openHGStream = func(ctx context.Context, rawURL string, opts media.StreamOptions, native bool) (players, error) {
		gotMu.Lock()
		gotURLs = append(gotURLs, rawURL)
		gotOpts = append(gotOpts, opts)
		gotMu.Unlock()
		return origOpen(ctx, rawURL, opts, native)
	}

	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenPlayer(hg.Series{ID: "mov-1", Title: "双轨电影"}, []hg.Episode{{ID: "ep-m1", Index: 1}}, 0)
	tt.Frame()

	waitUntil(t, a, tt, "dash playback opened", func() bool {
		return a.hg.player != nil && !a.hg.player.loading && a.hg.player.pl.vp != nil
	})

	gotMu.Lock()
	defer gotMu.Unlock()
	if len(gotOpts) != 1 {
		t.Fatalf("expected 1 openHGStream call for DASH movie, got %d", len(gotOpts))
	}
	if gotURLs[0] != "https://cdn.example/v1080.m4s" {
		t.Fatalf("expected 1080p bytevc1 stream selected (skipping 720p bytevc2), got %q", gotURLs[0])
	}
	opts := gotOpts[0]
	if opts.DASH == nil {
		t.Fatalf("expected opts.DASH set for dual-track DASH playback")
	}
	if len(opts.DecryptKey) != 0 {
		t.Fatalf("expected top-level opts.DecryptKey empty when DASH tracks carry key, got %d bytes", len(opts.DecryptKey))
	}
	if len(opts.DASH.Video.URLs) != 2 || opts.DASH.Video.URLs[1] != "https://cdn2.example/v1080.m4s" {
		t.Fatalf("unexpected DASH video URLs: %#v", opts.DASH.Video.URLs)
	}
	if opts.DASH.Video.InitRange != "0-1518" || opts.DASH.Video.IndexRange != "1519-4096" {
		t.Fatalf("unexpected DASH video ranges: %q / %q", opts.DASH.Video.InitRange, opts.DASH.Video.IndexRange)
	}
	if len(opts.DASH.Video.DecryptKey) != 16 {
		t.Fatalf("expected 16-byte video DecryptKey, got %d", len(opts.DASH.Video.DecryptKey))
	}
	if opts.DASH.Audio == nil || len(opts.DASH.Audio.URLs) != 2 || opts.DASH.Audio.URLs[0] != "https://cdn.example/audio.m4a" {
		t.Fatalf("unexpected DASH audio track: %#v", opts.DASH.Audio)
	}
	if len(opts.DASH.Audio.DecryptKey) != 16 {
		t.Fatalf("expected 16-byte audio DecryptKey, got %d", len(opts.DASH.Audio.DecryptKey))
	}
	if opts.DASH.Duration != 3600*time.Second {
		t.Fatalf("unexpected DASH duration: %v", opts.DASH.Duration)
	}
	if !opts.SplitAudio || opts.SplitMP4Audio {
		t.Fatalf("DASH SplitAudio = %v, SplitMP4Audio = %v; want the sound split (#223)", opts.SplitAudio, opts.SplitMP4Audio)
	}
	// Quality menu must also hide the bytevc2-only 720p option.
	qOpts := a.hg.player.qualityOptions()
	if !slices.Equal(qOpts, []string{"智能", "1080p"}) {
		t.Fatalf("qualityOptions = %v, want [智能 1080p]", qOpts)
	}
}

func TestHGPlayerDanmakuRenderAndToggle(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
		danmakuFn: func(_ context.Context, seriesID, epID string, startMs int64, cursor string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{
				Items: []hg.Danmaku{
					{At: 8 * time.Second, Text: "高能预警弹幕"},
					{At: 9 * time.Second, Text: "太爽了吧"},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenPlayer(hg.Series{ID: "ser-dm", Title: "弹幕剧"}, []hg.Episode{{ID: "ep-dm1", Index: 1, Duration: 90 * time.Second}}, 0)
	tt.Frame()

	waitUntil(t, a, tt, "stream and danmaku loaded", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && a.hg.player.dmLoaded
	})

	mu.Lock()
	vp := (*opened)[0].player
	mu.Unlock()
	vp.setPos(10 * time.Second)
	tt.Frame()
	if lanes := a.hg.player.dm.lane; len(lanes) != 2 {
		t.Fatalf("expected both bullets flying at 10s, lanes %v", lanes)
	}
	shown := slices.Clone(tt.Image().Pix)

	// Turning dmOff hides bullets immediately: the picture loses them.
	a.dmOff = true
	tt.Frame()
	hidden := tt.Image().Pix
	changed := 0
	for i := 0; i < len(shown); i += 4 {
		if shown[i] != hidden[i] || shown[i+1] != hidden[i+1] || shown[i+2] != hidden[i+2] {
			changed++
		}
	}
	if changed < 1000 { // the 弹幕 chip alone changes about 130
		t.Fatalf("expected the bullets' pixels gone when a.dmOff=true, %d changed", changed)
	}
}

// The bar's 弹幕 input posts to the 红果 account where the episode plays, and
// the bullet flies at once; a refused one leaves the screen and its text
// returns to the input (#120).
func TestHGPlayerSendsDanmaku(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	acct := &fakeHGAccount{loggedIn: true}
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "71", Title: "弹幕剧"}, []hg.Episode{{ID: "72", Index: 1, Duration: 90 * time.Second}}, 0)
	waitUntil(t, a, tt, "player ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil })
	mu.Lock()
	vp := (*opened)[0].player
	mu.Unlock()
	vp.setPos(20 * time.Second)
	hp := a.hg.player
	tt.SetSize(1600, 900) // room in the bar for the input beside the open 选集

	send := func(text string) {
		t.Helper()
		hp.dmDraft = text
		tt.Frame()
		if err := tt.Click("发送弹幕"); err != nil {
			t.Fatalf("发送弹幕: %v; texts=%q", err, tt.Texts())
		}
		waitUntil(t, a, tt, "sent", func() bool { return !hp.dmSending })
	}

	send("这集太上头了")
	acct.mu.Lock()
	got := slices.Clone(acct.sentDanmaku)
	acct.mu.Unlock()
	if len(got) != 1 || got[0].ID != "71/72" || got[0].Text != "这集太上头了" || got[0].At < 20*time.Second || got[0].At > 21*time.Second {
		t.Fatalf("sent %+v, want 这集太上头了 on 71/72 at 20s", got)
	}
	i := slices.IndexFunc(hp.danmaku, func(d hg.Danmaku) bool { return d.Text == "这集太上头了" })
	tt.Frame()
	if i < 0 || hp.danmaku[i].ID != "7710000000000000001" || hp.dmDraft != "" || !tt.HasText("弹幕已发送") {
		t.Fatalf("after send: danmaku %+v draft %q texts %q", hp.danmaku, hp.dmDraft, tt.Texts())
	}

	acct.mu.Lock()
	acct.danmakuErr = errors.New("弹幕长度不正确")
	acct.mu.Unlock()
	send("发不出去的")
	tt.Frame()
	if slices.ContainsFunc(hp.danmaku, func(d hg.Danmaku) bool { return d.Text == "发不出去的" }) || hp.dmDraft != "发不出去的" || !tt.HasText("弹幕没发出去：弹幕长度不正确") {
		t.Fatalf("after refusal: danmaku %+v draft %q texts %q", hp.danmaku, hp.dmDraft, tt.Texts())
	}
}

func TestHGPlayerVolumeSpeedTheaterAndEscape(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenPlayer(hg.Series{ID: "ser-ctl", Title: "控制测试"}, []hg.Episode{
		{ID: "ep-1", Index: 1, Duration: 90 * time.Second},
		{ID: "ep-2", Index: 2, Duration: 90 * time.Second},
	}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "player ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})

	mu.Lock()
	vp := (*opened)[0].player
	mu.Unlock()

	a.setVolume(0.35, false)
	a.setSpeed(a.mode, 1.5)
	vp.mu.Lock()
	gotVol, gotMuted, gotSpeed := vp.volume, vp.muted, vp.speed
	vp.mu.Unlock()
	if gotVol != 0.35 || gotMuted || gotSpeed != 1.5 {
		t.Fatalf("volume/speed did not propagate: vol=%v muted=%v speed=%v", gotVol, gotMuted, gotSpeed)
	}

	volumeButton, ok := tt.Find("音量")
	if !ok {
		t.Fatal("missing Hongguo volume button")
	}
	x, y := volumeButton.X+volumeButton.W/2, volumeButton.Y+volumeButton.H/2
	tt.Move(x, y)
	tt.Advance(250 * time.Millisecond)
	for _, step := range []struct {
		dx, dy  float32
		precise bool
		want    float64
		label   string
	}{
		{0, 40, false, 0.25, "25%"},
		{0, -40, false, 0.35, "35%"},
		{40, 0, false, 0.35, "35%"},
		{0, -8, true, 0.37, "37%"},
	} {
		if step.precise {
			tt.Scroll(x, y, step.dx, step.dy)
		} else {
			tt.Wheel(x, y, step.dx, step.dy)
		}
		if a.hg.player.epIdx != 0 {
			t.Fatalf("wheel over the volume button switched to episode index %d", a.hg.player.epIdx)
		}
		vp.mu.Lock()
		gotVol, gotMuted = vp.volume, vp.muted
		vp.mu.Unlock()
		if math.Abs(gotVol-step.want) > 1e-9 || gotMuted || !tt.HasText(step.label) {
			t.Fatalf("wheel (%v, %v): player volume=%v muted=%v, want %v and %s on screen", step.dx, step.dy, gotVol, gotMuted, step.want, step.label)
		}
	}
	tt.ClickAt(x, y)
	tt.Advance(250 * time.Millisecond)
	slider, ok := tt.Find("音量大小")
	if !ok {
		t.Fatal("clicking the volume button did not open the slider")
	}
	sx, sy := slider.X+slider.W/2, slider.Y+slider.H/2
	tt.Wheel(sx, sy, 0, -40)
	vp.mu.Lock()
	gotVol = vp.volume
	vp.mu.Unlock()
	if math.Abs(gotVol-0.47) > 1e-9 || a.hg.player.epIdx != 0 || !tt.HasText("音量大小") {
		t.Fatalf("wheel over the open volume slider: volume %v, episode index %d, popup open %v", gotVol, a.hg.player.epIdx, tt.HasText("音量大小"))
	}
	tt.ClickAt(sx, slider.Y+slider.H*0.7)
	vp.mu.Lock()
	gotVol = vp.volume
	vp.mu.Unlock()
	if gotVol >= 0.47 {
		t.Fatalf("clicking the lower part of the volume slider left volume at %v", gotVol)
	}
	tt.ClickAt(x, y)

	a.setVolume(0.35, true)
	vp.mu.Lock()
	gotVol, gotMuted = vp.volume, vp.muted
	vp.mu.Unlock()
	if gotVol != 0 || !gotMuted {
		t.Fatalf("mute did not propagate: vol=%v muted=%v", gotVol, gotMuted)
	}

	// Space toggles pause/play in Hongguo player.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.hg.player.paused || vp.Playing() {
		t.Fatalf("Space did not pause Hongguo player: paused=%v playing=%v", a.hg.player.paused, vp.Playing())
	}

	// Enter theater mode: first Escape exits theater without popping player.
	a.theater = true
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.theater || !a.hgPlaying() || a.hg.player == nil {
		t.Fatalf("first Escape should exit theater only: theater=%v playing=%v player=%v", a.theater, a.hgPlaying(), a.hg.player)
	}

	// Second Escape pops hgPagePlayer and closes media.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hgPlaying() || a.hg.player != nil {
		t.Fatalf("second Escape should pop player and clear controller: playing=%v player=%v", a.hgPlaying(), a.hg.player)
	}
	vp.mu.Lock()
	closed := vp.closed
	vp.mu.Unlock()
	if !closed {
		t.Fatal("Escape did not close active Hongguo video player")
	}
}

func TestHGTrackOneClickResumeFetchesEpisodesAndPlays(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			episodesFn: func(_ context.Context, seriesID string) ([]hg.Episode, error) {
				return []hg.Episode{
					{ID: "ep-1", Index: 1, Duration: 90 * time.Second},
					{ID: "ep-2", Index: 2, Duration: 90 * time.Second},
				}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	// Seed history on ep-2 at 27s and mark favorited.
	s := hg.Series{ID: "ser-track", Title: "追剧直达", EpisodeCount: 2}
	_, _ = a.hg.hist.ToggleFavorite(s)
	_ = a.hg.hist.RecordProgress(s, hg.Episode{ID: "ep-2", Index: 2}, 27*time.Second)

	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	if err := tt.Click("继续观看"); err != nil {
		t.Fatalf("click 继续观看: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()

	waitUntil(t, a, tt, "track resume loaded ep-2 at 27s", func() bool {
		return a.hg.player != nil && a.hg.player.epIdx == 1 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	vp := (*opened)[0].player
	mu.Unlock()
	if vp.Position() != 27*time.Second {
		t.Fatalf("expected resumed position 27s on ep-2, got %v", vp.Position())
	}
}

func TestHGPlayerDanmakuDrawerTabAndClickToSeek(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  120 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
		danmakuFn: func(_ context.Context, _, _ string, _ int64, _ string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{
				Total: 42,
				Items: []hg.Danmaku{
					{ID: "d1", At: 5 * time.Second, Text: "高能预警", Likes: 18},
					{ID: "d2", At: 35 * time.Second, Text: "这一段绝了", Likes: 99},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 120*time.Second)
	a.dmOff = true // Screen bullets off: switching to 弹幕 tab must still load list.
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-dm-tab", Title: "弹幕列表测试", EpisodeCount: 1}
	eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: 120 * time.Second}}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()
	waitUntil(t, a, tt, "ep-1 playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil
	})
	a.hg.player.drawerOpen = true
	tt.Frame()

	if err := tt.Click("弹幕"); err != nil {
		t.Fatalf("click 弹幕 tab: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()
	waitUntil(t, a, tt, "danmaku loaded in drawer", func() bool {
		return len(a.hg.player.danmaku) == 2
	})
	tt.Frame()

	if !slices.Contains(tt.Texts(), "这一段绝了") {
		t.Fatalf("expected danmaku item in drawer, texts=%q", tt.Texts())
	}
	if err := tt.Click("00:35 这一段绝了"); err != nil {
		t.Fatalf("click danmaku row to seek: %v (texts=%q)", err, tt.Texts())
	}
	tt.Frame()

	mu.Lock()
	vp := (*opened)[0].player
	mu.Unlock()
	if vp.Position() != 35*time.Second {
		t.Fatalf("expected player seeked to 35s after clicking danmaku row, got %v", vp.Position())
	}
}

func TestHGPlayerRendersDouyinAndHongguoEmojiAliases(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
		danmakuFn: func(_ context.Context, _, _ string, _ int64, _ string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{
				Total: 2,
				Items: []hg.Danmaku{
					{ID: "e1", At: 1 * time.Second, Text: "陛下[笑哭][爱慕][爽][哭][吃瓜]", Likes: 25},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.emoji = map[string]string{
		"[笑哭]":   "https://emoji.test/xiaoku.png",
		"[色]":    "https://emoji.test/se.png",
		"[好开心]":  "https://emoji.test/kaixin.png",
		"[流泪]":   "https://emoji.test/liulei.png",
		"[吃瓜群众]": "https://emoji.test/chigua.png",
	}
	applyEmojiAliases(a.emoji)

	spans, pics := a.emojiSpans("陛下[笑哭][爱慕][爽][哭][吃瓜]", 17, 600)
	if len(pics) != 5 {
		t.Fatalf("expected 5 resolved emoji pics (1 direct + 4 Hongguo aliases), got %d (spans=%+v)", len(pics), spans)
	}

	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-emoji", Title: "表情测试", EpisodeCount: 1}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 90 * time.Second}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "emoji danmaku loaded", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && len(a.hg.player.danmaku) == 1
	})
	mu.Lock()
	(*opened)[0].player.setPos(2 * time.Second)
	mu.Unlock()
	a.hg.player.drawerOpen = true
	a.hg.player.drawerTab = hgDrawerTabDanmaku
	tt.Frame()
	if !slices.Contains(tt.Texts(), "陛下[笑哭][爱慕][爽][哭][吃瓜]") {
		t.Fatalf("expected emoji danmaku label rendered in stage/drawer, texts=%q", tt.Texts())
	}
}

func TestHGPlayerCommentsDrawerAndReplyThreads(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			epCommentsFn: func(_ context.Context, seriesID, epID, cursor string) (hg.CommentPage, error) {
				if epID == "ep-2" {
					return hg.CommentPage{
						Total: 1,
						Items: []hg.Comment{{ID: "c-ep2", Author: "二集观众", Text: "第二集反转绝了[爽]", Likes: 9}},
					}, nil
				}
				return hg.CommentPage{
					Total:   120,
					HasMore: false,
					Items: []hg.Comment{
						{ID: "c-1", Author: "热心观众", Text: "开头太炸了[爱慕]", Likes: 88, ReplyCount: 2, CreatedAt: time.Now().Add(-10 * time.Minute)},
					},
				}, nil
			},
			epRepliesFn: func(_ context.Context, seriesID, epID, commentID, cursor string) (hg.CommentPage, error) {
				if commentID != "c-1" {
					return hg.CommentPage{}, nil
				}
				if cursor == "" {
					return hg.CommentPage{
						Total:   2,
						HasMore: true,
						Cursor:  "10",
						Items: []hg.Comment{
							{ID: "r-1", Author: "回复人A", Text: "我也觉得[捂脸]", Likes: 5},
						},
					}, nil
				}
				return hg.CommentPage{
					Total:   2,
					HasMore: false,
					Items: []hg.Comment{
						{ID: "r-2", Author: "回复人B", ReplyTo: "回复人A", Text: "二刷打卡[赞]", Likes: 3},
					},
				}, nil
			},
			seriesCommentsFn: func(_ context.Context, seriesID, cursor string) (hg.CommentPage, error) {
				return hg.CommentPage{
					Total:      35,
					Score:      "9.4",
					ScoreCount: 1500,
					Items: []hg.Comment{
						{ID: "sr-1", Author: "专业剧评", Score: "10", Text: "全剧无尿点，节奏极佳", Likes: 210, ReplyCount: 1},
					},
				}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.emoji = map[string]string{
		"[色]":   "https://emoji.test/se.png",
		"[捂脸]":  "https://emoji.test/wulian.png",
		"[好开心]": "https://emoji.test/kaixin.png",
		"[赞]":   "https://emoji.test/zan.png",
	}
	applyEmojiAliases(a.emoji)

	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(
		hg.Series{ID: "7100000000000101", Title: "逆袭之局", EpisodeCount: 2},
		[]hg.Episode{
			{ID: "ep-1", Index: 1, Duration: 90 * time.Second},
			{ID: "ep-2", Index: 2, Duration: 90 * time.Second},
		},
		0,
	)
	tt.Frame()
	waitUntil(t, a, tt, "episode comments preloaded", func() bool {
		return a.hg.player != nil && a.hg.player.epComments != nil && len(a.hg.player.epComments.items) == 1
	})

	// Switch right drawer to 评论 tab.
	a.hg.player.drawerOpen = true
	tt.Frame()
	if err := tt.Click("评论 120"); err != nil {
		t.Fatalf("expected 评论 120 tab button: %v, texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), "开头太炸了[爱慕]") {
		t.Fatalf("expected episode comment rendered, texts=%q", tt.Texts())
	}

	// Expand reply thread and load next page of replies.
	if err := tt.Click("展开 2 条回复"); err != nil {
		t.Fatalf("expected expand replies button: %v, texts=%q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "first reply loaded", func() bool {
		th := a.hg.player.epComments.threads["c-1"]
		return th != nil && len(th.items) == 1
	})
	tt.Frame()
	if !slices.Contains(tt.Texts(), "我也觉得[捂脸]") {
		t.Fatalf("expected first reply rendered, texts=%q", tt.Texts())
	}
	if err := tt.Click("展开更多回复"); err != nil {
		t.Fatalf("expected load more replies button: %v, texts=%q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "second reply loaded", func() bool {
		th := a.hg.player.epComments.threads["c-1"]
		return th != nil && len(th.items) == 2
	})
	tt.Frame()
	if !slices.Contains(tt.Texts(), "回复人B ▸ 回复人A") || !slices.Contains(tt.Texts(), "二刷打卡[赞]") {
		t.Fatalf("expected nested reply target + text rendered, texts=%q", tt.Texts())
	}

	// Switch to 剧评 sub-tab and verify series average score + review content.
	if err := tt.Click("剧评"); err != nil {
		t.Fatalf("expected 剧评 sub-tab pill: %v, texts=%q", err, tt.Texts())
	}
	waitUntil(t, a, tt, "series reviews loaded", func() bool {
		return a.hg.player.seriesComments != nil && len(a.hg.player.seriesComments.items) == 1
	})
	tt.Frame()
	texts := tt.Texts()
	if !slices.Contains(texts, "9.4 分") || !slices.Contains(texts, "全剧无尿点，节奏极佳") {
		t.Fatalf("expected series score and review rendered, texts=%q", texts)
	}

	// Switching to episode 2 refreshes episode comments.
	a.hg.player.commentTab = hgCommentTabEpisode
	a.hgPlayEpisode(1)
	waitUntil(t, a, tt, "episode 2 comments loaded", func() bool {
		return a.hg.player.epComments != nil && len(a.hg.player.epComments.items) == 1 && a.hg.player.epComments.items[0].ID == "c-ep2"
	})
	tt.Frame()
	if !slices.Contains(tt.Texts(), "第二集反转绝了[爽]") {
		t.Fatalf("expected episode 2 comment rendered, texts=%q", tt.Texts())
	}
}

func TestHGPlayerListEpisodesErrorDoesNotLoopLoading(t *testing.T) {
	t.Parallel()
	var epCalls atomic.Int32
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			episodesFn: func(_ context.Context, _ string) ([]hg.Episode, error) {
				epCalls.Add(1)
				return nil, sdk.ErrAnonymousLimited
			},
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenPlayer(hg.Series{ID: "s-unreleased", Title: "未上线新季"}, nil, 0)
	// Pump frames: before the fix, hgEnsurePlayerResumed ignores listErr and
	// re-fires hgFetchPlayerEpisodes on every frame after the first failure,
	// keeping "正在加载剧集列表…" stuck on screen.
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
			tt.Frame()
		default:
			tt.Frame()
			time.Sleep(5 * time.Millisecond)
		}
	}
	if calls := epCalls.Load(); calls != 1 {
		t.Fatalf("ListEpisodes called %d times, want 1 (stuck loading=%v texts=%q)", calls, a.hg.player.listLoading, tt.Texts())
	}
	if tt.HasText("正在加载剧集列表…") {
		t.Fatalf("player still stuck on loading text: %q", tt.Texts())
	}
}

func TestHGPlayerUpcomingSeasonKeepsPlaybackAndEmptySeriesShowsNotice(t *testing.T) {
	t.Parallel()
	var epCalls atomic.Int32
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			episodesFn: func(_ context.Context, id string) ([]hg.Episode, error) {
				epCalls.Add(1)
				return nil, nil
			},
			seasonsFn: func(_ context.Context, id string) ([]hg.Season, error) {
				if id == "s-empty" {
					return nil, nil
				}
				return []hg.Season{
					{SeriesID: "s3", Label: "第3季", Title: "保镖第三季", EpisodeCount: 2, ReleaseStatus: hg.ReleaseFinished, Current: id == "s3"},
					{SeriesID: "s4", Label: "第4季", Title: "保镖第四季", EpisodeCount: 0, ReleaseStatus: hg.ReleaseUpcoming, StatusText: "待上线", Current: id == "s4"},
				}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}

	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	a.hgOpenPlayer(
		hg.Series{ID: "s3", Title: "保镖第三季", EpisodeCount: 2, ReleaseStatus: hg.ReleaseFinished},
		[]hg.Episode{{ID: "ep-1", Index: 1}, {ID: "ep-2", Index: 2}},
		0,
	)
	a.hg.player.drawerOpen = true
	waitUntil(t, a, tt, "player seasons and playback ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && len(a.hg.player.seasons) == 2
	})
	tt.Frame()

	if !tt.HasText("第4季 · 待上线") {
		t.Fatalf("player drawer missing upcoming season pill: %q", tt.Texts())
	}
	if err := tt.Click("第4季 · 待上线"); err != nil {
		t.Fatalf("click upcoming season pill in drawer failed: %v", err)
	}
	tt.Frame()

	// Clicking an upcoming season in the player must NOT interrupt active playback or fetch episodes.
	if a.hg.player.series.ID != "s3" || a.hg.player.pl.vp == nil {
		t.Fatalf("active playback interrupted: series=%s vp=%v", a.hg.player.series.ID, a.hg.player.pl.vp)
	}
	if !tt.HasText("第4季暂未上线") && a.toast != "第4季暂未上线" {
		t.Fatalf("expected toast %q, toast=%q texts=%q", "第4季暂未上线", a.toast, tt.Texts())
	}
	if epCalls.Load() != 0 {
		t.Fatalf("ListEpisodes called %d times on upcoming season click, want 0", epCalls.Load())
	}

	// Opening the player directly on an empty/unreleased series settles cleanly without looping.
	a.hgOpenPlayer(hg.Series{ID: "s-empty", Title: "未上线新剧"}, nil, 0)
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case fn := <-a.posted:
			fn()
			tt.Frame()
		default:
			tt.Frame()
			time.Sleep(5 * time.Millisecond)
		}
	}
	if epCalls.Load() != 1 {
		t.Fatalf("ListEpisodes called %d times for empty series, want 1", epCalls.Load())
	}
	if tt.HasText("正在加载剧集列表…") {
		t.Fatalf("empty/unreleased series stuck on loading: %q", tt.Texts())
	}
	if !tt.HasText("该剧暂未上线，上线后即可观看") {
		t.Fatalf("missing upcoming notice on stage/drawer: %q", tt.Texts())
	}
}

func TestLiveHongguoCENCPlayback(t *testing.T) {
	t.Parallel()
	if os.Getenv("HG_LIVE_PLAYBACK") == "" {
		t.Skip("set HG_LIVE_PLAYBACK=1 to run live Hongguo CENC playback test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := hg.New(hg.Config{ProfileDir: t.TempDir(), Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	pb, err := c.ResolvePlayback(ctx, "7697465535398677529")
	if err != nil {
		t.Fatalf("ResolvePlayback: %v", err)
	}
	t.Logf("Resolved: protected=%v streams=%d keyLen=%d dur=%v", pb.Protected, len(pb.Streams), len(pb.KeyHex), pb.Duration)
	if len(pb.Streams) == 0 {
		t.Fatal("no streams returned")
	}
	var opts media.StreamOptions
	if pb.Protected {
		key, err := hg.DecodeKeyHex(pb.KeyHex)
		if err != nil {
			t.Fatalf("DecodeKeyHex: %v", err)
		}
		opts.DecryptKey = key
	}
	chosen, cands := hg.SelectStream(pb, "智能", media.PreferH264)
	t.Logf("Selected: def=%s codec=%s %dx%d cands=%d", chosen.Definition, chosen.Codec, chosen.Width, chosen.Height, len(cands))
	live, err := media.OpenNativeWithOptions(ctx, cands[0], opts, true)
	if err != nil {
		t.Fatalf("OpenNativeWithOptions: %v", err)
	}
	defer live.Close()
	w, h, err := live.WaitReady()
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	t.Logf("AVFoundation WaitReady: %dx%d", w, h)
	if w <= 0 || h <= 0 {
		t.Fatalf("invalid frame size %dx%d", w, h)
	}
}

func TestHGPlayerForwardsServiceMediaClientToStreamOptions(t *testing.T) {
	t.Parallel()
	wantClient := &http.Client{}
	svc := &playerStubHGService{
		stubHGService: stubHGService{mediaClient: wantClient},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "1080p", Codec: "bytevc1", URL: "https://cdn.example/ep1.mp4", Height: 1080},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 60*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-direct", Title: "直连测试", EpisodeCount: 1}
	eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: 60 * time.Second}}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()

	waitUntil(t, a, tt, "episode opened", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	defer mu.Unlock()
	if len(*opened) == 0 {
		t.Fatal("expected stream open call")
	}
	if (*opened)[0].opts.Client != wantClient {
		t.Fatalf("StreamOptions.Client = %p, want service MediaClient %p", (*opened)[0].opts.Client, wantClient)
	}
	if o := (*opened)[0].opts; !o.SplitMP4Audio || o.SplitAudio {
		t.Fatalf("clear single file SplitMP4Audio = %v, SplitAudio = %v; want the MP4 split (#223)", o.SplitMP4Audio, o.SplitAudio)
	}
}

func TestHGInvalidMediaTypeTriesNextRendition(t *testing.T) {
	t.Parallel()
	for _, audio := range []string{"", "https://cdn.example/audio.mp4"} {
		t.Run(onOff(audio == "", "MP4", "DASH"), func(t *testing.T) {
			var resolves atomic.Int32
			svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
				resolves.Add(1)
				return hg.Playback{EpisodeID: id, AudioURL: audio, ExpiresAt: time.Now().Add(time.Hour), Streams: []hg.Stream{
					{Definition: "1080p", Height: 1920, Codec: "bytevc1", URL: "https://cdn.example/1080", BackupURL: "https://mirror.example/1080"},
					{Definition: "540p", Height: 960, Codec: "bytevc1", URL: "https://cdn.example/540"},
				}}, nil
			}}
			a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
			open := a.openHGStream
			a.openHGStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
				if opts.SourceReader {
					return players{}, errors.New("Source Reader also rejected the format")
				}
				return open(ctx, u, opts, native)
			}
			a.switchMode(modeHongguo)
			a.hgOpenPlayer(hg.Series{ID: "s", Title: "测试剧"}, []hg.Episode{{ID: "ep", Index: 1}}, 0)
			waitUntil(t, a, tt, "first rendition", func() bool { return a.hg.player.pl.vp != nil })
			first := a.hg.player.pl.vp.(*fakeHGVideoPlayer)
			failure := errors.New("video: Media Foundation could not play the video (error 4, 0xc00d36b4)")
			first.setErr(failure)
			tt.Frame()
			waitUntil(t, a, tt, "lower rendition after decoder rejected first", func() bool { return a.hg.player.pl.vp != nil && a.hg.player.pl.vp != first })
			mu.Lock()
			if len(*opened) != 2 || (*opened)[1].url != "https://cdn.example/540" {
				t.Fatalf("expected a different rendition after format failure, got %v", *opened)
			}
			mu.Unlock()
			a.hg.player.pl.vp.(*fakeHGVideoPlayer).setErr(failure)
			tt.Frame()
			waitUntil(t, a, tt, "HEVC guidance after exhausting renditions", func() bool { return !a.hg.player.loading && tt.HasText("HEVC") })
			if resolves.Load() != 1 || !tt.HasText("HEVC") || len(a.hg.player.pb.Streams) != 2 {
				t.Fatalf("exhausted renditions: resolves %d, menu %d, UI %v", resolves.Load(), len(a.hg.player.pb.Streams), tt.Texts())
			}
		})
	}
}

func TestHGPlayerFallsBackToSourceReaderOnWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Source Reader is a Windows playback path")
	}
	for _, tc := range []struct {
		name, code string
		late       bool
	}{
		{"during open", "0xc00d5212", false},
		{"while resuming saved progress", "0xc00d36b4", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const source = "https://cdn.example/hevc.mp4"
			svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
				return hg.Playback{EpisodeID: id, Duration: time.Minute, Streams: []hg.Stream{{
					Definition: "1080p", Codec: "bytevc1", URL: source,
				}}}, nil
			}}
			a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
			failure := errors.New("video: Media Foundation could not play the video (error 4, " + tc.code + ")")
			open := a.openHGStream
			a.openHGStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
				pl, err := open(ctx, u, opts, native)
				if !tc.late && !opts.SourceReader {
					pl.close()
					return players{}, failure
				}
				return pl, err
			}
			a.switchMode(modeHongguo)
			a.hgOpenPlayer(hg.Series{ID: "s", Title: "测试剧"}, []hg.Episode{{ID: "ep", Index: 1}}, 0)
			var wantPos time.Duration
			if tc.late {
				waitUntil(t, a, tt, "Media Engine opened", func() bool { return a.hg.player.pl.vp != nil })
				first := a.hg.player.pl.vp.(*fakeHGVideoPlayer)
				wantPos = 25 * time.Second
				a.hg.player.seekMedia(wantPos)
				first.mu.Lock()
				first.pos, first.seeking = 0, true
				first.mu.Unlock()
				first.setErr(failure)
				tt.Frame()
			}
			waitUntil(t, a, tt, "episode playing with Source Reader", func() bool {
				p, ok := a.hg.player.pl.vp.(*fakeHGVideoPlayer)
				return ok && p.opts.SourceReader && p.Playing()
			})
			mu.Lock()
			defer mu.Unlock()
			if len(*opened) != 2 || (*opened)[0].url != source || (*opened)[1].url != source {
				t.Fatalf("expected one retry on the same stream: %v", *opened)
			}
			if pos := (*opened)[1].player.Position(); pos != wantPos {
				t.Fatalf("fallback position = %v, want %v", pos, wantPos)
			}
			if calls := svc.resolveCount("ep"); calls != 1 {
				t.Fatalf("ResolvePlayback called %d times, want 1", calls)
			}
		})
	}
}

// Once Media Engine rejected 红果's HEVC, the next episode and the first one
// after a restart open with Source Reader without trying Media Engine (#52).
func TestHGPlayerRemembersSourceReaderOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Source Reader is a Windows playback path")
	}
	svc := &playerStubHGService{resolveFn: func(_ context.Context, id string) (hg.Playback, error) {
		return hg.Playback{EpisodeID: id, Duration: time.Minute, Streams: []hg.Stream{{
			Definition: "1080p", Codec: "bytevc1", URL: "https://cdn.example/" + id + ".mp4",
		}}}, nil
	}}
	failure := errors.New("video: Media Foundation could not play the video (error 4, 0xc00d36b4)")
	rejectMediaEngine := func(a *app) {
		open := a.openHGStream
		a.openHGStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
			pl, err := open(ctx, u, opts, native)
			if !opts.SourceReader {
				pl.close()
				return players{}, failure
			}
			return pl, err
		}
	}
	playingWithReader := func(a *app, url string) func() bool {
		return func() bool {
			p, ok := a.hg.player.pl.vp.(*fakeHGVideoPlayer)
			return ok && p.url == url && p.opts.SourceReader && p.Playing()
		}
	}
	openedWith := func(mu *sync.Mutex, opened *[]openedStreamRecord) []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, o := range *opened {
			out = append(out, o.url+map[bool]string{false: " engine", true: " reader"}[o.opts.SourceReader])
		}
		return out
	}
	series := hg.Series{ID: "s", Title: "测试剧"}
	eps := []hg.Episode{{ID: "e1", Index: 1}, {ID: "e2", Index: 2}}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, time.Minute)
	rejectMediaEngine(a)
	a.switchMode(modeHongguo)
	a.hgOpenPlayer(series, eps, 0)
	waitUntil(t, a, tt, "episode 1 with Source Reader", playingWithReader(a, "https://cdn.example/e1.mp4"))
	a.hgPlayEpisode(1)
	waitUntil(t, a, tt, "episode 2 with Source Reader", playingWithReader(a, "https://cdn.example/e2.mp4"))
	want := []string{"https://cdn.example/e1.mp4 engine", "https://cdn.example/e1.mp4 reader", "https://cdn.example/e2.mp4 reader"}
	if got := openedWith(mu, opened); !slices.Equal(got, want) {
		t.Fatalf("opened %q, want %q", got, want)
	}

	saved, err := json.Marshal(a.current())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	b, tt2, opened2, mu2 := newHGPlayerTestEnv(t, svc, time.Minute)
	base := b.openHGStream
	b.loadSettings(file)
	rejectMediaEngine(b)
	b.switchMode(modeHongguo)
	b.hgOpenPlayer(series, eps, 0)
	waitUntil(t, b, tt2, "episode 1 after a restart", playingWithReader(b, "https://cdn.example/e1.mp4"))
	if got := openedWith(mu2, opened2); !slices.Equal(got, []string{"https://cdn.example/e1.mp4 reader"}) {
		t.Fatalf("after a restart opened %q", got)
	}

	// Source Reader stops opening it and Media Engine plays it: try Media Engine first again.
	b.openHGStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
		if opts.SourceReader {
			return players{}, errors.New("Source Reader failed")
		}
		return base(ctx, u, opts, native)
	}
	b.hgPlayEpisode(1)
	waitUntil(t, b, tt2, "episode 2 with Media Engine", func() bool {
		p, ok := b.hg.player.pl.vp.(*fakeHGVideoPlayer)
		return ok && p.url == "https://cdn.example/e2.mp4" && !p.opts.SourceReader && p.Playing()
	})
	if b.hgSourceReader {
		t.Fatal("Media Engine played, yet episodes still open with Source Reader first")
	}
}

func TestHGPlayerAutoRecoversOnceOnPlaybackNetworkErrorAndStopsOnCodecError(t *testing.T) {
	t.Parallel()
	var resolves atomic.Int32
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			n := resolves.Add(1)
			url := "https://cdn.example/ep1-first.mp4"
			if n > 1 {
				url = "https://cdn.example/ep1-fresh.mp4"
			}
			return hg.Playback{
				EpisodeID: epID,
				Duration:  90 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{
					{Definition: "1080p", Codec: "bytevc1", URL: url, Height: 1080},
				},
			}, nil
		},
	}

	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	open := a.openHGStream
	a.openHGStream = func(ctx context.Context, u string, opts media.StreamOptions, native bool) (players, error) {
		if opts.SourceReader {
			return players{}, errors.New("Source Reader also rejected the format")
		}
		return open(ctx, u, opts, native)
	}
	a.switchMode(modeHongguo)
	tt.Frame()

	series := hg.Series{ID: "ser-recover", Title: "自动恢复测试", EpisodeCount: 1}
	eps := []hg.Episode{{ID: "ep-1", Index: 1, Duration: 90 * time.Second}}
	a.hgOpenPlayer(series, eps, 0)
	tt.Frame()

	waitUntil(t, a, tt, "initial playback ready", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	vp1 := (*opened)[0].player
	mu.Unlock()
	vp1.setPos(25 * time.Second)
	tt.Frame()

	// Simulate async Media Foundation network failure during playback.
	vp1.setErr(errors.New("video: Media Foundation could not play the video (error 2, 0xc00d0001)"))
	tt.Frame()

	waitUntil(t, a, tt, "fresh resolve recovery completed", func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return n >= 2 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})

	mu.Lock()
	second := (*opened)[1]
	mu.Unlock()
	if second.url != "https://cdn.example/ep1-fresh.mp4" {
		t.Fatalf("recovery opened %q, want fresh URL", second.url)
	}
	if resolves.Load() != 2 {
		t.Fatalf("resolve calls = %d, want 2", resolves.Load())
	}

	// A second network error on the same episode must NOT loop; it surfaces the error banner.
	second.player.setErr(errors.New("video: Media Foundation could not play the video (error 2, 0xc00d0001)"))
	tt.Frame()
	tt.Frame()
	if resolves.Load() != 2 {
		t.Fatalf("unexpected retry loop: resolve calls = %d, want 2", resolves.Load())
	}
	if !tt.HasText("HEVC") {
		t.Fatalf("expected error banner mentioning HEVC/network guidance, got texts=%q", tt.Texts())
	}

	// Show codec guidance after the compatibility decoder also fails.
	a.hgRetryPlayback()
	tt.Frame()
	waitUntil(t, a, tt, "manual retry ready", func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return n >= 3 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	beforeCodec := resolves.Load()
	mu.Lock()
	vp3 := (*opened)[2].player
	mu.Unlock()
	vp3.setErr(errors.New("video: Media Foundation could not play the video (error 4, 0xc00d5212)"))
	tt.Frame()
	waitUntil(t, a, tt, "HEVC extension guidance", func() bool { return !a.hg.player.loading && tt.HasText("HEVC 视频扩展") })
	if resolves.Load() != beforeCodec {
		t.Fatalf("codec error should not trigger auto-retry: resolves %d -> %d", beforeCodec, resolves.Load())
	}
	if !tt.HasText("HEVC 视频扩展") {
		t.Fatalf("expected HEVC extension guidance banner, got texts=%q", tt.Texts())
	}

	// 一键安装 installs the free extension, then replays the episode on its own.
	a.installHEVCExt = func(_ context.Context, _ bool, progress func(int)) (bool, error) {
		progress(60)
		return false, nil
	}
	if err := tt.Click("一键安装"); err != nil {
		t.Fatalf("no 一键安装 on the codec banner: %v (texts=%q)", err, tt.Texts())
	}
	waitUntil(t, a, tt, "replay after the install", func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return n >= 4 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if a.hevc.state != hevcFixInstalled {
		t.Fatalf("hevc state = %v, want installed", a.hevc.state)
	}

	// Installed and still refused (#52): the banner keeps the HRESULT.
	mu.Lock()
	vp4 := (*opened)[3].player
	mu.Unlock()
	vp4.setErr(errors.New("video: Media Foundation could not play the video (error 4, 0xc00d36b4)"))
	tt.Frame()
	waitUntil(t, a, tt, "installed extension diagnostic", func() bool { return !a.hg.player.loading && tt.HasText("错误码 0xc00d36b4") })
	if !tt.HasText("错误码 0xc00d36b4") || !tt.HasText("诊断信息") {
		t.Fatalf("installed banner lacks the error code: %q", tt.Texts())
	}

	// An extension Windows refuses as unlicensed (#84): 一键修复 replaces it.
	if runtime.GOOS == "windows" {
		if !tt.HasText("诊断信息") {
			t.Fatal("diagnostics missing after both decoders failed")
		}
		a.hgRetryPlayback()
		waitUntil(t, a, tt, "manual retry before licensing failure", func() bool { return a.hg.player.pl.vp != nil && !a.hg.player.loading })
		vp4 = a.hg.player.pl.vp.(*fakeHGVideoPlayer)
	}
	vp4.setErr(errors.New("video: Media Foundation could not play the video (error 4, 0xc00db3b3)"))
	tt.Frame()
	tt.Frame()
	replaced := false
	a.installHEVCExt = func(_ context.Context, replace bool, _ func(int)) (bool, error) {
		replaced = replace
		return false, nil
	}
	if err := tt.Click("一键修复"); err != nil {
		t.Fatalf("no 一键修复 on the unlicensed banner: %v (texts=%q)", err, tt.Texts())
	}
	waitUntil(t, a, tt, "replay after the replace", func() bool {
		mu.Lock()
		n := len(*opened)
		mu.Unlock()
		return n >= 5 && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if !replaced {
		t.Fatal("一键修复 installed without replacing the refused extension")
	}
}

// In 网页全屏 a vertical drama's window can be as narrow as the video (#12):
// the bar keeps the episode buttons and 选集, gives up the rest, and stays
// inside the window; the episodes, opened, float over the video.
func TestHGPlayerNarrowTheaterBar(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "1080p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 1080}}}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-narrow", Title: "竖屏短剧"}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 90 * time.Second}, {ID: "ep-2", Index: 2, Duration: 90 * time.Second}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "player ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
	a.hg.player.drawerOpen, a.hg.player.paused, a.theater = false, true, true

	const w = 430 // 9:16 at 760 high
	tt.SetSize(w, 760)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Access("去黑边：窗口贴合视频比例"); ok {
		t.Fatal("去黑边 shows though the window already fits the 9:16 picture")
	}
	for _, name := range []string{"下一集", "选集", "全屏"} {
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%s gone from a %d px bar", name, w)
		}
		if ai.Bounds.X+ai.Bounds.W > w {
			t.Fatalf("%s at %+v, past the window's %d px", name, ai.Bounds, w)
		}
	}
	if _, ok := tt.Access("清屏"); ok {
		t.Fatalf("清屏 kept on a %d px bar", w)
	}

	// 选集 open floats over the video, which keeps the window's width.
	a.hg.player.drawerOpen = true
	tt.Frame()
	tt.Frame()
	if bar, ok := tt.Access("进度"); !ok || bar.Bounds.W < w-40 {
		t.Fatalf("the episodes open squeeze the video to %+v in a %d px window", bar.Bounds, w)
	}
}

func TestPlanFit(t *testing.T) {
	t.Parallel()
	const tall, taller, wide = 9.0 / 16, 9.0 / 20, 16.0 / 9
	screen := [2]float32{1920, 1080}
	for _, tc := range []struct {
		name        string
		win         [2]float32
		r, side     float32
		room        [2]float32
		w, h        float32
		closePanel  bool
		gainAtLeast float32
	}{
		{"landscape loses the bars above", [2]float32{1280, 900}, wide, 0, screen, 1280, 720, false, 180},
		{"9:16 narrower than the least grows taller", [2]float32{960, 620}, tall, 0, screen, 400, 711.11, false, 600},
		{"the screen caps the growth", [2]float32{960, 620}, tall, 0, [2]float32{960, 620}, 400, 620, false, 500},
		{"a panel that keeps the picture theaterVideoW stays", [2]float32{1280, 700}, tall, hgDrawerWidth, screen, 765.75, 700, false, 500},
		{"a panel that would float closes", [2]float32{1280, 560}, tall, hgDrawerWidth, screen, 400, 711.11, true, 500},
		{"9:20 closes the panel and grows", [2]float32{1280, 700}, taller, hgDrawerWidth, screen, 400, 888.89, true, 500},
		{"a floating panel closes", [2]float32{600, 700}, tall, hgDrawerWidth, screen, 400, 711.11, true, 150},
		{"too low for the least grows wider", [2]float32{400, 300}, 21.0 / 9, 0, screen, 466.67, 200, false, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, gain := planFit(tc.win, tc.r, tc.side, tc.room)
			if math.Abs(float64(p.w-tc.w)) > 0.01 || math.Abs(float64(p.h-tc.h)) > 0.01 || p.closePanel != tc.closePanel {
				t.Fatalf("plan = %+v, want %.2f×%.2f close %v", p, tc.w, tc.h, tc.closePanel)
			}
			if gain < tc.gainAtLeast {
				t.Fatalf("gain = %.2f, want at least %.0f", gain, tc.gainAtLeast)
			}
			if !p.closePanel && tc.side > 0 && !panelBeside(p.w, tc.side) {
				t.Fatalf("the panel kept at %.2f px floats over the picture", p.w)
			}
		})
	}
	if w, h := (fitPlan{w: 400, h: 711.11}).pixels(1.25); w != 500 || h != 889 {
		t.Fatalf("pixels at 1.25 = %d×%d, want 500×889", w, h)
	}
}

// 去黑边 in 网页全屏, from the window sizes that broke it: the episodes never
// end up over the picture, and once the window fits, the button goes and the
// bar keeps its buttons inside the stage.
func TestHGTheaterFitWindow(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "1080p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 1080}}}, nil
		},
	}
	const fitLabel = "去黑边：窗口贴合视频比例"
	for _, tc := range []struct {
		name      string
		w, h      int
		zoom      float32
		drawer    bool
		keepsOpen bool
	}{
		{"1280x700 with the episodes", 1280, 700, 1, true, true},
		{"1280x560 with the episodes", 1280, 560, 1, true, false},
		{"960x620 without", 960, 620, 1, false, false},
		{"1280x1000 zoomed 2", 1280, 1000, 2, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
			a.switchMode(modeHongguo)
			tt.Frame()
			a.hgOpenPlayer(hg.Series{ID: "ser-fit", Title: "竖屏短剧"}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 90 * time.Second}, {ID: "ep-2", Index: 2, Duration: 90 * time.Second}}, 0)
			tt.Frame()
			waitUntil(t, a, tt, "player ready", func() bool { return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading })
			hp := a.hg.player
			hp.paused, a.theater = true, true
			tt.Frame() // 网页全屏 puts the episodes away (#285): opened again, as 选集 does
			hp.drawerOpen, hp.drawerInit = tc.drawer, true
			a.uiScale = tc.zoom // 界面大小, which the view zooms by
			tt.SetSize(tc.w, tc.h)
			tt.Frame()
			tt.Frame()

			if err := tt.Click(fitLabel); err != nil {
				t.Fatalf("去黑边 missing: %v; texts=%q", err, tt.Texts())
			}
			tt.Frame()
			if hp.drawerOpen != tc.keepsOpen {
				t.Fatalf("after 去黑边 drawerOpen = %v, want %v", hp.drawerOpen, tc.keepsOpen)
			}
			// The window takes the plan: the tester has no window to resize.
			view := [2]float32{float32(tc.w) / tc.zoom, float32(tc.h) / tc.zoom}
			p, _ := planFit(view, 720.0/1280, onOff(tc.drawer, float32(hgDrawerWidth), 0), view)
			tt.SetSize(p.pixels(tc.zoom))
			tt.Frame()
			tt.Frame()

			stageW := p.w
			if hp.drawerOpen {
				if !panelBeside(p.w, hgDrawerWidth) {
					t.Fatalf("the episodes float over the picture in a %.0f px window", p.w)
				}
				stageW -= hgDrawerWidth + 32
			}
			if _, ok := tt.Access(fitLabel); ok {
				t.Fatalf("去黑边 still shows at %.0f×%.0f, where it does nothing", p.w, p.h)
			}
			for _, name := range []string{"上一集", "下一集", "选集", "网页全屏", "全屏"} {
				if name == "网页全屏" {
					name = "退出网页全屏"
				}
				ai, ok := tt.Access(name)
				if !ok {
					t.Fatalf("%s gone from a %.0f px stage; texts=%q", name, stageW, tt.Texts())
				}
				if ai.Bounds.X+ai.Bounds.W > stageW*tc.zoom+0.5 { // bounds are in pixels
					t.Fatalf("%s at %+v, past the %.0f px stage", name, ai.Bounds, stageW)
				}
			}
		})
	}
}

// #150: 红果's bar has 小窗, which plays the episode over other windows; the
// main window shows 小窗播放中 meanwhile, 小窗 pauses it, and leaving 红果
// closes it.
func TestHGPlayerPip(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "s1", Title: "闪婚总裁", EpisodeCount: 2}, []hg.Episode{{ID: "e1", Index: 1}, {ID: "e2", Index: 2}}, 1)
	tt.Frame()
	waitUntil(t, a, tt, "episode playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading
	})
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("no 小窗 on 红果's bar: %v", err)
	}
	tt.Frame()
	if !a.pipOn || !tt.HasText("小窗播放中") {
		t.Fatalf("小窗 on: %v, main window %q", a.pipOn, tt.Texts())
	}
	pip := newPipTester(a, 320, 180)
	pip.Frame()
	if pip.HasText("在主窗口里") {
		t.Fatalf("小窗 plays nothing: %q", pip.Texts())
	}
	if want := 720.0 / 1280; a.pipRatio != want { // the episode is portrait: so is 小窗 (#252)
		t.Fatalf("小窗 shaped to %v; want the episode's %v", a.pipRatio, want)
	}
	pip.Move(160, 90) // its bar shows under the pointer
	pip.Frame()
	if err := pip.Click("暂停"); err != nil {
		t.Fatal(err)
	}
	pip.Frame()
	if !a.hg.player.paused || !pip.HasText("闪婚总裁 · 第2集") {
		t.Fatalf("小窗 暂停: paused %v, %q", a.hg.player.paused, pip.Texts())
	}
	if err := tt.Click("回到这里播放"); err != nil {
		t.Fatalf("click 回到这里播放: %v", err)
	}
	tt.Frame()
	if a.pipOn {
		t.Fatal("回到这里播放 did not close 小窗")
	}
	if err := tt.Click("小窗"); err != nil {
		t.Fatalf("reopen 小窗: %v", err)
	}
	tt.Frame()
	if !a.pipOn {
		t.Fatal("reopen 小窗 failed")
	}
	a.switchMode(modeDouyin)
	if a.pipOn {
		t.Fatal("小窗 stayed open out of 红果")
	}
}

// #178: 红果's 小窗 has the progress and 上一集/下一集 on its bar, and flies the
// episode's bullet comments, which the main window flies no more meanwhile.
func TestHGPipControlsAndDanmaku(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
		},
		danmakuFn: func(_ context.Context, seriesID, epID string, startMs int64, cursor string) (hg.DanmakuPage, error) {
			return hg.DanmakuPage{Items: []hg.Danmaku{{At: 8 * time.Second, Text: "高能预警弹幕"}, {At: 9 * time.Second, Text: "太爽了吧"}}}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "s1", Title: "闪婚总裁", EpisodeCount: 2}, []hg.Episode{{ID: "e1", Index: 1}, {ID: "e2", Index: 2}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "episode and comments loaded", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading && a.hg.player.dmLoaded
	})
	if err := tt.Click("小窗"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	vp := (*opened)[len(*opened)-1].player
	mu.Unlock()
	vp.setPos(10 * time.Second)
	tt.Frame()
	if n := len(a.hg.player.dm.lane); n != 0 {
		t.Fatalf("the main window flies %d comments with 小窗 on", n)
	}
	pip := newPipTester(a, 480, 270)
	pip.Move(240, 100)
	pip.Frame()
	if n := len(a.hg.player.dm.lane); n != 2 {
		t.Fatalf("小窗 flies %d comments, want 2", n)
	}
	r, ok := pip.Find("进度")
	if !ok {
		t.Fatalf("no progress in 小窗: %q", pip.Texts())
	}
	pip.Press(r.X+r.W/2, r.Y+r.H/2)
	pip.Frame()
	pip.Release(r.X+r.W/2, r.Y+r.H/2)
	pip.Frame()
	vp.mu.Lock()
	seeks := slices.Clone(vp.seeks)
	vp.mu.Unlock()
	if len(seeks) == 0 || seeks[len(seeks)-1] < 44*time.Second || seeks[len(seeks)-1] > 46*time.Second {
		t.Fatalf("a press mid-progress seeks to %v, want 45s", seeks)
	}
	if ai, ok := pip.Access("上一集"); !ok || !ai.Disabled {
		t.Fatalf("上一集 on the first episode: %+v, found %v", ai, ok)
	}
	if err := pip.Click("下一集"); err != nil {
		t.Fatal(err)
	}
	if a.hg.player.epIdx != 1 || !a.pipOn {
		t.Fatalf("下一集: episode %d, 小窗 %v", a.hg.player.epIdx, a.pipOn)
	}
}

// #177: 小窗 minimizes the main window, which builds no frame meanwhile; the
// episode moves on to the next as it ends all the same.
func TestMinimizedHGMovesOnAsEpisodeEnds(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}}}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "s1", Title: "闪婚总裁", EpisodeCount: 2}, []hg.Episode{{ID: "e1", Index: 1}, {ID: "e2", Index: 2}}, 0)
	tt.Frame()
	waitUntil(t, a, tt, "episode playing", func() bool {
		return a.hg.player != nil && a.hg.player.pl.vp != nil && !a.hg.player.loading && !a.hg.player.paused
	})
	mu.Lock()
	fp := (*opened)[len(*opened)-1].player
	mu.Unlock()
	fp.mu.Lock()
	fp.pos = 90*time.Second - 100*time.Millisecond
	fp.mu.Unlock()
	// What the minimized window does in place of its frames, then what it
	// posted, building no frame.
	a.followVideo()
	for a.hg.player.epIdx != 1 {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(time.Second):
			t.Fatalf("the episode ended while minimized and did not move on: playing episode %d", a.hg.player.epIdx)
		}
	}
}

// A remote's keys work 红果 (#194): 选集 picks an episode with the arrows,
// which the player's ↑/↓ and ←/→ give way to meanwhile, Enter plays it and
// Escape closes 选集 only; 追剧 toggles; 选季 goes to the next season out;
// 换一部 goes on to another drama.
func TestHGRemoteKeys(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	svc.seasonsFn = func(context.Context, string) ([]hg.Season, error) {
		return []hg.Season{
			{SeriesID: "ser-1", Label: "第1季", ReleaseStatus: hg.ReleaseFinished, Current: true},
			{SeriesID: "ser-up", Label: "第2季", ReleaseStatus: hg.ReleaseUpcoming},
			{SeriesID: "ser-3", Label: "第3季", ReleaseStatus: hg.ReleaseReleased},
		}, nil
	}
	svc.episodesFn = func(_ context.Context, id string) ([]hg.Episode, error) {
		return []hg.Episode{{ID: id + "-ep-1", Index: 1}, {ID: id + "-ep-2", Index: 2}}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	eps := make([]hg.Episode, 12)
	for i := range eps {
		eps[i] = hg.Episode{ID: fmt.Sprintf("ep-%d", i+1), Index: i + 1, Duration: 90 * time.Second}
	}
	a.hgOpenPlayer(hg.Series{ID: "ser-1", Title: "遥控短剧"}, eps, 0)
	waitUntil(t, a, tt, "episode 1 playing with its seasons", func() bool {
		hp := a.hg.player
		return hp.pl.vp != nil && !hp.loading && len(hp.seasons) == 3
	})
	press := func(mods ui.Modifiers, k ui.Key) {
		tt.Key(mods, k)
		tt.Frame()
	}
	hp := a.hg.player

	press(0, ui.KeyE)
	press(0, ui.KeyRight)
	press(0, ui.KeyDown)
	if !hp.drawerOpen || hp.drawerTab != hgDrawerTabEpisodes || hp.epIdx != 0 || hp.at() != 0 {
		t.Fatalf("选集 then → ↓: drawer %v tab %d, episode index %d at %v; want 选集 open, still episode 1 at 0", hp.drawerOpen, hp.drawerTab, hp.epIdx, hp.at())
	}
	press(0, ui.KeyEnter)
	waitUntil(t, a, tt, "episode 7 playing", func() bool { return hp.epIdx == 6 && svc.resolveCount("ep-7") == 1 })

	press(0, ui.KeyE)
	press(0, ui.KeyEscape)
	if a.hg.player != hp || hp.drawerOpen {
		t.Fatalf("Escape in 选集: player %p (was %p), drawer open %v; want the player kept, 选集 closed", a.hg.player, hp, hp.drawerOpen)
	}
	press(0, ui.KeyDown)
	if hp.epIdx != 7 {
		t.Fatalf("↓ after 选集 closed went to episode index %d, want 7", hp.epIdx)
	}

	press(0, ui.KeyC)
	if !hgIsFavorited(a.hg, "ser-1") {
		t.Fatal("追剧 key did not add the drama to 追剧")
	}
	press(0, ui.KeyC)
	if hgIsFavorited(a.hg, "ser-1") {
		t.Fatal("追剧 key again did not take it out")
	}

	press(ui.Shift, ui.KeyE)
	waitUntil(t, a, tt, "season 3 playing", func() bool { return hp.series.ID == "ser-3" && hp.listLoaded && hp.pl.vp != nil })
	press(ui.Shift, ui.KeyE)
	waitUntil(t, a, tt, "back to season 1", func() bool { return hp.series.ID == "ser-1" && hp.listLoaded })

	press(0, ui.KeyN)
	if a.hg.root != hgRootFeed || a.hg.player == hp {
		t.Fatalf("换一部 outside 刷剧: root %v, same player %v; want 刷剧", a.hg.root, a.hg.player == hp)
	}
}

// 刷剧 opens a drama with no 追剧 count; the stage's bar shows the one series
// detail has beside 追剧, and nothing for a drama with none (#337).
func TestHGPlayerBarShowsFollowCount(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{}
	svc.episodesFn = func(_ context.Context, id string) ([]hg.Episode, error) {
		return []hg.Episode{{ID: id + "-ep-1", Index: 1}}, nil
	}
	svc.getSeriesFn = func(_ context.Context, id string) (hg.Series, error) {
		if id == "drama-a" {
			return hg.Series{ID: id, FollowCount: 13032345}, nil
		}
		return hg.Series{ID: id}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	h := a.hg
	h.root, h.feed, h.feedIdx = hgRootFeed, []hg.Series{{ID: "drama-a", Title: "太奶奶"}, {ID: "drama-b", Title: "无人追"}}, 0
	a.hgFeedOpen(h.feed[0])
	waitUntil(t, a, tt, "追剧 count beside 追剧", func() bool { return tt.HasText("1303.2万") })

	a.hgFeedOpen(h.feed[1])
	waitUntil(t, a, tt, "drama B listed", func() bool { return a.hg.player.listLoaded })
	tt.Frame()
	if !tt.HasText("无人追") || tt.HasText("1303.2万") || a.hg.player.series.FollowCount != 0 {
		t.Fatalf("drama without a count: texts %q, FollowCount %d", tt.Texts(), a.hg.player.series.FollowCount)
	}
}

// #356: the drawer's 简介 shows what series detail says of a drama opened
// without it: score, 追剧 count, episodes, the synopsis, tags and cast.
func TestHGDrawerSynopsis(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{}
	svc.episodesFn = func(_ context.Context, id string) ([]hg.Episode, error) {
		return []hg.Episode{{ID: id + "-ep-1", Index: 1}, {ID: id + "-ep-2", Index: 2}}, nil
	}
	synopsis := "一场雨夜车祸，让外卖员墨默与酒店总经理陆雨馨有了交集。他原本只想挣钱给父亲治病，却因接连的误会丢了工作。"
	svc.getSeriesFn = func(_ context.Context, id string) (hg.Series, error) {
		return hg.Series{ID: id, Abstract: synopsis, Score: "9.1分", Category: "都市", Tags: []string{"大男主", "都市", "现代"},
			Actors: []string{"墨默", "陆雨馨"}, FollowCount: 231000, EpisodeCount: 2}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	a.hgOpenPlayer(hg.Series{ID: "drama-s", Title: "逆袭人生"}, nil, 0)
	waitUntil(t, a, tt, "detail in", func() bool { return a.hg.player != nil && a.hg.player.series.Abstract != "" && a.hg.player.listLoaded })
	a.hg.player.drawerOpen = true
	tt.Frame()
	if tt.HasText(synopsis) {
		t.Fatal("选集 shows the synopsis")
	}
	if err := tt.Click("简介"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"基本信息", synopsis, "9.1分", "23.1万", "全2集", "都市", "大男主", "现代", "主演：墨默、陆雨馨"} {
		if !tt.HasText(want) {
			t.Fatalf("简介 lacks %q: %q", want, tt.Texts())
		}
	}
}

// 换一部 in 刷剧 goes to the next drama though its wheel is set to 换一集.
func TestHGNextDramaKeyInFeed(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{}
	svc.episodesFn = func(_ context.Context, id string) ([]hg.Episode, error) {
		return []hg.Episode{{ID: id + "-ep-1", Index: 1}, {ID: id + "-ep-2", Index: 2}}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	a.hgFeedEpisodes = true
	h := a.hg
	h.root, h.feed, h.feedIdx = hgRootFeed, []hg.Series{{ID: "drama-a"}, {ID: "drama-b"}}, 0
	a.hgFeedOpen(h.feed[0])
	waitUntil(t, a, tt, "drama A listed", func() bool { return a.hg.player.listLoaded })
	tt.Key(0, ui.KeyN)
	tt.Frame()
	if h.feedIdx != 1 || a.hg.player.series.ID != "drama-b" || !a.hg.player.feed {
		t.Fatalf("换一部 in 刷剧: feed index %d, playing %q; want drama B", h.feedIdx, a.hg.player.series.ID)
	}
}

func TestHGPictureWheelAndDoubleClick(t *testing.T) {
	t.Parallel()
	drama := hg.Series{ID: "ser-w", Title: "滚轮短剧"}
	svc := &playerStubHGService{
		stubHGService: stubHGService{
			discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
				return hg.Page[hg.Series]{Items: []hg.Series{drama}}, nil
			},
			getSeriesFn: func(context.Context, string) (hg.Series, error) { return drama, nil },
			episodesFn: func(context.Context, string) ([]hg.Episode, error) {
				return []hg.Episode{{ID: "ep-1", Index: 1}, {ID: "ep-2", Index: 2}}, nil
			},
		},
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "recommendation card visible", func() bool { return tt.HasText(drama.Title) })
	if err := tt.Click(drama.Title); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "detail episode visible", func() bool { return tt.HasText("第1集") })
	if err := tt.Click("第1集"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "episode 1 playing", func() bool {
		hp := a.hg.player
		return hp != nil && hp.pl.vp != nil && !hp.loading
	})
	hp := a.hg.player
	a.setVolume(0.5, false)
	const x, y = 300, 300

	tt.Wheel(x, y, 0, 40)
	tt.Frame()
	if hp.epIdx != 1 || a.volume != 0.5 {
		t.Fatalf("wheel down over the recommended drama: episode index %d, volume %v; want episode 2 at 0.5", hp.epIdx, a.volume)
	}
	waitUntil(t, a, tt, "episode 2 playing", func() bool { return hp.pl.vp != nil && !hp.loading })

	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	tt.Frame()
	if !a.theater || hp.paused {
		t.Fatalf("double click: theater %v, paused %v; want full screen, playing", a.theater, hp.paused)
	}

	hp.feed = true
	a.hg.feed = []hg.Series{hp.series, {ID: "ser-next"}}
	tt.Wheel(x, y, 0, 40)
	tt.Frame()
	if a.volume != 0.5 || a.hg.player.series.ID != "ser-next" {
		t.Fatalf("wheel in 刷剧: volume %v, playing %q; want the volume kept and the next drama", a.volume, a.hg.player.series.ID)
	}
}

// Over a drama, the pointer resting at the window's left edge brings out a
// dock of the modes shown (#197); one click there leaves the drama for that
// mode as the brand menu does, and it goes once the pointer moves away.
// Dialogs and 边缘浮窗 off keep it in.
func TestEdgeModeDock(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, opened, mu := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-d", Title: "浮窗短剧"}, []hg.Episode{{ID: "ep-1", Index: 1}}, 0)
	waitUntil(t, a, tt, "episode 1 playing", func() bool { return a.hg.player.pl.vp != nil && !a.hg.player.loading })
	a.modes.hide(modeTikTok, true)
	docked := func() bool {
		_, ok := tt.Find("切换到 哔哩哔哩")
		return ok
	}
	rest := func(x float32, d time.Duration) {
		tt.Move(x, 380)
		tt.Frame()
		tt.Advance(d)
		tt.Frame()
	}

	rest(2, 50*time.Millisecond)
	if docked() {
		t.Fatal("the dock came out before the pointer rested at the edge")
	}
	rest(2, 200*time.Millisecond)
	if !docked() {
		t.Fatalf("no dock after resting at the edge; texts %q", tt.Texts())
	}
	if _, ok := tt.Find("切换到 MyTikTok"); ok {
		t.Fatal("the dock lists TikTok, which is hidden")
	}
	rest(40, time.Second)
	if !docked() {
		t.Fatal("the dock went with the pointer over it")
	}
	rest(600, time.Second)
	if docked() {
		t.Fatal("the dock stayed with the pointer away from it")
	}

	for name, keep := range map[string]func(bool){
		"设置":   func(on bool) { a.settingsOpen = on },
		"浮窗关闭": func(on bool) { a.dockOff = on },
	} {
		keep(true)
		rest(2, 300*time.Millisecond)
		keep(false)
		if docked() {
			t.Fatalf("the dock came out with %s", name)
		}
		rest(600, time.Second)
	}

	rest(2, 300*time.Millisecond)
	if err := tt.Click("切换到 抖音"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	mu.Lock()
	ep1 := (*opened)[0].player
	mu.Unlock()
	if a.mode != modeDouyin || !ep1.closed || a.edge.open {
		t.Fatalf("dock 抖音: mode %v, drama's stream closed %v, dock open %v", a.mode, ep1.closed, a.edge.open)
	}
}

// With 分屏, the dock names the mode beside the main pane, and its click
// swaps the panes as the brand menu's does.
func TestEdgeModeDockInSplit(t *testing.T) {
	t.Parallel()
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID, Duration: 90 * time.Second, ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams: []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	a.hgOpenPlayer(hg.Series{ID: "ser-s", Title: "分屏短剧"}, []hg.Episode{{ID: "ep-1", Index: 1}}, 0)
	waitUntil(t, a, tt, "episode 1 playing", func() bool { return a.hg.player.pl.vp != nil && !a.hg.player.loading })
	a.splitOpen()
	tt.Frame()
	if !a.split.on || a.split.side != modeHongguo || a.mode != modeDouyin {
		t.Fatalf("分屏: on %v, side %v, main %v", a.split.on, a.split.side, a.mode)
	}
	tt.Move(2, 380)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("红果·副") {
		t.Fatalf("the dock does not mark 红果 beside: %q", tt.Texts())
	}
	if err := tt.Click("切换到 红果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.mode != modeHongguo || a.split.side != modeNone || !a.split.on {
		t.Fatalf("dock 红果: main %v, side %v, split %v", a.mode, a.split.side, a.split.on)
	}
}
