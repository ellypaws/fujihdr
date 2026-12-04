package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// message is what travels over the WebSocket, in both directions.
type message struct {
	// Type is "asset.updated", "view.changed", "presence", "devices.changed", "queue",
	// "queue.job", "settings", "geotags" or "library.changed" from the server, and "view.set"
	// from a browser.
	Type  string          `json:"type"`
	Asset json.RawMessage `json:"asset,omitempty"`
	View  *view           `json:"view,omitempty"`
	// Own marks the "view.changed" that answers the receiver's own "view.set".
	Own bool `json:"own,omitempty"`
	// Phones is how many paired devices have the app open.
	Phones   *int      `json:"phones,omitempty"`
	Queue    *queue    `json:"queue,omitempty"`
	Job      *job      `json:"job,omitempty"`
	Settings *settings `json:"settings,omitempty"`
	Geotags  *geotags  `json:"geotags,omitempty"`
}

// hub fans messages out to every open browser.
type hub struct {
	mu      sync.Mutex
	clients map[*client]struct{}
}

type client struct {
	send chan []byte
	// device is the paired device's ID, empty for the desktop.
	device string
	// drop closes the connection.
	drop context.CancelFunc
}

// push queues data for the client. One too far behind is dropped, so that it reconnects and
// reloads the snapshot.
func (c *client) push(data []byte) {
	select {
	case c.send <- data:
	default:
		c.drop()
	}
}

func (h *hub) add(c *client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	h.presence()
}

func (h *hub) remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	h.presence()
}

func (h *hub) presence() {
	var phones int
	h.mu.Lock()
	for c := range h.clients {
		if c.device != "" {
			phones++
		}
	}
	h.mu.Unlock()
	h.broadcast(message{Type: "presence", Phones: &phones})
}

// devices returns the IDs of the paired devices that are connected.
func (h *hub) devices() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]bool{}
	for c := range h.clients {
		if c.device != "" {
			out[c.device] = true
		}
	}
	return out
}

// drop disconnects a device that was removed.
func (h *hub) drop(device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.device == device {
			c.drop()
		}
	}
}

func (h *hub) broadcast(m message) {
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.push(data)
	}
}

// view tells every client the shared view, marking the copy for the client that set it.
func (h *hub) view(v view, from *client) {
	others, err := json.Marshal(message{Type: "view.changed", View: &v})
	if err != nil {
		return
	}
	own, err := json.Marshal(message{Type: "view.changed", View: &v, Own: true})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c == from {
			c.push(own)
		} else {
			c.push(others)
		}
	}
}

func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	device, _ := s.devices.find(r)
	desktop := isDesktop(r)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	c := new(client{send: make(chan []byte, 64), drop: cancel})
	if !desktop {
		c.device = device
	}
	s.hub.add(c)
	defer s.hub.remove(c)

	go func() {
		defer cancel()
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-c.send:
				wctx, done := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageText, data)
				done()
				if err != nil {
					return
				}
			case <-ping.C:
				pctx, done := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				done()
				if err != nil {
					return
				}
			}
		}
	}()

	conn.SetReadLimit(1 << 12)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.Type == "view.set" && m.View != nil {
			s.setView(*m.View, c)
		}
	}
}

// warmAfter is how long a photograph stays open before its RAW is analysed, so paging
// through photographs reads none of them.
const warmAfter = time.Second

// setView records the view a linked device moved to and tells every browser.
func (s *Server) setView(next view, from *client) {
	if next.Mode != "sdr" {
		next.Mode = "hdr"
	}
	s.mu.Lock()
	a := s.byID[next.AssetID]
	if a == nil {
		next.AssetID = ""
	}
	next.Rev = s.view.Rev + 1
	s.view = next
	// Sent under the lock, so every browser hears the views in the order they were applied.
	s.hub.view(next, from)
	s.mu.Unlock()
	if a != nil && a.HasRAW {
		time.AfterFunc(warmAfter, func() {
			s.mu.Lock()
			resting := s.view.AssetID == a.ID
			s.mu.Unlock()
			if resting {
				s.renderer.warm(a.Asset)
			}
		})
	}
}
