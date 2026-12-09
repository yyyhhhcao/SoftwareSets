//go:build darwin

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func BenchmarkHEICThumbnail(b *testing.B) {
	dir := b.TempDir()
	in, out := filepath.Join(dir, "fixture.jpg"), filepath.Join(dir, "fixture.heic")
	if err := os.WriteFile(in, makeJPEG(2048, 1536), 0o600); err != nil {
		b.Fatal(err)
	}
	if msg, err := exec.Command("/usr/bin/sips", "-s", "format", "heic", in, "--out", out).CombinedOutput(); err != nil {
		b.Fatalf("encode HEIC fixture: %v %s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		m, err := decodeNativeImage(data, 640)
		if err != nil {
			b.Fatal(err)
		}
		if m.Rect.Dx() != 640 || m.Rect.Dy() != 480 || m.RGBAAt(10, 10).A != 255 {
			b.Fatalf("wrong decoded bounds or alpha: %v", m.Rect)
		}
	}
	b.ReportMetric(640*480*4, "pixel-bytes")
}
