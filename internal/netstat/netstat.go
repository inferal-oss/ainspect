// Package netstat reports cumulative per-process network byte counters.
package netstat

// Counters are cumulative bytes transferred by a process.
type Counters struct {
	In, Out uint64
}

// Available reports whether per-process network accounting is supported on
// this platform.
func Available() bool { return available }
