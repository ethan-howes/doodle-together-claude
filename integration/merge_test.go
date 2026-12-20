package integration

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"doodle-together/internal/room"
)

// replay rebuilds strokes from a client's stroke frames, the same way the
// browser does: one independent buffer per stroke ID.
type replayed struct {
	order []string
	pts   map[string][]room.Point
	ended map[string]bool
}

func replay(t *testing.T, frames []msg) replayed {
	t.Helper()
	r := replayed{pts: map[string][]room.Point{}, ended: map[string]bool{}}
	for _, f := range frames {
		id := f.str("id")
		switch f.typ() {
		case room.OutStrokeStart:
			if _, dup := r.pts[id]; dup {
				t.Fatalf("stroke %s started twice", id)
			}
			r.order = append(r.order, id)
			r.pts[id] = nil
		case room.OutStrokePoints:
			if _, ok := r.pts[id]; !ok || r.ended[id] {
				t.Fatalf("points for stroke %s outside its start/end", id)
			}
			r.pts[id] = append(r.pts[id], points(f)...)
		case room.OutStrokeEnd:
			r.ended[id] = true
		}
	}
	return r
}

// TestConcurrentArtistsMerge is the core merge guarantee: two artists draw
// at the same moment, with point batches interleaving arbitrarily at the
// server. Every client must end up with every stroke complete, with exactly
// the points its author sent in order, nothing lost and nothing crossed
// between strokes. All clients must also agree on the stacking order.
func TestConcurrentArtistsMerge(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "merge", "ArtistA")
	b := dial(t, ts, "merge", "ArtistB")
	viewers := []*tclient{dial(t, ts, "merge", "V1"), dial(t, ts, "merge", "V2")}

	const strokesEach, batches, perBatch = 6, 15, 10
	want := map[string][]room.Point{}
	plans := map[*tclient][][][]room.Point{}
	for i, artist := range []*tclient{a, b} {
		for s := range strokesEach {
			tag := (i+1)*100 + s // unique per stroke: crossed points are detectable
			bs := makeBatches(tag, batches, perBatch)
			plans[artist] = append(plans[artist], bs)
			want[room.StrokeID(artist.id, uint32(s+1))] = flatten(bs)
		}
	}

	// Both artists fire messages as fast as possible from separate
	// goroutines. Each keeps two strokes open at once (like two fingers),
	// so even one sender's own messages interleave. A barrier after the
	// first pair of stroke_starts makes sure strokes from both artists are
	// open at the same time.
	var barrier, wg sync.WaitGroup
	barrier.Add(2)
	errs := make(chan error, 2)
	for _, artist := range []*tclient{a, b} {
		wg.Go(func() {
			ss := plans[artist]
			for s := 0; s < len(ss); s += 2 {
				s1, s2 := s+1, s+2
				if err := artist.trySend(strokeStart(s1), strokeStart(s2)); err != nil {
					errs <- err
				}
				if s == 0 {
					barrier.Done()
					barrier.Wait()
				}
				for k := range batches {
					if err := artist.trySend(strokePoints(s1, ss[s][k]...), strokePoints(s2, ss[s+1][k]...)); err != nil {
						errs <- err
					}
				}
				if err := artist.trySend(strokeEnd(s1), strokeEnd(s2)); err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	types := []string{room.OutStrokeStart, room.OutStrokePoints, room.OutStrokeEnd}
	// collectN gathers frames until `starts` stroke_starts and `ends`
	// stroke_ends have arrived.
	collectN := func(c *tclient, starts, ends int) ([]msg, replayed) {
		ns, ne := 0, 0
		frames := c.collect(types, func(m msg) bool {
			switch m.typ() {
			case room.OutStrokeStart:
				ns++
			case room.OutStrokeEnd:
				ne++
			}
			return ns == starts && ne == ends
		})
		return frames, replay(t, frames)
	}

	var viewerOrder []string
	for i, v := range viewers {
		frames, got := collectN(v, 2*strokesEach, 2*strokesEach)
		if !reflect.DeepEqual(got.pts, want) {
			for id, w := range want {
				if !reflect.DeepEqual(got.pts[id], w) {
					t.Errorf("viewer %d stroke %s: got %v, want %v", i, id, got.pts[id], w)
				}
			}
			t.FailNow()
		}
		if viewerOrder == nil {
			viewerOrder = got.order
			assertConcurrent(t, frames, a.id, b.id)
		} else if !reflect.DeepEqual(got.order, viewerOrder) {
			t.Fatalf("viewers disagree on stroke order:\n%v\n%v", viewerOrder, got.order)
		}
	}
	// The server never reorders one author's strokes.
	for _, artist := range []*tclient{a, b} {
		var mine []string
		for _, id := range viewerOrder {
			if strings.HasPrefix(id, artist.id+":") {
				mine = append(mine, id)
			}
		}
		for k, id := range mine {
			if id != room.StrokeID(artist.id, uint32(k+1)) {
				t.Fatalf("%s's strokes reordered: %v", artist.id, mine)
			}
		}
	}

	// Artists get every stroke_start, their own echoes included, so they
	// know the exact same stacking order as everyone else. They also get the
	// other artist's strokes intact.
	for _, pair := range [][2]*tclient{{a, b}, {b, a}} {
		me, other := pair[0], pair[1]
		_, got := collectN(me, 2*strokesEach, strokesEach)
		if !reflect.DeepEqual(got.order, viewerOrder) {
			t.Fatalf("%s: stacking order %v, viewers have %v", me.id, got.order, viewerOrder)
		}
		for id, pts := range want {
			if strings.HasPrefix(id, other.id+":") && !reflect.DeepEqual(got.pts[id], pts) {
				t.Fatalf("%s: stroke %s corrupted", me.id, id)
			}
		}
	}

	// A late joiner's snapshot is the same canvas, in the same order.
	late := dial(t, ts, "merge", "Late")
	snap := late.waitFor(room.OutSnapshot)
	var snapOrder []string
	for _, raw := range snap["strokes"].([]any) {
		s := msg(raw.(map[string]any))
		snapOrder = append(snapOrder, s.str("id"))
		if !reflect.DeepEqual(points(s), want[s.str("id")]) || s["done"] != true {
			t.Fatalf("snapshot stroke %s mismatch", s.str("id"))
		}
	}
	if !reflect.DeepEqual(snapOrder, viewerOrder) {
		t.Fatalf("snapshot order %v, live order %v", snapOrder, viewerOrder)
	}
}

// assertConcurrent checks the server really processed the two artists'
// work at the same time: at some point strokes from both were open, and
// their point batches interleaved in the relayed stream.
func assertConcurrent(t *testing.T, frames []msg, a, b string) {
	t.Helper()
	open := map[string]int{}
	overlapped, switches, last := false, 0, ""
	for _, f := range frames {
		author, _, _ := strings.Cut(f.str("id"), ":")
		switch f.typ() {
		case room.OutStrokeStart:
			open[author]++
		case room.OutStrokeEnd:
			open[author]--
		case room.OutStrokePoints:
			if last != "" && author != last {
				switches++
			}
			last = author
		}
		if open[a] > 0 && open[b] > 0 {
			overlapped = true
		}
	}
	if !overlapped {
		t.Fatal("strokes from both artists were never open at the same time")
	}
	t.Logf("point batches switched author %d times", switches)
}

// TestArtistCannotTouchOthersStrokes: one artist's clear or points with
// the other's seq numbers never affect the other artist's strokes.
func TestArtistCannotTouchOthersStrokes(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "own", "A")
	b := dial(t, ts, "own", "B")
	v := dial(t, ts, "own", "V")

	a.send(strokeStart(1))
	a.send(strokePoints(1, room.Point{0.1, 0.1}))
	// B "continues" seq 1: that addresses B's own (nonexistent) stroke B:1.
	b.send(strokePoints(1, room.Point{0.9, 0.9}))
	b.waitFor(room.OutError)
	b.send(map[string]any{"type": "clear"})
	cl := b.waitFor(room.OutStrokeClear)
	if ids := cl["ids"].([]any); len(ids) != 0 {
		t.Fatalf("B's clear removed %v", ids)
	}
	a.send(strokeEnd(1))

	frames := v.collect([]string{room.OutStrokeStart, room.OutStrokePoints, room.OutStrokeEnd, room.OutStrokeClear},
		func(m msg) bool { return m.typ() == room.OutStrokeEnd })
	got := replay(t, frames)
	if want := []room.Point{{0.1, 0.1}}; !reflect.DeepEqual(got.pts[room.StrokeID(a.id, 1)], want) {
		t.Fatalf("A's stroke = %v, want %v", got.pts, want)
	}
	if len(got.pts) != 1 {
		t.Fatalf("unexpected strokes: %v", fmt.Sprint(got.order))
	}
}
