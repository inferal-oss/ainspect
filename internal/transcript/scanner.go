package transcript

import (
	"bytes"
	"io"
	"os"
	"time"
)

// Scanner follows a transcript file and reports the tool calls left open:
// ones the agent made but no result has answered yet. It keeps no entries,
// only the open call IDs and their timestamps, so a monitor can run one
// per chat per sample cheaply.
type Scanner struct {
	path   string
	parse  parser
	offset int64
	fi     os.FileInfo          // the file as of the last read, to spot replacement
	last   string               // kind of the last entry parsed
	turn   string               // last turn boundary the harness reported
	open   map[string]time.Time // open tool call ID → when it was made
}

// Scan opens the transcript at path in the given format and scans the
// tail of it once; later Poll calls read only what has been appended.
func Scan(format, path string) (*Scanner, error) {
	parse, err := parserFor(format)
	if err != nil {
		return nil, err
	}
	s := &Scanner{path: path, parse: parse, open: map[string]time.Time{}}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	s.fi = fi
	if err := s.seekTail(fi.Size()); err != nil {
		return nil, err
	}
	if err := s.read(); err != nil {
		return nil, err
	}
	return s, nil
}

// scanTail is how much of a transcript's tail the scanner reads on first
// use. A call still in flight is the last thing written to the file, so
// its line is always near the end; reading from the start would pull in
// hundreds of megabytes for long Claude sessions.
const scanTail = 4 << 20

// seekTail moves to the start of the tail window for a file of the given
// size and drops its partial first line: the window may begin mid-line.
func (s *Scanner) seekTail(size int64) error {
	s.offset = 0
	if size > scanTail {
		s.offset = size - scanTail
	}
	if s.offset == 0 {
		return nil
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(s.offset, io.SeekStart); err != nil {
		return err
	}
	chunk := make([]byte, 64<<10)
	for {
		n, rerr := f.Read(chunk)
		if n > 0 {
			if i := bytes.IndexByte(chunk[:n], '\n'); i >= 0 {
				s.offset += int64(i) + 1
				return nil
			}
			s.offset += int64(n)
		}
		if rerr != nil {
			break
		}
	}
	// No complete line inside the window: nothing to read.
	s.offset = size
	return nil
}

// Poll reads whatever has been appended since the last call and reports
// what the transcript says about the chat's activity.
func (s *Scanner) Poll(now time.Time, window time.Duration) (ScanState, error) {
	if err := s.read(); err != nil {
		return ScanState{}, err
	}
	st := ScanState{Open: len(s.open) > 0, Last: s.last, Turn: s.turn}
	cutoff := now.Add(-window)
	for _, t := range s.open {
		if !t.IsZero() && t.After(cutoff) {
			st.Recent = true
			return st, nil
		}
	}
	return st, nil
}

// ScanState is what a Poll says about a transcript.
type ScanState struct {
	Open   bool   // a tool call is open: made, not answered
	Recent bool   // an open call was made within the window
	Last   string // kind of the last entry: user, assistant, result, reasoning…
	Turn   string // "start" or "end": the harness's last turn boundary, if it has them
}

// read consumes complete lines from the offset on, updating the open set.
// A partial trailing line is left for the next read: it may still be
// being written. A replaced or truncated file is rescanned from its tail.
// Re-reading a partially consumed region is safe: consuming a line only
// adds or removes from a set.
func (s *Scanner) read() error {
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	// A replaced or truncated file rescans from the tail, same as a first
	// read: a call in flight is the last thing written.
	if s.fi != nil && (fi.Size() < s.offset || !os.SameFile(s.fi, fi)) {
		s.open, s.turn, s.last = map[string]time.Time{}, "", ""
		if err := s.seekTail(fi.Size()); err != nil {
			return err
		}
	}
	s.fi = fi
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(s.offset, io.SeekStart); err != nil {
		return err
	}
	var totalRead int64
	buf := make([]byte, 0, 64<<10)
	chunk := make([]byte, 64<<10)
	var rerr error
	for {
		var n int
		n, rerr = f.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			totalRead += int64(n)
			for {
				i := bytes.IndexByte(buf, '\n')
				if i < 0 {
					break
				}
				s.consume(buf[:i])
				buf = buf[i+1:]
			}
		}
		if rerr != nil {
			break
		}
	}
	s.offset += totalRead - int64(len(buf))
	if rerr != nil && rerr != io.EOF {
		return rerr
	}
	return nil
}

// consume updates the open set, the last entry and the last turn
// boundary from one transcript line.
func (s *Scanner) consume(line []byte) {
	for _, e := range s.parse(string(line)) {
		if e.Kind != "" {
			s.last = e.Kind
		}
		if e.Turn != "" {
			s.turn = e.Turn
		}
		switch e.Kind {
		case Tool:
			if e.CallID != "" {
				s.open[e.CallID] = e.Time
			}
		case Result:
			delete(s.open, e.CallID)
		}
	}
}
