package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

func writeClaudeTranscript(t *testing.T) string {
	t.Helper()
	ts := func(s int) string { return fmt.Sprintf("2026-12-12T10:00:%02dZ", s) }
	msg := func(typ string, s int, content string) string {
		return fmt.Sprintf(`{"type":%q,"timestamp":%q,"message":{"content":%s}}`, typ, ts(s), content)
	}
	use := func(id, name, cmd string) string {
		return fmt.Sprintf(`[{"type":"tool_use","id":%q,"name":%q,"input":{"command":%q}}]`, id, name, cmd)
	}
	res := func(id, out string, isErr bool) string {
		return fmt.Sprintf(`[{"type":"tool_result","tool_use_id":%q,"content":%q,"is_error":%v}]`, id, out, isErr)
	}
	lines := []string{
		msg("user", 0, `"build it"`),
		msg("assistant", 1, `[{"type":"thinking","thinking":"plan the build"}]`),
		msg("assistant", 2, use("a", "Bash", "cargo build --release")),
		msg("user", 3, res("a", "Compiling x\nFinished", false)),
		msg("assistant", 4, use("b", "Read", "src/main.rs")),
		msg("user", 5, res("b", "fn main() {}", false)),
		msg("assistant", 6, use("c", "Bash", "cargo test")),
		msg("user", 7, res("c", "1 test failed", true)),
		msg("assistant", 8, `[{"type":"text","text":"One test fails; fixing."}]`),
		msg("assistant", 9, use("d", "Bash", "cargo test -- --nocapture")),
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChatLogGroupsAndExpands(t *testing.T) {
	tr, err := transcript.Open("claude", writeClaudeTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), width: 100, height: 40, focus: focusProcs}
	m.logv = &logView{title: "t", agent: "claude", tr: tr, follow: true, open: map[string]bool{}}
	m.lay.logDataY, m.lay.procsBottom = 0, 30

	render := func() []string {
		var out []string
		for _, l := range m.logLines(96) {
			out = append(out, strings.TrimRight(ansi.Strip(l), " "))
		}
		return out
	}
	dump := func(name string) {
		if os.Getenv("AINSPECT_DUMP") != "" {
			t.Logf("%s:\n%s", name, strings.Join(render(), "\n"))
		}
	}

	// Collapsed: the three calls (plus thinking) form one group line; the
	// lone running call after the message shows as its own headline.
	rows := render()
	dump("collapsed")
	if len(rows) != 4 || !strings.Contains(rows[1], "3 tool calls") || !strings.Contains(rows[1], "Bash×2") ||
		!strings.Contains(rows[1], "✗1") || !strings.Contains(rows[3], "⋯") {
		t.Fatalf("collapsed view:\n%s", strings.Join(rows, "\n"))
	}

	// x → headlines: one line per call and the thinking line.
	m.logKey("x")
	rows = render()
	dump("headlines")
	if len(rows) != 8 || !strings.Contains(rows[3], "cargo build --release") || !strings.Contains(rows[3], "✓ 2 lines") {
		t.Fatalf("headlines view:\n%s", strings.Join(rows, "\n"))
	}

	// Select the failing call and expand it alone.
	m.logKey("up") // lands on the last selectable row (running call)
	m.logKey("up") // ...then up past the message to the failing call
	if got := m.logv.cursor; got != "c:c" {
		t.Fatalf("cursor %q, want the failing call", got)
	}
	m.logKey("enter")
	rows = render()
	dump("one call open")
	if !strings.Contains(strings.Join(rows, "\n"), "1 test failed") {
		t.Fatal("expanding a call did not show its output")
	}
	// ← closes it, ← again jumps to and closes the group.
	m.logKey("left")
	m.logKey("left")
	if m.logv.cursor != "g:c:a" || len(render()) != 4 {
		t.Fatalf("cursor %q, rows %d", m.logv.cursor, len(render()))
	}

	// x again: everything expanded, then back to collapsed.
	m.logKey("x")
	dump("expanded")
	if !strings.Contains(strings.Join(render(), "\n"), "Compiling x") {
		t.Fatal("expand all did not open calls")
	}
	m.logKey("x")
	if len(render()) != 4 {
		t.Fatal("x did not cycle back to collapsed")
	}
}
