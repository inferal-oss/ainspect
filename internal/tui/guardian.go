package tui

import (
	"fmt"
	"image/color"
	"sort"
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
		n := 0
		var errs []string
		for _, iv := range ivs {
			if _, err := m.guard.Restore(iv.ID); err != nil {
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
	e, err := m.guard.Restore(iv.ID)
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
	if line := m.armLine(); line != "" {
		body = append(body, line)
	}
	for i, o := range st.Offenders {
		label := "  top memory  "
		if i > 0 {
			label = "              "
		}
		body = append(body, styleDim.Render(label)+styleText.Render(o.String()))
	}
	body = append(body, "")
	if h >= 24 {
		body = append(body, m.pressureHistory(inner, 4)...)
		body = append(body, "")
	}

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

type pressPoint struct {
	t    time.Time
	used float64 // percent of memory in use, as the kernel sees it
}

const pressHistoryLen = 600

// pressureHistory draws memory use over time with the guardian's events
// marked underneath: ▲ pressure rose, ▾ deprioritized, ■ paused,
// ✓ restored or recovered.
func (m *model) pressureHistory(w, h int) []string {
	hist := m.pressHist
	cells := w - 2
	if len(hist) > 2*cells {
		hist = hist[len(hist)-2*cells:]
	}
	vals := make([]float64, len(hist))
	for i, p := range hist {
		vals[i] = p.used / 100
	}
	span := "waiting for samples"
	if len(hist) > 1 {
		span = "last " + format.Ago(hist[0].t, hist[len(hist)-1].t)
	}
	out := []string{styleHeader.Render("MEMORY USE") + styleDim.Render("  "+span+" · 100% at the top")}
	g := graph(vals, cells, h)
	for i := range g {
		axis := "  "
		switch i {
		case 0:
			axis = styleDim.Render("▕ ")
		case h - 1:
			axis = styleDim.Render("▕ ")
		}
		out = append(out, axis+g[i])
	}

	// Event markers, placed at the column of the nearest sample.
	marks := make([]string, cells)
	for i := range marks {
		marks[i] = " "
	}
	if len(hist) > 0 {
		first := len(hist) - 2*cells // graph() right-aligns: sample i is at column (i-first)/2
		for _, e := range m.guard.Events() {
			if e.Time.Before(hist[0].t) {
				continue
			}
			idx := sort.Search(len(hist), func(i int) bool { return !hist[i].t.Before(e.Time) })
			if idx >= len(hist) {
				idx = len(hist) - 1
			}
			col := (idx - first) / 2
			if col < 0 || col >= cells {
				continue
			}
			if mk := eventMark(e); mk != "" {
				marks[col] = mk
			}
		}
	}
	legend := styleDim.Render("  ▲ pressure rose  ") + styleTool.Render("▾") + styleDim.Render(" deprioritized  ") +
		styleError.Render("■") + styleDim.Render(" paused  ") + styleOKDim.Render("✓") + styleDim.Render(" restored · recovered")
	out = append(out, "  "+strings.Join(marks, ""), legend)
	return out
}

func eventMark(e guardian.Event) string {
	switch e.Kind {
	case guardian.EventPause:
		return styleError.Render("■")
	case guardian.EventDeprioritize:
		return styleTool.Render("▾")
	case guardian.EventRestore, guardian.EventRecovered:
		return styleOKDim.Render("✓")
	case guardian.EventLevel:
		if e.Level == "ok" {
			return ""
		}
		return eventStyle(e).Render("▲")
	}
	return ""
}

// armLine describes ARM's host guardian, when ARM is installed, and how the
// two guardians share the work.
func (m *model) armLine() string {
	if m.arm == nil {
		return ""
	}
	g, found := m.arm.Status()
	if !found {
		return ""
	}
	label := styleText.Render("ARM    ")
	switch {
	case g.Mode == "off":
		return label + styleDim.Render("guardian off")
	case !g.Running:
		return label + lipgloss.NewStyle().Foreground(colWarn).Render("guardian "+g.Mode+", but ARM's backend isn't running") +
			styleDim.Render(" · ainspect's guardian is the only one acting")
	case g.YieldedToUs():
		return label + lipgloss.NewStyle().Foreground(colOK).Render("guardian yielded to ainspect until you quit") +
			styleDim.Render(" · ARM still undoes what it did earlier · Y hands back")
	case g.Running && g.YieldPID != 0:
		return label + styleDim.Render(fmt.Sprintf("guardian yielded to %s (pid %d)", g.YieldedTo, g.YieldPID))
	case g.Acting():
		return label + lipgloss.NewStyle().Foreground(colOK).Render("guardian acting ("+g.Role+")") +
			styleDim.Render(" · ainspect leaves the processes ARM acts on to it · Y to take over until you quit")
	}
	return label + styleDim.Render("guardian "+g.Mode+" (not acting)")
}
