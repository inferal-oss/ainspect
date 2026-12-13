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

func TestSelectionFreezesOrder(t *testing.T) {
	chat := func(k string, cpu float64) *monitor.Group {
		return &monitor.Group{Key: k, Kind: monitor.KindChat, CPUPct: cpu}
	}
	m := &model{opts: Options{Sort: "cpu"}}

	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 10), chat("b", 20)}}
	m.refreshView()
	if m.frozen {
		t.Fatal("order frozen before any selection")
	}

	// Picking a chat locks the order: a overtaking b must not move the
	// selected row.
	m.move(1) // selects a, the lower-ranked chat
	if !m.frozen {
		t.Fatal("selection did not freeze the order")
	}
	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 90), chat("b", 5)}}
	m.refreshView()
	if got := keys(m.groups); got[0] != "b" || got[1] != "a" {
		t.Fatalf("frozen order %v", got)
	}
	if m.selKey != "a" {
		t.Fatalf("selection moved to %q", m.selKey)
	}

	// Unfreezing hands the order back to the sort, selected chat or not.
	m.frozen = false
	m.refreshView()
	if got := keys(m.groups); got[0] != "a" || got[1] != "b" {
		t.Fatalf("unfrozen order %v", got)
	}
	m.snap = &monitor.Snapshot{Groups: []*monitor.Group{chat("a", 5), chat("b", 90)}}
	m.refreshView()
	if got := keys(m.groups); got[0] != "b" || got[1] != "a" {
		t.Fatalf("live order %v", got)
	}
}
