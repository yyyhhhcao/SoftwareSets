package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
)

func TestOrbitLayoutNoOverlap(t *testing.T) {
	t.Parallel()
	sizes := [][2]float32{
		{960, 620},
		{1100, 760},
		{1280, 820},
		{1440, 900},
		{1680, 1050},
	}
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		rects := orbitLayout(w, h)
		if len(rects) != orbitRing {
			t.Fatalf("%gx%g: expected %d cards, got %d", w, h, orbitRing, len(rects))
		}
		hx, hy, hw, hh := orbitHubRect(w, h)
		hub := orbitCardRect{x: hx, y: hy, w: hw, h: hh}
		for i, r := range rects {
			if r.x < contentLeft || r.y < 56 || r.x+r.w > w-contentLeft || r.y+r.h > h-16 {
				t.Fatalf("%gx%g card %d out of bounds (must stay clear of the dock at rest): %+v", w, h, i, r)
			}
			if r.x < hub.x+hub.w && r.x+r.w > hub.x && r.y < hub.y+hub.h && r.y+r.h > hub.y {
				t.Fatalf("%gx%g card %d overlaps hub: card=%+v hub=%+v", w, h, i, r, hub)
			}
			for j := i + 1; j < len(rects); j++ {
				o := rects[j]
				if r.x < o.x+o.w && r.x+r.w > o.x && r.y < o.y+o.h && r.y+r.h > o.y {
					t.Fatalf("%gx%g card %d overlaps card %d: %+v vs %+v", w, h, i, j, r, o)
				}
			}
		}
	}
}

func TestOrbitHomeInteractions(t *testing.T) {
	t.Parallel()
	picks := &page{title: "精选", grid: true, done: true}
	for i := range 8 {
		picks.list = append(picks.list, &slot{
			v: dy.Video{
				ID:       fmt.Sprintf("v%d", i),
				Desc:     fmt.Sprintf("测试视频 %d 号作品", i),
				Author:   fmt.Sprintf("博主%d", i),
				Duration: time.Duration(90+i*30) * time.Second,
				Created:  time.Now().Add(-time.Duration(i+1) * time.Hour),
			},
			loading: true,
		})
	}
	home := &page{title: "引力场", grid: true}
	a := &app{
		home:  home,
		picks: picks,
		feed:  stub("推荐", 2),
		pages: []*page{home},
		orbit: orbitState{source: orbitPicks},
		hot:   []dy.Hot{{Word: "热搜第一", Value: 120000}},
	}
	tt := newTesterSized(a, 1280, 820)
	if !tt.HasText("测试视频 0 号作品") {
		t.Fatal("missing surrounding orbit video card")
	}

	// Hide surrounding cards -> pure search mode
	if err := tt.Click("收起周围画面"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.orbit.hidden || tt.HasText("测试视频 0 号作品") {
		t.Fatal("expected surrounding cards hidden")
	}
	if err := tt.Click("显示周围画面"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.orbit.hidden || !tt.HasText("测试视频 0 号作品") {
		t.Fatal("expected surrounding cards restored")
	}

	// Hot search popover opens on demand and closes on Escape
	if tt.HasText("热搜第一") {
		t.Fatal("hot search should stay hidden by default")
	}
	if err := tt.Click("热搜潜望"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.orbit.hotOpen || !tt.HasText("热搜第一") {
		t.Fatal("hot search popover did not open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.orbit.hotOpen {
		t.Fatal("Escape did not close hot search popover")
	}

	// Theme toggle switches cleanly between light and dark palettes
	if a.orbitIsDark() {
		t.Fatal("expected light default in headless test")
	}
	if err := tt.Click("切换深色主题"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.orbitIsDark() {
		t.Fatal("expected dark mode after toggle")
	}
	if err := tt.Click("切换浅色主题"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.orbitIsDark() {
		t.Fatal("expected light mode after second toggle")
	}

	// Clicking an orbiting card plays it, and Escape returns straight to Orbital Home
	if err := tt.Click("测试视频 0 号作品"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.pages) != 2 || !a.cur().plays() {
		t.Fatalf("after clicking orbit card: pages=%d plays=%v", len(a.pages), a.cur().plays())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(a.pages) != 1 || a.cur() != a.home {
		t.Fatalf("after Escape from orbit playback: pages=%d cur=%v", len(a.pages), a.cur().title)
	}
}

// A video played from 引力场 goes on into what its source fetches next, and
// what it fetched is the source's too, each page fetched once: 换一批 goes on
// after it rather than skipping it.
func TestOrbitPlayFetchesThroughSource(t *testing.T) {
	t.Parallel()
	calls := 0
	src := &page{title: "关注", grid: true, next: func() ([]dy.Video, error) {
		calls++
		return []dy.Video{{ID: fmt.Sprint("new", calls)}}, nil
	}}
	for i := range 3 {
		src.list = append(src.list, &slot{v: dy.Video{ID: fmt.Sprint("v", i)}, loading: true})
	}
	home := &page{title: "引力场", grid: true}
	a := &app{home: home, follow: src, signedIn: true, pages: []*page{home}, posted: make(chan func(), 64)}
	a.orbit.source = orbitFollow
	a.playFromOrbit(src, 2) // the end near: the next page is asked for
	for src.fetching || a.cur().fetching {
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("the next page never came")
		}
	}
	ids := func(p *page) (s []string) {
		for _, x := range p.list {
			s = append(s, x.v.ID)
		}
		return s
	}
	played := fmt.Sprint(ids(a.cur()))
	if !strings.HasPrefix(played, "[v0 v1 v2 new1") {
		t.Fatalf("played: %s", played)
	}
	if got := fmt.Sprint(ids(src)); got != played || calls != len(src.list)-3 {
		t.Fatalf("source: %s after %d fetches, played %s", got, calls, played)
	}
}

func TestOrbitPicksDefaultFirstAndInfiniteNonRepeating(t *testing.T) {
	t.Parallel()
	if orbitSources[0].id != orbitPicks || (orbitState{}).source != orbitPicks {
		t.Fatalf("orbitPicks must be first and default: sources=%+v default=%v", orbitSources, (orbitState{}).source)
	}

	// Sidebar 精选 already holds p1 and p2; orbit stream must never repeat them,
	// nor repeat duplicates returned across category tabs or infinite fallback.
	sidebarIDs := map[string]bool{"p1": true, "p2": true}
	tab1Done := false
	tab1 := func() ([]dy.Video, error) {
		if tab1Done {
			return nil, nil
		}
		tab1Done = true
		return []dy.Video{
			{ID: "p1"}, {ID: "a1"}, {ID: "a2"}, {ID: "a3"}, {ID: "a3"},
			{ID: "a4"}, {ID: "a5"}, {ID: "a6"}, {ID: "a7"}, {ID: "a8"},
		}, nil
	}
	tab2Calls := 0
	tab2 := func() ([]dy.Video, error) {
		tab2Calls++
		if tab2Calls == 1 {
			// Overlaps heavily with tab1 and sidebar 精选; only b1..b3 are new.
			return []dy.Video{{ID: "p2"}, {ID: "a1"}, {ID: "b1"}, {ID: "b2"}, {ID: "b3"}}, nil
		}
		return nil, nil
	}
	infSeq := 0
	infinite := func() ([]dy.Video, error) {
		batch := make([]dy.Video, 0, orbitRing+2)
		// Include an old duplicate on every pull to ensure dedup holds forever.
		batch = append(batch, dy.Video{ID: "a1"}, dy.Video{ID: "p1"})
		for range orbitRing {
			infSeq++
			batch = append(batch, dy.Video{ID: fmt.Sprintf("inf%d", infSeq)})
		}
		return batch, nil
	}

	pager := newOrbitStreamPager([]dy.Pager[dy.Video]{tab1, tab2}, infinite, func(id string) bool { return sidebarIDs[id] })
	seen := map[string]bool{}
	for round := range 12 {
		vs, err := pager()
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if len(vs) < orbitRing {
			t.Fatalf("round %d: got only %d videos, want >= %d", round, len(vs), orbitRing)
		}
		for _, v := range vs {
			if sidebarIDs[v.ID] {
				t.Fatalf("round %d leaked sidebar video %s", round, v.ID)
			}
			if seen[v.ID] {
				t.Fatalf("round %d repeated video %s", round, v.ID)
			}
			seen[v.ID] = true
		}
	}
}

func TestCycleOrbitWaitsForFreshBatchInsteadOfWrapping(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	seq := 0
	orbitPage := &page{
		title: "精选",
		grid:  true,
		next: func() ([]dy.Video, error) {
			<-gate
			out := make([]dy.Video, orbitRing)
			for i := range orbitRing {
				seq++
				out[i] = dy.Video{ID: fmt.Sprintf("fresh%d", seq)}
			}
			return out, nil
		},
	}
	for i := range orbitRing {
		orbitPage.list = append(orbitPage.list, &slot{v: dy.Video{ID: fmt.Sprintf("init%d", i)}})
	}
	home := &page{title: "引力场", grid: true}
	a := &app{
		home:       home,
		orbitPicks: orbitPage,
		pages:      []*page{home},
		orbit:      orbitState{source: orbitPicks},
		posted:     make(chan func(), 16),
	}

	// Clicking 换一批 when only 1 ring is loaded must NOT wrap back to 0; it waits for fresh videos.
	a.cycleOrbit()
	if a.orbit.offset != 0 || !a.orbit.pendingAdvance {
		t.Fatalf("expected pendingAdvance while fetching: offset=%d pending=%v", a.orbit.offset, a.orbit.pendingAdvance)
	}
	close(gate)
	// First batch finishes -> automatically advances offset to 8 (fresh1..fresh8) and prefetches next ring.
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fresh orbit batch")
	}
	if a.orbit.pendingAdvance || a.orbit.offset != orbitRing {
		t.Fatalf("did not advance to fresh ring: offset=%d pending=%v len=%d", a.orbit.offset, a.orbit.pendingAdvance, len(orbitPage.list))
	}
	if got := orbitPage.list[a.orbit.offset].v.ID; got != "fresh1" {
		t.Fatalf("new ring starts at %s, want fresh1", got)
	}
}

func newOrbitScrollTestApp(n int) (*app, *ui.Tester) {
	picks := &page{title: "精选", grid: true, done: true}
	for i := range n {
		picks.list = append(picks.list, &slot{
			v: dy.Video{
				ID:     fmt.Sprintf("v%d", i),
				Desc:   fmt.Sprintf("环视频 %d 号", i),
				Author: fmt.Sprintf("作者%d", i),
			},
			loading: true,
		})
	}
	home := &page{title: "引力场", grid: true}
	a := &app{
		home:  home,
		picks: picks,
		pages: []*page{home},
		orbit: orbitState{source: orbitPicks},
	}
	tt := newTesterSized(a, 1280, 820)
	tt.Frame()
	return a, tt
}

func TestOrbitWheelCyclesAndRespectsCooldown(t *testing.T) {
	t.Parallel()
	a, tt := newOrbitScrollTestApp(24)
	if !tt.HasText("环视频 0 号") || tt.HasText("环视频 8 号") {
		t.Fatalf("expected ring 0 visible initially")
	}

	// Wheel down advances from ring 0 to ring 1.
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != orbitRing || !tt.HasText("环视频 8 号") {
		t.Fatalf("wheel down did not advance to ring 1: offset=%d has8=%v", a.orbit.offset, tt.HasText("环视频 8 号"))
	}

	// Rapid wheel notches inside the 400ms cooldown only advance once.
	tt.Advance(100 * time.Millisecond)
	tt.Wheel(400, 300, 0, 40)
	tt.Advance(100 * time.Millisecond)
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != orbitRing || tt.HasText("环视频 16 号") {
		t.Fatalf("rapid notches inside cooldown should not advance: offset=%d has16=%v", a.orbit.offset, tt.HasText("环视频 16 号"))
	}

	// After cooldown elapses, next wheel notch advances to ring 2.
	tt.Advance(450 * time.Millisecond)
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != 2*orbitRing || !tt.HasText("环视频 16 号") {
		t.Fatalf("wheel down after cooldown did not advance to ring 2: offset=%d has16=%v", a.orbit.offset, tt.HasText("环视频 16 号"))
	}
}

func TestOrbitWheelUpReturnsAndZeroDoesNotBurnCooldown(t *testing.T) {
	t.Parallel()
	a, tt := newOrbitScrollTestApp(24)

	// Advance to ring 1 first.
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != orbitRing {
		t.Fatalf("expected offset %d, got %d", orbitRing, a.orbit.offset)
	}

	// Wait past cooldown, then wheel up to return to ring 0.
	tt.Advance(450 * time.Millisecond)
	tt.Wheel(400, 300, 0, -40)
	tt.Frame()
	if a.orbit.offset != 0 || !tt.HasText("环视频 0 号") {
		t.Fatalf("wheel up did not return to ring 0: offset=%d has0=%v", a.orbit.offset, tt.HasText("环视频 0 号"))
	}

	// Wait past cooldown, wheel up at ring 0 -> stays at ring 0 and must not burn cooldown.
	tt.Advance(450 * time.Millisecond)
	tt.Wheel(400, 300, 0, -40)
	tt.Frame()
	if a.orbit.offset != 0 {
		t.Fatalf("wheel up at ring 0 moved offset to %d", a.orbit.offset)
	}

	// Immediate wheel down right after must advance immediately.
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != orbitRing || !tt.HasText("环视频 8 号") {
		t.Fatalf("wheel up at ring 0 burned cooldown: offset=%d has8=%v", a.orbit.offset, tt.HasText("环视频 8 号"))
	}
}

func TestOrbitTrackpadSwipeAdvancesOncePerSwipe(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping slow playback/wall-clock test in short mode")
	}
	a, tt := newOrbitScrollTestApp(24)
	swipe := func() {
		for range 40 {
			tt.Scroll(400, 300, 0, 6)
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
	}

	swipe()
	if a.orbit.offset != orbitRing || !tt.HasText("环视频 8 号") || tt.HasText("环视频 16 号") {
		t.Fatalf("first swipe should advance one ring: offset=%d has8=%v has16=%v", a.orbit.offset, tt.HasText("环视频 8 号"), tt.HasText("环视频 16 号"))
	}

	// Pause 300ms (>= 200ms swipe gap; total since commit is > 400ms cooldown).
	tt.Advance(300 * time.Millisecond)
	swipe()
	if a.orbit.offset != 2*orbitRing || !tt.HasText("环视频 16 号") {
		t.Fatalf("second swipe should advance one more ring: offset=%d has16=%v", a.orbit.offset, tt.HasText("环视频 16 号"))
	}
}

func TestOrbitScrollIgnoredWhenHiddenOrOverSidePanel(t *testing.T) {
	t.Parallel()
	a, tt := newOrbitScrollTestApp(24)

	// Hidden pure-search mode ignores canvas scrolling.
	a.orbit.hidden = true
	tt.Frame()
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != 0 {
		t.Fatalf("scroll should be ignored when orbit cards are hidden: offset=%d", a.orbit.offset)
	}

	// Restore cards and open notification side panel on the right.
	a.orbit.hidden = false
	var items []dy.Notice
	for i := range 20 {
		items = append(items, dy.Notice{
			User:   dy.User{ID: fmt.Sprintf("u%d", i), Name: fmt.Sprintf("通知用户%d", i)},
			Action: "赞了你的作品",
			Text:   fmt.Sprintf("通知内容 %d", i),
			Time:   time.Now().Add(-time.Duration(i+1) * time.Minute),
		})
	}
	a.notes = &notes{items: items, done: true}
	tt.Frame()
	if !tt.HasText("通知用户0") {
		t.Fatal("notification side panel did not render")
	}

	// Scroll over the side panel (top=60..802, right=18, width=360 -> x in 902..1262).
	tt.Wheel(1080, 400, 0, 120)
	tt.Frame()
	if a.orbit.offset != 0 || tt.HasText("环视频 8 号") {
		t.Fatalf("scrolling over side panel cycled background orbit: offset=%d has8=%v", a.orbit.offset, tt.HasText("环视频 8 号"))
	}

	// Scrolling over the open canvas still cycles the orbit.
	tt.Wheel(400, 300, 0, 40)
	tt.Frame()
	if a.orbit.offset != orbitRing || !tt.HasText("环视频 8 号") {
		t.Fatalf("scrolling on orbit canvas with side panel open did not cycle: offset=%d has8=%v", a.orbit.offset, tt.HasText("环视频 8 号"))
	}
}

// #25: MyTikTok has the account card too, with the account's @handle and
// only the lists TikTok keeps.
func TestTikTokAccountCard(t *testing.T) {
	t.Parallel()
	feed := &page{title: "For You", done: true}
	a := withRoots(&app{pages: []*page{feed}, signedIn: true, me: dy.User{ID: "MS4w_me", Name: "Me", Handle: "ikun", Following: 5}})
	a.mode, a.ttFeed = modeTikTok, feed
	a.mine = map[string]*page{"作品": {title: "作品"}, "喜欢": {title: "喜欢"}, "收藏": {title: "收藏"}}
	tt := newTester(a)
	pic, ok := tt.Find("Me")
	if !ok {
		t.Fatal("no account picture in the top bar")
	}
	tt.Move(pic.X+pic.W/2, pic.Y+pic.H/2)
	tt.Frame()
	if !tt.HasText("@ikun") || tt.HasText("抖音号 ikun") {
		t.Fatalf("the card should name the account by its @handle: %q", tt.Texts())
	}
	if !tt.HasText("我的收藏") || !tt.HasText("我的作品") || tt.HasText("观看历史") || tt.HasText("稍后再看") {
		t.Fatalf("the card should list only TikTok's lists: %q", tt.Texts())
	}
}

// #25: 关注 and 粉丝 on the account card, and on 我的's own header, open
// the lists, each fetched as its tab first shows and a page more as it
// scrolls to its end. An account in them is a press away from its videos,
// and its button follows or unfollows it.
func TestRelationsDialog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var following, followers atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/passport/web/account/info/":
			_, _ = w.Write([]byte(`{"message":"success","data":{"user_id_str":"1","sec_user_id":"MS4w_me","username":"ikun","screen_name":"Me"}}`))
		case r.URL.Path == "/api/user/detail/":
			_, _ = w.Write([]byte(`{"statusCode":0,"userInfo":{"user":{"id":"1","uniqueId":"ikun","nickname":"Me","secUid":"MS4w_me"}}}`))
		case r.URL.Path == "/api/user/list/" && q.Get("scene") == "21":
			following.Add(1)
			_, _ = w.Write([]byte(`{"statusCode":0,"hasMore":false,"userList":[{"user":{"id":"8","uniqueId":"dave","nickname":"Dave","secUid":"MS4w_dave","relation":1}}]}`))
		case r.URL.Path == "/api/user/list/" && q.Get("scene") == "67" && q.Get("minCursor") == "0":
			followers.Add(1)
			var us []string
			for i := range 15 {
				us = append(us, fmt.Sprintf(`{"user":{"id":"%d","uniqueId":"f%d","nickname":"Fan%d","secUid":"MS4w_f%d","signature":"hello"}}`, 100+i, i, i, i))
			}
			fmt.Fprintf(w, `{"statusCode":0,"hasMore":true,"maxCursor":2,"minCursor":1,"userList":[%s]}`, strings.Join(us, ","))
		case r.URL.Path == "/api/user/list/" && q.Get("scene") == "67":
			followers.Add(1)
			_, _ = w.Write([]byte(`{"statusCode":0,"hasMore":false,"maxCursor":2,"minCursor":1,"userList":[{"user":{"id":"7","uniqueId":"carol","nickname":"Carol","secUid":"MS4w_carol"}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	c.SetBaseURLForTest(srv.URL)

	feed := &page{title: "For You", done: true}
	a := withRoots(&app{pages: []*page{feed}, signedIn: true, posted: make(chan func(), 64), me: dy.User{ID: "MS4w_me", Name: "Me", Handle: "ikun", Following: 1, Followers: 16}})
	a.tt, a.mode, a.ttFeed = c, modeTikTok, feed
	a.mine = map[string]*page{"作品": {title: "作品", grid: true, done: true}, "喜欢": {title: "喜欢"}, "收藏": {title: "收藏"}}
	var opened string
	a.openAuthorFn = func(_ *page, name, id string) { opened = name + "|" + id }
	var sent []string
	a.setFollowed = func(uid, sec string, on bool) (int, error) {
		sent = append(sent, fmt.Sprintf("%s:%v", sec, on))
		return 0, nil
	}
	tt := newTester(a)
	pump := func(done func() bool) {
		t.Helper()
		drain(t, a, func() bool { tt.Frame(); return done() })
	}

	// From the card: 粉丝, its first page alone.
	pic, _ := tt.Find("Me")
	tt.Move(pic.X+pic.W/2, pic.Y+pic.H/2)
	tt.Frame()
	if err := tt.Click("查看粉丝"); err != nil {
		t.Fatal(err)
	}
	pump(func() bool { return tt.HasText("Fan0") })
	time.Sleep(50 * time.Millisecond) // a second page, wrongly asked for, would be here
	for len(a.posted) > 0 {
		(<-a.posted)()
	}
	tt.Advance(time.Second)
	tt.Frame()
	if !a.relations.open || tt.HasText("@ikun") || followers.Load() != 1 || following.Load() != 0 {
		t.Fatalf("open=%v cardShown=%v followers=%d following=%d", a.relations.open, tt.HasText("@ikun"), followers.Load(), following.Load())
	}

	// Scrolled to its end: the next page.
	box, _ := tt.Find("Fan0")
	tt.Scroll(box.X, box.Y+100, 0, 600)
	pump(func() bool { return tt.HasText("Carol") })

	// 关注: fetched as its tab shows; each account's button unfollows it.
	if err := tt.Click("关注列表"); err != nil {
		t.Fatal(err)
	}
	pump(func() bool { return tt.HasText("Dave") })
	time.Sleep(50 * time.Millisecond)
	for len(a.posted) > 0 {
		(<-a.posted)()
	}
	tt.Frame()
	if following.Load() != 1 || tt.HasText("载入中…") {
		t.Fatalf("关注 fetched %d times: its end should be known without asking again", following.Load())
	}
	if err := tt.Click("取消关注"); err != nil {
		t.Fatal(err)
	}
	pump(func() bool { return !a.followBusy["MS4w_dave"] }) // set by the press, cleared once sent
	if len(sent) != 1 || sent[0] != "MS4w_dave:false" {
		t.Fatalf("follow sent %v", sent)
	}

	// An account pressed: its videos, the dialog gone.
	if err := tt.Click("Dave"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if opened != "Dave|MS4w_dave" || a.relations.open {
		t.Fatalf("opened %q, dialog open %v", opened, a.relations.open)
	}

	// 我的's own header opens it too.
	a.pages = []*page{a.mine["作品"]}
	a.mineTab = "作品"
	tt.Move(10, 700)
	tt.Frame()
	if err := tt.Click("查看关注"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.relations.open || a.relations.tab != relFollowing {
		t.Fatalf("我的's 关注 did not open its list: %+v", a.relations)
	}
}

// On Douyin the card's 粉丝 lists the account's followers too, past the
// empty first page Douyin answers.
func TestDouyinFollowersFromCard(t *testing.T) {
	t.Parallel()
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/aweme/v1/web/user/follower/list/":
			fmt.Fprint(w, `{"status_code":0}`)
		case r.URL.Query().Get("max_time") == "0":
			fmt.Fprint(w, `{"status_code":0,"followers":[],"has_more":true,"min_time":1796202000}`)
		default:
			fmt.Fprint(w, `{"status_code":0,"followers":[{"sec_uid":"MS4w_a","nickname":"甲","signature":"签名"}],"has_more":false,"min_time":1761052763}`)
		}
	})
	feed := &page{title: "推荐", done: true}
	a := withRoots(&app{c: c, pages: []*page{feed}, signedIn: true, posted: make(chan func(), 64), me: dy.User{ID: "MS4w_me", Name: "我", Followers: 1}})
	a.mine = map[string]*page{"作品": {title: "作品"}}
	tt := newTester(a)
	pic, _ := tt.Find("我")
	tt.Move(pic.X+pic.W/2, pic.Y+pic.H/2)
	tt.Frame()
	if err := tt.Click("查看粉丝"); err != nil {
		t.Fatal(err)
	}
	drain(t, a, func() bool { tt.Frame(); return tt.HasText("甲") && tt.HasText("签名") })
	for _, u := range asked() {
		if u.Path == "/aweme/v1/web/user/follower/list/" && u.Query().Get("sec_user_id") != "MS4w_me" {
			t.Fatalf("asked for %s", u)
		}
	}
}
