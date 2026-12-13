// Package monitor samples the process table, attributes processes to agent
// chats, and turns cumulative counters into rates.
package monitor

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/agents"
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
}

// Group aggregates the processes belonging to one chat, host or app.
type Group struct {
	Key   string
	Agent string // "claude" or "codex"
	Kind  string
	ID    string // session/thread ID, or PID for hosts

	Title     string
	CWD       string
	Status    string
	Model     string
	Tokens    int64
	UpdatedAt time.Time

	// Navigation hints.
	RootPID       int    // the agent (or hosting codex) process, when known
	TTY           string // RootPID's controlling terminal
	Desktop       bool   // hosted by a desktop app
	HostSessionID string // Claude Desktop's session handle
	Transcript    string // chat transcript (JSONL) path, when known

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
	// ParentKey is the spawning chat's key for a Codex child thread.
	ParentKey string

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
var SortKeys = []string{"cpu", "mem", "disk", "net", "procs", "recent"}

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

type knownClaude struct {
	key proc.Key
	cs  *agents.ClaudeSession
}

type recentGroup struct {
	g    Group
	seen time.Time
}

// Sampler keeps the state needed to compute rates between samples.
type Sampler struct {
	uid    int
	claude string
	codex  *agents.CodexStore

	details map[proc.Key]cachedDetails

	claudeLast map[int]knownClaude      // last good registry entry per live process
	titles     map[string]*claudeTitle  // per Claude session: transcript path and title
	projects   map[string]Project       // by working directory
	subagents  map[string]subagentCache // per chat key
	recent     map[string]recentGroup   // chats seen lately, for lingering
	prev       map[proc.Key]prevSample
	prevTime   time.Time
	prevCPU    sys.CPUTimes
}

func NewSampler() *Sampler {
	return &Sampler{
		uid:        os.Getuid(),
		claude:     agents.ClaudeDir(),
		codex:      agents.NewCodexStore(agents.CodexDir()),
		details:    map[proc.Key]cachedDetails{},
		claudeLast: map[int]knownClaude{},
		titles:     map[string]*claudeTitle{},
		projects:   map[string]Project{},
		subagents:  map[string]subagentCache{},
		recent:     map[string]recentGroup{},
		prev:       map[proc.Key]prevSample{},
	}
}

type owner struct {
	key   string
	agent string
	kind  string
	id    string
	host  *agents.Host
	pid   int
	// inferred marks an owner guessed from the working directory rather
	// than known from the environment or process tree.
	inferred bool
}

// Sample takes one snapshot.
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

	claudeByPID := agents.LoadClaudeSessions(s.claude)
	for pid, cs := range claudeByPID {
		// A registry file left behind by a crashed session must not claim an
		// unrelated process that later reused its PID.
		in := byPID[pid]
		if in == nil || (cs.StartedAtMS > 0 && in.Start.UnixMilli() > cs.StartedAtMS+5000) {
			delete(claudeByPID, pid)
		}
	}
	// Claude rewrites its registry file on every status change; a read that
	// lands mid-write must not make the session vanish for a sample.
	for pid, known := range s.claudeLast {
		in := byPID[pid]
		switch {
		case in == nil || in.Key() != known.key:
			delete(s.claudeLast, pid)
		case claudeByPID[pid] == nil:
			claudeByPID[pid] = known.cs
		}
	}
	for pid, cs := range claudeByPID {
		s.claudeLast[pid] = knownClaude{key: byPID[pid].Key(), cs: cs}
	}
	owners := s.attribute(byPID, claudeByPID, detailsOf)
	s.inferByCWD(byPID, owners)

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
			g = s.newGroup(o, claudeByPID)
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

	s.enrichCodex(groups)
	s.attachSubagents(groups, now)
	for _, g := range groups {
		if g.Kind == KindChat {
			g.Project = s.project(g.CWD)
		}
		if root := byPID[g.RootPID]; root != nil {
			g.TTY = proc.TTYName(root.TTY)
		}
		if g.Agent == "codex" && g.Kind == KindChat {
			// Threads hosted by a codex process without a terminal live in
			// the desktop app.
			g.Desktop = g.TTY == ""
		}
		orderTree(g)
		snap.Groups = append(snap.Groups, g)
	}
	snap.Groups = append(snap.Groups, s.linger(groups, now)...)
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

// attribute assigns each relevant process to a chat, host or app.
//
// Precedence, nearest first:
//  1. the process is a registered Claude Code session;
//  2. its parent belongs to a chat (nested agents count toward the outer chat);
//  3. it carries CODEX_THREAD_ID / CLAUDE_CODE_SESSION_ID in its environment
//     (this also catches daemonised processes that were reparented to init);
//  4. it is itself agent infrastructure (codex app-server, desktop app);
//  5. otherwise it inherits its parent's host/app attribution, if any.
func (s *Sampler) attribute(byPID map[int]*proc.Info, claude map[int]*agents.ClaudeSession, detailsOf func(*proc.Info) *proc.Details) map[int]*owner {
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
		if cs := claude[pid]; cs != nil {
			o = &owner{key: "claude:" + cs.SessionID, agent: "claude", kind: KindChat, id: cs.SessionID, pid: pid}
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
				if id := d.Env["CODEX_THREAD_ID"]; id != "" {
					o = &owner{key: "codex:" + id, agent: "codex", kind: KindChat, id: id}
					if parent != nil && parent.kind == KindHost && parent.agent == "codex" {
						// The codex process hosting this thread anchors navigation.
						o.pid = parent.pid
					}
				} else if id := d.Env["CLAUDE_CODE_SESSION_ID"]; id != "" {
					o = &owner{key: "claude:" + id, agent: "claude", kind: KindChat, id: id}
				} else if h := agents.ClassifyHost(d.Exe, d.Args); h != nil {
					if h.Kind == KindApp {
						o = &owner{key: "app:" + h.Agent, agent: h.Agent, kind: KindApp, id: h.Agent, host: h}
					} else {
						o = &owner{key: "host:" + itoa(pid), agent: h.Agent, kind: KindHost, id: itoa(pid), host: h, pid: pid}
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
		if o == nil || o.kind != KindChat || !own[pid] || claude[pid] != nil {
			continue
		}
		for a, depth := byPID[pid].PPID, 0; a > 1 && depth < 64; depth++ {
			in := byPID[a]
			if in == nil || own[a] || (memo[a] != nil && memo[a].kind == KindChat) {
				break
			}
			if d := detailsOf(in); in.UID == s.uid && d != nil && !d.EnvHidden {
				break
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

func (s *Sampler) newGroup(o *owner, claude map[int]*agents.ClaudeSession) *Group {
	g := &Group{Key: o.key, Agent: o.agent, Kind: o.kind, ID: o.id, RootPID: o.pid}
	if o.host != nil {
		g.Title = o.host.Label
		if o.kind == KindHost {
			g.Title += " · pid " + itoa(o.pid)
		}
		g.Desktop = o.kind == KindApp
		return g
	}
	if o.agent == "claude" {
		var cs *agents.ClaudeSession
		if o.pid != 0 {
			cs = claude[o.pid]
		} else {
			for _, c := range claude {
				if c.SessionID == o.id {
					cs = c
					break
				}
			}
		}
		if cs != nil {
			g.RootPID = cs.PID
			g.Title = cs.Name
			if cs.NameSource != "user" {
				// The registry name is only derived from the directory; the
				// transcript has the user's rename or the generated title.
				if t := s.claudeTitle(cs.SessionID); t != "" {
					g.Title = t
				}
			}
			if t := s.titles[cs.SessionID]; t != nil {
				g.Transcript = t.path
			}
			g.CWD = cs.CWD
			g.Status = cs.Status
			g.UpdatedAt = cs.UpdatedAt()
			g.Desktop = cs.IsDesktop()
			g.HostSessionID = cs.HostSessionID
		} else {
			g.Status = "orphaned"
		}
	}
	return g
}

func (s *Sampler) enrichCodex(groups map[string]*Group) {
	var ids []string
	for _, g := range groups {
		if g.Agent == "codex" && g.Kind == KindChat {
			ids = append(ids, g.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	threads := s.codex.Threads(ids)
	for _, g := range groups {
		if g.Agent != "codex" || g.Kind != KindChat {
			continue
		}
		t := threads[g.ID]
		if t == nil {
			continue
		}
		g.Title, g.CWD, g.Model, g.Tokens, g.UpdatedAt = t.Title, t.CWD, t.Model, t.Tokens, t.UpdatedAt
		g.Transcript = t.Rollout
	}
	for _, g := range groups {
		if g.Title == "" {
			g.Title = shortID(g.ID)
		}
	}
}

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
			UpdatedAt: r.g.UpdatedAt, RootPID: r.g.RootPID, TTY: r.g.TTY,
			Desktop: r.g.Desktop, HostSessionID: r.g.HostSessionID, Transcript: r.g.Transcript,
			Idle: true, Status: "idle", Project: r.g.Project, ParentKey: r.g.ParentKey,
		}
		if g.Agent == "claude" && g.RootPID != 0 {
			g.Status = "ended" // the agent process itself is gone
		}
		if g.UpdatedAt.IsZero() || g.UpdatedAt.Before(r.seen) {
			g.UpdatedAt = r.seen
		}
		out = append(out, &g)
	}
	return out
}

// inferByCWD attributes Codex tool runs that carry no readable thread ID
// (every process in them is an Apple binary with a hidden environment) to
// the one recently active thread whose working directory contains theirs.
// Only the root of a tool run under a Codex host qualifies, it must have
// started after the thread was created, and the match must be unique.
func (s *Sampler) inferByCWD(byPID map[int]*proc.Info, owners map[int]*owner) {
	var roots []int
	for pid, o := range owners {
		if o.kind == KindHost && o.agent == "codex" && o.pid != pid && byPID[pid].PPID == o.pid {
			roots = append(roots, pid)
		}
	}
	if len(roots) == 0 {
		return
	}
	threads := s.codex.ActiveThreads(15 * time.Minute)
	if len(threads) == 0 {
		return
	}
	home, _ := os.UserHomeDir()
	children := map[int][]int{}
	for pid, in := range byPID {
		children[in.PPID] = append(children[in.PPID], pid)
	}
	for _, r := range roots {
		cwd, err := proc.CWD(r)
		if err != nil || cwd == "/" || cwd == home {
			continue
		}
		var match *agents.CodexThread
		n := 0
		for _, t := range threads {
			if (cwd == t.CWD || strings.HasPrefix(cwd, strings.TrimSuffix(t.CWD, "/")+"/")) &&
				!byPID[r].Start.Before(t.CreatedAt) {
				match = t
				n++
			}
		}
		if n != 1 {
			continue
		}
		host := owners[r]
		o := &owner{key: "codex:" + match.ID, agent: "codex", kind: KindChat, id: match.ID, pid: host.pid, inferred: true}
		var walk func(pid int)
		walk = func(pid int) {
			if owners[pid] != host {
				return
			}
			owners[pid] = o
			for _, c := range children[pid] {
				walk(c)
			}
		}
		walk(r)
	}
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

type claudeTitle struct {
	path    string
	size    int64
	title   string
	checked time.Time
}

// claudeTitle returns a Claude session's best title from its transcript:
// the user's latest rename, else the generated title. It is re-read only
// when the transcript has grown, and at most every 10 seconds.
func (s *Sampler) claudeTitle(sessionID string) string {
	t := s.titles[sessionID]
	if t == nil {
		t = &claudeTitle{path: transcript.ClaudePath(s.claude, sessionID)}
		s.titles[sessionID] = t
	}
	if t.path == "" || time.Since(t.checked) < 10*time.Second {
		return t.title
	}
	t.checked = time.Now()
	fi, err := os.Stat(t.path)
	if err != nil || fi.Size() == t.size {
		return t.title
	}
	t.size = fi.Size()
	custom, ai := transcript.ClaudeTitles(t.path)
	switch {
	case custom != "":
		t.title = custom
	case ai != "":
		t.title = ai
	}
	return t.title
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
