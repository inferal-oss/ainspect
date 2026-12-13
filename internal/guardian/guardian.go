// Package guardian watches for agent workloads pushing the machine toward a
// memory or CPU freeze and steps in early: it deprioritizes, then pauses,
// the tool runs responsible, notifies the user, and logs every step so the
// interventions can be reviewed and undone.
package guardian

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/sys"
)

// Level is how close the machine is to freezing.
type Level int

const (
	LevelOK       Level = iota
	LevelElevated       // worth knowing about; no action
	LevelHigh           // deprioritize the growth
	LevelCritical       // pause the growth
)

func (l Level) String() string {
	return [...]string{"ok", "elevated", "high", "critical"}[l]
}

// Policy holds the guardian's thresholds.
type Policy struct {
	// Free-memory thresholds, in percent of memory the kernel considers
	// available.
	ElevatedFree, HighFree, CriticalFree float64
	// FloorFree is where the machine is considered frozen; ETAs count down
	// to it.
	FloorFree float64
	// Time-to-floor thresholds, from the recent trend of free memory.
	ElevatedETA, HighETA, CriticalETA time.Duration

	// CPU saturation: machine busy at least CPUBusy percent for CPUSustain,
	// with agents using at least half of the machine.
	CPUBusy    float64
	CPUSustain time.Duration

	Window    time.Duration // trend window
	Cooldown  time.Duration // minimum time between actions
	ExemptFor time.Duration // how long restored processes are left alone
	MinGrowth float64       // bytes/s for a process tree to count as growing
	MinCPU    float64       // percent for a tree to be a CPU target
	// MinPauseMem is the footprint at which, at critical with nothing
	// growing, the largest tool run is paused anyway so the system can
	// page it out without it thrashing back in.
	MinPauseMem uint64
	// MinLeftoverMem is the footprint at which, at high or critical, a
	// tool run left over from an ended chat is paused before anything in a
	// live chat is touched: nobody is waiting on it.
	MinLeftoverMem uint64

	// Recover is how long memory must stay ok before an episode closes and
	// the guardian resumes what it paused and restores what it lowered.
	Recover time.Duration
	// Budget is the most pauses and deprioritizations per hour.
	Budget int
	// StickyFor: a run paused again within this long of being resumed
	// automatically stays paused until the user restores it.
	StickyFor time.Duration
}

// DefaultPolicy is tuned to act while the machine is still responsive.
func DefaultPolicy() Policy {
	return Policy{
		ElevatedFree: 20, HighFree: 12, CriticalFree: 6, FloorFree: 3,
		ElevatedETA: 5 * time.Minute, HighETA: 2 * time.Minute, CriticalETA: 30 * time.Second,
		CPUBusy: 95, CPUSustain: 15 * time.Second,
		Window:    15 * time.Second,
		Cooldown:  5 * time.Second,
		ExemptFor: 10 * time.Minute,
		MinGrowth: 4 << 20,
		MinCPU:    100,

		MinPauseMem:    2 << 30,
		MinLeftoverMem: 256 << 20,

		Recover:   time.Minute,
		Budget:    12,
		StickyFor: 30 * time.Minute,
	}
}

// ProcRef identifies a process instance across PID reuse.
type ProcRef struct {
	PID   int   `json:"pid"`
	Start int64 `json:"start"` // unix microseconds
}

func refOf(p *monitor.Proc) ProcRef { return ProcRef{PID: p.PID, Start: p.Start.UnixMicro()} }

// Intervention is an action the guardian took and has not yet undone.
type Intervention struct {
	ID        string          `json:"id"`
	Action    string          `json:"action"` // "deprioritize" or "pause"
	Target    ProcRef         `json:"target"`
	Name      string          `json:"name"`
	Cmd       string          `json:"cmd,omitempty"`
	Agent     string          `json:"agent"`
	ChatKey   string          `json:"chat_key"`
	ChatTitle string          `json:"chat_title"`
	Since     time.Time       `json:"since"`
	Reason    string          `json:"reason"`
	Procs     []ProcRef       `json:"procs"`
	Priors    []control.Prior `json:"priors,omitempty"`
	// Sticky interventions are not undone automatically when pressure
	// recovers: the run was already resumed once and paused again.
	Sticky bool `json:"sticky,omitempty"`
}

// Event kinds.
const (
	EventLevel        = "level"
	EventNotice       = "notice"
	EventDeprioritize = "deprioritize"
	EventPause        = "pause"
	EventRestore      = "restore"
	EventEnded        = "ended"
	EventRecovered    = "recovered"
	EventError        = "error"
)

// Event is one line of the guardian log.
type Event struct {
	Time         time.Time     `json:"time"`
	Kind         string        `json:"kind"`
	Level        string        `json:"level,omitempty"`
	Message      string        `json:"msg"`
	Intervention *Intervention `json:"intervention,omitempty"`
	Offenders    []Offender    `json:"offenders,omitempty"`
	// History is free memory (percent) across an episode, for "recovered".
	History []float64 `json:"history,omitempty"`
	Err     string    `json:"err,omitempty"`
}

// Status summarises the latest assessment.
type Status struct {
	Level    Level
	FreePct  float64
	ETA      time.Duration // time until FloorFree at the current trend; 0 if not falling
	Kernel   int           // sys.Pressure level
	SwapUsed uint64
	CPUHot   bool
	Reason   string
	// Offenders are the processes driving memory, largest growth first.
	Offenders []Offender
	// Unknown is set when memory pressure couldn't be read: the guardian
	// never acts on unknown evidence.
	Unknown bool
	// Peer describes another guardian on this machine, if one is acting.
	Peer string
}

// Actuator performs the guardian's actions. control provides the real one.
// Process arguments carry start times: an implementation must revalidate
// them immediately before acting, so a reused PID is never signalled.
type Actuator interface {
	Pause(procs []ProcRef) (int, error)
	Resume(procs []ProcRef) (int, error)
	Deprioritize(procs []ProcRef) ([]control.Prior, error)
	Restore(priors []control.Prior) error
	Protected() map[int]bool
	Alive(ProcRef) bool
	Notify(title, body string)
}

// Peer is another guardian on this machine, such as ARM's host guardian.
// ainspect leaves the processes it acts on to it, and leaves level
// notifications to it while it is acting.
type Peer interface {
	// State names the peer and says whether it is acting right now.
	State() (name string, acting bool)
	// Claimed lists the PIDs the peer is acting on.
	Claimed() map[int]bool
}

type point struct {
	t time.Time
	v float64
}

// Guardian evaluates snapshots and intervenes when enabled.
type Guardian struct {
	Policy Policy
	// Act enables countermeasures and notifications. When false the
	// guardian still assesses (and logs level changes) but never acts.
	Act bool

	// Peer, if set, is another guardian to coordinate with.
	Peer Peer

	act Actuator
	log *Log

	free        []point
	mem         map[ProcRef][]point
	cpuHotSince time.Time
	status      Status
	active      map[string]*Intervention
	exempt      map[ProcRef]time.Time
	lastAction  time.Time
	events      []Event
	quiet       string // last "not acting" reason logged this episode
	episode     *episode
	okSince     time.Time             // when memory last returned to ok
	applied     []time.Time           // actions in the last hour, for the budget
	resumed     map[ProcRef]time.Time // runs resumed automatically, by root
}

const maxEvents = 500

// New creates a guardian. If log is non-nil, earlier events and still-live
// interventions are loaded from it.
func New(policy Policy, act Actuator, log *Log) *Guardian {
	g := &Guardian{
		Policy:  policy,
		act:     act,
		log:     log,
		mem:     map[ProcRef][]point{},
		active:  map[string]*Intervention{},
		exempt:  map[ProcRef]time.Time{},
		resumed: map[ProcRef]time.Time{},
	}
	if log != nil {
		events, active, _ := log.Replay(maxEvents)
		g.events = events
		for _, iv := range active {
			g.active[iv.ID] = iv
		}
	}
	return g
}

// Status returns the latest assessment.
func (g *Guardian) Status() Status { return g.status }

// Events returns recent events, oldest first.
func (g *Guardian) Events() []Event { return g.events }

// Interventions returns active interventions, newest first.
func (g *Guardian) Interventions() []*Intervention {
	out := make([]*Intervention, 0, len(g.active))
	for _, iv := range g.active {
		out = append(out, iv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.After(out[j].Since) })
	return out
}

// InterventionFor returns the active intervention covering a process, if any.
func (g *Guardian) InterventionFor(p *monitor.Proc) *Intervention {
	ref := refOf(p)
	for _, iv := range g.active {
		for _, r := range iv.Procs {
			if r == ref {
				return iv
			}
		}
	}
	return nil
}

func (g *Guardian) emit(e Event) Event {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	g.events = append(g.events, e)
	if len(g.events) > maxEvents {
		g.events = g.events[len(g.events)-maxEvents:]
	}
	if g.log != nil {
		_ = g.log.Append(e)
	}
	return e
}

// Observe assesses a snapshot and, when Act is set, intervenes. It returns
// the events produced.
func (g *Guardian) Observe(snap *monitor.Snapshot) []Event {
	now := snap.Time
	var out []Event
	g.track(snap)
	out = append(out, g.reap(snap)...)

	prev := g.status.Level
	g.status = g.assess(snap)
	g.status.Offenders = g.offenders(snap)
	peerActing := false
	if g.Peer != nil {
		if name, acting := g.Peer.State(); acting {
			g.status.Peer, peerActing = name, true
		}
	}
	st := g.status
	if st.Level != prev {
		msg := fmt.Sprintf("memory %s: %s", st.Level, st.Reason)
		var offs []Offender
		if st.Level >= LevelElevated {
			offs = st.Offenders
			if s := offenderSummary(offs); s != "" {
				msg += " — " + s
			}
		}
		out = append(out, g.emit(Event{Time: now, Kind: EventLevel, Level: st.Level.String(), Message: msg, Offenders: offs}))
		// While a peer guardian acts it notifies about pressure itself.
		if st.Level > prev && st.Level >= LevelElevated && g.Act && !peerActing {
			body := st.Reason
			if len(st.Offenders) > 0 {
				body = "Top: " + st.Offenders[0].String() + " — " + st.Reason
			}
			g.act.Notify("ainspect guardian: memory "+st.Level.String(), body)
		}
		if st.Level < LevelHigh {
			g.quiet = ""
		}
	}
	out = append(out, g.trackEpisode(now, prev)...)

	acted := false
	if g.Act && !st.Unknown && now.Sub(g.lastAction) >= g.Policy.Cooldown && g.budgetLeft(now) > 0 {
		if e, ok := g.intervene(snap); ok {
			g.lastAction = now
			out = append(out, e)
			acted = e.Kind == EventPause || e.Kind == EventDeprioritize
			if acted {
				g.applied = append(g.applied, now)
				if g.episode != nil {
					g.episode.actions = append(g.episode.actions, e.Message)
				}
			}
		}
	}
	// At high or critical, never stay silent about not acting.
	if !acted && st.Level >= LevelHigh {
		if e, ok := g.explainQuiet(snap); ok {
			out = append(out, e)
		}
	}
	return out
}

// episode is one stretch of elevated pressure, for the recovery summary.
type episode struct {
	start     time.Time
	peak      Level
	offenders []Offender // as of the peak
	actions   []string
	free      []float64 // free memory, every sample
}

func (g *Guardian) trackEpisode(now time.Time, prev Level) []Event {
	st := g.status
	switch {
	case st.Unknown:
		return nil // unknown evidence neither escalates nor recovers
	case st.Level >= LevelElevated && g.episode == nil:
		g.okSince = time.Time{}
		g.episode = &episode{start: now, peak: st.Level, offenders: st.Offenders, free: []float64{st.FreePct}}
	case st.Level >= LevelElevated:
		g.okSince = time.Time{}
		g.episode.free = append(g.episode.free, st.FreePct)
		if st.Level > g.episode.peak {
			g.episode.peak, g.episode.offenders = st.Level, st.Offenders
		}
	case st.Level == LevelOK && g.episode != nil:
		// Close only after memory stays ok for Recover, so a brief dip
		// doesn't resume what was paused.
		g.episode.free = append(g.episode.free, st.FreePct)
		if g.okSince.IsZero() {
			g.okSince = now
		}
		if now.Sub(g.okSince) < g.Policy.Recover {
			return nil
		}
		ep := g.episode
		g.episode = nil
		undone := g.undoEpisode(ep, now)
		hist := downsampleMin(append(ep.free, st.FreePct), historyPoints)
		msg := fmt.Sprintf("memory back to ok after %s (peak %s; free memory %s, low %.0f%%)",
			roundDur(now.Sub(ep.start)), ep.peak, Sparkline(hist), minOf(hist))
		if len(ep.actions) > 0 {
			msg += "; guardian " + strings.Join(ep.actions, "; ")
		} else {
			msg += "; guardian took no action"
		}
		if len(undone) > 0 {
			msg += "; now " + strings.Join(undone, "; ")
		}
		if s := offenderSummary(ep.offenders); s != "" {
			msg += " — at peak, " + s
		}
		return []Event{g.emit(Event{Time: now, Kind: EventRecovered, Level: st.Level.String(), Message: msg,
			Offenders: ep.offenders, History: hist})}
	}
	return nil
}

// explainQuiet logs, once per reason per episode, why the guardian is not
// acting while pressure is high.
func (g *Guardian) explainQuiet(snap *monitor.Snapshot) (Event, bool) {
	st := g.status
	var reason string
	switch {
	case !g.Act:
		reason = "guardian is off (watching only); press G in top to let it act"
	case g.budgetLeft(snap.Time) <= 0:
		reason = fmt.Sprintf("the hourly action budget (%d) is used up", g.Policy.Budget)
	case len(st.Offenders) > 0 && st.Offenders[0].Kind != monitor.KindChat:
		reason = "the top grower is not an agent tool run, which the guardian never touches: " + st.Offenders[0].String()
	case len(g.candidates(snap)) == 0 && st.Peer != "":
		reason = st.Peer + " is acting; the agent tool runs it hasn't taken on are protected, exempt or already paused"
	case len(g.candidates(snap)) == 0:
		reason = "no agent tool run it may act on (agents themselves, desktop apps, exempted and already paused runs are left alone)"
	default:
		return Event{}, false // waiting out the cooldown, or nothing growing fast enough yet
	}
	if reason == g.quiet {
		return Event{}, false
	}
	g.quiet = reason
	msg := "memory " + st.Level.String() + ", not acting: " + reason
	if s := offenderSummary(st.Offenders); s != "" && !strings.Contains(reason, st.Offenders[0].String()) {
		msg += " — " + s
	}
	return g.emit(Event{Time: snap.Time, Kind: EventNotice, Level: st.Level.String(), Message: msg, Offenders: st.Offenders}), true
}

// track updates trend histories.
func (g *Guardian) track(snap *monitor.Snapshot) {
	now := snap.Time
	cut := now.Add(-g.Policy.Window)
	g.free = trim(append(g.free, point{now, snap.Pressure.FreePct}), cut)

	seen := map[ProcRef]bool{}
	for _, grp := range snap.Groups {
		for _, p := range grp.Procs {
			r := refOf(p)
			seen[r] = true
			g.mem[r] = trim(append(g.mem[r], point{now, float64(p.Mem)}), cut)
		}
	}
	for _, p := range snap.Others {
		r := refOf(p)
		seen[r] = true
		g.mem[r] = trim(append(g.mem[r], point{now, float64(p.Mem)}), cut)
	}
	for r := range g.mem {
		if !seen[r] {
			delete(g.mem, r)
		}
	}
	for r, until := range g.exempt {
		if now.After(until) {
			delete(g.exempt, r)
		}
	}

	busy := snap.SysCPUPct >= g.Policy.CPUBusy
	agents := 0.0
	for _, grp := range snap.Groups {
		agents += grp.CPUPct
	}
	if busy && agents >= 50*float64(max(snap.NumCPU, 1)) {
		if g.cpuHotSince.IsZero() {
			g.cpuHotSince = now
		}
	} else {
		g.cpuHotSince = time.Time{}
	}
}

// reap drops interventions whose processes have all exited.
func (g *Guardian) reap(snap *monitor.Snapshot) []Event {
	if len(g.active) == 0 {
		return nil
	}
	alive := map[ProcRef]bool{}
	for _, grp := range snap.Groups {
		for _, p := range grp.Procs {
			alive[refOf(p)] = true
		}
	}
	var out []Event
	for id, iv := range g.active {
		any := false
		for _, r := range iv.Procs {
			if alive[r] {
				any = true
				break
			}
		}
		if !any {
			delete(g.active, id)
			out = append(out, g.emit(Event{Time: snap.Time, Kind: EventEnded, Intervention: iv,
				Message: fmt.Sprintf("%s (pid %d) exited while %s", iv.Name, iv.Target.PID, actionPast(iv.Action))}))
		}
	}
	return out
}

func (g *Guardian) assess(snap *monitor.Snapshot) Status {
	p := g.Policy
	pr := snap.Pressure
	st := Status{FreePct: pr.FreePct, Kernel: pr.Level, SwapUsed: pr.SwapUsed}
	if !pr.Known {
		st.Unknown, st.Level, st.Reason = true, g.status.Level, "memory pressure unknown (couldn't be read)"
		return st
	}
	if slope := slopePerSec(g.free); slope < 0 && len(g.free) >= 3 &&
		g.free[len(g.free)-1].t.Sub(g.free[0].t) >= 3*time.Second {
		st.ETA = time.Duration(max(pr.FreePct-p.FloorFree, 0) / -slope * float64(time.Second))
		if st.ETA == 0 {
			st.ETA = time.Nanosecond // already at the floor
		}
		if st.ETA > 24*time.Hour {
			st.ETA = 0 // essentially flat: no meaningful forecast
		}
	}
	st.CPUHot = !g.cpuHotSince.IsZero() && snap.Time.Sub(g.cpuHotSince) >= p.CPUSustain

	eta := func(limit time.Duration) bool { return st.ETA > 0 && st.ETA < limit }
	var why []string
	switch {
	case pr.FreePct <= p.CriticalFree || pr.Level == sys.PressureCritical || eta(p.CriticalETA):
		st.Level = LevelCritical
	case pr.FreePct <= p.HighFree || eta(p.HighETA):
		st.Level = LevelHigh
	case pr.FreePct <= p.ElevatedFree || pr.Level == sys.PressureWarn || eta(p.ElevatedETA):
		st.Level = LevelElevated
	}
	why = append(why, fmt.Sprintf("%.0f%% free", pr.FreePct))
	if st.ETA > 0 {
		why = append(why, "~"+roundDur(st.ETA)+" to exhaustion at current rate")
	}
	switch pr.Level {
	case sys.PressureWarn:
		why = append(why, "kernel pressure warn")
	case sys.PressureCritical:
		why = append(why, "kernel pressure critical")
	}
	if pr.SwapUsed > 0 {
		why = append(why, "swap "+format.Bytes(float64(pr.SwapUsed)))
	}
	if st.CPUHot {
		why = append(why, fmt.Sprintf("CPU saturated %.0f%% for %s", snap.SysCPUPct, roundDur(snap.Time.Sub(g.cpuHotSince))))
	}
	st.Reason = joinReasons(why)
	return st
}

// candidate is a tool-run subtree within a chat that the guardian may act on.
type candidate struct {
	group  *monitor.Group
	root   *monitor.Proc
	procs  []*monitor.Proc
	growth float64 // bytes/s over the window
	mem    uint64
	cpu    float64
	ended  bool // left over from a chat whose agent has exited
}

// candidates groups each chat's processes into tool-run subtrees: the
// children of the agent process for Claude, the top-level processes for
// Codex threads. Protected, exempt and already-handled processes are left
// out.
func (g *Guardian) candidates(snap *monitor.Snapshot) []*candidate {
	protected := g.act.Protected()
	var out []*candidate
	for _, grp := range snap.Groups {
		if grp.Kind != monitor.KindChat {
			continue
		}
		toolDepth := 0
		// When the agent itself is the group's root process (Claude, plugin
		// harnesses), its children are the tool runs.
		if len(grp.Procs) > 0 && grp.Procs[0].PID == grp.RootPID && grp.RootIsAgent {
			toolDepth = 1
		}
		var cur *candidate
		for _, p := range grp.Procs {
			if p.Depth < toolDepth {
				continue // the agent itself
			}
			if p.Depth == toolDepth {
				cur = &candidate{group: grp, root: p, ended: grp.Ended}
				out = append(out, cur)
			}
			if cur == nil {
				continue
			}
			cur.procs = append(cur.procs, p)
			cur.growth += slopePerSec(g.mem[refOf(p)])
			cur.mem += p.Mem
			cur.cpu += p.CPUPct
		}
	}
	// Drop subtrees we must not or need not touch, including those a peer
	// guardian is already acting on.
	var claimed map[int]bool
	if g.Peer != nil {
		claimed = g.Peer.Claimed()
	}
	keep := out[:0]
	for _, c := range out {
		ok := !protected[c.root.PID] && !c.root.Stopped
		for _, p := range c.procs {
			r := refOf(p)
			if _, ex := g.exempt[r]; ex || protected[p.PID] || claimed[p.PID] || g.InterventionFor(p) != nil && g.InterventionFor(p).Action == "pause" {
				ok = false
				break
			}
		}
		if ok {
			keep = append(keep, c)
		}
	}
	return keep
}

func (g *Guardian) intervene(snap *monitor.Snapshot) (Event, bool) {
	st := g.status
	cands := g.candidates(snap)
	byGrowth := func() *candidate {
		sort.Slice(cands, func(i, j int) bool { return cands[i].growth > cands[j].growth })
		for _, c := range cands {
			if c.growth >= g.Policy.MinGrowth {
				return c
			}
		}
		return nil
	}
	notDeprioritized := func(c *candidate) bool { return g.InterventionFor(c.root) == nil }

	// Leftovers of ended chats go first: pausing them costs no one any work.
	if st.Level >= LevelHigh {
		sort.Slice(cands, func(i, j int) bool { return cands[i].mem > cands[j].mem })
		for _, c := range cands {
			if c.ended && c.mem >= g.Policy.MinLeftoverMem {
				return g.pause(snap, c, "memory "+st.Level.String()+", left over from an ended chat: "+st.Reason), true
			}
		}
	}
	switch {
	case st.Level == LevelCritical:
		if c := byGrowth(); c != nil {
			return g.pause(snap, c, "memory critical: "+st.Reason), true
		}
		// Nothing growing, but the machine is at the edge: stop the largest
		// tool run so the system can page it out without it thrashing back.
		sort.Slice(cands, func(i, j int) bool { return cands[i].mem > cands[j].mem })
		if len(cands) > 0 && cands[0].mem >= g.Policy.MinPauseMem {
			return g.pause(snap, cands[0], "memory critical, largest agent tool run: "+st.Reason), true
		}
	case st.Level == LevelHigh:
		sort.Slice(cands, func(i, j int) bool { return cands[i].growth > cands[j].growth })
		for _, c := range cands {
			if c.growth >= g.Policy.MinGrowth && notDeprioritized(c) {
				return g.deprioritize(snap, c, "memory high: "+st.Reason), true
			}
		}
	}
	if st.CPUHot {
		// Leftovers of ended chats first, then the heaviest.
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].ended != cands[j].ended {
				return cands[i].ended
			}
			return cands[i].cpu > cands[j].cpu
		})
		for _, c := range cands {
			if c.cpu >= g.Policy.MinCPU && notDeprioritized(c) {
				return g.deprioritize(snap, c, "CPU saturated: "+st.Reason), true
			}
		}
	}
	return Event{}, false
}

func (g *Guardian) newIntervention(snap *monitor.Snapshot, c *candidate, action, reason string) *Intervention {
	iv := &Intervention{
		ID:        fmt.Sprintf("%s-%d-%d", action, c.root.PID, snap.Time.UnixMilli()),
		Action:    action,
		Target:    refOf(c.root),
		Name:      c.root.Name,
		Cmd:       c.root.Name + c.root.Args(),
		Agent:     c.group.Agent,
		ChatKey:   c.group.Key,
		ChatTitle: c.group.Title,
		Since:     snap.Time,
		Reason:    reason,
	}
	for _, p := range c.procs {
		iv.Procs = append(iv.Procs, refOf(p))
	}
	return iv
}

func (g *Guardian) budgetLeft(now time.Time) int {
	keep := g.applied[:0]
	for _, t := range g.applied {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	g.applied = keep
	return g.Policy.Budget - len(keep)
}

func (g *Guardian) pause(snap *monitor.Snapshot, c *candidate, reason string) Event {
	// A paused tree supersedes deprioritizing it.
	if prev := g.InterventionFor(c.root); prev != nil {
		delete(g.active, prev.ID)
	}
	iv := g.newIntervention(snap, c, "pause", reason)
	// A process its owner already stopped stays theirs: it isn't recorded,
	// so resuming the run never resumes a job the user paused.
	iv.Procs = iv.Procs[:0]
	for _, p := range c.procs {
		if !p.Stopped {
			iv.Procs = append(iv.Procs, refOf(p))
		}
	}
	msg := fmt.Sprintf("paused %s (pid %d, %d procs, %s, +%s/s) in %q", c.root.Name, c.root.PID, len(iv.Procs),
		format.Bytes(float64(c.mem)), format.Bytes(c.growth), c.group.Title)
	if t, ok := g.resumed[iv.Target]; ok && snap.Time.Sub(t) < g.Policy.StickyFor {
		iv.Sticky = true
		msg += "; it was resumed once already, so it stays paused until you restore it"
	}
	return g.apply(snap, EventPause, iv, msg, func() error {
		_, err := g.act.Pause(iv.Procs)
		return err
	})
}

func (g *Guardian) deprioritize(snap *monitor.Snapshot, c *candidate, reason string) Event {
	iv := g.newIntervention(snap, c, "deprioritize", reason)
	msg := fmt.Sprintf("deprioritized %s (pid %d, %d procs, %.0f%% cpu, +%s/s) in %q", c.root.Name, c.root.PID,
		len(iv.Procs), c.cpu, format.Bytes(c.growth), c.group.Title)
	return g.apply(snap, EventDeprioritize, iv, msg, func() error {
		priors, err := g.act.Deprioritize(iv.Procs)
		iv.Priors = priors
		return err
	})
}

// apply journals an intervention before acting, so a crash between the
// two can't leave processes paused with no record to undo them; a failed
// action is journaled as an error, which closes it.
func (g *Guardian) apply(snap *monitor.Snapshot, kind string, iv *Intervention, msg string, act func() error) Event {
	e := Event{Time: snap.Time, Kind: kind, Level: g.status.Level.String(), Message: msg, Intervention: iv}
	g.active[iv.ID] = iv
	e = g.emit(e)
	if err := act(); err != nil {
		if kind == EventDeprioritize && len(iv.Priors) > 0 {
			e.Err = err.Error() // partly applied: keep it, to restore later
		} else {
			delete(g.active, iv.ID)
			return g.emit(Event{Time: snap.Time, Kind: EventError, Intervention: iv, Err: err.Error(),
				Message: fmt.Sprintf("could not %s %s (pid %d)", kind, iv.Name, iv.Target.PID)})
		}
	}
	if kind == EventDeprioritize && g.log != nil {
		// Record the priors deprioritizing returned, for an exact restore.
		_ = g.log.Append(Event{Time: snap.Time, Kind: kind, Level: e.Level, Message: msg + " (priorities recorded)", Intervention: iv})
	}
	g.act.Notify("ainspect guardian", msg+" — "+iv.Reason)
	return e
}

// Restore undoes one intervention and exempts its processes for ExemptFor.
// alive reports whether a process instance still exists; restoring skips
// PIDs that have since been reused.
func (g *Guardian) Restore(id string) (Event, error) {
	e, err := g.undo(id, true)
	if err == nil || e.Kind != "" {
		until := time.Now().Add(g.Policy.ExemptFor)
		if iv := e.Intervention; iv != nil {
			for _, r := range iv.Procs {
				g.exempt[r] = until
			}
		}
	}
	return e, err
}

// RestoreAll undoes every active intervention, e.g. when the guardian
// shuts down. Restored processes are not exempted.
func (g *Guardian) RestoreAll(reason string) []Event {
	var out []Event
	for _, iv := range g.Interventions() {
		e, _ := g.undo(iv.ID, false)
		e.Message += " (" + reason + ")"
		out = append(out, e)
	}
	return out
}

// undoEpisode resumes and restores what the guardian did during an episode
// that has now recovered, except sticky pauses. It returns what it undid.
func (g *Guardian) undoEpisode(ep *episode, now time.Time) []string {
	var done []string
	for _, iv := range g.Interventions() {
		if iv.Since.Before(ep.start) || iv.Sticky {
			continue
		}
		e, err := g.undo(iv.ID, false)
		if err != nil && e.Kind == "" {
			continue
		}
		if iv.Action == "pause" {
			g.resumed[iv.Target] = now
			done = append(done, fmt.Sprintf("resumed %s (pid %d)", iv.Name, iv.Target.PID))
		} else {
			done = append(done, fmt.Sprintf("restored priority of %s (pid %d)", iv.Name, iv.Target.PID))
		}
	}
	for r, t := range g.resumed {
		if now.Sub(t) > g.Policy.StickyFor {
			delete(g.resumed, r)
		}
	}
	return done
}

func (g *Guardian) undo(id string, byUser bool) (Event, error) {
	iv := g.active[id]
	if iv == nil {
		return Event{}, fmt.Errorf("no active intervention %q", id)
	}
	var refs []ProcRef
	for _, r := range iv.Procs {
		if g.act.Alive(r) {
			refs = append(refs, r)
		}
	}
	var err error
	switch iv.Action {
	case "pause":
		_, err = g.act.Resume(refs)
	case "deprioritize":
		live := map[int]bool{}
		for _, r := range refs {
			live[r.PID] = true
		}
		var priors []control.Prior
		for _, p := range iv.Priors {
			if live[p.PID] {
				priors = append(priors, p)
			}
		}
		err = g.act.Restore(priors)
	}
	delete(g.active, id)
	verb := "restored"
	if iv.Action == "pause" {
		verb = "resumed"
	}
	msg := fmt.Sprintf("%s %s (pid %d) in %q", verb, iv.Name, iv.Target.PID, iv.ChatTitle)
	if byUser {
		msg += "; left alone for " + roundDur(g.Policy.ExemptFor)
	} else {
		msg += " automatically"
	}
	e := Event{Kind: EventRestore, Intervention: iv, Message: msg}
	if err != nil {
		e.Err = err.Error()
	}
	return g.emit(e), err
}

func actionPast(a string) string {
	if a == "pause" {
		return "paused"
	}
	return "deprioritized"
}

func trim(ps []point, cut time.Time) []point {
	i := 0
	for i < len(ps) && ps[i].t.Before(cut) {
		i++
	}
	return ps[i:]
}

// slopePerSec is the least-squares slope of v over time, per second.
func slopePerSec(ps []point) float64 {
	if len(ps) < 2 {
		return 0
	}
	t0 := ps[0].t
	var sx, sy, sxx, sxy float64
	for _, p := range ps {
		x := p.t.Sub(t0).Seconds()
		sx += x
		sy += p.v
		sxx += x * x
		sxy += x * p.v
	}
	n := float64(len(ps))
	den := n*sxx - sx*sx
	if den == 0 {
		return 0
	}
	return (n*sxy - sx*sy) / den
}

func roundDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func joinReasons(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// SetAct turns countermeasures on or off and logs the change.
func (g *Guardian) SetAct(on bool) Event {
	g.Act = on
	msg := "guardian disabled: watching only"
	if on {
		msg = "guardian enabled: will deprioritize and pause runaway agent tool runs"
	}
	return g.emit(Event{Kind: EventNotice, Message: msg})
}

// LastAction returns the most recent intervention event, if any.
func (g *Guardian) LastAction() (Event, bool) {
	for i := len(g.events) - 1; i >= 0; i-- {
		switch g.events[i].Kind {
		case EventPause, EventDeprioritize, EventRestore:
			return g.events[i], true
		}
	}
	return Event{}, false
}

// LogPath is where events are persisted, or "" when not logging.
func (g *Guardian) LogPath() string {
	if g.log == nil {
		return ""
	}
	return g.log.Path()
}

// historyPoints bounds an episode's recorded history.
const historyPoints = 40

// downsampleMin shrinks xs to at most n points, keeping each bucket's
// minimum: for free memory, the lows are what matter.
func downsampleMin(xs []float64, n int) []float64 {
	if len(xs) <= n {
		return xs
	}
	out := make([]float64, n)
	for i := range n {
		lo, hi := i*len(xs)/n, (i+1)*len(xs)/n
		m := xs[lo]
		for _, v := range xs[lo:hi] {
			m = min(m, v)
		}
		out[i] = m
	}
	return out
}

func minOf(xs []float64) float64 {
	m := 100.0
	for _, v := range xs {
		m = min(m, v)
	}
	return m
}

var sparkRunes = []rune("▁▂▃▄▅▆▇█")

// Sparkline renders percentages (0..100) as block characters.
func Sparkline(xs []float64) string {
	out := make([]rune, len(xs))
	for i, v := range xs {
		j := int(v / 100 * float64(len(sparkRunes)-1))
		out[i] = sparkRunes[min(max(j, 0), len(sparkRunes)-1)]
	}
	return string(out)
}
