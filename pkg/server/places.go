package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// place is a spot on the map that photographs are tagged with.
type place struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

// key tells one position from another in a file name.
func (p place) key() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%.6f,%.6f", p.Lat, p.Lon))
	return hex.EncodeToString(sum[:4])
}

// noPlace tags a day or a photograph with no location, whatever it would otherwise take.
const noPlace = "none"

// geotags is where photographs were taken, as far as the user has said. Cameras without
// GPS record nothing, so exports and downloads get their location from here.
type geotags struct {
	Places []place `json:"places"`
	// Default is the place of every day that has none of its own, or "".
	Default string `json:"default"`
	// Days and Photos hold a place's ID or noPlace, by day and by photograph. A photograph
	// without an entry takes its day's place.
	Days   map[string]string `json:"days"`
	Photos map[string]string `json:"photos"`
}

func (g *geotags) find(id string) *place {
	i := slices.IndexFunc(g.Places, func(p place) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	return new(g.Places[i])
}

// of returns where a photograph was taken, or nil.
func (g *geotags) of(a *asset) *place {
	for _, ref := range []string{g.Photos[a.ID], g.Days[a.Day], g.Default} {
		if ref == noPlace {
			return nil
		}
		if p := g.find(ref); p != nil {
			return p
		}
	}
	return nil
}

func (s *Server) geotagsFile() string {
	return filepath.Join(s.cfg.Data, "geotags.json")
}

func (s *Server) skipsFile() string {
	return filepath.Join(s.cfg.Data, "skips.json")
}

// tagged saves the geotags and sends them to every browser. The caller holds s.mu.
func (s *Server) tagged() {
	saveJSON(s.geotagsFile(), s.geotags)
	s.hub.broadcast(message{Type: "geotags", Geotags: &s.geotags})
}

// savePlace adds a place, or with an ID changes one.
func (s *Server) savePlace(w http.ResponseWriter, r *http.Request) {
	var p place
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&p); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 80 {
		fail(w, http.StatusBadRequest, "the place needs a name")
		return
	}
	if !(p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180) {
		fail(w, http.StatusBadRequest, "that is not a position on the map")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == "" {
		id := make([]byte, 6)
		rand.Read(id)
		p.ID = hex.EncodeToString(id)
		s.geotags.Places = append(s.geotags.Places, p)
	} else if i := slices.IndexFunc(s.geotags.Places, func(o place) bool { return o.ID == p.ID }); i >= 0 {
		s.geotags.Places[i] = p
	} else {
		fail(w, http.StatusNotFound, "no such place")
		return
	}
	s.tagged()
	reply(w, p)
}

// removePlace deletes a place. Whatever was tagged with it goes back to what it would
// otherwise take.
func (s *Server) removePlace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	g := &s.geotags
	g.Places = slices.DeleteFunc(g.Places, func(p place) bool { return p.ID == id })
	if g.Default == id {
		g.Default = ""
	}
	for _, refs := range []map[string]string{g.Days, g.Photos} {
		for key, ref := range refs {
			if ref == id {
				delete(refs, key)
			}
		}
	}
	s.tagged()
	w.WriteHeader(http.StatusNoContent)
}

// tag sets the place of the library, of a day or of one photograph. An empty place leaves a
// day or a photograph to take what is set above it.
func (s *Server) tag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// Scope is "default", "day" or "photo".
		Scope string `json:"scope"`
		// Key is the day as 2006-01-02, or the photograph's ID.
		Key   string `json:"key"`
		Place string `json:"place"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g := &s.geotags
	if req.Place != "" && req.Place != noPlace && g.find(req.Place) == nil {
		fail(w, http.StatusNotFound, "no such place")
		return
	}
	set := func(refs map[string]string) {
		if req.Place == "" {
			delete(refs, req.Key)
		} else {
			refs[req.Key] = req.Place
		}
	}
	switch req.Scope {
	case "default":
		g.Default = req.Place
		if req.Place == noPlace {
			g.Default = ""
		}
	case "day":
		if _, err := time.Parse(time.DateOnly, req.Key); err != nil {
			fail(w, http.StatusBadRequest, "that is not a day")
			return
		}
		set(g.Days)
	case "photo":
		if s.byID[req.Key] == nil {
			fail(w, http.StatusNotFound, "no such photograph")
			return
		}
		set(g.Photos)
	default:
		fail(w, http.StatusBadRequest, "unknown scope")
		return
	}
	s.tagged()
	w.WriteHeader(http.StatusNoContent)
}

// skip sets whether a photograph is left out of everything done to many at once. A black
// photograph starts out skipped, and only a choice that differs from that start is saved.
func (s *Server) skip(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Skip bool `json:"skip"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	s.mu.Lock()
	a := s.byID[r.PathValue("id")]
	if a == nil {
		s.mu.Unlock()
		fail(w, http.StatusNotFound, "no such photograph")
		return
	}
	a.Skip = req.Skip
	if req.Skip == a.Black {
		delete(s.skips, a.ID)
	} else {
		s.skips[a.ID] = req.Skip
	}
	saveJSON(s.skipsFile(), s.skips)
	body, _ := json.Marshal(a)
	s.mu.Unlock()
	s.hub.broadcast(message{Type: "asset.updated", Asset: body})
	w.WriteHeader(http.StatusNoContent)
}
