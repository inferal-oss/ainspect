package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// TestBurnBrowser: agents and their sections start open and chats shut;
// waiting opens onto the chat that waits; a hint goes to its chat, opened.
func TestBurnBrowser(t *testing.T) {
	now := time.Now()
	step := func(session, kind string, at time.Time) harness.UsageEvent {
		return harness.UsageEvent{Session: session, Time: at, Model: "sonnet", Output: 1_000_000, Steps: 1, Kind: kind, Context: 100_000}
	}
	var evs []harness.UsageEvent
	for m := 1; m <= 50; m++ {
		evs = append(evs, step("waits", harness.StepWait, now.Add(-time.Duration(m)*time.Minute)))
	}
	evs = append(evs, step("edits", harness.StepEdit, now.Add(-5*time.Minute)))
	r := usage.Build("x", evs, nil, now)
	m := &burnModel{open: map[string]bool{}, width: 160, height: 60, hours: 24}
	m.Update(burnLoaded{as: []*usage.Analysis{r.Analyze("x", 24*time.Hour)}, names: map[string]harness.Session{
		"x:waits": {Title: "the waiting chat"}, "x:edits": {Title: "the editing chat"}}, at: now})

	out := ansi.Strip(m.render())
	for _, want := range []string{"WHERE IT GOES", "▸ waiting", "the waiting chat", "the editing chat", "HINTS"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing:\n%s", want, out)
		}
	}
	if strings.Contains(out, "steps/h · context") {
		t.Fatalf("a chat's detail shown before it was opened:\n%s", out)
	}

	// Waiting opens onto the chats behind it.
	m.selectID("a:x/m/wait")
	m.key("enter")
	var behind []string
	for _, r := range m.rows {
		if r.parent == "a:x/m/wait" {
			behind = append(behind, r.jump)
		}
	}
	if len(behind) != 1 || behind[0] != "x:waits" {
		t.Fatalf("behind waiting: %v", behind)
	}

	// A hint about a chat goes to it, opened.
	for i, r := range m.rows {
		if strings.HasPrefix(r.id, "a:x/hints/") && r.jump == "x:waits" {
			m.sel = i
		}
	}
	m.key("enter")
	if c := m.cur(); c == nil || c.id != "f:x:waits" || !m.isOpen(c.id) {
		t.Fatalf("hint went to %+v", c)
	}
	if out = ansi.Strip(m.render()); !strings.Contains(out, "steps/h · context") {
		t.Fatalf("chat detail not shown:\n%s", out)
	}
	// Left shuts it, left again goes up to the chats.
	m.key("left")
	m.key("left")
	if c := m.cur(); c == nil || c.id != "a:x/chats" {
		t.Fatalf("left went to %+v", c)
	}
	m.key("+")
	if m.hours != 48 {
		t.Errorf("span %dh after +, want 48", m.hours)
	}
}
