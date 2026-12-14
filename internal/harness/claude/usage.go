package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// usageVersion invalidates the usage cache when parseUsage changes.
const usageVersion = 4

// newUsage follows the transcripts, subagents' included (each its own
// session, spawned by the one it belongs to): every assistant message
// records its token usage, model and tool calls.
func newUsage(dir string) *usage.Follower {
	projects := filepath.Join(dir, "projects")
	name := "claude"
	if !defaultDir(dir) { // another configuration directory keeps its own cache
		name = fmt.Sprintf("claude-%08x", crc32.ChecksumIEEE([]byte(filepath.Clean(dir))))
	}
	return usage.NewFollower(name, usageVersion,
		usage.Source{Patterns: []string{filepath.Join(projects, "*", "*.jsonl")}, Session: sessionOf, Parse: parseUsage, Pending: pendingUsage},
		usage.Source{Patterns: []string{filepath.Join(projects, "*", "*", "subagents", "*.jsonl")},
			Session: subagentOf, Parent: parentOf, Parse: parseUsage, Pending: pendingUsage})
}

// Usage reports token usage per session.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// UsagePaths lists the logs to watch for new usage.
func (h *Harness) UsagePaths() []string { return h.usage.Paths(time.Now().Add(-time.Hour)) }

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

// usageState holds the message being written and recent calls'
// signatures. Claude Code writes a message once per content block, each
// line repeating its usage, with tool calls in later blocks; parallel tool
// calls put their results between the blocks. So a message is complete
// only once another message begins, and the messages already reported are
// remembered so that a block arriving late is not counted again.
type usageState struct {
	Pending *pending `json:"pending,omitempty"`
	Done    []string `json:"done,omitempty"`
	Recent  []string `json:"recent,omitempty"`
}

type pending struct {
	ID    string             `json:"id"`
	Event harness.UsageEvent `json:"event"`
	Kinds []string           `json:"kinds,omitempty"`
	Sigs  []string           `json:"sigs,omitempty"`
}

// doneKeep is how many reported message IDs are remembered.
const doneKeep = 16

// parseUsage collects an assistant message's usage and tool calls across
// its lines and reports it as one step once the next message begins.
func parseUsage(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	if !bytes.Contains(line, []byte(`"usage"`)) || !bytes.Contains(line, []byte(`"assistant"`)) {
		return nil, nil // results and user lines leave the message open
	}
	var l usageLine
	if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil || l.Message.ID == "" {
		return nil, nil
	}
	var st usageState
	_ = json.Unmarshal([]byte(*state), &st)
	defer func() {
		b, _ := json.Marshal(st)
		*state = string(b)
	}()
	id := l.Message.ID
	var done *harness.UsageEvent
	if st.Pending != nil && st.Pending.ID != id {
		st.Done = append(st.Done, st.Pending.ID)
		if len(st.Done) > doneKeep {
			st.Done = st.Done[len(st.Done)-doneKeep:]
		}
		done = finish(&st)
	}
	if st.Pending == nil {
		if slices.Contains(st.Done, id) {
			return done, nil // a late block of a message already reported
		}
		u := l.Message.Usage
		st.Pending = &pending{ID: id, Event: harness.UsageEvent{Time: l.Timestamp, Model: l.Message.Model,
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

// pendingUsage is the message still being written, as a step: the last
// message of a transcript, or the current one of a live chat.
func pendingUsage(state string) *harness.UsageEvent {
	var st usageState
	if json.Unmarshal([]byte(state), &st) != nil || st.Pending == nil {
		return nil
	}
	return finish(&st)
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
