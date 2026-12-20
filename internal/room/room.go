package room

import (
	"encoding/json"
	"log"
	"runtime/debug"
	"time"

	"github.com/coder/websocket"

	"doodle-together/internal/game"
	"doodle-together/internal/history"
	"doodle-together/internal/words"
)

// Config tunes room behaviour; tests shrink the durations.
type Config struct {
	// TickInterval is how often the room's clock ticks (timer broadcasts,
	// timeouts, cleanup).
	TickInterval time.Duration
	// EmptyRoomTTL is how long a room with no players survives before it is
	// shut down and removed from the hub.
	EmptyRoomTTL time.Duration
	// Now returns the current time; injectable for tests.
	Now func() time.Time

	// RoundDuration and Intermission override the game's defaults (90s
	// rounds, 6s results screen) when non-zero.
	RoundDuration time.Duration
	Intermission  time.Duration
	// ReconnectGrace is how long a disconnected player keeps their slot,
	// role and score before being removed (default 30s).
	ReconnectGrace time.Duration
	// MaxPlayers caps players per room (default 16); MaxRooms caps live
	// rooms per hub (default 500).
	MaxPlayers int
	MaxRooms   int
	// MsgRate/MsgBurst limit messages per connection (default 300/s,
	// burst 600: far above what a real pen produces). A client that
	// exceeds it is disconnected. ChatRate/ChatBurst limit chat lines per
	// player (default 3/s, burst 8); excess lines are refused.
	MsgRate, MsgBurst   float64
	ChatRate, ChatBurst float64
	// NewWords creates each room's word source (default: a shuffled deck
	// of the embedded list).
	NewWords func() game.WordSource
	// History receives a record of every finished round (default: an
	// in-memory store). The hub's owner closes it after Hub.Shutdown.
	History history.Store
}

// DefaultConfig returns production settings.
func DefaultConfig() Config {
	return Config{
		TickInterval: time.Second,
		EmptyRoomTTL: 30 * time.Second,
		Now:          time.Now,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.TickInterval <= 0 {
		c.TickInterval = d.TickInterval
	}
	if c.EmptyRoomTTL <= 0 {
		c.EmptyRoomTTL = d.EmptyRoomTTL
	}
	if c.Now == nil {
		c.Now = d.Now
	}
	if c.MaxPlayers <= 0 {
		c.MaxPlayers = 16
	}
	if c.MaxRooms <= 0 {
		c.MaxRooms = 500
	}
	if c.MsgRate <= 0 || c.MsgBurst <= 0 {
		c.MsgRate, c.MsgBurst = 300, 600
	}
	if c.ChatRate <= 0 || c.ChatBurst <= 0 {
		c.ChatRate, c.ChatBurst = 3, 8
	}
	if c.ReconnectGrace <= 0 {
		c.ReconnectGrace = 30 * time.Second
	}
	if c.History == nil {
		c.History = history.NewMemory(history.Options{})
	}
	if c.NewWords == nil {
		c.NewWords = func() game.WordSource { return words.NewDeck(words.List(), nil) }
	}
	return c
}

// gameConfig builds the rules for a new room.
func (c Config) gameConfig() game.Config {
	g := game.DefaultConfig(c.NewWords())
	if c.RoundDuration > 0 {
		g.RoundDuration = c.RoundDuration
	}
	if c.Intermission > 0 {
		g.Intermission = c.Intermission
	}
	return g
}

// Events delivered to the room goroutine.
type (
	joinEvent struct {
		name    string
		nameErr error  // why name is invalid (only matters for a new player)
		token   string // session token to resume, or ""
		c       *client
		reply   chan error
	}
	leaveEvent    struct{ c *client }
	shutdownEvent struct{}
	msgEvent      struct {
		c    *client
		data []byte
	}
)

// Room is one game room. All of its state is owned by a single goroutine
// (run), which processes events one at a time from inbox. That serialization
// is what gives every client the same total order of strokes, so nobody
// needs locks around room state.
type Room struct {
	Code string

	cfg    Config
	hub    *Hub
	inbox  chan any
	closed chan struct{} // closed when run exits

	nextID     int
	game       *game.Game         // players, roles, scores, word, timer
	clients    map[string]*client // player ID -> live connection
	canvas     *Canvas
	emptySince time.Time
	lastPhase  game.Phase // to notice the intermission → lobby transition

	// Reconnect support: each player gets a secret session token on
	// join. A disconnected player keeps their place until the grace period
	// runs out; reconnecting with the token resumes it.
	sessions map[string]string    // token -> player ID
	tokens   map[string]string    // player ID -> token
	offline  map[string]time.Time // player ID -> when they disconnected

	chatLimit map[string]*bucket // player ID -> chat rate limiter

	// Who played the current round, captured when it started, so its
	// history record can name an artist who has since left.
	roundArtists []history.Person
	roundNames   map[string]string // player ID -> name at round start
	stopping     bool              // server shutdown: exit the run loop
	slow         []*client         // clients kicked for a full queue, removed after the current event
}

func newRoom(code string, cfg Config, hub *Hub) *Room {
	return &Room{
		Code:       code,
		cfg:        cfg,
		hub:        hub,
		inbox:      make(chan any, 256),
		closed:     make(chan struct{}),
		clients:    make(map[string]*client),
		game:       game.New(cfg.gameConfig()),
		lastPhase:  game.PhaseLobby,
		sessions:   make(map[string]string),
		tokens:     make(map[string]string),
		offline:    make(map[string]time.Time),
		chatLimit:  make(map[string]*bucket),
		canvas:     NewCanvas(),
		emptySince: cfg.Now(),
	}
}

// post delivers an event to the room unless the room has shut down.
func (r *Room) post(ev any) bool {
	select {
	case r.inbox <- ev:
		return true
	case <-r.closed:
		return false
	}
}

func (r *Room) run() {
	ticker := time.NewTicker(r.cfg.TickInterval)
	defer ticker.Stop()
	// deadline fires exactly when the current round or intermission ends,
	// so rounds don't overrun by up to a tick interval.
	deadline := time.NewTimer(time.Hour)
	defer deadline.Stop()
	for {
		select {
		case ev := <-r.inbox:
			r.safely(func() { r.handle(ev) })
		case <-ticker.C:
			r.safely(r.tick)
		case <-deadline.C:
			r.safely(r.tick)
		}
		r.dropSlow()
		if r.stopping {
			r.hub.remove(r)
			close(r.closed)
			return
		}
		if r.game.Phase() == game.PhaseLobby {
			deadline.Reset(time.Hour)
		} else {
			deadline.Reset(r.game.TimeLeft(r.cfg.Now()) + time.Millisecond)
		}
		if len(r.game.Players()) == 0 && r.cfg.Now().Sub(r.emptySince) >= r.cfg.EmptyRoomTTL {
			r.hub.remove(r)
			close(r.closed)
			return
		}
	}
}

// safely runs f, turning a panic into a log line so one bad event cannot
// take down the whole server.
func (r *Room) safely(f func()) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("room %s: panic: %v\n%s", r.Code, p, debug.Stack())
		}
	}()
	f()
}

// dropSlow disconnects clients whose send queue overflowed during the last
// event, exactly as if their connection had closed.
func (r *Room) dropSlow() {
	for len(r.slow) > 0 {
		c := r.slow[0]
		r.slow = r.slow[1:]
		r.safely(func() { r.leave(c) })
	}
}

func (r *Room) handle(ev any) {
	switch ev := ev.(type) {
	case joinEvent:
		ev.reply <- r.join(ev.name, ev.nameErr, ev.token, ev.c)
	case leaveEvent:
		r.leave(ev.c)
	case shutdownEvent:
		// Tell every client the server is going away (1001): clients treat
		// that as a dropped connection and reconnect once it's back.
		for _, c := range r.clients {
			c.kick(websocket.StatusGoingAway, "server restarting")
		}
		r.stopping = true
	case msgEvent:
		if r.clients[ev.c.playerID] != ev.c {
			return // stale connection
		}
		r.message(ev.c, ev.data)
	}
}

func (r *Room) message(c *client, data []byte) {
	var in inbound
	if err := json.Unmarshal(data, &in); err != nil {
		r.sendError(c, "malformed message")
		return
	}
	switch in.Type {
	case InStrokeStart, InStrokePoints, InStrokeEnd, InClear:
		r.strokeMessage(c, in)
	case InStart:
		r.requestStart(c)
	case InChat:
		r.chat(c, in.Text)
	default:
		r.sendError(c, "unknown message type "+in.Type)
	}
}

// broadcast sends v to every connected client except the one with player ID
// skip (pass "" to send to everyone).
func (r *Room) broadcast(v any, skip string) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("room %s: marshal %T: %v", r.Code, v, err)
		return
	}
	for id, c := range r.clients {
		if id != skip {
			r.sendRaw(c, b)
		}
	}
}

func (r *Room) sendTo(c *client, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("room %s: marshal %T: %v", r.Code, v, err)
		return
	}
	r.sendRaw(c, b)
}

func (r *Room) sendError(c *client, msg string) {
	r.sendTo(c, ErrorMsg{Type: OutError, Message: msg})
}

// sendRaw queues a frame. A client that cannot keep up is kicked and
// queued for removal once the current event finishes (removing it here
// could re-enter broadcast while it is iterating).
func (r *Room) sendRaw(c *client, b []byte) {
	if c.kicked() || c.enqueue(b) {
		return
	}
	c.kick(websocket.StatusPolicyViolation, "too slow")
	r.slow = append(r.slow, c)
}
