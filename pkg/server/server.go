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
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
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
	reopen           bool
	home, exportRoot string
	prefs            preferences
	ready            chan string
	// Libraries replaces the saved library folders when supplied at startup.
	Libraries   []string
	OpenBrowser bool
	Quit        context.CancelFunc
	// Data holds rendered files, thumbnails and paired devices.
	Data string
	// Export is the folder batch exports are written into.
	Export string
	Port   int
	// Listen limits network access to one address or address family. The desktop keeps loopback access.
	Listen netip.Addr
	// TailscaleHTTPS asks Tailscale for a certificate for this machine's tailnet name. Issuing
	// one records that name in the public Certificate Transparency logs.
	TailscaleHTTPS bool
	// Funnel publishes the server on the internet through Tailscale Funnel while it runs.
	Funnel bool
	// Insecure turns off every check: anyone who reaches the server may do all the desktop
	// browser can, without pairing.
	Insecure bool
	Web      fs.FS
	Worker   worker.Worker
}

type Server struct {
	changes  chan change
	next     *change
	started  bool
	cfg      Config
	ctx      context.Context
	renderer *renderer
	devices  *devices
	hub      *hub

	// scanning serialises library scans. scanned marks the scan the photographs came from.
	scanning sync.Mutex
	scanned  string

	mu              sync.Mutex
	subjectProgress subjectProgress
	subjectRun      string
	// assets are in the order they were taken. Both it and byID are replaced whole when the
	// library changes, never altered in place.
	assets        []*asset
	byID          map[string]*asset
	libraryPaths  []string
	libraryRoots  []libraryFolder
	legacyLibrary string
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
	tailnet      *tailnet
	tailnetHTTPS string
	serveCtx     context.Context
	funnel       funnelStatus
	cancelFunnel context.CancelFunc
	funnelDone   chan struct{}
	openShares   map[string][]net.IP
}

// asset is a photograph and what has been made from it.
type asset struct {
	library.Asset
	Version  string            `json:"version"`
	Subjects *subjects         `json:"subjects,omitempty"`
	Folders  map[string]string `json:"folders"`
	Width    int               `json:"width"`
	Height   int               `json:"height"`
	Transfer string            `json:"transfer,omitempty"`
	Codec    string            `json:"codec,omitempty"`
	// Export is the file a movie was exported to, nil when there is none. It is looked for each
	// time the library is sent.
	Export *videoExport `json:"export,omitempty"`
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
}

// New loads what earlier runs saved and scans the library. Work started later stops when ctx ends.
func New(ctx context.Context, cfg Config) (*Server, error) {
	for _, dir := range []string{"thumbs", "derivatives", "scratch"} {
		if err := os.MkdirAll(filepath.Join(cfg.Data, dir), 0o755); err != nil {
			return nil, err
		}
	}
	s := new(Server{
		cfg: cfg, changes: make(chan change),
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

// Library gives the configured folders for the startup log.
func (s *Server) Library() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.libraryPaths, ", ")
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

// sync scans the library folders and, when they differ from the last scan, replaces the
// photographs. One that is unchanged keeps everything known about it.
func (s *Server) sync() {
	s.scanning.Lock()
	defer s.scanning.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	s.scanLibrary()
}

// The caller holds s.scanning so a completed scan cannot publish removed folders.
func (s *Server) scanLibrary() {
	s.mu.Lock()
	roots, known, export := s.libraryPaths, s.byID, s.settings.Folder
	s.mu.Unlock()

	excluded := []string{s.cfg.home, export}
	for _, c := range s.cfg.prefs.Collections {
		excluded = append(excluded, c.Data)
	}
	found, issues := library.ScanRoots(roots, s.legacyLibrary, excluded...)
	mark := sha256.New()
	indexPath := filepath.Join(s.cfg.Data, "subjects.json")
	if info, err := os.Stat(indexPath); err == nil {
		fmt.Fprintf(mark, "%d:%d\x00", info.Size(), info.ModTime().UnixNano())
	}
	for _, root := range roots {
		fmt.Fprintf(mark, "%s\x00%v\x00", root, issues[root])
	}
	for _, a := range found {
		fmt.Fprintf(mark, "%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d\x00%v\x00", a.ID, a.Source, a.RAF, a.Size, a.Modified.UnixNano(), a.RawSize, a.RawModified.UnixNano(), a.Folders)
	}
	scanned := hex.EncodeToString(mark.Sum(nil))
	if scanned == s.scanned {
		return
	}
	s.scanned = scanned
	var index map[string]*subjects
	if data, err := os.ReadFile(indexPath); err == nil {
		if err := json.Unmarshal(data, &index); err != nil {
			slog.Warn("read subject index", "err", err)
			index = nil
		}
	}

	next := make([]*asset, 0, len(found))
	var fresh []*asset
	for _, a := range found {
		st := known[a.ID]
		if st == nil || st.Source != a.Source || st.RAF != a.RAF || st.Size != a.Size || !st.Modified.Equal(a.Modified) ||
			st.RawSize != a.RawSize || !st.RawModified.Equal(a.RawModified) {
			st = new(asset{Asset: a.Asset, Recipe: photo.DefaultRecipe()})
			sum := sha256.Sum256(fmt.Appendf(nil, "%s:%d:%d:%d:%d", a.ID, a.Size, a.Modified.UnixNano(), a.RawSize, a.RawModified.UnixNano()))
			st.Version = hex.EncodeToString(sum[:12])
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
			if st.Video {
				st.probeVideo(s.ctx)
				st.Day = st.Captured.Format(time.DateOnly)
				return
			}
			facts, _ := photo.ReadFacts(st.Source)
			st.Width, st.Height = facts.Width, facts.Height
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
	for i, st := range next {
		st.Folders = found[i].Folders
		st.Subjects = index[st.Version]
	}
	slices.SortFunc(next, func(a, b *asset) int {
		if order := a.Captured.Compare(b.Captured); order != 0 {
			return order
		}
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.ID, b.ID)
	})
	s.assets, s.byID = next, byID
	if s.view.AssetID != "" && byID[s.view.AssetID] == nil {
		s.view.AssetID = ""
		s.view.Rev++
	}
	s.libraryRoots = make([]libraryFolder, 0, len(roots))
	for _, root := range roots {
		err := issues[root]
		if err != nil {
			slog.Warn("scan library", "folder", root, "err", err)
		}
		s.libraryRoots = append(s.libraryRoots, libraryFolder{
			ID: library.FolderID(root), Name: folderName(root), Path: root, Unavailable: err != nil,
		})
	}
	if len(issues) == 0 {
		// Keep missing jobs when a folder is unavailable, such as when a memory card is out.
		s.queue.Jobs = slices.DeleteFunc(s.queue.Jobs, func(j *job) bool { return j.State != running && byID[j.ID] == nil })
		saveJSON(s.queueFile(), s.queue)
	}
	slog.Info("library", "folders", len(roots), "items", len(next))
	s.hub.broadcast(message{Type: "library.changed"})
	s.pump()
}

func (s *Server) recipesFile() string {
	return filepath.Join(s.cfg.Data, "recipes.json")
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/snapshot", s.snapshot)
	mux.HandleFunc("POST /api/v1/film-colors", s.fitColors)
	mux.HandleFunc("GET /api/v1/film-colors/{film}", s.downloadColors)
	mux.HandleFunc("GET /api/v1/preferences", s.preferences)
	mux.HandleFunc("POST /api/v1/preferences", s.preferences)
	mux.HandleFunc("POST /api/v1/quit", func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Quit == nil || !onComputer(r) || !strings.EqualFold(r.Header.Get("Origin"), requestOrigin(r)) {
			fail(w, http.StatusForbidden, "Quit FujiHDR from this computer.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		_ = http.NewResponseController(w).Flush()
		s.cfg.Quit()
	})
	mux.HandleFunc("POST /api/v1/subjects", s.startSubjects)
	mux.HandleFunc("DELETE /api/v1/subjects", s.startSubjects)
	mux.HandleFunc("GET /api/v1/subjects/{run}", s.subjectActive)
	mux.HandleFunc("GET /api/v1/assets/{id}/thumb", s.thumb)
	mux.HandleFunc("GET /api/v1/assets/{id}/video", s.video)
	mux.HandleFunc("GET /api/v1/assets/{id}/export/{hash}", s.exportedVideo)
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
	mux.HandleFunc("POST /api/v1/library-folders", s.changeLibraryFolder)
	mux.HandleFunc("DELETE /api/v1/library-folders/{id}", s.changeLibraryFolder)
	mux.HandleFunc("POST /api/v1/pair", s.pair)
	mux.HandleFunc("PUT /api/v1/share-access", s.setShareAccess)
	mux.HandleFunc("POST /api/v1/funnel", s.funnelAction)
	mux.HandleFunc("DELETE /api/v1/funnel", s.funnelAction)
	mux.HandleFunc("GET /api/v1/devices", s.listDevices)
	mux.HandleFunc("DELETE /api/v1/devices/{id}", s.removeDevice)
	mux.HandleFunc("GET /api/v1/ws", s.socket)
	mux.HandleFunc("GET /pair", s.claim)
	mux.HandleFunc("POST /pair", s.claim)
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
func (s *Server) answers(r *http.Request) bool {
	host := url.URL{Host: r.Host}
	name, port := host.Hostname(), host.Port()
	if port == "" {
		port = "80"
		if secureRequest(r) {
			port = "443"
		}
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

func (s *Server) desktopHost() string { return loopbackHost(s.cfg.Listen) }
func loopbackHost(listen netip.Addr) string {
	if listen.IsLoopback() {
		return listen.String()
	}
	if listen.Is6() {
		return "::1"
	}
	return "127.0.0.1"
}

func (s *Server) listensOn(ip net.IP) bool {
	bind := s.cfg.Listen
	if !bind.IsValid() {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if bind.IsUnspecified() {
		return bind.BitLen() == addr.BitLen()
	}
	return bind == addr
}

func (s *Server) shareInterfaces() []lan.Interface {
	return slices.DeleteFunc(lan.Interfaces(), func(adapter lan.Interface) bool {
		return !s.listensOn(adapter.IP)
	})
}

func (s *Server) tailnetIP(ts lan.Tailscale) net.IP {
	if ts.IP != nil && s.listensOn(ts.IP) {
		return ts.IP
	}
	for _, ip := range ts.IPs {
		if s.listensOn(ip) {
			return ip
		}
	}
	return nil
}

// Run serves until ctx ends. By default it listens on every interface.
func (s *Server) Run(ctx context.Context) error {
	ctx, stopServing := context.WithCancel(ctx)
	defer stopServing()
	s.mu.Lock()
	s.serveCtx = ctx
	s.mu.Unlock()
	handler := s.routes()
	errs := make(chan error, 4)
	var mu sync.Mutex
	var servers []*http.Server
	network, hosts := "tcp", []string{""}
	if bind := s.cfg.Listen; bind.IsValid() {
		network = "tcp4"
		if bind.Is6() {
			network = "tcp6"
		}
		hosts = []string{bind.String()}
		if !bind.IsUnspecified() && !bind.IsLoopback() {
			hosts = append(hosts, s.desktopHost())
		}
	}
	serve := func(port int, secure *tls.Config) error {
		var listeners []net.Listener
		for _, host := range hosts {
			ln, err := net.Listen(network, net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				for _, open := range listeners {
					_ = open.Close()
				}
				return err
			}
			listeners = append(listeners, ln)
		}
		srv := new(http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, TLSConfig: secure})
		mu.Lock()
		if err := ctx.Err(); err != nil {
			mu.Unlock()
			for _, ln := range listeners {
				_ = ln.Close()
			}
			return err
		}
		servers = append(servers, srv)
		mu.Unlock()
		for _, ln := range listeners {
			slog.Info("listening", "addr", ln.Addr(), "tls", secure != nil)
			go func() {
				if secure != nil {
					errs <- srv.ServeTLS(ln, "", "")
				} else {
					errs <- srv.Serve(ln)
				}
			}()
		}
		return nil
	}

	if err := serve(s.cfg.Port, nil); err != nil {
		// Opening the program again after closing the browser tab should
		// take the user back to the running library.
		if s.cfg.OpenBrowser || s.cfg.reopen {
			client := http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			if res, e := client.Head(s.URL()); e == nil {
				res.Body.Close()
				if res.Header.Get("X-FujiHDR") == "desktop" {
					return openOnDesktop(ctx, s.URL()).Run()
				}
			}
		}
		return err
	}
	s.started = true
	if s.cfg.ready != nil {
		s.cfg.ready <- s.URL()
	}
	if s.cfg.Insecure {
		for _, adapter := range s.shareInterfaces() {
			slog.Info("share without pairing", "interface", adapter.Name, "url", originKey("http", net.JoinHostPort(adapter.IP.String(), strconv.Itoa(s.cfg.Port))))
		}
	}
	if s.cfg.OpenBrowser {
		go func() {
			if err := openOnDesktop(ctx, s.URL()).Run(); err != nil {
				slog.Warn("open browser", "err", err)
			}
		}()
	}

	go func() {
		if s.cfg.Insecure && !s.cfg.TailscaleHTTPS {
			return
		}
		ts, ok := s.refreshTailnet(ctx)
		if !ok {
			if s.cfg.Funnel {
				slog.Warn("funnel unavailable", "reason", "Connect this computer to Tailscale first")
			}
			return
		}
		s.hub.broadcast(message{Type: "network.changed"})
		if s.cfg.Funnel {
			if err := s.startFunnel(); err != nil {
				slog.Warn("funnel unavailable", "err", err)
			}
		}
		if !ts.CanCert || !s.cfg.TailscaleHTTPS || s.tailnetIP(ts) == nil {
			return
		}

		cert, key, err := lan.Certificate(ctx, ts.Name, s.cfg.Data)
		if err != nil {
			slog.Warn("tailscale certificate, serving plain http on the tailnet", "err", err)
			return
		}
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			slog.Warn("tailscale certificate", "err", err)
			return
		}
		if err := serve(s.securePort(), new(tls.Config{Certificates: []tls.Certificate{pair}})); err != nil {
			slog.Warn("listen", "port", s.securePort(), "err", err)
			return
		}
		s.mu.Lock()
		s.tailnetHTTPS = ts.Name
		s.mu.Unlock()
		s.hub.broadcast(message{Type: "network.changed"})
	}()

	var err error
	select {
	case <-ctx.Done():
	case err = <-errs:
	case next := <-s.changes:
		s.next = &next
	}
	stopServing()
	funnelDone := s.stopFunnel()
	stop, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	mu.Lock()
	defer mu.Unlock()
	for _, srv := range servers {
		if s.next != nil {
			// Close listeners before rebinding. The settings response stays
			// open until the next instance has an address to return.
			srv.SetKeepAlivesEnabled(false)
			srv.Shutdown(ctx)
		} else {
			srv.Shutdown(stop)
		}
	}
	if funnelDone != nil {
		select {
		case <-funnelDone:
		case <-stop.Done():
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// URL is where the desktop browser opens the dashboard.
func (s *Server) URL() string {
	return "http://" + net.JoinHostPort(s.desktopHost(), strconv.Itoa(s.cfg.Port))
}

type subjects struct {
	Animal  bool    `json:"animal"`
	Person  bool    `json:"person"`
	Clipped float64 `json:"clipped"`
}

type snapshot struct {
	Assets      []*asset `json:"assets"`
	View        view     `json:"view"`
	Queue       queue    `json:"queue"`
	LibraryName string   `json:"libraryName,omitempty"`
	// Desktop is true for a browser that may do what the one on this computer may, such as
	// pair phones.
	Desktop  bool     `json:"desktop"`
	CanQuit  bool     `json:"canQuit"`
	Insecure bool     `json:"insecure"`
	Settings settings `json:"settings"`
	// MaxConcurrency is the most photographs the queue can work on at once.
	MaxConcurrency  int              `json:"maxConcurrency"`
	LibraryFolders  []libraryFolder  `json:"libraryFolders"`
	Geotags         geotags          `json:"geotags"`
	SubjectProgress *subjectProgress `json:"subjectProgress,omitempty"`
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	for _, a := range s.assets {
		a.Export = s.exported(a)
	}
	desktop := s.isDesktop(r)
	roots := s.libraryRoots
	chosen := s.settings
	if !desktop {
		chosen.Folder = ""
		roots = slices.Clone(roots)
		for i := range roots {
			roots[i].Path = ""
		}
	}
	var progress *subjectProgress
	if _, _, ok := subjectRuntimeArchive(); ok && onComputer(r) {
		progress = &s.subjectProgress
	}
	name := ""
	if onComputer(r) {
		name = s.cfg.prefs.current().Name
	}
	body, err := json.Marshal(snapshot{LibraryName: name,
		Assets: s.assets, View: s.view, Queue: s.queue, Desktop: desktop, CanQuit: onComputer(r) && s.cfg.Quit != nil, Insecure: s.cfg.Insecure,
		Settings: chosen, MaxConcurrency: s.renderer.widest(), LibraryFolders: roots,
		Geotags: s.geotags, SubjectProgress: progress,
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
	// An exported movie's poster comes from the export, so it shows the export's grade.
	s.mu.Lock()
	e := s.exported(a)
	if e != nil {
		from := *a
		from.Source = e.path
		a = &from
	}
	s.mu.Unlock()
	file, err := s.renderer.thumb(r.Context(), a)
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
	if a.Video || (a.RAWOnly && r.URL.Query().Has("download")) {
		if a.RAWOnly {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(a.Source)}))
		http.ServeFile(w, r, a.Source)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if a.RAWOnly {
		f, err := os.Open(a.Source)
		if err != nil {
			fail(w, http.StatusNotFound, "Cannot open this photo.")
			return
		}
		defer f.Close()
		preview, err := photo.RAFPreview(f)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, "preview.jpg", a.Modified, preview)
		return
	}
	if !r.URL.Query().Has("download") {
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, a.Source)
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
		http.ServeFile(w, r, a.Source)
		return
	}
	data, err := os.ReadFile(a.Source)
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
	if r.URL.Query().Has("preview") {
		preview, err := s.renderer.preview(r.Context(), a.ID, hash)
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			slog.Warn("gallery preview", "id", a.ID, "err", err)
			w.Header().Set("Cache-Control", "no-store")
		} else {
			file = preview
			w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		}
		w.Header().Set("Content-Type", kind)
		http.ServeFile(w, r, file)
		return
	}
	if r.URL.Query().Has("download") {
		s.mu.Lock()
		chosen, at, recipe := s.settings, s.geotags.of(a), a.Recipe
		s.mu.Unlock()
		// A download can start while the viewer is showing the quick preview.
		// Join the full render even if it finished between the click and this request.
		if recipe.Develops() && !a.RAWOnly {
			quick := recipe
			quick.Detail = false
			if hash == renderHash(s.renderer.version, a.Asset, quick) {
				full, err := s.renderer.render(r.Context(), a.Asset, recipe, chosen.Verify)
				if err != nil {
					fail(w, http.StatusInternalServerError, "Could not finish the full-resolution photo. Try again.")
					return
				}
				hash = full.Hash
				file = s.renderer.file(a.ID, hash)
			}
		}
		if chosen.Verify && hash == renderHash(s.renderer.version, a.Asset, recipe) {
			if _, err := s.renderer.render(r.Context(), a.Asset, recipe, true); err != nil {
				fail(w, http.StatusInternalServerError, "The HDR check failed. Try rendering this photo again.")
				return
			}
		}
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
	if !req.Verify && !a.RAWOnly && req.Recipe.Develops() && s.renderer.cached(a.Asset, req.Recipe) == nil && !s.renderer.developed(a.Asset) {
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
		return s.byID[a.ID] == a && a.Refining && a.Recipe == recipe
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
	if s.byID[a.ID] != a || !a.Refining || a.Recipe != recipe {
		s.mu.Unlock()
		return
	}
	a.Refining = false
	if err != nil {
		a.Problem = "Full resolution failed. Showing a preview"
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
	current := s.byID[a.ID] == a && a.asked == turn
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
	out, err := os.CreateTemp(filepath.Dir(dst), ".fujihdr-*.partial")
	if err != nil {
		return err
	}
	partial := out.Name()
	defer os.Remove(partial)
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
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
		if onComputer(r) {
			w.Header().Set("X-FujiHDR", "desktop")
		}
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
func saveJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		slog.Error("encode", "path", path, "err", err)
		return err
	}
	tmp := path + ".partial"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		slog.Error("write", "path", path, "err", err)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		slog.Error("replace", "path", path, "err", err)
		return err
	}
	return nil
}

func openOnDesktop(ctx context.Context, target string) *exec.Cmd {
	switch runtime.GOOS {
	case "windows":
		if filepath.IsAbs(target) {
			return exec.CommandContext(ctx, "explorer", target)
		}
		return exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		return exec.CommandContext(ctx, "open", target)
	default:
		return exec.CommandContext(ctx, "xdg-open", target)
	}
}
