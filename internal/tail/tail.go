// Package tail follows a growing text file from its end, and can load
// earlier parts on demand, without ever reading the whole file. Agent
// transcripts can run to hundreds of megabytes.
package tail

import (
	"bytes"
	"io"
	"os"
)

// File is a window [start, end) of complete lines of a file.
type File struct {
	Path string

	lines   []string
	start   int64  // file offset of lines[0] (or of frag, if any)
	end     int64  // offset just past the last complete line
	frag    []byte // bytes at start belonging to a line that began earlier
	partial []byte // trailing bytes after the last newline
	ino     uint64
}

// MaxLine bounds a single line; longer ones are cut (agent tool output can
// be enormous single JSON lines).
const MaxLine = 256 << 10

// Open reads roughly the last initial bytes of path.
func Open(path string, initial int64) (*File, error) {
	f := &File{Path: path}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	f.ino = inode(fi)
	size := fi.Size()
	f.start = max(size-initial, 0)
	f.end = f.start
	if f.start > 0 {
		// Treat the leading partial line as a fragment of an earlier line.
		f.frag = []byte{}
	}
	_, err = f.Poll()
	return f, err
}

// Lines returns the complete lines currently loaded, oldest first.
func (f *File) Lines() []string { return f.lines }

// AtStart reports whether the window reaches the beginning of the file.
func (f *File) AtStart() bool { return f.start == 0 && f.frag == nil }

// Poll appends lines written since the last call. It returns how many were
// added, and resets the window if the file was truncated or replaced.
func (f *File) Poll() (int, error) {
	fi, err := os.Stat(f.Path)
	if err != nil {
		return 0, err
	}
	if inode(fi) != f.ino || fi.Size() < f.end {
		// Rotated or truncated: start over from the new file's tail.
		nf, err := Open(f.Path, 1<<20)
		if err != nil {
			return 0, err
		}
		*f = *nf
		return len(f.lines), nil
	}
	if fi.Size() == f.end+int64(len(f.partial)) {
		return 0, nil
	}
	fd, err := os.Open(f.Path)
	if err != nil {
		return 0, err
	}
	defer fd.Close()
	readFrom := f.end + int64(len(f.partial))
	buf, err := io.ReadAll(io.NewSectionReader(fd, readFrom, fi.Size()-readFrom))
	if err != nil {
		return 0, err
	}
	data := append(f.partial, buf...)
	if f.frag != nil && len(f.lines) == 0 && f.start == f.end {
		// First read after Open mid-file: split off the leading fragment.
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			f.partial = data
			return 0, nil
		}
		f.frag = append([]byte{}, data[:i]...)
		f.end += int64(i + 1)
		data = data[i+1:]
	}
	n := 0
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		f.lines = append(f.lines, clip(data[:i]))
		f.end += int64(i + 1)
		data = data[i+1:]
		n++
	}
	f.partial = append([]byte{}, data...)
	return n, nil
}

// LoadEarlier prepends up to about n bytes of earlier lines. It returns how
// many lines were added.
func (f *File) LoadEarlier(n int64) (int, error) {
	if f.AtStart() {
		return 0, nil
	}
	from := max(f.start-n, 0)
	fd, err := os.Open(f.Path)
	if err != nil {
		return 0, err
	}
	defer fd.Close()
	buf, err := io.ReadAll(io.NewSectionReader(fd, from, f.start-from))
	if err != nil {
		return 0, err
	}
	data := append(buf, f.frag...)
	var frag []byte
	if from > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			// The whole chunk is inside one line; keep reaching back.
			f.frag, f.start = data, from
			return 0, nil
		}
		frag = append([]byte{}, data[:i]...)
		data = data[i+1:]
	}
	var earlier []string
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			earlier = append(earlier, clip(data)) // the old fragment completes here
			break
		}
		earlier = append(earlier, clip(data[:i]))
		data = data[i+1:]
	}
	f.lines = append(earlier, f.lines...)
	f.start, f.frag = from, frag
	return len(earlier), nil
}

func clip(b []byte) string {
	if len(b) > MaxLine {
		b = b[:MaxLine]
	}
	return string(b)
}
