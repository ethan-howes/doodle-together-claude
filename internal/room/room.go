package room

import (
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"time"

	"github.com/coder/websocket"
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
	return c
}

// Events delivered to the room goroutine.
type (
	joinEvent struct {
		name  string
		c     *client
		reply chan error
	}
	leaveEvent struct{ c *client }
	msgEvent   struct {
		c    *client
		data []byte
	}
)

type member struct {
	id   string
	name string
}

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
	members    []*member          // join order
	clients    map[string]*client // player ID -> live connection
	canvas     *Canvas
	emptySince time.Time
	slow       []*client // clients kicked for a full queue, removed after the current event
}

func newRoom(code string, cfg Config, hub *Hub) *Room {
	return &Room{
		Code:       code,
		cfg:        cfg,
		hub:        hub,
		inbox:      make(chan any, 256),
		closed:     make(chan struct{}),
		clients:    make(map[string]*client),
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
	for {
		select {
		case ev := <-r.inbox:
			r.safely(func() { r.handle(ev) })
		case <-ticker.C:
			r.safely(r.tick)
		}
		r.dropSlow()
		if len(r.members) == 0 && r.cfg.Now().Sub(r.emptySince) >= r.cfg.EmptyRoomTTL {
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
		ev.reply <- r.join(ev.name, ev.c)
	case leaveEvent:
		r.leave(ev.c)
	case msgEvent:
		if r.clients[ev.c.playerID] != ev.c {
			return // stale connection
		}
		r.message(ev.c, ev.data)
	}
}

func (r *Room) tick() {}

func (r *Room) join(name string, c *client) error {
	for _, m := range r.members {
		if strings.EqualFold(m.name, name) {
			return fmt.Errorf("the name %q is already taken in this room", name)
		}
	}
	r.nextID++
	m := &member{id: fmt.Sprintf("p%d", r.nextID), name: name}
	r.members = append(r.members, m)
	c.playerID = m.id
	r.clients[m.id] = c

	r.sendTo(c, Welcome{Type: OutWelcome, You: m.id, Room: r.Code})
	r.sendTo(c, Snapshot{Type: OutSnapshot, Strokes: r.canvas.Snapshot()})
	r.broadcastState()
	return nil
}

// leave handles a closed connection. M1 has no reconnect grace: the player
// is removed immediately.
func (r *Room) leave(c *client) {
	if r.clients[c.playerID] != c {
		return
	}
	r.removeMember(c.playerID)
}

func (r *Room) removeMember(id string) {
	if c := r.clients[id]; c != nil {
		c.kick(websocket.StatusNormalClosure, "left")
		delete(r.clients, id)
	}
	for _, sid := range r.canvas.EndAll(id) {
		r.broadcast(StrokeEnd{Type: OutStrokeEnd, ID: sid}, "")
	}
	for i, m := range r.members {
		if m.id == id {
			r.members = append(r.members[:i], r.members[i+1:]...)
			break
		}
	}
	if len(r.members) == 0 {
		r.emptySince = r.cfg.Now()
	}
	r.broadcastState()
}

// numArtists is how many players may draw at once.
const numArtists = 2

// isArtist reports whether the player may draw: the first numArtists
// players in join order (until the game layer assigns roles).
func (r *Room) isArtist(id string) bool {
	for i, m := range r.members {
		if i >= numArtists {
			break
		}
		if m.id == id {
			return true
		}
	}
	return false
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
	default:
		r.sendError(c, "unknown message type "+in.Type)
	}
}

// strokeMessage validates and applies a drawing message, then relays it.
// Points and ends skip the sender, which already drew them locally;
// stroke_start goes to everyone (see StrokeStart). Rejections name the
// stroke so the sender can roll back its local copy.
func (r *Room) strokeMessage(c *client, in inbound) {
	pid := c.playerID
	reject := func(msg string) {
		e := ErrorMsg{Type: OutError, Message: msg}
		if in.Type != InClear {
			e.Stroke = StrokeID(pid, in.Seq)
		}
		r.sendTo(c, e)
	}
	if !r.isArtist(pid) {
		reject("only artists can draw")
		return
	}
	switch in.Type {
	case InStrokeStart:
		s, err := r.canvas.Start(pid, in.Seq, in.Color, in.Width)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokeStart{Type: OutStrokeStart, ID: s.ID, Player: pid, Color: s.Color, Width: s.Width}, "")
	case InStrokePoints:
		s, pts, err := r.canvas.Append(pid, in.Seq, in.Pts)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokePoints{Type: OutStrokePoints, ID: s.ID, Pts: pts}, pid)
	case InStrokeEnd:
		s, err := r.canvas.End(pid, in.Seq)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokeEnd{Type: OutStrokeEnd, ID: s.ID}, pid)
	case InClear:
		ids := r.canvas.ClearPlayer(pid)
		r.broadcast(StrokeClear{Type: OutStrokeClear, Player: pid, IDs: ids}, "")
	}
}

func (r *Room) broadcastState() {
	views := make([]PlayerView, len(r.members))
	for i, m := range r.members {
		role := "viewer"
		if r.isArtist(m.id) {
			role = "artist"
		}
		views[i] = PlayerView{ID: m.id, Name: m.name, Role: role}
	}
	r.broadcast(State{Type: OutState, Players: views}, "")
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
