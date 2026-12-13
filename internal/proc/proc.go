// Package proc provides a portable, minimal process table with the resource
// counters ainspect needs. Platform specifics live in proc_<os>.go.
package proc

import (
	"path/filepath"
	"strings"
	"time"
)

// Info is the identity of a process. It is cheap to list for every process
// on the system; arguments and environment are loaded lazily via LoadDetails.
type Info struct {
	PID   int
	PPID  int
	UID   int
	Name  string
	Start time.Time
	// TTY is the controlling terminal device number, or -1 when there is none.
	TTY int64
	// Stopped is true for processes suspended by SIGSTOP/SIGTSTP.
	Stopped bool
	// Zombie is true for processes that exited but haven't been reaped.
	Zombie bool
}

// Key identifies a process instance across PID reuse.
type Key struct {
	PID   int
	Start int64
}

func (i *Info) Key() Key { return Key{PID: i.PID, Start: i.Start.UnixNano()} }

// Details holds the slower-to-fetch, immutable parts of a process.
type Details struct {
	Exe  string
	Args []string
	// Env contains only the variables listed in EnvKeys.
	Env map[string]string
	// EnvHidden is set when the environment could not be read at all. macOS
	// hides it for Apple platform binaries (/bin/zsh, /usr/bin/make, …).
	EnvHidden bool
}

// Usage holds cumulative resource counters for a process.
type Usage struct {
	CPU       time.Duration // user + system
	Mem       uint64        // physical footprint (macOS) or RSS (Linux), bytes
	DiskRead  uint64        // bytes
	DiskWrite uint64        // bytes
	Threads   int

	// Scheduling counters (cumulative). Zero where the platform has none.
	RunWait      time.Duration // time runnable but waiting for a core
	CtxSwitches  uint64        // context switches
	Involuntary  uint64        // involuntary (preemptions), Linux only
	PageIns      uint64        // pages read from disk (major faults)
	Instructions uint64        // retired instructions (macOS)
	Cycles       uint64        // CPU cycles (macOS)
	PCoreCPU     time.Duration // CPU time on performance cores (macOS)
}

// Capabilities of the platform's scheduling counters.
type SchedCaps struct {
	IPC   bool // Instructions/Cycles available
	PCore bool // PCoreCPU available
	Invol bool // Involuntary available
}

// EnvKeys are the environment variables worth retaining; everything else is
// dropped at parse time so we never hold onto secrets from other processes.
var EnvKeys = map[string]bool{
	"CODEX_THREAD_ID":        true,
	"CODEX_SESSION_ID":       true,
	"CLAUDE_CODE_SESSION_ID": true,
	"CLAUDE_PID":             true,
}

// Base returns the executable name, preferring the full path when known.
func (d *Details) Base(fallback string) string {
	if d != nil && d.Exe != "" {
		return filepath.Base(d.Exe)
	}
	if d != nil && len(d.Args) > 0 {
		return filepath.Base(d.Args[0])
	}
	return fallback
}

// Command renders the argument vector as a single line.
func (d *Details) Command(fallback string) string {
	if d == nil || len(d.Args) == 0 {
		return fallback
	}
	return strings.Join(d.Args, " ")
}

func filterEnv(entries []string) map[string]string {
	var env map[string]string
	for _, e := range entries {
		k, v, ok := strings.Cut(e, "=")
		if !ok || !EnvKeys[k] {
			continue
		}
		if env == nil {
			env = make(map[string]string, 2)
		}
		env[k] = v
	}
	return env
}
