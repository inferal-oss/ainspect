package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

func TestChatState(t *testing.T) {
	now := time.Now()
	if got := chatState(&Group{UpdatedAt: now.Add(-30 * time.Second)}, now, false); got != "working" {
		t.Errorf("fresh session: %q, want working", got)
	}
	// A tool run in flight keeps a long-running chat working even with a
	// stale session file: builds write nothing until they finish.
	if got := chatState(&Group{UpdatedAt: now.Add(-time.Hour)}, now, true); got != "working" {
		t.Errorf("tool run in flight: %q, want working", got)
	}
	if got := chatState(&Group{UpdatedAt: now.Add(-10 * time.Minute)}, now, false); got != "waiting" {
		t.Errorf("stale session: %q, want waiting", got)
	}
	// No session-file metadata: no evidence of idleness, so not waiting.
	if got := chatState(&Group{}, now, false); got != "working" {
		t.Errorf("no metadata: %q, want working", got)
	}
	// A chat the guardian stopped is paused, whatever else is true.
	if got := chatState(&Group{Stopped: 1, UpdatedAt: now.Add(-30 * time.Second)}, now, true); got != "paused" {
		t.Errorf("stopped: %q, want paused", got)
	}
}

func piCall(id string, ts time.Time) string {
	return `{"type":"message","timestamp":"` + ts.Format(time.RFC3339Nano) +
		`","message":{"role":"assistant","content":[{"type":"toolCall","id":"` + id +
		`","name":"bash","arguments":{}}]}}` + "\n"
}

func piResult(id string) string {
	return `{"type":"message","timestamp":"` + time.Now().Format(time.RFC3339Nano) +
		`","message":{"role":"toolResult","toolCallId":"` + id + `","toolName":"bash","content":"ok"}}` + "\n"
}

func TestToolRun(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(lines ...string) {
		t.Helper()
		os.Remove(path) // a new inode: the scanner starts over
		if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Sampler{}
	g := &Group{Transcript: path, TranscriptFormat: "pi", RootPID: 10}

	// A call made moments ago and not yet answered is in flight.
	write(piCall("c1", now.Add(-10*time.Second)))
	if !s.toolRun(g, now) {
		t.Error("recent open call: want tool run")
	}

	// Its answer closes it.
	write(piCall("c1", now.Add(-10*time.Second)), piResult("c1"))
	if s.toolRun(g, now) {
		t.Error("answered call: want no tool run")
	}

	// An old open call with no process behind it was interrupted, not run:
	// the agent moved on.
	write(piCall("c2", now.Add(-time.Hour)))
	if s.toolRun(g, now) {
		t.Error("abandoned call: want no tool run")
	}

	// The same old call with a process of the chat's own behind it is a
	// long build, still running.
	g.Procs = []*Proc{{PID: 10}, {PID: 11}}
	if !s.toolRun(g, now) {
		t.Error("old call with process: want tool run")
	}

	// A process with no open call behind it is a server, not a run: the
	// call that launched it already got its answer.
	write(piCall("c3", now.Add(-2*time.Hour)), piResult("c3"))
	if s.toolRun(g, now) {
		t.Error("server process: want no tool run")
	}

	// No transcript at all: the process table is the best evidence.
	if !s.toolRun(&Group{RootPID: 10, Procs: []*Proc{{PID: 10}, {PID: 11}}}, now) {
		t.Error("no transcript with process: want tool run")
	}
	if s.toolRun(&Group{RootPID: 10, Procs: []*Proc{{PID: 10}}}, now) {
		t.Error("no transcript without process: want no tool run")
	}

	// A running subagent is the chat's work in flight even with no open
	// call and no process of its own: its writes go to its own file.
	running := &Group{RootPID: 10, Subagents: []Subagent{{Subagent: harness.Subagent{Running: true, UpdatedAt: now.Add(-10 * time.Second)}}}}
	if !s.toolRun(running, now) {
		t.Error("running subagent: want tool run")
	}
	stale := &Group{RootPID: 10, Subagents: []Subagent{{Subagent: harness.Subagent{Running: true, UpdatedAt: now.Add(-time.Hour)}}}}
	if s.toolRun(stale, now) {
		t.Error("stale subagent: want no tool run")
	}
}

func TestPruneScanners(t *testing.T) {
	// A scanner for a live or lingering chat survives; one whose session
	// is gone for good does not.
	s := &Sampler{scanners: map[string]*transcript.Scanner{"/live": nil, "/gone": nil, "/lingering": nil}}
	live := map[string]*Group{"k": {Transcript: "/live"}}
	lingering := []*Group{{Transcript: "/lingering"}}
	s.pruneScanners(live, lingering)
	if len(s.scanners) != 2 {
		t.Errorf("scanners after prune: %d, want 2", len(s.scanners))
	}
	if _, ok := s.scanners["/gone"]; ok {
		t.Error("scanner for a gone session kept")
	}
}
