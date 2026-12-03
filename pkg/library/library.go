// Package library lists the photographs under a folder: camera JPEGs and the RAW files shot with them.
package library

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Asset is one photograph. RAF is empty when the JPEG has no RAW beside it.
type Asset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Folder is where the photograph sits under the library, with forward slashes. It is empty
	// for the library folder itself.
	Folder   string    `json:"folder"`
	Captured time.Time `json:"captured"`
	HasRAW   bool      `json:"hasRaw"`

	JPEG string `json:"-"`
	RAF  string `json:"-"`
	// Modified and Size tell one version of the JPEG file from another.
	Modified time.Time `json:"-"`
	Size     int64     `json:"-"`
}

// Scan lists the JPEGs in root and every folder under it, pairing each with the RAF of the
// same name. Pairs are matched within one folder only, since cameras reuse file names across
// folders. Captured starts as the file's modification time.
func Scan(root string) ([]Asset, error) {
	if _, err := os.ReadDir(root); err != nil {
		return nil, err
	}
	var assets []Asset
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil {
			// A folder that cannot be read leaves the rest of the library standing.
			return fs.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		if dir != root && strings.HasPrefix(d.Name(), ".") {
			return fs.SkipDir
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return fs.SkipDir
		}
		folder := filepath.ToSlash(rel)
		if folder == "." {
			folder = ""
		}
		assets = append(assets, scanFolder(dir, folder)...)
		return nil
	})
	slices.SortFunc(assets, func(a, b Asset) int {
		return cmp.Or(strings.Compare(a.Folder, b.Folder), strings.Compare(a.Name, b.Name))
	})
	return assets, err
}

func scanFolder(dir, folder string) []Asset {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	// Names starting with a dot are other systems' side files, such as the ones macOS leaves
	// beside every file it touches on a card.
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ".") })
	raws := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".raf") {
			raws[strings.ToLower(stem(e.Name()))] = e.Name()
		}
	}
	var assets []Asset
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || (ext != ".jpg" && ext != ".jpeg") {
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
			JPEG:     filepath.Join(dir, e.Name()),
			Modified: info.ModTime(),
			Size:     info.Size(),
		}
		if raw, ok := raws[strings.ToLower(a.Name)]; ok {
			a.RAF, a.HasRAW = filepath.Join(dir, raw), true
		}
		assets = append(assets, a)
	}
	return assets
}

func stem(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}
