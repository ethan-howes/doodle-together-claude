// Package words supplies secret words from an embedded list.
package words

import (
	_ "embed"
	"math/rand/v2"
	"strings"
)

//go:embed words.txt
var raw string

// List returns the embedded word list (one entry per non-blank line).
func List() []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if w := strings.TrimSpace(line); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Deck deals words in a shuffled order and reshuffles only once every word
// has been used, so a room never repeats a word until the list runs out.
type Deck struct {
	words []string
	next  int
	rng   *rand.Rand
}

// NewDeck returns a deck over words shuffled by rng. Pass a seeded rng for
// reproducible tests; nil uses a random seed.
func NewDeck(words []string, rng *rand.Rand) *Deck {
	if rng == nil {
		rng = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	}
	d := &Deck{words: append([]string(nil), words...), rng: rng}
	d.shuffle()
	return d
}

// Next returns the next word, reshuffling when the deck is exhausted.
func (d *Deck) Next() string {
	if d.next >= len(d.words) {
		d.shuffle()
	}
	w := d.words[d.next]
	d.next++
	return w
}

func (d *Deck) shuffle() {
	d.rng.Shuffle(len(d.words), func(i, j int) { d.words[i], d.words[j] = d.words[j], d.words[i] })
	d.next = 0
}
