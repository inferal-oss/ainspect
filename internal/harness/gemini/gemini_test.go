package gemini

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestGemini(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "projects.json"), []byte(`{"projects":{"/src/app":"app-1a2b","/src":"src-9z"}}`), 0o644)
	chats := filepath.Join(dir, "tmp", "app-1a2b", "chats")
	os.MkdirAll(chats, 0o755)
	start := time.Now().Add(-time.Minute)
	file := filepath.Join(chats, "session-2026-12-12T10-00-abcd1234.jsonl")
	os.WriteFile(file, []byte(`{"sessionId":"abcd1234-full","projectHash":"x","startTime":"2026-12-12T10:00:00Z"}
{"id":"m1","timestamp":"2026-12-12T10:00:01Z","type":"user","content":[{"text":"why is CI red?"}]}
{"id":"m2","timestamp":"2026-12-12T10:00:03Z","type":"gemini","content":"Looking.","model":"gemini-2.5-pro"}
{"$set":{"summary":"CI is red"}}
`), 0o644)
	old := filepath.Join(chats, "session-2026-12-01T10-00-old00000.jsonl")
	os.WriteFile(old, []byte(`{"sessionId":"old"}`+"\n"), 0o644)
	os.Chtimes(old, start.Add(-time.Hour), start.Add(-time.Hour))

	h := NewAt(dir)
	h.cwdOf = func(int) (string, error) { return "/src/app/pkg", nil } // deepest project wins
	procs := map[int]harness.Process{5: {PID: 5, Start: start, Exe: "/opt/homebrew/bin/node", Args: []string{"node", "/opt/homebrew/bin/gemini"}}}
	sessions := h.Sync(context.Background(), procs)
	if len(sessions) != 1 || sessions[0].ID != "abcd1234-full" || sessions[0].RootPID != 5 {
		t.Fatalf("synced %+v", sessions)
	}
	s := h.Describe(context.Background(), []string{"abcd1234-full"})["abcd1234-full"]
	if s.Title != "CI is red" || s.Model != "gemini-2.5-pro" || s.CWD != "/src/app" {
		t.Fatalf("session %+v", s)
	}
}
