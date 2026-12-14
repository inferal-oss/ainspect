package tui

import (
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/monitor"
)

func TestWaitingTransitions(t *testing.T) {
	gs := []*monitor.Group{
		{Key: "a", Status: "waiting"},
		{Key: "b", Status: "working"},
		{Key: "c", Status: "waiting"},
	}
	// First sighting is not a transition: opening ainspect over
	// already-idle sessions must not page the user.
	if got := waitingTransitions(nil, gs); len(got) != 0 {
		t.Errorf("first sighting: %d transitions, want 0", len(got))
	}
	prev := statesOf(gs)
	// a goes back to work; b goes quiet; c stays quiet; d arrives
	// already waiting (not a transition either).
	gs2 := []*monitor.Group{
		{Key: "a", Status: "working"},
		{Key: "b", Status: "waiting"},
		{Key: "c", Status: "waiting"},
		{Key: "d", Status: "waiting"},
	}
	got := waitingTransitions(prev, gs2)
	if len(got) != 1 || got[0].Key != "b" {
		t.Errorf("transitions: %v, want [b]", got)
	}
	if _, ok := statesOf([]*monitor.Group{{Key: "x"}})["x"]; ok {
		t.Error("statesOf kept an empty status")
	}
}

func TestWaitingText(t *testing.T) {
	g := &monitor.Group{Agent: "pi", CWD: "/home/u/Projects/valet"}
	if got := waitingText(g); got != "pi · valet is waiting for input" {
		t.Errorf("waitingText = %q", got)
	}
	if got := waitingText(&monitor.Group{Agent: "omp"}); got != "omp is waiting for input" {
		t.Errorf("waitingText without cwd = %q", got)
	}
}

func TestCooldown(t *testing.T) {
	m := &model{}
	now := time.Now()
	if !m.cooledDown("a", now) {
		t.Error("first notification suppressed")
	}
	if m.cooledDown("a", now.Add(time.Minute)) {
		t.Error("second notification not cooled down")
	}
	if !m.cooledDown("a", now.Add(notifyCooldown+time.Second)) {
		t.Error("cooldown never lifted")
	}
	if !m.cooledDown("b", now) {
		t.Error("another chat suppressed by this one's cooldown")
	}
}
