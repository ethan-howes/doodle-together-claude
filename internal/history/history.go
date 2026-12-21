// Package history keeps the results of finished rounds, per room, and
// optionally persists them to a JSON Lines file so they survive restarts.
//
// Only completed rounds are stored: by then the word has been revealed to
// everyone in the room, so history never leaks a live round's word.
package history

import (
	"cmp"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
)

// Outcomes, matching game.Outcome values.
const (
	OutcomeWin     = "win"
	OutcomeLoss    = "loss"
	OutcomeAborted = "aborted"
)

// Defaults for retention.
const (
	// DefaultPerRoom is how many rounds are kept per room (newest win).
	DefaultPerRoom = 50
	// DefaultMaxRooms caps how many rooms' histories are kept; past it, the
	// room whose latest round is oldest is forgotten.
	DefaultMaxRooms = 1000
)

// Person names a player as they were when the round ended.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Award is the points one player earned in a round.
type Award struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Points int    `json:"points"`
}

// Record is one finished round.
type Record struct {
	Room       string    `json:"room"`
	Round      int       `json:"round"`
	Word       string    `json:"word"`
	Outcome    string    `json:"outcome"` // win | loss | aborted
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt"`
	DurationMs int64     `json:"durationMs"`
	Artists    []Person  `json:"artists"`
	Winner     *Person   `json:"winner,omitempty"`
	Points     []Award   `json:"points"`
}

// Store records finished rounds and lists them back. Implementations are
// safe for concurrent use. Append must not block on I/O: it is called from
// room goroutines.
type Store interface {
	// Append stores a finished round.
	Append(Record)
	// List returns up to limit of the room's rounds, newest first
	// (limit <= 0 means all retained). The room code is case-insensitive.
	List(room string, limit int) []Record
	// Close flushes and releases resources. It is safe to call more than
	// once; Append after Close keeps records in memory only.
	Close() error
}

// Options tunes retention and logging. Zero values mean the defaults.
type Options struct {
	PerRoom  int // rounds kept per room; <= 0 means DefaultPerRoom
	MaxRooms int // rooms kept; <= 0 means DefaultMaxRooms
	// Logf reports skipped or dropped records and I/O problems; nil means
	// log.Printf.
	Logf func(format string, args ...any)
}

func (o Options) withDefaults() Options {
	if o.PerRoom <= 0 {
		o.PerRoom = DefaultPerRoom
	}
	if o.MaxRooms <= 0 {
		o.MaxRooms = DefaultMaxRooms
	}
	if o.Logf == nil {
		o.Logf = log.Printf
	}
	return o
}

// NormalizeRoom maps a room code to its canonical (upper-case) form.
func NormalizeRoom(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

// entry is a stored record plus the sequence number it was appended with.
type entry struct {
	seq uint64
	rec Record
}

// Memory is an in-memory Store. It is also the index behind File.
type Memory struct {
	mu    sync.RWMutex
	opts  Options
	rooms map[string][]entry // oldest first
	seq   uint64
}

// NewMemory returns an empty in-memory store.
func NewMemory(opts Options) *Memory {
	return &Memory{opts: opts.withDefaults(), rooms: map[string][]entry{}}
}

// Append implements Store. Invalid records (see Valid) are dropped and
// logged.
func (m *Memory) Append(r Record) {
	if err := Valid(r); err != nil {
		m.opts.Logf("history: dropping record: %v", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addLocked(r)
}

// Valid reports why a record can't be stored, or nil if it can: it needs a
// room code, a positive round number and a known outcome. The same check
// applies when appending and when loading a file, so nothing that is
// accepted is later skipped as unreadable.
func Valid(r Record) error {
	switch {
	case NormalizeRoom(r.Room) == "":
		return fmt.Errorf("round %d has no room", r.Round)
	case r.Round <= 0:
		return fmt.Errorf("room %s: bad round number %d", r.Room, r.Round)
	case !encodable(r.StartedAt) || !encodable(r.EndedAt):
		return fmt.Errorf("room %s round %d: timestamp out of range", r.Room, r.Round)
	}
	switch r.Outcome {
	case OutcomeWin, OutcomeLoss, OutcomeAborted:
		return nil
	}
	return fmt.Errorf("room %s round %d: unknown outcome %q", r.Room, r.Round, r.Outcome)
}

// addLocked stores r (normalising its room and trimming retention) and
// returns its sequence number. Callers hold m.mu.
func (m *Memory) addLocked(r Record) uint64 {
	r = clone(r)
	r.Room = NormalizeRoom(r.Room)
	m.seq++
	list := append(m.rooms[r.Room], entry{seq: m.seq, rec: r})
	if over := len(list) - m.opts.PerRoom; over > 0 {
		// Copy rather than reslice, so trimmed records can be collected.
		list = append([]entry(nil), list[over:]...)
	}
	m.rooms[r.Room] = list
	if len(m.rooms) > m.opts.MaxRooms {
		m.evictOldestRoomLocked(r.Room)
	}
	return m.seq
}

// evictOldestRoomLocked forgets the room whose newest record is oldest,
// never the one just written to.
func (m *Memory) evictOldestRoomLocked(keep string) {
	var victim string
	var oldest uint64
	for code, list := range m.rooms {
		if code == keep || len(list) == 0 {
			continue
		}
		if s := list[len(list)-1].seq; victim == "" || s < oldest {
			victim, oldest = code, s
		}
	}
	if victim != "" {
		delete(m.rooms, victim)
	}
}

// List implements Store.
func (m *Memory) List(room string, limit int) []Record {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.rooms[NormalizeRoom(room)]
	n := len(list)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]Record, 0, n)
	for i := len(list) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, clone(list[i].rec))
	}
	return out
}

// Close implements Store; there is nothing to release.
func (m *Memory) Close() error { return nil }

// lenLocked returns how many records are retained in total.
func (m *Memory) lenLocked() int {
	n := 0
	for _, l := range m.rooms {
		n += len(l)
	}
	return n
}

// snapshot returns retained records with seq <= upTo, ordered by seq. It
// copies under the read lock and sorts after releasing it, so appends wait
// only for the copy.
func (m *Memory) snapshot(upTo uint64) []Record {
	m.mu.RLock()
	all := make([]entry, 0, m.lenLocked())
	for _, l := range m.rooms {
		for _, e := range l {
			if e.seq <= upTo {
				all = append(all, e)
			}
		}
	}
	m.mu.RUnlock()
	slices.SortFunc(all, func(a, b entry) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]Record, len(all))
	for i, e := range all {
		out[i] = e.rec
	}
	return out
}

// encodable reports whether t can be written as JSON (RFC 3339 needs a
// four-digit year).
func encodable(t time.Time) bool { return t.Year() >= 0 && t.Year() <= 9999 }

// clone deep-copies r so callers can't alias the store's slices.
func clone(r Record) Record {
	r.Artists = append([]Person{}, r.Artists...)
	r.Points = append([]Award{}, r.Points...)
	if r.Winner != nil {
		w := *r.Winner
		r.Winner = &w
	}
	return r
}
