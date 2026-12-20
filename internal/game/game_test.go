package game

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// fixedWords deals words in order, cycling.
type fixedWords struct {
	list []string
	i    int
}

func (f *fixedWords) Next() string {
	w := f.list[f.i%len(f.list)]
	f.i++
	return w
}

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newGame(t *testing.T, n int, words ...string) *Game {
	t.Helper()
	if len(words) == 0 {
		words = []string{"apple"}
	}
	g := New(DefaultConfig(&fixedWords{list: words}))
	for i := range n {
		if err := g.AddPlayer(fmt.Sprintf("p%d", i+1), fmt.Sprintf("P%d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

func roles(g *Game) (artists, guessers []string) {
	for _, p := range g.Players() {
		switch p.Role {
		case RoleArtist:
			artists = append(artists, p.ID)
		case RoleGuesser:
			guessers = append(guessers, p.ID)
		}
	}
	return
}

func firstGuesser(t *testing.T, g *Game) string {
	t.Helper()
	_, gs := roles(g)
	if len(gs) == 0 {
		t.Fatal("no guessers")
	}
	return gs[0]
}

func TestStartRequiresThreePlayers(t *testing.T) {
	g := newGame(t, 2)
	if g.CanStart() {
		t.Fatal("CanStart with 2 players")
	}
	if err := g.StartRound(t0); !errors.Is(err, ErrNotEnoughPlayers) {
		t.Fatalf("got %v, want ErrNotEnoughPlayers", err)
	}
	if g.Phase() != PhaseLobby {
		t.Fatalf("phase %s, want lobby", g.Phase())
	}
	g.AddPlayer("p3", "P3")
	if err := g.StartRound(t0); err != nil {
		t.Fatal(err)
	}
	a, gs := roles(g)
	if g.Phase() != PhasePlaying || len(a) != 2 || len(gs) != 1 || g.Round() != 1 || g.Word() != "apple" {
		t.Fatalf("after start: phase=%s artists=%v guessers=%v round=%d word=%q", g.Phase(), a, gs, g.Round(), g.Word())
	}
	if err := g.StartRound(t0); !errors.Is(err, ErrRoundInProgress) {
		t.Fatalf("second start: got %v", err)
	}
}

func TestDisconnectedPlayersDontCountTowardStart(t *testing.T) {
	g := newGame(t, 3)
	g.SetConnected("p2", false)
	if g.CanStart() || g.StartRound(t0) == nil {
		t.Fatal("started with only 2 connected players")
	}
}

// TestRoleRotationCoversEveryone: for any player count, within n rounds
// every player has been both an artist and a guesser, each round has exactly
// two artists, and the rest guess.
func TestRoleRotationCoversEveryone(t *testing.T) {
	for n := 3; n <= 9; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			g := newGame(t, n)
			wasArtist, wasGuesser := map[string]bool{}, map[string]bool{}
			now := t0
			for range n {
				if err := g.StartRound(now); err != nil {
					t.Fatal(err)
				}
				a, gs := roles(g)
				if len(a) != 2 || len(gs) != n-2 {
					t.Fatalf("round %d: %d artists, %d guessers", g.Round(), len(a), len(gs))
				}
				for _, id := range a {
					wasArtist[id] = true
				}
				for _, id := range gs {
					wasGuesser[id] = true
				}
				// End by timeout; the next StartRound comes from RoundOver.
				now = now.Add(g.Config().RoundDuration)
				if ended, _ := g.Tick(now); ended == nil {
					t.Fatal("round did not time out")
				}
			}
			for _, p := range g.Players() {
				if !wasArtist[p.ID] || !wasGuesser[p.ID] {
					t.Errorf("%s: artist=%v guesser=%v", p.ID, wasArtist[p.ID], wasGuesser[p.ID])
				}
			}
		})
	}
}

func TestRotationAdvancesEachRound(t *testing.T) {
	g := newGame(t, 3)
	g.StartRound(t0)
	a1, _ := roles(g)
	g.Tick(t0.Add(90 * time.Second))                   // loss
	ended, started := g.Tick(t0.Add(96 * time.Second)) // intermission over
	if ended != nil || !started || g.Phase() != PhasePlaying || g.Round() != 2 {
		t.Fatalf("next round did not auto-start: phase=%s round=%d", g.Phase(), g.Round())
	}
	a2, _ := roles(g)
	if fmt.Sprint(a1) == fmt.Sprint(a2) {
		t.Fatalf("artists did not rotate: %v then %v", a1, a2)
	}
}

func TestTimeoutIsLossAndRevealsWord(t *testing.T) {
	g := newGame(t, 3, "rocket")
	g.StartRound(t0)
	if left := g.TimeLeft(t0.Add(30 * time.Second)); left != 60*time.Second {
		t.Fatalf("TimeLeft = %v, want 60s", left)
	}
	if ended, _ := g.Tick(t0.Add(89 * time.Second)); ended != nil {
		t.Fatal("round ended early")
	}
	ended, _ := g.Tick(t0.Add(90 * time.Second))
	if ended == nil || ended.Outcome != OutcomeLoss || ended.Word != "rocket" || len(ended.Points) != 0 {
		t.Fatalf("timeout result = %+v", ended)
	}
	if g.Phase() != PhaseRoundOver {
		t.Fatalf("phase %s", g.Phase())
	}
	for _, p := range g.Players() {
		if p.Score != 0 {
			t.Errorf("%s scored %d on a loss", p.ID, p.Score)
		}
	}
}

func TestCorrectGuessWinsAndScores(t *testing.T) {
	g := newGame(t, 4, "rocket")
	g.StartRound(t0)
	artists, guessers := roles(g)

	if out := g.Guess(guessers[0], "rocckett!!", t0); !out.Counted || out.Result != Close || out.Ended != nil {
		t.Fatalf("near miss: %+v", out)
	}
	if out := g.Guess(artists[0], "rocket", t0); out.Counted {
		t.Fatal("artist guess was counted")
	}
	out := g.Guess(guessers[1], " Rockt ", t0.Add(10*time.Second))
	if !out.Counted || out.Result != Correct || out.Ended == nil {
		t.Fatalf("correct guess: %+v", out)
	}
	r := out.Ended
	if r.Outcome != OutcomeWin || r.WinnerID != guessers[1] || r.Word != "rocket" {
		t.Fatalf("result %+v", r)
	}
	want := map[string]int{guessers[1]: 100, artists[0]: 50, artists[1]: 50, guessers[0]: 0}
	for _, p := range g.Players() {
		if p.Score != want[p.ID] {
			t.Errorf("%s score %d, want %d", p.ID, p.Score, want[p.ID])
		}
	}
	// The round is over: a later correct guess does nothing.
	if out := g.Guess(guessers[0], "rocket", t0.Add(11*time.Second)); out.Counted || out.Ended != nil {
		t.Fatalf("guess after win counted: %+v", out)
	}
}

func TestGuessAfterDeadlineCannotWin(t *testing.T) {
	g := newGame(t, 3, "rocket")
	g.StartRound(t0)
	out := g.Guess(firstGuesser(t, g), "rocket", t0.Add(91*time.Second))
	if out.Counted || out.Ended != nil || out.Expired == nil || out.Expired.Outcome != OutcomeLoss {
		t.Fatalf("late guess: %+v", out)
	}
	if r := g.LastResult(); r == nil || r.Outcome != OutcomeLoss {
		t.Fatalf("round should have expired as a loss: %+v", r)
	}
}

func TestGuessContainingWordWins(t *testing.T) {
	g := newGame(t, 3, "rocket")
	g.StartRound(t0)
	out := g.Guess(firstGuesser(t, g), "is it a ROCKET?", t0)
	if out.Result != Correct || out.Ended == nil || out.Ended.Outcome != OutcomeWin {
		t.Fatalf("got %+v", out)
	}
}

func TestScoresAccumulateAcrossRounds(t *testing.T) {
	g := newGame(t, 3, "cat", "dog", "sun")
	now := t0
	total := map[string]int{}
	for range 3 {
		if err := g.StartRound(now); err != nil {
			t.Fatal(err)
		}
		a, gs := roles(g)
		g.Guess(gs[0], g.Word(), now)
		total[gs[0]] += 100
		for _, id := range a {
			total[id] += 50
		}
	}
	for _, p := range g.Players() {
		if p.Score != total[p.ID] {
			t.Errorf("%s: %d, want %d", p.ID, p.Score, total[p.ID])
		}
	}
	// Over 3 rounds with 3 players everyone guessed once and drew twice.
	for _, p := range g.Players() {
		if p.Score != 200 {
			t.Errorf("%s: %d, want 200", p.ID, p.Score)
		}
	}
}

func TestMidRoundJoinerIsGuesser(t *testing.T) {
	g := newGame(t, 3)
	g.StartRound(t0)
	g.AddPlayer("p9", "Late")
	if g.RoleOf("p9") != RoleGuesser {
		t.Fatalf("late joiner role %q", g.RoleOf("p9"))
	}
	if g.AddPlayer("p9", "Again") == nil {
		t.Fatal("duplicate ID accepted")
	}
}

func TestRemovingArtistAbortsRound(t *testing.T) {
	g := newGame(t, 3)
	g.StartRound(t0)
	a, _ := roles(g)
	r := g.RemovePlayer(a[0], t0.Add(5*time.Second))
	if r == nil || r.Outcome != OutcomeAborted || g.Phase() != PhaseRoundOver {
		t.Fatalf("result %+v phase %s", r, g.Phase())
	}
	// After the intermission there are too few players: back to the lobby.
	if _, started := g.Tick(t0.Add(time.Minute)); started || g.Phase() != PhaseLobby {
		t.Fatalf("phase %s started=%v", g.Phase(), started)
	}
	for _, p := range g.Players() {
		if p.Role != RoleNone {
			t.Errorf("%s still has role %s in lobby", p.ID, p.Role)
		}
	}
}

func TestRemovingSpareGuesserKeepsRoundGoing(t *testing.T) {
	g := newGame(t, 4)
	g.StartRound(t0)
	_, gs := roles(g)
	if r := g.RemovePlayer(gs[0], t0); r != nil || g.Phase() != PhasePlaying {
		t.Fatalf("round aborted unnecessarily: %+v", r)
	}
	if r := g.RemovePlayer(gs[1], t0); r == nil || r.Outcome != OutcomeAborted {
		t.Fatalf("last guesser left but round continued: %+v", r)
	}
}

func TestDisconnectedArtistStillScores(t *testing.T) {
	g := newGame(t, 3, "sun")
	g.StartRound(t0)
	a, gs := roles(g)
	g.SetConnected(a[0], false) // within the reconnect grace period
	g.Guess(gs[0], "sun", t0)
	if p, _ := g.Player(a[0]); p.Score != 50 {
		t.Fatalf("disconnected artist score %d", p.Score)
	}
}

func TestOfflineAtStartRejoinsAsGuesser(t *testing.T) {
	g := newGame(t, 4, "sun")
	g.SetConnected("p4", false)
	g.StartRound(t0)
	if g.RoleOf("p4") != RoleNone {
		t.Fatalf("offline player got role %q", g.RoleOf("p4"))
	}
	g.SetConnected("p4", true)
	if g.RoleOf("p4") != RoleGuesser {
		t.Fatalf("returning player role %q, want guesser", g.RoleOf("p4"))
	}
	if out := g.Guess("p4", "sun", t0); out.Ended == nil {
		t.Fatal("returning player could not win")
	}
}

func TestEveryoneLeavingReturnsToLobby(t *testing.T) {
	g := newGame(t, 3)
	g.StartRound(t0)
	for _, p := range g.Players() {
		g.RemovePlayer(p.ID, t0)
	}
	if g.Phase() != PhaseLobby || len(g.Players()) != 0 {
		t.Fatalf("phase %s players %d", g.Phase(), len(g.Players()))
	}
}

func TestRoundResultTimes(t *testing.T) {
	g := newGame(t, 3)
	if err := g.StartRound(t0); err != nil {
		t.Fatal(err)
	}
	_, guessers := roles(g)
	won := g.Guess(guessers[0], "apple", t0.Add(12*time.Second)).Ended
	if won == nil || !won.StartedAt.Equal(t0) || !won.EndedAt.Equal(t0.Add(12*time.Second)) {
		t.Fatalf("win result times: %+v", won)
	}

	// Next round starts after the intermission and times out.
	start2 := t0.Add(12*time.Second + g.Config().Intermission)
	if _, started := g.Tick(start2); !started {
		t.Fatal("round 2 did not start")
	}
	end2 := start2.Add(g.Config().RoundDuration)
	lost, _ := g.Tick(end2)
	if lost == nil || lost.Round != 2 || !lost.StartedAt.Equal(start2) || !lost.EndedAt.Equal(end2) {
		t.Fatalf("timeout result times: %+v", lost)
	}
}
