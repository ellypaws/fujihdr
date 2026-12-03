package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
)

// isDesktop reports whether the request came from a browser on this computer, addressed to
// this computer by its loopback name. Only that browser may pair or remove phones.
func isDesktop(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		return false
	}
	from, to := net.ParseIP(remote), net.ParseIP(host)
	return from != nil && from.IsLoopback() && (host == "localhost" || to != nil && to.IsLoopback())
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

	mu   sync.Mutex
	list []device
	// code is the pairing code currently on screen. A new one replaces it, and it is spent
	// by the first device that claims it.
	code    string
	expires time.Time
}

func loadDevices(path string) *devices {
	d := new(devices{path: path})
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

func (d *devices) issue() (code string, expires time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.code, d.expires = secret(16), time.Now().Add(codeLife)
	return d.code, d.expires
}

// claim spends the pairing code and returns the session secret for the new device.
func (d *devices) claim(code, name string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if code == "" || code != d.code || time.Now().After(d.expires) {
		return "", false
	}
	d.code = ""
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
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.answers(r.Host) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if u, err := url.Parse(origin); err != nil || !s.answers(u.Host) {
				http.Error(w, "cross-origin request", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !isDesktop(r) && r.URL.Path != "/pair" {
			if _, paired := s.devices.find(r); !paired {
				http.Error(w, "This device is not paired. Scan the code shown on the computer.", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type pairing struct {
	// Label names the network: "Tailscale" or the adapter's name.
	Label string `json:"label"`
	URL   string `json:"url"`
	// Size is the QR code's side in modules, and Path draws its dark modules as an SVG path.
	Size int    `json:"size"`
	Path string `json:"path"`
}

// pair issues a pairing code and returns it as one QR code per network this computer is on
// right now. Tailscale leads when present, since its name stays the same on every network.
func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if !isDesktop(r) {
		fail(w, http.StatusForbidden, "phones are paired from the computer")
		return
	}
	code, expires := s.devices.issue()
	s.mu.Lock()
	ts := s.tailnet
	s.mu.Unlock()
	type origin struct{ label, base string }
	var origins []origin
	if ts != nil {
		base := "http://" + net.JoinHostPort(ts.Name, strconv.Itoa(s.cfg.Port))
		if ts.Secure {
			base = "https://" + net.JoinHostPort(ts.Name, strconv.Itoa(s.securePort()))
		}
		origins = append(origins, origin{"Tailscale", base})
	}
	for _, adapter := range lan.Interfaces() {
		if ts != nil && adapter.IP.Equal(ts.IP) {
			continue
		}
		origins = append(origins, origin{adapter.Name, "http://" + net.JoinHostPort(adapter.IP.String(), strconv.Itoa(s.cfg.Port))})
	}
	options := []pairing{}
	for _, o := range origins {
		link := o.base + "/pair?t=" + code
		size, path, err := qrPath(link)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		options = append(options, pairing{Label: o.label, URL: link, Size: size, Path: path})
	}
	reply(w, map[string]any{"options": options, "expires": expires})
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

// claim is where a pairing QR code leads. It trades the code for a session cookie.
func (s *Server) claim(w http.ResponseWriter, r *http.Request) {
	session, ok := s.devices.claim(r.URL.Query().Get("t"), deviceName(r.UserAgent()))
	if !ok {
		if _, paired := s.devices.find(r); paired || isDesktop(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		http.Error(w, "This code has expired. Open Phone on the computer for a new one.", http.StatusForbidden)
		return
	}
	http.SetCookie(w, new(http.Cookie{
		Name:     sessionCookie,
		Value:    session,
		Path:     "/",
		MaxAge:   int(sessionLife.Seconds()),
		HttpOnly: true,
		Secure:   r.TLS != nil,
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
	if !isDesktop(r) {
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
	if !isDesktop(r) {
		fail(w, http.StatusForbidden, "devices are managed from the computer")
		return
	}
	id := r.PathValue("id")
	s.devices.remove(id)
	s.hub.drop(id)
	s.hub.broadcast(message{Type: "devices.changed"})
	w.WriteHeader(http.StatusNoContent)
}
