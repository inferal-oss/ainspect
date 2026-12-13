package control

import (
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// Ref identifies a process instance: a PID is only signalled while it still
// belongs to the process that had it when the target was chosen.
type Ref struct {
	PID   int
	Start time.Time
}

// TerminateResult says how a termination went.
type TerminateResult struct {
	Ended  int // processes that exited after SIGTERM
	Killed int // processes that needed SIGKILL
	Left   int // processes still running afterwards
}

// Terminate ends the given processes and any descendants that appear
// meanwhile: SIGTERM first (with SIGCONT, so a stopped process can act on
// it), then SIGKILL for whatever is still running after grace. Each PID
// is re-checked against its start time right before every signal, and
// ainspect and its ancestors are never signalled.
func Terminate(refs []Ref, grace time.Duration) (TerminateResult, error) {
	protected := ProtectedPIDs()
	var res TerminateResult
	var errs []error
	signal := func(r Ref, sig syscall.Signal) bool {
		if err := syscall.Kill(r.PID, sig); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, fmt.Errorf("pid %d: %w", r.PID, err))
			}
			return false
		}
		return true
	}

	targets := live(refs)
	// Children spawned before the signals land are ended too.
	set := map[int]bool{}
	for _, r := range targets {
		set[r.PID] = true
	}
	targets = append(targets, live(withStarts(descendants(set)))...)
	var sent []Ref
	for _, r := range targets {
		if protected[r.PID] || r.PID <= 1 {
			continue
		}
		if signal(r, syscall.SIGTERM) {
			signal(r, syscall.SIGCONT)
			sent = append(sent, r)
		}
	}

	deadline := time.Now().Add(grace)
	for {
		left := live(sent)
		if len(left) == 0 || time.Now().After(deadline) {
			res.Ended = len(sent) - len(left)
			for _, r := range left {
				if signal(r, syscall.SIGKILL) {
					res.Killed++
				}
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if res.Killed > 0 {
		time.Sleep(200 * time.Millisecond)
		res.Left = len(live(sent))
	}
	return res, errors.Join(errs...)
}

// live keeps the refs whose process instance still exists, and isn't a
// zombie waiting to be reaped.
func live(refs []Ref) []Ref {
	infos, err := proc.List()
	if err != nil {
		return nil
	}
	now := map[int]proc.Info{}
	for _, in := range infos {
		now[in.PID] = in
	}
	var out []Ref
	for _, r := range refs {
		in, ok := now[r.PID]
		if ok && in.Start.Equal(r.Start) && !in.Zombie {
			out = append(out, r)
		}
	}
	return out
}

// withStarts turns PIDs into refs with their current start times.
func withStarts(pids []int) []Ref {
	infos, err := proc.List()
	if err != nil {
		return nil
	}
	start := map[int]time.Time{}
	for _, in := range infos {
		start[in.PID] = in.Start
	}
	out := make([]Ref, 0, len(pids))
	for _, pid := range pids {
		if t, ok := start[pid]; ok {
			out = append(out, Ref{PID: pid, Start: t})
		}
	}
	return out
}

// TerminateTargets returns what ending g (or, when pid is non-zero, that
// process and its subtree) should signal. A live chat's agent process is
// never included: ending it would close the chat itself.
func TerminateTargets(g *monitor.Group, pid int) []Ref {
	start := map[int]time.Time{}
	for _, p := range g.Procs {
		start[p.PID] = p.Start
	}
	var out []Ref
	for _, t := range Targets(g, pid) {
		if g.RootIsAgent && t == g.RootPID {
			continue
		}
		out = append(out, Ref{PID: t, Start: start[t]})
	}
	return out
}
