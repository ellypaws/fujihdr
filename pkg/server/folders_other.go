//go:build !windows

package server

import "io/fs"

func drives() []folderEntry {
	return []folderEntry{{Name: "/", Path: "/"}}
}

func hidden(fs.FileInfo) bool {
	return false
}
