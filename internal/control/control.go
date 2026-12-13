// Package control suspends and resumes agent process trees.
package control

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// Targets returns the processes a pause/resume of g should act on: the whole
// group, or, when pid is non-zero, that process and its subtree. Processes
// are in tree order (parents before children).
func Targets(g *monitor.Group, pid int) []int {
	if pid == 0 {
		out := make([]int, len(g.Procs))
		for i, p := range g.Procs {
			out[i] = p.PID
		}
		return out
	}
	// Procs is in depth-first order, so a subtree is a contiguous run of
	// deeper entries following its root.
	for i, p := range g.Procs {
		if p.PID != pid {
			continue
		}
		out := []int{p.PID}
		for _, c := range g.Procs[i+1:] {
			if c.Depth <= p.Depth {
				break
			}
			out = append(out, c.PID)
		}
		return out
	}
	return nil
}

// Pause sends SIGSTOP to pids, parents first so a parent cannot spawn new
// children mid-way, then sweeps once more for descendants that appeared in
// the meantime. It returns how many processes were stopped.
func Pause(pids []int) (int, error) {
	protected := ProtectedPIDs()
	stopped := map[int]bool{}
	var errs []error
	stop := func(pid int) {
		if stopped[pid] || protected[pid] || pid <= 1 {
			return
		}
		if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, fmt.Errorf("pid %d: %w", pid, err))
			}
			return
		}
		stopped[pid] = true
	}
	for _, pid := range pids {
		stop(pid)
	}
	for _, pid := range descendants(stopped) {
		stop(pid)
	}
	return len(stopped), errors.Join(errs...)
}

// Resume sends SIGCONT to pids and any stopped descendants, children first so
// nothing resumes into a parent that is still frozen.
func Resume(pids []int) (int, error) {
	set := map[int]bool{}
	for _, pid := range pids {
		set[pid] = true
	}
	all := append(append([]int{}, pids...), descendants(set)...)
	var errs []error
	n := 0
	for i := len(all) - 1; i >= 0; i-- {
		pid := all[i]
		if pid <= 1 {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, fmt.Errorf("pid %d: %w", pid, err))
			}
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// descendants lists live processes below any pid in roots that are not
// themselves in roots, parents before children.
func descendants(roots map[int]bool) []int {
	infos, err := proc.List()
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, in := range infos {
		children[in.PPID] = append(children[in.PPID], in.PID)
	}
	var out []int
	seen := map[int]bool{}
	var walk func(pid int)
	walk = func(pid int) {
		for _, c := range children[pid] {
			if seen[c] {
				continue
			}
			seen[c] = true
			if !roots[c] {
				out = append(out, c)
			}
			walk(c)
		}
	}
	for pid := range roots {
		walk(pid)
	}
	return out
}

// ProtectedPIDs is ainspect itself and its ancestors: stopping any of them
// would freeze the terminal running ainspect.
func ProtectedPIDs() map[int]bool {
	out := map[int]bool{os.Getpid(): true}
	infos, err := proc.List()
	if err != nil {
		return out
	}
	parent := map[int]int{}
	for _, in := range infos {
		parent[in.PID] = in.PPID
	}
	for pid := os.Getppid(); pid > 1 && !out[pid]; pid = parent[pid] {
		out[pid] = true
	}
	return out
}
