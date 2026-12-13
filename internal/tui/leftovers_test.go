package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// TestEndedChatOffersCleanup: an ended chat explains itself in the process
// pane, K asks before ending anything (offering every ended chat too),
// and a live chat's agent can't be picked.
func TestEndedChatOffersCleanup(t *testing.T) {
	now := time.Now()
	ended := func(key, title string, pids ...int) *monitor.Group {
		g := &monitor.Group{Key: key, Agent: "claude", Kind: monitor.KindChat, ID: key[7:], Title: title, Ended: true,
			Status: "ended", UpdatedAt: now.Add(-12 * time.Minute), Resume: []string{"claude", "--resume", key[7:]}}
		for _, pid := range pids {
			g.Procs = append(g.Procs, &monitor.Proc{PID: pid, Name: "node", Start: now})
			g.Mem += 300 << 20
		}
		return g
	}
	a := ended("claude:aaaa", "Dev server chat", 10, 11)
	a.Procs[1].Listen = []int{5173}
	b := ended("claude:bbbb", "Old build", 20)
	live := &monitor.Group{Key: "claude:cccc", Agent: "claude", Kind: monitor.KindChat, ID: "cccc", Title: "Live", CPUPct: 50,
		RootPID: 30, RootIsAgent: true, Procs: []*monitor.Proc{{PID: 30, Name: "claude"}, {PID: 31, PPID: 30, Depth: 1, Name: "cargo"}}}

	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), opts: Options{Sort: "mem", ShowHosts: true},
		history: map[string][]float64{}, width: 140, height: 30}
	m.snap = &monitor.Snapshot{Time: now, NumCPU: 8, Groups: []*monitor.Group{a, b, live}}
	m.refreshView()
	m.noticeEnded(m.snap)
	if !strings.Contains(m.status, "2 ended chats left 3 processes") {
		t.Fatalf("notice %q", m.status)
	}

	m.selKey, m.pinned = a.Key, true
	m.refreshView()
	pane := ansi.Strip(m.detailPanel(140, 0, 12))
	if os.Getenv("AINSPECT_DUMP") != "" {
		t.Logf("\n%s", pane)
	}
	for _, want := range []string{"agent exited", "last active 12m ago", "K ends them", "enter resumes", ":5173"} {
		if !strings.Contains(pane, want) {
			t.Fatalf("%q missing:\n%s", want, pane)
		}
	}

	m.askKill()
	if m.confirm == nil || len(m.confirm.options) != 2 {
		t.Fatalf("ask %+v", m.confirm)
	}
	if f := ansi.Strip(m.footer(140)); !strings.Contains(f, `End the 2 processes "Dev server chat" left behind`) || !strings.Contains(f, "all 2 ended chats (3 procs") {
		t.Fatalf("footer %q", f)
	}
	if cmd := m.confirmKey("esc"); cmd != nil || m.confirm != nil {
		t.Fatal("esc must cancel without acting")
	}

	m.selKey = live.Key
	m.refreshView()
	m.askKill()
	if m.confirm != nil || !strings.Contains(m.status, "still running") {
		t.Fatalf("asked to end a live chat: %q", m.status)
	}
	m.focus, m.procSel = focusProcs, 0
	m.askKill()
	if m.confirm != nil || !strings.Contains(m.status, "agent itself") {
		t.Fatalf("offered to end the agent: %q", m.status)
	}
	m.procSel = 1
	m.askKill()
	if m.confirm == nil || !strings.HasPrefix(m.confirm.question, "End cargo (pid 31") || len(m.confirm.options) != 1 {
		t.Fatalf("tool run ask %+v", m.confirm)
	}
	m.confirm = nil

	// Going to an ended chat asks before resuming it.
	m.focus = focusChats
	if cmd := m.jump(a); cmd != nil || m.confirm == nil || !strings.Contains(m.confirm.question, "Resume it in a new tab (claude --resume aaaa)") {
		t.Fatalf("resumed without asking: %+v", m.confirm)
	}
	if cmd := m.confirmKey("n"); cmd != nil {
		t.Fatal("n must not resume")
	}
}

// TestEndedWithoutProcessesHidden: an ended chat with nothing left running
// is hidden until e shows it; one with leftovers always shows.
func TestEndedWithoutProcessesHidden(t *testing.T) {
	now := time.Now()
	gone := &monitor.Group{Key: "claude:gone", Agent: "claude", Kind: monitor.KindChat, ID: "gone", Title: "Done", Idle: true, Status: "ended"}
	idle := &monitor.Group{Key: "codex:idle", Agent: "codex", Kind: monitor.KindChat, ID: "idle", Title: "Between runs", Idle: true, Status: "idle"}
	left := &monitor.Group{Key: "claude:left", Agent: "claude", Kind: monitor.KindChat, ID: "left", Title: "Leftovers", Ended: true,
		Status: "ended", Procs: []*monitor.Proc{{PID: 1, Name: "node"}}}
	m := &model{guard: guardian.New(guardian.DefaultPolicy(), guardian.System{}, nil), opts: Options{Sort: "cpu", ShowHosts: true},
		history: map[string][]float64{}, width: 140, height: 30}
	m.snap = &monitor.Snapshot{Time: now, NumCPU: 8, Groups: []*monitor.Group{gone, idle, left}}
	m.refreshView()
	if len(m.groups) != 2 || m.groupByKey("claude:gone") >= 0 || m.hiddenEnded != 1 {
		t.Fatalf("shown %d, hidden %d", len(m.groups), m.hiddenEnded)
	}
	if out := ansi.Strip(m.chatsPanel(140, 0, 10)); !strings.Contains(out, "1 ended hidden (e)") {
		t.Fatalf("no hint:\n%s", out)
	}
	m.key(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if len(m.groups) != 3 || m.hiddenEnded != 0 {
		t.Fatalf("e didn't show them: %d", len(m.groups))
	}
}
