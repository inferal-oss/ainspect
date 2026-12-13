//go:build darwin || linux

package proc

import (
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var ttyNames struct {
	sync.Mutex
	m       map[int64]string
	scanned time.Time
}

// TTYName resolves a controlling-terminal device number to its /dev path.
func TTYName(dev int64) string {
	if dev < 0 {
		return ""
	}
	ttyNames.Lock()
	defer ttyNames.Unlock()
	if name, ok := ttyNames.m[dev]; ok {
		return name
	}
	// Terminals come and go, so rescan on a miss, but at most once a second:
	// a device that isn't under /dev would otherwise trigger a full /dev
	// scan for every lookup.
	if time.Since(ttyNames.scanned) < time.Second {
		return ""
	}
	ttyNames.scanned = time.Now()
	ttyNames.m = make(map[int64]string)
	for _, pattern := range []string{"/dev/ttys*", "/dev/pts/*", "/dev/tty*"} {
		paths, _ := filepath.Glob(pattern)
		for _, p := range paths {
			var st syscall.Stat_t
			if syscall.Stat(p, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFCHR {
				continue
			}
			rdev := int64(st.Rdev)
			if _, dup := ttyNames.m[rdev]; !dup {
				ttyNames.m[rdev] = p
			}
		}
	}
	return ttyNames.m[dev]
}
