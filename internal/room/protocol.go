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
)

// Welcome is sent once to a client right after it joins.
type Welcome struct {
	Type string `json:"type"`
	You  string `json:"you"`  // the client's player ID
	Room string `json:"room"` // normalized room code
}

// PlayerView is the public view of one player.
type PlayerView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// State describes the room as one particular client should see it.
type State struct {
	Type    string       `json:"type"`
	Players []PlayerView `json:"players"`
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
