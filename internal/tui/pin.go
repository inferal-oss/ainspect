package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// pinKey identifies a process instance pinned from this session (macOS
// cannot report efficiency-core pinning back, so we remember it).
type pinKey struct {
	pid   int
	start int64
}

func keyOf(p *monitor.Proc) pinKey { return pinKey{p.PID, p.Start.UnixMicro()} }

// prompt is a one-line question answered in the footer.
type prompt struct {
	label  string
	value  string
	submit func(string) tea.Cmd
}

func (m *model) promptKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.prompt
	switch msg.String() {
	case "esc", "ctrl+c":
		m.prompt = nil
	case "enter":
		m.prompt = nil
		return p.submit(strings.TrimSpace(p.value))
	case "backspace":
		if r := []rune(p.value); len(r) > 0 {
			p.value = string(r[:len(r)-1])
		}
	default:
		p.value += msg.Key().Text
	}
	return nil
}

// pinTargets is the selected process's subtree when the process pane has
// focus, else the whole chat.
func (m *model) pinTargets() (pids []int, procs []*monitor.Proc, what string) {
	g := m.selected()
	if g == nil {
		return nil, nil, ""
	}
	pid, what := 0, g.Title
	if m.focus == focusProcs && m.procSel < len(g.Procs) && m.logv == nil {
		p := g.Procs[m.procSel]
		pid, what = p.PID, fmt.Sprintf("%s (pid %d)", p.Name, p.PID)
	}
	pids = control.Targets(g, pid)
	set := map[int]bool{}
	for _, p := range pids {
		set[p] = true
	}
	for _, p := range g.Procs {
		if set[p.PID] {
			procs = append(procs, p)
		}
	}
	return pids, procs, what
}

// pinSelected pins or unpins the selection. macOS can only move processes
// to the efficiency cores, so a then toggles; Linux asks for a CPU list.
func (m *model) pinSelected() tea.Cmd {
	pids, procs, what := m.pinTargets()
	if len(pids) == 0 {
		return nil
	}
	if m.pins == nil {
		m.pins = map[pinKey]bool{}
	}
	if !control.CanPinCPUs {
		pinned := len(procs) > 0 && m.pins[keyOf(procs[0])]
		var n int
		var err error
		if pinned {
			n, err = control.Unpin(pids)
		} else {
			n, err = control.Pin(pids, nil)
		}
		for _, p := range procs {
			m.pins[keyOf(p)] = !pinned
		}
		switch {
		case err != nil:
			m.notify(msgErr, "Pinning "+what+" failed", err.Error())
		case pinned:
			m.notify(msgOK, fmt.Sprintf("%s may use any core again", what), fmt.Sprintf("%d processes"+" · a to pin", n))
		default:
			m.notify(msgOK, fmt.Sprintf("%s pinned to efficiency cores", what),
				fmt.Sprintf("%d processes · macOS can't pin to specific cores or to P-cores · a to unpin", n))
		}
		return nil
	}
	m.prompt = &prompt{
		label: "Pin " + what + " to CPUs (e.g. 0-3,6; empty unpins): ",
		submit: func(v string) tea.Cmd {
			if v == "" {
				n, err := control.Unpin(pids)
				if err != nil {
					m.notify(msgErr, "Unpinning failed", err.Error())
				} else {
					m.notify(msgOK, fmt.Sprintf("%s may use any CPU again", what), fmt.Sprintf("%d processes", n))
				}
				return nil
			}
			cpus, err := control.ParseCPUList(v)
			if err != nil {
				m.notify(msgErr, "Not a CPU list", err.Error())
				return nil
			}
			n, err := control.Pin(pids, cpus)
			if err != nil {
				m.notify(msgErr, "Pinning failed", err.Error())
				return nil
			}
			m.notify(msgOK, fmt.Sprintf("%s pinned to CPUs %s", what, control.FormatCPUList(cpus)), fmt.Sprintf("%d processes, all threads", n))
			return nil
		},
	}
	return nil
}
