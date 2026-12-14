package qwen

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
const usageVersion = 2

func newUsage(dir string) *usage.Follower {
	return usage.NewFollower("qwen", usageVersion, usage.Source{
		Patterns: []string{filepath.Join(dir, "projects", "*", "chats", "*.jsonl")},
		Session:  func(p string) string { return strings.TrimSuffix(filepath.Base(p), ".jsonl") },
		Parse:    parseUsage})
}

// Usage reports each session's token usage, from its records' usage
// metadata.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// UsagePaths lists the logs to watch for new usage.
func (h *Harness) UsagePaths() []string { return h.usage.Paths(time.Now().Add(-time.Hour)) }

// parseUsage reads a record's usage metadata (Gemini's shape: the prompt
// count includes cached tokens, thoughts are output).
func parseUsage(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	if !bytes.Contains(line, []byte(`"usageMetadata"`)) {
		return nil, nil
	}
	var r struct {
		Timestamp time.Time `json:"timestamp"`
		Model     string    `json:"model"`
		Message   *struct {
			Parts []struct {
				FunctionCall *struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"message"`
		Usage *struct {
			Prompt     int64 `json:"promptTokenCount"`
			Candidates int64 `json:"candidatesTokenCount"`
			Cached     int64 `json:"cachedContentTokenCount"`
			Thoughts   int64 `json:"thoughtsTokenCount"`
			Total      int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(line, &r) != nil || r.Usage == nil {
		return nil, nil
	}
	u := r.Usage
	e := &harness.UsageEvent{Time: r.Timestamp, Model: r.Model, Input: max(u.Prompt-u.Cached, 0),
		CacheRead: u.Cached, Output: u.Candidates + u.Thoughts, Context: u.Prompt}
	if e.Input+e.CacheRead+e.Output == 0 {
		if u.Total == 0 {
			return nil, nil
		}
		e.Input = u.Total // only a total: count it as input, the cheaper side
	}
	var kinds, sigs []string
	if r.Message != nil {
		for _, p := range r.Message.Parts {
			if c := p.FunctionCall; c != nil {
				kinds = append(kinds, usage.CallKind(c.Name, string(c.Args)))
				sigs = append(sigs, usage.Signature(c.Name, string(c.Args)))
			}
		}
	}
	e.Steps, e.Kind = 1, usage.StepKind(kinds)
	if state != nil {
		recent := strings.Fields(*state)
		var rep bool
		if rep, recent = usage.Repeated(recent, sigs); rep {
			e.Repeats = 1
		}
		*state = strings.Join(recent, " ")
	}
	return e, nil
}
