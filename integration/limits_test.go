package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"doodle-together/internal/room"
)

// TestFloodingClientIsCut: a client sending far more messages than any pen
// could is disconnected; the others are unaffected.
func TestFloodingClientIsCut(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{MsgRate: 50, MsgBurst: 100})
	flooder := dial(t, ts, "flood", "F")
	calm := dial(t, ts, "flood", "C")
	for i := range 1000 {
		if flooder.trySend(map[string]any{"type": "nope", "seq": i}) != nil {
			break // already cut off
		}
	}
	if code := flooder.closedWith(); code != websocket.StatusPolicyViolation {
		t.Fatalf("flooder closed with %d", code)
	}
	calm.send(chat("still fine"))
	calm.waitFor(room.OutChat, func(m msg) bool { return m.str("text") == "still fine" })
}

func TestChatRateLimit(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{ChatRate: 1, ChatBurst: 3})
	a := dial(t, ts, "chatty", "A")
	for i := range 5 {
		a.send(chat(fmt.Sprint("msg", i)))
	}
	var chats, errs int
	for chats+errs < 5 {
		select {
		case m := <-a.in:
			switch {
			case m.typ() == room.OutChat:
				chats++
			case m.typ() == room.OutError && strings.Contains(m.str("message"), "slow down"):
				errs++
			}
		case <-time.After(waitTimeout):
			t.Fatalf("got %d chats, %d errors", chats, errs)
		}
	}
	if chats != 3 || errs != 2 {
		t.Fatalf("got %d chats, %d errors; want 3 and 2", chats, errs)
	}
}

func TestRoomFull(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{MaxPlayers: 3})
	var first *tclient
	for i := range 3 {
		c := dial(t, ts, "full", fmt.Sprint("P", i))
		if first == nil {
			first = c
		}
	}
	if m := dialRaw(t, ts, "full", "Late").waitFor(room.OutError); !strings.Contains(m.str("message"), "full") {
		t.Fatalf("got %v", m)
	}
	// Resuming an existing seat is always allowed.
	first.conn.CloseNow()
	dial(t, ts, "full", "P0", "token", first.welcome.str("token"))
}

func TestServerFull(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{MaxRooms: 2})
	dial(t, ts, "one", "A")
	dial(t, ts, "two", "A")
	if m := dialRaw(t, ts, "three", "A").waitFor(room.OutError); !strings.Contains(m.str("message"), "full") {
		t.Fatalf("got %v", m)
	}
	dial(t, ts, "one", "B") // existing rooms still take players
}

// TestShutdown: every client is told the server is going away (1001, which
// the browser client treats as "reconnect later"), all rooms close, and new
// joins are refused.
func TestShutdown(t *testing.T) {
	ts, hub := newTestServer(t, room.Config{})
	tb := startRound(t, ts, "bye", 3)
	other := dial(t, ts, "other", "Z")
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if err := hub.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range append(tb.all, other) {
		if code := c.closedWith(); code != websocket.StatusGoingAway {
			t.Fatalf("%s closed with %d, want 1001", c.id, code)
		}
	}
	if n := hub.RoomCount(); n != 0 {
		t.Fatalf("%d rooms left", n)
	}
	dialRaw(t, ts, "bye", "New").waitFor(room.OutError)
}
