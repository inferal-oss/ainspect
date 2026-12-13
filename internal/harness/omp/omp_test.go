package omp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

const session = `{"type":"session","version":3,"id":"0193aaaa-bbbb","timestamp":"2026-12-12T10:00:00.000Z","cwd":"/home/u/src/app"}
{"type":"message","id":"a1","parentId":null,"timestamp":"2026-12-12T10:00:01.000Z","message":{"role":"user","content":"Fix the flaky upload test please","timestamp":1}}
{"type":"message","id":"a2","parentId":"a1","timestamp":"2026-12-12T10:00:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"run it"},{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"go test ./upload"}}],"provider":"anthropic","model":"claude-sonnet-4-5","usage":{"totalTokens":1200},"stopReason":"toolUse","timestamp":2}}
{"type":"message","id":"a3","parentId":"a2","timestamp":"2026-12-12T10:00:09.000Z","message":{"role":"toolResult","toolCallId":"call_1","toolName":"bash","content":[{"type":"text","text":"FAIL upload"}],"isError":true,"timestamp":3}}
{"type":"usage","id":"a4","parentId":"a3","timestamp":"2026-12-12T10:00:10.000Z","kind":"cache_warm","usage":{"totalTokens":300}}
{"type":"session_info","id":"a5","parentId":"a4","timestamp":"2026-12-12T10:00:11.000Z","name":"Flaky upload test"}
{"type":"message","id":"a6","parentId":"a5","timestamp":"2026-12-12T10:00:12.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Found it."}],"model":"claude-opus-4","usage":{"totalTokens":500},"timestamp":4}}
`

func TestDescribeAndTranscript(t *testing.T) {
	dir := t.TempDir()
	cwd := filepath.Join(dir, cwdDir("/home/u/src/app"))
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(cwd, "2026-12-12T10-00-00-000Z_0193aaaa-bbbb.jsonl")
	if err := os.WriteFile(file, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewAt(dir)
	s := h.Describe(context.Background(), []string{"0193aaaa-bbbb"})["0193aaaa-bbbb"]
	if s.Title != "Flaky upload test" || s.CWD != "/home/u/src/app" || s.Model != "claude-opus-4" || s.Tokens != 2000 ||
		s.Transcript.Path != file || s.Transcript.Format != "pi" {
		t.Fatalf("session %+v", s)
	}

	tr, err := transcript.Open("pi", file)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range tr.Entries() {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); got != "user,reasoning,tool,result,assistant" {
		t.Fatalf("entries %s", got)
	}
	if res := tr.Entries()[3]; !res.Error || res.CallID != "call_1" || tr.Entries()[2].CallID != "call_1" {
		t.Fatalf("tool pairing %+v", tr.Entries())
	}
}

func TestSyncMatchesProcessesByDirectory(t *testing.T) {
	dir := t.TempDir()
	h := NewAt(dir)
	cwds := map[int]string{10: "/src/a", 20: "/src/b", 30: "/src/b", 40: "/src/c"}
	h.cwdOf = func(pid int) (string, error) { return cwds[pid], nil }
	start := time.Now().Add(-time.Minute)
	write := func(cwd, name string, mod time.Time) {
		d := filepath.Join(dir, cwdDir(cwd))
		os.MkdirAll(d, 0o755)
		p := filepath.Join(d, name)
		os.WriteFile(p, []byte(`{"type":"session","id":"x"}`+"\n"), 0o644)
		os.Chtimes(p, mod, mod)
	}
	write("/src/a", "t1_old.jsonl", start.Add(-time.Hour)) // before the process started
	write("/src/a", "t2_current.jsonl", start.Add(30*time.Second))
	write("/src/b", "t3_shared.jsonl", start.Add(30*time.Second))
	write("/src/c", "t4_stale.jsonl", start.Add(-time.Hour))

	procs := map[int]harness.Process{
		10: {PID: 10, Start: start, Exe: "/usr/local/bin/omp"},
		20: {PID: 20, Start: start, Exe: "/usr/bin/bun", Args: []string{"bun", "/home/u/.bun/install/cache/@oh-my-pi/pi-coding-agent@19.6.0/dist/bundle/cli.js"}},
		30: {PID: 30, Start: start, Exe: "/usr/local/bin/omp"},
		40: {PID: 40, Start: start, Exe: "/usr/local/bin/omp"},
		50: {PID: 50, Start: start, Exe: "/bin/zsh"},
	}
	got := map[string]int{}
	for _, s := range h.Sync(context.Background(), procs) {
		got[s.ID] = s.RootPID
	}
	// a: the session written since omp started; b: two omp processes share
	// the directory, so neither is matched; c: nothing written since start.
	if len(got) != 1 || got["current"] != 10 {
		t.Fatalf("matched %v", got)
	}
	if h.Host(procs[10]) == nil || h.Host(procs[20]) == nil || h.Host(procs[50]) != nil {
		t.Fatal("omp process recognition")
	}
}

func TestOmpProcessRecognition(t *testing.T) {
	h := &Harness{}
	yes := []harness.Process{
		{Exe: "/usr/local/bin/omp"},
		{Exe: "/usr/bin/bun", Args: []string{"bun", "/home/u/.npm-global/bin/omp"}},
		{Exe: "/usr/bin/bun", Args: []string{"bun", "/home/u/node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js"}},
		{Exe: "/usr/bin/node", Args: []string{"node", "/opt/oh-my-pi/dist/cli.js"}},
	}
	for _, p := range yes {
		if h.Host(p) == nil {
			t.Errorf("omp process not recognised: %+v", p)
		}
	}
	no := []harness.Process{
		{Exe: "/usr/local/bin/pi"},
		{Exe: "/usr/bin/bun", Args: []string{"bun", "/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"}},
		{Exe: "/usr/bin/bun", Args: []string{"bun", "omp-trainer.js"}},
		{Exe: "/bin/zsh"},
	}
	for _, p := range no {
		if h.Host(p) != nil {
			t.Errorf("non-omp process recognised as omp: %+v", p)
		}
	}
}
