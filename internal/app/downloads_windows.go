package app

import "golang.org/x/sys/windows"

// systemDownloadsDir is the user's 下载 folder: where Windows keeps it,
// which its properties' 位置 tab may have moved off %USERPROFILE% (#57).
func systemDownloadsDir() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}
