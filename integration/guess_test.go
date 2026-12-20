package integration

import (
	"strings"
	"testing"
	"time"

	"doodle-together/internal/room"
)

func chat(text string) map[string]any { return map[string]any{"type": "chat", "text": text} }

// TestCorrectGuessEndsRoundForEveryone is the spec's integration test (b):
// with 2 artists and 2 guessers, one guesser's correct (typo'd,
// odd-cased) guess ends the round for all four clients, with the same
// result, and the scores are applied once.
func TestCorrectGuessEndsRoundForEveryone(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour}, "zeppelin"))
	tb := startRound(t, ts, "guess", 4)
	if len(tb.artists) != 2 || len(tb.guessers) != 2 {
		t.Fatalf("roles: %d artists, %d guessers", len(tb.artists), len(tb.guessers))
	}
	winner, other := tb.guessers[0], tb.guessers[1]

	// A wrong guess is ordinary chat, seen by everyone. The round goes on.
	winner.send(chat("blimp?"))
	for _, c := range tb.all {
		m := c.waitFor(room.OutChat)
		if m.str("text") != "blimp?" || m.str("from") != winner.id {
			t.Fatalf("%s got chat %v", c.id, m)
		}
	}

	// Correct within typo tolerance (8 letters: 2 edits allowed).
	winner.send(chat("  ZEPELIN "))
	results := map[string]msg{}
	for _, c := range tb.all {
		sys := c.waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "correct" })
		if sys.str("text") != strings.ToUpper(winner.id)+" guessed the word!" { // names are P1..Pn, IDs p1..pn
			t.Fatalf("correct notice: %v", sys)
		}
		results[c.id] = c.waitFor(room.OutRoundOver)
	}
	for id, ro := range results {
		if ro.str("outcome") != "win" || ro.str("word") != "zeppelin" || ro.str("winner") != winner.id {
			t.Fatalf("%s: round_over %v", id, ro)
		}
		pts := ro["points"].(map[string]any)
		if pts[winner.id] != 100.0 || pts[tb.artists[0].id] != 50.0 || pts[tb.artists[1].id] != 50.0 || pts[other.id] != nil {
			t.Fatalf("%s: points %v", id, pts)
		}
	}
	// Everyone's next state shows the round over and the scores.
	wantScore := map[string]float64{winner.id: 100, other.id: 0, tb.artists[0].id: 50, tb.artists[1].id: 50}
	for _, c := range tb.all {
		st := c.waitFor(room.OutState, func(m msg) bool { return m.str("phase") == "round_over" })
		for _, raw := range st["players"].([]any) {
			p := raw.(map[string]any)
			if p["score"] != wantScore[p["id"].(string)] {
				t.Fatalf("%s sees %s with score %v", c.id, p["id"], p["score"])
			}
		}
	}

	// A later correct guess changes nothing: no second round_over, no points.
	other.send(chat("zeppelin"))
	other.waitFor(room.OutChat, func(m msg) bool { return m.str("from") == other.id })
	winner.send(chat("gg"))
	for _, c := range tb.all {
		frames := c.collect([]string{room.OutRoundOver, room.OutState},
			func(m msg) bool { return m.typ() == room.OutChat && m.str("text") == "gg" })
		if len(frames) != 0 {
			t.Fatalf("%s: unexpected frames after the round ended: %v", c.id, frames)
		}
	}
	// The correct guess itself was never broadcast as chat to anyone.
	for _, c := range tb.all {
		for _, f := range c.rawFrames() {
			if lf := strings.ToLower(f); strings.Contains(lf, "zepelin") {
				t.Fatalf("%s received the winning guess text: %s", c.id, f)
			}
		}
	}
}

// TestOnlyFirstCorrectGuessWins: two guessers answer at once; exactly one
// round_over is produced and it names one of them.
func TestOnlyFirstCorrectGuessWins(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour}, "rocket"))
	tb := startRound(t, ts, "race", 4)
	g1, g2 := tb.guessers[0], tb.guessers[1]
	go g1.trySend(chat("rocket"))
	go g2.trySend(chat("rocket"))
	var winner string
	for _, c := range tb.all {
		ro := c.waitFor(room.OutRoundOver)
		w := ro.str("winner")
		if (w != g1.id && w != g2.id) || (winner != "" && w != winner) {
			t.Fatalf("%s: winner %q (others saw %q)", c.id, w, winner)
		}
		winner = w
	}
	tb.artists[0].send(chat("sync"))
	for _, c := range tb.all {
		frames := c.collect([]string{room.OutRoundOver, room.OutState},
			func(m msg) bool { return m.typ() == room.OutChat && m.str("text") == "sync" })
		for _, f := range frames {
			if f.typ() == room.OutRoundOver {
				t.Fatalf("%s: second round_over: %v", c.id, f)
			}
			for _, raw := range f["players"].([]any) {
				p := raw.(map[string]any)
				if want := map[bool]float64{true: 100, false: 0}[p["id"] == winner]; p["role"] == "guesser" && p["score"] != want {
					t.Fatalf("%s sees guesser %s with score %v", c.id, p["id"], p["score"])
				}
			}
		}
	}
}

// TestGuessContainingWordWinsAndIsHidden: "is it a rocket?" wins, and the
// line (which contains the answer) is never shown to anyone.
func TestGuessContainingWordWinsAndIsHidden(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour}, "rocket"))
	tb := startRound(t, ts, "contains", 4)
	g := tb.guessers[0]
	g.send(chat("is it a Rocket?"))
	for _, c := range tb.all {
		if ro := c.waitFor(room.OutRoundOver); ro.str("winner") != g.id {
			t.Fatalf("%s: %v", c.id, ro)
		}
		for _, f := range c.rawFrames() {
			if strings.Contains(f, "is it a") {
				t.Fatalf("%s received the guess line: %s", c.id, f)
			}
		}
	}
}

func TestCloseGuessIsPrivate(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{}, "rocket"))
	tb := startRound(t, ts, "close", 4)
	g, other := tb.guessers[0], tb.guessers[1]
	g.send(chat("rockxtt")) // 2 edits from a 6-letter word: close, not correct
	if m := g.waitFor(room.OutSystem); m.str("kind") != "close" {
		t.Fatalf("got %v, want close hint", m)
	}
	g.send(chat("sync"))
	frames := other.collect([]string{room.OutChat}, func(m msg) bool { return m.str("text") == "sync" })
	if len(frames) != 1 {
		t.Fatalf("other guesser saw the close guess: %v", frames)
	}
}

func TestArtistCannotRevealWord(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{}, "rocket"))
	tb := startRound(t, ts, "leak", 3)
	a, g := tb.artists[0], tb.guessers[0]
	a.send(chat("it's a ROCKET lol"))
	if m := a.waitFor(room.OutSystem); m.str("kind") != "blocked" {
		t.Fatalf("got %v, want blocked", m)
	}
	a.send(chat("think space"))
	frames := g.collect([]string{room.OutChat}, func(m msg) bool { return m.str("text") == "think space" })
	if len(frames) != 1 {
		t.Fatalf("guesser saw the blocked line: %v", frames)
	}
	// Artists' guesses never count.
	tb.artists[1].send(chat("hmm"))
	g.waitFor(room.OutChat, func(m msg) bool { return m.str("text") == "hmm" })
}

func TestChatValidation(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "val", "A")
	a.send(chat(strings.Repeat("x", room.MaxChatLen+1)))
	a.waitFor(room.OutError)
	a.send(chat("   \n\t  ")) // blank: ignored
	a.send(chat("line1\nline2\x07\u202e\u200b\u2028end"))
	if m := a.waitFor(room.OutChat); m.str("text") != "line1 line2 end" {
		t.Fatalf("cleaned text = %q", m.str("text"))
	}
}

func TestJoinLeaveNotices(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{TickInterval: 10 * time.Millisecond, ReconnectGrace: 50 * time.Millisecond})
	a := dial(t, ts, "notice", "A")
	b := dial(t, ts, "notice", "Bea")
	a.waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "join" && m.str("text") == "Bea joined" })
	b.conn.CloseNow()
	a.waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "leave" && m.str("text") == "Bea left" })
}
