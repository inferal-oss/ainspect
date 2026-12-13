//go:build linux

package proc

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// FDs lists pid's open file descriptors. It only works for processes owned
// by the caller.
func FDs(pid int) ([]FD, error) {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]FD, 0, len(ents))
	for _, e := range ents {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		target, err := os.Readlink(dir + "/" + e.Name())
		if err != nil {
			continue
		}
		fd := FD{Num: n, Type: FDOther, Write: fdWritable(pid, n)}
		switch {
		case strings.HasPrefix(target, "pipe:["):
			fd.Type = FDPipe
			fd.Handle, _ = strconv.ParseUint(strings.Trim(target[5:], "[]"), 10, 64)
		case strings.HasPrefix(target, "socket:["):
			fd.Type = FDSocket
		case strings.HasPrefix(target, "/dev/pts/"), strings.HasPrefix(target, "/dev/tty"):
			fd.Type, fd.Path = FDTTY, target
		case strings.HasPrefix(target, "/"):
			if fi, err := os.Stat(target); err == nil && fi.Mode().IsRegular() {
				fd.Type, fd.Path = FDFile, target
			}
		}
		out = append(out, fd)
	}
	return out, nil
}

func fdWritable(pid, fd int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/fdinfo/%d", pid, fd))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "flags:"); ok {
			flags, _ := strconv.ParseUint(strings.TrimSpace(v), 8, 64)
			return flags&3 != 0 // O_WRONLY or O_RDWR
		}
	}
	return false
}

// PipePeer reports whether b is the other end of pipe a: same pipe inode,
// opposite direction.
func PipePeer(a, b FD) bool {
	return a.Type == FDPipe && b.Type == FDPipe && a.Handle != 0 && a.Handle == b.Handle && a.Write != b.Write
}

// CWD returns pid's current working directory (own processes only).
func CWD(pid int) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
}
