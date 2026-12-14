package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// usageEvery is how often usage and context sizes are re-read; each
// refresh reads only the transcripts' new lines.
const usageEvery = 10 * time.Second

// wLimit is the LIMIT/H column: the chat's percent of its agent's primary
// limit per hour.
const wLimit = 9

// usageMsg delivers a usage report.
type usageMsg struct{ r *usage.Report }

// refreshUsage reads usage in the background; the first time can take a
// while (a week of transcripts).
func (m *model) refreshUsage() tea.Cmd {
	if m.tracker == nil || m.usageBusy {
		return nil
	}
	m.usageBusy = true
	t, ctx := m.tracker, m.ctx
	return func() tea.Msg { return usageMsg{t.Refresh(ctx, time.Now())} }
}

// usageDue reports whether the usage report is old enough to refresh.
// Usage is read only while something shows it: reading it means reading a
// week of transcripts and, for Claude, Claude Code's sign-in from the
// keychain.
func (m *model) usageDue() bool {
	return m.usageOn() && m.tracker != nil && !m.usageBusy && (m.usage == nil || time.Since(m.usage.At) >= usageEvery)
}

// usageOn reports whether a column or the sort needs usage.
func (m *model) usageOn() bool {
	return m.showLimit || m.showContext || m.opts.Sort == "limit" || m.opts.Sort == "context"
}

// applyUsage copies each chat's take of its agent's primary limit and its
// context size onto the chat, for the columns and the sorts.
func (m *model) applyUsage() {
	if m.usage == nil || m.snap == nil {
		return
	}
	for _, g := range m.snap.Groups {
		g.LimitUsed, g.LimitRate, g.Context, g.ContextWindow, g.ContextHistory = 0, 0, 0, 0, nil
		s := m.usage.Sessions[g.Key]
		if s == nil {
			continue
		}
		g.Context, g.ContextWindow, g.ContextHistory = s.Context, s.ContextWindow, s.ContextHistory
		if t := s.Family; t != nil {
			g.LimitUsed, g.LimitRate = t.Used, t.Rate // with the agents it spawned
		}
	}
}

// hasLimits reports whether any agent's limit is split by chat.
func (m *model) hasLimits() bool {
	if m.usage == nil {
		return false
	}
	for _, mt := range m.usage.Meters {
		if mt.Primary {
			return true
		}
	}
	return false
}

// limitCell renders a chat's percent of its agent's primary limit per
// hour, coloured so 5%/h reads hot.
func (m *model) limitCell(g *monitor.Group) string {
	if g.LimitRate <= 0 {
		return styleDim.Render(padLeft("-", wLimit))
	}
	return gradStyle(g.LimitRate / 5).Render(padLeft(format.Pct(g.LimitRate), wLimit))
}

// limitsSummary is the primary limits at a glance, for the chats title:
// "claude weekly 62% +2.4%/h".
func (m *model) limitsSummary() string {
	if m.usage == nil {
		if m.usageOn() {
			return styleDim.Render("reading usage…")
		}
		return ""
	}
	var parts []string
	for _, mt := range m.usage.Meters {
		if !mt.Primary {
			continue
		}
		used := format.Pct(mt.UsedPct)
		if mt.Estimated {
			used = "~" + used
		}
		s := agentStyle(mt.Agent).Render(mt.Agent) + styleDim.Render(" "+mt.Name+" ") +
			gradStyle(mt.UsedPct/100).Render(used)
		if mt.Rate > 0 {
			s += styleDim.Render(" +" + format.Pct(mt.Rate) + "/h")
		}
		if !mt.Full.IsZero() {
			s += lipgloss.NewStyle().Foreground(colWarn).Render(" out in " + format.Until(mt.Full, m.usage.At))
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, styleDim.Render(" · "))
}

// usageInfo describes what the chat takes from its agent's limits, for
// the detail panel.
func (m *model) usageInfo(g *monitor.Group) string {
	if m.usage == nil || g.Kind != monitor.KindChat {
		return ""
	}
	s := m.usage.Sessions[g.Key]
	if s == nil {
		return ""
	}
	ctx := ""
	if s.Context > 0 {
		ctx = styleText.Render(format.Count(s.Context))
		if s.ContextWindow > 0 {
			ctx += styleDim.Render(fmt.Sprintf(" of %s", format.Count(s.ContextWindow)))
		}
		ctx += styleDim.Render(" in context   ")
	}
	return ctx + m.limitInfo(g, s) + m.burnInfo(g)
}

// burnInfo adds what the last day's burn analysis says about the chat:
// how much of it went to waiting, the agents it spawned, its goal.
func (m *model) burnInfo(g *monitor.Group) string {
	f := m.families[g.Key]
	if f == nil {
		return ""
	}
	sep := styleDim.Render(" · ")
	var parts []string
	if f.Waiting >= 0.05 {
		parts = append(parts, gradStyle(f.Waiting*1.6).Render(fmt.Sprintf("waiting %.0f%%", 100*f.Waiting)))
	}
	if f.Members > 0 {
		parts = append(parts, styleText.Render(fmt.Sprint(f.Members))+styleDim.Render(" agents spawned"))
	}
	if gl := f.Goal; gl != nil && gl.Status != "complete" {
		goal := styleDim.Render("goal " + gl.Status)
		if gl.Budget == 0 {
			goal += styleDim.Render(", ") + lipgloss.NewStyle().Foreground(colWarn).Render("no budget")
		}
		parts = append(parts, goal)
	}
	if len(parts) == 0 {
		return ""
	}
	return sep + strings.Join(parts, sep)
}

func (m *model) limitInfo(g *monitor.Group, s *usage.Session) string {
	if p := s.Primary; p != nil {
		out := styleText.Render(format.Pct(p.Used)) + styleDim.Render(" of "+g.Agent+"'s "+p.Limit+" limit")
		if p.Rate > 0 {
			out += styleDim.Render(" · ") + styleText.Render(format.Pct(p.Rate)+"/h") + styleDim.Render(" last hour")
		}
		if p.Now > 0 {
			out += styleDim.Render(" · ") + styleText.Render(format.Pct(p.Now)+"/h") + styleDim.Render(" now")
		}
		return out
	}
	out := styleText.Render(fmt.Sprintf("$%.2f", s.Cost)) + styleDim.Render(" at list price this week")
	if e := m.usage.Errors[g.Agent]; e != "" {
		out += styleDim.Render(" · limits " + e)
	}
	return out
}

// contextSpark renders a chat's context size over the last few hours, w
// cells wide, each cell the largest size in its stretch of minutes. It is
// scaled to the model's window when known, else to the chat's peak (at
// least 200k tokens), so compactions show as drops.
func contextSpark(g *monitor.Group, w int) string {
	hist := g.ContextHistory
	if len(hist) == 0 || w <= 0 {
		return strings.Repeat(" ", max(w, 0))
	}
	scale := float64(g.ContextWindow)
	if scale <= 0 {
		scale = 200_000
		for _, v := range hist {
			scale = max(scale, float64(v))
		}
	}
	vals := make([]float64, w)
	per := float64(len(hist)) / float64(w)
	for i := range vals {
		lo, hi := int(float64(i)*per), int(float64(i+1)*per)
		for _, v := range hist[lo:max(hi, lo+1)] {
			vals[i] = max(vals[i], float64(v)/scale)
		}
	}
	return sparkline(vals, w)
}
