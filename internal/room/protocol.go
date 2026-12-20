package room

import "encoding/json"

// Wire protocol. Every WebSocket frame is a single JSON object with a "type"
// field. Client→server messages share one loose struct (inbound); each
// server→client message has its own struct so its shape is explicit.

// Client → server message types.
const (
	InStrokeStart  = "stroke_start"  // seq, color, width
	InStrokePoints = "stroke_points" // seq, pts
	InStrokeEnd    = "stroke_end"    // seq
	InClear        = "clear"         // clear the sender's own strokes
	InStart        = "start"         // start the first round (lobby only)
	InChat         = "chat"          // text: a chat line, or a guess from a guesser
)

// inbound is the union of all client→server fields. Seq is the sender's own
// per-stroke sequence number; the server turns it into a global stroke ID.
type inbound struct {
	Type  string  `json:"type"`
	Seq   uint32  `json:"seq"`
	Color string  `json:"color"`
	Width float64 `json:"width"`
	Pts   []Point `json:"pts"`
	Text  string  `json:"text"`
}

// Server → client message types.
const (
	OutWelcome      = "welcome"
	OutState        = "state"
	OutSnapshot     = "snapshot"
	OutStrokeStart  = "stroke_start"
	OutStrokePoints = "stroke_points"
	OutStrokeEnd    = "stroke_end"
	OutStrokeClear  = "stroke_clear"
	OutError        = "error"
	OutTick         = "tick"
	OutRoundOver    = "round_over"
	OutChat         = "chat"
	OutSystem       = "system"
)

// MaxChatLen is the longest accepted chat message, in characters.
const MaxChatLen = 200

// Chat is a chat line (including wrong guesses) shown in the chat box.
// Private lines are shown only to their sender (a "close" guess, which
// would give too much away to others).
type Chat struct {
	Type    string `json:"type"`
	From    string `json:"from"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	Private bool   `json:"private,omitempty"`
}

// System is a notice from the server. Kind is one of: join, leave,
// correct (someone guessed it), close (private: your guess was close),
// blocked (private: an artist's message would reveal the word).
type System struct {
	Type string `json:"type"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Welcome is sent once to a client right after it joins.
type Welcome struct {
	Type    string `json:"type"`
	You     string `json:"you"`   // the client's player ID
	Room    string `json:"room"`  // normalized room code
	Token   string `json:"token"` // secret; pass back as ?token= to rejoin
	Resumed bool   `json:"resumed,omitempty"`
	// SessionExpired is set when the client asked to resume a session that
	// no longer exists (the grace period ran out): it has joined as a new
	// player instead.
	SessionExpired bool `json:"sessionExpired,omitempty"`
}

// CloseReplaced is the WebSocket close code sent to a connection whose
// session was taken over by a newer connection with the same token (e.g.
// the same player in another tab). Clients must not auto-reconnect on it,
// or two tabs would keep stealing the session from each other.
const CloseReplaced = 4001

// PlayerView is the public view of one player.
type PlayerView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"` // "artist", "guesser" or "" (waiting)
	Score     int    `json:"score"`
	Connected bool   `json:"connected"`
}

// State describes the room as one particular client should see it. It is
// built per recipient because of Word: artists get it during the round,
// everyone gets it once the round is over, and guessers otherwise only ever
// see Hint, which shows just the shape of the word.
type State struct {
	Type       string       `json:"type"`
	Phase      string       `json:"phase"` // lobby | playing | round_over
	Round      int          `json:"round"`
	TimeLeftMs int64        `json:"timeLeftMs"`
	Players    []PlayerView `json:"players"`
	Word       string       `json:"word,omitempty"`
	Hint       string       `json:"hint,omitempty"` // e.g. "_ _ _   _ _ _ _ _"
	MinPlayers int          `json:"minPlayers"`
	CanStart   bool         `json:"canStart"`
}

// Tick resynchronizes the countdown (clients interpolate between ticks).
// Phase says which timer it is: the round ("playing") or the results
// screen ("round_over").
type Tick struct {
	Type       string `json:"type"`
	Phase      string `json:"phase"`
	TimeLeftMs int64  `json:"timeLeftMs"`
}

// RoundOver announces the end of a round to everyone, revealing the word.
type RoundOver struct {
	Type       string         `json:"type"`
	Round      int            `json:"round"`
	Outcome    string         `json:"outcome"` // win | loss | aborted
	Word       string         `json:"word"`
	Winner     string         `json:"winner,omitempty"`
	WinnerName string         `json:"winnerName,omitempty"`
	Points     map[string]int `json:"points"`
}

// Snapshot carries the full stroke log, replacing whatever the client has.
type Snapshot struct {
	Type    string   `json:"type"`
	Strokes []Stroke `json:"strokes"`
}

// StrokeStart announces a new stroke. Unlike the other stroke frames it is
// also echoed to the stroke's author: its position in the stream tells the
// author where the server stacked that stroke relative to the other
// artist's, so every client converges on one stacking order.
type StrokeStart struct {
	Type   string  `json:"type"`
	ID     string  `json:"id"`
	Player string  `json:"player"`
	Color  string  `json:"color"`
	Width  float64 `json:"width"`
}

// StrokePoints appends points to a stroke.
type StrokePoints struct {
	Type string  `json:"type"`
	ID   string  `json:"id"`
	Pts  []Point `json:"pts"`
}

// StrokeEnd marks a stroke finished.
type StrokeEnd struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// StrokeClear removes the listed strokes (all belonging to Player).
type StrokeClear struct {
	Type   string   `json:"type"`
	Player string   `json:"player"`
	IDs    []string `json:"ids"`
}

// ErrorMsg reports a problem with the client's last request, or why the
// connection is about to be closed.
type ErrorMsg struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	// Stroke is set when a drawing message was rejected: the client has
	// already drawn that stroke locally and must drop it to stay in sync.
	Stroke string `json:"stroke,omitempty"`
}

// mustMarshal encodes a protocol struct; these contain only plain data, so
// failure indicates a programming error.
func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
