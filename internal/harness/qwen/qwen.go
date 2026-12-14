// Package qwen is the harness for Qwen Code (github.com/QwenLM/qwen-code).
//
// Qwen Code holds a writer lock per live session at
// <runtime>/tmp/session-writer-locks/<id>.lock with the owning pid, sets
// QWEN_CODE_SESSION_ID in the processes it starts, and records sessions as
// JSONL under <runtime>/projects/<sanitized cwd>/chats/<id>.jsonl.
package qwen

import (
	"bufio"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// Harness reads Qwen Code's runtime directory.
type Harness struct {
	dir string

	mu    sync.Mutex
	meta  map[string]*meta // by file
	usage *usage.Follower
}

type meta struct {
	size                     int64
	cwd, title, first, model string
	tokens                   int64
}

// New locates the runtime directory: QWEN_RUNTIME_DIR, else QWEN_HOME,
// else ~/.qwen.
func New() *Harness {
	dir := os.Getenv("QWEN_RUNTIME_DIR")
	if dir == "" {
		dir = os.Getenv("QWEN_HOME")
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".qwen")
	}
	return NewAt(dir)
}

// NewAt reads the runtime directory dir (for tests).
func NewAt(dir string) *Harness {
	return &Harness{dir: dir, meta: map[string]*meta{}, usage: newUsage(dir)}
}

func (h *Harness) Name() string         { return "qwen" }
func (h *Harness) Color() string        { return "#7e57c2" }
func (h *Harness) SessionEnv() []string { return []string{"QWEN_CODE_SESSION_ID"} }

func (h *Harness) Host(p harness.Process) *harness.Host {
	if filepath.Base(p.Exe) == "qwen" {
		return &harness.Host{Kind: harness.KindHost, Label: "qwen"}
	}
	for _, a := range p.Args[min(1, len(p.Args)):min(3, len(p.Args))] {
		if strings.Contains(a, "qwen-code") || filepath.Base(a) == "qwen" {
			return &harness.Host{Kind: harness.KindHost, Label: "qwen"}
		}
	}
	return nil
}

// Sync reads the session writer locks: each names its session and the
// process that owns it.
func (h *Harness) Sync(_ context.Context, procs map[int]harness.Process) []harness.Session {
	paths, _ := filepath.Glob(filepath.Join(h.dir, "tmp", "session-writer-locks", "*.lock"))
	host, _ := os.Hostname()
	var out []harness.Session
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var lock struct {
			SessionID string `json:"session_id"`
			PID       int    `json:"pid"`
			Hostname  string `json:"hostname"`
		}
		if json.Unmarshal(b, &lock) != nil || lock.SessionID == "" {
			continue
		}
		if lock.Hostname != "" && host != "" && lock.Hostname != host {
			continue // a lock on a shared filesystem, held elsewhere
		}
		if _, alive := procs[lock.PID]; !alive {
			continue // left behind by a crashed session
		}
		out = append(out, harness.Session{ID: lock.SessionID, RootPID: lock.PID})
	}
	return out
}

// Describe reads each session's JSONL: custom title, model, cwd, tokens.
func (h *Harness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	for _, id := range ids {
		files, _ := filepath.Glob(filepath.Join(h.dir, "projects", "*", "chats", url.PathEscape(id)+".jsonl"))
		if len(files) == 0 {
			continue
		}
		fi, err := os.Stat(files[0])
		if err != nil {
			continue
		}
		m := h.scan(files[0], fi.Size())
		s := harness.Session{ID: id, CWD: m.cwd, Model: m.model, Tokens: m.tokens, UpdatedAt: fi.ModTime(),
			Title: m.title, Transcript: harness.Transcript{Path: files[0], Format: "qwen"}}
		if s.Title == "" {
			s.Title = m.first
		}
		out[id] = s
	}
	return out
}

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
	for sc.Scan() {
		var r struct {
			Type          string `json:"type"`
			Subtype       string `json:"subtype"`
			CWD           string `json:"cwd"`
			Model         string `json:"model"`
			UsageMetadata *struct {
				TotalTokenCount int64 `json:"totalTokenCount"`
			} `json:"usageMetadata"`
			Message *struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"message"`
			SystemPayload struct {
				CustomTitle string `json:"customTitle"`
				ModelID     string `json:"modelId"`
			} `json:"systemPayload"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if m.cwd == "" {
			m.cwd = r.CWD
		}
		if r.Model != "" {
			m.model = r.Model
		}
		if r.UsageMetadata != nil {
			m.tokens += r.UsageMetadata.TotalTokenCount
		}
		switch {
		case r.Type == "system" && r.Subtype == "custom_title":
			m.title = r.SystemPayload.CustomTitle
		case r.Type == "system" && r.Subtype == "session_model" && r.SystemPayload.ModelID != "":
			m.model = r.SystemPayload.ModelID
		case r.Type == "user" && r.Subtype == "" && m.first == "" && r.Message != nil:
			for _, p := range r.Message.Parts {
				if t := strings.Join(strings.Fields(p.Text), " "); t != "" {
					m.first = t
					break
				}
			}
		}
	}
	h.meta[file] = m
	return m
}
