package pi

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

// usageVersion invalidates the usage cache when ParseUsage changes.
const usageVersion = 2

// NewUsage follows the session files under dir (pi's layout, shared by
// omp), caching under name.
func NewUsage(name, dir string) *usage.Follower {
	return usage.NewFollower(name, usageVersion, usage.Source{
		Patterns: []string{filepath.Join(dir, "*.jsonl"), filepath.Join(dir, "*", "*.jsonl")},
		Session:  SessionOf, Parse: ParseUsage})
}

// Usage reports each session's token usage and cost, from its file.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// UsagePaths lists the logs to watch for new usage.
func (h *Harness) UsagePaths() []string { return h.usage.Paths(time.Now().Add(-time.Hour)) }

// SessionOf is the session ID in a session file's name:
// <timestamp>_<id>.jsonl.
func SessionOf(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := strings.LastIndexByte(name, '_'); i >= 0 {
		return name[i+1:]
	}
	return name
}

type piUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Cost       *struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

// ParseUsage reads an assistant message's usage and tool calls. pi
// records input without cached tokens, and the cost at the provider's
// prices, which stands in for list prices. state keeps recent calls'
// signatures, to spot repeats.
func ParseUsage(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	if !bytes.Contains(line, []byte(`"usage"`)) {
		return nil, nil
	}
	var e struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Message   *struct {
			Role    string          `json:"role"`
			Model   string          `json:"model"`
			Usage   *piUsage        `json:"usage"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "message" || e.Message == nil || e.Message.Role != "assistant" || e.Message.Usage == nil {
		return nil, nil
	}
	u := e.Message.Usage
	if u.Input+u.Output+u.CacheRead+u.CacheWrite == 0 {
		return nil, nil
	}
	ev := &harness.UsageEvent{Time: e.Timestamp, Model: e.Message.Model, Input: u.Input, CacheWrite: u.CacheWrite,
		CacheRead: u.CacheRead, Output: u.Output, Context: u.Input + u.CacheRead + u.CacheWrite}
	if u.Cost != nil {
		ev.Cost = u.Cost.Total
	}
	var blocks []struct {
		Type      string          `json:"type"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(e.Message.Content, &blocks)
	var kinds, sigs []string
	for _, b := range blocks {
		if b.Type == "toolCall" {
			kinds = append(kinds, usage.CallKind(b.Name, string(b.Arguments)))
			sigs = append(sigs, usage.Signature(b.Name, string(b.Arguments)))
		}
	}
	ev.Steps, ev.Kind = 1, usage.StepKind(kinds)
	if state != nil {
		recent := strings.Fields(*state)
		var rep bool
		if rep, recent = usage.Repeated(recent, sigs); rep {
			ev.Repeats = 1
		}
		*state = strings.Join(recent, " ")
	}
	return ev, nil
}
