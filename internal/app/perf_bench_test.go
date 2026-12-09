package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"runtime"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

func makeJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80})
	return buf.Bytes()
}

func makePerfComments(n, repliesPer int) *sheet {
	sh := &sheet{
		total:   n * 10,
		done:    true,
		v:       dy.Video{ID: "v1", Author: "作者", Comments: n * 10},
		threads: map[string]*thread{},
	}
	now := time.Now().Add(-30 * time.Minute)
	for i := range n {
		cid := fmt.Sprintf("c%d", i)
		cm := dy.Comment{
			ID:      cid,
			Author:  fmt.Sprintf("用户%d", i),
			Avatar:  fmt.Sprintf("avatar:%d", i),
			Text:    fmt.Sprintf("这是一条测试评论 %d [微笑] 说得太好了 [捂脸] 哈哈哈哈", i),
			Place:   "广东",
			Likes:   100 + i,
			Replies: repliesPer,
			Time:    now.Add(-time.Duration(i) * time.Minute),
		}
		sh.items = append(sh.items, cm)
		if repliesPer > 0 && i < 10 {
			th := &thread{video: "v1", cid: cid, open: true, done: true}
			for j := range repliesPer {
				th.items = append(th.items, dy.Comment{
					ID:      fmt.Sprintf("r%d-%d", i, j),
					Author:  fmt.Sprintf("回复者%d", j),
					ReplyTo: cm.Author,
					Avatar:  fmt.Sprintf("ravatar:%d:%d", i, j),
					Text:    fmt.Sprintf("回复一下 %d [笑哭] 确实如此", j),
					Place:   "北京",
					Likes:   j,
					Time:    now.Add(-time.Duration(j) * time.Second),
				})
			}
			sh.threads[cid] = th
		}
	}
	return sh
}

func makePerfDanmaku(n int) []dy.Danmaku {
	out := make([]dy.Danmaku, n)
	for i := range n {
		out[i] = dy.Danmaku{
			At:   time.Duration(i*150) * time.Millisecond,
			Text: fmt.Sprintf("弹幕 %d [捂脸] 哈哈", i),
		}
	}
	return out
}

func BenchmarkViewFrames(b *testing.B) {
	avatarJPEG := makeJPEG(100, 100)
	coverJPEG := makeJPEG(1280, 720)
	emojiJPEG := makeJPEG(48, 48)
	emojiMap := map[string]string{"[微笑]": "emoji:smile", "[捂脸]": "emoji:facepalm", "[笑哭]": "emoji:cry"}

	setupImages := func(a *app) {
		done := make(chan func(), 4096)
		a.img = newImages(func(u string) ([]byte, error) {
			switch {
			case len(u) >= 6 && u[:6] == "cover:":
				return coverJPEG, nil
			case len(u) >= 6 && u[:6] == "emoji:":
				return emojiJPEG, nil
			default:
				return avatarJPEG, nil
			}
		}, func(fn func()) { done <- fn })
		a.emoji = emojiMap
	}

	b.Run("StagePlain", func(b *testing.B) {
		p := stub("推荐", 1)
		p.list[0].v = dy.Video{ID: "v1", Author: "作者", Desc: "测试视频", Duration: time.Minute, Likes: 100, Comments: 200}
		a := withRoots(&app{pages: []*page{p}, dmOff: true})
		setupImages(a)
		tt := newTester(a)
		tt.Frame()
		b.ResetTimer()
		b.ReportAllocs()
		for range b.N {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	})

	benchDanmaku := func(b *testing.B, comments int, rebuild bool) {
		p := stub("推荐", 1)
		s := p.list[0]
		s.v = dy.Video{ID: "v1", Author: "作者", Desc: "测试视频", Duration: time.Minute, Likes: 100, Comments: comments * 10}
		s.vp = &fakeHGVideoPlayer{playing: !rebuild, dur: s.v.Duration}
		s.danmaku = makePerfDanmaku(40)
		s.resume = 4500 * time.Millisecond
		if comments > 0 {
			s.comments = makePerfComments(comments, 5)
		}
		a := withRoots(&app{pages: []*page{p}, sheet: s.comments, paused: rebuild})
		setupImages(a)
		start := time.Unix(1700000000, 0)
		a.now = func() time.Time { return start }
		builds := 0
		tt := ui.NewTesterWith(func(c *ui.Context) {
			builds++
			a.view(c)
		}, 1100, 760, ui.TesterOptions{Now: start})
		a.now = tt.Now
		const refresh = time.Second / 60
		// Warm the sprites through the entire sample window before timing.
		step := func(i int) {
			s.resume = 4500*time.Millisecond + time.Duration(i%30)*refresh
			if rebuild {
				// Give each rebuild its own paint timestamp without firing refresh timers.
				tt.Advance(time.Nanosecond)
				tt.Frame()
			} else {
				tt.Advance(refresh)
			}
		}
		warmFrames := 32
		if !rebuild {
			// Let the stage controls auto-hide and finish their 200 ms fade.
			warmFrames = 1 + int((controlsHideAfter+250*time.Millisecond)/refresh)
		}
		for i := range warmFrames {
			step(i)
		}
		before := builds
		sprites := a.dmSprites.seq
		b.ResetTimer()
		b.ReportAllocs()
		for i := range b.N {
			step(i)
		}
		b.StopTimer()
		buildsPerOp := float64(builds-before) / float64(b.N)
		spritesPerOp := float64(a.dmSprites.seq-sprites) / float64(b.N)
		if spritesPerOp < 25 || spritesPerOp > 40 || rebuild && buildsPerOp != 1 || !rebuild && builds-before > 1+b.N/30 {
			b.Fatalf("unexpected workload: %.2f view builds/op, %.2f sprite draws/op", buildsPerOp, spritesPerOp)
		}
		b.ReportMetric(buildsPerOp, "view-builds/op")
		b.ReportMetric(spritesPerOp, "sprite-draws/op")
	}
	b.Run("StageDanmaku30", func(b *testing.B) { benchDanmaku(b, 0, false) })
	b.Run("StageDanmaku30_Comments60", func(b *testing.B) { benchDanmaku(b, 60, false) })
	b.Run("StageDanmaku30_Comments60_Rebuild", func(b *testing.B) { benchDanmaku(b, 60, true) })

	b.Run("StageComments200", func(b *testing.B) {
		p := stub("推荐", 1)
		p.list[0].v = dy.Video{ID: "v1", Author: "作者", Desc: "测试视频", Duration: time.Minute, Likes: 100, Comments: 2000}
		sh := makePerfComments(200, 10)
		p.list[0].comments = sh
		a := withRoots(&app{pages: []*page{p}, sheet: sh, dmOff: true})
		setupImages(a)
		tt := newTester(a)
		tt.Frame()
		b.ResetTimer()
		b.ReportAllocs()
		for range b.N {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	})

	b.Run("Grid120", func(b *testing.B) {
		p := &page{title: "精选", grid: true, done: true}
		for i := range 120 {
			p.list = append(p.list, &slot{v: dy.Video{
				ID:       fmt.Sprintf("g%d", i),
				Author:   fmt.Sprintf("作者%d", i),
				Desc:     fmt.Sprintf("精选视频标题 %d 测试内容长度", i),
				Cover:    fmt.Sprintf("cover:%d", i),
				Likes:    i * 10,
				Duration: time.Minute,
			}})
		}
		a := &app{pages: []*page{p}, picks: p, feed: stub("推荐", 1)}
		setupImages(a)
		tt := newTester(a)
		tt.Frame()
		b.ResetTimer()
		b.ReportAllocs()
		for range b.N {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	})
}

func TestImageRetentionInGridAndComments(t *testing.T) {
	t.Parallel()
	coverJPEG := makeJPEG(1280, 720)
	avatarJPEG := makeJPEG(100, 100)
	done := make(chan func(), 4096)
	p := &page{title: "精选", grid: true, done: true}
	for i := range 120 {
		p.list = append(p.list, &slot{v: dy.Video{
			ID:       fmt.Sprintf("g%d", i),
			Author:   fmt.Sprintf("作者%d", i),
			Desc:     fmt.Sprintf("精选视频 %d", i),
			Cover:    fmt.Sprintf("cover:%d", i),
			Duration: time.Minute,
		}})
	}
	a := &app{pages: []*page{p}, picks: p, feed: stub("推荐", 1)}
	a.img = newImages(func(u string) ([]byte, error) {
		if len(u) >= 6 && u[:6] == "cover:" {
			return coverJPEG, nil
		}
		return avatarJPEG, nil
	}, func(fn func()) { done <- fn })
	tt := newTester(a)
	for range 30 {
		tt.Frame()
		for {
			select {
			case fn := <-done:
				fn()
			default:
				goto drained
			}
		}
	drained:
		time.Sleep(5 * time.Millisecond)
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("Grid120 retained: pictures=%d tracked_bytes=%.1f MiB heap=%.1f MiB",
		len(a.img.m), float64(a.img.bytes)/(1<<20), float64(ms.HeapAlloc)/(1<<20))
	if len(a.img.m) > keepPictures {
		t.Fatalf("grid retained %d pictures, exceeds keepPictures=%d", len(a.img.m), keepPictures)
	}
	if a.img.bytes > pictureBudget {
		t.Fatalf("grid retained %.1f MiB pixels, exceeds budget %.1f MiB", float64(a.img.bytes)/(1<<20), float64(pictureBudget)/(1<<20))
	}
}
