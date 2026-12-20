package room

import (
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
