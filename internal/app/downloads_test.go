package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"douyin/internal/dy"
)

// #366: 下载位置 picked in 设置 takes every download, 红果's episodes into
// their series' folder in it, is made again if removed, is kept across a
// restart but not carried by a backup, and 恢复默认 puts the system's back.
// Not parallel: the folder is the process's, as the app's.
func TestDownloadDir(t *testing.T) {
	t.Cleanup(func() { setDownloadDir("") })
	file := filepath.Join(t.TempDir(), "settings.json")
	dir := filepath.Join(t.TempDir(), "剧", "下载")
	a := withRoots(&app{pages: []*page{stub("推荐", 3)}})
	a.loadSettings(file)
	sys, err := systemDownloadsDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := downloadsDir(); got != sys {
		t.Fatalf("by default downloads go to %q, want %q", got, sys)
	}

	setDownloadDir(dir) // as 更改目录's pick
	flushTestSettings(t, a)
	setDownloadDir("")
	next := &app{}
	next.loadSettings(file)
	if got := customDownloadDir(); got != dir {
		t.Fatalf("after a restart the folder is %q, want %q", got, dir)
	}
	ep, err := hgEpisodeDst("霸总/归来", 1, 80)
	if want := filepath.Join(dir, "霸总_归来", "第001集.mp4"); err != nil || ep != want {
		t.Fatalf("红果 episode goes to %q (%v), want %q", ep, err, want)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("the folder picked was not made: %v", err)
	}
	v, err := downloadDst("抖音", dy.Video{ID: "7", Author: "a"})
	if want := filepath.Join(dir, "抖音-a-7.mp4"); err != nil || v != want {
		t.Fatalf("抖音 video goes to %q (%v), want %q", v, err, want)
	}

	raw, err := next.settingsBackupJSON(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "downloadDir") {
		t.Fatalf("a backup carries this computer's folder: %s", raw)
	}

	setDownloadDir("") // 恢复默认
	if got, _ := downloadsDir(); got != sys {
		t.Fatalf("after 恢复默认 downloads go to %q, want %q", got, sys)
	}
	if got := next.current().DownloadDir; got != "" {
		t.Fatalf("恢复默认 still saves %q", got)
	}
}
