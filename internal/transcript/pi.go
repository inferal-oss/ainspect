package transcript

import (
	"encoding/json"
	"strings"
)

// parsePi reads pi's session JSONL (version 3): "message" entries carry
// user, assistant (text, thinking, toolCall blocks) and toolResult
// messages; bashExecution records commands the user ran with "!".
func parsePi(line string) []Entry {
	if !strings.Contains(line, `"message"`) {
		return nil
	}
	var e struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   *struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			IsError    bool            `json:"isError"`
			Command    string          `json:"command"`
			Output     string          `json:"output"`
			ExitCode   *int            `json:"exitCode"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &e) != nil || e.Type != "message" || e.Message == nil {
		return nil
	}
	ts := parseTime(e.Timestamp)
	m := e.Message
	switch m.Role {
	case "user":
		if t := piText(m.Content); strings.TrimSpace(t) != "" {
			return []Entry{{Time: ts, Kind: User, Text: t}}
		}
	case "assistant":
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(m.Content, &blocks)
		var out []Entry
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					out = append(out, Entry{Time: ts, Kind: Assistant, Text: b.Text})
				}
			case "thinking":
				if strings.TrimSpace(b.Thinking) != "" {
					out = append(out, Entry{Time: ts, Kind: Reasoning, Text: b.Thinking})
				}
			case "toolCall":
				out = append(out, Entry{Time: ts, Kind: Tool, Title: b.Name, Text: summarizeInput(b.Arguments), CallID: b.ID})
			}
		}
		return out
	case "toolResult":
		return []Entry{{Time: ts, Kind: Result, Title: m.ToolName, Text: piText(m.Content), Error: m.IsError, CallID: m.ToolCallID}}
	case "bashExecution":
		failed := m.ExitCode != nil && *m.ExitCode != 0
		return []Entry{
			{Time: ts, Kind: Tool, Title: "! bash", Text: m.Command, CallID: "bash:" + e.Timestamp},
			{Time: ts, Kind: Result, Text: m.Output, Error: failed, CallID: "bash:" + e.Timestamp},
		}
	}
	return nil
}

func piText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}
