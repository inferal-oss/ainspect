// Package omp is the harness for OMP (oh-my-pi), the Pi harness with
// baked-in extensions from github.com/can1357/oh-my-pi (npm
// @oh-my-pi/pi-coding-agent, binary omp).
//
// OMP keeps one JSONL file per session under
// ~/.omp/agent/sessions/--<cwd>--/<timestamp>_<id>.jsonl — the same
// layout pi uses — and sets PI_SESSION_ID (and PI_SESSION_FILE, plus
// OMPCODE=1) in every command it runs. There is no lock or pid file, so a
// running omp process is matched to its session by working directory: the
// newest session file for that directory written since the process started.
package omp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/pi"
	"github.com/inferal-oss/ainspect/internal/proc"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// Harness reads omp's session files.
type Harness struct {
	sessions string // the sessions directory
	flat     bool   // sessions directory has no per-cwd subdirectories
	cwdOf    func(pid int) (string, error)

	mu    sync.Mutex
	files map[string]string // session ID → file, from the last lookup
	meta  map[string]*meta  // by file
	usage *usage.Follower
}

type meta struct {
	size      int64
	header    header
	name      string // from the latest session_info entry
	firstUser string
	model     string
	tokens    int64
}

type header struct {
	ID        string    `json:"id"`
	CWD       string    `json:"cwd"`
	Timestamp time.Time `json:"timestamp"`
}

// New locates omp's sessions the way omp does: PI_CODING_AGENT_SESSION_DIR,
// else PI_CODING_AGENT_DIR/sessions, else ~/.omp/agent/sessions.
func New() *Harness {
	h := &Harness{files: map[string]string{}, meta: map[string]*meta{}, cwdOf: proc.CWD}
	switch {
	case os.Getenv("PI_CODING_AGENT_SESSION_DIR") != "":
		h.sessions, h.flat = os.Getenv("PI_CODING_AGENT_SESSION_DIR"), true
	case os.Getenv("PI_CODING_AGENT_DIR") != "":
		h.sessions = filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "sessions")
	default:
		home, _ := os.UserHomeDir()
		h.sessions = filepath.Join(home, ".omp", "agent", "sessions")
	}
	h.usage = pi.NewUsage("omp", h.sessions)
	return h
}

// NewAt reads sessions under dir (for tests).
func NewAt(dir string) *Harness {
	return &Harness{sessions: dir, files: map[string]string{}, meta: map[string]*meta{}, cwdOf: proc.CWD,
		usage: pi.NewUsage("omp", dir)}
}

func (h *Harness) Name() string         { return "omp" }
func (h *Harness) Color() string        { return "#56b6c2" }
func (h *Harness) SessionEnv() []string { return []string{"PI_SESSION_ID"} }

// isOmp recognises an omp process: the compiled binary, or a runtime
// running the oh-my-pi package's CLI (its package path, or the .bin/omp
// shim npm installs).
func isOmp(p harness.Process) bool {
	if filepath.Base(p.Exe) == "omp" {
		return true
	}
	for _, a := range p.Args[min(1, len(p.Args)):min(3, len(p.Args))] {
		if strings.Contains(a, "oh-my-pi") || filepath.Base(a) == "omp" {
			return true
		}
	}
	return false
}

// Host treats an omp process as a host, like pi's: its session is matched
// in Sync; an unmatched one (a brand-new session with no file yet) still
// shows as a host.
func (h *Harness) Host(p harness.Process) *harness.Host {
	if isOmp(p) {
		return &harness.Host{Kind: harness.KindHost, Label: "omp"}
	}
	return nil
}

// cwdDir is the per-directory sessions folder name; omp keeps pi's.
func cwdDir(cwd string) string {
	r := strings.NewReplacer("/", "-", `\`, "-", ":", "-")
	return "--" + r.Replace(strings.TrimLeft(cwd, `/\`)) + "--"
}

// Sync matches running omp processes to their sessions by working directory.
func (h *Harness) Sync(_ context.Context, procs map[int]harness.Process) []harness.Session {
	byCWD := map[string][]harness.Process{}
	for _, p := range procs {
		if !isOmp(p) {
			continue
		}
		cwd, err := h.cwdOf(p.PID)
		if err != nil {
			continue
		}
		byCWD[cwd] = append(byCWD[cwd], p)
	}
	var out []harness.Session
	for cwd, ps := range byCWD {
		if len(ps) != 1 {
			continue // several omp processes in one directory: ambiguous
		}
		p := ps[0]
		dir := h.sessions
		if !h.flat {
			dir = filepath.Join(h.sessions, cwdDir(cwd))
		}
		file, id := newestSince(dir, p.Start)
		if id == "" {
			continue
		}
		h.mu.Lock()
		h.files[id] = file
		h.mu.Unlock()
		out = append(out, harness.Session{ID: id, RootPID: p.PID})
	}
	return out
}

// newestSince returns the most recently written session file in dir that
// was modified after t, and its session ID.
func newestSince(dir string, t time.Time) (file, id string) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	var best time.Time
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || fi.ModTime().Before(t) || !fi.ModTime().After(best) {
			continue
		}
		best, file = fi.ModTime(), p
	}
	if file == "" {
		return "", ""
	}
	base := strings.TrimSuffix(filepath.Base(file), ".jsonl")
	if i := strings.LastIndexByte(base, '_'); i >= 0 {
		return file, base[i+1:]
	}
	return file, base
}

// Describe reads each session's file: name, first message, model, tokens.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	for _, id := range ids {
		file := h.find(id)
		if file == "" {
			continue
		}
		fi, err := os.Stat(file)
		if err != nil {
			continue
		}
		m := h.scan(file, fi.Size())
		s := harness.Session{ID: id, CWD: m.header.CWD, Model: m.model, Tokens: m.tokens, UpdatedAt: fi.ModTime(),
			Title: m.name, Transcript: harness.Transcript{Path: file, Format: "pi"}}
		if s.Title == "" {
			s.Title = m.firstUser
		}
		out[id] = s
	}
	return out
}

func (h *Harness) find(id string) string {
	h.mu.Lock()
	file := h.files[id]
	h.mu.Unlock()
	if file != "" {
		return file
	}
	for _, pattern := range []string{"*_" + id + ".jsonl", filepath.Join("*", "*_"+id+".jsonl")} {
		if m, _ := filepath.Glob(filepath.Join(h.sessions, pattern)); len(m) > 0 {
			h.mu.Lock()
			h.files[id] = m[0]
			h.mu.Unlock()
			return m[0]
		}
	}
	return ""
}

// scan reads a session file for its metadata, again only when it grew.
func (h *Harness) scan(file string, size int64) *meta {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.meta[file]; m != nil && m.size == size {
		return m
	}
	m := &meta{size: size}
	f, err := os.Open(file)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	first := true
	for sc.Scan() {
		line := sc.Bytes()
		if first {
			first = false
			_ = json.Unmarshal(line, &m.header)
			continue
		}
		var e struct {
			Type    string      `json:"type"`
			Name    *string     `json:"name"`
			Usage   *tokenUsage `json:"usage"`
			Message *struct {
				Role     string          `json:"role"`
				Content  json.RawMessage `json:"content"`
				Provider string          `json:"provider"`
				Model    string          `json:"model"`
				Usage    *tokenUsage     `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Type {
		case "session_info":
			if e.Name != nil {
				m.name = *e.Name // the latest wins; empty clears it
			}
		case "usage":
			if e.Usage != nil {
				m.tokens += e.Usage.TotalTokens
			}
		case "message":
			msg := e.Message
			if msg == nil {
				continue
			}
			switch msg.Role {
			case "user":
				if m.firstUser == "" {
					m.firstUser = oneLine(textOf(msg.Content))
				}
			case "assistant":
				if msg.Model != "" {
					m.model = msg.Model
				}
				if msg.Usage != nil {
					m.tokens += msg.Usage.TotalTokens
				}
			}
		}
	}
	h.meta[file] = m
	return m
}

type tokenUsage struct {
	TotalTokens int64 `json:"totalTokens"`
}

// textOf extracts text from a string or a list of content blocks.
func textOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}
