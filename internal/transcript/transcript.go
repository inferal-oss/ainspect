// Package transcript reads Claude Code and Codex chat transcripts (JSONL)
// into a uniform list of entries, following them as they grow.
package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/tail"
)

// Entry kinds.
const (
	User      = "user"
	Assistant = "assistant"
	Tool      = "tool"   // a tool call the agent made
	Result    = "result" // a tool call's output
	Reasoning = "reasoning"
)

// Entry is one displayable item of a chat.
type Entry struct {
	Time  time.Time
	Kind  string
	Title string // tool name, for tool calls and results
	Text  string
	Error bool
	// CallID pairs a tool call with its result.
	CallID string
	// Turn marks a harness turn boundary — "start" or "end" — on
	// harnesses that report turns as events. Empty elsewhere.
	Turn string
}

type parser func(line string) []Entry

// Transcript follows one chat's transcript file.
type Transcript struct {
	Path    string
	file    *tail.File
	parse   parser
	entries []Entry
}

// Open starts following the transcript at path in the given format
// ("claude", "codex", or "ainspect" for plugins), loading roughly its last
// few megabytes.
func Open(format, path string) (*Transcript, error) {
	parse, err := parserFor(format)
	if err != nil {
		return nil, err
	}
	t := &Transcript{Path: path, parse: parse}
	f, err := tail.Open(path, 4<<20)
	if err != nil {
		return nil, err
	}
	t.file = f
	t.entries = t.parseLines(f.Lines())
	return t, nil
}

// parserFor returns the line parser for a transcript format.
func parserFor(format string) (parser, error) {
	switch format {
	case "claude":
		return parseClaude, nil
	case "codex":
		return parseCodex, nil
	case "pi":
		return parsePi, nil
	case "qwen":
		return parseQwen, nil
	case "ainspect", "":
		return parseAinspect, nil
	}
	return nil, fmt.Errorf("unknown transcript format %q", format)
}

func (t *Transcript) parseLines(lines []string) []Entry {
	var out []Entry
	for _, l := range lines {
		out = append(out, t.parse(l)...)
	}
	return out
}

// Entries returns the loaded entries, oldest first.
func (t *Transcript) Entries() []Entry { return t.entries }

// AtStart reports whether the whole transcript is loaded.
func (t *Transcript) AtStart() bool { return t.file.AtStart() }

// Poll picks up entries written since the last call.
func (t *Transcript) Poll() (int, error) {
	before := len(t.file.Lines())
	n, err := t.file.Poll()
	if n == 0 {
		return 0, err
	}
	lines := t.file.Lines()
	if len(lines) < before+n {
		// The file was replaced; reparse everything.
		t.entries = t.parseLines(lines)
		return len(t.entries), err
	}
	added := t.parseLines(lines[len(lines)-n:])
	t.entries = append(t.entries, added...)
	return len(added), err
}

// LoadEarlier prepends older entries, reading about 2MB more of the file.
func (t *Transcript) LoadEarlier() (int, error) {
	n, err := t.file.LoadEarlier(2 << 20)
	if n == 0 {
		return 0, err
	}
	earlier := t.parseLines(t.file.Lines()[:n])
	t.entries = append(earlier, t.entries...)
	return len(earlier), err
}

// ClaudePath finds a Claude Code session's transcript under the
// configuration directory's projects/ tree.
func ClaudePath(claudeDir, sessionID string) string {
	paths, _ := filepath.Glob(filepath.Join(claudeDir, "projects", "*", sessionID+".jsonl"))
	if len(paths) == 0 {
		return ""
	}
	// Prefer the most recently written if the session moved directories.
	sort.Slice(paths, func(i, j int) bool { return mtime(paths[i]).After(mtime(paths[j])) })
	return paths[0]
}

func mtime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// summarizeInput renders tool input compactly: the command for shells, the
// path for file tools, otherwise compact JSON.
func summarizeInput(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return string(raw)
	}
	for _, k := range []string{"command", "cmd", "file_path", "path", "pattern", "url", "query", "prompt", "description"} {
		if v, ok := m[k]; ok {
			switch v := v.(type) {
			case string:
				return v
			case []any:
				parts := make([]string, len(v))
				for i, x := range v {
					parts[i] = fmt.Sprint(x)
				}
				return strings.Join(parts, " ")
			}
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// ClaudeTitles returns the latest user-given title (from a rename) and the
// latest generated title recorded in a Claude Code transcript. It reads
// the file's tail, where both are rewritten every turn, and falls back to
// the whole file when it is small.
func ClaudeTitles(path string) (custom, ai string) {
	f, err := tail.Open(path, 1<<20)
	if err != nil {
		return "", ""
	}
	scan := func(lines []string) {
		for i := len(lines) - 1; i >= 0 && (custom == "" || ai == ""); i-- {
			l := lines[i]
			if !strings.Contains(l, `-title"`) {
				continue
			}
			var e struct {
				Type        string `json:"type"`
				CustomTitle string `json:"customTitle"`
				AITitle     string `json:"aiTitle"`
			}
			if json.Unmarshal([]byte(l), &e) != nil {
				continue
			}
			switch {
			case e.Type == "custom-title" && custom == "":
				custom = e.CustomTitle
			case e.Type == "ai-title" && ai == "":
				ai = e.AITitle
			}
		}
	}
	scan(f.Lines())
	for (custom == "" || ai == "") && !f.AtStart() {
		before := len(f.Lines())
		n, err := f.LoadEarlier(4 << 20)
		if err != nil || (n == 0 && len(f.Lines()) == before) {
			break
		}
		scan(f.Lines()[:n])
		if len(f.Lines()) > 200000 {
			break // don't read enormous transcripts end to end
		}
	}
	return custom, ai
}

// parseAinspect reads ainspect's own transcript format, one JSON object
// per line: {"time", "kind", "title", "text", "call_id", "error"}, where
// kind is user, assistant, tool, result or reasoning.
func parseAinspect(line string) []Entry {
	var l struct {
		Time   time.Time `json:"time"`
		Kind   string    `json:"kind"`
		Title  string    `json:"title"`
		Text   string    `json:"text"`
		CallID string    `json:"call_id"`
		Error  bool      `json:"error"`
	}
	if json.Unmarshal([]byte(line), &l) != nil {
		return nil
	}
	switch l.Kind {
	case User, Assistant, Tool, Result, Reasoning:
	default:
		return nil
	}
	return []Entry{{Time: l.Time, Kind: l.Kind, Title: l.Title, Text: l.Text, CallID: l.CallID, Error: l.Error}}
}

// ClaudeCWD returns the working directory last recorded in a Claude Code
// transcript, from its tail.
func ClaudeCWD(path string) string {
	f, err := tail.Open(path, 256<<10)
	if err != nil {
		return ""
	}
	lines := f.Lines()
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], `"cwd"`) {
			continue
		}
		var e struct {
			CWD string `json:"cwd"`
		}
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.CWD != "" {
			return e.CWD
		}
	}
	return ""
}
