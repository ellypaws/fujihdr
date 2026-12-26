package server

// The folder listing is adapted from the filesystem browser in T3 Code,
// github.com/pingdotgg/t3code. MIT License, Copyright (c) 2026 T3 Tools Inc.

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"fujihdr/pkg/library"
)

type folderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// folderListing is the folders inside one folder.
type folderListing struct {
	// Path is the folder listed. It is empty for the list of drives.
	Path    string        `json:"path"`
	Parent  *string       `json:"parent"`
	Entries []folderEntry `json:"entries"`
}

type libraryFolder struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

func folderName(dir string) string {
	if filepath.Dir(dir) == dir {
		if len(filepath.VolumeName(dir)) > 2 {
			return "Network share"
		}
		return dir
	}
	return filepath.Base(dir)
}

// folders lists the folders inside the one the computer's browser is choosing from. An empty
// path lists the drives.
func (s *Server) folders(w http.ResponseWriter, r *http.Request) {
	if !s.isDesktop(r) {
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
		locations := drives()
		if home, err := os.UserHomeDir(); err == nil {
			locations = append(locations, folderEntry{Name: "Home", Path: home})
		}
		reply(w, folderListing{Entries: locations})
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
		fail(w, http.StatusForbidden, "that folder cannot be opened")
		return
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
		if !isDir {
			continue
		}
		if info, err := e.Info(); err != nil || hidden(info) {
			continue
		}
		entries = append(entries, folderEntry{Name: name, Path: full})
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	reply(w, folderListing{Path: dir, Parent: &parent, Entries: entries})
}

// changeLibraryFolder changes the selected roots without replacing export settings or another
// browser's folder changes.
func (s *Server) changeLibraryFolder(w http.ResponseWriter, r *http.Request) {
	if !s.isDesktop(r) {
		fail(w, http.StatusForbidden, "library folders are chosen on the computer")
		return
	}
	var root string
	if r.Method == http.MethodPost {
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || !filepath.IsAbs(req.Path) {
			fail(w, http.StatusBadRequest, "the folder must be a full path")
			return
		}
		root = filepath.Clean(req.Path)
		f, err := os.Open(root)
		if err != nil {
			fail(w, http.StatusBadRequest, "that folder cannot be opened")
			return
		}
		_, err = f.ReadDir(1)
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			fail(w, http.StatusBadRequest, "that folder cannot be read")
			return
		}
	}

	s.scanning.Lock()
	defer s.scanning.Unlock()
	s.mu.Lock()
	current := s.libraryPaths
	export := s.settings.Folder
	s.mu.Unlock()
	next := slices.Clone(current)
	if r.Method == http.MethodPost {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			fail(w, http.StatusBadRequest, "that folder cannot be opened")
			return
		}
		if other, e := os.Stat(export); e == nil && os.SameFile(info, other) {
			fail(w, 409, "Choose a photo folder different from the export folder.")
			return
		}
		for _, path := range current {
			other, err := os.Stat(path)
			if root == path || (err == nil && os.SameFile(info, other)) {
				fail(w, http.StatusConflict, "that folder is already in the library")
				return
			}
		}
		next = append(next, root)
	} else {
		id := r.PathValue("id")
		next = slices.DeleteFunc(next, func(path string) bool { return library.FolderID(path) == id })
		if len(next) == len(current) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	s.mu.Lock()
	if err := s.saveSettings(s.settings, next); err != nil {
		s.mu.Unlock()
		fail(w, http.StatusInternalServerError, "could not save library folders")
		return
	}
	s.libraryPaths = next
	s.mu.Unlock()
	s.scanLibrary()
	w.WriteHeader(http.StatusNoContent)
}
