package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func TestTreeShowsSubagents(t *testing.T) {
	now := time.Now()
	proc := &monitor.Proc{PID: 1, Name: "x"}
	parent := &monitor.Group{Key: "codex:P", Agent: "codex", Kind: monitor.KindChat, ID: "P", Title: "Parent thread", CPUPct: 50, Procs: []*monitor.Proc{proc},
		Subagents: []monitor.Subagent{
			{Subagent: harness.Subagent{ID: "C", Name: "Dirac", Type: "commit_message", UpdatedAt: now, Running: true}, Key: "codex:C"},
			{Subagent: harness.Subagent{ID: "D", Name: "Hubble", Type: "review", UpdatedAt: now.Add(-5 * time.Minute)}},
		}}
	child := &monitor.Group{Key: "codex:C", Agent: "codex", Kind: monitor.KindChat, ID: "C", Title: "child work", CPUPct: 90, ParentKey: "codex:P", Procs: []*monitor.Proc{proc}}
	claude := &monitor.Group{Key: "claude:S", Agent: "claude", Kind: monitor.KindChat, ID: "S", Title: "Claude chat", CPUPct: 10, Procs: []*monitor.Proc{proc},
		Subagents: []monitor.Subagent{
			{Subagent: harness.Subagent{ID: "a1", Name: "code-review", Type: "general-purpose", Description: "/code-review --fix", UpdatedAt: now, Running: true}},
		}}
	other := &monitor.Group{Key: "codex:O", Agent: "codex", Kind: monitor.KindChat, ID: "O", Title: "Other", CPUPct: 70, Procs: []*monitor.Proc{proc}}

	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), opts: Options{Sort: "cpu", ShowHosts: true},
		history: map[string][]float64{}, width: 160, height: 30, tree: true}
	m.snap = &monitor.Snapshot{Time: now, NumCPU: 8, Groups: []*monitor.Group{parent, child, claude, other}}
	m.refreshView()

	var keys []string
	for _, g := range m.groups {
		keys = append(keys, g.Key)
	}
	// By CPU the child (90) would lead; in tree mode it follows its parent.
	if strings.Join(keys, " ") != "codex:O codex:P codex:C claude:S" {
		t.Fatalf("order %v", keys)
	}
	out := ansi.Strip(m.chatsPanel(160, 0, 14))
	if os.Getenv("AINSPECT_DUMP") != "" {
		t.Logf("\n%s", out)
	}
	lines := strings.Split(out, "\n")
	find := func(s string) int {
		for i, l := range lines {
			if strings.Contains(l, s) {
				return i
			}
		}
		t.Fatalf("%q not shown:\n%s", s, out)
		return -1
	}
	p, c, d, cl, sa := find("Parent thread"), find("↳ Dirac (commit_message)"), find("↳ Hubble (review)"), find("Claude chat"), find("↳ code-review (general-purpose)")
	if !(p < c && c < d && d < cl && cl < sa) {
		t.Fatalf("tree layout wrong:\n%s", out)
	}
	if !strings.Contains(lines[sa], "running") || !strings.Contains(lines[d], "done") {
		t.Fatalf("subagent states wrong:\n%s", out)
	}
	// Selection walks the tree: parent → child.
	m.sel, m.selKey, m.pinned = 1, "codex:P", true
	m.move(1)
	if m.selected().Key != "codex:C" {
		t.Fatalf("down from parent selected %s", m.selected().Key)
	}
	// Without tree mode the child is an ordinary top-level row again.
	m.tree = false
	m.refreshView()
	if m.groups[0].Key != "codex:C" {
		t.Fatalf("flat order starts with %s", m.groups[0].Key)
	}
}
