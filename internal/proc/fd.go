package proc

// FD types.
const (
	FDFile   = "file"
	FDTTY    = "tty"
	FDPipe   = "pipe"
	FDSocket = "socket"
	FDOther  = "other"
)

// FD describes one open file descriptor of a process.
type FD struct {
	Num   int
	Type  string
	Path  string // for files and ttys
	Write bool   // opened for writing
	// Pipe ends: Handle identifies this end, Peer the other (macOS); on
	// Linux both ends share Handle (the pipe inode) and Peer is zero.
	Handle, Peer uint64
}

// Writes reports whether fd is a regular file opened for writing, i.e. a
// log the process is producing.
func (f FD) Writes() bool { return f.Type == FDFile && f.Write }
