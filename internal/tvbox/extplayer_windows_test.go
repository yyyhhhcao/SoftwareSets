package tvbox

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// A player installed where no candidate guesses, as winget's mpv in
// Program Files\MPV Player or PotPlayer on E:\, is found where its uninstall
// entry says it is.
func TestDetectFindsAPlayerWhereItsUninstallEntrySays(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "Some Player", "mpc-hc64.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	key := `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\MyDouyinTest-` + strconv.Itoa(os.Getpid())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, key) })
	err = k.SetStringValue("DisplayIcon", `"`+exe+`",0`)
	k.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	t.Setenv("ProgramFiles", t.TempDir())
	t.Setenv("ProgramFiles(x86)", t.TempDir())

	for _, p := range DetectExternalPlayers("") {
		if p.ID == "mpc-hc" {
			if p.Path != exe {
				t.Fatalf("MPC-HC found at %s, want %s", p.Path, exe)
			}
			return
		}
	}
	t.Fatal("MPC-HC not found where its uninstall entry says")
}
