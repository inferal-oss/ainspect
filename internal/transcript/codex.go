package transcript

import (
	"encoding/json"
	"strings"
)

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		Output    json.RawMessage `json:"output"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Summary []struct {
			Text string `json:"text"`
		} `json:"summary"`
	} `json:"payload"`
}

// parseCodex turns one Codex rollout line into entries. Response items
// carry the conversation; event_msg lines carry the turn boundaries
// (task_started, task_complete, turn_aborted) and largely duplicate the
// rest, so only the boundaries are kept.
func parseCodex(line string) []Entry {
	// Cheap pre-filter: most lines of a long rollout are events.
	if !strings.Contains(line, `"response_item"`) && !strings.Contains(line, `"event_msg"`) {
		return nil
	}
	var l codexLine
	if json.Unmarshal([]byte(line), &l) != nil {
		return nil
	}
	ts := parseTime(l.Timestamp)
	if l.Type == "event_msg" {
		switch l.Payload.Type {
		case "task_started":
			return []Entry{{Time: ts, Turn: "start"}}
		case "task_complete", "turn_aborted":
			return []Entry{{Time: ts, Turn: "end"}}
		}
		return nil
	}
	if l.Type != "response_item" {
		return nil
	}
	p := l.Payload
	switch p.Type {
	case "message":
		if p.Role != "user" && p.Role != "assistant" {
			return nil
		}
		var texts []string
		for _, c := range p.Content {
			if strings.TrimSpace(c.Text) != "" {
				texts = append(texts, c.Text)
			}
		}
		if len(texts) == 0 {
			return nil
		}
		return []Entry{{Time: ts, Kind: kindFor(p.Role), Text: strings.Join(texts, "\n")}}
	case "reasoning":
		var texts []string
		for _, s := range p.Summary {
			texts = append(texts, s.Text)
		}
		if len(texts) == 0 {
			return nil
		}
		return []Entry{{Time: ts, Kind: Reasoning, Text: strings.Join(texts, "\n")}}
	case "function_call":
		return []Entry{{Time: ts, Kind: Tool, Title: p.Name, Text: summarizeInput(json.RawMessage(p.Arguments)), CallID: p.CallID}}
	case "custom_tool_call":
		return []Entry{{Time: ts, Kind: Tool, Title: p.Name, Text: p.Input, CallID: p.CallID}}
	case "function_call_output", "custom_tool_call_output":
		return []Entry{{Time: ts, Kind: Result, Text: codexOutput(p.Output), CallID: p.CallID}}
	}
	return nil
}

func codexOutput(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Content any    `json:"content"`
		Output  string `json:"output"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		if obj.Output != "" {
			return obj.Output
		}
		if s, ok := obj.Content.(string); ok {
			return s
		}
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var out []string
		for _, p := range parts {
			out = append(out, p.Text)
		}
		return strings.Join(out, "\n")
	}
	return string(raw)
}
