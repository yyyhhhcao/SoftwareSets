package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// The 下载 key saves the video showing as a job of 下载列表; pressed again
// while it runs, it starts no second download. 取消 stops it, which the next
// launch shows 已中断; 重试 there reads the post again and saves it (#272).
func TestDownloadKeyCancelRestartRetry(t *testing.T) {
	home := t.TempDir()
	downloads := filepath.Join(home, "Downloads")
	useDownloads(t, downloads)
	var slow atomic.Int32
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/aweme/detail/"):
			io.WriteString(w, `{"status_code":0,"aweme_detail":{"aweme_id":"9","desc":"标题九","video":{"play_addr":{"url_list":["https://x.test/aweme/v1/play/?id=9"]}}}}`)
		case r.URL.Path == "/slow.mp4":
			slow.Add(1)
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "half")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			io.WriteString(w, "complete")
		}
	})
	settings := filepath.Join(home, "settings.json")
	s := &slot{v: dy.Video{ID: "9", Author: "作者", Desc: "标题九", PlayURL: "https://x.test/slow.mp4"}}
	a := withRoots(&app{pages: []*page{{title: "推荐", done: true, list: []*slot{s}}}, c: c, settingsFile: settings, posted: make(chan func(), 256)})
	a.loadDyDownloads()
	ready(t, s)
	tt := newTester(a)
	tt.Frame()

	tt.Key(0, ui.KeyV)
	waitFor(t, a, tt, func() bool { return len(a.dl.jobs) == 1 && strings.HasPrefix(a.dl.jobs[0].status, "下载中") })
	tt.Key(0, ui.KeyV)
	a.save(&slot{v: s.v}) // the same post opened again elsewhere, as from 我的喜欢
	tt.Frame()
	if len(a.dl.jobs) != 1 || slow.Load() != 1 || s.saved != "保存中…" {
		t.Fatalf("pressed again: %d jobs, %d downloads, saved %q", len(a.dl.jobs), slow.Load(), s.saved)
	}

	if err := tt.Click("下载列表"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("取消: %v (texts %q)", err, tt.Texts())
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("已中断") })
	dst := filepath.Join(downloads, "抖音-作者-9.mp4")
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) || s.saved != "" {
		t.Fatalf("cancelled: .part %v, saved %q", err, s.saved)
	}

	a2 := withRoots(&app{pages: []*page{{title: "推荐", done: true}}, c: c, settingsFile: settings, posted: make(chan func(), 256)})
	a2.loadDyDownloads()
	a2.dl.open = true
	tt2 := newTester(a2)
	tt2.Frame()
	if !tt2.HasText("标题九") || !tt2.HasText("已中断") {
		t.Fatalf("after a restart: %q", tt2.Texts())
	}
	if err := tt2.Click("重试"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a2, tt2, func() bool { return tt2.HasText("已完成") })
	if b, err := os.ReadFile(dst); string(b) != "complete" || err != nil {
		t.Fatalf("retried: %q, %v", b, err)
	}
	a3 := &app{settingsFile: settings}
	a3.loadDyDownloads()
	if len(a3.dl.jobs) != 1 || !a3.dl.jobs[0].Completed {
		t.Fatalf("kept %+v", a3.dl.jobs)
	}
}

func played(id string) dy.Video {
	return dy.Video{ID: id, Author: "作者", Desc: "视频" + id, PlayURL: "https://x.test/aweme/v1/play/?id=" + id}
}

// batchApp shows 我的喜欢, whose pages are pages, and serves a post's video
// through serve. It returns how many pages were read.
func batchApp(t *testing.T, serve func(id string, w http.ResponseWriter, r *http.Request), pages ...[]dy.Video) (*app, *ui.Tester, *atomic.Int32, string) {
	t.Helper()
	downloads := filepath.Join(t.TempDir(), "Downloads")
	useDownloads(t, downloads)
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) { serve(r.URL.Query().Get("id"), w, r) })
	var read atomic.Int32
	likes := &page{title: "喜欢", grid: true, done: true, restart: func() dy.Pager[dy.Video] {
		return func() ([]dy.Video, error) {
			n := int(read.Add(1))
			if n > len(pages) {
				return nil, nil
			}
			return pages[n-1], nil
		}
	}}
	for _, v := range pages[0] {
		likes.list = append(likes.list, &slot{v: v})
	}
	a := withRoots(&app{pages: []*page{{title: "推荐", done: true}}, c: c, posted: make(chan func(), 256)})
	a.mine = map[string]*page{"喜欢": likes}
	a.dl.gap = time.Millisecond
	a.showMine("喜欢")
	tt := newTester(a)
	tt.Frame()
	return a, tt, &read, downloads
}

// 下载全部 on 我的喜欢 saves its posts one at a time, page after page,
// skipping those in Downloads already or saved before (#272).
func TestDownloadAllLikesOneAtATime(t *testing.T) {
	var running, most atomic.Int32
	var order []string
	var mu sync.Mutex
	a, tt, read, downloads := batchApp(t, func(id string, w http.ResponseWriter, _ *http.Request) {
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		mu.Lock()
		order = append(order, id)
		mu.Unlock()
		time.Sleep(150 * time.Millisecond)
		io.WriteString(w, "video "+id)
	}, []dy.Video{played("1"), played("2"), played("3")}, []dy.Video{played("4")})
	os.MkdirAll(downloads, 0o755)
	os.WriteFile(filepath.Join(downloads, "抖音-作者-1.mp4"), []byte("mine"), 0o644)
	a.dl.jobs = []*dyDownloadJob{{Platform: platformDouyin, ID: "3", Dst: filepath.Join(downloads, "elsewhere.mp4"), Completed: true}}

	if err := tt.Click("下载全部"); err != nil {
		t.Fatalf("下载全部: %v (texts %q)", err, tt.Texts())
	}
	waitFor(t, a, tt, func() bool {
		a.pumpBatch() // as the 下载 key's save of another post ending meanwhile does
		return tt.HasText("「喜欢」已全部加入：新下载 2 个，跳过 2 个已下载的") && running.Load() == 0 && len(order) == 2
	})
	waitFor(t, a, tt, func() bool {
		return !slices.ContainsFunc(a.dl.jobs, func(j *dyDownloadJob) bool { return j.cancel != nil })
	})
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, []string{"2", "4"}) || most.Load() != 1 || read.Load() != 3 {
		t.Fatalf("saved %q, at most %d at once, %d pages read", order, most.Load(), read.Load())
	}
	if b, _ := os.ReadFile(filepath.Join(downloads, "抖音-作者-1.mp4")); string(b) != "mine" {
		t.Fatalf("the file already there was replaced: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(downloads, "抖音-作者-4.mp4")); string(b) != "video 4" {
		t.Fatalf("page two: %q", b)
	}
}

// 全部取消 stops the post saving, drops those waiting and reads no more pages.
func TestDownloadAllCancelAll(t *testing.T) {
	var asked atomic.Int32
	a, tt, read, downloads := batchApp(t, func(_ string, w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "half")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}, []dy.Video{played("1"), played("2"), played("3")}, []dy.Video{played("4")})

	if err := tt.Click("下载全部"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("等待中") && asked.Load() == 1 })
	if err := tt.Click("全部取消"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("已中断") })
	for range 5 {
		drain(t, a, func() bool { return true })
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	if len(a.dl.jobs) != 1 || a.dl.batch != nil || asked.Load() != 1 || read.Load() != 1 {
		t.Fatalf("after 全部取消: %d jobs, batch %v, %d downloads, %d pages", len(a.dl.jobs), a.dl.batch, asked.Load(), read.Load())
	}
	if _, err := os.Stat(filepath.Join(downloads, "抖音-作者-1.mp4.part")); !os.IsNotExist(err) {
		t.Fatalf(".part left: %v", err)
	}
}
