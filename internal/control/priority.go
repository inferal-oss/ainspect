package control

import (
	"errors"
	"fmt"
	"syscall"
)

// Deprioritize lowers the scheduling priority of pids (and their current
// descendants) in a way the same unprivileged user can undo with Restore.
// It returns the processes it changed and their prior state for Restore.
func Deprioritize(pids []int) ([]Prior, error) {
	protected := ProtectedPIDs()
	set := map[int]bool{}
	for _, pid := range pids {
		set[pid] = true
	}
	all := append(append([]int{}, pids...), descendants(set)...)
	var out []Prior
	var errs []error
	for _, pid := range all {
		if pid <= 1 || protected[pid] {
			continue
		}
		prior, err := lower(pid)
		if err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, fmt.Errorf("pid %d: %w", pid, err))
			}
			continue
		}
		out = append(out, prior)
	}
	return out, errors.Join(errs...)
}

// Restore undoes Deprioritize for the given processes.
func Restore(priors []Prior) error {
	var errs []error
	for _, p := range priors {
		if err := raise(p); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("pid %d: %w", p.PID, err))
		}
	}
	return errors.Join(errs...)
}
