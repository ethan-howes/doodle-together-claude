package game

import "testing"

func TestMatch(t *testing.T) {
	tests := []struct {
		guess, word string
		want        MatchResult
	}{
		// exact, case and whitespace
		{"apple", "apple", Correct},
		{"  APPLE ", "apple", Correct},
		{"Ice   Cream", "ice cream", Correct},
		{"ice-cream", "ice cream", Correct},
		{"ice_cream", "ice cream", Correct},
		{"rocket!", "rocket", Correct},
		{"  ROCKET?! ", "rocket", Correct},
		{"!!!", "rocket", Miss},
		// typo tolerance: 4–7 runes allow one edit
		{"aple", "apple", Correct},   // deletion
		{"applle", "apple", Correct}, // insertion
		{"appke", "apple", Correct},  // substitution
		{"paple", "apple", Close},    // transposition = 2 edits: close, not correct
		{"apxxe", "apple", Close},
		{"banana", "apple", Miss},
		// long words (8+) allow two edits
		{"elefantt", "elephant", Close},     // 3 edits
		{"elephnt", "elephant", Correct},    // 1 edit
		{"elefant", "elephant", Correct},    // 2 edits
		{"telephone", "elephant", Close},    // 3 edits
		{"giraffe", "elephant", Miss},       // far
		{"butterfly", "butterfly", Correct}, //
		// short words (≤3) must be exact
		{"cat", "cat", Correct},
		{"cot", "cat", Miss},
		{"ca", "cat", Miss},
		// empty / junk
		{"", "apple", Miss},
		{"   ", "apple", Miss},
		{"a", "apple", Miss},
		// unicode counts runes, not bytes
		{"café", "cafe", Correct},
	}
	for _, tt := range tests {
		if got := Match(tt.guess, tt.word); got != tt.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tt.guess, tt.word, got, tt.want)
		}
	}
}

func TestTolerance(t *testing.T) {
	for n, want := range map[int]int{1: 0, 3: 0, 4: 1, 7: 1, 8: 2, 15: 2} {
		if got := Tolerance(n); got != want {
			t.Errorf("Tolerance(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestContainsWord(t *testing.T) {
	tests := []struct {
		text, word string
		want       bool
	}{
		{"it's an APPLE lol", "apple", true},
		{"its a aple", "apple", true},          // typo still leaks it
		{"try i c e cream", "ice cream", true}, // spaced out letters
		{"it's an ice cream cone", "ice cream", true},
		{"draw the stem first", "apple", false},
		{"pineapples", "apple", true}, // 4+ letters: hidden inside a word
		{"cat", "cat", true},
		{"my cat!", "cat", true},
		{"concatenate", "cat", false}, // short words only as whole words
		{"see you sunday", "sun", false},
		{"i want that", "ant", false},
		{"hello", "", false},
	}
	for _, tt := range tests {
		if got := ContainsWord(tt.text, tt.word); got != tt.want {
			t.Errorf("ContainsWord(%q, %q) = %v, want %v", tt.text, tt.word, got, tt.want)
		}
	}
}
