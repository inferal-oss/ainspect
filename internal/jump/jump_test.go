package jump

import (
	"testing"

	"github.com/inferal-oss/ainspect/internal/monitor"
)

func TestPickHyprWindow(t *testing.T) {
	wins := []hyprWindow{
		{Address: "0x1", PID: 100, Title: "user@host:~"},
		{Address: "0x2", PID: 100, Title: "π - proj"},
		{Address: "0x3", PID: 200, Title: "π - proj"}, // another process
		{Address: "0x4", PID: 100, Title: "~/projects/proj — zsh"},
	}
	// An exact title match wins, and only the emulator's own windows count.
	if w := pickHyprWindow(wins, 100, []string{"π - proj", "proj"}); w == nil || w.Address != "0x2" {
		t.Errorf("exact match: got %+v, want 0x2", w)
	}
	// Without an exact match, a substring wins.
	if w := pickHyprWindow(wins, 100, []string{"zsh"}); w == nil || w.Address != "0x4" {
		t.Errorf("substring match: got %+v, want 0x4", w)
	}
	// A lone window needs no hint.
	only := []hyprWindow{{Address: "0x9", PID: 300, Title: "zsh"}}
	if w := pickHyprWindow(only, 300, nil); w == nil || w.Address != "0x9" {
		t.Errorf("lone window: got %+v, want 0x9", w)
	}
	// No window of the process, or nothing matches: no guess.
	if w := pickHyprWindow(wins, 400, nil); w != nil {
		t.Errorf("unknown pid: got %+v, want none", w)
	}
	if w := pickHyprWindow(wins, 100, []string{"nope"}); w != nil {
		t.Errorf("no match: got %+v, want none", w)
	}
	if w := pickHyprWindow(wins, 100, nil); w != nil {
		t.Errorf("ambiguous, no hints: got %+v, want none", w)
	}
}

func TestTitleHints(t *testing.T) {
	pi := titleHints(&monitor.Group{Agent: "pi", CWD: "/home/u/proj"})
	if len(pi) != 2 || pi[0] != "π - proj" || pi[1] != "proj" {
		t.Errorf("pi hints = %q, want [π - proj proj]", pi)
	}
	claude := titleHints(&monitor.Group{Agent: "claude", CWD: "/home/u/proj"})
	if len(claude) != 1 || claude[0] != "proj" {
		t.Errorf("claude hints = %q, want [proj]", claude)
	}
	if hints := titleHints(&monitor.Group{Agent: "pi"}); hints != nil {
		t.Errorf("no cwd: hints = %q, want none", hints)
	}
}

func TestShellJoin(t *testing.T) {
	got := shellJoin([]string{"claude", "--resume", "4f2c-9a", "it's here", ""})
	if want := `claude --resume 4f2c-9a 'it'\''s here' ''`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
