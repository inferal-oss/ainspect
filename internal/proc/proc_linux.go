//go:build linux

package proc

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// clockTicks is USER_HZ; it is 100 on every mainstream Linux configuration.
const clockTicks = 100

var bootTime = sync.OnceValue(func() time.Time {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return time.Unix(n, 0)
		}
	}
	return time.Time{}
})

var pageSize = uint64(os.Getpagesize())

type statFields struct {
	name         string
	ppid         int
	tty          int64
	stopped      bool
	zombie       bool
	majflt       uint64
	utime, stime uint64
	startTicks   uint64
	rssPages     uint64
	threads      int
}

func readStat(pid int) (statFields, error) {
	var sf statFields
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return sf, err
	}
	l, r := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
	if l < 0 || r < l {
		return sf, fmt.Errorf("malformed stat for %d", pid)
	}
	sf.name = string(b[l+1 : r])
	f := strings.Fields(string(b[r+1:]))
	// f[0] is state (field 3); field N is f[N-3].
	if len(f) < 22 {
		return sf, fmt.Errorf("short stat for %d", pid)
	}
	sf.ppid, _ = strconv.Atoi(f[1])
	sf.tty, _ = strconv.ParseInt(f[4], 10, 64)
	sf.stopped = f[0] == "T"
	sf.zombie = f[0] == "Z" || f[0] == "X"
	if sf.tty == 0 {
		sf.tty = -1
	}
	sf.majflt, _ = strconv.ParseUint(f[9], 10, 64)
	sf.utime, _ = strconv.ParseUint(f[11], 10, 64)
	sf.stime, _ = strconv.ParseUint(f[12], 10, 64)
	sf.threads, _ = strconv.Atoi(f[17])
	sf.startTicks, _ = strconv.ParseUint(f[19], 10, 64)
	sf.rssPages, _ = strconv.ParseUint(f[21], 10, 64)
	return sf, nil
}

// List returns every process visible to the caller.
func List() ([]Info, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	bt := bootTime()
	out := make([]Info, 0, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		sf, err := readStat(pid)
		if err != nil {
			continue
		}
		uid := -1
		if fi, err := e.Info(); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				uid = int(st.Uid)
			}
		}
		out = append(out, Info{
			PID:     pid,
			PPID:    sf.ppid,
			UID:     uid,
			Name:    sf.name,
			Start:   bt.Add(time.Duration(sf.startTicks) * time.Second / clockTicks),
			TTY:     sf.tty,
			Stopped: sf.stopped,
			Zombie:  sf.zombie,
		})
	}
	return out, nil
}

// LoadDetails reads the executable path, argv and selected environment
// variables of pid. It only succeeds for processes owned by the caller.
func LoadDetails(pid int) (*Details, error) {
	d := &Details{}
	d.Exe, _ = os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		d.Args = splitNul(b)
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		d.EnvHidden = true
		return d, err
	}
	env := splitNul(b)
	d.Env = filterEnv(env)
	d.EnvHidden = len(env) == 0
	return d, nil
}

func splitNul(b []byte) []string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil
	}
	return strings.Split(string(b), "\x00")
}

// ReadUsage returns cumulative counters for pid.
func ReadUsage(pid int) (Usage, error) {
	sf, err := readStat(pid)
	if err != nil {
		return Usage{}, err
	}
	u := Usage{
		CPU:     time.Duration(sf.utime+sf.stime) * time.Second / clockTicks,
		Mem:     sf.rssPages * pageSize,
		Threads: sf.threads,
	}
	u.PageIns = sf.majflt
	// schedstat: time on CPU, time waiting on a run queue, timeslices (ns).
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/schedstat", pid)); err == nil {
		if f := strings.Fields(string(b)); len(f) >= 2 {
			w, _ := strconv.ParseUint(f[1], 10, 64)
			u.RunWait = time.Duration(w)
		}
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			switch k {
			case "voluntary_ctxt_switches":
				u.CtxSwitches += n
			case "nonvoluntary_ctxt_switches":
				u.CtxSwitches += n
				u.Involuntary = n
			}
		}
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(line, ": ")
			if !ok {
				continue
			}
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			switch k {
			case "read_bytes":
				u.DiskRead = n
			case "write_bytes":
				u.DiskWrite = n
			}
		}
	}
	return u, nil
}

// Caps describes which scheduling counters ReadUsage fills in. Hardware
// counters (IPC) need perf_event_open and are not collected yet.
func Caps() SchedCaps { return SchedCaps{Invol: true} }
