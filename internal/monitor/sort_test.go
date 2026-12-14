package monitor

import (
	"testing"
	"time"
)

func TestSortByState(t *testing.T) {
	chat := func(k, status string) *Group {
		return &Group{Key: k, Kind: KindChat, Status: status}
	}
	// What needs the user leads; an unknown status sits at the back.
	gs := []*Group{chat("x", ""), chat("e", "ended"), chat("i", "idle"),
		chat("p", "paused"), chat("k", "working"), chat("b", "busy"), chat("w", "waiting")}
	if err := Sort(gs, "state"); err != nil {
		t.Fatal(err)
	}
	want := []string{"w", "k", "b", "p", "i", "e", "x"}
	got := make([]string, len(gs))
	for i, g := range gs {
		got[i] = g.Key
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("state order %v, want %v", got, want)
		}
	}

	// Within a state, the most recently active leads.
	now := time.Now()
	gs2 := []*Group{
		{Key: "stale", Kind: KindChat, Status: "waiting", UpdatedAt: now.Add(-time.Hour)},
		{Key: "fresh", Kind: KindChat, Status: "waiting", UpdatedAt: now},
	}
	if err := Sort(gs2, "state"); err != nil {
		t.Fatal(err)
	}
	if gs2[0].Key != "fresh" {
		t.Fatalf("within-state order: %s before %s", gs2[1].Key, gs2[0].Key)
	}
}
