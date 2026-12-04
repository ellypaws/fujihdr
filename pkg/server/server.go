// Package server is the one process that owns the library, the render queue and the state
// that the desktop browser and paired phones share.
package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"fujihdr/pkg/lan"
	"fujihdr/pkg/library"
	"fujihdr/pkg/photo"
	"fujihdr/pkg/worker"
)

type Config struct {
	// Library is the folder of camera JPEGs and RAW files, read with its subfolders. Empty
	// keeps the folder last chosen in the app.
	Library string
	// Data holds rendered files, thumbnails and paired devices.
	Data string
	// Export is the folder batch exports are written into.
	Export string
	Port   int
	// TailscaleHTTPS asks Tailscale for a certificate for this machine's tailnet name. Issuing
	// one records that name in the public Certificate Transparency logs.
	TailscaleHTTPS bool
	Web            fs.FS
	Worker         worker.Worker
}

type Server struct {
	cfg      Config
	ctx      context.Context
	renderer *renderer
	devices  *devices
	hub      *hub

	// scanning serialises library scans. scanned marks the scan the photographs came from.
	scanning sync.Mutex
	scanned  string

	mu sync.Mutex
	// assets are in the order they were taken. Both it and byID are replaced whole when the
	// library changes, never altered in place.
	assets []*asset
	byID   map[string]*asset
	// libraryErr says why the library folder could not be read.
	libraryErr string
	// recipes holds every recipe that differs from the default one, by photograph.
	recipes map[string]photo.Recipe
	geotags geotags
	// skips holds every photograph whose Skip differs from what was detected for it.
	skips map[string]bool
	view  view
	queue queue
	// working counts the queued photographs being worked on.
	working  int
	settings settings
	// tailnet is how the server is reached over Tailscale, nil when Tailscale is not running.
	tailnet *tailnet
}

// asset is a photograph and what has been made from it.
type asset struct {
	library.Asset
	// Day is the day the photograph was taken on the camera's clock, as 2006-01-02.
	Day string `json:"day"`
	// Shot is how the camera was set, read once from the JPEG.
	Shot photo.Shot `json:"shot"`
	// Black is true when the photograph was found to be black all over.
	Black bool `json:"black"`
	// Skip leaves the photograph out of everything done to many at once. It starts as Black.
	Skip   bool         `json:"skip"`
	Recipe photo.Recipe `json:"recipe"`
	// HDR is the rendered file for Recipe, nil until one exists.
	HDR *rendering `json:"hdr"`
	// Problem says why the photograph could not be rendered.
	Problem string `json:"problem,omitempty"`
	// Refining is true while HDR is the quick version of Recipe and the full one is being made.
	Refining bool `json:"refining,omitempty"`

	// asked counts recipe requests, so a slow render of an older recipe never replaces a newer one.
	asked int
}

// view is what the linked devices show: the photograph one of them last opened.
type view struct {
	AssetID string `json:"assetId"`
	// Mode is "hdr" or "sdr".
	Mode string `json:"mode"`
	Rev  int    `json:"rev"`
}

type tailnet struct {
	// Name is this machine's MagicDNS name.
	Name string
	IP   net.IP
	// Secure is true once the HTTPS listener holds a certificate for Name.
	Secure bool
}

// New loads what earlier runs saved and scans the library. Work started later stops when ctx ends.
func New(ctx context.Context, cfg Config) (*Server, error) {
	for _, dir := range []string{"thumbs", "derivatives", "scratch"} {
		if err := os.MkdirAll(filepath.Join(cfg.Data, dir), 0o755); err != nil {
			return nil, err
		}
	}
	s := new(Server{
		cfg:      cfg,
		ctx:      ctx,
		renderer: newRenderer(ctx, cfg.Worker, cfg.Data),
		devices:  loadDevices(filepath.Join(cfg.Data, "devices.json")),
		hub:      new(hub{clients: map[*client]struct{}{}}),
		byID:     map[string]*asset{},
		recipes:  map[string]photo.Recipe{},
		skips:    map[string]bool{},
		view:     view{Mode: "hdr"},
	})
	if data, err := os.ReadFile(s.recipesFile()); err == nil {
		json.Unmarshal(data, &s.recipes)
	}
	if data, err := os.ReadFile(s.skipsFile()); err == nil {
		json.Unmarshal(data, &s.skips)
	}
	if data, err := os.ReadFile(s.geotagsFile()); err == nil {
		json.Unmarshal(data, &s.geotags)
	}
	// Empty ones reach the browser as a list and as objects.
	s.geotags.Places = append([]place{}, s.geotags.Places...)
	if s.geotags.Days == nil {
		s.geotags.Days = map[string]string{}
	}
	if s.geotags.Photos == nil {
		s.geotags.Photos = map[string]string{}
	}
	s.restore()
	s.sync()
	go s.watch()
	return s, nil
}

// Library is the folder the photographs are read from.
func (s *Server) Library() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.Library
}

// watch keeps the photographs in line with the library folder. It looks again every few
// seconds instead of holding a watch on the folder, which would keep a memory card from
// being ejected.
func (s *Server) watch() {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			s.sync()
		}
	}
}

// sync scans the library folder and, when it differs from the last scan, replaces the
// photographs. One that is unchanged keeps everything known about it.
func (s *Server) sync() {
	s.scanning.Lock()
	defer s.scanning.Unlock()
	s.mu.Lock()
	root, known := s.settings.Library, s.byID
	s.mu.Unlock()

	found, err := library.Scan(root)
	mark := sha256.New()
	fmt.Fprintf(mark, "%s\x00%v\x00", root, err)
	for _, a := range found {
		fmt.Fprintf(mark, "%s\x00%s\x00%d\x00%d\x00", a.ID, a.RAF, a.Size, a.Modified.UnixNano())
	}
	scanned := hex.EncodeToString(mark.Sum(nil))
	if scanned == s.scanned {
		return
	}
	s.scanned = scanned

	next := make([]*asset, 0, len(found))
	var fresh []*asset
	for _, a := range found {
		st := known[a.ID]
		if st == nil || st.JPEG != a.JPEG || st.RAF != a.RAF || st.Size != a.Size || !st.Modified.Equal(a.Modified) {
			st = new(asset{Asset: a, Recipe: photo.DefaultRecipe()})
			fresh = append(fresh, st)
		}
		next = append(next, st)
	}
	s.mu.Lock()
	for _, st := range fresh {
		if r, ok := s.recipes[st.ID]; ok && r.Validate() == nil {
			st.Recipe = r
		}
	}
	s.mu.Unlock()
	// Each read is a small one from the head of a file, so many can share a slow card.
	slots := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for _, st := range fresh {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			facts, _ := photo.ReadFacts(st.JPEG)
			st.Shot, st.Black = facts.Shot, facts.Black
			if !facts.Taken.IsZero() {
				st.Captured = facts.Taken
			}
			st.Day = st.Captured.Format(time.DateOnly)
			if st.HasRAW {
				st.HDR = s.renderer.cached(st.Asset, st.Recipe)
			}
		})
	}
	wg.Wait()
	slices.SortStableFunc(next, func(a, b *asset) int { return a.Captured.Compare(b.Captured) })
	byID := make(map[string]*asset, len(next))
	for _, st := range next {
		byID[st.ID] = st
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range fresh {
		st.Skip = st.Black
		if chosen, ok := s.skips[st.ID]; ok {
			st.Skip = chosen
		}
	}
	s.assets, s.byID, s.libraryErr = next, byID, ""
	if err != nil {
		slog.Warn("scan library", "folder", root, "err", err)
		s.libraryErr = fmt.Sprintf("The library folder %s cannot be read.", root)
	} else {
		// With the folder unreadable the queue is left alone, so pulling a card loses none of it.
		s.queue.Jobs = slices.DeleteFunc(s.queue.Jobs, func(j *job) bool { return j.State != running && byID[j.ID] == nil })
		saveJSON(s.queueFile(), s.queue)
	}
	slog.Info("library", "folder", root, "photographs", len(next))
	s.hub.broadcast(message{Type: "library.changed"})
	s.pump()
}

func (s *Server) recipesFile() string {
	return filepath.Join(s.cfg.Data, "recipes.json")
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/snapshot", s.snapshot)
	mux.HandleFunc("GET /api/v1/assets/{id}/thumb", s.thumb)
	mux.HandleFunc("GET /api/v1/assets/{id}/original", s.original)
	mux.HandleFunc("GET /api/v1/assets/{id}/hdr/{hash}", s.hdr)
	mux.HandleFunc("POST /api/v1/assets/{id}/render", s.render)
	mux.HandleFunc("PUT /api/v1/assets/{id}/skip", s.skip)
	mux.HandleFunc("POST /api/v1/places", s.savePlace)
	mux.HandleFunc("DELETE /api/v1/places/{id}", s.removePlace)
	mux.HandleFunc("PUT /api/v1/geotags", s.tag)
	mux.HandleFunc("POST /api/v1/queue", s.enqueue)
	mux.HandleFunc("DELETE /api/v1/queue", s.clear)
	mux.HandleFunc("POST /api/v1/queue/pause", s.pause(true))
	mux.HandleFunc("POST /api/v1/queue/resume", s.pause(false))
	mux.HandleFunc("POST /api/v1/queue/jobs/{id}/skip", s.move(skipped, waiting))
	mux.HandleFunc("POST /api/v1/queue/jobs/{id}/retry", s.move(waiting, failed, skipped))
	mux.HandleFunc("PUT /api/v1/settings", s.configure)
	mux.HandleFunc("POST /api/v1/export/reveal", s.reveal)
	mux.HandleFunc("POST /api/v1/folders", s.folders)
	mux.HandleFunc("POST /api/v1/pair", s.pair)
	mux.HandleFunc("GET /api/v1/devices", s.listDevices)
	mux.HandleFunc("DELETE /api/v1/devices/{id}", s.removeDevice)
	mux.HandleFunc("GET /api/v1/ws", s.socket)
	mux.HandleFunc("GET /pair", s.claim)
	mux.HandleFunc("GET /", s.static)
	return s.guard(mux)
}

// securePort is where HTTPS is served, beside the plain port.
func (s *Server) securePort() int {
	return s.cfg.Port + 1
}

// answers reports whether host is a name this server is reached by. An address typed as
// numbers always is. A name is only when it is this computer's own, which keeps out a page
// elsewhere whose name was pointed at this computer.
func (s *Server) answers(host string) bool {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if port != strconv.Itoa(s.cfg.Port) && port != strconv.Itoa(s.securePort()) {
		return false
	}
	if name == "localhost" || net.ParseIP(name) != nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tailnet != nil && strings.EqualFold(name, s.tailnet.Name)
}

// Run serves on every network interface until ctx ends, so the server stays reachable when
// this computer moves between networks.
func (s *Server) Run(ctx context.Context) error {
	handler := s.routes()
	errs := make(chan error, 2)
	var mu sync.Mutex
	var servers []*http.Server
	serve := func(port int, secure *tls.Config) error {
		addr := net.JoinHostPort("", strconv.Itoa(port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		srv := new(http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, TLSConfig: secure})
		mu.Lock()
		servers = append(servers, srv)
		mu.Unlock()
		slog.Info("listening", "addr", addr, "tls", secure != nil)
		go func() {
			if secure != nil {
				errs <- srv.ServeTLS(ln, "", "")
			} else {
				errs <- srv.Serve(ln)
			}
		}()
		return nil
	}

	if err := serve(s.cfg.Port, nil); err != nil {
		return err
	}

	// Fetching a certificate can take a while the first time, so nothing waits for it.
	go func() {
		ts, ok := lan.FindTailscale(ctx)
		if !ok {
			return
		}
		found := new(tailnet{Name: ts.Name, IP: ts.IP})
		if ts.CanCert && s.cfg.TailscaleHTTPS {
			cert, key, err := lan.Certificate(ctx, ts.Name, s.cfg.Data)
			if err != nil {
				slog.Warn("tailscale certificate, serving plain http on the tailnet", "err", err)
			} else if pair, err := tls.LoadX509KeyPair(cert, key); err != nil {
				slog.Warn("tailscale certificate", "err", err)
			} else if err := serve(s.securePort(), new(tls.Config{Certificates: []tls.Certificate{pair}})); err != nil {
				slog.Warn("listen", "port", s.securePort(), "err", err)
			} else {
				found.Secure = true
			}
		}
		s.mu.Lock()
		s.tailnet = found
		s.mu.Unlock()
	}()

	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	mu.Lock()
	defer mu.Unlock()
	for _, srv := range servers {
		srv.Shutdown(stop)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// URL is where the desktop browser opens the dashboard.
func (s *Server) URL() string {
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(s.cfg.Port))
}

type snapshot struct {
	Assets []*asset `json:"assets"`
	View   view     `json:"view"`
	Queue  queue    `json:"queue"`
	// Desktop is true for the browser on this computer, which may pair phones.
	Desktop  bool     `json:"desktop"`
	Settings settings `json:"settings"`
	// MaxConcurrency is the most photographs the queue can work on at once.
	MaxConcurrency int `json:"maxConcurrency"`
	// LibraryError says why the library folder could not be read.
	LibraryError string  `json:"libraryError,omitempty"`
	Geotags      geotags `json:"geotags"`
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	body, err := json.Marshal(snapshot{
		Assets: s.assets, View: s.view, Queue: s.queue, Desktop: isDesktop(r),
		Settings: s.settings, MaxConcurrency: s.renderer.widest(), LibraryError: s.libraryErr,
		Geotags: s.geotags,
	})
	s.mu.Unlock()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(body)
}

func (s *Server) find(r *http.Request) *asset {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byID[r.PathValue("id")]
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	if a == nil {
		fail(w, http.StatusNotFound, "no such photograph")
		return
	}
	file, err := s.renderer.thumb(r.Context(), a.Asset)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, file)
}

func (s *Server) original(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	if a == nil {
		fail(w, http.StatusNotFound, "no such photograph")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if !r.URL.Query().Has("download") {
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, a.JPEG)
		return
	}
	s.mu.Lock()
	pattern, at := s.settings.Pattern, s.geotags.of(a)
	s.mu.Unlock()
	// The camera's own pixels, under the name a download of its rendering takes. Only a place
	// is added.
	name := path.Base(fileName(pattern, a)) + ".JPG"
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	// The same address gives another file once the place changes.
	w.Header().Set("Cache-Control", "no-store")
	if at == nil {
		http.ServeFile(w, r, a.JPEG)
		return
	}
	data, err := os.ReadFile(a.JPEG)
	if err == nil {
		err = photo.Geotag(data, at.Lat, at.Lon)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (s *Server) hdr(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	hash := r.PathValue("hash")
	if a == nil || !isHash(hash) {
		fail(w, http.StatusNotFound, "no such photograph")
		return
	}
	file := s.renderer.file(a.ID, hash)
	if _, err := os.Stat(file); err != nil {
		fail(w, http.StatusNotFound, "that rendering is gone")
		return
	}
	kind, ext := "image/jpeg", ".JPG"
	if r.URL.Query().Has("download") {
		s.mu.Lock()
		chosen, at := s.settings, s.geotags.of(a)
		s.mu.Unlock()
		// A download has no folders, so it takes the last part of the name.
		name := path.Base(fileName(chosen.Pattern, a))
		// The same address gives another file once the format or the place changes.
		w.Header().Set("Cache-Control", "no-store")
		if chosen.Format == "heic" {
			var err error
			if file, err = s.renderer.heic(r.Context(), a.ID, hash, at); err != nil {
				if r.Context().Err() == nil {
					fail(w, http.StatusInternalServerError, err.Error())
				}
				return
			}
			kind, ext = "image/heic", ".HEIC"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ext}))
		if at != nil && chosen.Format != "heic" {
			data, err := os.ReadFile(file)
			if err == nil {
				err = photo.Geotag(data, at.Lat, at.Lon)
			}
			if err != nil {
				fail(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", kind)
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
			return
		}
	} else {
		// A rendering never changes under its hash.
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	w.Header().Set("Content-Type", kind)
	http.ServeFile(w, r, file)
}

func (s *Server) render(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	if a == nil {
		fail(w, http.StatusNotFound, "no such photograph")
		return
	}
	var req struct {
		Recipe photo.Recipe `json:"recipe"`
		// Verify also decodes the result with an independent decoder before accepting it.
		Verify bool `json:"verify"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed request")
		return
	}
	if err := req.Recipe.Validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.HasRAW {
		fail(w, http.StatusUnprocessableEntity, "this photograph has no RAW file beside it")
		return
	}
	s.mu.Lock()
	a.asked++
	turn := a.asked
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	// Demosaicing the RAW takes seconds, so a recipe that waits on it shows its quick version
	// first and the full one replaces it.
	if req.Recipe.Develops() && s.renderer.cached(a.Asset, req.Recipe) == nil && !s.renderer.developed(a.Asset) {
		quick := req.Recipe
		quick.Detail = false
		out, err := s.renderer.render(r.Context(), a.Asset, quick, false)
		if r.Context().Err() != nil {
			return
		}
		if err == nil {
			w.Write(s.settle(a, turn, req.Recipe, out, nil, true))
			go s.refine(a, req.Recipe, req.Verify)
			return
		}
	}
	out, err := s.renderer.render(r.Context(), a.Asset, req.Recipe, req.Verify)
	if r.Context().Err() != nil {
		return
	}
	// A photograph that cannot be rendered is still an answer: it carries the reason.
	w.Write(s.settle(a, turn, req.Recipe, out, err, false))
}

// refine replaces the quick rendering of a recipe with the full one, unless the photograph
// has moved on to another recipe by the time each step is done.
func (s *Server) refine(a *asset, recipe photo.Recipe, verify bool) {
	waiting := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return a.Refining && a.Recipe == recipe
	}
	err := s.renderer.develop(s.ctx, a.Asset)
	var out *rendering
	if err == nil && waiting() {
		out, err = s.renderer.render(s.ctx, a.Asset, recipe, verify)
	}
	if s.ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	if !a.Refining || a.Recipe != recipe {
		s.mu.Unlock()
		return
	}
	a.Refining = false
	if err != nil {
		// The quick version stays.
		slog.Warn("refine", "photo", a.Name, "err", err)
	} else {
		a.HDR = out
	}
	body, _ := json.Marshal(a)
	s.mu.Unlock()
	if out != nil {
		s.renderer.prune(a.ID, out.Hash)
	}
	s.hub.broadcast(message{Type: "asset.updated", Asset: body})
}

// settle records the outcome of rendering a with recipe, unless a newer request has been
// made since turn, and returns the photograph as the clients see it. refining marks out as
// the quick version of the recipe.
func (s *Server) settle(a *asset, turn int, recipe photo.Recipe, out *rendering, err error, refining bool) []byte {
	s.mu.Lock()
	current := a.asked == turn
	if current {
		recipeChanged := a.Recipe != recipe
		a.Recipe, a.HDR, a.Problem, a.Refining = recipe, out, "", refining
		if err != nil {
			a.HDR, a.Problem = nil, err.Error()
		}
		if recipeChanged {
			if recipe == photo.DefaultRecipe() {
				delete(s.recipes, a.ID)
			} else {
				s.recipes[a.ID] = recipe
			}
			saveJSON(s.recipesFile(), s.recipes)
		}
	}
	body, _ := json.Marshal(a)
	s.mu.Unlock()
	if !current {
		return body
	}
	if out != nil {
		s.renderer.prune(a.ID, out.Hash)
	}
	s.hub.broadcast(message{Type: "asset.updated", Asset: body})
	return body
}

// copyFile writes src to dst, which appears only once it is complete. With a place, src is a
// JPEG and the copy records the place.
func copyFile(src, dst string, at *place) error {
	var in io.Reader
	if at != nil {
		data, err := os.ReadFile(src)
		if err == nil {
			err = photo.Geotag(data, at.Lat, at.Lon)
		}
		if err != nil {
			return err
		}
		in = bytes.NewReader(data)
	} else {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	partial := dst + ".partial"
	out, err := os.Create(partial)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(partial)
		return err
	}
	return os.Rename(partial, dst)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if _, err := fs.Stat(s.cfg.Web, name); err != nil {
		name = "index.html"
	}
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, s.cfg.Web, name)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func isHash(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// saveJSON replaces path with v in one rename, so a crash never leaves half a file.
func saveJSON(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		slog.Error("encode", "path", path, "err", err)
		return
	}
	tmp := path + ".partial"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		slog.Error("write", "path", path, "err", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.Error("replace", "path", path, "err", err)
	}
}
