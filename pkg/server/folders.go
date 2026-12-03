package server

// The folder listing is adapted from the filesystem browser in T3 Code,
// github.com/pingdotgg/t3code. MIT License, Copyright (c) 2026 T3 Tools Inc.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type folderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// folderListing is the folders inside one folder.
type folderListing struct {
	// Path is the folder listed. It is empty for the list of drives.
	Path    string        `json:"path"`
	Entries []folderEntry `json:"entries"`
}

// folders lists the folders inside the one the computer's browser is choosing from. An empty
// path lists the drives.
func (s *Server) folders(w http.ResponseWriter, r *http.Request) {
	if !isDesktop(r) {
		fail(w, http.StatusForbidden, "folders are chosen on the computer")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	if req.Path == "" {
		reply(w, folderListing{Entries: drives()})
		return
	}
	if !filepath.IsAbs(req.Path) {
		fail(w, http.StatusBadRequest, "the folder must be a full path")
		return
	}
	dir := filepath.Clean(req.Path)
	found, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fail(w, http.StatusNotFound, "no such folder")
		return
	case errors.Is(err, fs.ErrPermission):
		// A folder that may not be opened is shown as holding nothing.
	case err != nil:
		fail(w, http.StatusUnprocessableEntity, "that folder cannot be read")
		return
	}
	entries := []folderEntry{}
	for _, e := range found {
		name, full := e.Name(), filepath.Join(dir, e.Name())
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			target, err := os.Stat(full)
			isDir = err == nil && target.IsDir()
		}
		// Settings are trimmed, so a name ending in a space would name another folder.
		if !isDir || strings.TrimSpace(name) != name {
			continue
		}
		if info, err := e.Info(); err != nil || hidden(info) {
			continue
		}
		entries = append(entries, folderEntry{Name: name, Path: full})
	}
	reply(w, folderListing{Path: dir, Entries: entries})
}
