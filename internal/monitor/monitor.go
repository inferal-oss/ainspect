// Package monitor samples the process table, attributes processes to agent
// chats, and turns cumulative counters into rates.
package monitor

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strconv"
	"time"

	"github.com/yrashk/ainspect/internal/agents"
	"github.com/yrashk/ainspect/internal/netstat"
	"github.com/yrashk/ainspect/internal/proc"
	"github.com/yrashk/ainspect/internal/sys"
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
	Stopped                     bool    // suspended (SIGSTOP)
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

	Procs []*Proc

	CPUPct                float64
	Mem                   uint64
	Threads               int
	Stopped               int // processes currently suspended
	DiskReadRate          float64
	DiskWriteRate         float64
	NetInRate, NetOutRate float64
}

// Snapshot is the result of one sampling pass.
type Snapshot struct {
	Time     time.Time
	Interval time.Duration // since the previous sample; 0 on the first
	Groups   []*Group

	NumCPU     int
	SysCPUPct  float64 // whole machine, 0..100
	SysMem     sys.Memory
	Pressure   sys.Pressure
	NetEnabled bool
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
	name string
	d    *proc.Details
}

// Sampler keeps the state needed to compute rates between samples.
type Sampler struct {
	uid    int
	claude string
	codex  *agents.CodexStore

	details  map[proc.Key]cachedDetails
	prev     map[proc.Key]prevSample
	prevTime time.Time
	prevCPU  sys.CPUTimes
}

func NewSampler() *Sampler {
	return &Sampler{
		uid:     os.Getuid(),
		claude:  agents.ClaudeDir(),
		codex:   agents.NewCodexStore(agents.CodexDir()),
		details: map[proc.Key]cachedDetails{},
		prev:    map[proc.Key]prevSample{},
	}
}

type owner struct {
	key   string
	agent string
	kind  string
	id    string
	host  *agents.Host
	pid   int
}

// Sample takes one snapshot.
func (s *Sampler) Sample(ctx context.Context) (*Snapshot, error) {
	now := time.Now()
	infos, err := proc.List()
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Time: now, NumCPU: runtime.NumCPU(), NetEnabled: netstat.Available()}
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
		if c, ok := s.details[k]; !ok || c.name != in.Name {
			d, _ := proc.LoadDetails(in.PID)
			s.details[k] = cachedDetails{name: in.Name, d: d}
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
	owners := s.attribute(byPID, claudeByPID, detailsOf)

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
		}
		newPrev[k] = prevSample{usage: u, net: nc, hasNet: hasNet}

		g := groups[o.key]
		if g == nil {
			g = s.newGroup(o, claudeByPID)
			groups[o.key] = g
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
	}
	s.prev = newPrev
	s.prevTime = now

	s.enrichCodex(groups)
	for _, g := range groups {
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
		}
		var parent *owner
		if o == nil {
			parent = resolve(in.PPID)
			if parent != nil && parent.kind == KindChat {
				o = parent
			}
		}
		if o == nil && in.UID == s.uid {
			d := detailsOf(in)
			if d != nil {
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
			}
		}
		if o == nil {
			o = parent
		}
		memo[pid] = o
		return o
	}
	out := map[int]*owner{}
	for pid := range byPID {
		if o := resolve(pid); o != nil {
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
