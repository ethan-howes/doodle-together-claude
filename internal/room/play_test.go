package room

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"doodle-together/internal/game"
)

func TestHint(t *testing.T) {
	for word, want := range map[string]string{
		"cat":       "_ _ _",
		"ice cream": "_ _ _   _ _ _ _ _",
		"café":      "_ _ _ _",
		"":          "",
	} {
		if got := Hint(word); got != want {
			t.Errorf("Hint(%q) = %q, want %q", word, got, want)
		}
	}
}

type oneWord string

func (w oneWord) Next() string { return string(w) }

// TestStateForWordVisibility pins the secret-word rules directly: artists
// see it during the round, guessers and waiting players only get the hint,
// and everyone sees it once the round is over.
func TestStateForWordVisibility(t *testing.T) {
	cfg := Config{NewWords: func() game.WordSource { return oneWord("rocket") }}.withDefaults()
	r := newRoom("T", cfg, nil)
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		r.game.AddPlayer(id, id)
	}
	r.game.SetConnected("p4", false) // will get no role
	if st := r.stateFor("p1"); st.Word != "" || st.Hint != "" || st.Phase != "lobby" {
		t.Fatalf("lobby state leaks: %+v", st)
	}
	if err := r.game.StartRound(cfg.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		st := r.stateFor(id)
		switch r.game.RoleOf(id) {
		case game.RoleArtist:
			if st.Word != "rocket" || st.Hint != "" {
				t.Errorf("artist %s: %+v", id, st)
			}
		default:
			if st.Word != "" || st.Hint != "_ _ _ _ _ _" {
				t.Errorf("non-artist %s (%q) sees word: %+v", id, r.game.RoleOf(id), st)
			}
		}
	}
	r.game.Tick(cfg.Now().Add(time.Hour)) // timeout
	for _, id := range []string{"p1", "p2", "p3", "p4"} {
		if st := r.stateFor(id); st.Word != "rocket" {
			t.Errorf("%s not shown word after round: %+v", id, st)
		}
	}
}

// fakeClock is a manually advanced clock.
type fakeClock struct{ t time.Time }

func (f *fakeClock) Now() time.Time { return f.t }

// drain returns the types of all frames queued for c.
func drain(c *client) []string {
	var out []string
	for {
		select {
		case b := <-c.send:
			var m struct{ Type string }
			json.Unmarshal(b, &m)
			out = append(out, m.Type)
		default:
			return out
		}
	}
}

// TestGuessAfterUnannouncedTimeout: a correct guess that reaches the room
// after the deadline, before any tick announced the timeout, must not win,
// and everyone must still get the timeout's round_over.
func TestGuessAfterUnannouncedTimeout(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	cfg := Config{Now: clk.Now, NewWords: func() game.WordSource { return oneWord("rocket") }}.withDefaults()
	r := newRoom("T", cfg, nil)
	clients := map[string]*client{}
	for _, name := range []string{"A", "B", "C"} {
		c := newClient(nil)
		if err := r.join(name, nil, "", c); err != nil {
			t.Fatal(err)
		}
		clients[c.playerID] = c
	}
	r.requestStart(clients["p1"])
	var guesser *client
	for id, c := range clients {
		if r.game.RoleOf(id) == game.RoleGuesser {
			guesser = c
		}
		drain(c)
	}
	clk.t = clk.t.Add(r.game.Config().RoundDuration + time.Second) // no tick ran
	r.chat(guesser, "rocket")

	if res := r.game.LastResult(); res == nil || res.Outcome != game.OutcomeLoss {
		t.Fatalf("result = %+v, want a loss", res)
	}
	// Everyone hears about the timeout before the (now harmless: the word
	// is revealed) late guess shows up as chat.
	for id, c := range clients {
		types := drain(c)
		ro, ch := slices.Index(types, OutRoundOver), slices.Index(types, OutChat)
		if ro < 0 || ch < ro {
			t.Errorf("%s got %v", id, types)
		}
	}
}
