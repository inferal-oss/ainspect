package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSyncAndDescribe(t *testing.T) {
	dir := t.TempDir()
	start := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	reg := func(pid int, id, name, source, entry, host string) {
		write(t, filepath.Join(dir, "sessions", fmt.Sprintf("%d.json", pid)), fmt.Sprintf(
			`{"pid":%d,"sessionId":%q,"cwd":"/src/app","startedAt":%d,"name":%q,"nameSource":%q,"entrypoint":%q,"hostSessionId":%q,"status":"busy"}`,
			pid, id, start.UnixMilli(), name, source, entry, host))
	}
	reg(100, "cli", "app-1f", "derived", "cli", "")
	reg(200, "desk", "My name", "user", "claude-desktop", "local_abc")
	reg(300, "stale", "x", "derived", "cli", "") // PID reused by a later process
	write(t, filepath.Join(dir, "projects", "-src-app", "cli.jsonl"),
		`{"type":"ai-title","aiTitle":"Generated title"}`+"\n"+`{"type":"custom-title","customTitle":"Renamed by user"}`+"\n")
	write(t, filepath.Join(dir, "projects", "-src-old", "gone.jsonl"),
		`{"type":"user","cwd":"/src/old"}`+"\n"+`{"type":"ai-title","aiTitle":"Left a server running"}`+"\n"+`{"type":"assistant","cwd":"/src/old/web"}`+"\n")
	write(t, filepath.Join(dir, "projects", "-src-app", "cli", "subagents", "agent-a1.meta.json"),
		`{"agentType":"general-purpose","description":"review","name":"reviewer","finished":false}`)

	h := New(dir)
	procs := map[int]harness.Process{
		100: {PID: 100, Start: start},
		200: {PID: 200, Start: start},
		300: {PID: 300, Start: start.Add(time.Hour)},
	}
	got := map[string]int{}
	for _, s := range h.Sync(context.Background(), procs) {
		got[s.ID] = s.RootPID
	}
	if len(got) != 2 || got["cli"] != 100 || got["desk"] != 200 {
		t.Fatalf("synced %v", got)
	}
	d := h.Describe(context.Background(), []string{"cli", "desk", "gone"})
	if s := d["cli"]; s.Title != "Renamed by user" || s.Transcript.Format != "claude" || len(s.Subagents) != 1 || !s.Subagents[0].Running {
		t.Fatalf("cli %+v", s)
	}
	if s := d["desk"]; s.Title != "My name" || !s.Desktop || s.Goto == nil || s.Goto.URL != "claude://code/continue?session=local_abc" {
		t.Fatalf("desktop %+v", s)
	}
	if s := d["gone"]; !s.Ended || s.Title != "Left a server running" || s.CWD != "/src/old/web" || s.UpdatedAt.IsZero() {
		t.Fatalf("env-only session %+v", s)
	}
	if got := h.ResumeCommand("gone"); fmt.Sprint(got) != "[claude --resume gone]" {
		t.Fatalf("resume %v", got)
	}
}
