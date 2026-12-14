package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// TestUsageColumns: chats show their take of the weekly limit and their
// context history; u and w hide the columns, and the limit sorts.
func TestUsageColumns(t *testing.T) {
	now := time.Now()
	chat := func(id string) *monitor.Group {
		return &monitor.Group{Key: "claude:" + id, Agent: "claude", Kind: monitor.KindChat, ID: id, Title: "chat " + id}
	}
	evs := []harness.UsageEvent{
		{Session: "a", Time: now.Add(-10 * time.Minute), Model: "sonnet", Output: 1_000_000, Context: 150_000, ContextWindow: 200_000},
		{Session: "b", Time: now.Add(-20 * time.Minute), Model: "sonnet", Output: 3_000_000},
	}
	weekly := harness.Limit{Name: "weekly", Window: usage.Weekly, ResetsAt: now.Add(24 * time.Hour),
		Points: []harness.LimitPoint{{Time: now, UsedPct: 12}}}
	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), opts: Options{Sort: "limit"},
		history: map[string][]float64{}, width: 200, height: 30, showLimit: true, showContext: true,
		usage: usage.Build("claude", evs, []harness.Limit{weekly}, now)}
	m.snap = &monitor.Snapshot{Time: now, NumCPU: 8, Groups: []*monitor.Group{chat("a"), chat("b")}}
	m.refreshView()

	if m.groups[0].ID != "b" || m.groups[0].LimitRate != 9 || m.groups[1].LimitRate != 3 {
		t.Fatalf("sorted by limit: %s %v, %s %v", m.groups[0].ID, m.groups[0].LimitRate, m.groups[1].ID, m.groups[1].LimitRate)
	}
	out := ansi.Strip(m.render())
	for _, want := range []string{"LIMIT/H", "CONTEXT 3H", "claude weekly 12%", "9.0%"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing:\n%s", want, out)
		}
	}
	m.selKey, m.pinned = "claude:a", true
	m.refreshView()
	if info := ansi.Strip(m.usageInfo(m.selected())); !strings.Contains(info, "150.0k of 200.0k in context") || !strings.Contains(info, "3.0% of claude's weekly limit") {
		t.Fatalf("detail %q", info)
	}

	m.key(tea.KeyPressMsg{Code: 'u', Text: "u"})
	m.key(tea.KeyPressMsg{Code: 'w', Text: "w"})
	out = ansi.Strip(m.render())
	if strings.Contains(out, "LIMIT/H") || strings.Contains(out, "CONTEXT 3H") {
		t.Fatalf("columns still shown after u and w:\n%s", out)
	}
}

// Usage, and with it Claude Code's sign-in from the keychain, is read only
// while a column or the sort shows it.
func TestUsageReadOnlyWhenShown(t *testing.T) {
	m := &model{tracker: usage.NewTracker(nil), opts: Options{Sort: "cpu"}}
	if m.usageDue() {
		t.Fatal("usage due with its columns off")
	}
	if m.limitsSummary() != "" {
		t.Fatal("title reads usage with its columns off")
	}
	for _, on := range []func(){func() { m.showLimit = true }, func() { m.showContext = true }, func() { m.opts.Sort = "limit" }} {
		m.showLimit, m.showContext, m.opts.Sort = false, false, "cpu"
		on()
		if !m.usageDue() {
			t.Errorf("usage not due with %+v", m.opts)
		}
	}
}
