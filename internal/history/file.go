package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// queueSize is how many records may wait for the writer goroutine. A room
// produces at most one record per round, so this is never reached in
// practice. Past it, Append keeps the record in memory only; the next
// compaction writes it out, otherwise it is lost on restart.
const queueSize = 1024

// maxLine bounds one JSON line (without its newline) when loading; longer
// lines are skipped.
const maxLine = 1 << 20

// fileMode is the mode of a newly created history file. An existing file
// keeps its mode across compactions.
const fileMode fs.FileMode = 0o600

// repairBackoff is how long the writer waits before retrying a failed
// compaction or repair, so a persistent failure doesn't rewrite the whole
// file after every round.
const repairBackoff = time.Minute

// File is a Store backed by an append-only JSON Lines file. Reads are
// served from memory; writes go to the file from one writer goroutine, so
// Append never blocks on disk. The file is rewritten (compacted) when more
// than half its lines are records no longer retained, and after a failed
// write (which may have left a partial line).
//
// The path must not be a symlink (it is refused), and its directory should
// be private to the server: compaction creates a temporary file there.
type File struct {
	mem  *Memory
	path string
	logf func(format string, args ...any)

	// mu is held across Append's memory insert and enqueue, so the queue
	// receives records in seq order; written depends on that order. It also
	// guards closed, so no send can race with close(queue).
	mu      sync.Mutex
	closed  bool
	dropped int // records not queued (queue full or closed), for throttled logging
	queue   chan entry
	done    chan struct{}
	err     error // result of the final flush, returned by Close

	// writeFn writes to the file; tests replace it to inject failures.
	writeFn func(f *os.File, b []byte) (int, error)

	// Owned by the writer goroutine (and openFile before it starts).
	f       *os.File
	mode    fs.FileMode
	lines   int    // lines in the file
	written uint64 // highest seq handed to the file; see writer
	// dirty means the file may not match what was meant to be written (a
	// write failed, possibly mid-line): it must be rewritten from memory
	// before anything else is appended.
	dirty      bool
	retryAfter time.Time // no compaction or repair attempt before this
}

// OpenFile loads path (creating it if missing) and returns a store that
// appends to it. Unreadable lines (for example a line cut short by a
// crash) are skipped with a log message, and the file is rewritten without
// them.
func OpenFile(path string, opts Options) (*File, error) {
	return openFile(path, opts, nil)
}

func openFile(path string, opts Options, writeFn func(*os.File, []byte) (int, error)) (*File, error) {
	opts = opts.withDefaults()
	if writeFn == nil {
		writeFn = (*os.File).Write
	}
	s := &File{
		mem:     NewMemory(opts),
		path:    path,
		logf:    opts.Logf,
		queue:   make(chan entry, queueSize),
		done:    make(chan struct{}),
		writeFn: writeFn,
		mode:    fileMode,
	}
	s.removeStaleTemps()
	dirty, endsMidLine, err := s.load()
	if err != nil {
		return nil, err
	}
	s.written = s.mem.seq
	if dirty || s.needsCompaction() {
		if err := s.compact(); err != nil {
			// Can't rewrite (read-only directory, bind-mounted file…):
			// keep going with the file as it is. Skipped lines stay
			// skipped on every load; just make sure the next record
			// starts on a fresh line.
			s.logf("%v; appending to the file as it is", err)
			s.retryAfter = time.Now().Add(repairBackoff)
			if s.f, err = s.openAppend(); err != nil {
				return nil, err
			}
			if endsMidLine {
				if err := s.writeAll([]byte{'\n'}); err != nil {
					s.f.Close()
					return nil, err
				}
			}
		}
	} else if s.f, err = s.openAppend(); err != nil {
		return nil, err
	}
	go s.writer()
	return s, nil
}

// openAppend opens the file for appending, creating it if needed (and then
// syncing the directory so the new entry survives a crash). It refuses to
// follow a symlink.
func (s *File) openAppend() (*os.File, error) {
	_, statErr := os.Lstat(s.path)
	created := errors.Is(statErr, fs.ErrNotExist)
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|oNoFollow, s.mode)
	if err != nil {
		return nil, fmt.Errorf("history: open %s: %w", s.path, err)
	}
	if created {
		syncDir(filepath.Dir(s.path))
	}
	return f, nil
}

// removeStaleTemps deletes temporary files left by a compaction that was
// interrupted by a crash: regular files named "<base>.compact-*" next to
// the history file. (Names are matched literally, not as a glob, so odd
// characters in the path can't widen the match.)
func (s *File) removeStaleTemps() {
	dir, prefix := filepath.Dir(s.path), filepath.Base(s.path)+".compact-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if err := os.Remove(p); err == nil {
			s.logf("history: removed stale %s", p)
		}
	}
}

// load reads the file into memory. dirty reports skipped lines or a
// missing final newline, either of which calls for a rewrite; endsMidLine
// reports the latter on its own.
func (s *File) load() (dirty, endsMidLine bool, err error) {
	f, err := os.OpenFile(s.path, os.O_RDONLY|oNoFollow, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("history: open %s: %w", s.path, err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		// Keep the operator's mode, minus access for other users: the
		// file holds player names and play times.
		s.mode = fi.Mode().Perm() &^ 0o007
	}

	r := bufio.NewReaderSize(f, 64<<10)
	for lineNo := 1; ; lineNo++ {
		line, err := readLine(r)
		eof := errors.Is(err, io.EOF)
		if eof && len(line) == 0 {
			return dirty, endsMidLine, nil
		}
		s.lines++
		switch {
		case errors.Is(err, errLineTooLong):
			s.logf("history: %s:%d: line too long, skipped", s.path, lineNo)
			dirty = true
			continue
		case err != nil && !eof:
			return false, false, fmt.Errorf("history: read %s: %w", s.path, err)
		case eof:
			// No trailing newline: the last write was cut short.
			// Appending now would fuse the next record onto this
			// partial line, so the file must be rewritten (or at least
			// get a newline) first.
			dirty, endsMidLine = true, true
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var rec Record
			if jerr := json.Unmarshal(line, &rec); jerr != nil {
				s.logf("history: %s:%d: unreadable record, skipped", s.path, lineNo)
				dirty = true
			} else if verr := Valid(rec); verr != nil {
				s.logf("history: %s:%d: %v, skipped", s.path, lineNo, verr)
				dirty = true
			} else {
				s.mem.addLocked(rec) // not shared yet: no lock needed
			}
		}
		if eof {
			return dirty, endsMidLine, nil
		}
	}
}

var errLineTooLong = errors.New("line too long")

// readLine returns the next line without its newline. A line longer than
// maxLine is consumed and reported as errLineTooLong. At the end of the
// input it returns io.EOF, with the final line if it had no newline.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		content := len(buf) + len(chunk)
		if err == nil {
			content-- // the newline doesn't count
		}
		if content > maxLine {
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

// Append implements Store. It never blocks on I/O.
//
// The record is added to memory and enqueued under s.mu, so queue order
// matches seq order; the writer relies on that (see writer). If the store
// is closed or the queue is full, the record is kept in memory only.
// Invalid records (see Valid) are dropped.
func (s *File) Append(r Record) {
	if err := Valid(r); err != nil {
		s.logf("history: dropping record: %v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mem.mu.Lock()
	seq := s.mem.addLocked(r)
	list := s.mem.rooms[NormalizeRoom(r.Room)]
	stored := list[len(list)-1].rec
	s.mem.mu.Unlock()
	if !s.closed {
		select {
		case s.queue <- entry{seq: seq, rec: stored}:
			return
		default:
		}
	}
	// Log the first drop and then every 100th, so a stalled disk doesn't
	// also flood the log.
	if s.dropped%100 == 0 {
		why := "write queue full"
		if s.closed {
			why = "store closed"
		}
		s.logf("history: %s, round %d of %s kept in memory only (%d so far)", why, r.Round, stored.Room, s.dropped+1)
	}
	s.dropped++
}

// List implements Store.
func (s *File) List(room string, limit int) []Record { return s.mem.List(room, limit) }

// Close stops accepting writes, flushes queued records to disk and closes
// the file. Records appended after Close stay in memory only. Later calls
// wait for the same flush and return the same result.
func (s *File) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	<-s.done
	return s.err
}

// writer appends queued records in batches, syncing after each, and
// rewrites the file when it is dirty or has grown well past what is
// retained.
//
// written is advanced past every dequeued batch, even one whose write
// failed: those records are in memory, and a failed write marks the file
// dirty, so the repairing compaction (which writes every retained record
// with seq <= written) puts them on disk. Records still queued have higher
// seqs, so compaction never writes them twice.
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
		s.written = batch[len(batch)-1].seq
		if s.dirty {
			// The file still needs repairing: rewriting it from memory
			// includes this batch.
			s.maybeCompact()
			continue
		}
		buf.Reset()
		n := 0
		for _, e := range batch {
			b, err := json.Marshal(e.rec)
			if err != nil {
				s.logf("history: encode round %d of %s: %v", e.rec.Round, e.rec.Room, err)
				continue
			}
			buf.Write(b)
			buf.WriteByte('\n')
			n++
		}
		if err := s.writeAll(buf.Bytes()); err != nil {
			s.logf("%v; will rewrite the file", err)
			s.dirty = true
			s.maybeCompact()
			continue
		}
		s.lines += n
		if s.needsCompaction() {
			s.maybeCompact()
		}
	}
	if s.dirty {
		s.retryAfter = time.Time{} // last chance: try now
		s.maybeCompact()
		if s.dirty {
			s.err = fmt.Errorf("history: %s could not be repaired after a failed write; recent rounds may be missing from it", s.path)
		}
	}
	if s.f != nil {
		if err := s.f.Sync(); err != nil && s.err == nil {
			s.err = fmt.Errorf("history: sync %s: %w", s.path, err)
		}
		if err := s.f.Close(); err != nil && s.err == nil {
			s.err = fmt.Errorf("history: close %s: %w", s.path, err)
		}
		s.f = nil
	}
}

// writeAll writes b to the file and syncs it.
func (s *File) writeAll(b []byte) error {
	if s.f == nil {
		f, err := s.openAppend() // a previous compaction failed to reopen
		if err != nil {
			return err
		}
		s.f = f
	}
	if _, err := s.writeFn(s.f, b); err != nil {
		return fmt.Errorf("history: write %s: %w", s.path, err)
	}
	if err := s.f.Sync(); err != nil {
		return fmt.Errorf("history: sync %s: %w", s.path, err)
	}
	return nil
}

// maybeCompact rewrites the file unless a recent attempt failed. On
// success the file is clean again.
func (s *File) maybeCompact() {
	if time.Now().Before(s.retryAfter) {
		return
	}
	if err := s.compact(); err != nil {
		s.logf("%v; retrying in %v", err, repairBackoff)
		s.retryAfter = time.Now().Add(repairBackoff)
		return
	}
	s.dirty = false
	s.retryAfter = time.Time{}
}

// needsCompaction reports whether more than half the file's lines are
// records that are no longer retained.
func (s *File) needsCompaction() bool {
	s.mem.mu.RLock()
	live := s.mem.lenLocked()
	s.mem.mu.RUnlock()
	return s.lines > 2*live
}

// compact atomically replaces the file with the retained records whose seq
// is <= written. Records above that are still queued; the writer appends
// them afterwards, so including them here would write them twice.
func (s *File) compact() error {
	recs := s.mem.snapshot(s.written)
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, filepath.Base(s.path)+".compact-*")
	if err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	fail := func(err error) error {
		tmp.Close()
		return fmt.Errorf("history: compact: %w", err)
	}
	w := bufio.NewWriter(tmp)
	n := 0
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			s.logf("history: compact: skipping round %d of %s: %v", r.Round, r.Room, err)
			continue
		}
		w.Write(b)
		w.WriteByte('\n')
		n++
	}
	if err := w.Flush(); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(s.mode); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("history: compact: %w", err)
	}
	syncDir(dir) // persist the rename
	if s.f != nil {
		s.f.Close()
		s.f = nil
	}
	s.lines = n
	// The file is now complete and clean. If reopening it fails, that is
	// not a failed compaction: writeAll retries the open before the next
	// write.
	if f, err := s.openAppend(); err != nil {
		s.logf("%v; will retry before the next write", err)
	} else {
		s.f = f
	}
	return nil
}

// syncDir fsyncs a directory so a create or rename in it is durable. It is
// best effort: some platforms can't sync directories.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}
