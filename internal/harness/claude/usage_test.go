package claude

import (
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestParseUsageReportsWholeSteps(t *testing.T) {
	line := func(id, block string) []byte {
		return []byte(`{"type":"assistant","timestamp":"2026-12-13T10:00:00Z","message":{"id":"` + id +
			`","model":"claude-opus-5-5","content":[` + block + `],` +
			`"usage":{"input_tokens":4,"cache_creation_input_tokens":100,"cache_read_input_tokens":2000,"output_tokens":50}}}`)
	}
	bash := func(cmd string) string {
		return `{"type":"tool_use","name":"Bash","input":{"command":"` + cmd + `"}}`
	}
	user := []byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result"}]}}`)
	var state string
	step := func(l []byte) *harness.UsageEvent {
		e, _ := parseUsage(l, &state)
		return e
	}
	// A message's lines repeat its usage; its tool call comes in a later
	// block. The step is reported, once, when the next message begins.
	if e := step(line("m1", `{"type":"thinking"}`)); e != nil {
		t.Fatalf("reported before the message was complete: %+v", e)
	}
	if e := step(line("m1", bash("cargo build"))); e != nil {
		t.Fatalf("repeated line reported: %+v", e)
	}
	if e := step(user); e != nil {
		t.Fatalf("a tool result closed the message: %+v", e)
	}
	if p := pendingUsage(state); p == nil || p.Kind != harness.StepRun || p.CacheRead != 2000 {
		t.Fatalf("pending step %+v", p)
	}
	e := step(line("m2", bash("sleep 30")))
	if e == nil || e.Input != 4 || e.CacheWrite != 100 || e.CacheRead != 2000 || e.Output != 50 || e.Context != 2104 ||
		e.Steps != 1 || e.Kind != harness.StepRun || e.Repeats != 0 {
		t.Fatalf("step %+v", e)
	}
	step(user)
	if e := step(line("m3", bash("cargo build"))); e == nil || e.Kind != harness.StepWait {
		t.Fatalf("sleep: %+v", e)
	}
	if e := step(line("m4", `{"type":"text","text":"done"}`)); e == nil || e.Repeats != 1 {
		t.Fatalf("repeat not seen: %+v", e)
	}
	if p := pendingUsage(state); p == nil || p.Kind != harness.StepReply {
		t.Fatalf("reply: %+v", p)
	}
	if got := pendingUsage(state); got == nil {
		t.Fatal("pendingUsage consumed the step")
	}

	// Parallel tool calls: their results come between the message's
	// blocks, and a block may even arrive after the next message began.
	state = ""
	steps := 0
	var read int64
	for _, l := range [][]byte{line("p1", bash("ls")), user, line("p1", bash("pwd")), user,
		line("p2", bash("ls")), line("p1", bash("date")), line("p3", `{"type":"text","text":"ok"}`)} {
		if e := step(l); e != nil {
			steps++
			read += e.CacheRead
		}
	}
	if steps != 2 || read != 4000 {
		t.Errorf("parallel calls: %d steps, %d read; want 2 steps (p1, p2), 4000", steps, read)
	}
	if got := subagentOf("/c/projects/p/abc/subagents/agent-1.jsonl"); got != "abc/agent-1" {
		t.Errorf("subagent session %q", got)
	}
	if got := parentOf("/c/projects/p/abc/subagents/agent-1.jsonl"); got != "abc" {
		t.Errorf("subagent parent %q", got)
	}
}

func TestParseLimits(t *testing.T) {
	at := time.Now()
	lims, err := parseLimits([]byte(`{
		"five_hour": {"utilization": 12.5, "resets_at": "2026-12-13T15:00:00Z"},
		"seven_day": {"utilization": 6, "resets_at": "2026-12-18T23:59:00Z"},
		"seven_day_opus": {"utilization": 3, "resets_at": "2026-12-18T23:59:00Z"},
		"seven_day_oauth_apps": {"utilization": 1, "resets_at": null},
		"seven_day_sonnet": null,
		"extra_usage": {"is_enabled": false, "utilization": null}
	}`), at)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]bool{}
	for _, l := range lims {
		byName[l.Name] = true
		switch l.Name {
		case "5h":
			if l.Window != 5*time.Hour || l.Points[0].UsedPct != 12.5 || l.External {
				t.Errorf("5h %+v", l)
			}
		case "weekly":
			if l.Window != 7*24*time.Hour || l.ResetsAt.IsZero() || l.Model != "" || l.External {
				t.Errorf("weekly %+v", l)
			}
		case "weekly opus":
			if l.Model != "opus" || l.External {
				t.Errorf("opus %+v", l)
			}
		case "weekly oauth apps":
			if !l.External {
				t.Errorf("other apps' limit should not be split by session: %+v", l)
			}
		}
	}
	if len(lims) != 4 || !byName["weekly"] || byName["extra usage"] {
		t.Errorf("limits %v", byName)
	}
	if _, err := parseLimits([]byte(`{}`), at); err == nil {
		t.Error("empty answer: want error")
	}
}

func TestDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if !defaultDir(home + "/.claude/") {
		t.Error("~/.claude/ not the default")
	}
	if defaultDir(home + "/work-claude") {
		t.Error("another directory taken for the default: its keychain sign-in may be another account's")
	}
}
