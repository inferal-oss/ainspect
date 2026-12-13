//go:build darwin

package control

import (
	"errors"
	"fmt"
	"syscall"
)

// CanPinCPUs is false on macOS: Apple silicon has no CPU affinity API. The
// only steering available is between core clusters, by moving processes to
// the efficiency cores with the background policy.
const CanPinCPUs = false

// Pin moves pids and their descendants to the efficiency cores. cpus must
// be empty on macOS.
func Pin(pids []int, cpus []int) (int, error) {
	if len(cpus) > 0 {
		return 0, errors.New("macOS has no CPU affinity; only pinning to the efficiency cores is possible")
	}
	return apply(withDescendants(pids), lower)
}

// Unpin lets pids and their descendants run on any core again.
func Unpin(pids []int) (int, error) {
	return apply(withDescendants(pids), func(pid int) (Prior, error) { return Prior{PID: pid}, raise(Prior{PID: pid}) })
}

func apply(pids []int, f func(int) (Prior, error)) (int, error) {
	n := 0
	var errs []error
	for _, pid := range pids {
		if _, err := f(pid); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				errs = append(errs, fmt.Errorf("pid %d: %w", pid, err))
			}
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}
