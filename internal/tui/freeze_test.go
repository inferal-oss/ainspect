package tui

import (
	"testing"

	"github.com/inferal-oss/ainspect/internal/monitor"
)

func keys(gs []*monitor.Group) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = g.Key
	}
	return out
}

func TestFrozenOrder(t *testing.T) {
	chat := func(k string, cpu float64) *monitor.Group {
		return &monitor.Group{Key: k, Kind: monitor.KindChat, CPUPct: cpu}
	}
	host := &monitor.Group{Key: "host", Kind: monitor.KindHost, CPUPct: 50}
	m := &model{opts: Options{Sort: "cpu", ShowHosts: true}}

	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 10), chat("b", 20), host}}
	m.refreshView()
	if got := keys(m.groups); got[0] != "b" || got[1] != "a" || got[2] != "host" {
		t.Fatalf("initial order %v", got)
	}

	m.frozen = true
	// a overtakes b and a new busy chat c appears: order must not jump, and
	// c must land with the chats, above the host.
	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 90), chat("b", 5), chat("c", 99), host}}
	m.refreshView()
	if got := keys(m.groups); got[0] != "b" || got[1] != "a" || got[2] != "c" || got[3] != "host" {
		t.Fatalf("frozen order %v", got)
	}

	// Choosing a sort column re-sorts once, then stays frozen.
	m.setSort("cpu")
	if got := keys(m.groups); got[0] != "c" || got[1] != "a" || got[2] != "b" {
		t.Fatalf("resorted order %v", got)
	}
	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 1), chat("b", 100), chat("c", 2), host}}
	m.refreshView()
	if got := keys(m.groups); got[0] != "c" || got[1] != "a" || got[2] != "b" {
		t.Fatalf("still frozen after resort %v", got)
	}
}
