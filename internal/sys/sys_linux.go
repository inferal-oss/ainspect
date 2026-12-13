//go:build linux

package sys

import (
	"bufio"
	"errors"
	"os"
	"strconv"
	"strings"
)

func ReadCPU() (CPUTimes, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return CPUTimes{}, err
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return CPUTimes{}, errors.New("unexpected /proc/stat format")
	}
	var t CPUTimes
	for i, s := range f[1:] {
		if i >= 8 {
			// guest and guest_nice are already included in user and nice.
			break
		}
		n, _ := strconv.ParseUint(s, 10, 64)
		t.Total += n
		// idle (3) and iowait (4) are not busy time.
		if i != 3 && i != 4 {
			t.Busy += n
		}
	}
	return t, nil
}

func ReadMemory() (Memory, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	defer f.Close()
	var total, avail uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
		switch k {
		case "MemTotal":
			total = n * 1024
		case "MemAvailable":
			avail = n * 1024
		}
	}
	return Memory{Total: total, Used: total - avail}, nil
}

// ReadPressure derives pressure from MemAvailable and, where the kernel has
// it, PSI (/proc/pressure/memory).
func ReadPressure() (Pressure, error) {
	var p Pressure
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return p, err
	}
	defer f.Close()
	vals := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
		vals[k] = n * 1024
	}
	if t := vals["MemTotal"]; t > 0 {
		p.FreePct = 100 * float64(vals["MemAvailable"]) / float64(t)
		p.Known = true
	}
	p.SwapTotal = vals["SwapTotal"]
	p.SwapUsed = vals["SwapTotal"] - vals["SwapFree"]

	// "some avg10=…" is the share of time at least one task stalled on
	// memory; "full avg10=…" the share when all non-idle tasks did.
	if b, err := os.ReadFile("/proc/pressure/memory"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fs := strings.Fields(line)
			if len(fs) < 2 {
				continue
			}
			avg, _ := strconv.ParseFloat(strings.TrimPrefix(fs[1], "avg10="), 64)
			switch {
			case fs[0] == "full" && avg >= 10:
				p.Level = max(p.Level, PressureCritical)
			case fs[0] == "some" && avg >= 20:
				p.Level = max(p.Level, PressureWarn)
			}
		}
	}
	return p, nil
}
