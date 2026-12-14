// Package codex is the Codex harness: threads from Codex's state database,
// shared app-servers and the desktop app as hosts, child threads as
// subagents, and working-directory inference for tool runs whose thread ID
// is unreadable.
package codex

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// SubagentWindow is how long finished child threads stay listed.
const SubagentWindow = 15 * time.Minute

// Harness reads Codex's state under its home directory.
type Harness struct {
	dir   string
	store *agents.CodexStore
	usage *usage.Follower
}

// New reads Codex state under dir (usually agents.CodexDir()).
func New(dir string) *Harness {
	return &Harness{dir: dir, store: agents.NewCodexStore(dir), usage: newUsage(dir)}
}

func (h *Harness) Name() string         { return "codex" }
func (h *Harness) Color() string        { return "#7aa2f7" }
func (h *Harness) SessionEnv() []string { return []string{"CODEX_THREAD_ID"} }

// ResumeCommand reopens a thread in the Codex CLI.
func (h *Harness) ResumeCommand(id string) []string { return []string{"codex", "resume", id} }

func (h *Harness) Host(p harness.Process) *harness.Host {
	base := filepath.Base(p.Exe)
	switch {
	case base == "codex" || strings.HasPrefix(base, "codex-"):
		return &harness.Host{Kind: harness.KindHost, Label: "codex " + mode(p.Args), Goto: &harness.Goto{URL: "codex://"}}
	case strings.Contains(p.Exe, "/ChatGPT.app/"), strings.Contains(p.Exe, "/Codex.app/"):
		return &harness.Host{Kind: harness.KindApp, Label: bundleName(p.Exe, "ChatGPT.app"), Goto: &harness.Goto{URL: "codex://"}}
	}
	return nil
}

// Sync reports nothing: Codex threads have no process of their own; they
// are found through CODEX_THREAD_ID in the processes they run.
func (h *Harness) Sync(context.Context, map[int]harness.Process) []harness.Session { return nil }

// Describe reads thread metadata and child threads from the database.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	threads := h.store.Threads(ids)
	children, parents := h.store.CodexFamily(ids, SubagentWindow)
	out := map[string]harness.Session{}
	for _, id := range ids {
		s := harness.Session{ID: id, ParentID: parents[id], DesktopName: "Codex Desktop",
			Goto: &harness.Goto{URL: "codex://threads/" + url.PathEscape(id)}}
		if t := threads[id]; t != nil {
			s.Title, s.CWD, s.Model, s.Tokens, s.UpdatedAt = t.Title, t.CWD, t.Model, t.Tokens, t.UpdatedAt
			s.Transcript = harness.Transcript{Path: t.Rollout, Format: "codex"}
		}
		for _, c := range children[id] {
			// Running is refined by the monitor: a child with processes is live.
			s.Subagents = append(s.Subagents, harness.Subagent{ID: c.ID, Name: c.Name, Type: c.Type,
				Description: c.Description, Running: time.Since(c.UpdatedAt) < time.Minute, UpdatedAt: c.UpdatedAt,
				Transcript: c.Transcript})
		}
		out[id] = s
	}
	return out
}

// RecentSessions lists threads active within the window, for working
// directory inference.
func (h *Harness) RecentSessions(_ context.Context, within time.Duration) []harness.RecentSession {
	var out []harness.RecentSession
	for _, t := range h.store.ActiveThreads(within) {
		out = append(out, harness.RecentSession{ID: t.ID, CWD: t.CWD, CreatedAt: t.CreatedAt})
	}
	return out
}

// mode extracts the subcommand ("app-server", "exec", …) from argv,
// skipping "-c key=value" style options.
func mode(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "-c" || a == "--config" || a == "--enable" || a == "--disable" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return "tui"
}

func bundleName(exe, fallback string) string {
	if i := strings.Index(exe, ".app/"); i >= 0 {
		return filepath.Base(exe[:i+len(".app")])
	}
	return fallback
}
