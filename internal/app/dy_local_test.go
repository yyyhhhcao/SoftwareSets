package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// localApp is an app showing 推荐, 本地 in its dock, its settings in a
// folder of its own.
func localApp(t *testing.T) (*app, string) {
	t.Helper()
	home := t.TempDir()
	a := withRoots(&app{pages: []*page{{title: "推荐", done: true}}, settingsFile: filepath.Join(home, "settings.json"), posted: make(chan func(), 256)})
	a.loadLocalVideos()
	return a, home
}

// reloaded is a's 本地 as the next launch reads it.
func reloaded(a *app) *app {
	b := &app{settingsFile: a.settingsFile}
	b.loadLocalVideos()
	return b
}

func writeVideos(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("not really a video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func localNames(p *page) []string {
	var out []string
	for _, s := range p.list {
		out = append(out, filepath.Base(localVideoPath(s.v)))
	}
	return out
}

// openLocal shows 本地 from the dock and waits for its n cards.
func openLocal(t *testing.T, a *app, tt *ui.Tester, n int) {
	t.Helper()
	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return a.cur() == a.lv.page && len(a.lv.page.list) == n })
}

// 本地 lists the videos of every folder added and of the folders under
// them, each once, leaving out hidden files, files still downloading, the
// recycle bin and what is not a video.
func TestLocalListsVideosOfEveryFolderOnce(t *testing.T) {
	a, home := localApp(t)
	one, two := filepath.Join(home, "下载 视频"), filepath.Join(home, "two")
	writeVideos(t, one, "a.mp4", "B.MOV", "notes.txt", ".hidden.mp4", ".cache/x.mp4", "half.mp4.part", "子文件夹/c.mkv", "$RECYCLE.BIN/gone.mp4")
	writeVideos(t, two, "d.webm", "e.ts", "f.flv", "g.avi", "h.m4v")
	tt := newTester(a)
	tt.Frame()
	a.addLocalFolders([]string{one, two, filepath.Join(one, "子文件夹")})
	openLocal(t, a, tt, 8)

	got := localNames(a.lv.page)
	slices.Sort(got)
	if want := []string{"B.MOV", "a.mp4", "c.mkv", "d.webm", "e.ts", "f.flv", "g.avi", "h.m4v"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
	if !tt.HasText("共 8 个视频") {
		t.Fatalf("cards show %q", tt.Texts())
	}
	if folders := reloaded(a).lv.store.Folders; len(folders) != 3 {
		t.Fatalf("folders kept: %q", folders)
	}
}

// The least played come first, those played as often in another order
// each time the list is read.
func TestLocalPutsLeastPlayedFirstInAFreshOrder(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "new1.mp4", "new2.mp4", "new3.mp4", "new4.mp4", "once1.mp4", "once2.mp4", "often.mp4")
	at := func(name string) string { return filepath.Join(dir, name) }
	a.lv.store.Folders = []string{dir}
	a.lv.store.Videos = map[string]localStat{at("once1.mp4"): {Plays: 1}, at("once2.mp4"): {Plays: 1}, at("often.mp4"): {Plays: 5}}

	firsts := map[string]bool{}
	for range 20 {
		vs, err := a.localPager()()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, v := range vs {
			names = append(names, filepath.Base(localVideoPath(v)))
		}
		if len(names) != 7 || !allPrefixed(names[:4], "new") || !allPrefixed(names[4:6], "once") || names[6] != "often.mp4" {
			t.Fatalf("order %q", names)
		}
		firsts[strings.Join(names[:4], ",")] = true
	}
	if len(firsts) < 2 {
		t.Fatalf("the unplayed came in one order 20 times: %v", firsts)
	}
}

func allPrefixed(names []string, prefix string) bool {
	for _, n := range names {
		if !strings.HasPrefix(n, prefix) {
			return false
		}
	}
	return true
}

// A video counts as played once it played 2 s, as 抖音's count watched;
// again after another played or it looped, not while it goes on. The count
// is kept, and nothing is told Douyin.
func TestLocalCountsEachPlayAndKeepsIt(t *testing.T) {
	a, home := localApp(t)
	a.signedIn, a.sendWatched = true, func(string, string, int) error { return nil }
	path, other := filepath.Join(home, "a.mp4"), filepath.Join(home, "b.mp4")
	s := &slot{v: localFile{path: path}.video(localStat{}, path)}
	o := &slot{v: localFile{path: other}.video(localStat{}, other)}
	plays := func() int { return a.lv.store.Videos[path].Plays }

	a.watch(s, time.Second)
	if plays() != 0 {
		t.Fatalf("counted after 1 s: %d", plays())
	}
	a.watch(s, 2500*time.Millisecond)
	a.watch(s, 5*time.Second)
	if plays() != 1 {
		t.Fatalf("played on: %d, want 1", plays())
	}
	a.watch(s, 500*time.Millisecond) // looped
	a.watch(s, 3*time.Second)
	if plays() != 2 {
		t.Fatalf("looped: %d, want 2", plays())
	}
	a.watch(o, 3*time.Second)
	a.watch(s, 3*time.Second)
	if plays() != 3 || a.lv.store.Videos[other].Plays != 1 {
		t.Fatalf("back after another: %d and %d, want 3 and 1", plays(), a.lv.store.Videos[other].Plays)
	}
	if got := reloaded(a).lv.store.Videos[path].Plays; got != 3 {
		t.Fatalf("kept %d plays, want 3", got)
	}
	if len(a.watched) != 0 {
		t.Fatalf("queued for Douyin: %v", a.watched)
	}
}

// Over a local video Z likes it and C saves it, kept on disk; 抖音's
// comments, 稍后再看 and follow keys do nothing. 总览 goes back to the
// cards, whose 喜欢 and 收藏 show those alone.
func TestLocalLikeAndSaveFilterTheCards(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "one.mp4", "two.mp4", "three.mp4")
	a.addLocalFolders([]string{dir})
	tt := newTester(a)
	tt.Frame()
	openLocal(t, a, tt, 3)

	p := a.lv.page
	second := p.list[1]
	ready(t, second)
	if err := tt.Click(second.v.Desc); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p.playing || p.idx != 1 {
		t.Fatalf("a card's click: playing %v at %d", p.playing, p.idx)
	}
	for _, k := range []ui.Key{ui.KeyZ, ui.KeyC, ui.KeyX, ui.KeyL, ui.KeyG} {
		tt.Key(0, k)
	}
	tt.Frame()
	path := localVideoPath(second.v)
	if st := a.lv.store.Videos[path]; !st.Liked || !st.Saved || !second.v.Liked || !second.v.Saved {
		t.Fatalf("after Z and C: %+v, video liked %v saved %v", st, second.v.Liked, second.v.Saved)
	}
	if a.sheet != nil || len(a.later) != 0 {
		t.Fatalf("抖音's keys acted on a file: sheet %v, later %v", a.sheet, a.later)
	}

	if err := tt.Click("全部视频"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p.playing {
		t.Fatal("总览 kept playing")
	}
	for _, tab := range []string{"喜欢", "收藏"} {
		if err := tt.Click(tab); err != nil {
			t.Fatal(err)
		}
		waitFor(t, a, tt, func() bool { return len(p.list) == 1 })
		if got := localNames(p); got[0] != filepath.Base(path) {
			t.Fatalf("%s lists %q", tab, got)
		}
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return len(p.list) == 3 })
	if st := reloaded(a).lv.store.Videos[path]; !st.Liked || !st.Saved {
		t.Fatalf("kept %+v", st)
	}
}

// playLocal shows 本地's n videos from the dock and plays the first, each
// given a player as though loaded.
func playLocal(t *testing.T, a *app, tt *ui.Tester, n int) *page {
	t.Helper()
	openLocal(t, a, tt, n)
	p := a.lv.page
	for _, s := range p.list {
		ready(t, s)
	}
	if err := tt.Click(p.list[0].v.Desc); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return p
}

// A double click on a local video likes it, kept on disk, and tells
// Douyin nothing; on one liked already it keeps the like (#282).
func TestLocalDoubleClickLikes(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "one.mp4")
	a.addLocalFolders([]string{dir})
	a.setLiked = func(string, bool) error { t.Error("a local like went to Douyin"); return nil }
	tt := newTester(a)
	tt.Frame()
	p := playLocal(t, a, tt, 1)
	s := p.list[0]
	path := localVideoPath(s.v)
	for _, how := range []string{"a double click", "another"} {
		tt.ClickAt(600, 400)
		tt.ClickAt(600, 400)
		tt.Advance(time.Second)
		if !a.lv.store.Videos[path].Liked || !s.v.Liked || a.paused {
			t.Fatalf("%s: kept %+v, liked %v, paused %v", how, a.lv.store.Videos[path], s.v.Liked, a.paused)
		}
	}
	if !reloaded(a).lv.store.Videos[path].Liked {
		t.Fatal("the like was not kept")
	}
}

func categoriesOf(a *app, s *slot) []string { return a.lv.store.Videos[localVideoPath(s.v)].Categories }

// While a video plays, E opens 分类 beside the rail: a name typed there
// makes a category with the video in it, the digits tick the first nine,
// and the menu stays open from one video to the next. The cards' tabs show
// a category's videos; 管理分类 renames one, everywhere, and deletes one,
// taking every video out of it.
func TestLocalCategoriesSortWhileWatching(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "one.mp4", "two.mp4", "three.mp4")
	a.addLocalFolders([]string{dir})
	tt := newTester(a)
	tt.Frame()
	p := playLocal(t, a, tt, 3)
	first, second := p.list[0], p.list[1]

	tt.Key(0, ui.KeyE)
	tt.Frame()
	for _, name := range []string{"风景", "美食"} {
		if err := tt.Click("新建分类"); err != nil {
			t.Fatal(err)
		}
		tt.Type(name)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	if got := categoriesOf(a, first); !slices.Equal(got, []string{"风景", "美食"}) {
		t.Fatalf("made from the menu: %q", got)
	}
	tt.Key(0, ui.Key1) // 风景 off
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.Key1) // 风景 on the next video, the menu still open
	tt.Frame()
	if !a.lv.catOpen || p.idx != 1 || !slices.Equal(categoriesOf(a, first), []string{"美食"}) || !slices.Equal(categoriesOf(a, second), []string{"风景"}) {
		t.Fatalf("by digits: open %v at %d, %q and %q", a.lv.catOpen, p.idx, categoriesOf(a, first), categoriesOf(a, second))
	}
	tt.Key(0, ui.KeyE)
	tt.Frame()
	if a.lv.catOpen {
		t.Fatal("E again left 分类 open")
	}

	if err := tt.Click("全部视频"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shows := func(tab string, want ...*slot) {
		t.Helper()
		if err := tt.Click(tab); err != nil {
			t.Fatal(err)
		}
		waitFor(t, a, tt, func() bool { return len(p.list) == len(want) })
		for i, s := range want {
			if p.list[i].v.ID != s.v.ID {
				t.Fatalf("%s lists %q", tab, localNames(p))
			}
		}
	}
	shows("美食", first)
	shows("风景", second)

	if err := tt.Click("管理分类"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("分类名称"); err != nil { // 风景's, the first
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("山水")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click("删除分类「美食」"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.lv.store.Categories; !slices.Equal(got, []string{"山水"}) {
		t.Fatalf("categories %q", got)
	}
	if a.lv.filter.category != "山水" || !slices.Equal(categoriesOf(a, second), []string{"山水"}) || len(categoriesOf(a, first)) != 0 {
		t.Fatalf("renamed and deleted: filter %q, %q and %q", a.lv.filter.category, categoriesOf(a, second), categoriesOf(a, first))
	}
	b := reloaded(a)
	if got := b.lv.store.Videos[localVideoPath(second.v)].Categories; !slices.Equal(b.lv.store.Categories, []string{"山水"}) || !slices.Equal(got, []string{"山水"}) {
		t.Fatalf("kept %q, the video in %q", b.lv.store.Categories, got)
	}
}

// Delete asks first; pressed again, or 移入, the file goes to the system's
// trash through the trasher alone, never deleted here, and the next video
// plays in its place. 取消 and a trash that fails leave it where it is. Over
// a 抖音 video the key does nothing.
func TestLocalTrashAsksThenMovesToTheTrash(t *testing.T) {
	a, home := localApp(t)
	a.pages[0].list = []*slot{{v: stub("推荐", 1).list[0].v}}
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "one.mp4", "two.mp4", "three.mp4")
	a.addLocalFolders([]string{dir})
	var trashed []string
	var fail error
	a.lv.trash = func(path string) error {
		if fail != nil {
			return fail
		}
		trashed = append(trashed, path)
		return nil
	}
	tt := newTester(a)
	ready(t, a.pages[0].list[0])
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	if a.lv.confirm != nil {
		t.Fatal("Delete over a 抖音 video asked to trash it")
	}

	p := playLocal(t, a, tt, 3)
	first, second := p.list[0], p.list[1]
	path := localVideoPath(first.v)
	a.lv.put(path, localStat{Plays: 2, Liked: true})
	title := onOff(runtime.GOOS == "darwin", "把这个视频移入废纸篓？", "把这个视频移入回收站？")
	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	if !tt.HasText(title) || len(trashed) != 0 {
		t.Fatalf("Delete once: asked %v, trashed %q", tt.HasText(title), trashed)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.lv.confirm != nil || len(trashed) != 0 || len(p.list) != 3 {
		t.Fatalf("取消: confirm %v, trashed %q, %d videos", a.lv.confirm, trashed, len(p.list))
	}

	tt.Key(0, ui.KeyDelete)
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	waitFor(t, a, tt, func() bool { return len(p.list) == 2 })
	if !slices.Equal(trashed, []string{path}) || p.list[p.idx] != second || !p.playing {
		t.Fatalf("Delete twice: trashed %q, showing %q", trashed, localNames(p))
	}
	if _, kept := a.lv.store.Videos[path]; kept {
		t.Fatal("the trashed file's plays and like stayed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the file was touched here, not by the trash: %v", err)
	}

	fail = errors.New("该文件太大，无法放入回收站")
	tt.Key(ui.Cmd, ui.KeyBackspace)
	tt.Frame()
	if err := tt.Click(onOff(runtime.GOOS == "darwin", "移入废纸篓", "移入回收站")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return !a.lv.trashing })
	if len(p.list) != 2 || p.list[p.idx] != second || len(trashed) != 1 {
		t.Fatalf("a failed trash: %q, trashed %q", localNames(p), trashed)
	}
}

// The new keys yield to a key the user bound before they came, and ⌘⌫ is
// saved and read back as it was.
func TestLocalKeysYieldToEarlierBindings(t *testing.T) {
	b := resolveKeys(nil)
	if got := b[actLocalCategory].combos; !slices.Equal(got, []keyCombo{{0, ui.KeyE}}) {
		t.Fatalf("分类 bound to %v", got)
	}
	if got := b[actLocalTrash].combos; !slices.Equal(got, []keyCombo{{0, ui.KeyDelete}, {ui.Cmd, ui.KeyBackspace}}) {
		t.Fatalf("移入回收站 bound to %v", got)
	}
	b = resolveKeys(map[string]string{"theater": "E", "clear": "Delete"})
	if len(b[actLocalCategory].combos) != 0 || len(b[actLocalTrash].combos) != 0 {
		t.Fatalf("over earlier bindings: %v and %v", b[actLocalCategory].combos, b[actLocalTrash].combos)
	}
	if got, ok := parseCombos(formatCombos(keyActions[actLocalTrash].keys)); !ok || !slices.Equal(got, keyActions[actLocalTrash].keys) {
		t.Fatalf("read back as %v", got)
	}
}
