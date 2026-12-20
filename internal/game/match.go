package game

import (
	"strings"
	"unicode"
)

// MatchResult classifies a guess against the secret word.
type MatchResult int

const (
	Miss    MatchResult = iota // not close
	Close                      // one edit beyond tolerance: worth a hint
	Correct                    // within tolerance
)

func (m MatchResult) String() string {
	switch m {
	case Correct:
		return "correct"
	case Close:
		return "close"
	default:
		return "miss"
	}
}

// Normalize prepares text for comparison. It lower-cases, drops
// punctuation and symbols ("rocket!" → "rocket", "it's" → "its"), and
// collapses whitespace, hyphens and underscores into single spaces, so
// "Ice-Cream!", " ice   cream " and "ice_cream" all compare equal.
func Normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '-' || r == '_':
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Tolerance is the number of typos (edits) accepted for a word of n runes:
// none for very short words (where one edit changes the word entirely), one
// for medium words, two for long ones.
func Tolerance(n int) int {
	switch {
	case n <= 3:
		return 0
	case n <= 7:
		return 1
	default:
		return 2
	}
}

// Match compares a guess with the secret word using edit distance after
// normalization. A guess is Close when it misses by exactly one edit more
// than the tolerance (and the word is long enough for that to be a hint
// rather than a giveaway).
func Match(guess, word string) MatchResult {
	g, w := []rune(Normalize(guess)), []rune(Normalize(word))
	if len(g) == 0 {
		return Miss
	}
	tol := Tolerance(len(w))
	// Cheap reject: lengths alone exceed the closeness window.
	if abs(len(g)-len(w)) > tol+1 {
		return Miss
	}
	d := levenshtein(g, w)
	switch {
	case d <= tol:
		return Correct
	case d == tol+1 && len(w) >= 4:
		return Close
	default:
		return Miss
	}
}

// ContainsWord reports whether text reveals word, to stop artists typing
// the answer in chat. It flags any run of words in text that would count as
// a correct guess, and, for words of 4+ letters, the word hidden inside a
// longer string ("pineapples", "i c e cream"). Short words are only matched
// as whole words, so "cat" doesn't block "concatenate".
func ContainsWord(text, word string) bool {
	t, w := Normalize(text), Normalize(word)
	if w == "" {
		return false
	}
	compact := strings.ReplaceAll(w, " ", "")
	if len([]rune(compact)) >= 4 && strings.Contains(strings.ReplaceAll(t, " ", ""), compact) {
		return true
	}
	tf, n := strings.Fields(t), len(strings.Fields(w))
	for i := 0; i+n <= len(tf); i++ {
		if Match(strings.Join(tf[i:i+n], " "), w) == Correct {
			return true
		}
	}
	return false
}

// levenshtein is the classic two-row edit distance (insert/delete/substitute).
func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
