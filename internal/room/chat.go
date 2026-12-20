package room

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"doodle-together/internal/game"
)

// chat handles a line from the chat box. During a round, a guesser's line
// is a guess: a correct one ends the round for everyone and is never shown
// (it is the answer), a close one is shown only to its sender with a hint,
// and a miss is shown to everyone. Artists may chat but not give the word
// away. Everything else is plain chat.
func (r *Room) chat(c *client, raw string) {
	text := cleanChat(raw)
	if text == "" {
		return
	}
	if utf8.RuneCountInString(text) > MaxChatLen {
		r.sendError(c, "message too long")
		return
	}
	lim := r.chatLimit[c.playerID]
	if lim == nil {
		lim = newBucket(r.cfg.ChatRate, r.cfg.ChatBurst)
		r.chatLimit[c.playerID] = lim
	}
	if !lim.allow(r.cfg.Now()) {
		r.sendError(c, "slow down! (too many messages)")
		return
	}
	// Settle any due timeout first, and judge the guess at that same
	// instant, so a guess can never race an unannounced timeout.
	now := r.cfg.Now()
	r.advanceAt(now)
	id := c.playerID
	p, _ := r.game.Player(id)
	line := Chat{Type: OutChat, From: id, Name: p.Name, Text: text}

	if r.game.Phase() == game.PhasePlaying {
		switch r.game.RoleOf(id) {
		case game.RoleGuesser:
			out := r.game.Guess(id, text, now)
			switch {
			case out.Expired != nil: // defensive: advanceAt already settled it
				r.roundEnded(out.Expired)
				r.broadcastState()
				r.lastPhase = r.game.Phase()
			case out.Ended != nil:
				r.broadcast(System{Type: OutSystem, Kind: "correct", Text: p.Name + " guessed the word!"}, "")
				r.roundEnded(out.Ended)
				r.broadcastState()
				r.lastPhase = r.game.Phase()
				return
			case out.Result == game.Close:
				line.Private = true
				r.sendTo(c, line)
				r.sendTo(c, System{Type: OutSystem, Kind: "close", Text: "'" + text + "' is close!"})
				return
			}
		case game.RoleArtist:
			if game.ContainsWord(text, r.game.Word()) {
				r.sendTo(c, System{Type: OutSystem, Kind: "blocked", Text: "You can't give the word away!"})
				return
			}
		}
	}
	r.broadcast(line, "")
}

// cleanChat trims the text, turns whitespace (line breaks, tabs, Unicode
// line separators) into plain spaces, and drops anything else
// non-printable, including invisible and bidi-override characters.
func cleanChat(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}
