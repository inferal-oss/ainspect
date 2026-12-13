// Package gemini is the harness for Gemini CLI
// (github.com/google-gemini/gemini-cli).
//
// Gemini CLI records sessions as JSONL under
// ~/.gemini/tmp/<project>/chats/session-<time>-<id8>.jsonl, where
// ~/.gemini/projects.json maps project roots to <project>. It sets no
// session variable in the commands it runs, so a running gemini process is
// matched to its session by working directory: the newest session file of
// its project written since the process started. Transcripts are not read
// yet: tool results arrive as later $patch records.
package gemini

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
	"github.com/inferal-oss/ainspect/internal/proc"
)

// Harness reads Gemini CLI's state under ~/.gemini.
type Harness struct {
	dir   string
	cwdOf func(pid int) (string, error)

	mu    sync.Mutex
	files map[string]string // session ID → file
	roots map[string]string // session ID → project root (from projects.json)
}

// New reads ~/.gemini.
func New() *Harness {
	home, _ := os.UserHomeDir()
	return NewAt(filepath.Join(home, ".gemini"))
}

// NewAt reads the given directory (for tests).
func NewAt(dir string) *Harness {
	return &Harness{dir: dir, cwdOf: proc.CWD, files: map[string]string{}, roots: map[string]string{}}
}

func (h *Harness) Name() string         { return "gemini" }
func (h *Harness) Color() string        { return "#4285f4" }
func (h *Harness) SessionEnv() []string { return nil }

func isGemini(p harness.Process) bool {
	if filepath.Base(p.Exe) == "gemini" {
		return true
	}
	for _, a := range p.Args[min(1, len(p.Args)):min(3, len(p.Args))] {
		if filepath.Base(a) == "gemini" || strings.Contains(a, "@google/gemini-cli") || strings.Contains(a, "gemini-cli/") {
			return true
		}
	}
	return false
}

func (h *Harness) Host(p harness.Process) *harness.Host {
	if isGemini(p) {
		return &harness.Host{Kind: harness.KindHost, Label: "gemini"}
	}
	return nil
}

// projects reads ~/.gemini/projects.json: project root → directory name.
func (h *Harness) projects() map[string]string {
	b, err := os.ReadFile(filepath.Join(h.dir, "projects.json"))
	if err != nil {
		return nil
	}
	var reg struct {
		Projects map[string]string `json:"projects"`
	}
	_ = json.Unmarshal(b, &reg)
	return reg.Projects
}

// project finds the registered project containing cwd (the longest root).
func project(projects map[string]string, cwd string) (root, slug string) {
	for r, s := range projects {
		if (cwd == r || strings.HasPrefix(cwd, strings.TrimSuffix(r, "/")+"/")) && len(r) > len(root) {
			root, slug = r, s
		}
	}
	return root, slug
}

// Sync matches running gemini processes to sessions by project.
func (h *Harness) Sync(_ context.Context, procs map[int]harness.Process) []harness.Session {
	var projects map[string]string
	bySlug := map[string][]harness.Process{}
	roots := map[string]string{}
	for _, p := range procs {
		if !isGemini(p) {
			continue
		}
		if projects == nil {
			projects = h.projects() // only read when gemini is running
		}
		cwd, err := h.cwdOf(p.PID)
		if err != nil {
			continue
		}
		root, slug := project(projects, cwd)
		if slug == "" {
			continue
		}
		bySlug[slug] = append(bySlug[slug], p)
		roots[slug] = root
	}
	var out []harness.Session
	for slug, ps := range bySlug {
		if len(ps) != 1 {
			continue // several gemini processes in one project: ambiguous
		}
		file := newestSince(filepath.Join(h.dir, "tmp", slug, "chats"), ps[0].Start)
		if file == "" {
			continue
		}
		id := header(file).SessionID
		if id == "" {
			continue
		}
		h.mu.Lock()
		h.files[id], h.roots[id] = file, roots[slug]
		h.mu.Unlock()
		out = append(out, harness.Session{ID: id, RootPID: ps[0].PID})
	}
	return out
}

func newestSince(dir string, t time.Time) string {
	paths, _ := filepath.Glob(filepath.Join(dir, "session-*.jsonl"))
	var best time.Time
	file := ""
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || fi.ModTime().Before(t) || !fi.ModTime().After(best) {
			continue
		}
		best, file = fi.ModTime(), p
	}
	return file
}

type meta struct {
	SessionID string `json:"sessionId"`
	Summary   string `json:"summary"`
}

func header(file string) meta {
	var m meta
	f, err := os.Open(file)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	if sc.Scan() {
		_ = json.Unmarshal(sc.Bytes(), &m)
	}
	return m
}

// Describe reads the session's title (its summary, which later $set
// records may update, else the first prompt) and model.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	for _, id := range ids {
		h.mu.Lock()
		file, root := h.files[id], h.roots[id]
		h.mu.Unlock()
		if file == "" {
			continue
		}
		fi, err := os.Stat(file)
		if err != nil {
			continue
		}
		s := harness.Session{ID: id, CWD: root, UpdatedAt: fi.ModTime()}
		s.Title, s.Model = scan(file)
		out[id] = s
	}
	return out
}

func scan(file string) (title, model string) {
	f, err := os.Open(file)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var summary, first string
	for sc.Scan() {
		var r struct {
			Summary string          `json:"summary"`
			Set     *meta           `json:"$set"`
			Type    string          `json:"type"`
			Model   string          `json:"model"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		switch {
		case r.Set != nil && r.Set.Summary != "":
			summary = r.Set.Summary
		case r.Summary != "":
			summary = r.Summary
		}
		if r.Model != "" {
			model = r.Model
		}
		if r.Type == "user" && first == "" {
			first = contentText(r.Content)
		}
	}
	if summary != "" {
		return summary, model
	}
	return first, model
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var parts []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(raw, &parts)
		var texts []string
		for _, p := range parts {
			texts = append(texts, p.Text)
		}
		s = strings.Join(texts, " ")
	}
	return strings.Join(strings.Fields(s), " ")
}
