package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// queueSize is how many records may wait for the writer goroutine. A room
// produces at most one record per round, so this is never reached in
// practice. Past it, Append drops the record from the file (it stays in
// memory for List), so it is lost on restart.
const queueSize = 1024

// maxLine bounds one JSON line when loading; longer lines are skipped.
const maxLine = 1 << 20

// File is a Store backed by an append-only JSON Lines file. Reads are
// served from memory; writes go to the file from one writer goroutine, so
// Append never blocks on disk. The file is rewritten (compacted) when more
// than half its lines are records no longer retained.
type File struct {
	mem  *Memory
	path string
	logf func(format string, args ...any)

	// mu is held across Append's memory insert and enqueue, so the queue
	// receives records in seq order. written depends on that order. It also
	// guards closed, so no send can race with close(queue).
	mu      sync.Mutex
	closed  bool
	queue   chan entry
	done    chan struct{}
	closeMu sync.Mutex // serialises Close calls
	err     error      // result of the writer, returned by Close

	// Owned by the writer goroutine (and OpenFile before it starts).
	f       *os.File
	lines   int    // lines in the file
	written uint64 // highest seq in a synced batch; every queued record up to it is on disk
}

// OpenFile loads path (creating it if missing) and returns a store that
// appends to it. Unreadable lines (for example a line cut short by a
// crash) are skipped with a log message.
func OpenFile(path string, opts Options) (*File, error) {
	s := &File{
		mem:   NewMemory(opts),
		path:  path,
		logf:  log.Printf,
		queue: make(chan entry, queueSize),
		done:  make(chan struct{}),
	}
	dirty, err := s.load()
	if err != nil {
		return nil, err
	}
	s.written = s.mem.seq
	if dirty || s.needsCompaction() {
		if err := s.compact(); err != nil {
			return nil, err
		}
	} else if s.f, err = openAppend(path); err != nil {
		return nil, err
	}
	go s.writer()
	return s, nil
}

func openAppend(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("history: open %s: %w", path, err)
	}
	return f, nil
}

// load reads the file into memory. dirty reports lines that had to be
// skipped or a missing final newline, either of which calls for a rewrite
// before appending again.
func (s *File) load() (dirty bool, err error) {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("history: open %s: %w", s.path, err)
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64<<10)
	for lineNo := 1; ; lineNo++ {
		line, err := readLine(r)
		eof := errors.Is(err, io.EOF)
		if eof && len(line) == 0 {
			return dirty, nil
		}
		s.lines++
		switch {
		case errors.Is(err, errLineTooLong):
			s.logf("history: %s:%d: line too long, skipped", s.path, lineNo)
			dirty = true
			continue
		case err != nil && !eof:
			return false, fmt.Errorf("history: read %s: %w", s.path, err)
		case eof:
			// No trailing newline: the last write was cut short. Appending
			// now would fuse the next record onto this partial line, so the
			// file must be rewritten first.
			dirty = true
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var rec Record
			if jerr := json.Unmarshal(line, &rec); jerr != nil || !valid(rec) {
				s.logf("history: %s:%d: unreadable record, skipped", s.path, lineNo)
				dirty = true
			} else {
				s.mem.addLocked(rec) // not shared yet: no lock needed
			}
		}
		if eof {
			return dirty, nil
		}
	}
}

var errLineTooLong = errors.New("line too long")

// readLine returns the next line without its newline. A line longer than
// maxLine is consumed and reported as errLineTooLong.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxLine {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return nil, errLineTooLong
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimSuffix(buf, []byte{'\n'}), err
	}
}

func valid(r Record) bool {
	if NormalizeRoom(r.Room) == "" || r.Round <= 0 {
		return false
	}
	switch r.Outcome {
	case OutcomeWin, OutcomeLoss, OutcomeAborted:
		return true
	}
	return false
}

// Append implements Store. It never blocks on I/O.
//
// The record is added to memory and enqueued under s.mu, so queue order
// matches seq order. The writer relies on that: it sets written to the last
// seq it wrote, which is only safe if no lower seq is still queued. If the
// store is closed, or the queue is full, the record is kept in memory only
// and logged.
func (s *File) Append(r Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mem.mu.Lock()
	seq := s.mem.addLocked(r)
	rec := s.mem.rooms[NormalizeRoom(r.Room)]
	stored := rec[len(rec)-1].rec
	s.mem.mu.Unlock()
	if s.closed {
		s.logf("history: store closed, round %d of %s kept in memory only", r.Round, stored.Room)
		return
	}
	select {
	case s.queue <- entry{seq: seq, rec: stored}:
	default:
		s.logf("history: write queue full, round %d of %s kept in memory only", r.Round, stored.Room)
	}
}

// List implements Store.
func (s *File) List(room string, limit int) []Record { return s.mem.List(room, limit) }

// Close stops accepting writes, flushes queued records to disk and closes
// the file. Records appended after Close stay in memory only. Later calls
// return the first call's result.
func (s *File) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	<-s.done
	return s.err
}

// writer appends queued records, syncing after each batch, and compacts
// the file when it has grown well past what is retained.
func (s *File) writer() {
	defer close(s.done)
	var buf bytes.Buffer
	for e := range s.queue {
		batch := []entry{e}
	drain:
		for len(batch) < 256 {
			select {
			case e, ok := <-s.queue:
				if !ok {
					break drain
				}
				batch = append(batch, e)
			default:
				break drain
			}
		}
		buf.Reset()
		for _, e := range batch {
			b, err := json.Marshal(e.rec)
			if err != nil {
				s.logf("history: encode round %d of %s: %v", e.rec.Round, e.rec.Room, err)
				continue
			}
			buf.Write(b)
			buf.WriteByte('\n')
		}
		if err := s.write(buf.Bytes()); err != nil {
			s.logf("history: %v", err)
			s.setErr(err)
			continue
		}
		s.lines += len(batch)
		s.written = batch[len(batch)-1].seq
		if s.needsCompaction() {
			if err := s.compact(); err != nil {
				s.logf("history: %v", err)
				s.setErr(err)
			}
		}
	}
	if s.f != nil {
		if err := s.f.Sync(); err != nil {
			s.setErr(fmt.Errorf("history: sync %s: %w", s.path, err))
		}
		if err := s.f.Close(); err != nil {
			s.setErr(fmt.Errorf("history: close %s: %w", s.path, err))
		}
		s.f = nil
	}
}

func (s *File) setErr(err error) {
	if s.err == nil {
		s.err = err
	}
}

func (s *File) write(b []byte) error {
	if s.f == nil {
		f, err := openAppend(s.path) // a previous compaction failed to reopen
		if err != nil {
			return err
		}
		s.f = f
	}
	if _, err := s.f.Write(b); err != nil {
		return fmt.Errorf("history: write %s: %w", s.path, err)
	}
	if err := s.f.Sync(); err != nil {
		return fmt.Errorf("history: sync %s: %w", s.path, err)
	}
	return nil
}

// needsCompaction reports whether more than half the file's lines are
// records that are no longer retained.
func (s *File) needsCompaction() bool {
	s.mem.mu.RLock()
	live := s.mem.lenLocked()
	s.mem.mu.RUnlock()
	return s.lines > 2*live
}

// compact atomically replaces the file with just the retained records that
// have already been written (queued ones are appended afterwards as usual).
//
// Only seq <= written is snapshotted. Records above that are still in the
// queue and the writer appends them to the new file afterwards. Including
// them here would write each one twice.
func (s *File) compact() error {
	recs := s.mem.snapshot(s.written)
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, filepath.Base(s.path)+".compact-*")
	if err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	w := bufio.NewWriter(tmp)
	enc := json.NewEncoder(w) // Encode adds the newline
	for _, r := range recs {
		if err := enc.Encode(r); err != nil {
			tmp.Close()
			return fmt.Errorf("history: compact: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return fmt.Errorf("history: compact: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("history: compact: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("history: compact: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	if d, err := os.Open(dir); err == nil { // persist the rename
		d.Sync()
		d.Close()
	}
	s.lines = len(recs)
	f, err := openAppend(s.path)
	if err != nil {
		return err
	}
	s.f = f
	return nil
}
