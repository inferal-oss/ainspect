package guardian

import (
	"fmt"
	"sort"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

// Offender is a process driving memory pressure, agent or not.
type Offender struct {
	PID    int     `json:"pid"`
	Name   string  `json:"name"`
	Agent  string  `json:"agent,omitempty"`
	Chat   string  `json:"chat,omitempty"` // chat (or host/app) title; empty if no agent's
	Kind   string  `json:"kind,omitempty"` // chat, host, app; empty if no agent's
	Mem    uint64  `json:"mem"`
	Growth float64 `json:"growth"` // bytes per second over the trend window
	CPU    float64 `json:"cpu"`
}

func (o Offender) String() string {
	where := "not an agent process"
	switch o.Kind {
	case monitor.KindChat:
		where = fmt.Sprintf("in %s %q", o.Agent, o.Chat)
	case monitor.KindHost, monitor.KindApp:
		where = fmt.Sprintf("in %s (%s)", o.Chat, o.Agent)
	}
	s := fmt.Sprintf("%s (pid %d) %s · %s", o.Name, o.PID, where, format.Bytes(float64(o.Mem)))
	if o.Growth >= 1<<20 {
		s += " +" + format.Bytes(o.Growth) + "/s"
	}
	return s
}

const maxOffenders = 3

// offenders ranks processes by memory growth over the trend window, or by
// size when nothing is growing, across agents and the user's other
// processes alike.
func (g *Guardian) offenders(snap *monitor.Snapshot) []Offender {
	var all []Offender
	add := func(p *monitor.Proc, grp *monitor.Group) {
		o := Offender{PID: p.PID, Name: p.Name, Mem: p.Mem, CPU: p.CPUPct, Growth: slopePerSec(g.mem[refOf(p)])}
		if grp != nil {
			o.Agent, o.Chat, o.Kind = grp.Agent, grp.Title, grp.Kind
		}
		all = append(all, o)
	}
	for _, grp := range snap.Groups {
		for _, p := range grp.Procs {
			add(p, grp)
		}
	}
	for _, p := range snap.Others {
		add(p, nil)
	}
	growing := false
	for _, o := range all {
		if o.Growth >= g.Policy.MinGrowth {
			growing = true
			break
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if growing {
			return all[i].Growth > all[j].Growth
		}
		return all[i].Mem > all[j].Mem
	})
	if len(all) > maxOffenders {
		all = all[:maxOffenders]
	}
	return all
}

func offenderSummary(os []Offender) string {
	if len(os) == 0 {
		return ""
	}
	s := "top: " + os[0].String()
	for _, o := range os[1:] {
		s += "; " + o.String()
	}
	return s
}
