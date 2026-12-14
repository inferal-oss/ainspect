package monitor

import (
	"fmt"
	"sort"
)

// Sort orders groups by key, largest first, keeping chats ahead of shared
// hosts and desktop apps so infrastructure never interleaves with chats.
func Sort(gs []*Group, by string) error {
	less, err := SortFunc(by)
	if err != nil {
		return err
	}
	sort.SliceStable(gs, func(i, j int) bool {
		ci, cj := gs[i].Kind == KindChat, gs[j].Kind == KindChat
		if ci != cj {
			return ci
		}
		return less(gs[i], gs[j])
	})
	return nil
}

// Paused reports whether every process in the group is suspended.
func (g *Group) Paused() bool { return len(g.Procs) > 0 && g.Stopped == len(g.Procs) }

// SortFunc returns a "less" function ordering groups by the named key,
// largest first.
func SortFunc(by string) (func(a, b *Group) bool, error) {
	switch by {
	case "cpu", "":
		return func(a, b *Group) bool { return a.CPUPct > b.CPUPct }, nil
	case "mem":
		return func(a, b *Group) bool { return a.Mem > b.Mem }, nil
	case "disk":
		return func(a, b *Group) bool {
			return a.DiskReadRate+a.DiskWriteRate > b.DiskReadRate+b.DiskWriteRate
		}, nil
	case "net":
		return func(a, b *Group) bool { return a.NetInRate+a.NetOutRate > b.NetInRate+b.NetOutRate }, nil
	case "procs":
		return func(a, b *Group) bool { return len(a.Procs) > len(b.Procs) }, nil
	case "limit":
		return func(a, b *Group) bool {
			if a.LimitRate != b.LimitRate {
				return a.LimitRate > b.LimitRate
			}
			return a.LimitUsed > b.LimitUsed
		}, nil
	case "context":
		return func(a, b *Group) bool { return a.Context > b.Context }, nil
	case "recent":
		return func(a, b *Group) bool { return a.UpdatedAt.After(b.UpdatedAt) }, nil
	case "state":
		return func(a, b *Group) bool {
			if ra, rb := stateRank(a.Status), stateRank(b.Status); ra != rb {
				return ra < rb
			}
			// Within a state, the most recently active leads.
			return a.UpdatedAt.After(b.UpdatedAt)
		}, nil
	}
	return nil, fmt.Errorf("unknown sort key %q", by)
}

// stateRank orders chats by what needs the user: waiting first, then work
// in flight, then what can wait, ended last. An unknown status sits at the
// back so a harness inventing one does not jump the queue.
func stateRank(status string) int {
	switch status {
	case "waiting":
		return 0
	case "working", "busy":
		return 1
	case "paused":
		return 2
	case "idle":
		return 3
	case "orphaned":
		return 4
	case "ended":
		return 5
	}
	return 6
}
