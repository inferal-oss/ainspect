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
			fd.inode, _ = strconv.ParseUint(strings.Trim(target[7:], "[]"), 10, 64)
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

// resolveListen fills in Listen for sockets found listening in
// /proc/net/tcp and tcp6.
func resolveListen(fds []FD) []FD {
	var any bool
	for _, f := range fds {
		any = any || f.inode != 0
	}
	if !any {
		return fds
	}
	ports := map[uint64]int{}
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		parseListen(string(b), ports)
	}
	for i := range fds {
		fds[i].Listen = ports[fds[i].inode]
	}
	return fds
}

// parseListen reads listening sockets (state 0A) from a /proc/net/tcp
// table into ports, by inode.
func parseListen(table string, ports map[uint64]int) {
	for _, line := range strings.Split(table, "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err1 := strconv.ParseUint(hexPort, 16, 16)
		inode, err2 := strconv.ParseUint(f[9], 10, 64)
		if err1 == nil && err2 == nil && inode != 0 {
			ports[inode] = int(port)
		}
	}
}
