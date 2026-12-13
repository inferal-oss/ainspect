package transcript

import (
	"encoding/json"
	"strings"
)

type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	IsMeta    bool   `json:"isMeta"`
	Message   *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	Name     string          `json:"name"`
	ID       string          `json:"id"`
	Input    json.RawMessage `json:"input"`
	Content  json.RawMessage `json:"content"`
	IsError  bool            `json:"is_error"`
	UseID    string          `json:"tool_use_id"`
}

// parseClaude turns one Claude Code transcript line into entries. Only user
// and assistant messages are shown; bookkeeping lines are skipped.
func parseClaude(line string) []Entry {
	var l claudeLine
	if json.Unmarshal([]byte(line), &l) != nil || l.Message == nil || l.IsMeta {
		return nil
	}
	if l.Type != "user" && l.Type != "assistant" {
		return nil
	}
	ts := parseTime(l.Timestamp)
	var s string
	if json.Unmarshal(l.Message.Content, &s) == nil {
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return []Entry{{Time: ts, Kind: kindFor(l.Type), Text: s}}
	}
	var blocks []claudeBlock
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil
	}
	var out []Entry
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, Entry{Time: ts, Kind: kindFor(l.Type), Text: b.Text})
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" {
				out = append(out, Entry{Time: ts, Kind: Reasoning, Text: b.Thinking})
			}
		case "tool_use":
			out = append(out, Entry{Time: ts, Kind: Tool, Title: b.Name, Text: summarizeInput(b.Input), CallID: b.ID})
		case "tool_result":
			out = append(out, Entry{Time: ts, Kind: Result, Text: claudeResultText(b.Content), Error: b.IsError, CallID: b.UseID})
		}
	}
	return out
}

func kindFor(t string) string {
	if t == "assistant" {
		return Assistant
	}
	return User
}

func claudeResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return string(raw)
	}
	var out []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p.Text)
		case "image":
			out = append(out, "[image]")
		}
	}
	return strings.Join(out, "\n")
}
