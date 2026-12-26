//go:build !windows

package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

func drives() []folderEntry {
	roots := []folderEntry{{Name: "/", Path: "/"}}
	if home, err := os.UserHomeDir(); err == nil {
		dir := filepath.Join(home, "Pictures")
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			roots = append(roots, folderEntry{Name: "Pictures", Path: dir})
		}
	}
	if runtime.GOOS == "darwin" {
		roots = append(roots, folderEntry{Name: "External drives", Path: "/Volumes"})
	}
	return roots
}

func hidden(fs.FileInfo) bool {
	return false
}
