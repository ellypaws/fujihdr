package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"

	"fujihdr/pkg/lan"
)

const (
	sessionCookie = "fujihdr"
	sessionLife   = 90 * 24 * time.Hour
	// codeLife is how long a pairing code on screen stays usable.
	codeLife = 15 * time.Minute
	// codeReuse is how much life a code needs left to be shown again rather than replaced.
	codeReuse = time.Minute
)

// isDesktop reports whether the request may do what only the browser on this computer may,
// such as pair or remove phones. With Insecure every request may.
func (s *Server) isDesktop(r *http.Request) bool {
	return s.cfg.Insecure || onComputer(r)
}

// onComputer reports whether the request came from a browser on this computer, addressed to
// this computer by its loopback name.
func onComputer(r *http.Request) bool {
	address := url.URL{Host: r.Host}
	host := address.Hostname()
	to := net.ParseIP(host)
	return fromLoopback(r) && !forwarded(r) && (strings.EqualFold(host, "localhost") || to != nil && to.IsLoopback())
}

func fromLoopback(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	from := net.ParseIP(remote)
	return from != nil && from.IsLoopback()
}

// forwarded reports whether a reverse proxy relayed the request. cloudflared and Tailscale
// Funnel connect over loopback, so without this check a visitor from the internet would look
// like the desktop browser.
func forwarded(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "Cf-Connecting-Ip", "X-Real-Ip", "Tailscale-Funnel-Request"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// visitor names where a request came from, for the log.
func visitor(r *http.Request) string {
	if proxied(r) {
		if from, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ","); from != "" {
			return strings.TrimSpace(from)
		}
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// proxied reports whether the request came through a reverse proxy running on this computer.
func proxied(r *http.Request) bool {
	return fromLoopback(r) && forwarded(r)
}

// publicBase checks an address a reverse proxy serves this server at, such as a
// trycloudflare.com or Tailscale Funnel URL, and returns its origin.
func publicBase(address string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || len(u.Host) > 253 {
		return "", errors.New("Enter an HTTPS address such as https://name.trycloudflare.com.")
	}
	return originKey("https", u.Host), nil
}

func originKey(scheme, host string) string {
	if name, port, err := net.SplitHostPort(host); err == nil &&
		(scheme == "https" && port == "443" || scheme == "http" && port == "80") {
		host = name
		if strings.Contains(name, ":") {
			host = "[" + name + "]"
		}
	}
	return scheme + "://" + strings.ToLower(host)
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || proxied(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func requestOrigin(r *http.Request) string {
	if secureRequest(r) {
		return originKey("https", r.Host)
	}
	return originKey("http", r.Host)
}

// device is a paired phone or tablet.
type device struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Paired time.Time `json:"paired"`
	// Key is the SHA-256 of the secret in the device's cookie, so the file alone opens nothing.
	Key string `json:"key"`
}

type devices struct {
	path string

	mu    sync.Mutex
	list  []device
	codes map[string]pairCode
}

type pairCode struct {
	value   string
	expires time.Time
}

func loadDevices(path string) *devices {
	d := new(devices{path: path, codes: make(map[string]pairCode)})
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, &d.list)
	}
	return d
}

func secret(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func keyOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// issue reuses a live code on the same origin so reopening the dialog preserves a shared link.
func (d *devices) issue(origin string) pairCode {
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, code := range d.codes {
		if !time.Now().Before(code.expires) {
			delete(d.codes, key)
		}
	}
	if code := d.codes[origin]; time.Until(code.expires) > codeReuse {
		return code
	}
	code := pairCode{value: secret(16), expires: time.Now().Add(codeLife)}
	d.codes[origin] = code
	return code
}

func (d *devices) valid(origin, code string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.matches(origin, code)
}

func (d *devices) matches(origin, code string) bool {
	current := d.codes[origin]
	return time.Now().Before(current.expires) && subtle.ConstantTimeCompare([]byte(code), []byte(current.value)) == 1
}

// claim spends the codes shown for this pairing and returns a session secret for the new device.
func (d *devices) claim(origin, code, name string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.matches(origin, code) {
		return "", false
	}
	clear(d.codes)
	session := secret(32)
	d.list = append(d.list, device{ID: secret(6), Name: name, Paired: time.Now().UTC(), Key: keyOf(session)})
	saveJSON(d.path, d.list)
	return session, true
}

// find returns the ID of the device holding the request's session cookie.
func (d *devices) find(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false
	}
	key := keyOf(c.Value)
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.list, func(dev device) bool { return dev.Key == key })
	if i < 0 {
		return "", false
	}
	return d.list[i].ID, true
}

func (d *devices) remove(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = slices.DeleteFunc(d.list, func(dev device) bool { return dev.ID == id })
	saveJSON(d.path, d.list)
}

func (d *devices) all() []device {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.list)
}

// deviceName is a short label for a paired device, taken from its browser.
func deviceName(userAgent string) string {
	for _, name := range []string{"iPhone", "iPad", "Android", "Macintosh", "Windows"} {
		if strings.Contains(userAgent, name) {
			return name
		}
	}
	return "Browser"
}

// guard keeps out everything but the desktop browser and paired devices. The Host and Origin
// checks stop a web page elsewhere from reaching the server through this computer's browser.
// A reverse proxy on this computer may relay any public name, so those requests are held to
// the same origin as the name they arrived under.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Insecure {
			next.ServeHTTP(w, r)
			return
		}
		if !proxied(r) && !s.answers(r) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !strings.EqualFold(origin, requestOrigin(r)) {
				http.Error(w, "cross-origin request", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !s.isDesktop(r) && r.URL.Path != "/pair" {
			if _, paired := s.devices.find(r); !paired && !s.isOpenShare(r) {
				http.Error(w, "This device is not paired. Open a pairing link from the computer, or scan its code.", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type pairing struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Size    int    `json:"size"`
	Path    string `json:"path"`
	Address string `json:"address"`
	Open    bool   `json:"open"`
	CanOpen bool   `json:"canOpen"`
}

type shareOrigin struct {
	id, kind, label, base string
	addresses             []net.IP
}

func (s *Server) networkShares(tailscale lan.Tailscale, secure bool) []shareOrigin {
	var shares []shareOrigin
	port := strconv.Itoa(s.cfg.Port)
	for _, adapter := range s.shareInterfaces() {
		if slices.ContainsFunc(tailscale.IPs, adapter.IP.Equal) {
			continue
		}
		base := originKey("http", net.JoinHostPort(adapter.IP.String(), port))
		label := "Home network"
		if len(shares) > 0 {
			label = fmt.Sprintf("%s %s", adapter.Name, adapter.IP)
		}
		shares = append(shares, shareOrigin{base, "lan", label, base, []net.IP{adapter.IP}})
	}
	if ip := s.tailnetIP(tailscale); ip != nil {
		base := originKey("http", net.JoinHostPort(ip.String(), port))
		ips := []net.IP{ip}
		if secure {
			base = originKey("https", net.JoinHostPort(tailscale.Name, strconv.Itoa(s.securePort())))
			ips = slices.DeleteFunc(slices.Clone(tailscale.IPs), func(ip net.IP) bool { return !s.listensOn(ip) })
		}
		shares = append(shares, shareOrigin{"tailnet", "tailnet", "Tailscale", base, ips})
	}
	return shares
}

func (s *Server) isOpenShare(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openShareLocked(r)
}

func (s *Server) openShareLocked(r *http.Request) bool {
	// Match the bound address as well as the URL so a proxy or a different interface cannot
	// inherit access by supplying the Host header of an open share.
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ok && !fromLoopback(r) && !forwarded(r) &&
		slices.ContainsFunc(s.openShares[requestOrigin(r)], addr.IP.Equal)
}

func (s *Server) setShareAccess(w http.ResponseWriter, r *http.Request) {
	if !onComputer(r) || s.cfg.Insecure {
		fail(w, http.StatusForbidden, "sharing is managed from the host computer")
		return
	}
	var req struct {
		Network string `json:"network"`
		Address string `json:"address"`
		Open    bool   `json:"open"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<10)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "Choose a network and try again.")
		return
	}

	if req.Open {
		var tailscale lan.Tailscale
		if req.Network == "tailnet" {
			tailscale, _ = s.refreshTailnet(r.Context())
		}
		s.mu.Lock()
		secure := tailscale.Name != "" && s.tailnetHTTPS == tailscale.Name
		s.mu.Unlock()
		shares := s.networkShares(tailscale, secure)
		index := slices.IndexFunc(shares, func(share shareOrigin) bool { return share.id == req.Network })
		if index < 0 || shares[index].base != req.Address {
			fail(w, http.StatusConflict, "This address changed. Refresh networks and try again.")
			return
		}
		share := shares[index]
		s.mu.Lock()
		if s.openShares == nil {
			s.openShares = make(map[string][]net.IP)
		}
		s.openShares[share.base] = share.addresses
		s.mu.Unlock()
	} else {
		base := req.Address
		s.mu.Lock()
		if _, open := s.openShares[base]; open {
			delete(s.openShares, base)
			s.hub.dropShare(base)
		}
		s.mu.Unlock()
	}
	s.hub.broadcast(message{Type: "network.changed"})
	w.WriteHeader(http.StatusNoContent)
}

type funnelStatus struct {
	State string `json:"state"`
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// refreshTailnet finds the current connection so the dialog can recover after Tailscale reconnects.
func (s *Server) refreshTailnet(ctx context.Context) (lan.Tailscale, bool) {
	ts, ok := lan.FindTailscale(ctx)
	if ctx.Err() != nil {
		return ts, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !ok {
		s.tailnet = nil
	} else if s.tailnet == nil || s.tailnet.Name != ts.Name || !s.tailnet.IP.Equal(ts.IP) {
		s.tailnet = new(tailnet{Name: ts.Name, IP: ts.IP})
	}
	return ts, ok
}

func (s *Server) funnelAction(w http.ResponseWriter, r *http.Request) {
	if !onComputer(r) || s.cfg.Insecure {
		fail(w, http.StatusForbidden, "public sharing requires the desktop and pairing")
		return
	}
	if r.Method == http.MethodDelete {
		s.stopFunnel()
	} else if err := s.startFunnel(); err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) startFunnel() error {
	if s.cfg.Listen.IsLoopback() {
		return errors.New("Choose a network in Sharing settings before starting a public link.")
	}
	if s.cfg.Insecure {
		return errors.New("public sharing requires pairing")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.funnelDone != nil {
		return nil
	}
	if s.serveCtx == nil || s.serveCtx.Err() != nil {
		return errors.New("FujiHDR is closing")
	}
	ctx, cancel := context.WithCancel(s.serveCtx)
	s.cancelFunnel, s.funnelDone = cancel, make(chan struct{})
	s.funnel = funnelStatus{State: "starting"}
	go func() {
		defer cancel()
		s.hub.broadcast(message{Type: "network.changed"})
		err := s.runFunnel(ctx)
		s.mu.Lock()
		if ctx.Err() == nil && err != nil {
			s.funnel = funnelStatus{State: "error", Error: err.Error()}
			slog.Warn("funnel", "err", err)
		} else {
			s.funnel = funnelStatus{State: "off"}
		}
		close(s.funnelDone)
		s.cancelFunnel, s.funnelDone = nil, nil
		s.mu.Unlock()
		s.hub.broadcast(message{Type: "network.changed"})
	}()
	return nil
}

func (s *Server) stopFunnel() <-chan struct{} {
	s.mu.Lock()
	done := s.funnelDone
	if done != nil {
		s.funnel = funnelStatus{State: "stopping"}
		s.cancelFunnel()
	}
	s.mu.Unlock()
	if done != nil {
		s.hub.broadcast(message{Type: "network.changed"})
	}
	return done
}

func (s *Server) runFunnel(ctx context.Context) error {
	ts, ok := s.refreshTailnet(ctx)
	if !ok {
		return errors.New("connect this computer to Tailscale first")
	}
	if !ts.CanCert {
		return errors.New("enable HTTPS certificates in the Tailscale admin console to use Funnel")
	}

	// A separate loopback listener closes public connections when sharing stops and never grants
	// desktop privileges, even if proxy headers are missing.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	app := s.routes()
	backend := new(http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			base := s.funnel.URL
			s.mu.Unlock()
			if !proxied(r) || base == "" || !strings.EqualFold(requestOrigin(r), base) {
				http.Error(w, "public sharing is unavailable", http.StatusServiceUnavailable)
				return
			}
			app.ServeHTTP(w, r)
		}),
	})
	go func() { _ = backend.Serve(listener) }()
	defer backend.Close()
	cancelClose := context.AfterFunc(ctx, func() { _ = backend.Close() })
	defer cancelClose()

	return lan.Funnel(ctx, ts.Name, "http://"+listener.Addr().String(), func(base string) {
		s.mu.Lock()
		if ctx.Err() == nil {
			s.funnel = funnelStatus{State: "on", URL: base}
		}
		s.mu.Unlock()
		if ctx.Err() == nil {
			s.hub.broadcast(message{Type: "network.changed"})
		}
	})
}

// pair lists direct links in open access mode and issues pairing codes otherwise.
func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if !s.isDesktop(r) {
		fail(w, http.StatusForbidden, "phones are paired from the computer")
		return
	}
	var req struct {
		Public string `json:"public"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	public, proxyError := "", ""
	if req.Public != "" && !s.cfg.Insecure {
		base, err := publicBase(req.Public)
		if err != nil {
			proxyError = err.Error()
		} else {
			public = base
		}
	}

	var tailscale lan.Tailscale
	var connected bool
	if !s.cfg.Insecure || s.cfg.TailscaleHTTPS {
		tailscale, connected = s.refreshTailnet(r.Context())
	}
	s.mu.Lock()
	secure := tailscale.Name != "" && s.tailnetHTTPS == tailscale.Name
	funnel := s.funnel
	s.mu.Unlock()
	switch {
	case s.cfg.Listen.IsLoopback():
		funnel = funnelStatus{State: "unavailable", Error: "Open Settings and choose a network under Sharing."}
	case s.cfg.Insecure:
		funnel = funnelStatus{State: "unavailable", Error: "Public sharing requires pairing."}
	case funnel.State == "" || funnel.State == "off":
		switch {
		case !connected:
			funnel = funnelStatus{State: "unavailable", Error: "Connect this computer to Tailscale to publish."}
		case !tailscale.CanCert:
			funnel = funnelStatus{State: "unavailable", Error: "Enable HTTPS certificates in the Tailscale admin console to publish."}
		default:
			funnel = funnelStatus{State: "off"}
		}
	}

	origins := s.networkShares(tailscale, secure)
	if funnel.State == "on" {
		origins = append(origins, shareOrigin{id: "funnel", kind: "funnel", label: "Public with Tailscale", base: funnel.URL})
	}
	if public != "" && !slices.ContainsFunc(origins, func(origin shareOrigin) bool { return origin.base == public }) {
		origins = append(origins, shareOrigin{id: "proxy", kind: "proxy", label: "Custom public link", base: public})
	}
	options := make([]pairing, 0, len(origins))
	var expires *time.Time
	for _, o := range origins {
		s.mu.Lock()
		_, open := s.openShares[o.base]
		s.mu.Unlock()
		open = open || s.cfg.Insecure
		link := o.base
		if !open {
			code := s.devices.issue(o.base)
			if expires == nil || code.expires.Before(*expires) {
				expires = &code.expires
			}
			link += "/pair?t=" + code.value
		}
		size, path, err := qrPath(link)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		options = append(options, pairing{
			ID: o.id, Kind: o.kind, Label: o.label, URL: link, Size: size, Path: path,
			Address: o.base, Open: open, CanOpen: len(o.addresses) > 0 && !s.cfg.Insecure,
		})
	}
	reply(w, map[string]any{"options": options, "expires": expires, "funnel": funnel, "canUseProxy": !s.cfg.Insecure, "proxyError": proxyError})
}

// qrPath encodes text as a QR code without a quiet zone.
func qrPath(text string) (size int, path string, err error) {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return 0, "", err
	}
	q.DisableBorder = true
	var b strings.Builder
	rows := q.Bitmap()
	for y, row := range rows {
		for x := 0; x < len(row); x++ {
			if !row[x] {
				continue
			}
			start := x
			for x+1 < len(row) && row[x+1] {
				x++
			}
			run := x - start + 1
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start, y, run, run)
		}
	}
	return len(rows), b.String(), nil
}

// pairPage asks for a tap before a pairing code is spent. Chat apps fetch a link to preview
// it, and spending the code on that fetch would leave the person it was sent to locked out.
var pairPage = template.Must(template.New("pair").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex">
<title>FujiHDR</title>
<style>
body { display: grid; place-items: center; min-height: 100svh; margin: 0; font: 15px system-ui, sans-serif; }
button { height: 44px; padding: 0 20px; border: 1px solid; border-radius: 6px; background: none; color: inherit; font: inherit; cursor: pointer; }
</style>
<form method="post" action="/pair">
<input type="hidden" name="t" value="{{.}}">
<button type="submit">Open FujiHDR</button>
</form>
</html>
`))

// claim is where a pairing link leads. Opening it shows pairPage, and its POST trades the code
// for a session cookie.
func (s *Server) claim(w http.ResponseWriter, r *http.Request) {
	if _, paired := s.devices.find(r); paired || s.isDesktop(r) || s.isOpenShare(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	const expired = "This pairing link has expired or was already used. Ask for a new one."
	if r.Method == http.MethodGet {
		code := r.URL.Query().Get("t")
		if !s.devices.valid(requestOrigin(r), code) {
			http.Error(w, expired, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		pairPage.Execute(w, code)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	session, ok := s.devices.claim(requestOrigin(r), r.PostFormValue("t"), deviceName(r.UserAgent()))
	if !ok {
		http.Error(w, expired, http.StatusForbidden)
		return
	}
	http.SetCookie(w, new(http.Cookie{
		Name:     sessionCookie,
		Value:    session,
		Path:     "/",
		MaxAge:   int(sessionLife.Seconds()),
		HttpOnly: true,
		Secure:   secureRequest(r),
		SameSite: http.SameSiteLaxMode,
	}))
	s.hub.broadcast(message{Type: "devices.changed"})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type pairedDevice struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Paired time.Time `json:"paired"`
	// Connected is true while the device has the app open.
	Connected bool `json:"connected"`
}

func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	if !s.isDesktop(r) {
		fail(w, http.StatusForbidden, "devices are managed from the computer")
		return
	}
	connected := s.hub.devices()
	out := []pairedDevice{}
	for _, d := range s.devices.all() {
		out = append(out, pairedDevice{ID: d.ID, Name: d.Name, Paired: d.Paired, Connected: connected[d.ID]})
	}
	reply(w, out)
}

func (s *Server) removeDevice(w http.ResponseWriter, r *http.Request) {
	if !s.isDesktop(r) {
		fail(w, http.StatusForbidden, "devices are managed from the computer")
		return
	}
	id := r.PathValue("id")
	s.devices.remove(id)
	s.hub.drop(id)
	s.hub.broadcast(message{Type: "devices.changed"})
	w.WriteHeader(http.StatusNoContent)
}
