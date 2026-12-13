package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yrashk/ainspect/internal/agents"
	"github.com/yrashk/ainspect/internal/monitor"
	"github.com/yrashk/ainspect/internal/proc"
	"github.com/yrashk/ainspect/internal/tail"
	"github.com/yrashk/ainspect/internal/theme"
	"github.com/yrashk/ainspect/internal/transcript"
)

// logView follows a chat transcript or a process's output file in the
// bottom panel.
type logView struct {
	title    string
	agent    string
	groupKey string

	tr      *transcript.Transcript // chat log
	file    *tail.File             // process output
	about   []string               // stdio summary (process view)
	empty   string                 // shown when there is nothing to follow
	follow  bool
	scroll  int // lines above the bottom
	version int // bumped when content changes, for the wrap cache

	cacheKey [2]int
	lines    []string
}

type logTickMsg struct{}

func logTick() tea.Cmd {
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return logTickMsg{} })
}

// openChatLog follows the selected chat's transcript.
func (m *model) openChatLog(g *monitor.Group) tea.Cmd {
	v := &logView{title: g.Title, agent: g.Agent, groupKey: g.Key, follow: true}
	path := g.Transcript
	if path == "" && g.Agent == "claude" && g.Kind == monitor.KindChat {
		path = transcript.ClaudePath(agents.ClaudeDir(), g.ID)
	}
	switch {
	case g.Kind != monitor.KindChat:
		v.empty = "shared hosts and desktop apps have no chat log of their own"
	case path == "":
		v.empty = "no transcript found for this chat"
	default:
		tr, err := transcript.Open(g.Agent, path)
		if err != nil {
			v.empty = "cannot read transcript: " + err.Error()
		} else {
			v.tr = tr
		}
	}
	m.logv = v
	m.focus = focusProcs
	return logTick()
}

// openStdio shows where a process's standard streams go and follows its
// output when it is written to a file.
func (m *model) openStdio(g *monitor.Group, p *monitor.Proc) tea.Cmd {
	v := &logView{title: fmt.Sprintf("%s (pid %d)", p.Name, p.PID), agent: g.Agent, groupKey: g.Key, follow: true}
	fds, err := proc.FDs(p.PID)
	if err != nil {
		v.empty = "cannot inspect this process's files: " + err.Error()
		m.logv, m.focus = v, focusProcs
		return logTick()
	}
	byNum := map[int]proc.FD{}
	for _, fd := range fds {
		byNum[fd.Num] = fd
	}
	names := []string{"stdin ", "stdout", "stderr"}
	for i, name := range names {
		v.about = append(v.about, styleDim.Render(name+" ")+m.describeFD(g, p, byNum[i], i))
	}

	// Follow stdout if it is a file, else stderr, else another log the
	// process is writing.
	target := ""
	for _, n := range []int{1, 2} {
		if fd, ok := byNum[n]; ok && fd.Writes() {
			target = fd.Path
			break
		}
	}
	if target == "" {
		for _, fd := range fds {
			if fd.Num > 2 && fd.Writes() && looksLikeLog(fd.Path) {
				target = fd.Path
				v.about = append(v.about, styleDim.Render("log    ")+styleText.Render(fd.Path)+styleDim.Render(" (open for writing)"))
				break
			}
		}
	}
	if target != "" {
		f, err := tail.Open(target, 256<<10)
		if err != nil {
			v.empty = "cannot read " + target + ": " + err.Error()
		} else {
			v.file = f
			v.title += " → " + filepath.Base(target)
		}
	} else {
		v.empty = "nothing to follow: output goes to a pipe or terminal, not a file. " +
			"Pipes can't be read without stealing the data from the agent; the agent's chat log (o on the chat) shows the output once it lands."
	}
	m.logv, m.focus = v, focusProcs
	return logTick()
}

// describeFD explains where a standard stream goes.
func (m *model) describeFD(g *monitor.Group, p *monitor.Proc, fd proc.FD, n int) string {
	switch fd.Type {
	case "":
		return styleDim.Render("closed")
	case proc.FDFile:
		return styleText.Render(fd.Path)
	case proc.FDTTY:
		return styleText.Render("terminal "+fd.Path) + styleDim.Render(" (g on the chat goes there)")
	case proc.FDSocket:
		return styleText.Render("socket")
	case proc.FDPipe:
		if peer := m.pipePeer(g, p, fd); peer != "" {
			dir := "read by"
			if n == 0 {
				dir = "written by"
			}
			return styleText.Render("pipe "+dir+" ") + styleText.Bold(true).Render(peer)
		}
		return styleText.Render("pipe")
	}
	if fd.Path != "" {
		return styleText.Render(fd.Path)
	}
	return styleDim.Render(fd.Type)
}

// pipePeer finds the process holding the other end of a pipe among the
// process's ancestors and its chat's processes.
func (m *model) pipePeer(g *monitor.Group, p *monitor.Proc, fd proc.FD) string {
	candidates := map[int]string{}
	for _, q := range g.Procs {
		if q.PID != p.PID {
			candidates[q.PID] = q.Name
		}
	}
	if infos, err := proc.List(); err == nil {
		parent := map[int]proc.Info{}
		for _, in := range infos {
			parent[in.PID] = in
		}
		for pid, i := parent[p.PID].PPID, 0; pid > 1 && i < 6; i++ {
			candidates[pid] = parent[pid].Name
			pid = parent[pid].PPID
		}
	}
	for pid, name := range candidates {
		fds, err := proc.FDs(pid)
		if err != nil {
			continue
		}
		for _, other := range fds {
			if proc.PipePeer(fd, other) {
				return fmt.Sprintf("%s (pid %d)", name, pid)
			}
		}
	}
	return ""
}

func looksLikeLog(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".log", ".txt", ".out", ".err", ".jsonl":
		return true
	}
	return false
}

// pollLog picks up new content and keeps the view pinned when following.
func (m *model) pollLog() {
	v := m.logv
	if v == nil {
		return
	}
	n := 0
	switch {
	case v.tr != nil:
		n, _ = v.tr.Poll()
	case v.file != nil:
		n, _ = v.file.Poll()
	}
	if n > 0 {
		v.version++
		if !v.follow {
			// Keep the same lines in view while new ones arrive below.
			v.scroll += m.newLineCount(n)
		}
	}
}

// newLineCount estimates how many display lines n new items add; it only
// needs to keep a paused view steady, so it rebuilds and diffs.
func (m *model) newLineCount(int) int {
	before := len(m.logv.lines)
	m.logv.cacheKey = [2]int{}
	m.logLines(m.logv.cacheW())
	return max(len(m.logv.lines)-before, 0)
}

func (v *logView) cacheW() int { return v.cacheKey[0] }

// scrollLog moves the view; reaching the top loads earlier content.
func (m *model) scrollLog(d int, page int) {
	v := m.logv
	if v == nil {
		return
	}
	v.scroll = max(v.scroll-d, 0)
	v.follow = v.scroll == 0
	top := len(v.lines) - page
	if v.scroll >= top {
		loaded := 0
		switch {
		case v.tr != nil && !v.tr.AtStart():
			loaded, _ = v.tr.LoadEarlier()
		case v.file != nil && !v.file.AtStart():
			loaded, _ = v.file.LoadEarlier(256 << 10)
		}
		if loaded > 0 {
			v.version++
			v.cacheKey = [2]int{}
			m.logLines(v.cacheW())
		}
		v.scroll = min(v.scroll, max(len(v.lines)-page, 0))
	}
}

// logLines renders the content to display lines at width w, cached.
func (m *model) logLines(w int) []string {
	v := m.logv
	key := [2]int{w, v.version}
	if v.cacheKey == key && v.lines != nil {
		return v.lines
	}
	var out []string
	switch {
	case v.tr != nil:
		out = renderEntries(v.tr.Entries(), v.agent, w)
	case v.file != nil:
		for _, l := range v.file.Lines() {
			l = ansi.Strip(strings.ReplaceAll(l, "\t", "    "))
			out = append(out, strings.Split(ansi.Hardwrap(l, w, true), "\n")...)
		}
	}
	v.lines, v.cacheKey = out, key
	return out
}

// Per-kind rendering of transcript entries.
var entryLimits = map[string]int{
	transcript.User: 30, transcript.Assistant: 40, transcript.Tool: 6,
	transcript.Result: 8, transcript.Reasoning: 4,
}

func renderEntries(entries []transcript.Entry, agent string, w int) []string {
	var out []string
	agentName := lipgloss.NewStyle().Foreground(theme.AgentColor(agent)).Bold(true)
	textW := max(w-4, 10)
	for _, e := range entries {
		ts := styleDim.Render(e.Time.Local().Format("15:04:05") + "  ")
		var head string
		body := styleText
		switch e.Kind {
		case transcript.User:
			head = styleKey.Render("▶ you")
		case transcript.Assistant:
			head = agentName.Render("◀ " + agent)
		case transcript.Tool:
			head = lipgloss.NewStyle().Foreground(theme.Codex).Render("⚙ " + e.Title)
			body = styleDim
		case transcript.Result:
			head = styleDim.Render("↳ result")
			if e.Error {
				head = lipgloss.NewStyle().Foreground(colErr).Render("↳ error")
			}
			body = styleDim
		case transcript.Reasoning:
			head = styleDim.Italic(true).Render("… thinking")
			body = styleDim.Italic(true)
		}
		text := strings.TrimRight(ansi.Strip(strings.ReplaceAll(e.Text, "\t", "    ")), "\n ")
		lines := strings.Split(ansi.Wrap(text, textW, " "), "\n")
		limit := entryLimits[e.Kind]
		more := 0
		if limit > 0 && len(lines) > limit {
			more = len(lines) - limit
			lines = lines[:limit]
		}
		// Short single-line items sit on the header line.
		if len(lines) == 1 && ansi.StringWidth(lines[0]) <= w-ansi.StringWidth(ts+head)-2 {
			out = append(out, ts+head+"  "+body.Render(lines[0]))
			continue
		}
		out = append(out, ts+head)
		for _, l := range lines {
			out = append(out, "  "+body.Render(l))
		}
		if more > 0 {
			out = append(out, styleDim.Render(fmt.Sprintf("  … %d more lines", more)))
		}
	}
	return out
}

// logPanel renders the followed log in the bottom panel.
func (m *model) logPanel(w, y0, h int) string {
	v := m.logv
	m.lay.procsTop, m.lay.procsBottom = y0, y0+h-1
	inner := boxInner(w)
	body := append([]string{}, v.about...)
	rows := h - 2 - len(body)
	if v.empty != "" {
		for _, l := range strings.Split(ansi.Wrap(v.empty, inner, " "), "\n") {
			body = append(body, styleDim.Render(l))
		}
		return box(v.title, "", body, w, h, true)
	}
	lines := m.logLines(inner)
	if v.follow {
		v.scroll = 0
	}
	v.scroll = min(v.scroll, max(len(lines)-rows, 0))
	end := len(lines) - v.scroll
	start := max(end-rows, 0)
	body = append(body, lines[start:end]...)

	kind := "chat log"
	if v.file != nil {
		kind = "output"
	}
	status := lipgloss.NewStyle().Foreground(colOK).Render("● live")
	if !v.follow {
		status = lipgloss.NewStyle().Foreground(colWarn).Render(fmt.Sprintf("⏸ %d lines up · End to follow", v.scroll))
	}
	if start == 0 && ((v.tr != nil && v.tr.AtStart()) || (v.file != nil && v.file.AtStart())) {
		status = styleDim.Render("beginning · ") + status
	}
	return box(kind+" · "+v.title, status, body, w, h, true)
}

// logKey handles keys while a log is open. It reports whether it used k.
func (m *model) logKey(k string) bool {
	v := m.logv
	page := max(m.height/2, 5)
	switch k {
	case "esc":
		m.logv = nil
		return true
	case "o":
		// o on another chat switches the log to it; otherwise it closes.
		if g := m.selected(); g != nil && m.focus == focusChats && g.Key != v.groupKey {
			return false
		}
		m.logv = nil
		return true
	case "tab":
		return false
	}
	if m.focus != focusProcs {
		return false
	}
	switch k {
	case "up", "k":
		m.scrollLog(-1, page)
	case "down", "j":
		m.scrollLog(1, page)
	case "pgup", "b":
		m.scrollLog(-page, page)
	case "pgdown", " ":
		m.scrollLog(page, page)
	case "home":
		m.scrollLog(-len(v.lines), page)
	case "end", "F":
		v.follow, v.scroll = true, 0
	default:
		return false
	}
	return true
}
