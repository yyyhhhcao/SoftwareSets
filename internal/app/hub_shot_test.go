package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/hub"

	"github.com/egoist/mygo/ui"
)

// TestHubShot renders the 历史 and 全部来源 panels to PNGs for a look by eye,
// with upright and wide covers drawn here. It runs only with DY_HUB_SHOT=dir.
func TestHubShot(t *testing.T) {
	dir := os.Getenv("DY_HUB_SHOT")
	if dir == "" {
		t.Skip("no DY_HUB_SHOT")
	}
	a := newHubApp(t)
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	seed := []hub.Item{
		{Source: hub.Douyin, ID: "d1", Title: "猫猫大战扫地机器人，全程高能", Author: "喵星日常", Cover: "tall:#e07a5f", Duration: 45 * time.Second, Progress: 20 * time.Second, WatchedAt: ago(2 * time.Minute)},
		{Source: hub.Hongguo, ID: "h1", Title: "总裁的替嫁新娘", Cover: "poster:#9b5de5", Episode: 12, Duration: 6 * time.Minute, Progress: 2 * time.Minute, WatchedAt: ago(10 * time.Minute)},
		{Source: hub.Bili, ID: "BV1xx", Title: "【4K】这可能是今年最好的动画短片，看完久久不能平静", Author: "动画研究所", Cover: "wide:#3d5a80", Duration: 12 * time.Minute, Progress: 3 * time.Minute, WatchedAt: ago(40 * time.Minute)},
		{Source: hub.Bili, ID: "ss4321", Ref: 99, Title: "葬送的芙莉莲", Episode: 5, Cover: "wide:#2a9d8f", Duration: 24 * time.Minute, Progress: 24 * time.Minute, WatchedAt: ago(70 * time.Minute)},
		{Source: hub.YouTube, ID: "yt1", Title: "How CPUs work, explained simply", Author: "Tech Explained", Cover: "wide:#264653", Duration: 18 * time.Minute, Progress: 7 * time.Minute, WatchedAt: ago(26 * time.Hour)},
		{Source: hub.TikTok, ID: "t1", Title: "POV: your cat judges you", Author: "catmemes", Cover: "tall:#f4a261", Duration: 22 * time.Second, Progress: 5 * time.Second, WatchedAt: ago(27 * time.Hour)},
		{Source: hub.Hongguo, ID: "h2", Title: "漫剧 · 我在末世开超市", Cover: "poster:#e76f51", Episode: 3, WatchedAt: ago(5 * 24 * time.Hour)},
	}
	for _, it := range seed {
		a.hub.Record(it)
	}
	pics := make(chan func(), 64)
	img := newImages(fakeCover, func(fn func()) { pics <- fn })
	a.img = img

	tt := newTester(a)
	tt.SetSize(1280, 820)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	drainPost(t, a)
	// What 观看历史 on the server adds, with no time: after the timed ones.
	a.hubUI.items = hub.Merge(a.hubUI.items, []hub.Item{
		{Source: hub.Douyin, ID: "srv1", Title: "账号里更早看过的一条抖音", Author: "旅行日记", Cover: "tall:#457b9d", Duration: 61 * time.Second},
		{Source: hub.YouTube, ID: "srv2", Title: "Lo-fi beats to study to", Author: "Lofi Girl", Cover: "wide:#6d597a", Live: true},
	})
	a.hubUI.itemsRev++
	for _, h := range []*images{a.hubImages(hub.Hongguo), a.hubImages(hub.Bili), a.hubImages(hub.YouTube)} {
		*h = *newImages(fakeCover, func(fn func()) { pics <- fn })
	}
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-history.png"))
	tt.SetSize(900, 700) // too narrow for two columns: one
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-history-narrow.png"))
	tt.SetSize(1280, 820)
	if err := tt.Click("抖音"); err != nil {
		t.Fatal(err)
	}
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-history-douyin.png"))
	if err := tt.Click("清空观看历史"); err != nil { // the confirmation, wide and narrow
		t.Fatal(err)
	}
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-history-clear.png"))
	tt.SetSize(900, 700)
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-history-clear-narrow.png"))
	tt.SetSize(1280, 820)
	a.hubUI.filter, a.hubUI.clearAsk = "", false

	// The cross-source search, as it shows while B站 still answers and
	// YouTube has failed.
	a.hubUI.mode, a.hubUI.query = hubPanelSearch, "猫"
	a.hubUI.pending = map[hub.Source]bool{hub.Bili: true}
	a.hubUI.sections = []hub.Section{
		{Source: hub.Douyin, Items: []hub.Item{
			{Source: hub.Douyin, ID: "s1", Title: "猫咪的一百种睡姿", Author: "喵星日常", Cover: "tall:#ef476f", Duration: 30 * time.Second},
			{Source: hub.Douyin, ID: "s2", Title: "猫 vs 黄瓜，经典名场面", Author: "沙雕日常", Cover: "tall:#ffd166", Duration: 18 * time.Second},
		}},
		{Source: hub.Hongguo, Items: []hub.Item{
			{Source: hub.Hongguo, ID: "s3", Title: "小猫娘", Author: "张三 李四", Cover: "poster:#06d6a0"},
		}},
		{Source: hub.TikTok},
		{Source: hub.Bili},
		{Source: hub.YouTube, Err: "请求超时"},
	}
	settle(tt, pics)
	shoot(t, tt, filepath.Join(dir, "hub-search.png"))
}

// settle draws until the covers asked for have loaded.
func settle(tt *ui.Tester, pics chan func()) {
	for i := 0; i < 12; i++ {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
		deadline := time.After(150 * time.Millisecond)
	drain:
		for {
			select {
			case fn := <-pics:
				fn()
			case <-deadline:
				break drain
			}
		}
	}
	tt.Frame()
}

func shoot(t *testing.T, tt *ui.Tester, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	fmt.Println("wrote", path)
}

// fakeCover draws "shape:#rrggbb": an upright (tall 9:16, poster 3:4) or wide
// cover striped so a crop shows.
func fakeCover(u string) ([]byte, error) {
	shape, hex, _ := strings.Cut(u, ":")
	w, h := 640, 360
	switch shape {
	case "tall":
		w, h = 360, 640
	case "poster":
		w, h = 360, 480
	}
	var r, g, b uint8
	fmt.Sscanf(strings.TrimPrefix(hex, "#"), "%02x%02x%02x", &r, &g, &b)
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			k := 0.55 + 0.45*float64(y)/float64(h)
			if (x/40+y/40)%2 == 0 {
				k *= 0.85
			}
			m.Set(x, y, color.RGBA{uint8(float64(r) * k), uint8(float64(g) * k), uint8(float64(b) * k), 255})
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, m)
	return buf.Bytes(), err
}
