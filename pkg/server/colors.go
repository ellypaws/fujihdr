package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"fujihdr/pkg/library"
	"fujihdr/pkg/photo"
)

func (s *Server) fitColors(w http.ResponseWriter, r *http.Request) {
	if !onComputer(r) || !strings.EqualFold(r.Header.Get("Origin"), requestOrigin(r)) {
		fail(w, 403, "Choose camera colors on this computer.")
		return
	}
	var req struct {
		Folder string `json:"folder"`
		Film   int    `json:"film"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		fail(w, 400, "Choose a folder and film simulation.")
		return
	}
	var pairs []library.Asset
	s.mu.Lock()
	for _, a := range s.assets {
		if _, ok := a.Folders[req.Folder]; ok && a.HasRAW && !a.RAWOnly && a.Shot.FilmCode == req.Film && a.Shot.Film != "" {
			pairs = append(pairs, a.Asset)
		}
	}
	s.mu.Unlock()
	if len(pairs) == 0 {
		fail(w, 400, "Choose a folder with matching camera JPEG and RAF files.")
		return
	}
	fit := photo.NewLookFit()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	for i, a := range pairs {
		if r.Context().Err() != nil || s.ctx.Err() != nil {
			return
		}
		an, err := s.renderer.analysis(r.Context(), a)
		if err == nil && an.Camera.Fuji.FilmMode == req.Film {
			_ = fit.Add(an)
		}
		if enc.Encode(struct {
			Done int `json:"done"`
		}{i + 1}) != nil {
			return
		}
		_ = http.NewResponseController(w).Flush()
	}
	profile, report, err := fit.Finish()
	if err != nil {
		enc.Encode(map[string]string{"error": "These files could not be matched. Try another folder with original JPEG and RAF pairs."})
		return
	}
	enc.Encode(struct {
		Profile []byte           `json:"profile"`
		Report  photo.LookReport `json:"report"`
	}{profile, report})
}

func (s *Server) downloadColors(w http.ResponseWriter, r *http.Request) {
	film, err := strconv.Atoi(r.PathValue("film"))
	data, ok := s.renderer.colors[film]
	if !onComputer(r) || err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%d.look", film))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}
