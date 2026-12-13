package monitor

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/proc"
)

// Subagent is an agent a chat spawned. Key is set when the subagent is a
// chat of its own in this snapshot (e.g. a Codex child thread running
// processes).
type Subagent struct {
	harness.Subagent
	Key string
}

// SubagentWindow is how long finished subagents stay listed.
const SubagentWindow = 15 * time.Minute

const maxSubagents = 10

// sync asks every harness for its live sessions and returns the root
// processes they own, as owners.
func (s *Sampler) sync(ctx context.Context, byPID map[int]*proc.Info, detailsOf func(*proc.Info) *proc.Details) map[int]*owner {
	procs := make(map[int]harness.Process, len(byPID))
	for pid, in := range byPID {
		if in.UID != s.uid {
			continue
		}
		p := harness.Process{PID: pid, PPID: in.PPID, Start: in.Start}
		if d := detailsOf(in); d != nil {
			p.Exe, p.Args = d.Exe, d.Args
		}
		procs[pid] = p
	}
	s.synced = map[string]syncedSession{}
	roots := map[int]*owner{}
	for _, h := range s.harnesses {
		for _, sess := range h.Sync(ctx, procs) {
			key := h.Name() + ":" + sess.ID
			s.synced[key] = syncedSession{agent: h.Name(), s: sess}
			if sess.RootPID > 1 && byPID[sess.RootPID] != nil {
				roots[sess.RootPID] = &owner{key: key, agent: h.Name(), kind: KindChat, id: sess.ID,
					pid: sess.RootPID, rootIsAgent: true}
			}
		}
	}
	return roots
}

// sessionEnv finds a session ID in a process's environment, in harness
// order.
func (s *Sampler) sessionEnv(d *proc.Details) (agent, id string) {
	for _, h := range s.harnesses {
		for _, k := range h.SessionEnv() {
			if v := d.Env[k]; v != "" {
				return h.Name(), v
			}
		}
	}
	return "", ""
}

// host asks the harnesses whether a process is one of their shared hosts.
func (s *Sampler) host(in *proc.Info, d *proc.Details) (string, *harness.Host) {
	p := harness.Process{PID: in.PID, PPID: in.PPID, Start: in.Start, Exe: d.Exe, Args: d.Args}
	for _, h := range s.harnesses {
		if hh := h.Host(p); hh != nil {
			return h.Name(), hh
		}
	}
	return "", nil
}

// addIdleSessions lists live sessions that ask to be listed but have no
// processes this sample.
func (s *Sampler) addIdleSessions(groups map[string]*Group) {
	for key, ss := range s.synced {
		if groups[key] != nil || !ss.s.ListIdle {
			continue
		}
		groups[key] = &Group{Key: key, Agent: ss.agent, Kind: KindChat, ID: ss.s.ID, Idle: true, Status: "idle"}
	}
}

// describe asks each harness about its chats and fills in their metadata.
func (s *Sampler) describe(ctx context.Context, groups map[string]*Group) {
	ids := map[string][]string{}
	for _, g := range groups {
		if g.Kind == KindChat {
			ids[g.Agent] = append(ids[g.Agent], g.ID)
		}
	}
	for agent, list := range ids {
		h := s.byName[agent]
		if h == nil {
			continue
		}
		described := h.Describe(ctx, list)
		for _, id := range list {
			g := groups[agent+":"+id]
			if sess, ok := described[id]; ok {
				applySession(g, sess)
			}
			if g.Title == "" {
				g.Title = shortID(g.ID)
			}
		}
	}
}

func applySession(g *Group, sess harness.Session) {
	g.Ended = sess.Ended
	if sess.Title != "" {
		g.Title = sess.Title
	}
	g.CWD, g.Model, g.Tokens = sess.CWD, sess.Model, sess.Tokens
	if sess.Status != "" {
		g.Status = sess.Status
	}
	if !sess.UpdatedAt.IsZero() {
		g.UpdatedAt = sess.UpdatedAt
	}
	if sess.RootPID > 1 {
		g.RootPID, g.RootIsAgent = sess.RootPID, true
	}
	g.Desktop, g.DesktopName, g.Goto = sess.Desktop, sess.DesktopName, sess.Goto
	g.Transcript, g.TranscriptFormat = sess.Transcript.Path, sess.Transcript.Format
	if sess.ParentID != "" {
		g.ParentKey = g.Agent + ":" + sess.ParentID
	}
	g.Subagents = nil
	for _, sa := range sess.Subagents {
		if sa.Name == "" {
			sa.Name = sa.ID
		}
		g.Subagents = append(g.Subagents, Subagent{Subagent: sa})
	}
}

// linkSubagents marks subagents that are chats of their own in this
// snapshot (they are running), and drops finished ones past the window.
func linkSubagents(groups map[string]*Group, now time.Time) {
	for _, g := range groups {
		if len(g.Subagents) == 0 {
			continue
		}
		kept := g.Subagents[:0]
		for _, sa := range g.Subagents {
			key := g.Agent + ":" + sa.ID
			if groups[key] != nil {
				sa.Key, sa.Running = key, true
			}
			if !sa.Running && now.Sub(sa.UpdatedAt) > SubagentWindow {
				continue
			}
			kept = append(kept, sa)
			if len(kept) == maxSubagents {
				break
			}
		}
		g.Subagents = kept
	}
}

// inferByCWD attributes tool runs under a harness's shared host that
// carry no readable session ID (every process in them is an Apple binary
// with a hidden environment) to the one recently active session whose
// working directory contains theirs. Only harnesses implementing
// harness.CWDSessions take part; the run must have started after the
// session was created, and the match must be unique.
func (s *Sampler) inferByCWD(ctx context.Context, byPID map[int]*proc.Info, owners map[int]*owner) {
	home, _ := os.UserHomeDir()
	var children map[int][]int
	for _, h := range s.harnesses {
		cs, ok := h.(harness.CWDSessions)
		if !ok {
			continue
		}
		var roots []int
		for pid, o := range owners {
			if o.kind == KindHost && o.agent == h.Name() && o.pid != pid && byPID[pid].PPID == o.pid {
				roots = append(roots, pid)
			}
		}
		if len(roots) == 0 {
			continue
		}
		recent := cs.RecentSessions(ctx, 15*time.Minute)
		if len(recent) == 0 {
			continue
		}
		if children == nil {
			children = map[int][]int{}
			for pid, in := range byPID {
				children[in.PPID] = append(children[in.PPID], pid)
			}
		}
		for _, r := range roots {
			cwd, err := proc.CWD(r)
			if err != nil || cwd == "/" || cwd == home {
				continue
			}
			var match harness.RecentSession
			n := 0
			for _, rs := range recent {
				if (cwd == rs.CWD || strings.HasPrefix(cwd, strings.TrimSuffix(rs.CWD, "/")+"/")) &&
					!byPID[r].Start.Before(rs.CreatedAt) {
					match = rs
					n++
				}
			}
			if n != 1 {
				continue
			}
			host := owners[r]
			o := &owner{key: h.Name() + ":" + match.ID, agent: h.Name(), kind: KindChat, id: match.ID, pid: host.pid, inferred: true}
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
}

// markEnded decides which chats have ended: their agent exited while
// processes it started still run. A harness may say so itself (Claude's
// registry knows every live session). Otherwise a chat known only from
// its session variable has ended when no process of its harness is alive
// at all (no agent, host or desktop app): while one is, a tool process
// that merely daemonized can't be told from a leftover. Either way a chat
// still anchored to a live host of its harness (a one-off `claude -p`) has
// not ended, and it must be found ended twice in a row, so a registry read
// that races a rewrite can't turn a live chat into leftovers. Ended chats
// get their resume command and their processes' listening ports.
func (s *Sampler) markEnded(groups map[string]*Group, byPID map[int]*proc.Info) {
	alive := map[string]bool{} // harnesses with a live agent, host or app
	for _, g := range groups {
		if (g.Kind != KindChat || g.RootIsAgent) && len(g.Procs) > 0 {
			alive[g.Agent] = true
		}
	}
	prev := s.ended
	s.ended = map[string]bool{}
	for key, g := range groups {
		if !g.Ended && g.Kind == KindChat && !g.Idle && !g.RootIsAgent && !alive[g.Agent] {
			_, synced := s.synced[key]
			g.Ended = !synced
		}
		if !g.Ended {
			continue
		}
		if g.RootPID != 0 && byPID[g.RootPID] != nil {
			g.Ended = false
			continue
		}
		s.ended[key] = true
		if !prev[key] || len(g.Procs) == 0 {
			g.Ended = false
			continue
		}
		g.Status = "ended"
		if r, ok := s.byName[g.Agent].(harness.Resumer); ok {
			g.Resume = r.ResumeCommand(g.ID)
		}
		for _, p := range g.Procs {
			p.Listen = proc.ListenPorts(p.PID)
		}
	}
}
