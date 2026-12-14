package tui

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/theme"
)

// layout records where things were drawn so mouse events can be mapped
// back to rows and columns.
type layout struct {
	chatsTop, chatsBottom int // panel extent, inclusive
	chatsHeaderY          int
	chatsDataY            int
	chatRows              []rowRef // one per visible data line
	sortCols              []sortCol

	procsTop, procsBottom int
	procsDataY            int
	procRows              []int // process index per visible data line

	ivDataY, ivRows, ivOffset int // guardian view: intervention rows
	logTop                    int // guardian view: first line of the event log
	logDataY, logStart        int // log panel: first content line, first row shown
}

type rowRef struct {
	group   int // -1 hosts divider, -2 project heading, -3 subagent info row
	proc    int // -1 for the group's own row; subagent index for -3
	project string
	parent  int  // for -3: the chat the subagent belongs to
	child   bool // a Codex child thread shown under its parent
}

type sortCol struct {
	x0, x1 int
	key    string
}

const contentX = 2 // border + padding

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "ainspect top"
	return v
}

func (m *model) render() string {
	m.lay = layout{}
	if m.guard != nil {
		m.applyAccent()
	}
	if m.width == 0 {
		return ""
	}
	if m.snap == nil {
		if m.err != nil {
			return "error: " + m.err.Error()
		}
		return styleDim.Render("sampling…")
	}

	w, h := m.width, m.height
	avail := h - 1 // footer

	// Height budget: graphs on top, chats in the middle, processes below.
	topH := 0
	if avail >= 24 {
		topH = min(max(avail/4, 6), 10)
	}
	banner := m.banner(w)
	if banner != "" {
		avail--
	}
	rest := avail - topH
	detailH := 0
	if rest >= 14 {
		detailH = max(rest*2/5, 7)
		if m.logv != nil {
			detailH = max(rest*3/5, 9) // a log needs room to read
		}
	}
	chatsH := rest - detailH

	var parts []string
	if topH > 0 {
		parts = append(parts, m.topPanels(w, topH))
	}
	y := topH
	if banner != "" {
		parts = append(parts, banner)
		y++
	}
	if m.helpView {
		parts = append(parts, m.helpPanel(w, rest))
	} else if m.guardView {
		parts = append(parts, m.guardianPanel(w, y, rest))
	} else {
		parts = append(parts, m.chatsPanel(w, y, chatsH))
		switch {
		case detailH > 0 && m.logv != nil:
			parts = append(parts, m.logPanel(w, y+chatsH, detailH))
		case detailH > 0:
			parts = append(parts, m.detailPanel(w, y+chatsH, detailH))
		}
	}
	parts = append(parts, m.footer(w))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (m *model) topPanels(w, h int) string {
	s := m.snap
	tot := s.Totals()
	memW := min(max(w/4, 36), 52)
	graphsW := w - memW
	cpuW := graphsW
	histW := 0
	if graphsW >= 80 {
		// CPU and memory history side by side.
		cpuW = graphsW / 2
		histW = graphsW - cpuW
	}

	// CPU panel: braille history of agent CPU in cores, autoscaled.
	gw, gh := boxInner(cpuW), h-3
	cores := max(s.NumCPU, 1)
	peak := 1.0
	for _, v := range m.cpuHist {
		peak = math.Max(peak, v)
	}
	scale := math.Min(math.Pow(2, math.Ceil(math.Log2(peak*1.1))), float64(cores))
	vals := make([]float64, len(m.cpuHist))
	for i, v := range m.cpuHist {
		vals[i] = v / scale
	}
	head := fmt.Sprintf("%s %s  %s %s  %s",
		styleText.Render("agents"), gradStyle(tot.CPUPct/float64(cores*100)).Render(fmt.Sprintf("%.0f%%", tot.CPUPct)),
		styleText.Render("system"), gradStyle(s.SysCPUPct/100).Render(fmt.Sprintf("%.0f%%", s.SysCPUPct)),
		styleDim.Render(fmt.Sprintf("· %d cores · %d procs", cores, s.NumProcs())))
	body := append([]string{head}, graph(vals, gw, gh)...)
	right := styleDim.Render(fmt.Sprintf("scale %g cores · %s", scale, m.opts.Interval))
	cpu := box("cpu", right, body, cpuW, h, false)

	// Memory history: agents' total footprint, autoscaled to a power of
	// two GB and capped at installed memory.
	var memGraph string
	if histW > 0 {
		const gb = float64(1 << 30)
		mpeak := gb
		for _, v := range m.memHist {
			mpeak = math.Max(mpeak, v)
		}
		mscale := math.Pow(2, math.Ceil(math.Log2(mpeak*1.1/gb))) * gb
		if s.SysMem.Total > 0 {
			mscale = math.Min(mscale, float64(s.SysMem.Total))
		}
		mvals := make([]float64, len(m.memHist))
		for i, v := range m.memHist {
			mvals[i] = v / mscale
		}
		mhead := styleText.Render("agents ") + memStyle(tot.Mem).Render(format.Bytes(float64(tot.Mem)))
		if s.SysMem.Total > 0 {
			mhead += styleDim.Render(fmt.Sprintf("  · %.0f%% of %s", 100*float64(tot.Mem)/float64(s.SysMem.Total), format.Bytes(float64(s.SysMem.Total))))
		}
		mbody := append([]string{mhead}, graph(mvals, boxInner(histW), gh)...)
		memGraph = box("memory", styleDim.Render("scale "+format.Bytes(mscale)), mbody, histW, h, false)
	}

	// Memory and IO panel.
	mw := boxInner(memW)
	barW := max(mw-17, 4)
	frac := func(n, d uint64) float64 {
		if d == 0 {
			return 0
		}
		return float64(n) / float64(d)
	}
	lines := []string{
		styleText.Render("agents ") + meter(frac(tot.Mem, s.SysMem.Total), barW) + padLeft(format.Bytes(float64(tot.Mem)), 10),
		styleText.Render("system ") + meter(frac(s.SysMem.Used, s.SysMem.Total), barW) + padLeft(format.Bytes(float64(s.SysMem.Used)), 10),
		styleDim.Render(fmt.Sprintf("of %s · %d threads", format.Bytes(float64(s.SysMem.Total)), tot.Threads)),
		m.pressureLine(),
		styleText.Render("disk ") + styleDim.Render("r ") + padLeft(format.Rate(tot.DiskReadRate), 10) +
			styleDim.Render("   w ") + padLeft(format.Rate(tot.DiskWriteRate), 10),
	}
	if s.NetEnabled {
		lines = append(lines, styleText.Render("net  ")+styleDim.Render("↓ ")+padLeft(format.Rate(tot.NetInRate), 10)+
			styleDim.Render("   ↑ ")+padLeft(format.Rate(tot.NetOutRate), 10))
	} else {
		lines = append(lines, styleDim.Render("net  n/a on this platform"))
	}
	mem := box("mem · io", "", lines, memW, h, false)
	if memGraph != "" {
		return lipgloss.JoinHorizontal(lipgloss.Top, cpu, memGraph, mem)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, cpu, mem)
}

type chatCols struct {
	agentW, titleW, sparkW int
	memSparkW, ctxSparkW   int
	disk, net, sched       bool
	limit                  bool
}

// Scheduling columns: run-queue wait, instructions per cycle, P-core share.
const (
	wWait  = 7
	wIPC   = 6
	wPCore = 6
	wSched = wWait + wIPC + wPCore
)

const (
	wProcs = 6
	wCPU   = 7
	wMem   = 7
	wRate  = 15
	wState = 8
	wSeen  = 6
	wMark  = 2
	wAgent = 10

	projectIndent = 2
)

func (m *model) chatColumns(inner int) chatCols {
	c := chatCols{agentW: wAgent, sparkW: 16, memSparkW: 16, disk: !m.sched, net: m.snap.NetEnabled && !m.sched, sched: m.sched,
		limit: m.showLimit && m.hasLimits()}
	if m.showContext && m.usage != nil {
		c.ctxSparkW = 16
	}
	if m.byProject {
		c.agentW += projectIndent // chats sit indented under their project
	}
	fixed := func() int {
		n := wMark + c.agentW + wProcs + wCPU + wMem + wState + wSeen + c.sparkW + c.memSparkW + c.ctxSparkW
		if c.sched {
			n += wSched
		}
		if c.disk {
			n += wRate
		}
		if c.net {
			n += wRate
		}
		if c.limit {
			n += wLimit
		}
		return n
	}
	for inner-fixed() < 24 {
		switch {
		case c.memSparkW > 0:
			c.memSparkW = 0
		case c.sparkW > 0:
			c.sparkW = 0
		case c.ctxSparkW > 0:
			c.ctxSparkW = 0
		case c.net:
			c.net = false
		case c.disk:
			c.disk = false
		case c.limit:
			c.limit = false
		default:
			c.titleW = max(inner-fixed(), 8)
			return c
		}
	}
	c.titleW = inner - fixed()
	return c
}

func (m *model) chatsPanel(w, y0, h int) string {
	inner := boxInner(w)
	c := m.chatColumns(inner)

	// Header, remembering clickable sort columns.
	var hdr strings.Builder
	x := contentX
	addCol := func(text string, width int, right bool, key string) {
		if key != "" && key == m.opts.Sort && !(text == "CPU HISTORY") {
			text += "▾"
		}
		if right {
			hdr.WriteString(padLeft(text, width))
		} else {
			hdr.WriteString(fit(text, width))
		}
		if key != "" {
			m.lay.sortCols = append(m.lay.sortCols, sortCol{x0: x, x1: x + width - 1, key: key})
		}
		x += width
	}
	addCol("", wMark, false, "")
	addCol("AGENT", c.agentW, false, "")
	addCol("CHAT", c.titleW, false, "")
	if c.sparkW > 0 {
		addCol("CPU HISTORY", c.sparkW, false, "cpu")
	}
	if c.memSparkW > 0 {
		addCol("MEM HISTORY", c.memSparkW, false, "mem")
	}
	if c.ctxSparkW > 0 {
		addCol("CONTEXT 3H", c.ctxSparkW, false, "context")
	}
	addCol("PROCS", wProcs, true, "procs")
	addCol("CPU%", wCPU, true, "cpu")
	addCol("MEM", wMem, true, "mem")
	if c.sched {
		addCol("WAIT%", wWait, true, "")
		addCol("IPC", wIPC, true, "")
		addCol("P%", wPCore, true, "")
	}
	if c.disk {
		addCol("DISK R/W", wRate, true, "disk")
	}
	if c.net {
		addCol("NET ↓/↑", wRate, true, "net")
	}
	if c.limit {
		addCol("LIMIT/H", wLimit, true, "limit")
	}
	addCol("STATE", wState, true, "")
	addCol("SEEN", wSeen, true, "recent")
	body := []string{styleHeader.Render(hdr.String())}

	// Flatten groups into lines. In tree mode a chat's subagents follow it:
	// Codex child threads with processes as full rows (refreshView put them
	// right after their parent), other subagents as info rows.
	var refs []rowRef
	selLine := 0
	var pending []rowRef // info rows for the current parent, after its children
	flush := func() {
		refs = append(refs, pending...)
		pending = nil
	}
	for i, g := range m.groups {
		child := m.tree && m.nestedChild(g)
		if !child {
			flush()
		}
		if !child && m.byProject && g.Kind == monitor.KindChat && (i == 0 || m.groups[i-1].Project.Key != g.Project.Key || m.nestedChild(m.groups[i-1]) && m.parentOf(m.groups[i-1]).Project.Key != g.Project.Key) {
			refs = append(refs, rowRef{group: -2, proc: -1, project: g.Project.Key})
		}
		if g.Kind != monitor.KindChat && (i == 0 || m.groups[i-1].Kind == monitor.KindChat) {
			refs = append(refs, rowRef{group: -1, proc: -1}) // divider before infrastructure
		}
		if i == m.sel {
			selLine = len(refs)
		}
		refs = append(refs, rowRef{group: i, proc: -1, child: child})
		if m.tree && !child {
			for j, sa := range g.Subagents {
				if sa.Key == "" || m.groupByKey(sa.Key) < 0 {
					pending = append(pending, rowRef{group: -3, proc: j, parent: i})
				}
			}
		}
	}
	flush()
	rows := h - 3
	if selLine < m.offset {
		m.offset = selLine
	}
	if selLine >= m.offset+rows {
		m.offset = selLine - rows + 1
	}
	m.offset = max(min(m.offset, len(refs)-rows), 0)

	m.lay.chatsTop, m.lay.chatsBottom = y0, y0+h-1
	m.lay.chatsHeaderY = y0 + 1
	m.lay.chatsDataY = y0 + 2

	cores := float64(max(m.snap.NumCPU, 1))
	for li := m.offset; li < len(refs) && li < m.offset+rows; li++ {
		ref := refs[li]
		m.lay.chatRows = append(m.lay.chatRows, ref)
		if ref.group == -2 {
			body = append(body, m.projectRow(ref.project, c))
			continue
		}
		if ref.group == -3 {
			body = append(body, m.subagentRow(m.groups[ref.parent], ref.proc, c))
			continue
		}
		if ref.group < 0 {
			label := " shared hosts & desktop apps "
			body = append(body, styleDim.Render("──"+label+strings.Repeat("─", max(inner-2-len(label), 0))))
			continue
		}
		g := m.groups[ref.group]
		selected := ref.group == m.sel
		marker := "  "
		if selected {
			marker = "▌ "
		}
		label := agentLabel(g)
		if m.byProject && g.Kind == monitor.KindChat {
			label = strings.Repeat(" ", projectIndent) + label
		}
		agent := agentStyle(g.Agent).Render(fit(label, c.agentW))
		title := styleText.Render(g.Title)
		if ref.child {
			agent = strings.Repeat(" ", c.agentW)
			title = styleDim.Render("↳ ") + agentStyle(g.Agent).Render(m.subagentTitle(g)) + styleDim.Render("  "+g.Title)
		}
		if g.Kind != monitor.KindChat {
			title = styleDim.Render(g.Title)
		}
		line := marker + agent + fit(title, c.titleW)
		if c.sparkW > 0 {
			hist := m.history[g.Key]
			scaled := make([]float64, len(hist))
			for j, v := range hist {
				// One full core reads as half height; saturates at two.
				scaled[j] = v / min(cores, 2)
			}
			line += sparkline(scaled, c.sparkW-1) + " "
		}
		if c.memSparkW > 0 {
			line += memSparkline(m.memHistory[g.Key], c.memSparkW-1) + " "
		}
		if c.ctxSparkW > 0 {
			line += contextSpark(g, c.ctxSparkW-1) + " "
		}
		line += padLeft(fmt.Sprint(len(g.Procs)), wProcs)
		line += gradStyle(g.CPUPct / 200).Render(padLeft(fmt.Sprintf("%.1f", g.CPUPct), wCPU))
		line += memStyle(g.Mem).Render(padLeft(format.Bytes(float64(g.Mem)), wMem))
		if c.sched {
			line += m.schedCells(g.Sched, g.CPUPct)
		}
		if c.disk {
			line += padLeft(format.RatePair(g.DiskReadRate, g.DiskWriteRate), wRate)
		}
		if c.net {
			line += padLeft(format.RatePair(g.NetInRate, g.NetOutRate), wRate)
		}
		if c.limit {
			line += m.limitCell(g)
		}
		line += stateStyle(g).Render(padLeft(stateLabel(g), wState))
		line += styleDim.Render(padLeft(format.Ago(g.UpdatedAt, m.snap.Time), wSeen))
		if selected {
			line = selectedRow(line, inner, m.focus == focusChats)
		}
		body = append(body, line)
	}
	if len(m.groups) == 0 {
		msg := "no running agent chats"
		if m.filter != "" {
			msg = "nothing matches /" + m.filter
		}
		body = append(body, styleDim.Render("  "+msg))
	}

	nChats := countChats(m.groups)
	title := fmt.Sprintf("chats %d", nChats)
	if m.opts.ShowHosts {
		title = fmt.Sprintf("chats %d · hosts %d", nChats, len(m.groups)-nChats)
	}
	if m.hiddenEnded > 0 {
		title += fmt.Sprintf(" · %d ended hidden (e)", m.hiddenEnded)
	}
	if s := m.limitsSummary(); s != "" {
		title += "  " + s
	}
	var right []string
	if m.paused {
		right = append(right, lipgloss.NewStyle().Foreground(colWarn).Render("paused"))
	}
	if m.filter != "" || m.filtering {
		cursor := ""
		if m.filtering {
			cursor = "▏"
		}
		right = append(right, styleDim.Render("filter ")+styleKey.Render(m.filter+cursor))
	}
	if m.tree {
		right = append(right, styleKey.Render("subagents"))
	}
	if m.byProject {
		right = append(right, styleKey.Render("by project"))
	}
	if m.frozen {
		right = append(right, lipgloss.NewStyle().Foreground(colWarn).Render("order frozen"))
	}
	right = append(right, styleDim.Render("sort ")+styleKey.Render(m.opts.Sort))
	return box(title, strings.Join(right, "  "), body, w, h, m.focus == focusChats)
}

func (m *model) detailPanel(w, y0, h int) string {
	m.lay.procsTop, m.lay.procsBottom = y0, y0+h-1
	m.lay.procsDataY = y0 + 4
	g := m.selected()
	if g == nil {
		return box("processes", "", nil, w, h, m.focus == focusProcs)
	}
	inner := boxInner(w)
	body := m.chatInfo(g, inner)

	const wPID, wThr, wRateS, wCPUs = 8, 5, 8, 10
	net := m.snap.NetEnabled
	// Trailing columns: I/O by default, scheduling with s.
	var tailHdr string
	tailW := wThr + wRate
	if net {
		tailW += wRate
	}
	pinCol := false
	if m.sched {
		tailW = wSched + 2*wRateS
		pinCol = control.CanPinCPUs
		if pinCol {
			tailW += wCPUs
		}
		tailHdr = padLeft("WAIT%", wWait) + padLeft("IPC", wIPC) + padLeft("P%", wPCore) + padLeft("CSW/s", wRateS) + padLeft("PGIN/s", wRateS)
		if pinCol {
			tailHdr += padLeft("CPUS", wCPUs)
		}
	} else {
		tailHdr = padLeft("THR", wThr) + padLeft("DISK R/W", wRate)
		if net {
			tailHdr += padLeft("NET ↓/↑", wRate)
		}
	}
	// CPU and memory history per process, when there is room.
	const wHist = 11
	hist := inner >= 120
	histHdr := ""
	if hist {
		tailW += 2 * wHist
		histHdr = " " + fit("CPU HIST", wHist-1) + " " + fit("MEM HIST", wHist-1)
	}
	cmdW := max(inner-wPID-wCPU-wMem-tailW, 10)
	hdr := padLeft("PID", wPID-1) + " " + fit("COMMAND", cmdW) + padLeft("CPU%", wCPU) + padLeft("MEM", wMem) + histHdr + tailHdr
	body = append(body, styleHeader.Render(hdr))

	rows := h - 5
	if m.procSel < m.procOffset {
		m.procOffset = m.procSel
	}
	if m.procSel >= m.procOffset+rows {
		m.procOffset = m.procSel - rows + 1
	}
	m.procOffset = max(min(m.procOffset, len(g.Procs)-rows), 0)
	for i := m.procOffset; i < len(g.Procs) && i < m.procOffset+rows; i++ {
		p := g.Procs[i]
		m.lay.procRows = append(m.lay.procRows, i)
		cmd := styleDim.Render(p.Tree) + m.procName(p)
		if len(p.Listen) > 0 {
			cmd += lipgloss.NewStyle().Foreground(colWarn).Render(" " + format.Ports(p.Listen))
		}
		cmd += styleDim.Render(p.Args())
		cpu := padLeft(fmt.Sprintf("%.1f", p.CPUPct), wCPU)
		mem := padLeft(format.Bytes(float64(p.Mem)), wMem)
		nums := styleDim.Render(cpu + mem)
		if !p.Idle() {
			nums = gradStyle(p.CPUPct/200).Render(cpu) + memStyle(p.Mem).Render(mem)
		}
		line := padLeft(fmt.Sprint(p.PID), wPID-1) + " " + fit(cmd, cmdW) + nums
		if hist {
			line += " " + m.procSparks(p, wHist-1)
		}
		if m.sched {
			line += m.schedCells(p.Sched, p.CPUPct) +
				styleDim.Render(padLeft(rateCount(p.CSwRate), wRateS)+padLeft(rateCount(p.PageInRate), wRateS))
			if pinCol {
				line += styleText.Render(padLeft(dashIf(p.CPUs), wCPUs))
			}
		} else {
			line += styleDim.Render(padLeft(fmt.Sprint(p.Threads), wThr) + padLeft(format.RatePair(p.DiskReadRate, p.DiskWriteRate), wRate))
			if net {
				line += styleDim.Render(padLeft(format.RatePair(p.NetInRate, p.NetOutRate), wRate))
			}
		}
		if m.focus == focusProcs && i == m.procSel {
			line = selectedRow(line, inner, true)
		}
		body = append(body, line)
	}
	title := agentStyle(g.Agent).Render(g.Agent) + " " + styleTitle.Render(g.Title)
	right := styleDim.Render(fmt.Sprintf("%d procs · %.1f%% cpu · %s", len(g.Procs), g.CPUPct, format.Bytes(float64(g.Mem))))
	return box(title, right, body, w, h, m.focus == focusProcs)
}

func (m *model) footer(w int) string {
	if m.quitAsk {
		n := len(m.guard.Interventions())
		q := lipgloss.NewStyle().Foreground(theme.GuardHigh).Bold(true).Render(fmt.Sprintf(" %d guardian interventions are in effect.", n))
		return fit(q+styleDim.Render(" Quitting stops the guardian. ")+
			styleKey.Render("r")+styleDim.Render(" restore all & quit  ")+
			styleKey.Render("k")+styleDim.Render(" keep & quit  ")+
			styleKey.Render("esc")+styleDim.Render(" cancel"), w)
	}
	if m.confirm != nil {
		return m.confirmFooter(w)
	}
	if m.prompt != nil {
		return fit(" "+styleKey.Render(m.prompt.label)+m.prompt.value+"▏ "+styleDim.Render("enter apply · esc cancel"), w)
	}
	if m.filtering {
		return fit(" "+styleKey.Render("/")+m.filter+"▏ "+styleDim.Render("enter apply · esc clear"), w)
	}
	// The most useful keys for the current view, as many as fit; the full
	// list is behind ?.
	var keys []keyHint
	switch {
	case m.helpView:
		keys = []keyHint{{"?/esc", "close help"}}
	case m.logv != nil && !m.guardView && m.logv.tr != nil:
		keys = []keyHint{{"↑↓", "select"}, {"enter/→", "expand"}, {"←", "collapse"}, {"x", "expand all"},
			{"End/F", "follow"}, {"pgup/pgdn", "page"}, {"esc", "close"}}
	case m.logv != nil && !m.guardView:
		keys = []keyHint{{"↑↓", "scroll"}, {"End/F", "follow"}, {"pgup/pgdn", "page"}, {"esc", "close"}}
	case m.guardView:
		keys = []keyHint{{"↑↓", "select"}, {"r", "restore"}, {"R", "restore all"}, {"G", "on/off"}, {"Y", "ARM"}, {"l/esc", "back"}}
	case m.selected() != nil && m.selected().Ended:
		keys = []keyHint{{"K", "end leftovers"}, {"enter", "resume…"}, {"↑↓", "select"}, {"o", "log"}, {"z", "pause"},
			{"G", "guardian"}, {"/", "filter"}, {"tab", "procs"}}
	default:
		keys = []keyHint{{"↑↓", "select"}, {"enter", "go to"}, {"o", "log"}, {"t", "subagents"}, {"z", "pause"},
			{"G", "guardian"}, {"/", "filter"}, {"tab", "procs"}, {"s", "sched"}, {"P", "projects"}, {"a", "pin"}, {"f", "freeze"}}
	}
	tail := []keyHint{{"?", "help"}, {"q", "quit"}}
	render := func(k keyHint) string { return styleKey.Render(k.k) + " " + styleDim.Render(k.d) + "  " }
	tailW := 0
	for _, k := range tail {
		tailW += ansi.StringWidth(render(k))
	}
	var b strings.Builder
	b.WriteString(" ")
	used := 1
	for _, k := range keys {
		r := render(k)
		if used+ansi.StringWidth(r)+tailW > w {
			break
		}
		b.WriteString(r)
		used += ansi.StringWidth(r)
	}
	for _, k := range tail {
		b.WriteString(render(k))
	}
	if m.err != nil {
		b.WriteString(lipgloss.NewStyle().Foreground(colErr).Render(m.err.Error()))
	} else if m.snap.NetErr != nil {
		b.WriteString(lipgloss.NewStyle().Foreground(colWarn).Render("net: " + m.snap.NetErr.Error()))
	}
	return fit(b.String(), w)
}

func agentStyle(agent string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(theme.AgentColor(agent)).Bold(true)
}

func agentLabel(g *monitor.Group) string {
	switch g.Kind {
	case monitor.KindHost:
		return "⚙ " + g.Agent
	case monitor.KindApp:
		return "▣ " + g.Agent
	}
	if g.Inferred {
		return "◌ " + g.Agent // attributed by working directory
	}
	return "● " + g.Agent
}

func stateLabel(g *monitor.Group) string {
	switch {
	case g.Paused():
		return "paused"
	case g.Stopped > 0:
		return fmt.Sprintf("⏸%d/%d", g.Stopped, len(g.Procs))
	case g.Status != "":
		return g.Status
	case g.Kind != monitor.KindChat:
		return g.Kind
	case g.CPUPct >= 5:
		return "active"
	}
	return "-"
}

func stateStyle(g *monitor.Group) lipgloss.Style {
	if g.Stopped > 0 {
		return lipgloss.NewStyle().Foreground(colWarn).Bold(true)
	}
	switch stateLabel(g) {
	case "busy", "active", "working":
		return lipgloss.NewStyle().Foreground(colOK)
	case "orphaned", "waiting", "paused":
		return lipgloss.NewStyle().Foreground(colWarn)
	case "ended":
		if g.Ended {
			return lipgloss.NewStyle().Foreground(colWarn)
		}
	}
	return styleDim
}

func memStyle(b uint64) lipgloss.Style {
	// 0 → green, 4G and up → red.
	return gradStyle(float64(b) / (4 << 30))
}

func countChats(gs []*monitor.Group) int {
	n := 0
	for _, g := range gs {
		if g.Kind == monitor.KindChat {
			n++
		}
	}
	return n
}

func (m *model) procName(p *monitor.Proc) string {
	if p.Stopped {
		return lipgloss.NewStyle().Foreground(colWarn).Bold(true).Render("⏸ " + p.Name)
	}
	if m.pins[keyOf(p)] || p.CPUs != "" {
		return lipgloss.NewStyle().Foreground(theme.GuardElevated).Bold(true).Render("⚲ " + p.Name)
	}
	if iv := m.guard.InterventionFor(p); iv != nil && iv.Action == "deprioritize" {
		return lipgloss.NewStyle().Foreground(theme.Codex).Bold(true).Render("↓ " + p.Name)
	}
	return styleText.Render(p.Name)
}

// chatInfo is the two-line header of the process pane: where the chat
// lives and what it runs, then its working directory.
func (m *model) chatInfo(g *monitor.Group, w int) []string {
	where := ""
	switch {
	case g.Kind == monitor.KindChat && g.Desktop:
		where = g.DesktopName
		if where == "" {
			where = "desktop app"
		}
	case g.TTY != "":
		where = strings.TrimPrefix(g.TTY, "/dev/")
	case g.Kind == monitor.KindApp:
		where = "desktop app"
	case g.Kind == monitor.KindHost:
		where = "shared host"
	}
	var left []string
	if where != "" {
		chip := lipgloss.NewStyle().Background(theme.AgentColor(g.Agent)).Foreground(lipgloss.Color("#1b1f27")).Bold(true)
		left = append(left, chip.Render(" "+where+" "))
	}
	if g.Model != "" {
		left = append(left, styleText.Bold(true).Render(g.Model))
	}
	if g.Tokens > 0 {
		left = append(left, styleText.Render(format.Count(g.Tokens))+styleDim.Render(" tokens"))
	}
	if g.Idle {
		left = append(left, styleDim.Render("no running processes · last seen "+format.Ago(g.UpdatedAt, m.snap.Time)+" ago"))
	}
	if g.Ended {
		warn := lipgloss.NewStyle().Foreground(colWarn)
		chip := lipgloss.NewStyle().Background(colWarn).Foreground(lipgloss.Color("#1b1f27")).Bold(true)
		left = append(left[:0], chip.Render(" agent exited "))
		info := "left over"
		if !g.UpdatedAt.IsZero() {
			info += " · last active " + format.Ago(g.UpdatedAt, m.snap.Time) + " ago"
		}
		hint := "K ends them"
		if len(g.Resume) > 0 {
			hint += " · enter resumes the chat"
		}
		left = append(left, warn.Render(info), styleKey.Render(hint))
	}
	if g.Inferred {
		left = append(left, lipgloss.NewStyle().Foreground(colWarn).Render("◌ inferred from working directory"))
	}
	var right []string
	if g.Kind == monitor.KindChat {
		right = append(right, styleDim.Render("#")+styleText.Render(shortID(g.ID)))
	}
	if g.RootPID != 0 {
		right = append(right, styleDim.Render("pid ")+styleText.Render(fmt.Sprint(g.RootPID)))
	}
	l := strings.Join(left, "   ")
	r := strings.Join(right, styleDim.Render("  ·  "))
	gap := w - lipgloss.Width(l) - lipgloss.Width(r)
	line1 := l + strings.Repeat(" ", max(gap, 2)) + r

	line2 := ""
	if g.CWD != "" {
		dir, base := filepath.Split(format.Path(g.CWD))
		line2 = styleDim.Render("⌂ "+dir) + styleText.Bold(true).Render(base)
	}
	if u := m.usageInfo(g); u != "" {
		gap := w - lipgloss.Width(line2) - lipgloss.Width(u)
		line2 += strings.Repeat(" ", max(gap, 3)) + u
	}
	return []string{line1, line2}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// schedCells renders WAIT%, IPC and P-core share. Waiting is coloured by
// how long a process waits for a core relative to how long it runs; IPC
// turns red as it drops (stalls on memory).
func (m *model) schedCells(s monitor.Sched, cpuPct float64) string {
	caps := m.snap.SchedCaps
	wait := padLeft(fmt.Sprintf("%.0f", s.WaitPct), wWait)
	switch {
	case s.WaitPct < 1:
		wait = styleDim.Render(padLeft("-", wWait))
	case s.Contended(cpuPct):
		wait = gradStyle(1).Bold(true).Render(wait)
	default:
		wait = gradStyle(s.WaitPct / max(cpuPct, 1)).Render(wait)
	}
	ipc := styleDim.Render(padLeft("-", wIPC))
	if caps.IPC && s.IPC > 0 && cpuPct >= 1 {
		ipc = gradStyle(1 - (s.IPC-0.4)/2).Render(padLeft(fmt.Sprintf("%.2f", s.IPC), wIPC))
	}
	pc := styleDim.Render(padLeft("-", wPCore))
	if caps.PCore && s.PCorePct >= 0 && cpuPct >= 1 {
		pc = styleText.Render(padLeft(fmt.Sprintf("%.0f%%", s.PCorePct), wPCore))
	}
	return wait + ipc + pc
}

func rateCount(r float64) string {
	switch {
	case r < 1:
		return "-"
	case r < 1000:
		return fmt.Sprintf("%.0f", r)
	}
	return fmt.Sprintf("%.1fk", r/1000)
}

func dashIf(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// projectRow is a project heading in the chats table, with totals for its
// chats aligned to the table's columns.
func (m *model) projectRow(key string, c chatCols) string {
	var name string
	var chats, procs int
	var cpu float64
	var mem uint64
	for _, g := range m.groups {
		if g.Kind != monitor.KindChat || g.Project.Key != key {
			continue
		}
		name = g.Project.Name
		chats++
		procs += len(g.Procs)
		cpu += g.CPUPct
		mem += g.Mem
	}
	label := styleKey.Render("⌂ "+name) + styleDim.Render("  "+plural(chats, "chat"))
	line := strings.Repeat(" ", wMark) + fit(label, c.agentW+c.titleW+c.sparkW+c.memSparkW) +
		styleText.Bold(true).Render(padLeft(fmt.Sprint(procs), wProcs)) +
		gradStyle(cpu/200).Bold(true).Render(padLeft(fmt.Sprintf("%.1f", cpu), wCPU)) +
		memStyle(mem).Bold(true).Render(padLeft(format.Bytes(float64(mem)), wMem))
	return line
}

// nestedChild reports whether g is a Codex child thread whose parent chat is
// also listed, so tree mode shows it under that parent.
func (m *model) nestedChild(g *monitor.Group) bool {
	return g.ParentKey != "" && m.groupByKey(g.ParentKey) >= 0
}

func (m *model) parentOf(g *monitor.Group) *monitor.Group {
	if i := m.groupByKey(g.ParentKey); i >= 0 {
		return m.groups[i]
	}
	return g
}

func (m *model) groupByKey(key string) int {
	for i, g := range m.groups {
		if g.Key == key {
			return i
		}
	}
	return -1
}

// subagentTitle names a child thread as its parent lists it.
func (m *model) subagentTitle(g *monitor.Group) string {
	if i := m.groupByKey(g.ParentKey); i >= 0 {
		for _, sa := range m.groups[i].Subagents {
			if sa.Key == g.Key {
				return subagentName(sa)
			}
		}
	}
	return "subagent"
}

func subagentName(sa monitor.Subagent) string {
	name := sa.Name
	if sa.Type != "" && sa.Type != sa.Name {
		name += " (" + sa.Type + ")"
	}
	return name
}

// subagentRow is an info row for a subagent without processes of its own.
func (m *model) subagentRow(g *monitor.Group, j int, c chatCols) string {
	sa := g.Subagents[j]
	desc := ""
	if sa.Description != "" {
		desc = "  " + sa.Description
	}
	title := styleDim.Render("↳ ") + agentStyle(g.Agent).Render(subagentName(sa)) + styleDim.Render(desc)
	line := strings.Repeat(" ", wMark+c.agentW) + fit(title, c.titleW+c.sparkW+c.memSparkW) +
		styleDim.Render(padLeft("-", wProcs)+padLeft("-", wCPU)+padLeft("-", wMem))
	if c.sched {
		line += strings.Repeat(" ", wSched)
	}
	if c.disk {
		line += strings.Repeat(" ", wRate)
	}
	if c.net {
		line += strings.Repeat(" ", wRate)
	}
	state := styleDim.Render(padLeft("done", wState))
	if sa.Running {
		state = lipgloss.NewStyle().Foreground(colOK).Render(padLeft("running", wState))
	}
	return line + state + styleDim.Render(padLeft(format.Ago(sa.UpdatedAt, m.snap.Time), wSeen))
}

type keyHint struct{ k, d string }

// helpKey is one entry of the key reference: the keys (each drawn as a
// key cap) and what they do.
type helpKey struct {
	keys []string
	what string
}

// helpSections is the full key reference shown by ?.
var helpSections = []struct {
	title string
	keys  []helpKey
}{
	{"Chats", []helpKey{
		{[]string{"↑", "↓"}, "select (or click, wheel)"},
		{[]string{"enter"}, "go to the chat's tab or window (or double-click); an ended chat: asks to reopen it"},
		{[]string{"o"}, "follow its log; on a process, its output"},
		{[]string{"t"}, "show subagents under their chats"},
		{[]string{"P"}, "group by project"},
		{[]string{"tab"}, "chats ⇄ process pane"},
		{[]string{"/"}, "filter by title, folder, id, agent, model"},
		{[]string{"h"}, "show or hide shared hosts and apps"},
		{[]string{"e"}, "show or hide ended chats with nothing left running"},
		{[]string{"u"}, "show or hide LIMIT/H: % of the agent's weekly limit per hour (ainspect burn explains it)"},
		{[]string{"w"}, "show or hide CONTEXT: the chat's context size over the last 3 hours"},
	}},
	{"Sorting", []helpKey{
		{[]string{"←", "→"}, "change sort (or click a column header)"},
		{[]string{"c", "m", "d"}, "sort by cpu, memory, disk"},
		{[]string{"n", "p", "r"}, "sort by network, processes, recent"},
		{[]string{"←", "→"}, "…also limit use and context size"},
		{[]string{"f"}, "freeze row order, keep values live"},
	}},
	{"Actions", []helpKey{
		{[]string{"z"}, "pause / resume (a process: with its children)"},
		{[]string{"K"}, "end an ended chat's leftovers, or (process pane) one tool run"},
		{[]string{"a"}, "pin / unpin (macOS: efficiency cores)"},
		{[]string{"s"}, "scheduling: wait %, IPC, P-core share"},
	}},
	{"Guardian", []helpKey{
		{[]string{"G"}, "arm / disarm"},
		{[]string{"Y"}, "take over from ARM's guardian until you quit / hand back"},
		{[]string{"l"}, "interventions, history and log"},
		{[]string{"r", "R"}, "in that view: restore one / all"},
	}},
	{"Chat log", []helpKey{
		{[]string{"↑", "↓"}, "select tool calls"},
		{[]string{"enter", "←"}, "expand / collapse"},
		{[]string{"x"}, "all tool calls: collapsed · headlines · expanded"},
		{[]string{"End", "F"}, "follow live"},
	}},
	{"Display", []helpKey{
		{[]string{"+", "-"}, "refresh slower / faster"},
		{[]string{"space"}, "pause refreshing"},
		{[]string{"?"}, "this help"},
		{[]string{"q"}, "quit"},
	}},
}

var styleKeyCap = lipgloss.NewStyle().Background(theme.SelBg).Foreground(theme.Title).Bold(true)

func keyCaps(keys []string) string {
	caps := make([]string, len(keys))
	for i, k := range keys {
		caps[i] = styleKeyCap.Render(" " + k + " ")
	}
	return strings.Join(caps, " ")
}

// helpSection renders one section of the key reference at width w.
func helpSection(title string, keys []helpKey, w int) []string {
	capW := 0
	for _, k := range keys {
		capW = max(capW, ansi.StringWidth(keyCaps(k.keys)))
	}
	capW = min(capW, w/2)
	out := []string{styleHeader.Render("▍" + title)}
	for _, k := range keys {
		out = append(out, " "+fit(keyCaps(k.keys), capW)+"  "+fit(styleText.Render(k.what), w-capW-3))
	}
	return out
}

func (m *model) helpPanel(w, h int) string {
	inner := boxInner(w)
	cols := 1
	if inner >= 150 {
		cols = 2 // only when descriptions fit in full
	}
	gap := 4
	colW := (inner - gap*(cols-1)) / cols

	// Fill columns section by section, each into the shorter one.
	columns := make([][]string, cols)
	for _, sec := range helpSections {
		c := 0
		for i := range columns {
			if len(columns[i]) < len(columns[c]) {
				c = i
			}
		}
		if len(columns[c]) > 0 {
			columns[c] = append(columns[c], "")
		}
		columns[c] = append(columns[c], helpSection(sec.title, sec.keys, colW)...)
	}
	rows := 0
	for _, c := range columns {
		rows = max(rows, len(c))
	}
	body := []string{
		styleTitle.Render("ainspect") + styleDim.Render(" "+m.opts.Version+" · a top for AI coding agents"),
		styleDim.Render("Keys depend on the focused pane; the bar at the bottom shows the ones that apply."),
		"",
	}
	for r := range rows {
		var line strings.Builder
		for i, c := range columns {
			cell := ""
			if r < len(c) {
				cell = c[r]
			}
			if i > 0 {
				line.WriteString(strings.Repeat(" ", gap))
			}
			line.WriteString(fit(cell, colW))
		}
		body = append(body, line.String())
	}
	return box("keys", styleDim.Render("? or esc to close"), body, w, h, true)
}

// procSparks renders a process's CPU history (full height at two cores)
// and memory history (scaled to its own peak, at least 256 MB, so growth
// shows clearly), each w cells wide.
func (m *model) procSparks(p *monitor.Proc, w int) string {
	h := m.procHist[keyOf(p)]
	if h == nil {
		return strings.Repeat(" ", 2*w+1)
	}
	cpu := make([]float64, len(h.cpu))
	for i, v := range h.cpu {
		cpu[i] = v / 2
	}
	peak := float64(256 << 20)
	for _, v := range h.mem {
		peak = math.Max(peak, v)
	}
	mem := make([]float64, len(h.mem))
	for i, v := range h.mem {
		mem[i] = v / peak
	}
	return sparkline(cpu, w) + " " + sparkline(mem, w)
}

// memSparkline shows memory history scaled to its own peak (at least 1 GB),
// coloured by absolute size so a big chat stays red even when flat.
func memSparkline(hist []float64, w int) string {
	peak := float64(1 << 30)
	for _, v := range hist {
		peak = math.Max(peak, v)
	}
	if len(hist) > w {
		hist = hist[len(hist)-w:]
	}
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", w-len(hist)))
	for _, v := range hist {
		if v <= 0 {
			b.WriteString(styleDim.Render("·"))
			continue
		}
		i := int(math.Round(v / peak * float64(len(sparkChars)-1)))
		b.WriteString(memStyle(uint64(v)).Render(string(sparkChars[max(i, 0)])))
	}
	return b.String()
}
