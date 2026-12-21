package room

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"doodle-together/internal/game"
	"doodle-together/internal/history"
)

// This file connects the room's event loop to the game state machine:
// joining and leaving, starting rounds, the timer, and the per-recipient
// state that keeps the secret word away from guessers.

// join adds a client to the room. With a known session token it resumes
// that player (same ID, role and score); otherwise it adds a new player.
func (r *Room) join(name string, nameErr error, token string, c *client) error {
	if id, ok := r.sessions[token]; ok && token != "" {
		r.resume(id, c)
		return nil
	}
	if nameErr != nil {
		return nameErr
	}
	if len(r.game.Players()) >= r.cfg.MaxPlayers {
		return fmt.Errorf("this room is full (%d players)", r.cfg.MaxPlayers)
	}
	expired := token != "" // asked to resume, but that session is gone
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
	token = newToken()
	r.sessions[token] = id
	r.tokens[id] = token
	c.playerID = id
	r.clients[id] = c

	r.sendTo(c, Welcome{Type: OutWelcome, You: id, Room: r.Code, Token: token, SessionExpired: expired})
	r.sendTo(c, Snapshot{Type: OutSnapshot, Strokes: r.canvas.Snapshot()})
	r.broadcastState()
	r.broadcast(System{Type: OutSystem, Kind: "join", Text: name + " joined"}, "")
	return nil
}

// resume reattaches player id to a new connection, replacing any older one,
// and brings the client fully up to date: the canvas, and the state as this
// player sees it (role, word if an artist, time left, scores).
func (r *Room) resume(id string, c *client) {
	if old := r.clients[id]; old != nil {
		old.kick(CloseReplaced, "session opened elsewhere")
		r.endStrokes(id) // the old connection's strokes can't be finished now
	}
	_, wasOffline := r.offline[id]
	delete(r.offline, id)
	r.game.SetConnected(id, true)
	c.playerID = id
	r.clients[id] = c

	r.sendTo(c, Welcome{Type: OutWelcome, You: id, Room: r.Code, Token: r.tokens[id], Resumed: true})
	r.sendTo(c, Snapshot{Type: OutSnapshot, Strokes: r.canvas.Snapshot()})
	if lr := r.game.LastResult(); lr != nil && r.game.Phase() == game.PhaseRoundOver {
		r.sendTo(c, r.roundOverMsg(lr)) // so the results screen can be shown
	}
	r.broadcastState()
	if wasOffline {
		p, _ := r.game.Player(id)
		r.broadcast(System{Type: OutSystem, Kind: "join", Text: p.Name + " is back"}, "")
	}
}

// newToken returns a random 128-bit session token.
func newToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}

// leave handles a closed connection. The player is not removed yet: they
// keep their slot, role and score for the reconnect grace period, shown as
// offline. A round keeps going meanwhile.
func (r *Room) leave(c *client) {
	id := c.playerID
	if r.clients[id] != c {
		return // stale connection (e.g. already replaced by a reconnect)
	}
	delete(r.clients, id)
	r.endStrokes(id)
	r.game.SetConnected(id, false)
	r.offline[id] = r.cfg.Now()
	r.broadcastState()
}

// expireOffline removes players whose reconnect grace period has run out.
func (r *Room) expireOffline() {
	now := r.cfg.Now()
	for id, since := range r.offline {
		if now.Sub(since) >= r.cfg.ReconnectGrace {
			r.removePlayer(id)
		}
	}
}

// removePlayer drops a player for good (grace period over).
func (r *Room) removePlayer(id string) {
	if p, ok := r.game.Player(id); ok {
		r.broadcast(System{Type: OutSystem, Kind: "leave", Text: p.Name + " left"}, id)
	}
	if c := r.clients[id]; c != nil {
		c.kick(websocket.StatusNormalClosure, "left")
		delete(r.clients, id)
	}
	delete(r.offline, id)
	delete(r.chatLimit, id)
	delete(r.sessions, r.tokens[id])
	delete(r.tokens, id)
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
	r.expireOffline()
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
// artists the word). It also captures the round's artists and every
// player's name now, not when the round ends: an artist who leaves
// mid-round is already gone from the game by then, but must still be
// named in the history record.
func (r *Room) roundStarted() {
	r.roundArtists = nil
	r.roundNames = map[string]string{}
	for _, p := range r.game.Players() {
		r.roundNames[p.ID] = p.Name
		if p.Role == game.RoleArtist {
			r.roundArtists = append(r.roundArtists, history.Person{ID: p.ID, Name: p.Name})
		}
	}
	r.canvas.Reset()
	r.broadcast(Snapshot{Type: OutSnapshot, Strokes: []Stroke{}}, "")
	r.broadcastState()
	r.lastPhase = r.game.Phase()
}

// roundEnded finishes in-flight strokes and reveals the word to everyone.
// The drawing stays on screen during the intermission.
//
// This is the one place every round end (win, timeout, abort) passes
// through, exactly once per round, so it is where the round is recorded
// in history. (A resuming player is re-sent round_over by resume, which
// doesn't come through here.) The record is appended before round_over is
// broadcast, so a client that fetches history on round_over always finds
// the round; Append never blocks, so this doesn't delay the broadcast.
func (r *Room) roundEnded(res *game.RoundResult) {
	for _, p := range r.game.Players() {
		r.endStrokes(p.ID)
	}
	r.cfg.History.Append(r.historyRecord(res))
	r.broadcast(r.roundOverMsg(res), "")
	r.lastPhase = r.game.Phase()
}

// historyRecord describes a finished round for the history store. Points
// are listed highest first, then by name, then by ID. Names come from the
// round-start snapshot, so they match the artists list; the live game is
// only a fallback.
func (r *Room) historyRecord(res *game.RoundResult) history.Record {
	name := func(id string) string {
		if n, ok := r.roundNames[id]; ok {
			return n
		}
		p, _ := r.game.Player(id)
		return p.Name
	}
	rec := history.Record{
		Room:       r.Code,
		Round:      res.Round,
		Word:       res.Word,
		Outcome:    string(res.Outcome),
		StartedAt:  res.StartedAt,
		EndedAt:    res.EndedAt,
		DurationMs: res.EndedAt.Sub(res.StartedAt).Milliseconds(),
		Artists:    append([]history.Person{}, r.roundArtists...),
		Points:     []history.Award{},
	}
	if res.WinnerID != "" {
		rec.Winner = &history.Person{ID: res.WinnerID, Name: name(res.WinnerID)}
	}
	for id, pts := range res.Points {
		rec.Points = append(rec.Points, history.Award{ID: id, Name: name(id), Points: pts})
	}
	slices.SortFunc(rec.Points, func(a, b history.Award) int {
		return cmp.Or(cmp.Compare(b.Points, a.Points), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return rec
}

// roundOverMsg describes a finished round.
func (r *Room) roundOverMsg(res *game.RoundResult) RoundOver {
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
	return msg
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
