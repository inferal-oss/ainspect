//go:build darwin

package control

import "golang.org/x/sys/unix"

// From <sys/resource.h>. Darwin's background policy throttles CPU, disk and
// network I/O together and, unlike nice(1), the owner can lift it again.
const (
	prioDarwinProcess = 4
	prioDarwinBG      = 0x1000
)

// Prior is a process's scheduling state before Deprioritize.
type Prior struct {
	PID  int
	Nice int `json:",omitempty"` // unused on macOS
}

func lower(pid int) (Prior, error) {
	return Prior{PID: pid}, unix.Setpriority(prioDarwinProcess, pid, prioDarwinBG)
}

func raise(p Prior) error {
	return unix.Setpriority(prioDarwinProcess, p.PID, 0)
}

// RestoreNeedsPrivilege reports whether Restore may be refused without root.
const RestoreNeedsPrivilege = false
