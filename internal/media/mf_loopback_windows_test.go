//go:build windows

package media

import (
	"errors"
	"net"
	"testing"
	"time"
)

// AI subtitles called every source Windows did not reach a codec it lacks,
// so a proxy or network failure read as "无法解码此音轨" (#314): one it
// never reached says so.
func TestWindowsSubtitleSourceNotReachedIsNotACodec(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone := "http://" + l.Addr().String() + "/sound.mp4"
	l.Close()
	err = decodeSubtitlePCM(t.Context(), gone, time.Second, func(time.Duration, []int16) bool { return true })
	if !errors.Is(err, errSubtitleUnreachable) {
		t.Fatalf("a loopback source no server answers: %v", err)
	}
}
