package history

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// failingWrites returns a write function whose calls listed in failOn
// (1-based) write only half their bytes and then fail, like a disk that
// fills up mid-line, and a counter of the failures it injected.
func failingWrites(failOn ...int) (func(*os.File, []byte) (int, error), *atomic.Int32) {
	var calls, failed atomic.Int32
	return func(f *os.File, b []byte) (int, error) {
		n := int(calls.Add(1))
		if slices.Contains(failOn, n) {
			failed.Add(1)
			w, _ := f.Write(b[:len(b)/2])
			return w, errors.New("disk full")
		}
		return f.Write(b)
	}, &failed
}

func openWith(t *testing.T, path string, opts Options, w func(*os.File, []byte) (int, error)) *File {
	t.Helper()
	opts.Logf = t.Logf
	s, err := openFile(path, opts, w)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A write that fails half-way must not cost the next record (which would
// otherwise be glued onto the partial line), nor the failed one.
func TestFileRepairsAfterPartialWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	w, failed := failingWrites(1) // the first write always happens
	s := openWith(t, path, Options{}, w)
	for i := 1; i <= 4; i++ {
		s.Append(rec("A", i))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if failed.Load() != 1 {
		t.Fatalf("injected %d failures, want 1", failed.Load())
	}
	var logs []string
	s2, err := OpenFile(path, Options{Logf: func(f string, a ...any) { logs = append(logs, f) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{4, 3, 2, 1}) {
		t.Fatalf("after partial write: %v", got)
	}
	if len(logs) != 0 {
		t.Fatalf("reload found a damaged file: %v", logs)
	}
}

// If the repair itself can't happen (here: the directory is read-only, so
// no temp file), Close reports it, and the records stay listable.
func TestFileUnrepairableWriteIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "h.jsonl")
	w, _ := failingWrites(1)
	s := openWith(t, path, Options{}, w)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	s.Append(rec("A", 1))
	if err := s.Close(); err == nil || !strings.Contains(err.Error(), "could not be repaired") {
		t.Fatalf("Close = %v, want repair error", err)
	}
	if len(s.List("A", 0)) != 1 {
		t.Fatal("record lost from memory")
	}
}

// A damaged file in a directory where it can't be rewritten still opens,
// and new records start on a fresh line.
func TestFileOpensDamagedFileWithoutRewrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "h.jsonl")
	good, _ := json.Marshal(rec("A", 1))
	if err := os.WriteFile(path, append(good, []byte("\n{\"room\":\"A\",\"ro")...), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	s := openT(t, path, Options{})
	s.Append(rec("A", 2))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := openT(t, path, Options{})
	defer s2.Close()
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{2, 1}) {
		t.Fatalf("got %v", got)
	}
}

func TestFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	os.WriteFile(target, nil, 0o600)
	link := filepath.Join(dir, "h.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if s, err := OpenFile(link, Options{Logf: t.Logf}); err == nil {
		s.Close()
		t.Fatal("symlinked history path was accepted")
	}
}

func TestFileModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "h.jsonl")
	s := openT(t, path, Options{})
	s.Append(rec("A", 1))
	s.Close()
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode %v, want 0600", fi.Mode().Perm())
	}
	// An operator's chosen mode survives compaction, minus access for
	// other users.
	os.Chmod(path, 0o644)
	s = openT(t, path, Options{PerRoom: 1})
	for i := 2; i <= 6; i++ {
		s.Append(rec("A", i))
	}
	s.Close()
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode after compaction %v, want 0640", fi.Mode().Perm())
	}
}

func TestFileRemovesStaleTemps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "h[1].jsonl") // glob metacharacters are literal
	stale := path + ".compact-123"
	os.WriteFile(stale, []byte("junk"), 0o600)
	other := filepath.Join(dir, "h1.jsonl.compact-9") // not ours
	os.WriteFile(other, []byte("keep"), 0o600)
	os.Mkdir(path+".compact-dir", 0o700) // not a regular file
	s := openT(t, path, Options{})
	s.Close()
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale temp still there: %v", err)
	}
	for _, keep := range []string{other, path + ".compact-dir"} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("%s was removed: %v", keep, err)
		}
	}
}

// A failed write whose first repair also fails leaves later batches
// unwritten while backing off; Close's final repair writes them all, once.
func TestFileRepairDeferredUntilClose(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "h.jsonl")
	w, failed := failingWrites(1)
	s := openWith(t, path, Options{}, w)
	os.Chmod(dir, 0o500) // the immediate repair can't create its temp file
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	s.Append(rec("A", 1))
	waitFor(t, func() bool { return failed.Load() == 1 })
	for i := 2; i <= 5; i++ {
		s.Append(rec("A", i)) // dirty and backing off: not written yet
	}
	os.Chmod(dir, 0o700)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := lineCount(t, path); n != 5 {
		t.Fatalf("file has %d lines, want 5", n)
	}
	s2 := openT(t, path, Options{})
	defer s2.Close()
	if got := rounds(s2.List("A", 0)); !eqInts(got, []int{5, 4, 3, 2, 1}) {
		t.Fatalf("got %v", got)
	}
}

// With the writer stuck, Append still returns at once: past the queue,
// records are kept in memory only.
func TestFileQueueFullDropsToMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	release := make(chan struct{})
	var once sync.Once
	stuck := make(chan struct{})
	w := func(f *os.File, b []byte) (int, error) {
		once.Do(func() { close(stuck) })
		<-release
		return f.Write(b)
	}
	var drops atomic.Int32
	s, err := openFile(path, Options{PerRoom: 5000, Logf: func(f string, a ...any) {
		if strings.Contains(f, "kept in memory only") {
			drops.Add(1)
		}
	}}, w)
	if err != nil {
		t.Fatal(err)
	}
	s.Append(rec("A", 1))
	<-stuck // the writer holds round 1 and blocks
	total := queueSize + 250
	for i := 2; i <= total; i++ {
		s.Append(rec("A", i))
	}
	if got := len(s.List("A", 0)); got != total {
		t.Fatalf("memory has %d records, want %d", got, total)
	}
	// 249 drops, logged on the 1st, 101st and 201st.
	if drops.Load() != 3 {
		t.Fatalf("logged %d drops, want 3 (throttled)", drops.Load())
	}
	close(release)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := lineCount(t, path); n != 1+queueSize {
		t.Fatalf("file has %d lines, want %d", n, 1+queueSize)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestInvalidRecordsAreDropped(t *testing.T) {
	bad := []Record{
		{Round: 1, Outcome: OutcomeWin},               // no room
		{Room: "A", Round: 0, Outcome: OutcomeWin},    // bad round
		{Room: "A", Round: 1, Outcome: "exploded"},    // bad outcome
		{Room: "   ", Round: 1, Outcome: OutcomeLoss}, // blank room
		{Room: "A", Round: 1, Outcome: OutcomeLoss, EndedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	path := filepath.Join(t.TempDir(), "h.jsonl")
	s := openT(t, path, Options{})
	m := NewMemory(Options{Logf: t.Logf})
	for _, r := range bad {
		if Valid(r) == nil {
			t.Fatalf("Valid(%+v) = nil", r)
		}
		s.Append(r)
		m.Append(r)
	}
	s.Close()
	if n := lineCount(t, path); n != 0 {
		t.Fatalf("invalid records written: %d lines", n)
	}
	if len(m.List("A", 0))+len(m.List("", 0)) != 0 || len(m.rooms) != 0 {
		t.Fatalf("invalid records stored: %v", m.rooms)
	}
}

func TestFileLoadsBigRecordsAndCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	big := rec("A", 1)
	big.Word = strings.Repeat("w", 200<<10) // bigger than the read buffer
	b1, _ := json.Marshal(big)
	// A line of exactly maxLine bytes is allowed.
	exact := rec("A", 2)
	b2, _ := json.Marshal(exact)
	exact.Word += strings.Repeat("x", maxLine-len(b2))
	b2, _ = json.Marshal(exact)
	if len(b2) != maxLine {
		t.Fatalf("test setup: line is %d bytes", len(b2))
	}
	b3, _ := json.Marshal(rec("A", 3))
	data := string(b1) + "\n" + string(b2) + "\n\n" + string(b3) + "\r\n"
	os.WriteFile(path, []byte(data), 0o600)
	s := openT(t, path, Options{})
	defer s.Close()
	got := s.List("A", 0)
	if !eqInts(rounds(got), []int{3, 2, 1}) {
		t.Fatalf("got %v", rounds(got))
	}
	if got[2].Word != big.Word || got[1].Word != exact.Word {
		t.Fatal("big records corrupted")
	}
}

// Session tokens or other secrets must never end up in history: pin the
// exact JSON keys a record has.
func TestRecordJSONKeys(t *testing.T) {
	b, _ := json.Marshal(rec("A", 1))
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"artists", "durationMs", "endedAt", "outcome", "points", "room", "round", "startedAt", "winner", "word"}
	if !slices.Equal(keys, want) {
		t.Fatalf("record keys %v, want %v", keys, want)
	}
	var people []map[string]any
	json.Unmarshal(m["artists"], &people)
	for k := range people[0] {
		if k != "id" && k != "name" {
			t.Fatalf("artist has key %q", k)
		}
	}
}

func TestFileConcurrentClose(t *testing.T) {
	s := openT(t, filepath.Join(t.TempDir(), "h.jsonl"), Options{})
	s.Append(rec("A", 1))
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}
