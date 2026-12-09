package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"douyin/internal/hg"
)

// #199: 紧凑排列 beside the theme button fits many more 红果 dramas on a
// screen and is remembered; a card's 播放第 1 集 opens the player straight
// from the grid, with no 详情 page between.
func TestHGDenseGridAndQuickPlay(t *testing.T) {
	t.Parallel()
	items := make([]hg.Series, 40)
	for i := range items {
		items[i] = hg.Series{ID: fmt.Sprintf("s%02d", i), Title: fmt.Sprintf("剧目%02d", i), EpisodeCount: 60}
	}
	svc := &stubHGService{
		discoverFn: func(context.Context, string, string) (hg.Page[hg.Series], error) {
			return hg.Page[hg.Series]{Items: items}, nil
		},
		episodesFn: func(context.Context, string) ([]hg.Episode, error) {
			return []hg.Episode{{ID: "ep1", Index: 1}, {ID: "ep2", Index: 2}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	a.hgSelectRoot(hgRootDiscover)
	tt.Frame()
	waitUntil(t, a, tt, "discover loaded", func() bool { return a.hg != nil && a.hg.discoverList("推荐").loaded })
	tt.Frame()

	onScreen := func() int {
		n := 0
		for _, s := range items {
			if r, ok := tt.Find(s.Title); ok && r.W > 0 && r.Y > 0 && r.Y+r.H <= 760 {
				n++
			}
		}
		return n
	}
	standard := onScreen()
	shot(t, tt, "hg-standard.png")
	if err := tt.Click("紧凑排列"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	dense := onScreen()
	shot(t, tt, "hg-dense.png")
	t.Logf("dramas fully on screen: standard %d, dense %d", standard, dense)
	if !a.hgDenseGrid || dense < standard*2 {
		t.Fatalf("紧凑排列 shows %d dramas, standard %d", dense, standard)
	}
	flushTestSettings(t, a)
	var s settings
	if b, err := os.ReadFile(a.settingsFile); err != nil || json.Unmarshal(b, &s) != nil || !s.HGDenseGrid {
		t.Fatalf("紧凑排列 not saved: %v %+v", err, s.HGDenseGrid)
	}

	r, _ := tt.Find("剧目00")
	tt.Move(r.X+r.W/2, r.Y+r.H/3) // the card, by its title
	tt.Frame()
	shot(t, tt, "hg-quick-play.png")
	if err := tt.Click("播放第 1 集"); err != nil {
		t.Fatalf("no 播放第 1 集 on the hovered card: %v", err)
	}
	tt.Frame()
	waitUntil(t, a, tt, "episodes listed", func() bool { return a.hg.player != nil && a.hg.player.listLoaded })
	if len(a.hg.stack) != 1 || a.hg.top().kind != hgPagePlayer || a.hg.top().seriesID != "s00" {
		t.Fatalf("播放第 1 集 left the stack %d deep, top %+v", len(a.hg.stack), a.hg.top())
	}
	if a.hg.player.epIdx != 0 {
		t.Fatalf("playing episode index %d, want the first", a.hg.player.epIdx)
	}
}
