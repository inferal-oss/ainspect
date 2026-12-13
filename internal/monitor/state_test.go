package monitor

import (
	"testing"
	"time"
)

func TestChatState(t *testing.T) {
	now := time.Now()
	if got := chatState(&Group{UpdatedAt: now.Add(-30 * time.Second)}, now); got != "working" {
		t.Errorf("fresh session: %q, want working", got)
	}
	if got := chatState(&Group{UpdatedAt: now.Add(-10 * time.Minute)}, now); got != "waiting" {
		t.Errorf("stale session: %q, want waiting", got)
	}
	// A tool run in flight keeps a long-running chat working even with a
	// stale session file: builds write nothing until they finish.
	running := &Group{RootPID: 10, UpdatedAt: now.Add(-time.Hour),
		Procs: []*Proc{{PID: 10}, {PID: 11}}}
	if got := chatState(running, now); got != "working" {
		t.Errorf("tool run in flight: %q, want working", got)
	}
	// No session-file metadata: no evidence of idleness, so not waiting.
	if got := chatState(&Group{}, now); got != "working" {
		t.Errorf("no metadata: %q, want working", got)
	}
	// A chat the guardian stopped is paused, whatever else is true.
	stopped := &Group{Stopped: 1, UpdatedAt: now.Add(-30 * time.Second),
		Procs: []*Proc{{PID: 10}, {PID: 11}}}
	if got := chatState(stopped, now); got != "paused" {
		t.Errorf("stopped: %q, want paused", got)
	}
}
