//go:build linux

package control

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// CanPinCPUs is true on Linux: processes can be pinned to any CPU set.
const CanPinCPUs = true

// Pin restricts every thread of pids and their descendants to cpus.
func Pin(pids []int, cpus []int) (int, error) {
	if len(cpus) == 0 {
		return 0, errors.New("name the CPUs to pin to, e.g. 0-3")
	}
	var set unix.CPUSet
	for _, c := range cpus {
		set.Set(c)
	}
	return setAffinity(withDescendants(pids), &set)
}

// Unpin lets pids and their descendants run on every online CPU.
func Unpin(pids []int) (int, error) {
	var set unix.CPUSet
	for c := 0; c < runtime.NumCPU(); c++ {
		set.Set(c)
	}
	return setAffinity(withDescendants(pids), &set)
}

// setAffinity applies set to every thread: affinity is per thread.
func setAffinity(pids []int, set *unix.CPUSet) (int, error) {
	n := 0
	var errs []error
	for _, pid := range pids {
		tids := []int{pid}
		if ents, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task"); err == nil {
			tids = tids[:0]
			for _, e := range ents {
				if t, err := strconv.Atoi(e.Name()); err == nil {
					tids = append(tids, t)
				}
			}
		}
		ok := false
		for _, tid := range tids {
			if err := unix.SchedSetaffinity(tid, set); err != nil {
				if !errors.Is(err, syscall.ESRCH) {
					errs = append(errs, fmt.Errorf("pid %d thread %d: %w", pid, tid, err))
				}
				continue
			}
			ok = true
		}
		if ok {
			n++
		}
	}
	return n, errors.Join(errs...)
}
