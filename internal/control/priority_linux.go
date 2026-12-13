//go:build linux

package control

import "golang.org/x/sys/unix"

// Prior is a process's scheduling state before Deprioritize.
type Prior struct {
	PID  int
	Nice int
}

// Linux has no unprivileged, reversible equivalent of Darwin's background
// policy short of cgroups, so we renice to 19. Raising priority back needs
// CAP_SYS_NICE or a permissive RLIMIT_NICE; Restore reports the refusal.
func lower(pid int) (Prior, error) {
	// getpriority(2) returns 20-nice via the raw syscall that x/sys wraps.
	cur, err := unix.Getpriority(unix.PRIO_PROCESS, pid)
	if err != nil {
		return Prior{}, err
	}
	return Prior{PID: pid, Nice: 20 - cur}, unix.Setpriority(unix.PRIO_PROCESS, pid, 19)
}

func raise(p Prior) error {
	return unix.Setpriority(unix.PRIO_PROCESS, p.PID, p.Nice)
}

// RestoreNeedsPrivilege reports whether Restore may be refused without root.
const RestoreNeedsPrivilege = true
