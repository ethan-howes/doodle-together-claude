package integration

import (
	"fmt"
	"reflect"
	"testing"

	"doodle-together/internal/room"
)

// makeBatches builds n batches of k points with values unique to tag, so a
// point that leaked into the wrong stroke would be detectable.
func makeBatches(tag, n, k int) [][]room.Point {
	out := make([][]room.Point, n)
	for b := range n {
		for i := range k {
			idx := b*k + i
			out[b] = append(out[b], room.Point{float64(idx) / 1000, float64(tag) / 1000}) // stays within [0,1]
		}
	}
	return out
}

func flatten(batches [][]room.Point) []room.Point {
	var out []room.Point
	for _, b := range batches {
		out = append(out, b...)
	}
	return out
}

// TestSingleArtistStrokeFanOut: strokes from the artist reach every other
// client, complete and in order, and a late joiner's snapshot matches.
func TestSingleArtistStrokeFanOut(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	artist := dial(t, ts, "fanout", "Artist")
	viewers := []*tclient{dial(t, ts, "fanout", "V1"), dial(t, ts, "fanout", "V2"), dial(t, ts, "fanout", "V3")}

	batches := makeBatches(1, 20, 7)
	artist.send(strokeStart(1))
	for _, b := range batches {
		artist.send(strokePoints(1, b...))
	}
	artist.send(strokeEnd(1))
	wantID := room.StrokeID(artist.id, 1)

	for i, v := range viewers {
		frames := v.collect(
			[]string{room.OutStrokeStart, room.OutStrokePoints, room.OutStrokeEnd},
			func(m msg) bool { return m.typ() == room.OutStrokeEnd },
		)
		if frames[0].typ() != room.OutStrokeStart || frames[0].str("id") != wantID || frames[0].str("player") != artist.id {
			t.Fatalf("viewer %d: first frame %v, want stroke_start %s", i, frames[0], wantID)
		}
		var got []room.Point
		for _, f := range frames[1 : len(frames)-1] {
			if f.str("id") != wantID {
				t.Fatalf("viewer %d: points for unexpected stroke %s", i, f.str("id"))
			}
			got = append(got, points(f)...)
		}
		if want := flatten(batches); !reflect.DeepEqual(got, want) {
			t.Fatalf("viewer %d: got %d points, want %d (or order differs)", i, len(got), len(want))
		}
	}

	// A late joiner receives the whole stroke in its snapshot.
	late := dial(t, ts, "fanout", "Late")
	snap := late.waitFor(room.OutSnapshot)
	strokes := snap["strokes"].([]any)
	if len(strokes) != 1 {
		t.Fatalf("snapshot has %d strokes, want 1", len(strokes))
	}
	s := msg(strokes[0].(map[string]any))
	if s.str("id") != wantID || s["done"] != true || !reflect.DeepEqual(points(s), flatten(batches)) {
		t.Fatalf("snapshot stroke mismatch: %v", s)
	}
}

// TestNonArtistCannotDraw: a viewer's stroke is rejected and never relayed.
func TestNonArtistCannotDraw(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	artist := dial(t, ts, "noart", "Artist")
	dial(t, ts, "noart", "Artist2")
	viewer := dial(t, ts, "noart", "Viewer")

	viewer.send(strokeStart(1))
	if e := viewer.waitFor(room.OutError); e.str("stroke") != room.StrokeID(viewer.id, 1) {
		t.Fatalf("rejection should name the stroke so the client can roll it back: %v", e)
	}

	// The room handles events in order, so once the artist sees its own
	// clear echoed back, any relay of the viewer's stroke would already
	// have arrived. There must be none.
	artist.send(map[string]any{"type": "clear"})
	frames := artist.collect([]string{room.OutStrokeStart, room.OutStrokeClear},
		func(m msg) bool { return m.typ() == room.OutStrokeClear })
	if len(frames) != 1 {
		t.Fatalf("artist saw unexpected stroke frames: %v", frames)
	}
}

func TestJoinValidation(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	dial(t, ts, "dup", "Sam")
	for _, tc := range []struct{ code, name string }{
		{"dup", "sam"},     // duplicate name (case-insensitive)
		{"bad code!", "X"}, // invalid code
		{"ok", ""},         // empty name
	} {
		t.Run(fmt.Sprintf("%s/%s", tc.code, tc.name), func(t *testing.T) {
			c := dialRaw(t, ts, tc.code, tc.name)
			m := c.waitFor(room.OutError)
			if m.str("message") == "" {
				t.Fatal("error without message")
			}
		})
	}
}
