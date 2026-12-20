package integration

import (
	"slices"
	"strings"
	"testing"
	"time"

	"doodle-together/internal/game"
	"doodle-together/internal/room"
)

// fixedWords deals the given words in order, cycling.
type fixedWords struct {
	list []string
	i    int
}

func (f *fixedWords) Next() string {
	w := f.list[f.i%len(f.list)]
	f.i++
	return w
}

func wordsCfg(cfg room.Config, list ...string) room.Config {
	cfg.NewWords = func() game.WordSource { return &fixedWords{list: list} }
	return cfg
}

func TestStartNeedsThreePlayers(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "few", "A")
	dial(t, ts, "few", "B")
	st := a.waitFor(room.OutState, func(m msg) bool { return len(m["players"].([]any)) == 2 })
	if st["canStart"] != false || st.str("phase") != "lobby" {
		t.Fatalf("state with 2 players: %v", st)
	}
	a.send(map[string]any{"type": "start"})
	a.waitFor(room.OutError)

	dial(t, ts, "few", "C")
	a.waitFor(room.OutState, func(m msg) bool { return m["canStart"] == true })
	a.send(map[string]any{"type": "start"})
	a.waitFor(room.OutState, func(m msg) bool { return m.str("phase") == "playing" })

	a.send(map[string]any{"type": "start"}) // already running
	a.waitFor(room.OutError)
}

// TestWordOnlyReachesArtists: artists get the word, guessers only the
// masked hint. Nothing sent to a guesser contains the word before the
// round ends.
func TestWordOnlyReachesArtists(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{}, "zeppelin"))
	tb := startRound(t, ts, "secret", 5)
	if len(tb.artists) != 2 || len(tb.guessers) != 3 || tb.word != "zeppelin" {
		t.Fatalf("artists=%d guessers=%d word=%q", len(tb.artists), len(tb.guessers), tb.word)
	}
	// Generate more traffic: a stroke and a late joiner.
	tb.artists[0].send(strokeStart(1))
	tb.artists[0].send(strokeEnd(1))
	late := dial(t, ts, "secret", "Late")
	st := late.waitFor(room.OutState)
	if roleOf(st, late.id) != "guesser" || st.str("word") != "" || st.str("hint") != "_ _ _ _ _ _ _ _" {
		t.Fatalf("late joiner state: %v", st)
	}
	// A second stroke after the late join is a sync point for everyone.
	tb.artists[0].send(strokeStart(2))
	tb.artists[0].send(strokeEnd(2))
	for _, g := range append(tb.guessers, late) {
		g.waitFor(room.OutStrokeEnd, func(m msg) bool { return m.str("id") == room.StrokeID(tb.artists[0].id, 2) })
		for _, f := range g.rawFrames() {
			if strings.Contains(strings.ToLower(f), "zeppelin") {
				t.Fatalf("guesser %s received the word: %s", g.id, f)
			}
		}
	}
}

// TestTimeoutRevealsWordAndRotates: when time runs out the round is lost,
// everyone learns the word, and the next round starts with new artists.
func TestTimeoutRevealsWordAndRotates(t *testing.T) {
	cfg := wordsCfg(room.Config{
		TickInterval:  10 * time.Millisecond,
		RoundDuration: 300 * time.Millisecond,
		Intermission:  150 * time.Millisecond,
	}, "rocket", "banana")
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "timer", 3)

	for _, c := range tb.all {
		ro := c.waitFor(room.OutRoundOver)
		if ro.str("outcome") != "loss" || ro.str("word") != "rocket" || len(ro["points"].(map[string]any)) != 0 {
			t.Fatalf("%s round_over = %v", c.id, ro)
		}
	}
	var firstArtists, nextArtists []string
	for _, a := range tb.artists {
		firstArtists = append(firstArtists, a.id)
	}
	for _, c := range tb.all {
		st := c.waitFor(room.OutState, func(m msg) bool { return m.str("phase") == "playing" && m["round"] == 2.0 })
		if roleOf(st, c.id) == "artist" {
			nextArtists = append(nextArtists, c.id)
			if st.str("word") != "banana" {
				t.Fatalf("round 2 word %q", st.str("word"))
			}
		}
	}
	slices.Sort(firstArtists)
	slices.Sort(nextArtists)
	if len(nextArtists) != 2 || slices.Equal(firstArtists, nextArtists) {
		t.Fatalf("artists did not rotate: %v -> %v", firstArtists, nextArtists)
	}
}

// TestCountdownTicks: clients get timer resyncs during a round.
func TestCountdownTicks(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{TickInterval: 10 * time.Millisecond})
	tb := startRound(t, ts, "ticks", 3)
	t1 := tb.guessers[0].waitFor(room.OutTick)
	t2 := tb.guessers[0].waitFor(room.OutTick, func(m msg) bool { return m["timeLeftMs"].(float64) < t1["timeLeftMs"].(float64) })
	if left := t2["timeLeftMs"].(float64); left <= 0 || left > 90000 {
		t.Fatalf("timeLeftMs = %v", left)
	}
}

// TestRoundEndsOnTimeWithSlowTicks: the deadline timer, not the (here
// deliberately slow) ticker, ends the round.
func TestRoundEndsOnTimeWithSlowTicks(t *testing.T) {
	cfg := room.Config{TickInterval: time.Hour, RoundDuration: 200 * time.Millisecond}
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "ontime", 3)
	start := time.Now()
	tb.guessers[0].waitFor(room.OutRoundOver)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("round took %v to end", d)
	}
}

// TestStrokeStraddlingRoundEnd: an artist mid-stroke when time runs out
// keeps that stroke. Its late tail is ignored without an error that would
// make the client drop it, and it stays in the log for everyone.
func TestStrokeStraddlingRoundEnd(t *testing.T) {
	cfg := room.Config{TickInterval: 10 * time.Millisecond, RoundDuration: 300 * time.Millisecond, Intermission: time.Hour}
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "straddle", 3)
	artist := tb.artists[0]
	artist.send(strokeStart(1))
	artist.send(strokePoints(1, room.Point{0.1, 0.1}))
	artist.waitFor(room.OutRoundOver)
	artist.send(strokePoints(1, room.Point{0.2, 0.2})) // tail after the end
	artist.send(strokeEnd(1))
	artist.send(strokeStart(2)) // a genuinely new stroke is still rejected
	e := artist.waitFor(room.OutError)
	if e.str("stroke") != room.StrokeID(artist.id, 2) {
		t.Fatalf("first error after round end was %v; the straddling stroke must not be rejected", e)
	}
	late := dial(t, ts, "straddle", "Late")
	snap := late.waitFor(room.OutSnapshot)
	strokes := snap["strokes"].([]any)
	if len(strokes) != 1 || len(points(msg(strokes[0].(map[string]any)))) != 1 {
		t.Fatalf("snapshot after round end: %v", strokes)
	}
}

// TestBackToLobbyWhenTooFewRemain: after a round, if players left and fewer
// than three remain, the room returns to the lobby instead of starting.
func TestBackToLobbyWhenTooFewRemain(t *testing.T) {
	cfg := room.Config{TickInterval: 10 * time.Millisecond, RoundDuration: 200 * time.Millisecond,
		Intermission: 200 * time.Millisecond, ReconnectGrace: 50 * time.Millisecond}
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "shrink", 4)
	stayer := tb.guessers[0]
	stayer.waitFor(room.OutRoundOver)
	// Two players leave during the results screen.
	for _, c := range tb.others(stayer)[:2] {
		c.conn.CloseNow()
	}
	st := stayer.waitFor(room.OutState, func(m msg) bool {
		return m.str("phase") == "lobby" && len(m["players"].([]any)) == 2
	})
	if len(st["players"].([]any)) != 2 || st["canStart"] != false {
		t.Fatalf("lobby state: %v", st)
	}
	for _, raw := range st["players"].([]any) {
		if role := raw.(map[string]any)["role"]; role != "" {
			t.Fatalf("role %v kept in lobby", role)
		}
	}
}
