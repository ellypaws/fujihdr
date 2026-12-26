package server

import (
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"
)

// drives lists the roots of the drives present, such as C:\.
func drives() []folderEntry {
	mask, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetLogicalDrives").Call()
	roots := []folderEntry{}
	for i := range 26 {
		if mask&(1<<i) != 0 {
			root := string(rune('A'+i)) + `:\`
			roots = append(roots, folderEntry{Name: root, Path: root})
		}
	}
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_Pictures, 0); err == nil {
		roots = append(roots, folderEntry{Name: "Pictures", Path: dir})
	}
	return roots
}

// hidden reports whether Explorer keeps a folder out of sight.
func hidden(info fs.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}
