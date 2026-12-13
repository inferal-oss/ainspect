package proc

import "slices"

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
	// Listen is the port of a listening TCP socket, 0 otherwise.
	Listen int
	inode  uint64 // socket inode (Linux)
}

// ListenPorts lists the TCP ports pid listens on, in ascending order.
func ListenPorts(pid int) []int {
	fds, err := FDs(pid)
	if err != nil {
		return nil
	}
	fds = resolveListen(fds)
	seen := map[int]bool{}
	var out []int
	for _, f := range fds {
		if f.Listen > 0 && !seen[f.Listen] {
			seen[f.Listen] = true
			out = append(out, f.Listen)
		}
	}
	slices.Sort(out)
	return out
}

// Writes reports whether fd is a regular file opened for writing, i.e. a
// log the process is producing.
func (f FD) Writes() bool { return f.Type == FDFile && f.Write }
