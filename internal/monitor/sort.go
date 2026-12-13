package monitor

import (
	"fmt"
	"sort"
)

// Sort orders groups by key, largest first, keeping chats ahead of shared
// hosts and desktop apps so infrastructure never interleaves with chats.
// Ties fall back to the group key, making the order total: the snapshot
// feeds groups in map order, and tied chats would otherwise reshuffle on
// every sample, dragging a selected row around with them.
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
		if less(gs[i], gs[j]) {
			return true
		}
		if less(gs[j], gs[i]) {
			return false
		}
		return gs[i].Key < gs[j].Key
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
	case "recent":
		return func(a, b *Group) bool { return a.UpdatedAt.After(b.UpdatedAt) }, nil
	}
	return nil, fmt.Errorf("unknown sort key %q", by)
}
