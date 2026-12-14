// Package plugin lets any agent harness report its sessions to ainspect.
//
// A plugin is an executable named ainspect-agent-<name>, found in
// $AINSPECT_PLUGIN_PATH, in $XDG_CONFIG_HOME/ainspect/agents (default
// ~/.config/ainspect/agents) or on $PATH. ainspect runs it with one
// argument and reads JSON from its stdout:
//
//	describe   static facts about the harness (once, at startup)
//	sessions   the harness's live sessions (polled every few seconds)
//	usage      token usage per session since a time (optional)
//	limits     the account's usage limits (optional)
//
// See docs/plugins.md for the protocol.
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// Protocol is the plugin protocol version this build speaks.
const Protocol = 1

// Prefix is the executable name prefix that marks a plugin.
const Prefix = "ainspect-agent-"

// Description is a plugin's answer to "describe".
type Description struct {
	Protocol int    `json:"protocol"`
	Name     string `json:"name"`    // short agent name, shown in the AGENT column
	Display  string `json:"display"` // optional long name, e.g. "My Agent"
	Color    string `json:"color"`   // optional, e.g. "#e5c07b"
	// SessionEnv lists environment variables the harness sets, to the
	// session ID, in every process it starts for a session.
	SessionEnv []string `json:"session_env"`
	// Hosts are processes that serve several sessions (servers, apps).
	Hosts []HostMatch `json:"hosts"`
	// Resume reopens an ended session in a terminal; "{id}" in any
	// argument is replaced by the session ID.
	Resume []string `json:"resume"`
	// Usage and Limits declare that the plugin answers "usage" and
	// "limits".
	Usage  bool `json:"usage"`
	Limits bool `json:"limits"`
}

// UsageEvent is one entry of "usage": a session's consumption at a time,
// possibly summed over a stretch (a minute, a turn).
type UsageEvent struct {
	Session       string    `json:"session"`
	Time          time.Time `json:"time"`
	Model         string    `json:"model"`
	Input         int64     `json:"input"` // excluding cached input
	CacheWrite    int64     `json:"cache_write"`
	CacheRead     int64     `json:"cache_read"`
	Output        int64     `json:"output"`
	Cost          float64   `json:"cost"`           // optional: the harness's own weight
	Context       int64     `json:"context"`        // optional: tokens in context at this request
	ContextWindow int64     `json:"context_window"` // optional: the model's limit
	Parent        string    `json:"parent"`         // optional: the session that spawned this one
	Steps         int64     `json:"steps"`          // optional: requests covered (one when zero)
	Kind          string    `json:"kind"`           // optional: run, edit, read, agents, wait or reply
	Repeats       int64     `json:"repeats"`        // optional: steps repeating a recent call
}

// Limit is one entry of "limits".
type Limit struct {
	Account  string    `json:"account"`
	Name     string    `json:"name"`
	Window   int64     `json:"window_seconds"` // 0 when the limit has no fixed window
	ResetsAt time.Time `json:"resets_at"`
	Model    string    `json:"model"`    // counts only models containing this
	External bool      `json:"external"` // consumed outside the plugin's sessions
	UsedPct  float64   `json:"used_pct"`
}

// HostMatch recognises a harness's shared process by executable.
type HostMatch struct {
	Exe          string `json:"exe"`           // executable base name
	PathContains string `json:"path_contains"` // or a substring of its path
	Kind         string `json:"kind"`          // "host" (default) or "app"
	Label        string `json:"label"`
}

// Session is one live session reported by "sessions".
type Session struct {
	ID         string      `json:"id"`
	PID        int         `json:"pid"` // the agent's own process, if it has one
	Title      string      `json:"title"`
	CWD        string      `json:"cwd"`
	Status     string      `json:"status"`
	Model      string      `json:"model"`
	Tokens     int64       `json:"tokens"`
	UpdatedAt  time.Time   `json:"updated_at"`
	ParentID   string      `json:"parent_id"` // for subagents that are sessions of their own
	Transcript *Transcript `json:"transcript"`
	Goto       *Goto       `json:"goto"`
	Subagents  []Subagent  `json:"subagents"`
	// Ended marks a session whose agent has exited while processes it
	// started still run.
	Ended bool `json:"ended"`
}

// Transcript points at a session's log.
type Transcript struct {
	Path   string `json:"path"`
	Format string `json:"format"` // "ainspect" (default), "claude" or "codex"
}

// Goto says how to bring a session to the front: {"url": …} or
// {"command": [...]}.
type Goto = harness.Goto

// Subagent is an agent a session spawned that runs inside it.
type Subagent struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	Description string      `json:"description"`
	Running     bool        `json:"running"`
	UpdatedAt   time.Time   `json:"updated_at"`
	Transcript  *Transcript `json:"transcript"`
}

// Plugin is one discovered plugin executable.
type Plugin struct {
	Path string
	Desc Description
	Err  error // from describe; a plugin with an error is not used

	mu       sync.Mutex
	sessions []Session
	fetched  time.Time
	sessErr  error
	running  bool
}

// Registry holds the usable plugins.
type Registry struct {
	All     []*Plugin // every discovered plugin, including broken ones
	Plugins []*Plugin // the ones that described themselves correctly
}

// Discover finds plugins and runs "describe" on each.
func Discover(ctx context.Context) *Registry {
	r := &Registry{}
	seen := map[string]bool{}
	for _, dir := range searchPath() {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if !strings.HasPrefix(name, Prefix) || seen[name] {
				continue
			}
			path := filepath.Join(dir, name)
			fi, err := os.Stat(path)
			if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
				continue
			}
			seen[name] = true
			p := &Plugin{Path: path}
			p.Err = p.describe(ctx)
			r.All = append(r.All, p)
			if p.Err == nil {
				r.Plugins = append(r.Plugins, p)
			}
		}
	}
	return r
}

// searchPath is $AINSPECT_PLUGIN_PATH, the config directory, then $PATH.
func searchPath() []string {
	var dirs []string
	if v := os.Getenv("AINSPECT_PLUGIN_PATH"); v != "" {
		dirs = append(dirs, filepath.SplitList(v)...)
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		home, _ := os.UserHomeDir()
		cfg = filepath.Join(home, ".config")
	}
	dirs = append(dirs, filepath.Join(cfg, "ainspect", "agents"))
	return append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
}

// Name is the plugin's agent name, or its executable's suffix.
func (p *Plugin) Name() string {
	if p.Desc.Name != "" {
		return p.Desc.Name
	}
	return strings.TrimPrefix(filepath.Base(p.Path), Prefix)
}

func (p *Plugin) describe(ctx context.Context) error {
	var d Description
	if err := p.run(ctx, "describe", 5*time.Second, &d); err != nil {
		return err
	}
	switch {
	case d.Protocol != Protocol:
		return fmt.Errorf("speaks protocol %d, ainspect speaks %d", d.Protocol, Protocol)
	case d.Name == "":
		return errors.New(`describe: "name" is required`)
	case strings.ContainsAny(d.Name, ": \t"):
		return fmt.Errorf("describe: name %q must not contain spaces or colons", d.Name)
	}
	p.Desc = d
	return nil
}

// Sessions returns the latest sessions and refreshes them in the
// background when older than maxAge, so a slow plugin never stalls a
// sample. The first call waits for the first answer (up to its timeout).
func (p *Plugin) Sessions(ctx context.Context, maxAge time.Duration) ([]Session, error) {
	p.mu.Lock()
	first := p.fetched.IsZero() && !p.running
	stale := time.Since(p.fetched) > maxAge && !p.running
	if stale {
		p.running = true
	}
	p.mu.Unlock()
	if stale {
		refresh := func() {
			var out struct {
				Sessions []Session `json:"sessions"`
			}
			err := p.run(context.WithoutCancel(ctx), "sessions", 3*time.Second, &out)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.running, p.fetched, p.sessErr = false, time.Now(), err
			if err == nil {
				p.sessions = out.Sessions
			}
		}
		if first {
			refresh()
		} else {
			go refresh()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions, p.sessErr
}

func (p *Plugin) run(ctx context.Context, arg string, timeout time.Duration, v any, extra ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Path, append([]string{arg}, extra...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), fmt.Sprintf("AINSPECT_PROTOCOL=%d", Protocol))
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%s %s: %v: %s", filepath.Base(p.Path), arg, err, msg)
		}
		return fmt.Errorf("%s %s: %v", filepath.Base(p.Path), arg, err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("%s %s: invalid JSON: %v", filepath.Base(p.Path), arg, err)
	}
	return nil
}

// EnvAgents maps each session environment variable to its plugin's agent.
func (r *Registry) EnvAgents() map[string]string {
	out := map[string]string{}
	for _, p := range r.Plugins {
		for _, k := range p.Desc.SessionEnv {
			out[k] = p.Name()
		}
	}
	return out
}

// Names lists the usable plugins' agent names, sorted.
func (r *Registry) Names() []string {
	var out []string
	for _, p := range r.Plugins {
		out = append(out, p.Name())
	}
	sort.Strings(out)
	return out
}

// Default discovers plugins once per process.
var Default = sync.OnceValue(func() *Registry { return Discover(context.Background()) })
