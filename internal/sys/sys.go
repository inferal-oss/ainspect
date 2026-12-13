// Package sys reports whole-machine CPU and memory figures.
package sys

// CPUTimes are cumulative CPU ticks across all cores.
type CPUTimes struct {
	Busy, Total uint64
}

// Memory is the machine's physical memory state, in bytes.
type Memory struct {
	Total, Used uint64
}
