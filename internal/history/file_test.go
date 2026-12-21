package history

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openT(t *testing.T, path string, opts Options) *File {
	t.Helper()
	opts.Logf = t.Logf
	s, err := OpenFile(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func lineCount(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func TestFileSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{})
	for i := 1; i <= 3; i++ {
		s.Append(rec("abcd", i))
	}
	s.Append(rec("other", 1))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil { // idempotent
		t.Fatalf("second Close: %v", err)
	}

	s2 := openT(t, path, Options{})
	defer s2.Close()
	got := s2.List("ABCD", 0)
	if !eqInts(rounds(got), []int{3, 2, 1}) {
		t.Fatalf("after reopen: %v", rounds(got))
	}
	want := rec("ABCD", 3)
	g := got[0]
	if g.Word != want.Word || g.Outcome != want.Outcome || !g.StartedAt.Equal(want.StartedAt) ||
		!g.EndedAt.Equal(want.EndedAt) || g.DurationMs != want.DurationMs || g.Winner == nil ||
		*g.Winner != *want.Winner || fmt.Sprint(g.Artists) != fmt.Sprint(want.Artists) ||
		fmt.Sprint(g.Points) != fmt.Sprint(want.Points) {
		t.Fatalf("round-trip mismatch:\n got %+v\nwant %+v", g, want)
	}
	if len(s2.List("OTHER", 0)) != 1 {
		t.Fatal("second room lost")
	}
}

func TestFileLossRoundHasNoWinner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{})
	r := rec("A", 1)
	r.Outcome, r.Winner, r.Points = OutcomeLoss, nil, nil
	s.Append(r)
	s.Close()
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "winner") {
		t.Fatalf("loss record mentions a winner: %s", b)
	}
	if !strings.Contains(string(b), `"points":[]`) {
		t.Fatalf("points should encode as []: %s", b)
	}
}

func TestFileSkipsCorruptLinesAndRepairs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{})
	s.Append(rec("A", 1))
	s.Append(rec("A", 2))
	s.Close()
	// Garbage in the middle, a record with a bad outcome, and a final line
	// cut short by a crash (no newline).
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("not json\n")
	f.WriteString(`{"room":"A","round":9,"outcome":"exploded"}` + "\n")
	f.WriteString(`{"room":"A","round":3,"wo`)
	f.Close()

	s2 := openT(t, path, Options{})
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{2, 1}) {
		t.Fatalf("after corrupt load: %v", got)
	}
	// The file was repaired, so a new append lands on its own line.
	s2.Append(rec("A", 4))
	s2.Close()
	s3 := openT(t, path, Options{})
	defer s3.Close()
	if got := rounds(s3.List("A", 0)); !eqInts(got, []int{4, 2, 1}) {
		t.Fatalf("after repair + append: %v", got)
	}
	if n := lineCount(t, path); n != 3 {
		t.Fatalf("file has %d lines, want 3", n)
	}
}

func TestFileSkipsOverlongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", maxLine+10)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openT(t, path, Options{})
	s.Append(rec("A", 1))
	s.Close()
	s2 := openT(t, path, Options{})
	defer s2.Close()
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{1}) {
		t.Fatalf("got %v", got)
	}
}

func TestFileCompacts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{PerRoom: 5})
	for i := 1; i <= 40; i++ {
		s.Append(rec("A", i))
	}
	s.Close()
	// 5 retained; compaction keeps the file at most 2x that.
	if n := lineCount(t, path); n > 10 {
		t.Fatalf("file has %d lines, want <= 10", n)
	}
	s2 := openT(t, path, Options{PerRoom: 5})
	defer s2.Close()
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{40, 39, 38, 37, 36}) {
		t.Fatalf("after compaction: %v", got)
	}
}

func TestFileCompactsOnOpenWithSmallerRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{PerRoom: 50})
	for i := 1; i <= 20; i++ {
		s.Append(rec("A", i))
	}
	s.Close()
	s2 := openT(t, path, Options{PerRoom: 4})
	s2.Close()
	if n := lineCount(t, path); n != 4 {
		t.Fatalf("file has %d lines, want 4", n)
	}
}

func TestFileAppendAfterCloseKeepsMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{})
	s.Close()
	s.Append(rec("A", 1)) // must not panic
	if len(s.List("A", 0)) != 1 {
		t.Fatal("record not kept in memory")
	}
}

func TestFileOpenErrors(t *testing.T) {
	if _, err := OpenFile(filepath.Join(t.TempDir(), "missing", "h.jsonl"), Options{}); err == nil {
		t.Fatal("want error for missing directory")
	}
}

func TestFileConcurrentAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{PerRoom: 10})
	var wg sync.WaitGroup
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			room := fmt.Sprintf("R%d", r)
			for i := 1; i <= 30; i++ {
				s.Append(rec(room, i))
				s.List(room, 3)
			}
		}(r)
	}
	wg.Wait()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := openT(t, path, Options{PerRoom: 10})
	defer s2.Close()
	for r := 0; r < 8; r++ {
		got := rounds(s2.List(fmt.Sprintf("r%d", r), 0))
		if !eqInts(got, []int{30, 29, 28, 27, 26, 25, 24, 23, 22, 21}) {
			t.Fatalf("room %d: %v", r, got)
		}
	}
}
