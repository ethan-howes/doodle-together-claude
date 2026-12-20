package words

import (
	"math/rand/v2"
	"testing"

	"doodle-together/internal/game"
)

func TestListIsCleanAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range List() {
		if seen[w] {
			t.Errorf("duplicate word %q", w)
		}
		seen[w] = true
	}
	if len(seen) < 50 {
		t.Errorf("only %d words", len(seen))
	}
}

func TestDeckNoRepeatsUntilExhausted(t *testing.T) {
	list := []string{"a", "b", "c", "d"}
	d := NewDeck(list, rand.New(rand.NewPCG(1, 2)))
	for cycle := range 3 {
		seen := map[string]bool{}
		for range list {
			w := d.Next()
			if seen[w] {
				t.Fatalf("cycle %d: %q repeated before deck exhausted", cycle, w)
			}
			seen[w] = true
		}
	}
}

// TestNoTypoTwins: no word may be within another's typo tolerance, or
// guessing one word would count as a correct guess for the other.
func TestNoTypoTwins(t *testing.T) {
	list := List()
	for i, a := range list {
		for _, b := range list[i+1:] {
			if game.Match(a, b) == game.Correct || game.Match(b, a) == game.Correct {
				t.Errorf("%q and %q are typo-equivalent", a, b)
			}
		}
	}
}
