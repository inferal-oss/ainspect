package monitor

import (
	"slices"
	"testing"
)

func TestSortDeterministic(t *testing.T) {
	chat := func(k string, cpu float64) *Group {
		return &Group{Key: k, Kind: KindChat, CPUPct: cpu}
	}
	keysOf := func(gs []*Group) []string {
		out := make([]string, len(gs))
		for i, g := range gs {
			out[i] = g.Key
		}
		return out
	}
	// Ties must fall in the same order however the input arrives: the
	// snapshot feeds groups in map order, and tied chats would otherwise
	// reshuffle on every sample.
	want := []string{"c", "a", "b"}
	for _, in := range [][]*Group{
		{chat("a", 0), chat("b", 0), chat("c", 5)},
		{chat("c", 5), chat("b", 0), chat("a", 0)},
		{chat("b", 0), chat("c", 5), chat("a", 0)},
	} {
		before := keysOf(in)
		if err := Sort(in, "cpu"); err != nil {
			t.Fatal(err)
		}
		if got := keysOf(in); !slices.Equal(got, want) {
			t.Errorf("ties from %v: got %v, want %v", before, got, want)
		}
	}
}
