//go:build !windows

package media

// systemProxyShape is Windows' (sysproxy_windows.go): elsewhere no player
// of this package goes through the system's internet settings.
func systemProxyShape() string { return "n/a" }
