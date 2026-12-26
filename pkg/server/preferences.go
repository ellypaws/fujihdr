package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"fujihdr/pkg/lan"
	"fujihdr/pkg/photo"
)

// Only the computer keeps the list of libraries. Each library has its own
// device list, folders, export settings, queue and cached pictures.
type collection struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Data     string `json:"data"`
	Listen   string `json:"listen"`
	HTTPS    bool   `json:"https"`
	Funnel   bool   `json:"funnel"`
	Insecure bool   `json:"insecure"`
}
type preferences struct {
	Active      string       `json:"active"`
	Collections []collection `json:"collections"`
	Port        int          `json:"port"`
	OpenBrowser bool         `json:"openBrowser"`
}
type change struct {
	prefs preferences
	ready chan string
}

func (p preferences) current() collection {
	for _, c := range p.Collections {
		if c.ID == p.Active {
			return c
		}
	}
	return collection{}
}
func (p preferences) validate() error {
	c := p.current()
	if c.ID == "" || !filepath.IsAbs(c.Data) {
		return errors.New("Choose a library on this computer.")
	}
	if p.Port < 1 || p.Port > 65535 || c.HTTPS && p.Port == 65535 {
		return errors.New("Choose a port from 1 to 65535. HTTPS also needs the next port.")
	}
	if c.Funnel && c.Insecure {
		return errors.New("Require pairing before turning on public sharing.")
	}
	if c.Listen != "" {
		ip, err := netip.ParseAddr(c.Listen)
		if err != nil || ip.Zone() != "" || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return errors.New("Choose a network available on this computer.")
		}
		if ip.IsLoopback() && (c.Funnel || c.HTTPS) {
			return errors.New("Turn off sharing for computer-only access.")
		}
	}
	return nil
}

// Serve keeps the desktop process alive while settings change. A pending
// request receives the new address only after the replacement has bound it.
func Serve(ctx context.Context, base Config, flags map[string]bool) error {
	home, err := filepath.Abs(base.Data)
	if err != nil {
		return err
	}
	catalog := filepath.Join(home, "libraries.json")
	prefs := preferences{Active: "main", Collections: []collection{{ID: "main", Name: "My photos", Data: home}}, Port: 32117, OpenBrowser: true}
	data, err := os.ReadFile(catalog)
	if err == nil {
		if err = json.Unmarshal(data, &prefs); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for i, c := range prefs.Collections {
		if c.ID != prefs.Active {
			continue
		}
		if flags["listen"] {
			c.Listen = base.Listen.String()
		}
		if flags["tailscale-https"] {
			c.HTTPS = base.TailscaleHTTPS
		}
		if flags["funnel"] {
			c.Funnel = base.Funnel
		}
		if flags["insecure"] {
			c.Insecure = base.Insecure
		}
		prefs.Collections[i] = c
	}
	if flags["port"] {
		prefs.Port = base.Port
	}
	if err := prefs.validate(); err != nil {
		return err
	}
	err = nil
	var previous preferences
	var pending chan string
	first := true
	recovery := false
	for ctx.Err() == nil {
		c := prefs.current()
		cfg := base
		cfg.Data = c.Data
		cfg.reopen = first && !flags["headless"]
		cfg.OpenBrowser = (first || recovery) && (prefs.OpenBrowser && !flags["headless"] || flags["headless"] && base.OpenBrowser)
		cfg.Port = prefs.Port
		cfg.Listen, _ = netip.ParseAddr(c.Listen)
		cfg.Insecure, cfg.TailscaleHTTPS, cfg.Funnel = c.Insecure, c.HTTPS, c.Funnel
		if c.ID != "main" {
			cfg.Export = filepath.Join(cfg.Export, c.ID)
		}
		if !first {
			cfg.Libraries = nil
		}
		run, cancel := context.WithCancel(ctx)
		cfg.home, cfg.prefs, cfg.exportRoot = home, prefs, base.Export
		cfg.ready = pending
		var srv *Server
		if cfg.Data != home {
			if _, err = os.Stat(filepath.Join(cfg.Data, "settings.json")); err != nil {
				err = errors.New("The storage drive for this library is unavailable.")
			}
		}
		if err == nil {
			srv, err = New(run, cfg)
		}
		if err == nil {
			slog.Info("FujiHDR", "url", srv.URL(), "library", c.Name)
			err = srv.Run(run)
		}
		cancel()
		if pending != nil && (srv == nil || !srv.started) {
			if rollback := saveJSON(catalog, previous); rollback != nil {
				return rollback
			}
			pending <- ""
			prefs = previous
			pending = nil
			err = nil
			continue
		}
		if err != nil {
			// A removable drive or saved adapter can disappear between launches.
			// Keep controls reachable locally, without opening another shared library.
			if first && !flags["listen"] && !flags["port"] && (c.Data != home || c.Listen != "" || prefs.Port != 32117) {
				first = false
				recovery = true
				prefs.Active = "main"
				prefs.Port = 32117
				for i, v := range prefs.Collections {
					if v.ID == "main" {
						if _, e := os.Stat(v.Data); e != nil {
							prefs.Active = "recovery"
							prefs.Collections = append(prefs.Collections, collection{ID: "recovery", Name: "Local recovery", Data: home, Listen: "127.0.0.1"})
							break
						}
						prefs.Collections[i] = collection{ID: "main", Name: v.Name, Data: v.Data, Listen: "127.0.0.1"}
					}
				}
				err = nil
				continue
			}
			return err
		}
		if srv.next == nil {
			return nil
		}
		first = false
		recovery = false
		previous = prefs
		prefs, pending = srv.next.prefs, srv.next.ready
	}
	return nil
}

func (s *Server) preferences(w http.ResponseWriter, r *http.Request) {
	if !onComputer(r) || r.Method != "GET" && !strings.EqualFold(r.Header.Get("Origin"), requestOrigin(r)) {
		fail(w, http.StatusForbidden, "Change these settings on the computer running FujiHDR.")
		return
	}
	p := s.cfg.prefs
	if r.Method == "GET" {
		type adapter struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		}
		interfaces := []adapter{}
		for _, a := range lan.Interfaces() {
			interfaces = append(interfaces, adapter{a.Name, a.IP.String()})
		}
		s.mu.Lock()
		secure := s.tailnet != nil && s.tailnetHTTPS != "" && s.tailnetHTTPS == s.tailnet.Name
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		reply(w, struct {
			preferences
			Networks []adapter `json:"networks"`
			URL      string    `json:"url"`
			Secure   bool      `json:"secure"`
			Colors   []int     `json:"colors"`
		}{p, interfaces, s.URL(), secure, slices.Sorted(maps.Keys(s.renderer.colors))})
		return
	}
	var req struct {
		Active      string   `json:"active"`
		Action      string   `json:"action"`
		Film        int      `json:"film"`
		Profile     []byte   `json:"profile"`
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Parent      string   `json:"parent"`
		Folders     []string `json:"folders"`
		Listen      string   `json:"listen"`
		HTTPS       bool     `json:"https"`
		Funnel      bool     `json:"funnel"`
		Insecure    bool     `json:"insecure"`
		Port        int      `json:"port"`
		OpenBrowser bool     `json:"openBrowser"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req) != nil {
		fail(w, 400, "Check the settings and try again.")
		return
	}
	s.scanning.Lock()
	defer s.scanning.Unlock()
	if s.ctx.Err() != nil || req.Active != "" && req.Active != p.Active {
		fail(w, 409, "Reopen Settings and try again.")
		return
	}
	s.mu.Lock()
	busy := s.working > 0 || s.subjectRun != ""
	s.mu.Unlock()
	if busy {
		fail(w, 409, "Pause tagging on the day shelf or pause exports in Queue. Wait for the current batch to finish.")
		return
	}
	p.Collections = slices.Clone(p.Collections)
	current := p.current()
	req.Name = strings.TrimSpace(req.Name)
	if req.Action == "create" || req.Action == "open" || req.Action == "save" {
		if req.Name == "" || len(req.Name) > 180 {
			fail(w, 400, "Give the library a short name.")
			return
		}
		for _, v := range p.Collections {
			if (req.Action != "save" || v.ID != p.Active) && strings.EqualFold(v.Name, req.Name) {
				fail(w, 409, "There is already a library with this name.")
				return
			}
		}
	}
	switch req.Action {
	case "open":
		if !filepath.IsAbs(req.Parent) {
			fail(w, 400, "Choose an existing FujiHDR storage folder.")
			return
		}
		dir, err := filepath.EvalSymlinks(filepath.Clean(req.Parent))
		if err != nil {
			fail(w, 400, "The storage folder cannot be opened.")
			return
		}
		source, err := os.Stat(dir)
		if err != nil {
			fail(w, 400, "The storage folder cannot be opened.")
			return
		}
		for _, existing := range p.Collections {
			other, err := os.Stat(existing.Data)
			if err == nil && os.SameFile(source, other) {
				fail(w, 409, "That library is already in your list.")
				return
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
		var config storedSettings
		if err != nil || json.Unmarshal(data, &config) != nil || s.check(config.settings) != nil {
			fail(w, 400, "Choose the FujiHDR storage folder that contains your saved settings.")
			return
		}
		p.Active = secret(8)
		p.Collections = append(p.Collections, collection{ID: p.Active, Name: req.Name, Data: dir, Listen: "127.0.0.1"})
	case "forget":
		if req.ID == "main" || req.ID == p.Active {
			fail(w, 400, "Keep the original and open libraries in the list.")
			return
		}
		p.Collections = slices.DeleteFunc(p.Collections, func(item collection) bool { return item.ID == req.ID })
	case "create":
		id := secret(8)
		c := collection{ID: id, Name: req.Name, Listen: "127.0.0.1"}
		for i, dir := range req.Folders {
			if !filepath.IsAbs(dir) {
				fail(w, 400, "Choose a photo folder.")
				return
			}
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				fail(w, 400, "One of the selected folders is unavailable.")
				return
			}
			req.Folders[i] = filepath.Clean(dir)
		}
		parent := req.Parent
		if parent == "" {
			parent = filepath.Join(s.cfg.home, "libraries")
		}
		dir, err := newStorage(parent, req.Name)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		c.Data = dir
		st := storedSettings{Format: "jpeg", Concurrency: min(2, s.renderer.widest()), Folder: filepath.Join(s.cfg.exportRoot, filepath.Base(dir)), Pattern: "{date}/{name}", Libraries: req.Folders}
		if err := saveJSON(filepath.Join(dir, "settings.json"), st); err != nil {
			fail(w, 400, "Cannot save the new library here.")
			return
		}
		p.Collections = append(p.Collections, c)
		p.Active = id
	case "switch":
		p.Active = req.ID
	case "save":
		if req.ID != p.Active {
			fail(w, 409, "The library changed. Reopen Settings.")
			return
		}
		current.Name = req.Name
		current.Listen, current.HTTPS, current.Funnel, current.Insecure = req.Listen, req.HTTPS, req.Funnel, req.Insecure
		p.OpenBrowser, p.Port = req.OpenBrowser, req.Port
		for i, c := range p.Collections {
			if c.ID == current.ID {
				p.Collections[i] = current
			}
		}
	case "colors":
		colors := maps.Clone(s.renderer.colors)
		if len(req.Profile) == 0 {
			delete(colors, req.Film)
		} else {
			if !photo.ValidColors(req.Profile) {
				fail(w, 400, "This color profile could not be read.")
				return
			}
			colors[req.Film] = req.Profile
		}
		if err := saveJSON(filepath.Join(current.Data, "looks.json"), colors); err != nil {
			fail(w, 500, "Could not save the color profile.")
			return
		}
	case "storage":
		dir, err := newStorage(req.Parent, current.Name)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		if err = s.copyState(dir); err != nil {
			fail(w, 400, "Could not copy your library settings. The original is unchanged.")
			return
		}
		for i, c := range p.Collections {
			if c.ID == p.Active {
				p.Collections[i].Data = dir
			}
		}
	default:
		fail(w, 400, "Choose a library action.")
		return
	}
	if err := p.validate(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if p.Port != s.cfg.Port {
		// On Windows a wildcard bind can succeed even if another
		// application already owns that port on the loopback address.
		bind, _ := netip.ParseAddr(p.current().Listen)
		for _, host := range []string{loopbackHost(bind), p.current().Listen} {
			ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(p.Port)))
			if err != nil {
				fail(w, 409, "That port is busy or the network is unavailable. Choose another one.")
				return
			}
			ln.Close()
		}
	}
	if err := saveJSON(filepath.Join(s.cfg.home, "libraries.json"), p); err != nil {
		fail(w, 500, "Cannot save the settings on this computer.")
		return
	}
	ready := make(chan string, 1)
	select {
	case s.changes <- change{p, ready}:
	case <-s.ctx.Done():
		fail(w, 409, "FujiHDR is closing.")
		return
	}
	select {
	case url := <-ready:
		if url == "" {
			fail(w, 409, "Could not open the new settings. Your previous library has been restored.")
			return
		}
		reply(w, struct {
			URL string `json:"url"`
		}{url})
	case <-r.Context().Done():
	}
}

func newStorage(parent, name string) (string, error) {
	if filepath.IsAbs(parent) {
		if err := os.MkdirAll(parent, 0700); err == nil {
			leaf := fileName("{name}", new(asset{Name: name}))
			if leaf == "." || leaf == "" {
				leaf = "Library"
			}
			for i := 1; i <= 1000; i++ {
				dir := filepath.Join(parent, "FujiHDR - "+leaf)
				if i > 1 {
					dir += fmt.Sprintf(" %d", i)
				}
				err := os.Mkdir(dir, 0700)
				if err == nil {
					return dir, nil
				}
				if !errors.Is(err, os.ErrExist) {
					break
				}
			}
		}
	}
	return "", errors.New("Choose a writable folder for library storage.")
}

// Leave the previous copy intact. Thumbnails and renders are rebuilt on demand.
func (s *Server) copyState(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := saveJSON(filepath.Join(dir, "settings.json"), storedSettings{s.settings, s.libraryPaths, s.legacyLibrary}); err != nil {
		return err
	}
	for _, name := range []string{"queue.json", "recipes.json", "skips.json", "subjects.json", "devices.json", "geotags.json", "looks.json"} {
		data, err := os.ReadFile(filepath.Join(s.cfg.Data, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			return err
		}
	}
	return nil
}
