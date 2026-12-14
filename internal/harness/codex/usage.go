package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// usageVersion invalidates the usage cache when parseUsage changes.
const usageVersion = 4

// newUsage follows the rollout files. Codex records token counts and the
// account's rate limits as it goes, so both come from them, offline.
func newUsage(dir string) *usage.Follower {
	return usage.NewFollower("codex", usageVersion, usage.Source{
		Patterns: []string{filepath.Join(dir, "sessions", "*", "*", "*", "*.jsonl")}, Session: threadOf, Parse: parseUsage})
}

// Usage reports token counts per thread, from the rollout files.
func (h *Harness) Usage(_ context.Context, since time.Time) []harness.UsageEvent {
	return h.usage.Usage(since)
}

// UsagePaths lists the logs to watch for new usage.
func (h *Harness) UsagePaths() []string { return h.usage.Paths(time.Now().Add(-time.Hour)) }

// Limits reports the account's rate limits as Codex last saw them.
func (h *Harness) Limits(context.Context) ([]harness.Limit, error) {
	return h.usage.Limits(), nil
}

// threadOf is the thread ID at the end of a rollout file's name:
// rollout-<time>-<thread id>.jsonl.
func threadOf(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(name) >= 36 {
		return name[len(name)-36:]
	}
	return name
}

type tokenUsage struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Write  int64 `json:"cache_write_input_tokens"`
	Output int64 `json:"output_tokens"`
}

type rateWindow struct {
	UsedPct       float64 `json:"used_percent"`
	WindowMinutes int64   `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

type rolloutLine struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type   string `json:"type"`
		Model  string `json:"model"`
		Parent string `json:"parent_thread_id"`
		// A tool call (response items).
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Input     string `json:"input"`
		Info      *struct {
			Total  *tokenUsage `json:"total_token_usage"`
			Last   *tokenUsage `json:"last_token_usage"`
			Window int64       `json:"model_context_window"`
		} `json:"info"`
		RateLimits *struct {
			LimitID   string      `json:"limit_id"`
			Primary   *rateWindow `json:"primary"`
			Secondary *rateWindow `json:"secondary"`
		} `json:"rate_limits"`
	} `json:"payload"`
}

// usageState is carried between a file's lines: the model in use, the
// running total (so each token count adds only what is new), the tool
// calls since the last count (what the step did) and recent calls' (to
// spot repeats).
type usageState struct {
	Model  string      `json:"model,omitempty"`
	Total  *tokenUsage `json:"total,omitempty"`
	Kinds  []string    `json:"kinds,omitempty"`
	Sigs   []string    `json:"sigs,omitempty"`
	Recent []string    `json:"recent,omitempty"`
}

var (
	toolCall   = [][]byte{[]byte(`"type":"function_call"`), []byte(`"type":"custom_tool_call"`), []byte(`"type":"local_shell_call"`)}
	toolOutput = []byte(`_output"`)
)

// parseUsage reads the session's parent (session_meta), turn contexts
// (the model), tool calls (what each step did) and token counts (usage
// and rate limits). A token count closes a step.
func parseUsage(line []byte, state *string) (*harness.UsageEvent, []harness.Limit) {
	call := false
	for _, t := range toolCall {
		if bytes.Contains(line, t) {
			call = !bytes.Contains(line[:min(len(line), 200)], toolOutput)
		}
	}
	meta := bytes.Contains(line[:min(len(line), 120)], []byte(`"session_meta"`))
	if !call && !meta && !bytes.Contains(line, []byte(`"turn_context"`)) && !bytes.Contains(line, []byte(`"token_count"`)) {
		return nil, nil
	}
	var l rolloutLine
	if json.Unmarshal(line, &l) != nil {
		return nil, nil
	}
	var st usageState
	if *state != "" {
		_ = json.Unmarshal([]byte(*state), &st)
	}
	defer func() {
		b, _ := json.Marshal(st)
		*state = string(b)
	}()
	switch {
	case l.Type == "session_meta":
		if l.Payload.Parent != "" {
			return &harness.UsageEvent{Parent: l.Payload.Parent}, nil
		}
		return nil, nil
	case l.Type == "turn_context":
		if l.Payload.Model != "" {
			st.Model = l.Payload.Model
		}
		// A turn starts: calls not yet counted belong to no step of this
		// thread. A forked thread replays its parent's history, calls
		// included, before its own first turn; an interrupted turn may
		// end before its count.
		st.Kinds, st.Sigs = nil, nil
		return nil, nil
	case l.Type == "response_item":
		switch l.Payload.Type {
		case "function_call", "custom_tool_call", "local_shell_call":
			input := l.Payload.Arguments + l.Payload.Input
			st.Kinds = append(st.Kinds, usage.CallKind(l.Payload.Name, input))
			st.Sigs = append(st.Sigs, usage.Signature(l.Payload.Name, input))
		}
		return nil, nil
	case l.Payload.Type != "token_count":
		return nil, nil
	}
	var lims []harness.Limit
	if rl := l.Payload.RateLimits; rl != nil {
		for _, w := range []*rateWindow{rl.Primary, rl.Secondary} {
			if lim, ok := codexLimit(rl.LimitID, w, l.Timestamp); ok {
				lims = append(lims, lim)
			}
		}
	}
	info := l.Payload.Info
	if info == nil || info.Total == nil {
		return nil, lims
	}
	// What this count adds: the growth of the running total, or the last
	// turn's usage for a file's first count.
	d := info.Last
	if st.Total != nil && info.Total.Input >= st.Total.Input && info.Total.Output >= st.Total.Output {
		d = &tokenUsage{Input: info.Total.Input - st.Total.Input, Cached: info.Total.Cached - st.Total.Cached,
			Write: info.Total.Write - st.Total.Write, Output: info.Total.Output - st.Total.Output}
	}
	st.Total = info.Total
	if d == nil || d.Input+d.Output == 0 {
		return nil, lims
	}
	e := &harness.UsageEvent{Time: l.Timestamp, Model: st.Model, Input: max(d.Input-d.Cached, 0),
		CacheRead: d.Cached, CacheWrite: d.Write, Output: d.Output, ContextWindow: info.Window,
		Steps: 1, Kind: usage.StepKind(st.Kinds)}
	if info.Last != nil {
		e.Context = info.Last.Input // the whole prompt, cached or not
	}
	var rep bool
	rep, st.Recent = usage.Repeated(st.Recent, st.Sigs)
	if rep {
		e.Repeats = 1
	}
	st.Kinds, st.Sigs = nil, nil
	return e, lims
}

// codexLimit turns a rate-limit window into a limit. Codex's own limit
// ("codex") covers its sessions; others (per model tier) are shown but not
// split by session, since which usage counts against them is unknown.
func codexLimit(id string, w *rateWindow, at time.Time) (harness.Limit, bool) {
	if w == nil || w.WindowMinutes <= 0 {
		return harness.Limit{}, false
	}
	window := time.Duration(w.WindowMinutes) * time.Minute
	name := windowName(window)
	if id != "" && id != "codex" {
		name = id + " " + name
	}
	lim := harness.Limit{Account: "codex", Name: name, Window: window, External: id != "" && id != "codex",
		Points: []harness.LimitPoint{{Time: at, UsedPct: w.UsedPct}}}
	if w.ResetsAt > 0 { // older Codex versions don't say
		lim.ResetsAt = time.Unix(w.ResetsAt, 0)
	}
	return lim, true
}

// windowName names a limit by its window: "weekly", "5h", "30d".
func windowName(d time.Duration) string {
	switch {
	case d == 7*24*time.Hour:
		return "weekly"
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dm", d/time.Minute)
}
