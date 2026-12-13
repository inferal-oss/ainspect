package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writePlugin(t *testing.T, dir, name, script string) {
	t.Helper()
	path := filepath.Join(dir, Prefix+name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverDescribeSessions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AINSPECT_PLUGIN_PATH", dir)
	t.Setenv("PATH", "/usr/bin:/bin") // keep the user's own plugins out
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writePlugin(t, dir, "demo", `case "$1" in
describe) echo '{"protocol":1,"name":"demo","color":"#ff8800","session_env":["DEMO_SESSION_ID"],"hosts":[{"exe":"demo-server","label":"demo server"}],"resume":["demo","--resume={id}"]}' ;;
sessions) echo '{"sessions":[{"id":"s1","pid":4242,"title":"Fix the build","cwd":"/tmp","status":"busy","model":"m1","tokens":12,
  "updated_at":"2026-12-12T10:00:00Z","transcript":{"path":"/tmp/s1.jsonl"},"goto":{"url":"demo://s1"},
  "subagents":[{"id":"a","name":"tester","type":"test","running":true}]}]}' ;;
*) echo "unknown $1" >&2; exit 2 ;;
esac`)
	writePlugin(t, dir, "old", `echo '{"protocol":99,"name":"old"}'`)
	writePlugin(t, dir, "fake", `echo '{"protocol":1,"name":"bad name"}'`)
	if err := os.WriteFile(filepath.Join(dir, Prefix+"notexec"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := Discover(context.Background())
	if len(r.All) != 3 || len(r.Plugins) != 1 {
		t.Fatalf("found %d (%d usable), want 3 (1 usable)", len(r.All), len(r.Plugins))
	}
	for _, p := range r.All {
		switch p.Name() {
		case "old":
			if p.Err == nil || !strings.Contains(p.Err.Error(), "protocol 99") {
				t.Errorf("old plugin error: %v", p.Err)
			}
		case "fake":
			if p.Err == nil || !strings.Contains(p.Err.Error(), "spaces") {
				t.Errorf("plugin with a bad name: %v", p.Err)
			}
		}
	}
	p := r.Plugins[0]
	if p.Name() != "demo" || p.Desc.Hosts[0].Exe != "demo-server" || r.EnvAgents()["DEMO_SESSION_ID"] != "demo" {
		t.Fatalf("description %+v", p.Desc)
	}
	sessions, err := p.Sessions(context.Background(), time.Second)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %v, %v", sessions, err)
	}
	s := sessions[0]
	if s.PID != 4242 || s.Title != "Fix the build" || s.Goto.URL != "demo://s1" || s.Transcript.Path != "/tmp/s1.jsonl" ||
		len(s.Subagents) != 1 || !s.Subagents[0].Running || s.UpdatedAt.IsZero() {
		t.Fatalf("session %+v", s)
	}
	if got := (&Harness{p: p}).ResumeCommand("s1"); strings.Join(got, " ") != "demo --resume=s1" {
		t.Fatalf("resume %v", got)
	}
}
