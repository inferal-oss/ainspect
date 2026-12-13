//go:build darwin

package proc

/*
#include <libproc.h>
#include <sys/resource.h>
#include <mach/mach_time.h>

static int ainspect_rusage(int pid, struct rusage_info_v6 *ri) {
	return proc_pid_rusage(pid, RUSAGE_INFO_V6, (rusage_info_t *)ri);
}

static int ainspect_taskinfo(int pid, int *threads, int *csw) {
	struct proc_taskinfo ti;
	int n = proc_pidinfo(pid, PROC_PIDTASKINFO, 0, &ti, sizeof(ti));
	if (n != sizeof(ti)) return -1;
	*threads = ti.pti_threadnum;
	*csw = ti.pti_csw;
	return 0;
}

static int ainspect_path(int pid, char *buf, int size) {
	return proc_pidpath(pid, buf, size);
}
*/
import "C"

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// List returns every process visible to the caller.
func List() ([]Info, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, fmt.Errorf("sysctl kern.proc.all: %w", err)
	}
	out := make([]Info, 0, len(kps))
	for i := range kps {
		kp := &kps[i]
		if kp.Proc.P_pid == 0 {
			continue
		}
		name := kp.Proc.P_comm[:]
		if n := bytes.IndexByte(name, 0); n >= 0 {
			name = name[:n]
		}
		st := kp.Proc.P_starttime
		out = append(out, Info{
			PID:   int(kp.Proc.P_pid),
			PPID:  int(kp.Eproc.Ppid),
			UID:   int(kp.Eproc.Ucred.Uid),
			Name:  string(name),
			Start: time.Unix(int64(st.Sec), int64(st.Usec)*1000),
			TTY:   ttyDev(kp.Eproc.Tdev),
			// SSTOP and SZOMB from <sys/proc.h>.
			Stopped: kp.Proc.P_stat == 4,
			Zombie:  kp.Proc.P_stat == 5,
		})
	}
	return out, nil
}

// LoadDetails reads the executable path, argv and selected environment
// variables of pid. It only succeeds for processes owned by the caller.
func LoadDetails(pid int) (*Details, error) {
	d := &Details{Exe: exePath(pid)}
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return d, err
	}
	if len(buf) < 4 {
		return d, fmt.Errorf("procargs2: short buffer")
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	// Executable path, then NUL padding.
	if n := bytes.IndexByte(rest, 0); n >= 0 {
		if d.Exe == "" {
			d.Exe = string(rest[:n])
		}
		rest = rest[n:]
	}
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	var env []string
	for i := 0; len(rest) > 0; i++ {
		n := bytes.IndexByte(rest, 0)
		if n < 0 {
			n = len(rest)
		}
		s := string(rest[:n])
		if n < len(rest) {
			rest = rest[n+1:]
		} else {
			rest = nil
		}
		if i < argc {
			d.Args = append(d.Args, s)
			continue
		}
		if s == "" {
			break
		}
		env = append(env, s)
	}
	d.Env = filterEnv(env)
	d.EnvHidden = len(env) == 0
	return d, nil
}

func exePath(pid int) string {
	var buf [4 * C.MAXPATHLEN]C.char
	n := C.ainspect_path(C.int(pid), &buf[0], C.int(len(buf)))
	if n <= 0 {
		return ""
	}
	return C.GoStringN(&buf[0], n)
}

var timebase = sync.OnceValue(func() float64 {
	var tb C.mach_timebase_info_data_t
	C.mach_timebase_info(&tb)
	if tb.denom == 0 {
		return 1
	}
	return float64(tb.numer) / float64(tb.denom)
})

// ReadUsage returns cumulative counters for pid.
func ReadUsage(pid int) (Usage, error) {
	var ri C.struct_rusage_info_v6
	if rc := C.ainspect_rusage(C.int(pid), &ri); rc != 0 {
		return Usage{}, fmt.Errorf("proc_pid_rusage(%d) failed", pid)
	}
	tb := timebase()
	dur := func(ticks C.uint64_t) time.Duration { return time.Duration(float64(ticks) * tb) }
	cpu := dur(ri.ri_user_time + ri.ri_system_time)
	u := Usage{
		CPU:       cpu,
		Mem:       uint64(ri.ri_phys_footprint),
		DiskRead:  uint64(ri.ri_diskio_bytesread),
		DiskWrite: uint64(ri.ri_diskio_byteswritten),
		// ri_runnable_time counts time running as well as waiting to run.
		RunWait:      max(dur(ri.ri_runnable_time)-cpu, 0),
		PageIns:      uint64(ri.ri_pageins),
		Instructions: uint64(ri.ri_instructions),
		Cycles:       uint64(ri.ri_cycles),
		PCoreCPU:     dur(ri.ri_user_ptime + ri.ri_system_ptime),
	}
	// PROC_PIDTASKINFO can fail where rusage succeeded; leave zeros then.
	var threads, csw C.int
	if C.ainspect_taskinfo(C.int(pid), &threads, &csw) == 0 {
		u.Threads, u.CtxSwitches = int(threads), uint64(uint32(csw))
	}
	return u, nil
}

func ttyDev(d int32) int64 {
	if d == -1 {
		return -1
	}
	return int64(uint32(d))
}

// Caps describes which scheduling counters ReadUsage fills in.
func Caps() SchedCaps { return SchedCaps{IPC: true, PCore: true} }
