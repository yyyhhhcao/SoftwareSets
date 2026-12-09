package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/tiktok"
)

func testPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func seedLoadedImage(t *testing.T, im *images, url string, w, h int) {
	t.Helper()
	done := make(chan func(), 4)
	origPost := im.post
	origFetch := im.fetch
	raw := testPNGBytes(t, w, h)
	im.fetch = func(string) ([]byte, error) { return raw, nil }
	im.post = func(fn func()) { done <- fn }
	defer func() {
		im.fetch = origFetch
		im.post = origPost
	}()
	im.get(url)
	(<-done)()
	if len(im.m) == 0 || im.bytes == 0 {
		t.Fatalf("failed to seed image %q: len=%d bytes=%d", url, len(im.m), im.bytes)
	}
}

func TestImagesClearAndInFlightLoad(t *testing.T) {
	t.Parallel()
	var none *images
	none.clear() // nil-safe

	raw := testPNGBytes(t, 16, 16)
	release := make(chan struct{})
	done := make(chan func(), 16)
	var failCalls int

	im := newImages(func(url string) ([]byte, error) {
		switch url {
		case "inflight", "inflight-full":
			<-release
			return raw, nil
		case "inflight-err":
			<-release
			return nil, errors.New("boom")
		default:
			return raw, nil
		}
	}, func(fn func()) { done <- fn })
	im.failed = func(error) { failCalls++ }

	// Populate cache and verify clear() drops entries and resets accounted bytes.
	im.get("cached")
	(<-done)()
	if len(im.m) != 1 || im.bytes != 16*16*4 {
		t.Fatalf("before clear: len=%d bytes=%d", len(im.m), im.bytes)
	}

	// Start in-flight loads (standard key, @full key, and erroring load).
	im.get("inflight")
	im.getFull("inflight-full")
	im.get("inflight-err")
	if len(im.m) != 4 {
		t.Fatalf("expected 4 entries before clear, got %d", len(im.m))
	}

	im.clear()
	if len(im.m) != 0 || im.bytes != 0 {
		t.Fatalf("after clear: len=%d bytes=%d, want 0/0", len(im.m), im.bytes)
	}

	// Let the pre-clear loads finish and run their posted callbacks.
	close(release)
	for range 3 {
		(<-done)()
	}
	if len(im.m) != 0 || im.bytes != 0 || failCalls != 0 {
		t.Fatalf("stale callbacks corrupted cleared cache: len=%d bytes=%d failCalls=%d", len(im.m), im.bytes, failCalls)
	}

	// Re-requesting a key after clear() works cleanly and accounts bytes once.
	im.get("inflight")
	(<-done)()
	if len(im.m) != 1 || im.bytes != 16*16*4 || im.get("inflight") == nil {
		t.Fatalf("post-clear reload failed: len=%d bytes=%d", len(im.m), im.bytes)
	}
}

func TestClearInactiveModeImagesOnSwitchMode(t *testing.T) {
	t.Parallel()
	feed := stub("推荐", 2)
	a := withRoots(&app{
		pages:          []*page{feed},
		posted:         make(chan func(), 64),
		newBiliService: func(bili.Config) bili.Service { return &stubBiliService{} },
	})
	a.img = newImages(nil, a.post)
	a.photos = newImages(nil, a.post)
	seedLoadedImage(t, a.img, "https://dy.test/cover.png", 8, 8)
	seedLoadedImage(t, a.photos, "https://dy.test/photo.png", 12, 12)

	// Leaving Douyin for Bili clears a.img and a.photos.
	a.switchMode(modeBili)
	if a.mode != modeBili {
		t.Fatalf("mode = %v, want modeBili", a.mode)
	}
	if len(a.img.m) != 0 || a.img.bytes != 0 {
		t.Fatalf("a.img not cleared on leaving Douyin: len=%d bytes=%d", len(a.img.m), a.img.bytes)
	}
	if len(a.photos.m) != 0 || a.photos.bytes != 0 {
		t.Fatalf("a.photos not cleared on leaving Douyin: len=%d bytes=%d", len(a.photos.m), a.photos.bytes)
	}

	// Seed Bili's image cache and switch back to Douyin -> a.bili.img cleared.
	if a.bili == nil || a.bili.img == nil {
		t.Fatal("expected a.bili.img to be initialized")
	}
	seedLoadedImage(t, a.bili.img, "https://bili.test/cover.png", 10, 10)
	a.switchMode(modeDouyin)
	if a.mode != modeDouyin {
		t.Fatalf("mode = %v, want modeDouyin", a.mode)
	}
	if len(a.bili.img.m) != 0 || a.bili.img.bytes != 0 {
		t.Fatalf("a.bili.img not cleared on leaving Bili: len=%d bytes=%d", len(a.bili.img.m), a.bili.img.bytes)
	}

	// Verify all other mode suspend helpers clear their image caches too.
	a.hg = &hgApp{img: newImages(nil, a.post)}
	a.yt = &ytApp{img: newImages(nil, a.post)}
	a.rr = &rrApp{img: newImages(nil, a.post)}
	a.tv = &tvApp{img: newImages(nil, a.post)}
	seedLoadedImage(t, a.hg.img, "https://hg.test/c.png", 8, 8)
	seedLoadedImage(t, a.yt.img, "https://yt.test/c.png", 8, 8)
	seedLoadedImage(t, a.rr.img, "https://rr.test/c.png", 8, 8)
	seedLoadedImage(t, a.tv.img, "https://tv.test/c.png", 8, 8)

	a.hgSuspend()
	a.ytSuspend()
	a.rrSuspend()
	a.tvSuspend()

	for name, im := range map[string]*images{
		"hg": a.hg.img,
		"yt": a.yt.img,
		"rr": a.rr.img,
		"tv": a.tv.img,
	} {
		if len(im.m) != 0 || im.bytes != 0 {
			t.Fatalf("%s.img not cleared on suspend: len=%d bytes=%d", name, len(im.m), im.bytes)
		}
	}
}

func TestClearInactiveAlbumPhotosOnLeave(t *testing.T) {
	t.Parallel()
	alb := albumVideo("alb-1", 3, "")
	vid1 := dy.Video{ID: "vid-1"}
	vid2 := dy.Video{ID: "vid-2"}
	alb2 := albumVideo("alb-2", 2, "")

	p := &page{
		title: "推荐",
		done:  true,
		list:  []*slot{{v: alb}, {v: vid1}, {v: vid2}, {v: alb2}},
	}
	a := withRoots(&app{
		pages:  []*page{p},
		posted: make(chan func(), 64),
	})
	a.photos = newImages(nil, a.post)
	seedLoadedImage(t, a.photos, alb.Album.Photos[0].URL, 16, 16)

	// Staying on an album keeps a.photos intact.
	a.sync()
	if len(a.photos.m) != 1 || a.photos.bytes == 0 {
		t.Fatalf("a.photos cleared while still on album: len=%d bytes=%d", len(a.photos.m), a.photos.bytes)
	}

	// Moving from an album to a regular video (followed by another regular video) clears a.photos.
	p.idx = 1
	a.sync()
	if len(a.photos.m) != 0 || a.photos.bytes != 0 {
		t.Fatalf("a.photos not cleared after leaving album for regular video: len=%d bytes=%d", len(a.photos.m), a.photos.bytes)
	}

	// On a regular video whose next item IS an album, keep preloaded album photo.
	p.idx = 2
	seedLoadedImage(t, a.photos, alb2.Album.Photos[0].URL, 16, 16)
	a.sync()
	if len(a.photos.m) != 1 || a.photos.bytes == 0 {
		t.Fatalf("a.photos cleared when next item is an album: len=%d bytes=%d", len(a.photos.m), a.photos.bytes)
	}

	// Leaving a player page for a grid page clears a.photos.
	grid := &page{title: "搜索", grid: true, done: true}
	a.pages = append(a.pages, grid)
	a.sync()
	if len(a.photos.m) != 0 || a.photos.bytes != 0 {
		t.Fatalf("a.photos not cleared on grid page: len=%d bytes=%d", len(a.photos.m), a.photos.bytes)
	}
}

func TestOrbitPageReturnAfterModeSwitchDoesNotPrefetchCovers(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{
		pages:      []*page{stub("推荐", 1)},
		orbitPicks: &page{},
		posted:     make(chan func(), 16),
	})
	a.img = newImages(nil, a.post)
	p := a.orbitPicks
	p.list = []*slot{{v: dy.Video{ID: "v1", Cover: "https://dy.test/c1.png"}}}
	a.orbit.source = orbitPicks

	// User switches away to Bili before the in-flight orbit page returns.
	a.switchMode(modeBili)
	if len(a.img.m) != 0 {
		t.Fatalf("a.img not cleared on switchMode: len=%d", len(a.img.m))
	}

	// Late page load adds items to p.list, but must NOT re-populate a.img.
	p.list = append(p.list, &slot{v: dy.Video{ID: "v2", Cover: "https://dy.test/c2.png"}})
	a.onOrbitSourceLoaded(p, 1)
	if len(a.img.m) != 0 {
		t.Fatalf("late orbit load re-populated inactive a.img: len=%d", len(a.img.m))
	}
}

func TestDouyinOrbitPaginationAfterSwitchToTikTok(t *testing.T) {
	t.Parallel()
	returned := dy.Video{ID: "new", Cover: "https://dy.test/new.png"}
	release := make(chan struct{})
	p := stub("精选", 2*orbitRing-1)
	p.done = false
	p.next = func() ([]dy.Video, error) {
		<-release
		return []dy.Video{returned}, nil
	}
	a := withRoots(&app{
		pages:      []*page{stub("推荐", 1)},
		orbitPicks: p,
		posted:     make(chan func(), 16),
		tt:         &tiktok.Client{},
		ttFeed:     stub("For You", 0),
	})
	a.orbit.source = orbitPicks
	a.img = newImages(func(string) ([]byte, error) { return nil, errors.New("unexpected cover fetch") }, a.post)

	a.cycleOrbit()
	if !p.fetching {
		t.Fatal("换一批 did not start pagination")
	}
	a.switchMode(modeTikTok)
	close(release)
	(<-a.posted)()

	if a.mode != modeTikTok || len(p.list) != 2*orbitRing || p.list[2*orbitRing-1].v.ID != returned.ID {
		t.Fatalf("mode=%v, Douyin orbit list=%d items, want TikTok with the returned Douyin page retained", a.mode, len(p.list))
	}
	if len(a.img.m) != 0 {
		t.Fatalf("late Douyin pagination started %d cover loads in TikTok", len(a.img.m))
	}
}

func TestHGOrbitDiscoverAfterSwitchToBili(t *testing.T) {
	t.Parallel()
	returned := hg.Series{ID: "new", CoverURL: "https://hg.test/new.png"}
	release := make(chan struct{})
	h := &hgApp{
		root: hgRootOrbit,
		svc: &stubHGService{
			discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
				<-release
				return hg.Page[hg.Series]{Items: []hg.Series{returned}, Cursor: "next", HasMore: true}, nil
			},
		},
	}
	h.discoverList("漫剧").appendUnique([]hg.Series{{ID: "other-wing", CoverURL: "https://hg.test/comic.png"}})
	a := &app{
		mode:           modeHongguo,
		hg:             h,
		posted:         make(chan func(), 16),
		newBiliService: func(bili.Config) bili.Service { return nil },
	}
	h.img = newImages(func(string) ([]byte, error) { return nil, errors.New("unexpected cover fetch") }, a.post)

	a.hgLoadDiscover("真人剧", false)
	a.switchMode(modeBili)
	close(release)
	(<-a.posted)()

	l := h.discoverList("真人剧")
	if a.mode != modeBili || !l.loaded || l.loading || len(l.items) != 1 || l.items[0].ID != returned.ID || l.cursor != "next" || !l.hasMore {
		t.Fatalf("mode=%v, Hongguo Discover=%+v, want Bilibili with the returned Hongguo page retained", a.mode, l)
	}
	if len(h.img.m) != 0 {
		t.Fatalf("late Hongguo Discover started %d cover loads in Bilibili", len(h.img.m))
	}
}
