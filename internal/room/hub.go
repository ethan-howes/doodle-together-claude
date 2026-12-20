package room

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"

	"doodle-together/internal/history"
)

const (
	MaxCodeLen = 12
	MaxNameLen = 20
)

// Hub is the registry of live rooms. Each room runs in its own goroutine;
// the hub only maps codes to rooms and is the one place rooms are created
// and removed.
type Hub struct {
	cfg Config

	mu      sync.Mutex
	rooms   map[string]*Room
	closing bool
	conns   sync.WaitGroup // live ServeWS handlers; only Add-ed while !closing
}

// track registers a connection handler unless the hub is shutting down.
func (h *Hub) track() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return false
	}
	h.conns.Add(1)
	return true
}

// ErrServerFull and ErrShuttingDown are returned to clients that can't
// get a room.
var (
	ErrServerFull   = errors.New("the server is full, try again later")
	ErrShuttingDown = errors.New("the server is restarting, try again in a moment")
)

// NewHub creates a hub whose rooms use cfg (zero fields take defaults).
func NewHub(cfg Config) *Hub {
	return &Hub{cfg: cfg.withDefaults(), rooms: make(map[string]*Room)}
}

// History returns the store finished rounds are recorded in: Config.History,
// or the default in-memory store if none was set.
func (h *Hub) History() history.Store { return h.cfg.History }

// NormalizeCode upper-cases a room code and checks it is 1–12 ASCII letters
// or digits.
func NormalizeCode(code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > MaxCodeLen {
		return "", errors.New("room code must be 1-12 letters or digits")
	}
	// Validate before upper-casing: ToUpper folds some non-ASCII letters
	// (e.g. 'ı', 'ſ') into ASCII.
	for _, r := range code {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return "", errors.New("room code must be 1-12 letters or digits")
		}
	}
	return strings.ToUpper(code), nil
}

// NormalizeName trims a display name and checks it is 1–20 printable
// characters.
func NormalizeName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxNameLen {
		return "", errors.New("name must be 1-20 characters")
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", errors.New("name contains invalid characters")
		}
	}
	return name, nil
}

// RoomCount reports how many rooms are live.
func (h *Hub) RoomCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.rooms)
}

// getOrCreate returns the live room for code, starting one if needed.
func (h *Hub) getOrCreate(code string) (*Room, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return nil, ErrShuttingDown
	}
	r, ok := h.rooms[code]
	if !ok {
		if len(h.rooms) >= h.cfg.MaxRooms {
			return nil, ErrServerFull
		}
		r = newRoom(code, h.cfg, h)
		h.rooms[code] = r
		go r.run()
	}
	return r, nil
}

// Shutdown closes every room, telling all clients the server is going
// away, and refuses new joins. It waits for the rooms to finish or for ctx
// to end. Call it after http.Server.Shutdown, which does not track
// WebSocket connections (they are hijacked).
func (h *Hub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	h.closing = true
	rooms := make([]*Room, 0, len(h.rooms))
	for _, r := range h.rooms {
		rooms = append(rooms, r)
	}
	h.mu.Unlock()
	for _, r := range rooms {
		select {
		case r.inbox <- shutdownEvent{}:
		case <-r.closed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, r := range rooms {
		select {
		case <-r.closed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// The rooms have kicked their clients; wait until every connection has
	// actually sent its close frame, so players see "going away" (1001)
	// rather than an abrupt drop when the process exits.
	done := make(chan struct{})
	go func() {
		h.conns.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// remove unregisters r; called by the room goroutine as it shuts down.
func (h *Hub) remove(r *Room) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[r.Code] == r {
		delete(h.rooms, r.Code)
	}
}

// join adds c to room code. If the room shuts down while the join is in
// flight, a fresh room is created and the join retried.
func (h *Hub) join(ctx context.Context, code string, ev joinEvent) (*Room, error) {
	for {
		r, err := h.getOrCreate(code)
		if err != nil {
			return nil, err
		}
		ev.reply = make(chan error, 1)
		if !r.post(ev) {
			continue
		}
		select {
		case err := <-ev.reply:
			return r, err
		case <-r.closed:
			continue
		case <-ctx.Done():
			// The join may still be processed later; undo it if so.
			ev.c.kick(websocket.StatusGoingAway, "join cancelled")
			r.post(leaveEvent{c: ev.c})
			return nil, ctx.Err()
		}
	}
}

// ServeWS upgrades the request to a WebSocket and attaches it to a room.
// Query parameters: room (code), name (display name), and optionally token
// (the session token from an earlier welcome, to rejoin as the same player).
func (h *Hub) ServeWS(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return // Accept already wrote an HTTP error
	}
	conn.SetReadLimit(maxMessageSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newClient(conn)
	if !h.track() {
		c.enqueue(mustMarshal(ErrorMsg{Type: OutError, Message: ErrShuttingDown.Error()}))
		c.kick(websocket.StatusGoingAway, "server restarting")
		c.writeLoop(ctx)
		return
	}
	defer h.conns.Done()

	q := req.URL.Query()
	code, err := NormalizeCode(q.Get("room"))
	// An invalid name only matters for a new player: a resume ignores it.
	name, nameErr := NormalizeName(q.Get("name"))
	token := q.Get("token")
	if len(token) > 64 {
		token = ""
	}
	if err == nil && nameErr != nil && token == "" {
		err = nameErr // refuse before creating a room for a join that can't succeed
	}
	var r *Room
	if err == nil {
		r, err = h.join(ctx, code, joinEvent{name: name, nameErr: nameErr, token: token, c: c})
	}
	if err != nil {
		c.enqueue(mustMarshal(ErrorMsg{Type: OutError, Message: err.Error()}))
		c.kick(websocket.StatusPolicyViolation, "join refused")
		c.writeLoop(ctx)
		return
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop(ctx)
	}()
	// Rate-limit in the reader, before anything reaches the room: a
	// flooding client is cut off without costing the room any work.
	limit := newBucket(h.cfg.MsgRate, h.cfg.MsgBurst)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if !limit.allow(time.Now()) {
			c.kick(websocket.StatusPolicyViolation, "rate limit exceeded")
			break
		}
		if !r.post(msgEvent{c: c, data: data}) {
			break
		}
	}
	r.post(leaveEvent{c: c})
	// Let the writer finish (flush + close handshake, both time-bounded)
	// before the deferred cancel tears the context down.
	c.kick(websocket.StatusNormalClosure, "")
	<-writerDone
}
