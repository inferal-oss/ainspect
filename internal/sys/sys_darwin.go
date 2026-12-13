//go:build darwin

package sys

/*
#include <mach/mach.h>
#include <mach/mach_host.h>

static int ainspect_cpu(unsigned long long *busy, unsigned long long *total) {
	host_cpu_load_info_data_t info;
	mach_msg_type_number_t count = HOST_CPU_LOAD_INFO_COUNT;
	if (host_statistics(mach_host_self(), HOST_CPU_LOAD_INFO, (host_info_t)&info, &count) != KERN_SUCCESS) return -1;
	unsigned long long u = info.cpu_ticks[CPU_STATE_USER], s = info.cpu_ticks[CPU_STATE_SYSTEM];
	unsigned long long n = info.cpu_ticks[CPU_STATE_NICE], i = info.cpu_ticks[CPU_STATE_IDLE];
	*busy = u + s + n;
	*total = u + s + n + i;
	return 0;
}

static int ainspect_mem_used(unsigned long long *used) {
	vm_statistics64_data_t vm;
	mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
	if (host_statistics64(mach_host_self(), HOST_VM_INFO64, (host_info64_t)&vm, &count) != KERN_SUCCESS) return -1;
	vm_size_t page;
	host_page_size(mach_host_self(), &page);
	// Matches Activity Monitor's "Memory Used": app + wired + compressed.
	unsigned long long app = (unsigned long long)(vm.internal_page_count - vm.purgeable_count);
	*used = (app + vm.wire_count + vm.compressor_page_count) * (unsigned long long)page;
	return 0;
}
*/
import "C"

import (
	"encoding/binary"
	"errors"

	"golang.org/x/sys/unix"
)

func ReadCPU() (CPUTimes, error) {
	var busy, total C.ulonglong
	if C.ainspect_cpu(&busy, &total) != 0 {
		return CPUTimes{}, errors.New("host_statistics failed")
	}
	return CPUTimes{Busy: uint64(busy), Total: uint64(total)}, nil
}

func ReadMemory() (Memory, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return Memory{}, err
	}
	var used C.ulonglong
	if C.ainspect_mem_used(&used) != 0 {
		return Memory{}, errors.New("host_statistics64 failed")
	}
	return Memory{Total: total, Used: uint64(used)}, nil
}

// ReadPressure reads the kernel's memorystatus figures, the same ones
// memory_pressure(1) and Activity Monitor's pressure graph are based on.
func ReadPressure() (Pressure, error) {
	var p Pressure
	lvl, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return p, err
	}
	switch {
	case lvl >= 4:
		p.Level = PressureCritical
	case lvl >= 2:
		p.Level = PressureWarn
	}
	free, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		return p, err
	}
	p.FreePct = float64(free)
	p.Known = true
	// struct xsw_usage { u_int64_t total, avail, used; u_int32_t pagesize; boolean_t encrypted; }
	if b, err := unix.SysctlRaw("vm.swapusage"); err == nil && len(b) >= 24 {
		p.SwapTotal = binary.LittleEndian.Uint64(b[0:8])
		p.SwapUsed = binary.LittleEndian.Uint64(b[16:24])
	}
	return p, nil
}
