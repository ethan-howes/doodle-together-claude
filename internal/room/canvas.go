package room

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Point is a normalized canvas coordinate: X and Y are in [0,1] so the
// drawing is independent of each client's on-screen canvas size.
type Point [2]float64

// UnmarshalJSON accepts exactly [x, y]. The default array decoding would
// silently zero-fill short arrays and drop extra elements, letting malformed
// input turn into real (0,0)-ish points.
func (p *Point) UnmarshalJSON(b []byte) error {
	var xy []float64
	if err := json.Unmarshal(b, &xy); err != nil {
		return err
	}
	if len(xy) != 2 {
		return errors.New("point must be [x, y]")
	}
	p[0], p[1] = xy[0], xy[1]
	return nil
}

// Stroke is one continuous line drawn by a single player. Strokes are the
// unit of merging: every stroke is an independent, append-only object owned
// by exactly one player, so strokes from different artists drawn at the same
// moment can never overwrite or corrupt each other. Only their order of
// arrival at the server (which decides stacking order) is shared.
type Stroke struct {
	ID     string  `json:"id"`
	Player string  `json:"player"`
	Color  string  `json:"color"`
	Width  float64 `json:"width"`
	Pts    []Point `json:"pts"`
	Done   bool    `json:"done"`
}

// Limits that bound memory and reject malformed input. Stroke and point
// budgets are per player, so one artist (fast or hostile) can never use up
// the canvas and cause their partner's strokes to be rejected.
const (
	MaxPointsPerBatch   = 512
	MaxPointsPerStroke  = 20000
	MaxStrokesPerPlayer = 2500
	MaxPointsPerPlayer  = 100000
	MaxActivePerPlayer  = 8
	MinWidth            = 1
	MaxWidth            = 60
)

var colorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Errors returned by Canvas for invalid stroke operations.
var (
	ErrDuplicateStroke = errors.New("stroke id already used")
	ErrUnknownStroke   = errors.New("unknown or finished stroke")
	ErrBadStyle        = errors.New("invalid stroke color or width")
	ErrTooMany         = errors.New("stroke limit reached")
	ErrBadBatch        = errors.New("invalid point batch")
)

// Canvas is the authoritative stroke log for the current round. It is owned
// by a single room goroutine and is therefore not safe for concurrent use.
type Canvas struct {
	order   []*Stroke          // in server arrival order = stacking order
	byID    map[string]*Stroke // all strokes, finished or not
	active  map[string]int     // player -> number of unfinished strokes
	strokes map[string]int     // player -> strokes on the canvas
	points  map[string]int     // player -> points on the canvas
}

// NewCanvas returns an empty canvas.
func NewCanvas() *Canvas {
	c := &Canvas{}
	c.Reset()
	return c
}

// StrokeID derives the global stroke ID from the owning player and the
// player's own sequence number. Because the player ID is part of the key,
// a client can only ever address its own strokes: ownership is enforced by
// construction rather than by a separate check.
func StrokeID(player string, seq uint32) string {
	return fmt.Sprintf("%s:%d", player, seq)
}

// Start opens a new stroke for player.
func (c *Canvas) Start(player string, seq uint32, color string, width float64) (*Stroke, error) {
	if !colorRE.MatchString(color) || width < MinWidth || width > MaxWidth {
		return nil, ErrBadStyle
	}
	id := StrokeID(player, seq)
	if _, ok := c.byID[id]; ok {
		return nil, ErrDuplicateStroke
	}
	if c.strokes[player] >= MaxStrokesPerPlayer || c.active[player] >= MaxActivePerPlayer {
		return nil, ErrTooMany
	}
	s := &Stroke{ID: id, Player: player, Color: color, Width: width}
	c.order = append(c.order, s)
	c.byID[id] = s
	c.active[player]++
	c.strokes[player]++
	return s, nil
}

// Append adds points to one of player's unfinished strokes. Coordinates
// are clamped into [0,1]. It returns the stroke and the (clamped) points
// that were actually stored, which are what should be relayed.
func (c *Canvas) Append(player string, seq uint32, pts []Point) (*Stroke, []Point, error) {
	s, err := c.open(player, seq)
	if err != nil {
		return nil, nil, err
	}
	if len(pts) == 0 || len(pts) > MaxPointsPerBatch {
		return nil, nil, ErrBadBatch
	}
	if len(s.Pts)+len(pts) > MaxPointsPerStroke || c.points[player]+len(pts) > MaxPointsPerPlayer {
		return nil, nil, ErrTooMany
	}
	clean := make([]Point, len(pts))
	for i, p := range pts {
		clean[i] = Point{clamp01(p[0]), clamp01(p[1])}
	}
	s.Pts = append(s.Pts, clean...)
	c.points[player] += len(clean)
	return s, clean, nil
}

// End marks one of player's strokes finished.
func (c *Canvas) End(player string, seq uint32) (*Stroke, error) {
	s, err := c.open(player, seq)
	if err != nil {
		return nil, err
	}
	s.Done = true
	c.active[player]--
	return s, nil
}

// EndAll finishes every unfinished stroke of player (used when the player
// disconnects mid-stroke) and returns the IDs it closed.
func (c *Canvas) EndAll(player string) []string {
	ids := []string{}
	for _, s := range c.order {
		if s.Player == player && !s.Done {
			s.Done = true
			ids = append(ids, s.ID)
		}
	}
	delete(c.active, player)
	return ids
}

// ClearPlayer removes all of player's strokes (and only theirs) and returns
// the removed IDs. Artists can wipe their own work without touching their
// partner's.
func (c *Canvas) ClearPlayer(player string) []string {
	ids := []string{} // never nil: clients iterate it
	kept := c.order[:0]
	for _, s := range c.order {
		if s.Player == player {
			ids = append(ids, s.ID)
			delete(c.byID, s.ID)
			continue
		}
		kept = append(kept, s)
	}
	clear(c.order[len(kept):]) // drop references for GC
	c.order = kept
	delete(c.active, player)
	delete(c.strokes, player)
	delete(c.points, player)
	return ids
}

// Reset empties the canvas (new round).
func (c *Canvas) Reset() {
	c.order = nil
	c.byID = make(map[string]*Stroke)
	c.active = make(map[string]int)
	c.strokes = make(map[string]int)
	c.points = make(map[string]int)
}

// Snapshot returns a deep copy of all strokes in stacking order.
func (c *Canvas) Snapshot() []Stroke {
	out := make([]Stroke, len(c.order))
	for i, s := range c.order {
		out[i] = *s
		out[i].Pts = append([]Point(nil), s.Pts...)
	}
	return out
}

// Has reports whether player's stroke seq is on the canvas (finished or not).
func (c *Canvas) Has(player string, seq uint32) bool {
	_, ok := c.byID[StrokeID(player, seq)]
	return ok
}

// Len reports the number of strokes on the canvas.
func (c *Canvas) Len() int { return len(c.order) }

func (c *Canvas) open(player string, seq uint32) (*Stroke, error) {
	s, ok := c.byID[StrokeID(player, seq)]
	if !ok || s.Done {
		return nil, ErrUnknownStroke
	}
	return s, nil
}

func clamp01(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}
