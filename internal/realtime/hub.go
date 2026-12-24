// Package realtime fans server events out to SSE clients.
package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// clientBuffer is how many messages a client may fall behind before it is dropped.
// A dropped client reconnects and refetches, which is cheaper than blocking publishers.
const clientBuffer = 256

// An event and not a comment, so that a browser page can tell a quiet stream from a dead one.
const (
	pingEvery = 25 * time.Second
	pingEvent = "event: ping\ndata: {}\n\n"
)

type Hub struct {
	mu      sync.Mutex
	clients map[chan []byte]client
	holds   map[*hold]string // other streams (container logs) that Revoke and Close end
	closed  bool
}

type client struct {
	owner  string // who opened the stream, for Revoke
	masked bool   // gets the version of each event without secrets
}

type hold struct{ cancel context.CancelFunc }

// Close ends every stream and refuses new ones, so http.Server.Shutdown is not held open.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for c := range h.clients {
		delete(h.clients, c)
		close(c)
	}
	for k := range h.holds {
		delete(h.holds, k)
		k.cancel()
	}
}

// Hold ties a stream the hub does not serve to owner: the returned context ends when ctx
// does, or when Revoke matches owner, or when the hub closes. Call release when done.
func (h *Hub) Hold(ctx context.Context, owner string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	k := &hold{cancel}
	h.mu.Lock()
	if h.closed {
		cancel()
	} else {
		h.holds[k] = owner
	}
	h.mu.Unlock()
	return ctx, func() {
		h.mu.Lock()
		delete(h.holds, k)
		h.mu.Unlock()
		cancel()
	}
}

func NewHub() *Hub { return &Hub{clients: map[chan []byte]client{}, holds: map[*hold]string{}} }

// Publish sends one event to every client. It never blocks.
func (h *Hub) Publish(event string, data any) { h.PublishMasked(event, data, data) }

// PublishMasked is Publish for data with secrets: clients that may not see them get masked.
func (h *Hub) PublishMasked(event string, data, masked any) {
	full, reduced := encode(event, data), encode(event, masked)
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, cl := range h.clients {
		msg := full
		if cl.masked {
			msg = reduced
		}
		select {
		case c <- msg:
		default:
			delete(h.clients, c)
			close(c) // too slow: end its stream so it reconnects and refetches
		}
	}
}

func encode(event string, data any) []byte {
	b, err := json.Marshal(data)
	if err != nil {
		panic(fmt.Sprintf("realtime: encode %s: %v", event, err)) // programming error: types are generated
	}
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", event, b)
}

func (h *Hub) subscribe(cl client) chan []byte {
	c := make(chan []byte, clientBuffer)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(c)
	} else {
		h.clients[c] = cl
	}
	return c
}

// Revoke ends the streams whose owner matches, e.g. after logout or when a key is deleted,
// so access stops for open streams too and not only for new requests.
func (h *Hub) Revoke(match func(owner string) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c, cl := range h.clients {
		if match(cl.owner) {
			delete(h.clients, c)
			close(c)
		}
	}
	for k, owner := range h.holds {
		if match(owner) {
			delete(h.holds, k)
			k.cancel()
		}
	}
}

func (h *Hub) unsubscribe(c chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; ok {
		delete(h.clients, c)
		close(c)
	}
}

// ServeHTTP streams events with no owner, so Revoke never ends it.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "", false) }

// Serve streams events until the client leaves, is dropped or is revoked. Auth happens
// before it; owner identifies the credential used, masked whether it may not see secrets.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, owner string, masked bool) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // nginx must not buffer the stream
	w.WriteHeader(http.StatusOK)

	c := h.subscribe(client{owner, masked})
	defer h.unsubscribe(c)
	// Comment line so the client sees the stream open (and refetches) right away.
	if _, err := w.Write([]byte(": connected\n\n")); err != nil || rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		var msg []byte
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			msg = []byte(pingEvent)
		case m, ok := <-c:
			if !ok {
				return
			}
			msg = m
		}
		if _, err := w.Write(msg); err != nil || rc.Flush() != nil {
			return
		}
	}
}
