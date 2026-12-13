package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/sys"
	"github.com/inferal-oss/ainspect/internal/theme"
)

// levelColor is the guardian's colour for a level: green while calm, then
// yellow, orange and red as the machine heads toward a freeze.
func levelColor(l guardian.Level) color.Color {
	switch l {
	case guardian.LevelCritical:
		return theme.GuardCritical
	case guardian.LevelHigh:
		return theme.GuardHigh
	case guardian.LevelElevated:
		return theme.GuardElevated
	}
	return theme.GuardArmed
}

func levelStyle(l guardian.Level) lipgloss.Style {
	return lipgloss.NewStyle().Background(levelColor(l)).Foreground(lipgloss.Color("#1b1f27")).Bold(true)
}

func levelFg(l guardian.Level) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(levelColor(l)).Bold(true)
}

// applyAccent themes the whole UI by guardian state: the usual accent while
// guardian is off, green once armed, shifting to yellow, orange and red as
// the situation worsens. Pressure still shows through while disarmed, so a
// bad situation is never painted calm.
func (m *model) applyAccent() {
	lvl := m.guard.Status().Level
	switch {
	case m.guard.Act:
		setAccent(levelColor(lvl), true)
	case lvl >= guardian.LevelElevated:
		setAccent(levelColor(lvl), false)
	default:
		setAccent(theme.Accent, false)
	}
}

// banner is a one-line strip above the chats for transient messages (goto,
// pause, guardian toggles) and for guardian alerts: memory under pressure,
// a recent intervention, or interventions still in effect. The help bar at
// the bottom is never displaced.
func (m *model) banner(w int) string {
	var msg string
	if m.status != "" && time.Since(m.statusAt) < 6*time.Second {
		msg = m.status
	}
	st := m.guard.Status()
	ivs := m.guard.Interventions()
	last, hasLast := m.guard.LastAction()
	recent := hasLast && time.Since(last.Time) < time.Minute
	if st.Level == guardian.LevelOK && len(ivs) == 0 && !recent {
		if msg == "" {
			return ""
		}
		return m.messageLine(w)
	}
	// Chip: the level, in its colour. Armed is shown by the UI colour, so
	// only disarmed gets called out.
	label := " ⛨ " + strings.ToUpper(st.Level.String()) + " "
	if !m.guard.Act {
		label = " ⛨ " + strings.ToUpper(st.Level.String()) + " · OFF "
	}
	line := " " + levelStyle(st.Level).Render(label)

	// Headline: what just happened, else what is in effect, else the state.
	var headline string
	switch {
	case msg != "":
		headline = msg
	case recent:
		headline = last.Message
	case len(ivs) > 0:
		headline = fmt.Sprintf("%d interventions in effect", len(ivs))
	default:
		headline = "memory " + st.Level.String()
	}
	if len(st.Offenders) > 0 && st.Level >= guardian.LevelElevated && msg == "" {
		// Always say who: the process driving memory, agent or not.
		headline += " · top: " + st.Offenders[0].String()
	}
	line += levelFg(st.Level).Render(" " + headline)

	detail := []string{st.Reason}
	if len(ivs) > 0 && (msg != "" || recent) {
		detail = append(detail, fmt.Sprintf("%d in effect", len(ivs)))
	}
	if !m.guard.Act && st.Level >= guardian.LevelHigh {
		detail = append(detail, "G to let guardian act")
	} else if len(ivs) > 0 || recent {
		detail = append(detail, "l to review")
	}
	line += styleDim.Render("  " + strings.Join(detail, " · "))
	return fit(line, w)
}

// pressureLine is the memory-pressure row of the mem panel.
func (m *model) pressureLine() string {
	st := m.guard.Status()
	p := m.snap.Pressure
	s := styleText.Render("press  ") + levelFg(st.Level).Render(st.Level.String()) +
		styleDim.Render(fmt.Sprintf(" · %.0f%% free", p.FreePct))
	if k := map[int]string{sys.PressureWarn: "warn", sys.PressureCritical: "critical"}[p.Level]; k != "" {
		s += levelFg(st.Level).Render(" · kernel " + k)
	}
	if p.SwapUsed > 0 {
		s += styleDim.Render(" · swap " + format.Bytes(float64(p.SwapUsed)))
	}
	if st.ETA > 0 && st.ETA < 30*time.Minute {
		s += levelFg(st.Level).Render(" · ~" + st.ETA.Round(time.Second).String() + " left")
	}
	return s
}

func (m *model) moveIntervention(d int) {
	n := len(m.guard.Interventions())
	m.ivSel = min(max(m.ivSel+d, 0), max(n-1, 0))
}

// guardKey handles keys specific to the guardian view.
func (m *model) guardKey(k string) bool {
	ivs := m.guard.Interventions()
	switch k {
	case "up", "k":
		m.moveIntervention(-1)
	case "down", "j":
		m.moveIntervention(1)
	case "pgup":
		m.logOffset = max(m.logOffset-10, 0)
	case "pgdown":
		m.logOffset += 10
	case "esc":
		m.guardView = false
	case "r", "enter":
		if m.ivSel < len(ivs) {
			m.restore(ivs[m.ivSel])
		}
	case "R":
		alive := guardian.Alive()
		n := 0
		var errs []string
		for _, iv := range ivs {
			if _, err := m.guard.Restore(iv.ID, alive); err != nil {
				errs = append(errs, err.Error())
			}
			n++
		}
		if len(errs) > 0 {
			m.setStatus(fmt.Sprintf("restored %d interventions; errors: %s", n, strings.Join(errs, "; ")), true)
		} else {
			m.setStatus(fmt.Sprintf("restored %d interventions", n), false)
		}
	default:
		return false
	}
	m.ivSel = min(m.ivSel, max(len(m.guard.Interventions())-1, 0))
	return true
}

func (m *model) restore(iv *guardian.Intervention) {
	e, err := m.guard.Restore(iv.ID, guardian.Alive())
	if err != nil {
		m.setStatus(e.Message+": "+err.Error(), true)
		return
	}
	m.setStatus(e.Message, false)
}

// guardianPanel lists active interventions (restorable) above the log.
func (m *model) guardianPanel(w, y0, h int) string {
	inner := boxInner(w)
	ivs := m.guard.Interventions()
	st := m.guard.Status()

	var body []string
	mode := lipgloss.NewStyle().Foreground(colWarn).Render("OFF — watching only (G to enable)")
	if m.guard.Act {
		mode = lipgloss.NewStyle().Foreground(colOK).Render("ON — will deprioritize, then pause, runaway agent tool runs")
	}
	body = append(body, styleText.Render("guardian ")+mode)
	body = append(body, styleText.Render("memory ")+levelFg(st.Level).Render(st.Level.String())+styleDim.Render(" · "+st.Reason))
	for i, o := range st.Offenders {
		label := "  top memory  "
		if i > 0 {
			label = "              "
		}
		body = append(body, styleDim.Render(label)+styleText.Render(o.String()))
	}
	body = append(body, "")

	// Interventions.
	ivRows := min(max(len(ivs), 1), max((h-8)/2, 3))
	const wAct, wSince, wPID = 14, 10, 8
	chatW := max(inner/4, 16)
	procW := max(inner-wAct-wSince-wPID-chatW, 10)
	body = append(body, styleHeader.Render(fit("ACTIVE INTERVENTIONS", wAct+wSince)+padLeft("PID", wPID-1)+" "+
		fit("TOOL RUN", procW)+fit("CHAT", chatW)))
	m.lay.ivDataY = y0 + 1 + len(body)
	if len(ivs) == 0 {
		body = append(body, styleDim.Render("  none — nothing has been deprioritized or paused"))
		for i := 1; i < ivRows; i++ {
			body = append(body, "")
		}
	} else {
		off := 0
		if m.ivSel >= ivRows {
			off = m.ivSel - ivRows + 1
		}
		m.lay.ivOffset, m.lay.ivRows = off, min(ivRows, len(ivs)-off)
		for i := off; i < len(ivs) && i < off+ivRows; i++ {
			iv := ivs[i]
			act := "⏸ paused"
			st := lipgloss.NewStyle().Foreground(colWarn).Bold(true)
			if iv.Action == "deprioritize" {
				act, st = "↓ deprioritized", lipgloss.NewStyle().Foreground(theme.Codex).Bold(true)
			}
			line := st.Render(fit(act, wAct)) + styleDim.Render(fit(format.Ago(iv.Since, time.Now())+" ago", wSince)) +
				padLeft(fmt.Sprint(iv.Target.PID), wPID-1) + " " + fit(styleText.Render(iv.Cmd), procW) +
				fit(agentStyle(iv.Agent).Render(iv.Agent)+" "+iv.ChatTitle, chatW)
			if i == m.ivSel {
				line = selectedRow(line, inner, true)
			}
			body = append(body, line)
		}
		if sel := m.ivSel; sel < len(ivs) {
			body = append(body, styleDim.Render("  why: "+ivs[sel].Reason))
		}
	}
	body = append(body, "")

	// Event log, newest first.
	events := m.guard.Events()
	logPath := "not persisted"
	if p := m.guard.LogPath(); p != "" {
		logPath = format.Path(p)
	}
	body = append(body, styleHeader.Render("LOG")+styleDim.Render("  "+logPath))
	m.lay.logTop = y0 + 1 + len(body)
	logRows := h - 2 - len(body)
	m.logOffset = min(m.logOffset, max(len(events)-logRows, 0))
	for i := len(events) - 1 - m.logOffset; i >= 0 && logRows > 0; i-- {
		e := events[i]
		kind := eventStyle(e).Render(fmt.Sprintf("%-12s", e.Kind))
		line := styleDim.Render(e.Time.Local().Format("Jan 02 15:04:05")+"  ") + kind + " " + styleText.Render(e.Message)
		if e.Err != "" {
			line += lipgloss.NewStyle().Foreground(colErr).Render("  error: " + e.Err)
		}
		body = append(body, line)
		logRows--
	}
	if len(events) == 0 {
		body = append(body, styleDim.Render("  no events yet"))
	}

	right := styleDim.Render("↑↓ select · r restore · R restore all · G on/off · l back")
	return box("guardian", right, body, w, h, true)
}

func eventStyle(e guardian.Event) lipgloss.Style {
	switch e.Kind {
	case guardian.EventPause, guardian.EventError:
		return lipgloss.NewStyle().Foreground(colErr).Bold(true)
	case guardian.EventDeprioritize:
		return lipgloss.NewStyle().Foreground(theme.Codex).Bold(true)
	case guardian.EventRestore, guardian.EventEnded:
		return lipgloss.NewStyle().Foreground(colOK)
	case guardian.EventLevel:
		switch e.Level {
		case "critical":
			return levelFg(guardian.LevelCritical)
		case "high":
			return levelFg(guardian.LevelHigh)
		case "elevated":
			return levelFg(guardian.LevelElevated)
		}
		return lipgloss.NewStyle().Foreground(colOK)
	}
	return styleDim
}

// messageLine renders the transient message as a coloured kind chip, the
// message in bold, and its hint dimmed.
func (m *model) messageLine(w int) string {
	icon, c := " ✓ ", colOK
	switch m.statusKind {
	case msgInfo:
		icon, c = " ℹ ", colBorderHi
	case msgWarn:
		icon, c = " ⚠ ", theme.GuardHigh
	case msgErr:
		icon, c = " ✗ ", colErr
	}
	chip := lipgloss.NewStyle().Background(c).Foreground(lipgloss.Color("#1b1f27")).Bold(true).Render(icon)
	text := lipgloss.NewStyle().Foreground(c).Bold(true).Render(" " + m.status)
	line := " " + chip + text
	if m.statusHint != "" {
		line += styleDim.Render("  " + m.statusHint)
	}
	return fit(line, w)
}
