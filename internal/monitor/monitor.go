// Package monitor samples the process table, attributes processes to agent
// chats, and turns cumulative counters into rates.
package monitor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/netstat"
	"github.com/inferal-oss/ainspect/internal/proc"
	"github.com/inferal-oss/ainspect/internal/sys"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

// Group kinds.
const (
	KindChat = "chat" // one Claude session or Codex thread
	KindHost = "host" // a process serving several chats (e.g. codex app-server)
	KindApp  = "app"  // a desktop app's own processes
)

// Proc is one process with derived rates.
type Proc struct {
	PID, PPID int
	Name      string
	Exe       string
	Cmd       string
	TTY       string
	Start     time.Time
	Depth     int    // nesting within its group
	Tree      string // box-drawing prefix ("│  ├─ ") for tree rendering

	proc.Usage
	CPUPct                      float64 // percent of one core
	DiskReadRate, DiskWriteRate float64 // bytes/s
	NetIn, NetOut               uint64  // cumulative bytes
	NetInRate, NetOutRate       float64 // bytes/s
	Sched
	Stopped bool // suspended (SIGSTOP)
	// CPUs is the CPU list a pinned process may run on (Linux), "" if any.
	CPUs string
	// Listen lists the TCP ports the process listens on; only read for
	// leftovers of ended chats.
	Listen []int `json:",omitempty"`
}

// Group aggregates the processes belonging to one chat, host or app.
type Group struct {
	Key   string
	Agent string // the harness's name ("claude", "codex", a plugin's)
	Kind  string
	ID    string // session/thread ID, or PID for hosts

	Title     string
	CWD       string
	Status    string // working, waiting, paused, idle or ended
	Model     string
	Tokens    int64
	UpdatedAt time.Time

	// Navigation hints.
	RootPID int // the agent process, or the shared host running the chat
	// RootIsAgent is set when RootPID is the agent itself (Claude, most
	// plugins) rather than a shared host (Codex's app-server).
	RootIsAgent bool
	TTY         string // RootPID's controlling terminal
	Desktop     bool   // shown in a desktop app, named DesktopName
	DesktopName string
	Goto        *harness.Goto // how to bring it to the front, if known
	Transcript  string        // chat transcript path, when known
	// TranscriptFormat is "claude", "codex" or "ainspect".
	TranscriptFormat string

	Procs []*Proc
	// Idle marks a chat with no running processes, kept listed for Linger
	// after it was last seen (Codex threads have no process of their own,
	// so they would otherwise blink out between tool runs).
	Idle bool
	// Inferred marks a chat attributed by working directory only: none of
	// its processes carried the thread ID in a readable form.
	Inferred bool
	// Project is the repository the chat works in (chats only).
	Project Project
	// Subagents the chat spawned, running or recently active.
	Subagents []Subagent
	// ParentKey is the spawning chat's key, for subagents that are chats.
	ParentKey string
	// Ended marks a chat whose agent has exited while processes it started
	// still run. Resume, when known, reopens the chat in a terminal.
	Ended  bool
	Resume []string `json:",omitempty"`

	// LimitUsed and LimitRate are the chat's take of its agent's primary
	// usage limit: percent of it this window, and percent per hour over the
	// last hour. The sampler leaves them zero; whoever has a usage report
	// fills them in.
	LimitUsed float64 `json:",omitempty"`
	LimitRate float64 `json:",omitempty"`
	// Context is the tokens in the chat's context at its latest request,
	// and ContextWindow its model's limit (zero when unknown), filled in
	// the same way.
	Context        int64   `json:",omitempty"`
	ContextWindow  int64   `json:",omitempty"`
	ContextHistory []int64 `json:",omitempty"` // per minute, oldest first

	CPUPct                float64
	Mem                   uint64
	Threads               int
	Stopped               int // processes currently suspended
	DiskReadRate          float64
	DiskWriteRate         float64
	NetInRate, NetOutRate float64
	Sched
}

// Snapshot is the result of one sampling pass.
type Snapshot struct {
	Time     time.Time
	Interval time.Duration // since the previous sample; 0 on the first
	Groups   []*Group
	// Others are the largest processes of this user that belong to no
	// agent, so a memory emergency can name its cause even when it isn't
	// an agent.
	Others []*Proc

	NumCPU     int
	SysCPUPct  float64 // whole machine, 0..100
	SysMem     sys.Memory
	Pressure   sys.Pressure
	NetEnabled bool
	SchedCaps  proc.SchedCaps
	NetErr     error `json:"-"`
}

// Totals sums resource use across all groups.
func (s *Snapshot) Totals() (g Group) {
	for _, x := range s.Groups {
		g.CPUPct += x.CPUPct
		g.Mem += x.Mem
		g.Threads += x.Threads
		g.DiskReadRate += x.DiskReadRate
		g.DiskWriteRate += x.DiskWriteRate
		g.NetInRate += x.NetInRate
		g.NetOutRate += x.NetOutRate
	}
	return g
}

// NumProcs counts processes across all groups.
func (s *Snapshot) NumProcs() int {
	n := 0
	for _, x := range s.Groups {
		n += len(x.Procs)
	}
	return n
}

// SortKeys lists the accepted sort keys, in TUI cycling order.
var SortKeys = []string{"cpu", "mem", "disk", "net", "procs", "recent", "state", "limit", "context"}

type prevSample struct {
	usage  proc.Usage
	net    netstat.Counters
	hasNet bool // net holds a real reading, not a missing one
}

// cachedDetails pairs a process's details with the command name they were
// read under, so an exec (same PID and start time, new image) is noticed.
type cachedDetails struct {
	name   string
	d      *proc.Details
	failed bool
}

type recentGroup struct {
	g    Group
	seen time.Time
}

// Sampler keeps the state needed to compute rates between samples.
type Sampler struct {
	uid       int
	harnesses []harness.Harness
	byName    map[string]harness.Harness

	details  map[proc.Key]cachedDetails
	projects map[string]Project       // by working directory
	synced   map[string]syncedSession // this sample's live sessions, by key
	recent   map[string]recentGroup   // chats seen lately, for lingering
	ended    map[string]bool          // chats the harness reported ended last sample
	prev     map[proc.Key]prevSample
	prevTime time.Time
	prevCPU  sys.CPUTimes
	scanners map[string]*transcript.Scanner // by transcript path, for tool-run detection
}

type syncedSession struct {
	agent string
	s     harness.Session
}

// NewSampler samples with the built-in harnesses and discovered plugins.
func NewSampler() *Sampler { return NewSamplerWith(all.Default()) }

// NewSamplerWith samples with the given harnesses.
func NewSamplerWith(hs []harness.Harness) *Sampler {
	s := &Sampler{
		uid:       os.Getuid(),
		harnesses: hs,
		byName:    map[string]harness.Harness{},
		details:   map[proc.Key]cachedDetails{},
		projects:  map[string]Project{},
		recent:    map[string]recentGroup{},
		ended:     map[string]bool{},
		prev:      map[proc.Key]prevSample{},
	}
	for _, h := range hs {
		s.byName[h.Name()] = h
		for _, k := range h.SessionEnv() {
			proc.EnvKeys[k] = true // keep it when reading process details
		}
	}
	return s
}

type owner struct {
	key   string
	agent string
	kind  string
	id    string
	host  *harness.Host
	pid   int
	// rootIsAgent: pid is the agent's own process (a session root).
	rootIsAgent bool
	// inferred marks an owner guessed from the working directory rather
	// than known from the environment or process tree.
	inferred bool
}

// Sample takes one snapshot.
// workingWindow is how long a chat may go without writing to its session
// file before it counts as waiting for input, and how recent a tool call
// must be to count as in flight without a process behind it.
const workingWindow = 2 * time.Minute

// chatState classifies a live chat. A readable transcript answers
// directly: a tool run in flight means working, and so does a turn in
// progress — the harness says so with its turn events, or the last entry
// is a user message or tool result the agent has not answered with prose
// yet. A finished turn means the harness waits for input: assistant prose
// last with nothing open, or a turn-end event. Without a transcript to
// read, the session file's age and the process table are the evidence.
func chatState(g *Group, now time.Time, run bool, st transcript.ScanState) string {
	if g.Stopped > 0 {
		return "paused"
	}
	if run {
		return "working"
	}
	switch st.Turn {
	case "start":
		return "working"
	case "end":
		return "waiting"
	}
	switch st.Last {
	case transcript.User, transcript.Result, transcript.Reasoning:
		return "working"
	case transcript.Assistant:
		return "waiting"
	}
	if g.UpdatedAt.IsZero() || now.Sub(g.UpdatedAt) < workingWindow {
		return "working"
	}
	return "waiting"
}

// toolRun reports whether a tool run is in flight: a tool call made
// within the window, or an open call with a process or subagent of the
// chat's own behind it — a long build is still running, while an
// interrupted call was killed and the agent moved on. It also returns
// what the transcript says about the turn, which may answer on its own.
func (s *Sampler) toolRun(g *Group, now time.Time) (bool, transcript.ScanState) {
	if g.Transcript != "" {
		if s.scanners == nil {
			s.scanners = map[string]*transcript.Scanner{}
		}
		sc := s.scanners[g.Transcript]
		if sc == nil {
			var err error
			if sc, err = transcript.Scan(g.TranscriptFormat, g.Transcript); err != nil {
				sc = nil
			} else {
				s.scanners[g.Transcript] = sc
			}
		}
		if sc != nil {
			if st, err := sc.Poll(now, workingWindow); err == nil {
				return st.Recent || (st.Open && (s.hasOwnProc(g) || s.runningSubagent(g, now))), st
			}
		}
	}
	// No transcript to read: the process table and subagents are the evidence.
	return s.hasOwnProc(g) || s.runningSubagent(g, now), transcript.ScanState{}
}

// runningSubagent reports whether one of the chat's subagents is still
// running: its work is the chat's work in flight, and its writes go to a
// file of its own.
func (s *Sampler) runningSubagent(g *Group, now time.Time) bool {
	for _, sa := range g.Subagents {
		if sa.Running && now.Sub(sa.UpdatedAt) < workingWindow {
			return true
		}
	}
	return false
}

// hasOwnProc reports whether the chat has a process of its own other than
// the agent: a tool run, a dev server, anything the chat started. For
// harnesses without a transcript parser this is the only evidence, in both
// directions: a leftover background process keeps the chat working, and a
// turn that ended with a background task reads as waiting even though the
// harness may resume on its own when the task finishes.
func (s *Sampler) hasOwnProc(g *Group) bool {
	for _, p := range g.Procs {
		if p.PID != g.RootPID {
			return true
		}
	}
	return false
}

// pruneScanners drops the readers no live or lingering chat references:
// a session gone for good must not hold its scanner forever.
func (s *Sampler) pruneScanners(live map[string]*Group, lingering []*Group) {
	if len(s.scanners) == 0 {
		return
	}
	inUse := make(map[string]bool, len(live)+len(lingering))
	for _, g := range live {
		if g.Transcript != "" {
			inUse[g.Transcript] = true
		}
	}
	for _, g := range lingering {
		if g.Transcript != "" {
			inUse[g.Transcript] = true
		}
	}
	for p := range s.scanners {
		if !inUse[p] {
			delete(s.scanners, p)
		}
	}
}

func (s *Sampler) Sample(ctx context.Context) (*Snapshot, error) {
	now := time.Now()
	infos, err := proc.List()
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Time: now, NumCPU: runtime.NumCPU(), NetEnabled: netstat.Available(), SchedCaps: proc.Caps()}
	if !s.prevTime.IsZero() {
		snap.Interval = now.Sub(s.prevTime)
	}

	byPID := make(map[int]*proc.Info, len(infos))
	for i := range infos {
		byPID[infos[i].PID] = &infos[i]
	}

	// Details only change on exec, which keeps the PID and start time but
	// changes the command name; fetch once per (instance, name).
	live := make(map[proc.Key]bool, len(infos))
	for i := range infos {
		in := &infos[i]
		k := in.Key()
		live[k] = true
		if in.UID != s.uid {
			continue
		}
		if c, ok := s.details[k]; !ok || c.name != in.Name || c.failed {
			d, err := proc.LoadDetails(in.PID)
			// A failed read (e.g. mid-exec) is retried on the next sample
			// rather than cached for the life of the process.
			s.details[k] = cachedDetails{name: in.Name, d: d, failed: err != nil}
		}
	}
	for k := range s.details {
		if !live[k] {
			delete(s.details, k)
		}
	}
	detailsOf := func(in *proc.Info) *proc.Details { return s.details[in.Key()].d }

	roots := s.sync(ctx, byPID, detailsOf)
	owners := s.attribute(byPID, roots, detailsOf)
	s.inferByCWD(ctx, byPID, owners)

	var netCounters map[int]netstat.Counters
	if snap.NetEnabled {
		netCounters, snap.NetErr = netstat.Read(ctx)
	}

	groups := map[string]*Group{}
	newPrev := make(map[proc.Key]prevSample, len(owners))
	dt := snap.Interval.Seconds()
	for pid, o := range owners {
		in := byPID[pid]
		u, err := proc.ReadUsage(pid)
		if err != nil {
			continue
		}
		d := detailsOf(in)
		p := &Proc{
			PID: pid, PPID: in.PPID, Name: in.Name, Start: in.Start,
			Exe: exeOf(d), Cmd: d.Command(in.Name), TTY: proc.TTYName(in.TTY),
			Usage: u, Stopped: in.Stopped,
		}
		if cpus := proc.Affinity(pid); len(cpus) > 0 && len(cpus) < snap.NumCPU {
			p.CPUs = formatCPUs(cpus)
		}
		if d != nil && d.Exe != "" {
			p.Name = d.Base(in.Name)
		}
		nc, hasNet := netCounters[pid]
		p.NetIn, p.NetOut = nc.In, nc.Out
		k := in.Key()
		prev, hadPrev := s.prev[k]
		if !hasNet && snap.NetErr != nil && prev.hasNet {
			// A failed nettop run says nothing about this process; keep the
			// last reading so the next good one doesn't look like a burst.
			nc, hasNet = prev.net, true
		}
		if hadPrev && dt > 0 {
			p.CPUPct = 100 * (u.CPU - prev.usage.CPU).Seconds() / dt
			p.DiskReadRate = rate(prev.usage.DiskRead, u.DiskRead, dt)
			p.DiskWriteRate = rate(prev.usage.DiskWrite, u.DiskWrite, dt)
			if prev.hasNet && hasNet {
				p.NetInRate = rate(prev.net.In, nc.In, dt)
				p.NetOutRate = rate(prev.net.Out, nc.Out, dt)
			}
			p.Sched = schedRates(prev.usage, u, dt)
		}
		newPrev[k] = prevSample{usage: u, net: nc, hasNet: hasNet}

		g := groups[o.key]
		if g == nil {
			g = newGroup(o)
			g.Inferred = o.inferred
			groups[o.key] = g
		}
		if !o.inferred {
			g.Inferred = false
		} else if g.RootPID == 0 && o.pid != 0 {
			// Several owners can share a key (e.g. a codex thread's hosted
			// processes and a daemonised one); keep whichever knows the root.
			g.RootPID = o.pid
		}
		g.Procs = append(g.Procs, p)
		g.CPUPct += p.CPUPct
		g.Mem += p.Mem
		g.Threads += p.Threads
		if p.Stopped {
			g.Stopped++
		}
		g.DiskReadRate += p.DiskReadRate
		g.DiskWriteRate += p.DiskWriteRate
		g.NetInRate += p.NetInRate
		g.NetOutRate += p.NetOutRate
		g.Sched.add(p.Sched)
	}
	snap.Others = s.others(infos, owners, detailsOf, newPrev, dt)
	s.prev = newPrev
	s.prevTime = now

	s.addIdleSessions(groups)
	s.describe(ctx, groups)
	s.markEnded(groups, byPID)
	linkSubagents(groups, now)
	for _, g := range groups {
		if g.Kind == KindChat {
			g.Project = s.project(g.CWD)
			// Only classify chats the harness has nothing to say about:
			// a registry status (Claude's busy/idle) is exact, and ended
			// and idle groups speak for themselves — the TUI filter and
			// the lingering rules read those.
			if g.Status == "" && !g.Ended && !g.Idle {
				run, st := s.toolRun(g, now)
				g.Status = chatState(g, now, run, st)
			} else if g.Status == "idle" && !g.Ended && !g.Idle {
				// A live chat whose harness reports idle is waiting for
				// input: the registry is exact, and idle is waiting.
				g.Status = "waiting"
			}
		}
		if root := byPID[g.RootPID]; root != nil {
			g.TTY = proc.TTYName(root.TTY)
		}
		if g.Kind == KindChat && !g.Desktop && g.TTY == "" && g.Goto != nil {
			// No terminal, but the harness knows how to show it: a desktop
			// app (Codex threads hosted by its app-server, plugin UIs).
			g.Desktop = true
		}
		orderTree(g)
		snap.Groups = append(snap.Groups, g)
	}
	lingering := s.linger(groups, now)
	snap.Groups = append(snap.Groups, lingering...)
	s.pruneScanners(groups, lingering)
	sort.Slice(snap.Groups, func(i, j int) bool { return snap.Groups[i].CPUPct > snap.Groups[j].CPUPct })

	if c, err := sys.ReadCPU(); err == nil {
		if s.prevCPU.Total > 0 && c.Total > s.prevCPU.Total {
			snap.SysCPUPct = 100 * float64(c.Busy-s.prevCPU.Busy) / float64(c.Total-s.prevCPU.Total)
		}
		s.prevCPU = c
	}
	snap.SysMem, _ = sys.ReadMemory()
	snap.Pressure, _ = sys.ReadPressure()
	return snap, nil
}

// initExes are the init systems a process can be started by or reparented
// to. They are never shells in a chat's chain (see the claim walk in
// attribute).
var initExes = map[string]bool{
	"init":    true,
	"systemd": true,
	"launchd": true,
}

// attribute assigns each relevant process to a chat, host or app.
//
// Precedence, nearest first:
//  1. the process is a live session's own agent process (a root);
//  2. its parent belongs to a chat (nested agents count toward the outer chat);
//  3. it carries a harness's session variable in its environment (this
//     also catches daemonised processes that were reparented to init);
//  4. it is itself a harness's shared host or desktop app;
//  5. otherwise it inherits its parent's host/app attribution, if any.
func (s *Sampler) attribute(byPID map[int]*proc.Info, roots map[int]*owner, detailsOf func(*proc.Info) *proc.Details) map[int]*owner {
	memo := make(map[int]*owner, len(byPID))
	own := map[int]bool{} // owner derived from the process itself, not inherited
	visiting := map[int]bool{}
	var resolve func(pid int) *owner
	resolve = func(pid int) *owner {
		if o, ok := memo[pid]; ok {
			return o
		}
		in := byPID[pid]
		if in == nil || pid <= 1 || visiting[pid] {
			return nil
		}
		visiting[pid] = true
		defer delete(visiting, pid)

		var o *owner
		if r := roots[pid]; r != nil {
			o = r
			own[pid] = true
		}
		var parent *owner
		if o == nil {
			parent = resolve(in.PPID)
			if parent != nil && parent.kind == KindChat {
				o = parent
			}
		}
		if o == nil && in.UID == s.uid {
			if d := detailsOf(in); d != nil {
				if agent, id := s.sessionEnv(d); id != "" {
					o = &owner{key: agent + ":" + id, agent: agent, kind: KindChat, id: id}
					if parent != nil && parent.kind == KindHost && parent.agent == agent {
						// The host running this session anchors navigation.
						o.pid = parent.pid
					}
				} else if agent, h := s.host(in, d); h != nil {
					if h.Kind == harness.KindApp {
						o = &owner{key: "app:" + agent, agent: agent, kind: KindApp, id: agent, host: h}
					} else {
						o = &owner{key: "host:" + itoa(pid), agent: agent, kind: KindHost, id: itoa(pid), host: h, pid: pid}
					}
				}
				own[pid] = o != nil
			}
		}
		if o == nil {
			o = parent
		}
		memo[pid] = o
		return o
	}
	for pid := range byPID {
		resolve(pid)
	}

	// macOS hides the environment of Apple platform binaries (/bin/zsh,
	// /usr/bin/make, …), so the shell a Codex thread ran a command in can
	// look ownerless while the cargo beneath it carries CODEX_THREAD_ID.
	// Claim such ancestors for the chat found below them. Only processes
	// whose environment is unreadable qualify: a readable environment
	// without the chat variable proves a process is not part of that chat,
	// which keeps the user's own shells and terminals out.
	claim := map[int]*owner{}
	conflict := map[int]bool{}
	for pid, o := range memo {
		if o == nil || o.kind != KindChat || !own[pid] || roots[pid] != nil {
			continue
		}
		for a, depth := byPID[pid].PPID, 0; a > 1 && depth < 64; depth++ {
			in := byPID[a]
			if in == nil || own[a] || (memo[a] != nil && memo[a].kind == KindChat) {
				break
			}
			// An ancestor whose image cannot be read is a daemon of
			// its own: dumpable=0 clears /proc/PID/exe along with the
			// environment, and claiming such a process would swallow
			// its whole subtree. An init system is a session root or
			// a reparent target (systemd --user takes in orphans as a
			// subreaper), never a shell in the chat's chain.
			d := detailsOf(in)
			if d == nil || d.Exe == "" || initExes[filepath.Base(d.Exe)] {
				break
			}
			if in.UID == s.uid && !d.EnvHidden {
				break // readable environment: its contents decide
			}
			if c := claim[a]; c != nil && c.key != o.key {
				conflict[a] = true
			} else {
				claim[a] = o
			}
			a = in.PPID
		}
	}
	for a, o := range claim {
		if !conflict[a] {
			memo[a] = o
		}
	}
	// Processes that only inherited an owner follow a parent that is now in
	// a chat (siblings of the process that revealed the chat).
	for changed := len(claim) > 0; changed; {
		changed = false
		for pid, in := range byPID {
			if own[pid] {
				continue
			}
			if p := memo[in.PPID]; p != nil && p.kind == KindChat && (memo[pid] == nil || memo[pid].kind != KindChat) {
				memo[pid] = p
				changed = true
			}
		}
	}

	out := map[int]*owner{}
	for pid, o := range memo {
		if o != nil {
			out[pid] = o
		}
	}
	return out
}

func newGroup(o *owner) *Group {
	g := &Group{Key: o.key, Agent: o.agent, Kind: o.kind, ID: o.id, RootPID: o.pid, RootIsAgent: o.rootIsAgent}
	if o.host != nil {
		g.Title = o.host.Label
		if o.kind == KindHost {
			g.Title += " · pid " + itoa(o.pid)
		}
		g.Desktop = o.kind == KindApp
		g.Goto = o.host.Goto
	}
	return g
}

// OrderTreeForDemo exposes orderTree for synthetic snapshots (the README
// screenshot generator).
func OrderTreeForDemo(g *Group) { orderTree(g) }

// orderTree sorts a group's processes depth-first by parentage.
func orderTree(g *Group) {
	in := make(map[int]*Proc, len(g.Procs))
	for _, p := range g.Procs {
		in[p.PID] = p
	}
	children := map[int][]*Proc{}
	var roots []*Proc
	for _, p := range g.Procs {
		if _, ok := in[p.PPID]; ok && p.PPID != p.PID {
			children[p.PPID] = append(children[p.PPID], p)
		} else {
			roots = append(roots, p)
		}
	}
	byStart := func(ps []*Proc) {
		sort.Slice(ps, func(i, j int) bool { return ps[i].Start.Before(ps[j].Start) })
	}
	byStart(roots)
	out := make([]*Proc, 0, len(g.Procs))
	var walk func(p *Proc, depth int, indent string, last bool)
	walk = func(p *Proc, depth int, indent string, last bool) {
		p.Depth = depth
		childIndent := ""
		if depth > 0 {
			if last {
				p.Tree, childIndent = indent+"└─ ", indent+"   "
			} else {
				p.Tree, childIndent = indent+"├─ ", indent+"│  "
			}
		}
		out = append(out, p)
		cs := children[p.PID]
		byStart(cs)
		for i, c := range cs {
			walk(c, depth+1, childIndent, i == len(cs)-1)
		}
	}
	for _, r := range roots {
		walk(r, 0, "", true)
	}
	g.Procs = out
}

func rate(prev, cur uint64, dt float64) float64 {
	if cur < prev {
		// Counters can go backwards (e.g. nettop dropping closed sockets).
		return 0
	}
	return float64(cur-prev) / dt
}

func exeOf(d *proc.Details) string {
	if d == nil {
		return ""
	}
	return d.Exe
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func itoa(n int) string { return strconv.Itoa(n) }

// Linger is how long a chat stays listed after its last process exits.
const Linger = 3 * time.Minute

// linger records live chats and returns idle placeholders for chats seen
// within Linger that have no processes right now.
func (s *Sampler) linger(live map[string]*Group, now time.Time) []*Group {
	for key, g := range live {
		if g.Kind == KindChat {
			s.recent[key] = recentGroup{g: *g, seen: now}
		}
	}
	var out []*Group
	for key, r := range s.recent {
		if live[key] != nil {
			continue
		}
		if now.Sub(r.seen) > Linger {
			delete(s.recent, key)
			continue
		}
		g := Group{
			Key: r.g.Key, Agent: r.g.Agent, Kind: r.g.Kind, ID: r.g.ID,
			Title: r.g.Title, CWD: r.g.CWD, Model: r.g.Model, Tokens: r.g.Tokens,
			UpdatedAt: r.g.UpdatedAt, RootPID: r.g.RootPID, RootIsAgent: r.g.RootIsAgent, TTY: r.g.TTY,
			Desktop: r.g.Desktop, DesktopName: r.g.DesktopName, Transcript: r.g.Transcript,
			TranscriptFormat: r.g.TranscriptFormat, Goto: r.g.Goto, Subagents: r.g.Subagents,
			Idle: true, Status: "idle", Project: r.g.Project, ParentKey: r.g.ParentKey,
		}
		if g.RootIsAgent || r.g.Ended {
			g.Status = "ended" // the agent process itself is gone
		}
		if g.UpdatedAt.IsZero() || g.UpdatedAt.Before(r.seen) {
			g.UpdatedAt = r.seen
		}
		out = append(out, &g)
	}
	return out
}

func formatCPUs(cpus []int) string {
	var parts []string
	for i := 0; i < len(cpus); {
		j := i
		for j+1 < len(cpus) && cpus[j+1] == cpus[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, itoa(cpus[i])+"-"+itoa(cpus[j]))
		} else {
			parts = append(parts, itoa(cpus[i]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

func (s *Sampler) project(cwd string) Project {
	if p, ok := s.projects[cwd]; ok {
		return p
	}
	p := resolveProject(cwd)
	s.projects[cwd] = p
	return p
}

const maxOthers = 20

// others reads the user's processes that no agent owns and keeps the
// largest by memory. Reading usage for every process costs a few ms.
func (s *Sampler) others(infos []proc.Info, owners map[int]*owner, detailsOf func(*proc.Info) *proc.Details, newPrev map[proc.Key]prevSample, dt float64) []*Proc {
	self := os.Getpid()
	var out []*Proc
	for i := range infos {
		in := &infos[i]
		if in.UID != s.uid || owners[in.PID] != nil || in.PID == self {
			continue
		}
		u, err := proc.ReadUsage(in.PID)
		if err != nil {
			continue
		}
		p := &Proc{PID: in.PID, PPID: in.PPID, Name: in.Name, Start: in.Start, Usage: u, Stopped: in.Stopped}
		k := in.Key()
		if prev, ok := s.prev[k]; ok && dt > 0 {
			p.CPUPct = 100 * (u.CPU - prev.usage.CPU).Seconds() / dt
		}
		newPrev[k] = prevSample{usage: u}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mem > out[j].Mem })
	if len(out) > maxOthers {
		out = out[:maxOthers]
	}
	for _, p := range out {
		if d := detailsOf(&proc.Info{PID: p.PID, Start: p.Start}); d != nil && d.Exe != "" {
			p.Exe, p.Name = d.Exe, d.Base(p.Name)
		}
	}
	return out
}
