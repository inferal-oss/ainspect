package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// confirm is a question answered in the footer by one of its options'
// keys; any other key cancels.
type confirm struct {
	question string
	options  []confirmOption
}

type confirmOption struct {
	keys  []string // the first is shown
	label string
	run   func() tea.Cmd
}

func (m *model) confirmKey(k string) tea.Cmd {
	c := m.confirm
	m.confirm = nil
	for _, o := range c.options {
		if slices.Contains(o.keys, k) {
			return o.run()
		}
	}
	return nil
}

// confirmFooter is the question line.
func (m *model) confirmFooter(w int) string {
	c := m.confirm
	s := " " + lipgloss.NewStyle().Foreground(colWarn).Bold(true).Render(c.question) + "  "
	for _, o := range c.options {
		s += styleKey.Render(o.keys[0]) + styleDim.Render(" "+o.label+"  ")
	}
	return fit(s+styleKey.Render("esc")+styleDim.Render(" cancel"), w)
}

type killJob struct {
	what string
	refs []control.Ref
}

const killGrace = 5 * time.Second

// askKill asks to end the selected tool run (process pane) or the
// selected ended chat's leftovers.
func (m *model) askKill() {
	g := m.selected()
	if g == nil || g.Kind != monitor.KindChat {
		return
	}
	if m.focus == focusProcs && m.procSel < len(g.Procs) {
		p := g.Procs[m.procSel]
		if g.RootIsAgent && p.PID == g.RootPID {
			m.notify(msgInfo, "That's the agent itself", "ainspect doesn't end agents; quit the chat instead")
			return
		}
		refs := control.TerminateTargets(g, p.PID)
		q := fmt.Sprintf("End %s (pid %d", p.Name, p.PID)
		if len(refs) > 1 {
			q += fmt.Sprintf(" and %d below it", len(refs)-1)
		}
		q += fmt.Sprintf(", %s)?", format.Bytes(float64(refsMem(g, refs))))
		m.askTerminate(q, []killJob{{fmt.Sprintf("%s (pid %d)", p.Name, p.PID), refs}}, nil, "")
		return
	}
	if !g.Ended {
		m.notify(msgInfo, "This chat is still running", "tab to its processes and K to end one tool run · z pauses the chat")
		return
	}
	refs := control.TerminateTargets(g, 0)
	one := []killJob{{fmt.Sprintf("%q", g.Title), refs}}
	var all []killJob
	var procs int
	var mem uint64
	for _, e := range m.snap.Groups {
		if e.Ended {
			all = append(all, killJob{fmt.Sprintf("%q", e.Title), control.TerminateTargets(e, 0)})
			procs, mem = procs+len(e.Procs), mem+e.Mem
		}
	}
	allLabel := fmt.Sprintf("all %d ended chats (%d procs, %s)", len(all), procs, format.Bytes(float64(mem)))
	if len(all) < 2 {
		all = nil
	}
	m.askTerminate(fmt.Sprintf("End the %d processes %q left behind (%s)?", len(refs), g.Title, format.Bytes(float64(g.Mem))), one, all, allLabel)
}

func (m *model) askTerminate(q string, one, all []killJob, allLabel string) {
	c := &confirm{question: q, options: []confirmOption{{keys: []string{"y", "Y", "K"}, label: "end", run: func() tea.Cmd { return m.terminate(one) }}}}
	if all != nil {
		c.options = append(c.options, confirmOption{keys: []string{"a", "A"}, label: allLabel, run: func() tea.Cmd { return m.terminate(all) }})
	}
	m.confirm = c
}

// askResume asks before reopening an ended chat: it starts a new agent
// session, which a click or enter meant to look at the chat shouldn't.
func (m *model) askResume(g *monitor.Group) {
	m.confirm = &confirm{
		question: fmt.Sprintf("%q has ended. Resume it in a new tab (%s)?", g.Title, strings.Join(g.Resume, " ")),
		options:  []confirmOption{{keys: []string{"y", "Y", "enter"}, label: "resume", run: func() tea.Cmd { return m.jumpNow(g) }}},
	}
}

func (m *model) terminate(jobs []killJob) tea.Cmd {
	what := make([]string, len(jobs))
	for i, j := range jobs {
		what[i] = j.what
	}
	m.notify(msgInfo, "Ending "+strings.Join(what, ", ")+"…", "SIGTERM, then SIGKILL after "+killGrace.String())
	return func() tea.Msg {
		var total control.TerminateResult
		var errs []string
		for _, j := range jobs {
			r, err := control.Terminate(j.refs, killGrace)
			total.Ended += r.Ended
			total.Killed += r.Killed
			total.Left += r.Left
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
		msg := fmt.Sprintf("Ended %s: %d exited", strings.Join(what, ", "), total.Ended)
		if total.Killed > 0 {
			msg += fmt.Sprintf(", %d killed", total.Killed)
		}
		if total.Left > 0 {
			msg += fmt.Sprintf(", %d still running", total.Left)
		}
		var err error
		if len(errs) > 0 {
			msg += ": " + strings.Join(errs, "; ")
			err = fmt.Errorf("%s", strings.Join(errs, "; "))
		}
		return controlMsg{msg: msg, err: err}
	}
}

func refsMem(g *monitor.Group, refs []control.Ref) uint64 {
	in := map[int]bool{}
	for _, r := range refs {
		in[r.PID] = true
	}
	var n uint64
	for _, p := range g.Procs {
		if in[p.PID] {
			n += p.Mem
		}
	}
	return n
}

// noticeEnded tells, once per chat, about chats that ended leaving
// processes behind.
func (m *model) noticeEnded(s *monitor.Snapshot) {
	if m.endedSeen == nil {
		m.endedSeen = map[string]bool{}
	}
	var fresh []*monitor.Group
	now := map[string]bool{}
	for _, g := range s.Groups {
		if !g.Ended {
			continue
		}
		now[g.Key] = true
		if !m.endedSeen[g.Key] {
			fresh = append(fresh, g)
		}
	}
	m.endedSeen = now
	switch len(fresh) {
	case 0:
	case 1:
		g := fresh[0]
		m.notify(msgWarn, fmt.Sprintf("%q ended, leaving %d processes (%s)", g.Title, len(g.Procs), format.Bytes(float64(g.Mem))),
			"select it: K ends them · enter resumes the chat")
	default:
		var procs int
		var mem uint64
		for _, g := range fresh {
			procs, mem = procs+len(g.Procs), mem+g.Mem
		}
		m.notify(msgWarn, fmt.Sprintf("%d ended chats left %d processes (%s)", len(fresh), procs, format.Bytes(float64(mem))),
			"marked ended · K ends them · enter resumes a chat")
	}
}
