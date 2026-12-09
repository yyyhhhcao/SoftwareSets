package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"

	"github.com/egoist/mygo/ui"
)

func TestFollowFromVideoRailAndProfileHeaderSyncsState(t *testing.T) {
	t.Parallel()
	type call struct {
		uid, secUID string
		on          bool
	}
	var calls []call
	var failNext bool

	p := stub("推荐", 1)
	p.list[0].v = dy.Video{
		ID:        "v1",
		Author:    "博主甲",
		AuthorID:  "sec-author",
		AuthorUID: "uid-author",
	}
	ready(t, p.list[0])

	var a *app
	a = withRoots(&app{
		pages:    []*page{p},
		signedIn: true,
		me:       dy.User{ID: "sec-me", Name: "我自己", Following: 10},
		posted:   make(chan func(), 16),
		setFollowed: func(uid, secUID string, on bool) (int, error) {
			calls = append(calls, call{uid, secUID, on})
			if failNext {
				failNext = false
				return 0, errors.New("网络异常")
			}
			if on {
				return 2, nil // 互相关注
			}
			return 0, nil
		},
		openAuthorFn: func(_ *page, name, id string) {
			u := dy.User{ID: id, UID: "uid-author", Name: name, Followers: 100}
			a.open(&page{title: "@" + name, authorID: id, user: &u, grid: true, done: true})
		},
	})
	pump := func() {
		t.Helper()
		select {
		case fn := <-a.posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for follow result")
		}
	}

	tt := newTester(a)
	a.now = tt.Now
	tt.Frame()
	if err := tt.Click("关注作者"); err != nil {
		t.Fatalf("click rail follow: %v", err)
	}
	tt.Advance(time.Second)
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); ok {
		t.Fatal("rail confirmed the follow before Douyin replied")
	}
	pump()
	tt.Frame()
	if len(calls) != 1 || calls[0] != (call{"uid-author", "sec-author", true}) {
		t.Fatalf("unexpected follow call: %+v", calls)
	}
	if a.followStatus("sec-author", 0) != 2 || a.me.Following != 11 {
		t.Fatalf("follow status=%d following=%d", a.followStatus("sec-author", 0), a.me.Following)
	}
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); !ok {
		t.Fatalf("rail did not confirm the successful follow: %q", tt.Texts())
	}
	tt.Move(500, 300)
	tt.Advance(700 * time.Millisecond)
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); !ok {
		t.Fatal("follow confirmation disappeared too soon to read")
	}
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); ok {
		t.Fatal("follow confirmation stayed under the avatar")
	}
	// Followed, the avatar keeps no badge, hovered either, that a press
	// meant for it could hit and unfollow (#282).
	avatar, ok := tt.Find("TA的作品")
	if !ok {
		t.Fatal("missing the author's avatar")
	}
	tt.Move(avatar.X+avatar.W/2, avatar.Y+avatar.H/2)
	tt.Frame()
	if _, ok := tt.Find("取消关注作者"); ok {
		t.Fatal("hovering over a followed author's avatar offered unfollow")
	}
	if _, ok := tt.Find("关注作者"); ok {
		t.Fatal("a followed author's avatar kept its follow badge")
	}

	// Open the author's profile and verify it immediately reflects 互相关注.
	if err := tt.Click("@博主甲"); err != nil {
		t.Fatalf("open author profile: %v", err)
	}
	tt.Frame()
	if !tt.HasText("互相关注") {
		t.Fatalf("profile header missing synced follow status: %q", tt.Texts())
	}

	// Failed unfollow reverts to 互相关注 and keeps follower count intact.
	failNext = true
	if err := tt.Click("取消关注"); err != nil {
		t.Fatalf("click profile unfollow (fail): %v", err)
	}
	pump()
	tt.Frame()
	if a.followStatus("sec-author", 0) != 2 || a.cur().user.Followers != 100 {
		t.Fatalf("failed unfollow did not revert: st=%d followers=%d", a.followStatus("sec-author", 0), a.cur().user.Followers)
	}

	// Successful unfollow on profile updates follower count and syncs back to video rail.
	if err := tt.Click("取消关注"); err != nil {
		t.Fatalf("click profile unfollow: %v", err)
	}
	pump()
	tt.Frame()
	if a.followStatus("sec-author", 0) != 0 || a.cur().user.Followers != 99 || a.me.Following != 10 {
		t.Fatalf("unfollow state wrong: st=%d followers=%d following=%d", a.followStatus("sec-author", 0), a.cur().user.Followers, a.me.Following)
	}
	if !tt.HasText("关注") {
		t.Fatalf("profile button did not revert to 关注: %q", tt.Texts())
	}

	a.back()
	tt.Frame()
	if _, ok := tt.Find("关注作者"); !ok {
		t.Fatalf("video rail did not reflect unfollow from profile: %q", tt.Texts())
	}

	failNext = true
	if err := tt.Click("关注作者"); err != nil {
		t.Fatalf("click rail follow (fail): %v", err)
	}
	pump()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); ok {
		t.Fatal("rail confirmed a failed follow")
	}
	if _, ok := tt.Find("关注作者"); !ok {
		t.Fatal("failed follow did not restore the follow button")
	}
}

func TestRecommendedLiveShowsHostFollowStatus(t *testing.T) {
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/aweme/v1/web/tab/feed/" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"status_code":0,"aweme_list":[
			{"aweme_id":"video","video":{"play_addr":{"url_list":["https://example.test/aweme/v1/play/?id=video"]}}},
			{"cell_room":{"rawdata":"{\"id_str\":\"room1\",\"status\":2,\"owner\":{\"id_str\":\"42\",\"sec_uid\":\"sec-host\",\"follow_info\":{\"follow_status\":2}},\"stream_url\":{\"hls_pull_url\":\"https://example.test/room1.m3u8\"}}"}},
			{"cell_room":{"rawdata":"{\"id_str\":\"room2\",\"status\":2,\"owner\":{\"id_str\":\"43\",\"sec_uid\":\"sec-other\",\"follow_info\":{\"follow_status\":0}},\"stream_url\":{\"hls_pull_url\":\"https://example.test/room2.m3u8\"}}"}}
		]}`)
	})
	vs, err := c.Feed()
	if err != nil || len(vs) != 3 || vs[0].Live != nil || vs[1].Live == nil || vs[2].Live == nil {
		t.Fatalf("expected a video followed by two live rooms: %+v, %v", vs, err)
	}
	if vs[1].AuthorUID != "42" {
		t.Errorf("live author UID = %q, want 42", vs[1].AuthorUID)
	}
	p := stub("推荐", 1)
	a := withRoots(&app{pages: []*page{p}, signedIn: true, me: dy.User{ID: "sec-me"}})
	tt := ui.NewTester(func(c *ui.Context) { a.rail(c, p, p.list[0], 760, 1, true) }, 1100, 760)
	p.list[0].v = vs[1]
	tt.Frame()
	if _, ok := tt.Find("取消关注作者"); ok {
		t.Error("already-followed host has a badge under the avatar at rest")
	}
	if _, ok := tt.AccessByRole(ui.RoleStatus, "关注成功"); ok {
		t.Error("already-followed host shows a new follow confirmation")
	}
	// No unfollow under a followed host's avatar, hovered or reached by
	// Tab either, which a press meant for the avatar could hit (#282).
	avatar, ok := tt.Find("作者主页")
	if !ok {
		t.Fatal("missing live host's avatar")
	}
	tt.Move(avatar.X+avatar.W/2, avatar.Y+avatar.H/2)
	if _, ok := tt.Find("取消关注作者"); ok {
		t.Error("hovering over the followed host's avatar offered unfollow")
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("作者主页") {
		t.Fatal("Tab did not focus the host's avatar")
	}
	tt.Key(0, ui.KeyTab)
	if tt.Focused("取消关注作者") || tt.Focused("关注作者") {
		t.Error("Tab reached a follow badge under the followed host's avatar")
	}
	var opened string
	a.openAuthorFn = func(_ *page, _, id string) { opened = id }
	if err := tt.Click("作者主页"); err != nil || opened != vs[1].AuthorID {
		t.Fatalf("clicking the avatar did not open the author's profile: id=%q, err=%v", opened, err)
	}

	p.list[0].v = vs[2]
	tt.Frame()
	if _, ok := tt.Find("关注作者"); !ok {
		t.Error("missing follow button for the unfollowed host")
	}
}

func TestDouyinUnfollowAfterOpeningFollowingVideo(t *testing.T) {
	t.Parallel()
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/aweme/v1/web/user/following/list/":
			fmt.Fprint(w, `{"status_code":0,"followings":[{"sec_uid":"sec-author","uid":"42","nickname":"博主甲","follow_status":2}]}`)
		case "/aweme/v1/web/follow/feed/":
			fmt.Fprint(w, `{"status_code":0,"data":[{"aweme":{"aweme_id":"v1","desc":"关注的视频","author":{"sec_uid":"sec-author","nickname":"博主甲"},"video":{"play_addr":{"url_list":["https://example.test/aweme/v1/play/?id=video"]}}}}]}`)
		case "/aweme/v1/web/user/profile/other/":
			fmt.Fprint(w, `{"status_code":0,"user":{"sec_uid":"sec-author","nickname":"博主甲","follower_count":100}}`)
		default:
			http.NotFound(w, r)
		}
	})
	us, err := c.Following("sec-me")()
	if err != nil || len(us) != 1 {
		t.Fatalf("following = %+v, %v", us, err)
	}
	if us[0].UID != "42" || us[0].FollowStatus != 2 {
		t.Errorf("following entry lost UID or relation: %+v", us[0])
	}
	vs, err := c.FollowFeed()()
	if err != nil || len(vs) != 1 {
		t.Fatalf("follow feed = %+v, %v", vs, err)
	}
	profile, err := c.Profile("sec-author")
	if err != nil {
		t.Fatal(err)
	}

	// The avatar's badge no longer unfollows (#282): TA的作品 and the
	// author's page do.
	for _, entry := range []string{"TA的作品", "作者主页"} {
		t.Run(entry, func(t *testing.T) {
			p := stub("关注", 1)
			p.grid, p.list[0].v = true, vs[0]
			ready(t, p.list[0])
			a := withRoots(&app{pages: []*page{p}, follow: p, signedIn: true, follows: us,
				me: dy.User{ID: "sec-me", Following: 1}, posted: make(chan func(), 16)})
			a.setFollowed = func(uid, secUID string, on bool) (int, error) {
				if uid != "42" || secUID != "sec-author" || on {
					t.Errorf("sent follow(%q, %q, %v), want unfollow for author 42", uid, secUID, on)
					return 0, errors.New("wrong follow request")
				}
				return 0, nil
			}
			a.openAuthorFn = func(_ *page, name, id string) {
				u := profile
				a.open(&page{title: "@" + name, authorID: id, user: &u, grid: true, done: true})
			}
			tt := newTester(a)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("click %q: %v", label, err)
				}
				tt.Advance(time.Second)
				tt.Frame()
			}
			assertUnfollowGone := func() {
				t.Helper()
				if _, ok := tt.Find("取消关注"); ok {
					t.Fatalf("still offers unfollow: %q", tt.Texts())
				}
			}
			click("关注的视频")
			click("TA的作品")
			if entry == "作者主页" {
				click("查看 博主甲 的主页")
			}
			click("取消关注")
			drain(t, a, func() bool { return a.toast == "已取消关注" })
			tt.Frame()
			if entry == "作者主页" {
				assertUnfollowGone()
				click("返回")
			}
			tt.Move(300, 610) // back over the video to show its controls
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if _, ok := tt.Find("关注作者"); !ok {
				t.Fatalf("rail still shows the old relationship: %q", tt.Texts())
			}
			if a.sheet == nil {
				click("TA的作品")
			}
			assertUnfollowGone()
			click("查看 博主甲 的主页")
			assertUnfollowGone()
			click("返回")
			click("返回")
			if _, ok := tt.Find("博主甲"); ok {
				t.Fatal("cancelled author is still in the following row")
			}
		})
	}
}

func TestFollowAndProfileLiveEntrances(t *testing.T) {
	t.Parallel()
	const owner = `{"id_str":"42","sec_uid":"sec-anchor","nickname":"主播甲","web_rid":"9001"}`
	const stream = "https://example.test/live.m3u8"
	var ended atomic.Bool
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/webcast/feed/follow_top/":
			if r.Method != http.MethodPost || r.FormValue("source_key") != "web_homepage_follow_top" {
				http.Error(w, "missing follow feed parameters", http.StatusBadRequest)
				return
			}
			status := 2
			if ended.Load() {
				status = 4
			}
			fmt.Fprintf(w, `{"data":[{"web_rid":"9001","data":{"id_str":"123","status":%d,"owner":`+owner+`}}]}`, status)
		case "/aweme/v1/web/user/profile/other/":
			fmt.Fprintf(w, `{"user":{"sec_uid":"sec-anchor","uid":"42","nickname":"主播甲","live_status":1,"room_id_str":"123","room_data":%q}}`, `{"status":2,"owner":`+owner+`}`)
		case "/aweme/v1/web/aweme/post/":
			fmt.Fprint(w, `{"aweme_list":[]}`)
		case "/webcast/room/web/enter/":
			if r.URL.Query().Get("web_rid") != "9001" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"data":{"data":[{"id_str":"123","status":2,"title":"真实房间标题","owner":`+owner+`,"stream_url":{"hls_pull_url":"`+stream+`"}}]}}`)
		default:
			http.NotFound(w, r)
		}
	})
	p := &page{title: "关注", grid: true, done: true}
	a := withRoots(&app{
		c: c, pages: []*page{p}, follow: p, signedIn: true, skipLive: true,
		follows: []dy.User{{ID: "sec-offline", Name: "离线作者"}, {ID: "sec-anchor", Name: "主播甲"}},
		posted:  make(chan func(), 8),
		openLive: func(_ context.Context, address string, _ bool) (players, error) {
			if address != stream {
				return players{}, fmt.Errorf("unexpected live stream %s", address)
			}
			vp, err := ui.NewVideoPlayer(still{})
			return players{vp: vp}, err
		},
	})
	tt := newTester(a)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}
	assertPlays := func() {
		t.Helper()
		if a.cur() == p || len(a.cur().list) != 1 {
			t.Fatal("click did not open a room")
		}
		s := a.cur().list[0]
		drain(t, a, func() bool { return !s.loading })
		if s.err != nil || s.vp == nil || s.v.Live.RoomID != "123" || s.v.Desc != "真实房间标题" {
			t.Fatalf("live room did not play: video=%+v error=%v", s.v, s.err)
		}
	}

	tt.Frame()
	drain(t, a, func() bool { return !a.followLiveSync.busy })
	tt.Frame()
	if !tt.HasText("直播中") || !tt.HasText("离线作者") {
		t.Fatalf("following row = %v", tt.Texts())
	}
	click("观看主播甲的直播")
	assertPlays()
	click("返回")
	click("主播甲")
	drain(t, a, func() bool { return a.cur().user != nil })
	tt.Frame()
	if !tt.HasText("直播中") {
		t.Fatalf("profile header = %v", tt.Texts())
	}
	click("观看直播")
	assertPlays()
	click("返回")
	if a.cur().user == nil || a.cur().user.ID != "sec-anchor" {
		t.Fatal("back did not return to the profile")
	}
	var roomRequests int
	for _, u := range asked() {
		if u.Path == "/webcast/room/web/enter/" {
			roomRequests++
		}
	}
	if roomRequests != 2 {
		t.Fatalf("room refreshes = %d, want one per entrance", roomRequests)
	}

	ended.Store(true)
	a.followLiveSync.at = time.Now().Add(-accountCooldown)
	click("返回")
	drain(t, a, func() bool { return !a.followLiveSync.busy })
	tt.Frame()
	if tt.HasText("直播中") || !tt.HasText("主播甲") {
		t.Fatalf("following row after the room ended = %v", tt.Texts())
	}
}

func TestSelfProfileHasNoFollowButton(t *testing.T) {
	t.Parallel()
	a := withRoots(&app{
		pages:    []*page{stub("推荐", 1)},
		signedIn: true,
		me:       dy.User{ID: "sec-me", Name: "我自己"},
	})
	a.mine = map[string]*page{"作品": {title: "我的", grid: true, done: true}}
	a.mineTab = "作品"
	a.pages = []*page{a.mine["作品"]}
	tt := newTester(a)
	tt.Frame()
	if _, ok := tt.Find("取消关注"); ok {
		t.Fatal("self profile must not show unfollow button")
	}
	// Only the stats label 关注 should exist, no profile-follow button on self.
	if a.followStatus("sec-me", 0) != 0 {
		t.Fatal("unexpected follow state for self")
	}
}

// #227: 关注's 排序 at the top, set to 最新, loads it anew with the newest
// videos first, not in Douyin's order; the choice is kept, and 综合 puts
// Douyin's order back.
func TestFollowSortedLatest(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	v := func(n int) dy.Video {
		return dy.Video{ID: fmt.Sprint("v", n), Desc: fmt.Sprint("第", n, "天"), Author: "作者", Created: day.AddDate(0, 0, n)}
	}
	feed := func() dy.Pager[dy.Video] {
		pages := [][]dy.Video{{v(3), v(1)}, {v(5), v(2)}, {v(4)}}
		return func() ([]dy.Video, error) {
			if len(pages) == 0 {
				return nil, nil
			}
			vs := pages[0]
			pages = pages[1:]
			return vs, nil
		}
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 16), settingsFile: t.TempDir() + "/settings.json"})
	a.follow = a.followPage(feed)
	a.pages = []*page{a.follow}
	tt := newTester(a)
	loaded := func() []string {
		t.Helper()
		for !a.follow.done {
			tt.Frame()
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(2 * time.Second):
				t.Fatalf("关注 did not load: %d videos", len(a.follow.list))
			}
		}
		var ids []string
		for _, s := range a.follow.list {
			ids = append(ids, s.v.ID)
		}
		return ids
	}
	if got := fmt.Sprint(loaded()); got != "[v3 v1 v5 v2 v4]" {
		t.Fatalf("综合 shows %s, want Douyin's order", got)
	}
	for _, label := range []string{"关注排序", "最新发布"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	shot(t, tt, "follow-latest.png")
	if got := fmt.Sprint(loaded()); got != "[v5 v4 v3 v2 v1]" {
		t.Fatalf("最新 shows %s, want the newest first", got)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.followLatest {
		t.Fatal("关注 sorted 最新 not kept")
	}
	for _, label := range []string{"关注排序", "综合排序"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		tt.Frame()
	}
	if got := fmt.Sprint(loaded()); got != "[v3 v1 v5 v2 v4]" {
		t.Fatalf("back to 综合: %s", got)
	}
}
