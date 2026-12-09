package app

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

// useConfigHome points os.UserConfigDir, and with it logDir, at a fresh
// folder, so a test writes no log beside the real settings.
func useConfigHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AppData", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	return home
}

// A panic on any goroutine leaves its stack in crash.log, and 复制诊断信息
// brings it, with the start the log wrote before it (#87 crashed with
// nothing to show).
func TestCrashReachesDiagnostics(t *testing.T) {
	if os.Getenv("DIAG_CRASH_CHILD") != "" {
		startLog(logDir())
		done := make(chan struct{})
		go func() {
			defer close(done)
			panic("boom from a goroutine")
		}()
		<-done
		return
	}
	useConfigHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashReachesDiagnostics$")
	cmd.Env = append(os.Environ(), "DIAG_CRASH_CHILD=1")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not crash: %s", out)
	}
	d := (&app{}).diagnostics()
	for _, want := range []string{"版本：", "系统：", "进程资源：", "播放器 活跃 ", "--- 最近日志", "douyin: start", "--- 上次闪退", "panic: boom from a goroutine", "TestCrashReachesDiagnostics.func"} {
		if !strings.Contains(d, want) {
			t.Fatalf("diagnostics lack %q:\n%s", want, d)
		}
	}
}

// A log line keeps no URL query (signatures, tokens) and no user name in
// a path; app.log becomes app.1.log once it is full.
func TestLogRedactsAndRotates(t *testing.T) {
	dir := t.TempDir()
	l := &logFile{path: filepath.Join(dir, "app.log")}
	if err := l.open(); err != nil {
		t.Fatal(err)
	}
	defer func() { l.f.Close() }()
	line := `Get "https://www.douyin.com/aweme/v1/web/feed/?msToken=SECRET&a_bogus=SIG": EOF in ` + filepath.Join(homeDir(), "Library", "x") + "\n"
	l.Write([]byte(line))
	b, _ := os.ReadFile(l.path)
	if bytes.Contains(b, []byte("SECRET")) || bytes.Contains(b, []byte("SIG")) || !bytes.Contains(b, []byte("/web/feed/?…")) {
		t.Fatalf("query kept: %s", b)
	}
	if bytes.Contains(b, []byte(homeDir())) || !bytes.Contains(b, []byte(filepath.Join("~", "Library", "x"))) {
		t.Fatalf("home kept: %s", b)
	}
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for range logRotateAt / len(chunk) {
		l.Write(chunk)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.1.log")); err != nil {
		t.Fatalf("no app.1.log after %d bytes: %v", logRotateAt, err)
	}
	if fi, _ := os.Stat(l.path); fi.Size() >= logRotateAt {
		t.Fatalf("app.log kept growing: %d", fi.Size())
	}
}

// An error on screen frame after frame is logged once; after it clears,
// the same failure again is logged again.
func TestLogShownOnce(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	var pl players
	for range 3 {
		pl.logShown("hongguo", "7", "0xc00d36b4")
	}
	pl.logShown("", "", "")
	pl.logShown("hongguo", "7", "0xc00d36b4")
	if n := strings.Count(buf.String(), "hongguo: play 7: 0xc00d36b4"); n != 2 {
		t.Fatalf("logged %d times: %s", n, buf.String())
	}
}

// mygo.App.Run calls debug.SetCrashOutput for MyDouyin/logs/crash.log after
// startLog ran; calling setCrashLog again in WhenReady restores Douyin/logs/crash.log.
func TestCrashLogRestoredAfterOverwrite(t *testing.T) {
	if os.Getenv("DIAG_CRASH_RESTORE_CHILD") != "" {
		dir := logDir()
		startLog(dir)
		other := filepath.Join(filepath.Dir(dir), "other-crash.log")
		if f, err := os.OpenFile(other, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_ = debug.SetCrashOutput(f, debug.CrashOptions{})
			f.Close()
		}
		setCrashLog(dir)
		panic("boom after overwrite")
	}
	useConfigHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashLogRestoredAfterOverwrite$")
	cmd.Env = append(os.Environ(), "DIAG_CRASH_RESTORE_CHILD=1")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("child did not crash: %s", out)
	}
	d := (&app{}).diagnostics()
	if !strings.Contains(d, "panic: boom after overwrite") {
		t.Fatalf("diagnostics missed restored crash log:\n%s", d)
	}
}
