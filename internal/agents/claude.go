package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// ClaudeSession is one entry of Claude Code's live session registry
// ($CLAUDE_CONFIG_DIR/sessions/<pid>.json), written by every running
// interactive Claude Code process, including those hosted by Claude Desktop.
type ClaudeSession struct {
	PID           int    `json:"pid"`
	SessionID     string `json:"sessionId"`
	CWD           string `json:"cwd"`
	StartedAtMS   int64  `json:"startedAt"`
	Version       string `json:"version"`
	Kind          string `json:"kind"`
	Entrypoint    string `json:"entrypoint"`
	HostSessionID string `json:"hostSessionId"`
	Name          string `json:"name"`
	NameSource    string `json:"nameSource"` // "user" when the user named it
	Status        string `json:"status"`
	UpdatedAtMS   int64  `json:"updatedAt"`
}

func (s *ClaudeSession) UpdatedAt() time.Time { return time.UnixMilli(s.UpdatedAtMS) }

// IsDesktop reports whether the session is hosted by the Claude desktop app.
func (s *ClaudeSession) IsDesktop() bool { return s.Entrypoint == "claude-desktop" }

// ClaudeDir returns Claude Code's configuration directory.
func ClaudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// LoadClaudeSessions reads the session registry, keyed by PID.
func LoadClaudeSessions(dir string) map[int]*ClaudeSession {
	paths, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	out := make(map[int]*ClaudeSession, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s ClaudeSession
		if json.Unmarshal(b, &s) != nil || s.PID == 0 || s.SessionID == "" {
			continue
		}
		out[s.PID] = &s
	}
	return out
}
