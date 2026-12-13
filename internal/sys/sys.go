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

// Pressure levels, as reported by the kernel.
const (
	PressureNormal   = 0
	PressureWarn     = 1
	PressureCritical = 2
)

// Pressure is the kernel's view of how close the machine is to running out
// of memory.
type Pressure struct {
	// Level is PressureNormal, PressureWarn or PressureCritical.
	Level int
	// FreePct is the share of memory the kernel considers available
	// (including reclaimable caches and compressible pages), 0..100.
	FreePct float64
	// SwapUsed and SwapTotal are in bytes.
	SwapUsed, SwapTotal uint64
	// Known is set when the reading succeeded; an unknown reading must
	// never be mistaken for memory running out.
	Known bool
}
