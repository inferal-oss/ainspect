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
	fresh := &Group{UpdatedAt: now.Add(-30 * time.Second)}
	stale := &Group{UpdatedAt: now.Add(-10 * time.Minute)}
	// A tool run in flight is working, whatever the session file says.
	if got := chatState(fresh, now, true, transcript.ScanState{Last: transcript.Assistant}); got != "working" {
		t.Errorf("tool run: %q, want working", got)
	}
	// A turn in progress: the agent is generating a reply.
	for _, last := range []string{transcript.User, transcript.Result, transcript.Reasoning} {
		if got := chatState(stale, now, false, transcript.ScanState{Last: last}); got != "working" {
			t.Errorf("last %q: %q, want working", last, got)
		}
	}
	// Assistant prose with nothing open: the turn is finished and the
	// harness waits for input — even moments after the last write.
	if got := chatState(fresh, now, false, transcript.ScanState{Last: transcript.Assistant}); got != "waiting" {
		t.Errorf("turn finished: %q, want waiting", got)
	}
	// The harness's turn events outrank the last entry: mid-turn
	// commentary reads working, a turn end reads waiting.
	if got := chatState(stale, now, false, transcript.ScanState{Turn: "start", Last: transcript.Assistant}); got != "working" {
		t.Errorf("turn start: %q, want working", got)
	}
	if got := chatState(fresh, now, false, transcript.ScanState{Turn: "end", Last: transcript.User}); got != "waiting" {
		t.Errorf("turn end: %q, want waiting", got)
	}
	// No transcript to read: the session file's age is the evidence.
	if got := chatState(fresh, now, false, transcript.ScanState{}); got != "working" {
		t.Errorf("no transcript, fresh: %q, want working", got)
	}
	if got := chatState(stale, now, false, transcript.ScanState{}); got != "waiting" {
		t.Errorf("no transcript, stale: %q, want waiting", got)
	}
	// A chat the guardian stopped is paused, whatever else is true.
	if got := chatState(&Group{Stopped: 1}, now, true, transcript.ScanState{Last: transcript.User}); got != "paused" {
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

func piAssistant(text string, ts time.Time) string {
	return `{"type":"message","timestamp":"` + ts.Format(time.RFC3339Nano) +
		`","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
}

func piUser(text string, ts time.Time) string {
	return `{"type":"message","timestamp":"` + ts.Format(time.RFC3339Nano) +
		`","message":{"role":"user","content":"` + text + `"}}` + "\n"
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
	if run, _ := s.toolRun(g, now); !run {
		t.Error("recent open call: want tool run")
	}

	// A finished turn: prose last, nothing open — not a run.
	write(piAssistant("done", now.Add(-time.Hour)),
		piCall("c1", now.Add(-time.Hour)), piResult("c1"),
		piAssistant("done", now.Add(-30*time.Minute)))
	run, st := s.toolRun(g, now)
	if run || st.Last != transcript.Assistant {
		t.Errorf("finished turn: run=%v last=%q", run, st.Last)
	}

	// A user message last: a turn in progress, even with no open call.
	write(piUser("go", now.Add(-time.Hour)), piAssistant("done", now.Add(-50*time.Minute)),
		piUser("go again", now.Add(-time.Minute)))
	run, st = s.toolRun(g, now)
	if run || st.Last != transcript.User {
		t.Errorf("user last: run=%v last=%q", run, st.Last)
	}

	// An old open call with no process behind it was interrupted, not run.
	write(piCall("c2", now.Add(-time.Hour)))
	if run, _ := s.toolRun(g, now); run {
		t.Error("abandoned call: want no tool run")
	}

	// The same old call with a process of the chat's own behind it is a
	// long build, still running.
	g.Procs = []*Proc{{PID: 10}, {PID: 11}}
	if run, _ := s.toolRun(g, now); !run {
		t.Error("old call with process: want tool run")
	}

	// And with a running subagent behind it: its writes go to its own file.
	g.Procs = nil
	g.Subagents = []Subagent{{Subagent: harness.Subagent{Running: true, UpdatedAt: now.Add(-10 * time.Second)}}}
	if run, _ := s.toolRun(g, now); !run {
		t.Error("old call with subagent: want tool run")
	}

	// A process with no open call behind it is a server, not a run.
	g.Subagents = nil
	write(piCall("c3", now.Add(-2*time.Hour)), piResult("c3"))
	g.Procs = []*Proc{{PID: 10}, {PID: 11}}
	if run, _ := s.toolRun(g, now); run {
		t.Error("server process: want no tool run")
	}

	// No transcript at all: the process table and subagents are the evidence.
	if run, _ := s.toolRun(&Group{RootPID: 10, Procs: []*Proc{{PID: 10}, {PID: 11}}}, now); !run {
		t.Error("no transcript with process: want tool run")
	}
	if run, _ := s.toolRun(&Group{RootPID: 10, Procs: []*Proc{{PID: 10}}}, now); run {
		t.Error("no transcript without process: want no tool run")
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
