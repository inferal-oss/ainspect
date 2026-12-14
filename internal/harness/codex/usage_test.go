package codex

import (
	"strconv"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestParseUsage(t *testing.T) {
	var state string
	turn := `{"timestamp":"2026-12-13T10:00:00Z","type":"turn_context","payload":{"model":"gpt-6"}}`
	count := func(ts string, in, cached, out int64, lastIn int64) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":{` +
			`"total_token_usage":{"input_tokens":` + itoa(in) + `,"cached_input_tokens":` + itoa(cached) + `,"output_tokens":` + itoa(out) + `},` +
			`"last_token_usage":{"input_tokens":` + itoa(lastIn) + `,"cached_input_tokens":0,"output_tokens":` + itoa(out) + `},` +
			`"model_context_window":258400},` +
			`"rate_limits":{"limit_id":"codex","primary":{"used_percent":79.0,"window_minutes":10080,"resets_at":1797652864},"secondary":null}}}`
	}
	if e, _ := parseUsage([]byte(turn), &state); e != nil {
		t.Fatalf("turn context made usage %+v", e)
	}
	// The first count in a file adds its last turn.
	e, lims := parseUsage([]byte(count("2026-12-13T10:00:01Z", 1000, 800, 10, 1000)), &state)
	if e == nil || e.Model != "gpt-6" || e.Input != 1000 || e.Output != 10 || e.Context != 1000 || e.ContextWindow != 258400 {
		t.Fatalf("first count %+v", e)
	}
	if len(lims) != 1 || lims[0].Name != "weekly" || lims[0].Window != 7*24*time.Hour || lims[0].Points[0].UsedPct != 79 || lims[0].External {
		t.Fatalf("limits %+v", lims)
	}
	// Later counts add the growth of the running total.
	e, _ = parseUsage([]byte(count("2026-12-13T10:00:05Z", 3000, 2500, 25, 2000)), &state)
	if e == nil || e.Input != 300 || e.CacheRead != 1700 || e.Output != 15 || e.Context != 2000 {
		t.Fatalf("second count %+v", e)
	}
	// A repeated count adds nothing.
	if e, _ = parseUsage([]byte(count("2026-12-13T10:00:06Z", 3000, 2500, 25, 2000)), &state); e != nil {
		t.Fatalf("repeated count %+v", e)
	}
}

func TestCodexLimitNames(t *testing.T) {
	at := time.Now()
	if l, ok := codexLimit("codex", &rateWindow{UsedPct: 5, WindowMinutes: 300, ResetsAt: 1}, at); !ok || l.Name != "5h" || l.External {
		t.Errorf("5h: %+v", l)
	}
	if l, ok := codexLimit("premium", &rateWindow{WindowMinutes: 10080}, at); !ok || l.Name != "premium weekly" || !l.External {
		t.Errorf("premium: %+v", l)
	}
	if _, ok := codexLimit("premium", nil, at); ok {
		t.Error("absent window made a limit")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// A forked thread replays its parent's history, tool calls included,
// before its own first turn: those calls are not the thread's first step.
func TestParseUsageSkipsAForkReplay(t *testing.T) {
	var state string
	call := func(cmd string) []byte {
		return []byte(`{"timestamp":"2026-12-13T10:00:00Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"` + cmd + `\"}"}}`)
	}
	turn := []byte(`{"timestamp":"2026-12-13T10:00:01Z","type":"turn_context","payload":{"model":"gpt-6"}}`)
	count := []byte(`{"timestamp":"2026-12-13T10:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{` +
		`"total_token_usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":10},` +
		`"last_token_usage":{"input_tokens":100,"cached_input_tokens":0,"output_tokens":10}}}}`)
	for _, l := range [][]byte{call("sleep 30"), call("sleep 30"), turn} {
		parseUsage(l, &state)
	}
	// The thread's own first step called no tool: a reply, not a wait.
	if e, _ := parseUsage(count, &state); e == nil || e.Kind != harness.StepReply {
		t.Fatalf("first step %+v, want a reply", e)
	}
}
