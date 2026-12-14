package cli

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// TestBurnBrowser: the list has the agent, then its chats by share of the
// burn, burning now apart from earlier; the detail tells the agent's story
// or the selected chat's; tabs switch agents; + steps the span.
func TestBurnBrowser(t *testing.T) {
	now := time.Now()
	step := func(session, kind string, at time.Time) harness.UsageEvent {
		return harness.UsageEvent{Session: session, Time: at, Model: "sonnet", Output: 1_000_000, Steps: 1, Kind: kind, Context: 100_000}
	}
	var evs []harness.UsageEvent
	for m := 1; m <= 50; m++ {
		evs = append(evs, step("waits", harness.StepWait, now.Add(-time.Duration(m)*time.Minute)))
	}
	// The biggest chat has about half the burn: bars are to its scale, and
	// the agent's own line (all of it) must not overflow them.
	for m := 1; m <= 40; m++ {
		evs = append(evs, step("edits", harness.StepEdit, now.Add(-5*time.Hour-time.Duration(m)*time.Minute)))
	}
	x := usage.Build("x", evs, nil, now).Analyze("x", 24*time.Hour)
	y := usage.Build("y", []harness.UsageEvent{step("other", harness.StepRun, now.Add(-time.Minute))}, nil, now).Analyze("y", 24*time.Hour)
	m := &burnModel{width: 160, height: 50, since: format.Since{Span: 24 * time.Hour}}
	m.Update(burnLoaded{as: []*usage.Analysis{y, x}, at: now, names: map[string]harness.Session{
		"x:waits": {Title: "the waiting chat"}, "x:edits": {Title: "the editing chat"}, "y:other": {Title: "another agent's chat"}}})

	out := ansi.Strip(m.render())
	for _, want := range []string{"All of", "BURNING NOW", "EARLIER IN THE 24H", "PACE", "WHERE IT GOES", "WHAT TO DO"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "most in the waiting chat") {
		t.Fatalf("waiting doesn't name the chat behind it:\n%s", out)
	}
	order := []string{}
	for _, it := range m.items {
		if it.f != nil {
			order = append(order, it.f.ID)
		}
	}
	if m.cur().Agent != "x" || strings.Join(order, " ") != "waits edits" {
		t.Fatalf("agent %s, list %v", m.cur().Agent, order)
	}

	// Down selects the first chat, passing over its label.
	m.press("down")
	if out = ansi.Strip(m.render()); m.key != "x:waits" || !strings.Contains(out, "steps/h · context") {
		t.Fatalf("selected %q:\n%s", m.key, out)
	}
	// A refresh keeps the selection.
	m.Update(burnLoaded{as: []*usage.Analysis{x, y}, at: now})
	if m.key != "x:waits" || m.cur().Agent != "x" {
		t.Fatalf("after a refresh: %s %q", m.cur().Agent, m.key)
	}
	// Right goes to the next agent, at its overview.
	m.press("right")
	if m.cur().Agent != "y" || m.key != "" {
		t.Fatalf("after right: %s %q", m.cur().Agent, m.key)
	}
	// Clicking a tab shows its agent.
	m.Update(tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
	if m.cur().Agent != "x" {
		t.Fatalf("after clicking the first tab: %s", m.cur().Agent)
	}
	m.Update(tea.MouseClickMsg{X: 4, Y: 0, Button: tea.MouseLeft})
	if m.cur().Agent != "y" {
		t.Fatalf("after clicking the second tab: %s", m.cur().Agent)
	}

	m.press("+")
	if m.since.Span != 48*time.Hour {
		t.Errorf("span %v after +, want 48h", m.since)
	}
	m.press("-")
	m.press("-")
	if m.since.Span != 12*time.Hour {
		t.Errorf("span %v after - -, want 12h", m.since)
	}
	m.since = format.Since{Span: 5 * time.Hour} // between steps: + goes to the next longer
	if m.press("+"); m.since.Span != 6*time.Hour {
		t.Errorf("span %v after + from 5h, want 6h", m.since)
	}
	// A span changed mid-load loads again when the load is done.
	if !m.loading || !m.again {
		t.Fatalf("loading %v again %v after changing the span mid-load", m.loading, m.again)
	}
	if _, cmd := m.Update(burnLoaded{as: []*usage.Analysis{x, y}, at: now}); cmd == nil || !m.loading || m.again {
		t.Errorf("no second load after the first: loading %v again %v", m.loading, m.again)
	}

	// A terminal too narrow for both columns still draws.
	for _, w := range []int{0, 10, 29} {
		m.width = w
		m.render()
	}
}
