package monitor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// fakeHarness is an in-memory harness for tests.
type fakeHarness struct {
	name      string
	env       []string
	hosts     map[string]*harness.Host // by executable base name
	sessions  []harness.Session        // returned by Sync
	described map[string]harness.Session
	recent    []harness.RecentSession
}

func (f *fakeHarness) Name() string         { return f.name }
func (f *fakeHarness) SessionEnv() []string { return f.env }
func (f *fakeHarness) Host(p harness.Process) *harness.Host {
	return f.hosts[filepath.Base(p.Exe)]
}
func (f *fakeHarness) Sync(context.Context, map[int]harness.Process) []harness.Session {
	return f.sessions
}
func (f *fakeHarness) Describe(_ context.Context, ids []string) map[string]harness.Session {
	out := map[string]harness.Session{}
	for _, id := range ids {
		if s, ok := f.described[id]; ok {
			out[id] = s
		}
	}
	return out
}

// processTable builds infos and details for attribution tests.
type processTable struct {
	infos   map[int]*proc.Info
	details map[int]*proc.Details
}

func newTable() *processTable {
	return &processTable{infos: map[int]*proc.Info{}, details: map[int]*proc.Details{}}
}

func (t *processTable) add(pid, ppid int, exe string, hidden bool, env map[string]string) {
	t.infos[pid] = &proc.Info{PID: pid, PPID: ppid, UID: os.Getuid(), Name: filepath.Base(exe)}
	t.details[pid] = &proc.Details{Exe: exe, Args: []string{exe}, Env: env, EnvHidden: hidden}
}

func (t *processTable) detailsOf(in *proc.Info) *proc.Details { return t.details[in.PID] }

// attribute runs sync and attribution over the table, returning owner keys.
func attribute(s *Sampler, t *processTable) map[int]string {
	roots := s.sync(context.Background(), t.infos, t.detailsOf)
	owners := s.attribute(t.infos, roots, t.detailsOf)
	out := map[int]string{}
	for pid, o := range owners {
		out[pid] = o.key
	}
	return out
}

// Harnesses shaped like the built-in ones: one whose sessions are agent
// processes (Claude-like) and one whose sessions run in a shared host
// (Codex-like).
func rootHarness(sessions ...harness.Session) *fakeHarness {
	return &fakeHarness{name: "rooty", env: []string{"ROOTY_SESSION"}, sessions: sessions}
}

func hostHarness() *fakeHarness {
	return &fakeHarness{name: "hosty", env: []string{"HOSTY_THREAD"},
		hosts: map[string]*harness.Host{"hosty-server": {Kind: harness.KindHost, Label: "hosty server"}}}
}

func TestAttributeThroughHiddenEnvironments(t *testing.T) {
	tab := newTable()
	visible := map[string]string{} // readable env without session variables
	// Shared host → /bin/zsh (hidden) → cargo (thread T) + sleep (hidden).
	tab.add(10, 1, "/opt/hosty/hosty-server", false, visible)
	tab.add(11, 10, "/bin/zsh", true, nil)
	tab.add(12, 11, "/opt/homebrew/bin/cargo", false, map[string]string{"HOSTY_THREAD": "T"})
	tab.add(13, 11, "/bin/sleep", true, nil)
	// A command whose children belong to two threads stays with the host.
	tab.add(40, 10, "/bin/zsh", true, nil)
	tab.add(41, 40, "/opt/homebrew/bin/node", false, map[string]string{"HOSTY_THREAD": "T1"})
	tab.add(42, 40, "/opt/homebrew/bin/node", false, map[string]string{"HOSTY_THREAD": "T2"})
	// An agent in a terminal: ghostty → login (hidden) → fish (visible) → agent.
	tab.add(20, 1, "/Applications/Ghostty.app/Contents/MacOS/ghostty", false, visible)
	tab.add(21, 20, "/usr/bin/login", true, nil)
	tab.add(22, 21, "/opt/homebrew/bin/fish", false, visible)
	tab.add(23, 22, "/opt/homebrew/bin/rooty", false, map[string]string{})
	tab.add(24, 23, "/bin/zsh", true, nil)
	tab.add(25, 24, "/opt/homebrew/bin/cargo", false, map[string]string{"ROOTY_SESSION": "S"})
	// A detached workload: orphaned hidden shell, visible child.
	tab.add(30, 1, "/bin/zsh", true, nil)
	tab.add(31, 30, "/opt/homebrew/bin/cargo", false, map[string]string{"ROOTY_SESSION": "S"})

	s := NewSamplerWith([]harness.Harness{rootHarness(harness.Session{ID: "S", RootPID: 23}), hostHarness()})
	got := attribute(s, tab)
	want := map[int]string{
		10: "host:10", 11: "hosty:T", 12: "hosty:T", 13: "hosty:T",
		40: "host:10", 41: "hosty:T1", 42: "hosty:T2",
		20: "", 21: "", 22: "", 23: "rooty:S", 24: "rooty:S", 25: "rooty:S",
		30: "rooty:S", 31: "rooty:S",
	}
	for pid, w := range want {
		if got[pid] != w {
			t.Errorf("pid %d (%s): owner %q, want %q", pid, tab.infos[pid].Name, got[pid], w)
		}
	}
}

func TestSessionsAreDescribedAndListed(t *testing.T) {
	tab := newTable()
	tab.add(50, 1, "/opt/rooty/bin/rooty", false, map[string]string{})
	tab.add(51, 50, "/opt/homebrew/bin/cargo", false, map[string]string{})
	tab.add(60, 1, "/opt/homebrew/bin/python3", false, map[string]string{"ROOTY_SESSION": "detached"})

	root := rootHarness(
		harness.Session{ID: "live", RootPID: 50},
		harness.Session{ID: "waiting", ListIdle: true}, // no processes, but listed
		harness.Session{ID: "gone"},                    // no processes, not listed
	)
	root.described = map[string]harness.Session{
		"live": {ID: "live", Title: "Fix the build", Model: "m1", Goto: &harness.Goto{URL: "rooty://live"},
			Subagents: []harness.Subagent{{ID: "helper", Name: "tester", Running: true}}},
		"waiting": {ID: "waiting", Title: "Waiting for review", Status: "idle"},
	}
	s := NewSamplerWith([]harness.Harness{root})
	roots := s.sync(context.Background(), tab.infos, tab.detailsOf)
	owners := s.attribute(tab.infos, roots, tab.detailsOf)
	groups := map[string]*Group{}
	for _, o := range owners {
		if groups[o.key] == nil {
			groups[o.key] = newGroup(o)
		}
	}
	s.addIdleSessions(groups)
	s.describe(context.Background(), groups)
	linkSubagents(groups, time.Now())

	live := groups["rooty:live"]
	if live == nil || live.Title != "Fix the build" || !live.RootIsAgent || live.RootPID != 50 ||
		live.Goto.URL != "rooty://live" || len(live.Subagents) != 1 {
		t.Fatalf("live session %+v", live)
	}
	if g := groups["rooty:waiting"]; g == nil || !g.Idle || g.Title != "Waiting for review" {
		t.Fatalf("idle session %+v", g)
	}
	if groups["rooty:gone"] != nil {
		t.Fatal("listed a session that asked not to be")
	}
	// Known only from its environment; Describe knows nothing: defaults.
	if g := groups["rooty:detached"]; g == nil || g.Title != "detached" || g.RootIsAgent {
		t.Fatalf("env-only session %+v", g)
	}
}

func TestHostsAnchorTheirSessions(t *testing.T) {
	tab := newTable()
	tab.add(70, 1, "/opt/hosty/hosty-server", false, map[string]string{})
	tab.add(71, 70, "/opt/homebrew/bin/node", false, map[string]string{"HOSTY_THREAD": "T"})
	s := NewSamplerWith([]harness.Harness{hostHarness()})
	roots := s.sync(context.Background(), tab.infos, tab.detailsOf)
	owners := s.attribute(tab.infos, roots, tab.detailsOf)
	if o := owners[70]; o.kind != KindHost || o.host.Label != "hosty server" {
		t.Fatalf("host %+v", o)
	}
	// A session found inside a host is navigated through that host, and
	// the host is not the agent itself.
	if o := owners[71]; o.key != "hosty:T" || o.pid != 70 || o.rootIsAgent {
		t.Fatalf("hosted session %+v", o)
	}
}

type resumeHarness struct{ *fakeHarness }

func (resumeHarness) ResumeCommand(id string) []string { return []string{"rooty", "--resume", id} }

// TestEndedChats: a chat the harness reports ended is only marked so on
// the second sample in a row, never while a live host anchors it, and
// gets its resume command.
func TestEndedChats(t *testing.T) {
	h := resumeHarness{rootHarness()}
	h.described = map[string]harness.Session{"gone": {ID: "gone", Ended: true}, "hosted": {ID: "hosted", Ended: true}}
	s := NewSamplerWith([]harness.Harness{h})
	byPID := map[int]*proc.Info{70: {PID: 70}}
	groups := func() map[string]*Group {
		gs := map[string]*Group{
			"rooty:gone":   {Key: "rooty:gone", Agent: "rooty", Kind: KindChat, ID: "gone", Procs: []*Proc{{PID: 80}}},
			"rooty:hosted": {Key: "rooty:hosted", Agent: "rooty", Kind: KindChat, ID: "hosted", RootPID: 70, Procs: []*Proc{{PID: 81}}},
		}
		s.describe(context.Background(), gs)
		s.markEnded(gs, byPID)
		return gs
	}
	if g := groups()["rooty:gone"]; g.Ended {
		t.Fatal("ended on the first report")
	}
	gs := groups()
	if g := gs["rooty:gone"]; !g.Ended || g.Status != "ended" || len(g.Resume) != 3 || g.Resume[2] != "gone" {
		t.Fatalf("ended chat %+v", g)
	}
	if g := gs["rooty:hosted"]; g.Ended {
		t.Fatal("a chat anchored to a live host is not ended")
	}
}

// TestEndedWhenNoAgentIsAlive: for a harness that can't say which sessions
// are live, a chat known only from its session variable has ended once no
// process of that harness is alive at all, never while one is.
func TestEndedWhenNoAgentIsAlive(t *testing.T) {
	s := NewSamplerWith([]harness.Harness{hostHarness()})
	leftover := func() *Group {
		return &Group{Key: "hosty:T", Agent: "hosty", Kind: KindChat, ID: "T", Procs: []*Proc{{PID: 90}}}
	}
	host := &Group{Key: "host:70", Agent: "hosty", Kind: KindHost, ID: "70", Procs: []*Proc{{PID: 70}}}
	for i := 0; i < 2; i++ {
		gs := map[string]*Group{"hosty:T": leftover(), "host:70": host}
		s.markEnded(gs, map[int]*proc.Info{})
		if gs["hosty:T"].Ended {
			t.Fatal("ended while an agent process of the harness is alive")
		}
	}
	var g *Group
	for i := 0; i < 2; i++ {
		g = leftover()
		s.markEnded(map[string]*Group{"hosty:T": g}, map[int]*proc.Info{})
	}
	if !g.Ended || g.Status != "ended" {
		t.Fatalf("leftover with no agent alive %+v", g)
	}
}
