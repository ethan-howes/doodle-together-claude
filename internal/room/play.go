package room

import (
	"fmt"
	"strings"
	"time"

	"github.com/coder/websocket"

	"doodle-together/internal/game"
)

// This file connects the room's event loop to the game state machine:
// joining and leaving, starting rounds, the timer, and the per-recipient
// state that keeps the secret word away from guessers.

func (r *Room) join(name string, c *client) error {
	for _, p := range r.game.Players() {
		if strings.EqualFold(p.Name, name) {
			return fmt.Errorf("the name %q is already taken in this room", name)
		}
	}
	r.nextID++
	id := fmt.Sprintf("p%d", r.nextID)
	if err := r.game.AddPlayer(id, name); err != nil {
		return err
	}
	c.playerID = id
	r.clients[id] = c

	r.sendTo(c, Welcome{Type: OutWelcome, You: id, Room: r.Code})
	r.sendTo(c, Snapshot{Type: OutSnapshot, Strokes: r.canvas.Snapshot()})
	r.broadcastState()
	r.broadcast(System{Type: OutSystem, Kind: "join", Text: name + " joined"}, "")
	return nil
}

// leave handles a closed connection: the player is removed from the game.
func (r *Room) leave(c *client) {
	if r.clients[c.playerID] != c {
		return // stale connection
	}
	r.removePlayer(c.playerID)
}

func (r *Room) removePlayer(id string) {
	if p, ok := r.game.Player(id); ok {
		r.broadcast(System{Type: OutSystem, Kind: "leave", Text: p.Name + " left"}, id)
	}
	if c := r.clients[id]; c != nil {
		c.kick(websocket.StatusNormalClosure, "left")
		delete(r.clients, id)
	}
	r.endStrokes(id)
	if res := r.game.RemovePlayer(id, r.cfg.Now()); res != nil {
		r.roundEnded(res)
	}
	if len(r.game.Players()) == 0 {
		r.emptySince = r.cfg.Now()
	}
	r.broadcastState()
	r.lastPhase = r.game.Phase()
}

// endStrokes finishes any of the player's strokes still in progress.
func (r *Room) endStrokes(id string) {
	for _, sid := range r.canvas.EndAll(id) {
		r.broadcast(StrokeEnd{Type: OutStrokeEnd, ID: sid}, "")
	}
}

// isArtist reports whether the player may draw right now.
func (r *Room) isArtist(id string) bool {
	return r.game.Phase() == game.PhasePlaying && r.game.RoleOf(id) == game.RoleArtist
}

// requestStart starts the first round on a player's request. Later rounds
// start automatically after each intermission.
func (r *Room) requestStart(c *client) {
	if r.game.Phase() != game.PhaseLobby {
		r.sendError(c, "the game has already started")
		return
	}
	if err := r.game.StartRound(r.cfg.Now()); err != nil {
		r.sendError(c, fmt.Sprintf("need at least %d connected players to start", r.game.Config().MinPlayers()))
		return
	}
	r.roundStarted()
}

// tick advances the game clock and keeps clients' countdowns in sync.
func (r *Room) tick() {
	if !r.advance() && r.game.Phase() != game.PhaseLobby {
		r.broadcast(Tick{Type: OutTick, Phase: string(r.game.Phase()), TimeLeftMs: r.game.TimeLeft(r.cfg.Now()).Milliseconds()}, "")
	}
}

// advance applies any time-based transition that is due (round timeout,
// end of intermission) and announces it. It reports whether anything
// changed. Called on every tick and before handling a guess, so a guess
// never races an unannounced timeout.
func (r *Room) advance() bool {
	return r.advanceAt(r.cfg.Now())
}

// advanceAt is advance with an explicit time, so a caller can judge an
// event at the same instant it settled the clock.
func (r *Room) advanceAt(now time.Time) bool {
	ended, started := r.game.Tick(now)
	changed := true
	switch {
	case ended != nil:
		r.roundEnded(ended)
		r.broadcastState()
	case started:
		r.roundStarted()
	case r.game.Phase() != r.lastPhase:
		// e.g. intermission → lobby because too few players remain
		r.broadcastState()
	default:
		changed = false
	}
	r.lastPhase = r.game.Phase()
	return changed
}

// roundStarted clears the canvas and tells everyone their new role (and the
// artists the word).
func (r *Room) roundStarted() {
	r.canvas.Reset()
	r.broadcast(Snapshot{Type: OutSnapshot, Strokes: []Stroke{}}, "")
	r.broadcastState()
	r.lastPhase = r.game.Phase()
}

// roundEnded finishes in-flight strokes and reveals the word to everyone.
// The drawing stays on screen during the intermission.
func (r *Room) roundEnded(res *game.RoundResult) {
	for _, p := range r.game.Players() {
		r.endStrokes(p.ID)
	}
	msg := RoundOver{
		Type:    OutRoundOver,
		Round:   res.Round,
		Outcome: string(res.Outcome),
		Word:    res.Word,
		Winner:  res.WinnerID,
		Points:  res.Points,
	}
	if p, ok := r.game.Player(res.WinnerID); ok {
		msg.WinnerName = p.Name
	}
	r.broadcast(msg, "")
	r.lastPhase = r.game.Phase()
}

// broadcastState sends every client its own view of the room.
func (r *Room) broadcastState() {
	for id, c := range r.clients {
		r.sendTo(c, r.stateFor(id))
	}
}

// stateFor builds the room state as player id may see it.
func (r *Room) stateFor(id string) State {
	g := r.game
	now := r.cfg.Now()
	players := g.Players()
	views := make([]PlayerView, len(players))
	for i, p := range players {
		views[i] = PlayerView{ID: p.ID, Name: p.Name, Role: string(p.Role), Score: p.Score, Connected: p.Connected}
	}
	st := State{
		Type:       OutState,
		Phase:      string(g.Phase()),
		Round:      g.Round(),
		TimeLeftMs: g.TimeLeft(now).Milliseconds(),
		Players:    views,
		MinPlayers: g.Config().MinPlayers(),
		CanStart:   g.Phase() == game.PhaseLobby && g.CanStart(),
	}
	switch g.Phase() {
	case game.PhasePlaying:
		if g.RoleOf(id) == game.RoleArtist {
			st.Word = g.Word()
		} else {
			st.Hint = Hint(g.Word())
		}
	case game.PhaseRoundOver:
		st.Word = g.Word() // revealed to everyone
	}
	return st
}

// Hint masks a word for guessers: one underscore per letter, with the
// gaps between words kept, e.g. "ice cream" -> "_ _ _   _ _ _ _ _".
func Hint(word string) string {
	var parts []string
	for _, w := range strings.Fields(word) {
		parts = append(parts, strings.TrimSpace(strings.Repeat("_ ", len([]rune(w)))))
	}
	return strings.Join(parts, "   ")
}
