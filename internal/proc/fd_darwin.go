//go:build darwin

package proc

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/stat.h>
#include <fcntl.h>
#include <string.h>
#include <arpa/inet.h>

static int ainspect_listfds(int pid, struct proc_fdinfo *buf, int size) {
	return proc_pidinfo(pid, PROC_PIDLISTFDS, 0, buf, size);
}

// ainspect_vnode fills path, writable and is-char-device for a vnode fd.
static int ainspect_vnode(int pid, int fd, char *path, int pathlen, int *write, int *chr) {
	struct vnode_fdinfowithpath vi;
	int n = proc_pidfdinfo(pid, fd, PROC_PIDFDVNODEPATHINFO, &vi, sizeof(vi));
	if (n != sizeof(vi)) return -1;
	strlcpy(path, vi.pvip.vip_path, pathlen);
	*write = (vi.pfi.fi_openflags & FWRITE) != 0;
	*chr = S_ISCHR(vi.pvip.vip_vi.vi_stat.vst_mode);
	return 0;
}

static int ainspect_cwd(int pid, char *path, int pathlen) {
	struct proc_vnodepathinfo vpi;
	int n = proc_pidinfo(pid, PROC_PIDVNODEPATHINFO, 0, &vpi, sizeof(vpi));
	if (n != sizeof(vpi)) return -1;
	strlcpy(path, vpi.pvi_cdir.vip_path, pathlen);
	return 0;
}

static int ainspect_pipe(int pid, int fd, unsigned long long *handle, unsigned long long *peer, int *write) {
	struct pipe_fdinfo pi;
	int n = proc_pidfdinfo(pid, fd, PROC_PIDFDPIPEINFO, &pi, sizeof(pi));
	if (n != sizeof(pi)) return -1;
	*handle = pi.pipeinfo.pipe_handle;
	*peer = pi.pipeinfo.pipe_peerhandle;
	*write = (pi.pfi.fi_openflags & FWRITE) != 0;
	return 0;
}

// ainspect_listen returns the local port of a listening TCP socket, or -1.
static int ainspect_listen(int pid, int fd) {
	struct socket_fdinfo si;
	int n = proc_pidfdinfo(pid, fd, PROC_PIDFDSOCKETINFO, &si, sizeof(si));
	if (n != sizeof(si)) return -1;
	if (si.psi.soi_kind != SOCKINFO_TCP) return -1;
	if (si.psi.soi_proto.pri_tcp.tcpsi_state != TSI_S_LISTEN) return -1;
	return ntohs(si.psi.soi_proto.pri_tcp.tcpsi_ini.insi_lport);
}
*/
import "C"

import (
	"fmt"
	"strings"
)

// FDs lists pid's open file descriptors. It only works for processes owned
// by the caller.
func FDs(pid int) ([]FD, error) {
	n := C.ainspect_listfds(C.int(pid), nil, 0)
	if n <= 0 {
		return nil, fmt.Errorf("list fds of %d failed", pid)
	}
	count := int(n)/int(C.sizeof_struct_proc_fdinfo) + 16
	buf := make([]C.struct_proc_fdinfo, count)
	n = C.ainspect_listfds(C.int(pid), &buf[0], C.int(count*int(C.sizeof_struct_proc_fdinfo)))
	if n <= 0 {
		return nil, fmt.Errorf("list fds of %d failed", pid)
	}
	buf = buf[:int(n)/int(C.sizeof_struct_proc_fdinfo)]
	out := make([]FD, 0, len(buf))
	var path [C.MAXPATHLEN]C.char
	for _, fi := range buf {
		fd := FD{Num: int(fi.proc_fd), Type: FDOther}
		switch fi.proc_fdtype {
		case C.PROX_FDTYPE_VNODE:
			var w, chr C.int
			if C.ainspect_vnode(C.int(pid), fi.proc_fd, &path[0], C.int(len(path)), &w, &chr) == 0 {
				fd.Path = C.GoString(&path[0])
				fd.Write = w != 0
				fd.Type = FDFile
				if chr != 0 {
					fd.Type = FDOther
					if strings.HasPrefix(fd.Path, "/dev/tty") || strings.HasPrefix(fd.Path, "/dev/pts") {
						fd.Type = FDTTY
					}
				}
			}
		case C.PROX_FDTYPE_PIPE:
			var h, p C.ulonglong
			var w C.int
			fd.Type = FDPipe
			if C.ainspect_pipe(C.int(pid), fi.proc_fd, &h, &p, &w) == 0 {
				fd.Handle, fd.Peer, fd.Write = uint64(h), uint64(p), w != 0
			}
		case C.PROX_FDTYPE_SOCKET:
			fd.Type = FDSocket
			if port := C.ainspect_listen(C.int(pid), fi.proc_fd); port >= 0 {
				fd.Listen = int(port)
			}
		}
		out = append(out, fd)
	}
	return out, nil
}

// PipePeer reports whether b is the other end of pipe a.
func PipePeer(a, b FD) bool {
	return a.Type == FDPipe && b.Type == FDPipe && a.Peer != 0 && a.Peer == b.Handle
}

// CWD returns pid's current working directory (own processes only).
func CWD(pid int) (string, error) {
	var path [C.MAXPATHLEN]C.char
	if C.ainspect_cwd(C.int(pid), &path[0], C.int(len(path))) != 0 {
		return "", fmt.Errorf("cwd of %d unavailable", pid)
	}
	return C.GoString(&path[0]), nil
}

// resolveListen is a no-op: FDs already reads listening ports on macOS.
func resolveListen(fds []FD) []FD { return fds }
