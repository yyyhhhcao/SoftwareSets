//go:build !windows

package app

import (
	"os"
	"path/filepath"
)

// systemDownloadsDir is the user's Downloads folder.
func systemDownloadsDir() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Downloads"), err
}
