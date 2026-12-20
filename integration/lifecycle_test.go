package integration

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"doodle-together/internal/room"
)

// TestClearOnlyRemovesOwnStrokes also checks that an empty clear sends a
// (non-null) empty list, which the browser client iterates.
func TestClearEmptyAndMidStroke(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	artist := dial(t, ts, "clr", "A")
	viewer := dial(t, ts, "clr", "V")

	artist.send(map[string]any{"type": "clear"})
	m := artist.waitFor(room.OutStrokeClear)
	if ids, ok := m["ids"].([]any); !ok || len(ids) != 0 {
		t.Fatalf("empty clear ids = %#v, want []", m["ids"])
	}

	// Clear in the middle of a stroke: later points for it are rejected and
	// never relayed.
	artist.send(strokeStart(1))
	artist.send(strokePoints(1, room.Point{0.1, 0.1}))
	artist.send(map[string]any{"type": "clear"})
	artist.send(strokePoints(1, room.Point{0.2, 0.2}))
	artist.waitFor(room.OutError)
	frames := viewer.collect([]string{room.OutStrokeStart, room.OutStrokePoints, room.OutStrokeClear},
		func(m msg) bool { return m.typ() == room.OutStrokeClear && len(m["ids"].([]any)) == 1 })
	if n := len(frames); n != 4 { // empty clear, start, one points batch, clear
		t.Fatalf("viewer got %d frames: %v", n, frames)
	}
}

// TestArtistDisconnectMidStroke: the server finishes the orphaned stroke for
// everyone and promotes the next player to artist.
func TestArtistDisconnectMidStroke(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	artist := dial(t, ts, "dc", "A")
	viewer := dial(t, ts, "dc", "V")
	artist.send(strokeStart(7))
	artist.send(strokePoints(7, room.Point{0.3, 0.3}))
	viewer.waitFor(room.OutStrokePoints)

	artist.conn.CloseNow()
	end := viewer.waitFor(room.OutStrokeEnd)
	if end.str("id") != room.StrokeID(artist.id, 7) {
		t.Fatalf("stroke_end for %s", end.str("id"))
	}
	viewer.waitFor(room.OutState, func(m msg) bool {
		ps := m["players"].([]any)
		return len(ps) == 1 && ps[0].(map[string]any)["role"] == "artist"
	})
}

func TestMalformedMessages(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "bad", "A")
	for _, raw := range []any{
		"not json",
		map[string]any{"type": "nope"},
		map[string]any{"type": "stroke_points", "seq": 1, "pts": [][]float64{{0.5}}},
	} {
		if s, ok := raw.(string); ok {
			a.sendRaw(s)
		} else {
			a.send(raw)
		}
		a.waitFor(room.OutError)
	}
	// Still connected and functional afterwards.
	a.send(map[string]any{"type": "clear"})
	a.waitFor(room.OutStrokeClear)
}

// TestRoomShutdownAndRecreate exercises the hub's retry path: an empty room
// expires and a later join transparently gets a fresh room.
func TestRoomShutdownAndRecreate(t *testing.T) {
	ts, hub := newTestServer(t, room.Config{TickInterval: 5 * time.Millisecond, EmptyRoomTTL: 10 * time.Millisecond})
	for i := range 20 {
		c := dial(t, ts, "churn", fmt.Sprintf("P%d", i))
		c.conn.CloseNow()
		time.Sleep(time.Duration(i%4) * 5 * time.Millisecond) // land joins on both sides of expiry
	}
	deadline := time.Now().Add(waitTimeout)
	for hub.RoomCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("room never shut down (%d live)", hub.RoomCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrentJoins(t *testing.T) {
	ts, hub := newTestServer(t, room.Config{})
	const n = 30
	var wg sync.WaitGroup
	ids := make(chan string, n)
	for i := range n {
		wg.Go(func() {
			c := dial(t, ts, "crowd", fmt.Sprintf("P%d", i))
			ids <- c.id
		})
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate player ID %s", id)
		}
		seen[id] = true
	}
	if len(seen) != n || hub.RoomCount() != 1 {
		t.Fatalf("%d players across %d rooms", len(seen), hub.RoomCount())
	}
}
