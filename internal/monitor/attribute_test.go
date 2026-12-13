package monitor

import (
	"os"
	"testing"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/proc"
)

func TestAttributeThroughHiddenEnvironments(t *testing.T) {
	uid := os.Getuid()
	infos := map[int]*proc.Info{}
	details := map[int]*proc.Details{}
	add := func(pid, ppid int, exe string, hidden bool, env map[string]string) {
		infos[pid] = &proc.Info{PID: pid, PPID: ppid, UID: uid, Name: exe}
		details[pid] = &proc.Details{Exe: exe, Args: []string{exe}, Env: env, EnvHidden: hidden}
	}
	visible := map[string]string{} // readable env without chat variables
	// Codex: app-server → /bin/zsh (hidden) → cargo (thread T) + sleep (hidden).
	add(10, 1, "/opt/homebrew/bin/codex", false, visible)
	add(11, 10, "/bin/zsh", true, nil)
	add(12, 11, "/opt/homebrew/bin/cargo", false, map[string]string{"CODEX_THREAD_ID": "T"})
	add(13, 11, "/bin/sleep", true, nil)
	// A command shared by two threads' children stays with the host.
	add(40, 10, "/bin/zsh", true, nil)
	add(41, 40, "/opt/homebrew/bin/node", false, map[string]string{"CODEX_THREAD_ID": "T1"})
	add(42, 40, "/opt/homebrew/bin/node", false, map[string]string{"CODEX_THREAD_ID": "T2"})
	// Claude in a terminal: ghostty → login (hidden) → fish (visible, no var) → claude.
	add(20, 1, "/Applications/Ghostty.app/Contents/MacOS/ghostty", false, visible)
	add(21, 20, "/usr/bin/login", true, nil)
	add(22, 21, "/opt/homebrew/bin/fish", false, visible)
	add(23, 22, "/opt/homebrew/bin/claude", false, map[string]string{})
	add(24, 23, "/bin/zsh", true, nil)
	add(25, 24, "/opt/homebrew/bin/cargo", false, map[string]string{"CLAUDE_CODE_SESSION_ID": "S"})
	// A detached Claude workload: orphaned hidden shell, visible child.
	add(30, 1, "/bin/zsh", true, nil)
	add(31, 30, "/opt/homebrew/bin/cargo", false, map[string]string{"CLAUDE_CODE_SESSION_ID": "S"})

	s := &Sampler{uid: uid}
	claude := map[int]*agents.ClaudeSession{23: {PID: 23, SessionID: "S"}}
	owners := s.attribute(infos, claude, func(in *proc.Info) *proc.Details { return details[in.PID] })
	key := func(pid int) string {
		if o := owners[pid]; o != nil {
			return o.key
		}
		return ""
	}
	want := map[int]string{
		10: "host:10", 11: "codex:T", 12: "codex:T", 13: "codex:T",
		40: "host:10", 41: "codex:T1", 42: "codex:T2",
		20: "", 21: "", 22: "", 23: "claude:S", 24: "claude:S", 25: "claude:S",
		30: "claude:S", 31: "claude:S",
	}
	for pid, w := range want {
		if got := key(pid); got != w {
			t.Errorf("pid %d (%s): owner %q, want %q", pid, infos[pid].Name, got, w)
		}
	}
}
