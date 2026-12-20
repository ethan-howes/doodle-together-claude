package history

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func rec(room string, round int) Record {
	return Record{
		Room:       room,
		Round:      round,
		Word:       fmt.Sprintf("word%d", round),
		Outcome:    OutcomeWin,
		StartedAt:  t0.Add(time.Duration(round) * time.Minute),
		EndedAt:    t0.Add(time.Duration(round)*time.Minute + 30*time.Second),
		DurationMs: 30000,
		Artists:    []Person{{"p1", "Ann"}, {"p2", "Bob"}},
		Winner:     &Person{"p3", "Cat"},
		Points:     []Award{{"p3", "Cat", 100}, {"p1", "Ann", 50}, {"p2", "Bob", 50}},
	}
}

func rounds(rs []Record) []int {
	out := make([]int, len(rs))
	for i, r := range rs {
		out[i] = r.Round
	}
	return out
}

func eqInts(a, b []int) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

func TestMemoryNewestFirstAndLimit(t *testing.T) {
	m := NewMemory(Options{})
	for i := 1; i <= 5; i++ {
		m.Append(rec("abcd", i))
	}
	if got := rounds(m.List("ABCD", 0)); !eqInts(got, []int{5, 4, 3, 2, 1}) {
		t.Fatalf("List = %v", got)
	}
	if got := rounds(m.List("abcd", 2)); !eqInts(got, []int{5, 4}) {
		t.Fatalf("List limit 2 = %v", got)
	}
	if got := m.List("ABCD", 1)[0].Room; got != "ABCD" {
		t.Fatalf("room not normalised: %q", got)
	}
	if got := m.List("ZZZZ", 0); got == nil || len(got) != 0 {
		t.Fatalf("unknown room: want empty non-nil slice, got %#v", got)
	}
}

func TestMemoryRetentionPerRoom(t *testing.T) {
	m := NewMemory(Options{PerRoom: 3})
	for i := 1; i <= 7; i++ {
		m.Append(rec("A", i))
	}
	m.Append(rec("B", 1))
	if got := rounds(m.List("A", 0)); !eqInts(got, []int{7, 6, 5}) {
		t.Fatalf("A = %v", got)
	}
	if got := rounds(m.List("B", 0)); !eqInts(got, []int{1}) {
		t.Fatalf("B = %v", got)
	}
}

func TestMemoryEvictsStalestRoom(t *testing.T) {
	m := NewMemory(Options{MaxRooms: 2})
	m.Append(rec("A", 1))
	m.Append(rec("B", 1))
	m.Append(rec("A", 2)) // A is now fresher than B
	m.Append(rec("C", 1)) // evicts B
	if len(m.List("B", 0)) != 0 || len(m.List("A", 0)) != 2 || len(m.List("C", 0)) != 1 {
		t.Fatalf("A=%v B=%v C=%v", rounds(m.List("A", 0)), rounds(m.List("B", 0)), rounds(m.List("C", 0)))
	}
}

func TestMemoryReturnsCopies(t *testing.T) {
	m := NewMemory(Options{})
	r := rec("A", 1)
	m.Append(r)
	r.Artists[0].Name = "mutated" // caller's slice must not be shared
	got := m.List("A", 0)[0]
	got.Points[0].Points = -1
	got.Winner.Name = "mutated"
	again := m.List("A", 0)[0]
	if again.Artists[0].Name != "Ann" || again.Points[0].Points != 100 || again.Winner.Name != "Cat" {
		t.Fatalf("store aliased caller data: %+v", again)
	}
}
