package qwen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQwen(t *testing.T) {
	dir := t.TempDir()
	host, _ := os.Hostname()
	locks := filepath.Join(dir, "tmp", "session-writer-locks")
	write(t, filepath.Join(locks, "live.lock"), `{"session_id":"live","pid":77,"hostname":"`+host+`"}`)
	write(t, filepath.Join(locks, "crashed.lock"), `{"session_id":"crashed","pid":78,"hostname":"`+host+`"}`)
	write(t, filepath.Join(locks, "elsewhere.lock"), `{"session_id":"elsewhere","pid":77,"hostname":"another-machine"}`)
	chat := filepath.Join(dir, "projects", "-src-app", "chats", "live.jsonl")
	write(t, chat, strings.Join([]string{
		`{"uuid":"1","type":"user","timestamp":"2026-12-12T10:00:00Z","cwd":"/src/app","message":{"role":"user","parts":[{"text":"make the build faster"}]}}`,
		`{"uuid":"2","type":"assistant","timestamp":"2026-12-12T10:00:02Z","model":"qwen3-coder","usageMetadata":{"totalTokenCount":900},"message":{"role":"model","parts":[{"text":"thinking","thought":true},{"functionCall":{"id":"c1","name":"run_shell_command","args":{"command":"make -j8"}}}]}}`,
		`{"uuid":"3","type":"tool_result","timestamp":"2026-12-12T10:00:09Z","message":{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"run_shell_command","response":{"output":"done"}}}]},"toolCallResult":{"status":"success"}}`,
		`{"uuid":"4","type":"system","subtype":"custom_title","systemPayload":{"customTitle":"Faster build"}}`,
	}, "\n")+"\n")

	h := NewAt(dir)
	sessions := h.Sync(context.Background(), map[int]harness.Process{77: {PID: 77}})
	if len(sessions) != 1 || sessions[0].ID != "live" || sessions[0].RootPID != 77 {
		t.Fatalf("synced %+v", sessions)
	}
	s := h.Describe(context.Background(), []string{"live"})["live"]
	if s.Title != "Faster build" || s.CWD != "/src/app" || s.Model != "qwen3-coder" || s.Tokens != 900 || s.Transcript.Format != "qwen" {
		t.Fatalf("session %+v", s)
	}
	tr, err := transcript.Open("qwen", chat)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range tr.Entries() {
		kinds = append(kinds, e.Kind+":"+e.CallID)
	}
	if got := strings.Join(kinds, ","); got != "user:,reasoning:,tool:c1,result:c1" {
		t.Fatalf("transcript %s", got)
	}
}
