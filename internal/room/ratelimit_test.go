package room

import (
	"testing"
	"time"
)

func TestBucket(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := newBucket(2, 3) // 2/s, burst 3
	for i := range 3 {
		if !b.allow(t0) {
			t.Fatalf("burst event %d refused", i)
		}
	}
	if b.allow(t0) {
		t.Fatal("4th event in the same instant allowed")
	}
	if !b.allow(t0.Add(500 * time.Millisecond)) { // refilled 1
		t.Fatal("refill not applied")
	}
	if b.allow(t0.Add(500 * time.Millisecond)) {
		t.Fatal("refill over-applied")
	}
	if !b.allow(t0.Add(time.Hour)) || !b.allow(t0.Add(time.Hour)) || !b.allow(t0.Add(time.Hour)) || b.allow(t0.Add(time.Hour)) {
		t.Fatal("refill must cap at burst")
	}
}
