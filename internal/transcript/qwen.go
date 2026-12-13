package transcript

import (
	"encoding/json"
	"strings"
)

// parseQwen reads Qwen Code's chat JSONL: user, assistant and tool_result
// records whose message is a Gemini-style Content (role + parts).
func parseQwen(line string) []Entry {
	var r struct {
		Type      string `json:"type"`
		Subtype   string `json:"subtype"`
		Timestamp string `json:"timestamp"`
		Message   *struct {
			Parts []struct {
				Text         string `json:"text"`
				Thought      bool   `json:"thought"`
				FunctionCall *struct {
					ID   string          `json:"id"`
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					ID       string          `json:"id"`
					Name     string          `json:"name"`
					Response json.RawMessage `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"message"`
		ToolCallResult *struct {
			Status string `json:"status"`
		} `json:"toolCallResult"`
	}
	if json.Unmarshal([]byte(line), &r) != nil || r.Message == nil {
		return nil
	}
	ts := parseTime(r.Timestamp)
	var out []Entry
	switch r.Type {
	case "user":
		if r.Subtype != "" {
			return nil // notifications and other non-prompts
		}
		var texts []string
		for _, p := range r.Message.Parts {
			if strings.TrimSpace(p.Text) != "" {
				texts = append(texts, p.Text)
			}
		}
		if len(texts) > 0 {
			out = append(out, Entry{Time: ts, Kind: User, Text: strings.Join(texts, "\n")})
		}
	case "assistant":
		for _, p := range r.Message.Parts {
			switch {
			case p.FunctionCall != nil:
				out = append(out, Entry{Time: ts, Kind: Tool, Title: p.FunctionCall.Name,
					Text: summarizeInput(p.FunctionCall.Args), CallID: p.FunctionCall.ID})
			case p.Thought && strings.TrimSpace(p.Text) != "":
				out = append(out, Entry{Time: ts, Kind: Reasoning, Text: p.Text})
			case strings.TrimSpace(p.Text) != "":
				out = append(out, Entry{Time: ts, Kind: Assistant, Text: p.Text})
			}
		}
	case "tool_result":
		failed := r.ToolCallResult != nil && r.ToolCallResult.Status == "error"
		for _, p := range r.Message.Parts {
			if fr := p.FunctionResponse; fr != nil {
				out = append(out, Entry{Time: ts, Kind: Result, Title: fr.Name, Text: responseText(fr.Response),
					Error: failed, CallID: fr.ID})
			}
		}
	}
	return out
}

// responseText renders a function response: its "output" or "error"
// field when present, else the JSON.
func responseText(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"output", "error", "result"} {
			if s, ok := m[k].(string); ok {
				return s
			}
		}
	}
	return string(raw)
}
