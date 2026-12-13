package control

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ParseCPUList parses a CPU list like "0-3,6".
func ParseCPUList(s string) ([]int, error) {
	seen := map[int]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			return nil, fmt.Errorf("bad CPU %q", part)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil, fmt.Errorf("bad CPU range %q", part)
			}
		}
		for c := a; c <= b; c++ {
			seen[c] = true
		}
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("no CPUs in %q", s)
	}
	out := make([]int, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Ints(out)
	return out, nil
}

// FormatCPUList renders CPUs compactly, e.g. "0-3,6".
func FormatCPUList(cpus []int) string {
	var parts []string
	for i := 0; i < len(cpus); {
		j := i
		for j+1 < len(cpus) && cpus[j+1] == cpus[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, fmt.Sprintf("%d-%d", cpus[i], cpus[j]))
		} else {
			parts = append(parts, strconv.Itoa(cpus[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// withDescendants returns pids followed by their current descendants,
// minus ainspect and its ancestors.
func withDescendants(pids []int) []int {
	protected := ProtectedPIDs()
	set := map[int]bool{}
	for _, p := range pids {
		set[p] = true
	}
	var out []int
	for _, p := range append(append([]int{}, pids...), descendants(set)...) {
		if p > 1 && !protected[p] {
			out = append(out, p)
		}
	}
	return out
}
