package app

import (
	"path/filepath"
	"testing"
)

func BenchmarkSaveSettings(b *testing.B) {
	a := &app{settingsFile: filepath.Join(b.TempDir(), "settings.json")}
	b.ReportAllocs()
	for b.Loop() {
		a.muted = !a.muted
		a.saveSettings()
	}
	if err := a.flushSettings(); err != nil {
		b.Fatal(err)
	}
	var got app
	got.loadSettings(a.settingsFile)
	if got.muted != a.muted {
		b.Fatal("wrong saved settings")
	}
}
