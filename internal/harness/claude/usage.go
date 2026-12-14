package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// usageVersion invalidates the usage cache when parseUsage changes.
const usageVersion = 3

// newUsage follows the transcripts, subagents' included (each its own
// session, spawned by the one it belongs to): every assistant message
// records its token usage, model and tool calls.
func newUsage(dir string) *usage.Follower {
	projects := filepath.Join(dir, "projects")
	return usage.NewFollower("claude", usageVersion,
		usage.Source{Patterns: []string{filepath.Join(projects, "*", "*.jsonl")}, Session: sessionOf, Parse: parseUsage},
		usage.Source{Patterns: []string{filepath.Join(projects, "*", "*", "subagents", "*.jsonl")},
			Session: subagentOf, Parent: parentOf, Parse: parseUsage})
}

// Usage reports token usage per session.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// sessionOf is a transcript's session: its file name.
func sessionOf(path string) string { return strings.TrimSuffix(filepath.Base(path), ".jsonl") }

// subagentOf names a subagent's transcript (<session>/subagents/agent-*.jsonl)
// within its session, and parentOf is that session.
func subagentOf(path string) string { return parentOf(path) + "/" + sessionOf(path) }
func parentOf(path string) string   { return filepath.Base(filepath.Dir(filepath.Dir(path))) }

type usageLine struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		Usage *struct {
			Input  int64 `json:"input_tokens"`
			Write  int64 `json:"cache_creation_input_tokens"`
			Read   int64 `json:"cache_read_input_tokens"`
			Output int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// usageState holds the message being written (Claude Code writes a
// message once per content block, each line repeating its usage, with
// tool calls in later blocks) and recent calls' signatures.
type usageState struct {
	Pending *pending `json:"pending,omitempty"`
	Recent  []string `json:"recent,omitempty"`
}

type pending struct {
	ID    string             `json:"id"`
	Event harness.UsageEvent `json:"event"`
	Kinds []string           `json:"kinds,omitempty"`
	Sigs  []string           `json:"sigs,omitempty"`
}

// parseUsage collects an assistant message's usage and tool calls across
// its lines and reports it as one step once the next entry begins.
func parseUsage(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	assistant := bytes.Contains(line, []byte(`"usage"`)) && bytes.Contains(line, []byte(`"assistant"`))
	if !assistant && (*state == "" || !strings.HasPrefix(*state, `{"pending"`)) {
		return nil, nil // nothing to add and nothing to finish
	}
	var st usageState
	_ = json.Unmarshal([]byte(*state), &st)
	defer func() {
		b, _ := json.Marshal(st)
		*state = string(b)
	}()
	var l usageLine
	if assistant && (json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil || l.Message.ID == "") {
		assistant = false
	}
	var done *harness.UsageEvent
	if st.Pending != nil && (!assistant || l.Message.ID != st.Pending.ID) {
		done = finish(&st)
	}
	if !assistant {
		return done, nil
	}
	if st.Pending == nil {
		u := l.Message.Usage
		st.Pending = &pending{ID: l.Message.ID, Event: harness.UsageEvent{Time: l.Timestamp, Model: l.Message.Model,
			Input: u.Input, CacheWrite: u.Write, CacheRead: u.Read, Output: u.Output,
			Context: u.Input + u.Write + u.Read, Steps: 1}}
	}
	for _, c := range l.Message.Content {
		if c.Type == "tool_use" {
			st.Pending.Kinds = append(st.Pending.Kinds, usage.CallKind(c.Name, string(c.Input)))
			st.Pending.Sigs = append(st.Pending.Sigs, usage.Signature(c.Name, string(c.Input)))
		}
	}
	return done, nil
}

// finish reports the pending message as a step.
func finish(st *usageState) *harness.UsageEvent {
	p := st.Pending
	st.Pending = nil
	e := p.Event
	if e.Input+e.CacheWrite+e.CacheRead+e.Output == 0 {
		return nil
	}
	e.Kind = usage.StepKind(p.Kinds)
	var rep bool
	rep, st.Recent = usage.Repeated(st.Recent, p.Sigs)
	if rep {
		e.Repeats = 1
	}
	return &e
}
