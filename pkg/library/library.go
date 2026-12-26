// Package library lists camera photographs and movies under folders.
package library

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Asset is a photograph or movie. Only photographs can have a paired RAF.
type Asset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Folder is where the photograph sits under the library, with forward slashes. It is empty
	// for the library folder itself.
	Folder   string    `json:"folder"`
	Captured time.Time `json:"captured"`
	HasRAW   bool      `json:"hasRaw"`
	RAWOnly  bool      `json:"rawOnly,omitempty"`

	Video  bool   `json:"video,omitempty"`
	Source string `json:"-"`
	RAF    string `json:"-"`
	// Modified and Size tell one version of the file from another.
	Modified    time.Time `json:"-"`
	Size        int64     `json:"-"`
	RawModified time.Time `json:"-"`
	RawSize     int64     `json:"-"`
}

// Scan lists movies, RAFs and JPEGs in root and its subfolders, pairing each JPEG with the RAF of the
// same name. Pairs are matched within one folder only, since cameras reuse file names across
// folders. Captured starts as the file's modification time.
func Scan(root string, excluded ...string) ([]Asset, error) {
	var assets []Asset
	err := scanTree(root, "", &assets, excluded)
	slices.SortFunc(assets, func(a, b Asset) int {
		return cmp.Or(strings.Compare(a.Folder, b.Folder), strings.Compare(a.Name, b.Name))
	})
	return assets, err
}

func scanTree(dir, folder string, assets *[]Asset, excluded []string) error {
	if slices.ContainsFunc(excluded, func(p string) bool {
		return p == dir || runtime.GOOS == "windows" && strings.EqualFold(p, dir)
	}) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// A previous storage folder can remain under a photo root after a move.
	// Never include its generated images in another library.
	if len(entries) >= 4 {
		_, settings := slices.BinarySearchFunc(entries, "settings.json", func(e os.DirEntry, name string) int { return strings.Compare(e.Name(), name) })
		if settings {
			var matches int
			for _, entry := range entries {
				if entry.IsDir() && (entry.Name() == "thumbs" || entry.Name() == "derivatives" || entry.Name() == "scratch") {
					matches++
				}
			}
			if matches == 3 {
				return nil
			}
		}
	}
	// Names starting with a dot are other systems' side files, such as the ones macOS leaves
	// beside every file it touches on a card.
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ".") })
	*assets = append(*assets, scanFolder(dir, folder, entries)...)
	for _, entry := range entries {
		if entry.IsDir() {
			// Keep the other folders usable when one directory cannot be read.
			childErr := scanTree(filepath.Join(dir, entry.Name()), path.Join(folder, entry.Name()), assets, excluded)
			if err == nil {
				err = childErr
			}
		}
	}
	return err
}

func scanFolder(dir, folder string, entries []os.DirEntry) []Asset {
	raws := map[string]os.DirEntry{}
	jpegs := map[string]bool{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		key := strings.ToLower(stem(e.Name()))
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".raf":
			raws[key] = e
		case ".jpg", ".jpeg":
			jpegs[key] = true
		}
	}
	var assets []Asset
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		video := ext == ".mov" || ext == ".mp4" || ext == ".m4v"
		standalone := ext == ".raf" && !jpegs[strings.ToLower(stem(e.Name()))]
		if !e.Type().IsRegular() || (!video && !standalone && ext != ".jpg" && ext != ".jpeg") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		sum := sha256.Sum256([]byte(strings.ToLower(path.Join(folder, e.Name()))))
		a := Asset{
			ID:       hex.EncodeToString(sum[:6]),
			Name:     stem(e.Name()),
			Folder:   folder,
			Captured: info.ModTime(),
			Video:    video,
			Source:   filepath.Join(dir, e.Name()),
			Modified: info.ModTime(),
			Size:     info.Size(),
		}
		if standalone {
			a.RAF, a.HasRAW, a.RAWOnly = a.Source, true, true
		} else if raw, ok := raws[strings.ToLower(a.Name)]; ok && !video {
			if rawInfo, err := raw.Info(); err == nil {
				a.RAF, a.HasRAW = filepath.Join(dir, raw.Name()), true
				a.RawModified, a.RawSize = rawInfo.ModTime(), rawInfo.Size()
			}
		}
		assets = append(assets, a)
	}
	return assets
}

// FolderID identifies a configured folder without sharing its full path with paired devices.
func FolderID(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:16])
}

// ScanRoots joins the selected folders by source path. Symlink aliases are resolved at the
// root, and a photograph in overlapping folders keeps its place in both filters.
func ScanRoots(roots []string, legacy string, excluded ...string) ([]LocatedAsset, map[string]error) {
	for i, dir := range excluded {
		if full, err := filepath.Abs(dir); err == nil {
			excluded[i] = full
			if resolved, err := filepath.EvalSymlinks(full); err == nil {
				excluded[i] = resolved
			}
		}
	}
	var assets []LocatedAsset
	bySource := map[string]int{}
	issues := map[string]error{}
	if legacy != "" {
		if resolved, err := filepath.EvalSymlinks(legacy); err == nil {
			legacy = resolved
		}
	}
	for _, root := range roots {
		id := FolderID(root)
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			issues[root] = err
			continue
		}
		found, err := Scan(resolved, excluded...)
		if err != nil {
			issues[root] = err
		}
		for _, a := range found {
			if i, ok := bySource[a.Source]; ok {
				assets[i].Folders[id] = a.Folder
				continue
			}
			a.ID = FolderID(a.Source)
			if legacy != "" {
				if rel, err := filepath.Rel(legacy, a.Source); err == nil && filepath.IsLocal(rel) {
					sum := sha256.Sum256([]byte(strings.ToLower(filepath.ToSlash(rel))))
					a.ID = hex.EncodeToString(sum[:6])
				}
			}
			bySource[a.Source] = len(assets)
			assets = append(assets, LocatedAsset{Asset: a, Folders: map[string]string{id: a.Folder}})
		}
	}
	// The legacy single-folder ID folded case. Distinct files with one legacy ID must never
	// share recipes, cached renders or queue entries.
	counts := map[string]int{}
	for _, a := range assets {
		counts[a.ID]++
	}
	for i, a := range assets {
		if counts[a.ID] > 1 {
			assets[i].ID = FolderID(a.Source)
		}
	}
	return assets, issues
}

type LocatedAsset struct {
	Asset
	// Folders maps each selected root's ID to the folder relative to that root.
	Folders map[string]string
}

func stem(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}
