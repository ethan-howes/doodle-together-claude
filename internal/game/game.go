// Package game implements the rules of Doodle Together as a pure state
// machine: players, role rotation, the secret word, the round timer, guess
// checking and scoring. It does no I/O and reads no clock. Callers pass the
// current time in, which makes every transition deterministic to test. It
// is not safe for concurrent use (the room goroutine owns it).
package game

import (
	"errors"
	"slices"
	"time"
)

// Role is what a player does in the current round.
type Role string

const (
	RoleNone    Role = ""        // waiting (lobby, or joined between rounds)
	RoleArtist  Role = "artist"  // sees the word, draws
	RoleGuesser Role = "guesser" // watches, guesses
)

// Phase is the game's top-level state.
//
//	Lobby --StartRound--> Playing --correct guess / timeout / abort--> RoundOver
//	RoundOver --intermission elapses--> Playing (enough players) | Lobby
type Phase string

const (
	PhaseLobby     Phase = "lobby"
	PhasePlaying   Phase = "playing"
	PhaseRoundOver Phase = "round_over"
)

// Outcome is how a round ended.
type Outcome string

const (
	OutcomeWin     Outcome = "win"     // someone guessed the word
	OutcomeLoss    Outcome = "loss"    // timer ran out
	OutcomeAborted Outcome = "aborted" // too many players left to continue
)

// WordSource supplies secret words.
type WordSource interface{ Next() string }

// Config holds the tunable rules.
type Config struct {
	RoundDuration time.Duration
	Intermission  time.Duration // pause on the results screen between rounds
	NumArtists    int
	MinGuessers   int
	GuesserPoints int // to the player who guesses correctly
	ArtistPoints  int // to each artist when their round is won
	Words         WordSource
}

// DefaultConfig returns the rules from the spec: 90s rounds, two artists and
// at least one guesser.
func DefaultConfig(words WordSource) Config {
	return Config{
		RoundDuration: 90 * time.Second,
		Intermission:  6 * time.Second,
		NumArtists:    2,
		MinGuessers:   1,
		GuesserPoints: 100,
		ArtistPoints:  50,
		Words:         words,
	}
}

// MinPlayers is the number of connected players needed to start a round.
func (c Config) MinPlayers() int { return c.NumArtists + c.MinGuessers }

// Player is one participant. Score persists across rounds.
type Player struct {
	ID        string
	Name      string
	Score     int
	Role      Role
	Connected bool
}

// RoundResult summarizes a finished round.
type RoundResult struct {
	Round     int
	Outcome   Outcome
	Word      string
	WinnerID  string         // guesser who got it (win only)
	Points    map[string]int // points awarded this round, by player ID
	StartedAt time.Time      // when the round started
	EndedAt   time.Time      // when it was won, ran out or was aborted
}

// GuessOutcome reports what a chat message did.
type GuessOutcome struct {
	// Counted is true if the message was evaluated as a guess (a guesser
	// during an active round). Otherwise it is ordinary chat.
	Counted bool
	Result  MatchResult
	// Ended is set when this guess won the round.
	Ended *RoundResult
	// Expired is set when the round had already run out at the time of
	// the guess: the guess did not count, and the round ended as a loss.
	// The caller must announce that result.
	Expired *RoundResult
}

// Errors returned by StartRound.
var (
	ErrRoundInProgress  = errors.New("a round is already in progress")
	ErrNotEnoughPlayers = errors.New("not enough players to start")
	ErrDuplicatePlayer  = errors.New("player already in game")
)

// Game is the per-room game state.
type Game struct {
	cfg      Config
	phase    Phase
	players  []*Player // join order; drives role rotation
	round    int       // rounds started so far
	rotation int       // rotation offset counter
	word     string
	started  time.Time // when the current (or last) round started
	deadline time.Time // end of round (Playing) or of intermission (RoundOver)
	last     *RoundResult
}

// New creates a game in the lobby.
func New(cfg Config) *Game {
	return &Game{cfg: cfg, phase: PhaseLobby}
}

// Phase returns the current phase.
func (g *Game) Phase() Phase { return g.phase }

// Round returns the number of the current (or last) round, starting at 1.
func (g *Game) Round() int { return g.round }

// Word returns the secret word of the current or last round ("" before the
// first round). Callers must only reveal it to artists while Playing.
func (g *Game) Word() string { return g.word }

// LastResult returns the most recent round's result, or nil.
func (g *Game) LastResult() *RoundResult { return g.last }

// Config returns the game's rules.
func (g *Game) Config() Config { return g.cfg }

// TimeLeft returns the time remaining in the round or intermission.
func (g *Game) TimeLeft(now time.Time) time.Duration {
	if g.phase == PhaseLobby {
		return 0
	}
	return max(0, g.deadline.Sub(now))
}

// Players returns a copy of all players in join order.
func (g *Game) Players() []Player {
	out := make([]Player, len(g.players))
	for i, p := range g.players {
		out[i] = *p
	}
	return out
}

// Player returns a copy of one player.
func (g *Game) Player(id string) (Player, bool) {
	if p := g.find(id); p != nil {
		return *p, true
	}
	return Player{}, false
}

// RoleOf returns id's role in the current round (RoleNone if unknown).
func (g *Game) RoleOf(id string) Role {
	if p := g.find(id); p != nil {
		return p.Role
	}
	return RoleNone
}

// CanStart reports whether a new round could start now.
func (g *Game) CanStart() bool {
	return g.phase != PhasePlaying && g.connectedCount() >= g.cfg.MinPlayers()
}

// AddPlayer adds a connected player. Someone joining mid-round becomes a
// guesser right away; otherwise they wait for the next role assignment.
func (g *Game) AddPlayer(id, name string) error {
	if g.find(id) != nil {
		return ErrDuplicatePlayer
	}
	p := &Player{ID: id, Name: name, Connected: true}
	if g.phase == PhasePlaying {
		p.Role = RoleGuesser
	}
	g.players = append(g.players, p)
	return nil
}

// SetConnected marks a player connected or disconnected. Disconnected
// players keep their slot, role and score (see the reconnect grace period
// in the room package) but are skipped when assigning new roles. A player
// who was offline when the current round started comes back as a guesser,
// just like someone joining mid-round.
func (g *Game) SetConnected(id string, connected bool) {
	if p := g.find(id); p != nil {
		p.Connected = connected
		if connected && g.phase == PhasePlaying && p.Role == RoleNone {
			p.Role = RoleGuesser
		}
	}
}

// RemovePlayer drops a player for good. If that leaves an active round
// without enough artists or guessers, the round is aborted and its result
// returned.
func (g *Game) RemovePlayer(id string, now time.Time) *RoundResult {
	i := slices.IndexFunc(g.players, func(p *Player) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	g.players = slices.Delete(g.players, i, i+1)
	if len(g.players) == 0 {
		g.phase = PhaseLobby
		return nil
	}
	if g.phase == PhasePlaying {
		artists, guessers := g.roleCounts()
		if artists < g.cfg.NumArtists || guessers < g.cfg.MinGuessers {
			return g.endRound(OutcomeAborted, "", now)
		}
	}
	return nil
}

// StartRound assigns roles, picks a word and starts the timer.
//
// Roles rotate through the connected players in join order: round k's
// artists are the NumArtists players starting at offset k*NumArtists
// (mod n), and everyone else guesses. With n players, everyone is an artist
// and a guesser within n rounds, whatever n is.
func (g *Game) StartRound(now time.Time) error {
	if g.phase == PhasePlaying {
		return ErrRoundInProgress
	}
	eligible := make([]*Player, 0, len(g.players))
	for _, p := range g.players {
		p.Role = RoleNone
		if p.Connected {
			eligible = append(eligible, p)
		}
	}
	if len(eligible) < g.cfg.MinPlayers() {
		return ErrNotEnoughPlayers
	}
	n := len(eligible)
	offset := (g.rotation * g.cfg.NumArtists) % n
	for i, p := range eligible {
		// position of p relative to the offset, wrapping around
		if (i-offset+n)%n < g.cfg.NumArtists {
			p.Role = RoleArtist
		} else {
			p.Role = RoleGuesser
		}
	}
	g.rotation++
	g.round++
	g.word = g.cfg.Words.Next()
	g.phase = PhasePlaying
	g.started = now
	g.deadline = now.Add(g.cfg.RoundDuration)
	return nil
}

// Guess evaluates a chat message from player id. Only guessers' messages
// during an active round count; the first Correct one wins the round. A
// message that contains the word ("is it a rocket?") also counts as
// correct: the guesser did get it, and the line must not be shown to others.
func (g *Game) Guess(id, text string, now time.Time) GuessOutcome {
	// A guess that arrives after the deadline cannot win.
	if expired := g.expire(now); expired != nil {
		return GuessOutcome{Expired: expired}
	}
	p := g.find(id)
	if g.phase != PhasePlaying || p == nil || p.Role != RoleGuesser {
		return GuessOutcome{}
	}
	res := Match(text, g.word)
	if res != Correct && ContainsWord(text, g.word) {
		res = Correct
	}
	out := GuessOutcome{Counted: true, Result: res}
	if res == Correct {
		out.Ended = g.endRound(OutcomeWin, id, now)
	}
	return out
}

// Tick advances time: it ends a round whose timer ran out (a loss), and
// after the intermission starts the next round or returns to the lobby.
// It returns the result of a round that just ended, and whether a new round
// just started.
func (g *Game) Tick(now time.Time) (ended *RoundResult, started bool) {
	if ended = g.expire(now); ended != nil {
		return ended, false
	}
	if g.phase == PhaseRoundOver && !now.Before(g.deadline) {
		if g.StartRound(now) == nil {
			return nil, true
		}
		g.phase = PhaseLobby
		for _, p := range g.players {
			p.Role = RoleNone
		}
	}
	return nil, false
}

// expire ends the round as a loss if its deadline has passed.
func (g *Game) expire(now time.Time) *RoundResult {
	if g.phase == PhasePlaying && !now.Before(g.deadline) {
		return g.endRound(OutcomeLoss, "", now)
	}
	return nil
}

// endRound records the result, awards points and starts the intermission.
// On a win, the guesser and every artist of the round score, including an
// artist who is briefly disconnected.
func (g *Game) endRound(outcome Outcome, winner string, now time.Time) *RoundResult {
	res := &RoundResult{Round: g.round, Outcome: outcome, Word: g.word, WinnerID: winner, Points: map[string]int{},
		StartedAt: g.started, EndedAt: now}
	if outcome == OutcomeWin {
		for _, p := range g.players {
			switch {
			case p.ID == winner:
				p.Score += g.cfg.GuesserPoints
				res.Points[p.ID] = g.cfg.GuesserPoints
			case p.Role == RoleArtist:
				p.Score += g.cfg.ArtistPoints
				res.Points[p.ID] = g.cfg.ArtistPoints
			}
		}
	}
	g.phase = PhaseRoundOver
	g.deadline = now.Add(g.cfg.Intermission)
	g.last = res
	return res
}

func (g *Game) roleCounts() (artists, guessers int) {
	for _, p := range g.players {
		switch p.Role {
		case RoleArtist:
			artists++
		case RoleGuesser:
			guessers++
		}
	}
	return
}

func (g *Game) connectedCount() int {
	n := 0
	for _, p := range g.players {
		if p.Connected {
			n++
		}
	}
	return n
}

func (g *Game) find(id string) *Player {
	for _, p := range g.players {
		if p.ID == id {
			return p
		}
	}
	return nil
}
