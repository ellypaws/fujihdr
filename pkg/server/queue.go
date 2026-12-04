package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	waiting = "waiting"
	running = "running"
	done    = "done"
	failed  = "failed"
	skipped = "skipped"
)

// job is one photograph's place in the queue.
type job struct {
	// ID is the photograph's.
	ID string `json:"id"`
	// State is "waiting", "running", "done", "failed" or "skipped".
	State string `json:"state"`
	// Export is true when the rendering is also written into the export folder.
	Export bool `json:"export"`
	// Error says why a failed job failed.
	Error string `json:"error,omitempty"`
	// Seconds is how long a finished job ran.
	Seconds float64 `json:"seconds,omitempty"`
	// File is where the photograph was exported, under the export folder.
	File string `json:"file,omitempty"`
}

// queue is the photographs being rendered or exported, in the order they run.
type queue struct {
	Jobs   []*job `json:"jobs"`
	Paused bool   `json:"paused"`
}

// settings are the choices every export and download follows.
type settings struct {
	// Concurrency is how many queued photographs are worked on at once.
	Concurrency int `json:"concurrency"`
	// Format is "heic" or "jpeg".
	Format string `json:"format"`
	// Folder is where exports are written.
	Folder string `json:"folder"`
	// Pattern names an exported file under the export folder, without its extension. {name},
	// {date} and {film} stand for the photograph's file name, capture date and film
	// simulation, and a slash starts a folder.
	Pattern string `json:"pattern"`
	// Library is the folder the photographs are read from, with its subfolders.
	Library string `json:"library"`
}

func (s *Server) queueFile() string {
	return filepath.Join(s.cfg.Data, "queue.json")
}

func (s *Server) settingsFile() string {
	return filepath.Join(s.cfg.Data, "settings.json")
}

// restore loads the settings and the queue a previous run left behind. Work that was in
// flight when that run ended starts again once the library has been scanned.
func (s *Server) restore() {
	full := func(dir string) string {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	s.settings = settings{
		Concurrency: min(s.renderer.widest(), 4),
		Format:      "heic",
		Folder:      full(s.cfg.Export),
		Pattern:     "{date}/{name}",
		Library:     full("samples"),
	}
	if data, err := os.ReadFile(s.settingsFile()); err == nil {
		saved := s.settings
		if json.Unmarshal(data, &saved) == nil && s.check(saved) == nil {
			s.settings = saved
		}
	}
	if s.cfg.Library != "" && full(s.cfg.Library) != s.settings.Library {
		s.settings.Library = full(s.cfg.Library)
		saveJSON(s.settingsFile(), s.settings)
	}
	if data, err := os.ReadFile(s.queueFile()); err == nil {
		json.Unmarshal(data, &s.queue)
	}
	s.queue.Jobs = slices.DeleteFunc(s.queue.Jobs, func(j *job) bool { return j == nil })
	if s.queue.Jobs == nil {
		// An empty queue reaches the browser as a list.
		s.queue.Jobs = []*job{}
	}
	for _, j := range s.queue.Jobs {
		if j.State == running {
			j.State = waiting
		}
	}
}

// check reports what is wrong with settings a client sent.
func (s *Server) check(c settings) error {
	if c.Concurrency < 1 || c.Concurrency > s.renderer.widest() {
		return errors.New("that many photographs cannot be worked on at once")
	}
	if c.Format != "heic" && c.Format != "jpeg" {
		return errors.New("unknown format")
	}
	if !filepath.IsAbs(c.Folder) {
		return errors.New("the export folder must be a full path")
	}
	if !filepath.IsAbs(c.Library) {
		return errors.New("the library folder must be a full path")
	}
	if !strings.Contains(c.Pattern, "{name}") {
		return errors.New("the file name must include {name}, or photographs would overwrite each other")
	}
	rest := strings.NewReplacer("{name}", "", "{date}", "", "{film}", "").Replace(c.Pattern)
	if strings.ContainsAny(rest, `{}<>:"\|?*`) {
		return errors.New(`the file name can hold {name}, {date} and {film}, and none of < > : " \ | ? *`)
	}
	for part := range strings.SplitSeq(c.Pattern, "/") {
		if strings.Trim(part, ". ") == "" {
			return errors.New("each folder in the file name needs a name")
		}
	}
	return nil
}

// fileName fills an export pattern in for a photograph. The result is a path with forward
// slashes, one folder deep for each slash in the pattern.
func fileName(pattern string, a *asset) string {
	fill := strings.NewReplacer(
		"{name}", a.Name,
		"{date}", a.Captured.Format(time.DateOnly),
		"{film}", a.Shot.Film,
	)
	parts := strings.Split(pattern, "/")
	for i, part := range parts {
		part = strings.Map(func(r rune) rune {
			if strings.ContainsRune(`<>:"/\|?*`, r) {
				return '-'
			}
			return r
		}, fill.Replace(part))
		// Windows drops the dots and spaces a name ends with, and a name of dots alone would
		// climb out of the export folder.
		parts[i] = strings.Trim(part, ". ")
	}
	return path.Join(parts...)
}

// pump starts waiting jobs while there is room. The caller holds s.mu.
func (s *Server) pump() {
	if s.queue.Paused {
		return
	}
	for _, j := range s.queue.Jobs {
		if s.working >= s.settings.Concurrency {
			return
		}
		// A photograph on a card that is out waits for the card.
		if j.State != waiting || s.byID[j.ID] == nil {
			continue
		}
		j.State = running
		s.working++
		s.hub.broadcast(message{Type: "queue.job", Job: j})
		go s.work(j)
	}
}

// work renders one queued photograph with its current recipe and, for an export, writes the
// result into the export folder.
func (s *Server) work(j *job) {
	start := time.Now()
	s.mu.Lock()
	a := s.byID[j.ID]
	if a == nil {
		s.working--
		j.State, j.Error = failed, "the photograph is no longer in the library"
		s.hub.broadcast(message{Type: "queue.job", Job: j})
		s.pump()
		saveJSON(s.queueFile(), s.queue)
		s.mu.Unlock()
		return
	}
	turn, recipe := a.asked, a.Recipe
	export, chosen, at := j.Export, s.settings, s.geotags.of(a)
	s.mu.Unlock()

	out, err := s.renderer.render(s.ctx, a.Asset, recipe, false)
	if s.ctx.Err() != nil {
		return
	}
	s.settle(a, turn, recipe, out, err, false)
	var file string
	if err == nil && export {
		file, err = s.export(a, out, chosen, at)
		if s.ctx.Err() != nil {
			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.working--
	j.State, j.Error, j.File, j.Seconds = done, "", file, time.Since(start).Seconds()
	if err != nil {
		j.State, j.Error = failed, err.Error()
	}
	s.hub.broadcast(message{Type: "queue.job", Job: j})
	s.pump()
	saveJSON(s.queueFile(), s.queue)
}

// export writes a rendering into the export folder and returns the file's path under it.
// Extensions are capitals, as on Apple's devices. With a place, the file records it.
func (s *Server) export(a *asset, out *rendering, chosen settings, at *place) (string, error) {
	ext := ".JPG"
	if chosen.Format == "heic" {
		ext = ".HEIC"
	}
	name := fileName(chosen.Pattern, a) + ext
	dst := filepath.Join(chosen.Folder, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if chosen.Format != "heic" {
		return name, copyFile(s.renderer.file(a.ID, out.Hash), dst, at)
	}
	// The HEIC is made with the place in it, and moved so that the export is its only copy.
	src, err := s.renderer.heic(s.ctx, a.ID, out.Hash, at)
	if err != nil {
		return "", err
	}
	if os.Rename(src, dst) == nil {
		return name, nil
	}
	// A rename cannot cross drives, or move a file a device is downloading.
	if err := copyFile(src, dst, nil); err != nil {
		return "", err
	}
	os.Remove(src)
	return name, nil
}

// changed saves the queue and sends all of it. The caller holds s.mu, as for every queue
// message, which keeps them in the order the queue changed.
func (s *Server) changed() {
	saveJSON(s.queueFile(), s.queue)
	s.hub.broadcast(message{Type: "queue", Queue: &s.queue})
}

// enqueue adds photographs to the queue: the ones named, or every one that can be rendered
// and is not skipped. Without export, photographs that already have a rendering are left out.
func (s *Server) enqueue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []string `json:"ids"`
		Export bool     `json:"export"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A new batch takes the place of the finished one.
	s.queue.Jobs = slices.DeleteFunc(s.queue.Jobs, func(j *job) bool { return j.State != waiting && j.State != running })
	queued := map[string]*job{}
	for _, j := range s.queue.Jobs {
		queued[j.ID] = j
	}
	for _, a := range s.assets {
		if !a.HasRAW || a.Problem != "" || (!req.Export && a.HDR != nil) {
			continue
		}
		if req.IDs == nil && a.Skip || req.IDs != nil && !slices.Contains(req.IDs, a.ID) {
			continue
		}
		if j := queued[a.ID]; j != nil {
			j.Export = j.Export || (req.Export && j.State == waiting)
			continue
		}
		s.queue.Jobs = append(s.queue.Jobs, new(job{ID: a.ID, State: waiting, Export: req.Export}))
	}
	s.pump()
	s.changed()
	w.WriteHeader(http.StatusAccepted)
}

// pause holds or releases the queue. Photographs already being worked on finish either way.
func (s *Server) pause(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.queue.Paused = paused
		s.pump()
		s.changed()
		w.WriteHeader(http.StatusNoContent)
	}
}

// clear empties the queue of everything that is not being worked on.
func (s *Server) clear(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue.Jobs = slices.DeleteFunc(s.queue.Jobs, func(j *job) bool { return j.State != running })
	s.queue.Paused = false
	s.changed()
	w.WriteHeader(http.StatusNoContent)
}

// move takes a job from one of the given states to another: waiting to skipped, or failed
// and skipped back to waiting.
func (s *Server) move(to string, from ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.queue.Jobs, func(j *job) bool { return j.ID == r.PathValue("id") })
		if i < 0 || !slices.Contains(from, s.queue.Jobs[i].State) {
			fail(w, http.StatusConflict, "that photograph is not in a state to do this")
			return
		}
		j := s.queue.Jobs[i]
		j.State, j.Error, j.Seconds, j.File = to, "", 0, ""
		s.hub.broadcast(message{Type: "queue.job", Job: j})
		s.pump()
		saveJSON(s.queueFile(), s.queue)
		w.WriteHeader(http.StatusNoContent)
	}
}

// configure replaces the settings. Which folders are read and written and what files are
// called is the computer's to decide, so only its own browser may change those.
func (s *Server) configure(w http.ResponseWriter, r *http.Request) {
	var next settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&next); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	next.Folder = filepath.Clean(strings.TrimSpace(next.Folder))
	next.Library = filepath.Clean(strings.TrimSpace(next.Library))
	next.Pattern = strings.ReplaceAll(strings.TrimSpace(next.Pattern), `\`, "/")
	if err := s.check(next); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	was := s.settings
	if (next.Folder != was.Folder || next.Pattern != was.Pattern || next.Library != was.Library) && !isDesktop(r) {
		s.mu.Unlock()
		fail(w, http.StatusForbidden, "folders and the file name are set on the computer")
		return
	}
	if next.Folder != was.Folder {
		if err := os.MkdirAll(next.Folder, 0o755); err != nil {
			s.mu.Unlock()
			fail(w, http.StatusBadRequest, "that folder cannot be created")
			return
		}
	}
	s.settings = next
	saveJSON(s.settingsFile(), next)
	s.hub.broadcast(message{Type: "settings", Settings: &next})
	s.pump()
	s.mu.Unlock()
	if next.Library != was.Library {
		s.sync()
	}
	w.WriteHeader(http.StatusNoContent)
}

// reveal opens the export folder in Explorer on the computer.
func (s *Server) reveal(w http.ResponseWriter, r *http.Request) {
	if !isDesktop(r) {
		fail(w, http.StatusForbidden, "the export folder is on the computer")
		return
	}
	s.mu.Lock()
	folder := s.settings.Folder
	s.mu.Unlock()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := exec.Command("explorer", folder).Start(); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
