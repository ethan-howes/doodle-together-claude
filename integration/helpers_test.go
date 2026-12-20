// Package integration runs the real HTTP/WebSocket server in-process and
// drives it with simulated clients.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"doodle-together/internal/room"
	"doodle-together/internal/server"
)

const waitTimeout = 5 * time.Second

// msg is a decoded server frame; fields are read as needed per type.
type msg map[string]any

func (m msg) typ() string { s, _ := m["type"].(string); return s }
func (m msg) str(k string) string {
	s, _ := m[k].(string)
	return s
}

// tclient is a simulated browser: it dials the WebSocket and buffers every
// incoming frame on a channel so tests can assert on order.
type tclient struct {
	t       *testing.T
	conn    *websocket.Conn
	in      chan msg
	id      string // player ID from the welcome message
	welcome msg

	mu        sync.Mutex
	raw       []string             // every frame received, undecoded (for leak checks)
	closeCode websocket.StatusCode // close status once the connection ends
}

// closedWith waits for the server to close the connection and returns the
// close status code (-1 if it ended without a close frame).
func (c *tclient) closedWith() websocket.StatusCode {
	c.t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case _, ok := <-c.in:
			if !ok {
				c.mu.Lock()
				defer c.mu.Unlock()
				return c.closeCode
			}
		case <-deadline:
			c.t.Fatal("connection not closed")
		}
	}
}

// rawFrames returns a copy of every frame received so far.
func (c *tclient) rawFrames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.raw...)
}

func newTestServer(t *testing.T, cfg room.Config) (*httptest.Server, *room.Hub) {
	t.Helper()
	hub := room.NewHub(cfg)
	ts := httptest.NewServer(server.NewHandler(hub))
	t.Cleanup(ts.Close)
	return ts, hub
}

// dial connects a client (extra = key/value query params, e.g. "token")
// and waits for its welcome.
func dial(t *testing.T, ts *httptest.Server, roomCode, name string, extra ...string) *tclient {
	t.Helper()
	c := dialRaw(t, ts, roomCode, name, extra...)
	c.welcome = c.waitFor(room.OutWelcome)
	c.id = c.welcome.str("you")
	return c
}

// dialRaw connects without waiting for anything (for refused joins).
func dialRaw(t *testing.T, ts *httptest.Server, roomCode, name string, extra ...string) *tclient {
	t.Helper()
	q := url.Values{"room": {roomCode}, "name": {name}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	u := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?" + q.Encode()
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", name, err)
	}
	conn.SetReadLimit(1 << 22)
	c := &tclient{t: t, conn: conn, in: make(chan msg, 4096)}
	go func() {
		defer close(c.in)
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				c.mu.Lock()
				c.closeCode = websocket.CloseStatus(err)
				c.mu.Unlock()
				return
			}
			c.mu.Lock()
			c.raw = append(c.raw, string(data))
			c.mu.Unlock()
			var m msg
			if json.Unmarshal(data, &m) == nil {
				c.in <- m
			}
		}
	}()
	t.Cleanup(func() { conn.CloseNow() })
	return c
}

// trySend writes JSON frames, returning the first error. Use it from
// goroutines other than the test's own, where t.Fatal is not allowed.
func (c *tclient) trySend(vs ...any) error {
	for _, v := range vs {
		b, _ := json.Marshal(v)
		ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
		err := c.conn.Write(ctx, websocket.MessageText, b)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// send writes one JSON frame.
func (c *tclient) send(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

// waitFor discards frames until one of type typ arrives that also satisfies
// all preds, and returns it.
func (c *tclient) waitFor(typ string, preds ...func(msg) bool) msg {
	c.t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case m, ok := <-c.in:
			if !ok {
				c.t.Fatalf("connection closed while waiting for %q", typ)
			}
			if m.typ() != typ {
				continue
			}
			match := true
			for _, p := range preds {
				if !p(m) {
					match = false
					break
				}
			}
			if match {
				return m
			}
		case <-deadline:
			c.t.Fatalf("timed out waiting for %q", typ)
		}
	}
}

// collect returns every frame of the given types received until a frame
// satisfying stop arrives (the stop frame is included).
func (c *tclient) collect(types []string, stop func(msg) bool) []msg {
	c.t.Helper()
	var out []msg
	deadline := time.After(waitTimeout)
	for {
		select {
		case m, ok := <-c.in:
			if !ok {
				c.t.Fatalf("connection closed while collecting")
			}
			for _, ty := range types {
				if m.typ() == ty {
					out = append(out, m)
					break
				}
			}
			if stop(m) {
				return out
			}
		case <-deadline:
			c.t.Fatalf("timed out collecting %v (got %d)", types, len(out))
		}
	}
}

// points decodes a "pts" array into room.Points.
func points(m msg) []room.Point {
	raw, _ := m["pts"].([]any)
	out := make([]room.Point, len(raw))
	for i, p := range raw {
		xy := p.([]any)
		out[i] = room.Point{xy[0].(float64), xy[1].(float64)}
	}
	return out
}

func strokeStart(seq int) map[string]any {
	return map[string]any{"type": "stroke_start", "seq": seq, "color": "#112233", "width": 4}
}

func strokePoints(seq int, pts ...room.Point) map[string]any {
	return map[string]any{"type": "stroke_points", "seq": seq, "pts": pts}
}

func strokeEnd(seq int) map[string]any {
	return map[string]any{"type": "stroke_end", "seq": seq}
}

// sendRaw writes a raw text frame (for malformed-input tests).
func (c *tclient) sendRaw(s string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

// table is a room with a round in progress, its clients grouped by role.
type table struct {
	all, artists, guessers []*tclient
	word                   string // as seen by the artists
}

// startRound dials n players (P1..Pn) into code, has the first press Start,
// and waits until everyone has the round-1 state.
func startRound(t *testing.T, ts *httptest.Server, code string, n int) table {
	t.Helper()
	var tb table
	for i := range n {
		tb.all = append(tb.all, dial(t, ts, code, fmt.Sprintf("P%d", i+1)))
	}
	tb.all[0].send(map[string]any{"type": "start"})
	for _, c := range tb.all {
		st := c.waitFor(room.OutState, func(m msg) bool { return m.str("phase") == "playing" })
		switch roleOf(st, c.id) {
		case "artist":
			tb.artists = append(tb.artists, c)
			tb.word = st.str("word")
		case "guesser":
			tb.guessers = append(tb.guessers, c)
		default:
			t.Fatalf("%s has no role", c.id)
		}
	}
	return tb
}

// roleOf finds a player's role in a state message.
func roleOf(state msg, id string) string {
	for _, raw := range state["players"].([]any) {
		p := raw.(map[string]any)
		if p["id"] == id {
			r, _ := p["role"].(string)
			return r
		}
	}
	return ""
}

// others returns all clients except skip.
func (tb table) others(skip *tclient) []*tclient {
	var out []*tclient
	for _, c := range tb.all {
		if c != skip {
			out = append(out, c)
		}
	}
	return out
}
