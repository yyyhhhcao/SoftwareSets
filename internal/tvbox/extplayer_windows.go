package tvbox

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// installedExes maps each program's .exe name, lowercased, to where its
// installer put it, as the uninstall entry 应用和功能 lists records it in
// DisplayIcon: a player installed outside Program Files (PotPlayer on E:\)
// or in a folder of its installer's naming (winget's mpv in "MPV Player").
func installedExes() map[string]string {
	out := map[string]string{}
	for _, root := range []struct {
		key  registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	} {
		k, err := registry.OpenKey(root.key, root.path, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, name := range names {
			sk, err := registry.OpenKey(root.key, root.path+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			icon, _, _ := sk.GetStringValue("DisplayIcon")
			sk.Close()
			// "C:\Program Files\VideoLAN\VLC\vlc.exe",0
			icon, _, _ = strings.Cut(icon, ",")
			icon = strings.Trim(strings.TrimSpace(icon), `"`)
			base := strings.ToLower(filepath.Base(icon))
			if strings.HasSuffix(base, ".exe") && out[base] == "" {
				out[base] = icon
			}
		}
	}
	return out
}
