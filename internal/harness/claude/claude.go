// Package claude is the Claude Code harness: sessions from Claude's live
// session registry (CLI and Claude Desktop), titles from transcripts,
// subagents from <session>/subagents.
package claude

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/transcript"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// Harness reads Claude Code's state under its configuration directory.
type Harness struct {
	dir string

	mu       sync.Mutex
	sessions map[string]*agents.ClaudeSession // live, by session ID
	last     map[int]known                    // last good registry entry per live process
	titles   map[string]*title
	subs     map[string]subCache

	usage  *usage.Follower
	limits *limits
}

type known struct {
	start time.Time
	cs    *agents.ClaudeSession
}

type title struct {
	path    string
	size    int64
	title   string
	checked time.Time
	// cwd is the last working directory recorded, read at cwdSize.
	cwd     string
	cwdSize int64
}

type subCache struct {
	at   time.Time
	list []agents.Subagent
}

// New reads Claude Code state under dir (usually agents.ClaudeDir()).
func New(dir string) *Harness {
	return &Harness{dir: dir, last: map[int]known{}, titles: map[string]*title{}, subs: map[string]subCache{},
		usage: newUsage(dir), limits: &limits{dir: dir}}
}

func (h *Harness) Name() string         { return "claude" }
func (h *Harness) Color() string        { return "#D97757" }
func (h *Harness) SessionEnv() []string { return []string{"CLAUDE_CODE_SESSION_ID"} }

func (h *Harness) Host(p harness.Process) *harness.Host {
	switch {
	case filepath.Base(p.Exe) == "claude":
		// A claude process not in the registry (e.g. one-off `claude -p`).
		return &harness.Host{Kind: harness.KindHost, Label: "claude (unregistered)"}
	case strings.Contains(p.Exe, "/Claude.app/"):
		return &harness.Host{Kind: harness.KindApp, Label: bundleName(p.Exe, "Claude.app"), Goto: &harness.Goto{URL: "claude://"}}
	}
	return nil
}

// Sync reads the session registry. Entries are validated against the
// process table (a crashed session's file must not claim a process that
// reused its PID) and the last good entry is kept while its process lives
// (Claude rewrites the file on every status change, so a read can race).
func (h *Harness) Sync(_ context.Context, procs map[int]harness.Process) []harness.Session {
	byPID := agents.LoadClaudeSessions(h.dir)
	for pid, cs := range byPID {
		p, ok := procs[pid]
		if !ok || (cs.StartedAtMS > 0 && p.Start.UnixMilli() > cs.StartedAtMS+5000) {
			delete(byPID, pid)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for pid, k := range h.last {
		p, ok := procs[pid]
		switch {
		case !ok || !p.Start.Equal(k.start):
			delete(h.last, pid)
		case byPID[pid] == nil:
			byPID[pid] = k.cs
		}
	}
	h.sessions = map[string]*agents.ClaudeSession{}
	var out []harness.Session
	for pid, cs := range byPID {
		h.last[pid] = known{start: procs[pid].Start, cs: cs}
		h.sessions[cs.SessionID] = cs
		out = append(out, harness.Session{ID: cs.SessionID, RootPID: pid})
	}
	return out
}

// Describe fills in sessions from the registry and their transcripts.
// Sessions known only from a process's environment, whose claude process
// is gone, are reported as ended.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]harness.Session{}
	for _, id := range ids {
		cs := h.sessions[id]
		if cs == nil {
			out[id] = h.ended(id)
			continue
		}
		s := harness.Session{
			ID: id, RootPID: cs.PID, Title: cs.Name, CWD: cs.CWD, Status: cs.Status,
			UpdatedAt: cs.UpdatedAt(), Transcript: h.transcript(id),
		}
		if cs.NameSource != "user" {
			// The registry name is only derived from the directory; the
			// transcript has the user's rename or the generated title.
			if t := h.title(id); t != "" {
				s.Title = t
			}
		}
		if cs.IsDesktop() {
			s.Desktop, s.DesktopName = true, "Claude Desktop"
			if cs.HostSessionID != "" {
				s.Goto = &harness.Goto{URL: "claude://code/continue?session=" + url.QueryEscape(cs.HostSessionID)}
			}
		}
		s.Subagents = h.subagents(id, s.Transcript.Path)
		out[id] = s
	}
	return out
}

// ended describes a session whose claude process has exited, from its
// transcript: its title, last directory and last activity.
func (h *Harness) ended(id string) harness.Session {
	s := harness.Session{ID: id, Ended: true, Transcript: h.transcript(id)}
	s.Title = h.title(id)
	if p := s.Transcript.Path; p != "" {
		if fi, err := os.Stat(p); err == nil {
			s.UpdatedAt = fi.ModTime()
		}
		t := h.titles[id]
		if t.cwd == "" || t.cwdSize != t.size {
			t.cwd, t.cwdSize = transcript.ClaudeCWD(p), t.size
		}
		s.CWD = t.cwd
	}
	return s
}

// ResumeCommand reopens a session in Claude Code.
func (h *Harness) ResumeCommand(id string) []string { return []string{"claude", "--resume", id} }

func (h *Harness) transcript(id string) harness.Transcript {
	t := h.titles[id]
	if t == nil {
		t = &title{path: transcript.ClaudePath(h.dir, id)}
		h.titles[id] = t
	}
	return harness.Transcript{Path: t.path, Format: "claude"}
}

// title returns the user's latest rename, else the generated title. The
// transcript is re-read only when it has grown, at most every 10 seconds.
func (h *Harness) title(id string) string {
	t := h.titles[id]
	if t == nil || t.path == "" || time.Since(t.checked) < 10*time.Second {
		if t == nil {
			return ""
		}
		return t.title
	}
	t.checked = time.Now()
	fi, err := os.Stat(t.path)
	if err != nil || fi.Size() == t.size {
		return t.title
	}
	t.size = fi.Size()
	custom, ai := transcript.ClaudeTitles(t.path)
	switch {
	case custom != "":
		t.title = custom
	case ai != "":
		t.title = ai
	}
	return t.title
}

func (h *Harness) subagents(id, transcriptPath string) []harness.Subagent {
	c, ok := h.subs[id]
	if !ok || time.Since(c.at) > 5*time.Second {
		c = subCache{at: time.Now(), list: agents.ClaudeSubagents(transcriptPath)}
		h.subs[id] = c
	}
	out := make([]harness.Subagent, 0, len(c.list))
	for _, sa := range c.list {
		out = append(out, harness.Subagent{ID: sa.ID, Name: sa.Name, Type: sa.Type, Description: sa.Description,
			Running: !sa.Finished, UpdatedAt: sa.UpdatedAt, Transcript: sa.Transcript})
	}
	return out
}

// bundleName returns the outermost ".app" bundle in exe.
func bundleName(exe, fallback string) string {
	if i := strings.Index(exe, ".app/"); i >= 0 {
		return filepath.Base(exe[:i+len(".app")])
	}
	return fallback
}
