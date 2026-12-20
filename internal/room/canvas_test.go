package room

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCanvasLifecycleAndOwnership(t *testing.T) {
	c := NewCanvas()
	if _, err := c.Start("p1", 1, "#000000", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start("p2", 1, "#ff0000", 3); err != nil {
		t.Fatal("same seq for a different player must be allowed:", err)
	}
	if _, err := c.Start("p1", 1, "#000000", 3); !errors.Is(err, ErrDuplicateStroke) {
		t.Fatalf("duplicate start: got %v", err)
	}
	// Interleave appends from both players; each stroke keeps only its own.
	c.Append("p1", 1, []Point{{0.1, 0.1}})
	c.Append("p2", 1, []Point{{0.9, 0.9}})
	c.Append("p1", 1, []Point{{0.2, 0.2}})
	// p2 cannot touch p1's stroke: seq 2 for p2 does not exist.
	if _, _, err := c.Append("p2", 2, []Point{{0.5, 0.5}}); !errors.Is(err, ErrUnknownStroke) {
		t.Fatalf("append to non-owned stroke: got %v", err)
	}
	snap := c.Snapshot()
	if len(snap) != 2 || len(snap[0].Pts) != 2 || len(snap[1].Pts) != 1 || snap[1].Pts[0] != (Point{0.9, 0.9}) {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if _, err := c.End("p1", 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Append("p1", 1, []Point{{0.3, 0.3}}); !errors.Is(err, ErrUnknownStroke) {
		t.Fatalf("append after end: got %v", err)
	}
	// Snapshot is a deep copy.
	snap[0].Pts[0] = Point{1, 1}
	if c.Snapshot()[0].Pts[0] != (Point{0.1, 0.1}) {
		t.Fatal("snapshot aliases canvas storage")
	}
}

func TestCanvasValidation(t *testing.T) {
	c := NewCanvas()
	for _, tc := range []struct {
		color string
		width float64
	}{{"red", 3}, {"#12345", 3}, {"#000000", 0}, {"#000000", MaxWidth + 1}} {
		if _, err := c.Start("p1", 1, tc.color, tc.width); !errors.Is(err, ErrBadStyle) {
			t.Errorf("Start(%q, %v): got %v, want ErrBadStyle", tc.color, tc.width, err)
		}
	}
	c.Start("p1", 1, "#000000", 3)
	if _, _, err := c.Append("p1", 1, nil); !errors.Is(err, ErrBadBatch) {
		t.Errorf("empty batch: got %v", err)
	}
	if _, _, err := c.Append("p1", 1, make([]Point, MaxPointsPerBatch+1)); !errors.Is(err, ErrBadBatch) {
		t.Errorf("oversized batch: got %v", err)
	}
	_, pts, _ := c.Append("p1", 1, []Point{{-1, 2}})
	if pts[0] != (Point{0, 1}) {
		t.Errorf("points not clamped: %v", pts[0])
	}
	for i := range MaxActivePerPlayer - 1 {
		c.Start("p1", uint32(i+2), "#000000", 3)
	}
	if _, err := c.Start("p1", 999, "#000000", 3); !errors.Is(err, ErrTooMany) {
		t.Errorf("too many active strokes: got %v", err)
	}
}

func TestCanvasClearPlayerAndEndAll(t *testing.T) {
	c := NewCanvas()
	c.Start("p1", 1, "#000000", 3)
	c.Start("p2", 1, "#000000", 3)
	c.Start("p1", 2, "#000000", 3)
	if ids := c.EndAll("p2"); len(ids) != 1 || ids[0] != "p2:1" {
		t.Fatalf("EndAll: %v", ids)
	}
	ids := c.ClearPlayer("p1")
	if len(ids) != 2 || c.Len() != 1 || c.Snapshot()[0].ID != "p2:1" {
		t.Fatalf("ClearPlayer removed %v, left %+v", ids, c.Snapshot())
	}
	// p1 can start fresh strokes again (active count was reset).
	if _, err := c.Start("p1", 3, "#000000", 3); err != nil {
		t.Fatal(err)
	}
}

func TestPointUnmarshalRejectsMalformed(t *testing.T) {
	var pts []Point
	if err := json.Unmarshal([]byte(`[[0.5,0.25]]`), &pts); err != nil || pts[0] != (Point{0.5, 0.25}) {
		t.Fatalf("valid point: %v %v", pts, err)
	}
	for _, bad := range []string{`[[0.5]]`, `[[1,2,3]]`, `[null]`, `[["a","b"]]`, `[{}]`} {
		if err := json.Unmarshal([]byte(bad), &pts); err == nil {
			t.Errorf("%s: accepted as %v", bad, pts)
		}
	}
}

// fill appends points for player until its point budget is exhausted and
// returns the next unused seq.
func fill(t *testing.T, c *Canvas, player string) uint32 {
	t.Helper()
	batch := make([]Point, MaxPointsPerBatch)
	seq, inStroke, total := uint32(0), 0, 0
	for total+len(batch) <= MaxPointsPerPlayer {
		if seq == 0 || inStroke+len(batch) > MaxPointsPerStroke {
			if seq > 0 {
				c.End(player, seq)
			}
			seq++
			inStroke = 0
			if _, err := c.Start(player, seq, "#000000", 3); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := c.Append(player, seq, batch); err != nil {
			t.Fatalf("at %d points: %v", total, err)
		}
		total += len(batch)
		inStroke += len(batch)
	}
	c.End(player, seq)
	return seq + 1
}

// TestPerPlayerBudgets: one artist exhausting its budget never blocks the
// other artist, and clearing frees the budget.
func TestPerPlayerBudgets(t *testing.T) {
	c := NewCanvas()
	batch := make([]Point, MaxPointsPerBatch)
	next := fill(t, c, "p1")
	c.Start("p1", next, "#000000", 3)
	if _, _, err := c.Append("p1", next, batch); !errors.Is(err, ErrTooMany) {
		t.Fatalf("p1 over budget: got %v", err)
	}
	if _, err := c.Start("p2", 1, "#000000", 3); err != nil {
		t.Fatalf("p2 blocked by p1's usage: %v", err)
	}
	if _, _, err := c.Append("p2", 1, batch); err != nil {
		t.Fatalf("p2 blocked by p1's usage: %v", err)
	}
	c.ClearPlayer("p1")
	c.Start("p1", next+1, "#000000", 3)
	if _, _, err := c.Append("p1", next+1, batch); err != nil {
		t.Fatalf("after clear: %v", err)
	}
}

func TestClearAndEndAllNeverNil(t *testing.T) {
	c := NewCanvas()
	if ids := c.ClearPlayer("nobody"); ids == nil {
		t.Error("ClearPlayer returned nil")
	}
	if ids := c.EndAll("nobody"); ids == nil {
		t.Error("EndAll returned nil")
	}
}
