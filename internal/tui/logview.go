package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/proc"
	"github.com/inferal-oss/ainspect/internal/tail"
	"github.com/inferal-oss/ainspect/internal/transcript"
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
	rows     []logRow
	lines    []string // rows' text

	// Chat logs only: tool-call groups and calls can be expanded.
	cursor string          // key of the selected row, "" when none
	global int             // expandNone, expandHeadlines or expandAll
	open   map[string]bool // per-row overrides of global
}

type logTickMsg struct{}

func logTick() tea.Cmd {
	return tea.Tick(400*time.Millisecond, func(time.Time) tea.Msg { return logTickMsg{} })
}

// openChatLog follows the selected chat's transcript.
func (m *model) openChatLog(g *monitor.Group) tea.Cmd {
	v := &logView{title: g.Title, agent: g.Agent, groupKey: g.Key, follow: true, open: map[string]bool{}}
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
	var rows []logRow
	switch {
	case v.tr != nil:
		rows = v.chatRows(w)
	case v.file != nil:
		for _, l := range v.file.Lines() {
			l = ansi.Strip(strings.ReplaceAll(l, "\t", "    "))
			for _, wl := range strings.Split(ansi.Hardwrap(l, w, true), "\n") {
				rows = append(rows, logRow{text: wl})
			}
		}
	}
	v.rows = rows
	v.lines = make([]string, len(rows))
	for i, r := range rows {
		v.lines[i] = r.text
	}
	v.cacheKey = key
	return v.lines
}

// Per-kind rendering of transcript entries.
var entryLimits = map[string]int{
	transcript.User: 30, transcript.Assistant: 40, transcript.Tool: 6,
	transcript.Result: 8, transcript.Reasoning: 4,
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
	m.lay.logDataY, m.lay.logStart = y0+1+len(body), start
	for i := start; i < end; i++ {
		line := lines[i]
		if v.cursor != "" && v.rows[i].key == v.cursor {
			line = selectedRow(line, inner, true)
		}
		body = append(body, line)
	}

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
	if v.tr != nil {
		status = styleDim.Render("tools ") + styleKey.Render(expandNames[v.global]) + styleDim.Render(" (x) · ") + status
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
	if v.tr != nil && m.chatLogKey(k, page) {
		return true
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

// chatLogKey handles navigation and expansion in a chat log: ↑↓ move a
// cursor over tool groups and calls, enter/space/→ toggle, ← closes or
// jumps to the enclosing group, x cycles expand-all.
func (m *model) chatLogKey(k string, page int) bool {
	v := m.logv
	switch k {
	case "x":
		v.global = (v.global + 1) % len(expandNames)
		v.open = map[string]bool{}
		v.version++
		m.notify(msgInfo, "Tool calls "+expandNames[v.global], "x cycles collapsed · headlines · expanded")
	case "up", "k":
		m.moveLogCursor(-1, page)
	case "down", "j":
		m.moveLogCursor(1, page)
	case "enter", " ", "right", "l":
		if v.cursor == "" {
			m.moveLogCursor(0, page)
		}
		m.toggleLogRow(v.cursor, nil)
	case "left", "h":
		if i := v.rowIndex(v.cursor); i >= 0 {
			r := v.rows[i]
			if r.open {
				m.toggleLogRow(r.key, ptr(false))
			} else if r.group != "" && r.group != r.key {
				v.cursor = r.group
				m.toggleLogRow(r.group, ptr(false))
			}
		}
	default:
		return false
	}
	m.keepCursorVisible(page)
	return true
}

func ptr[T any](v T) *T { return &v }

func (v *logView) rowIndex(key string) int {
	if key == "" {
		return -1
	}
	for i, r := range v.rows {
		if r.key == key {
			return i
		}
	}
	return -1
}

// moveLogCursor moves to the next selectable row in direction d; d == 0
// (or no cursor yet) picks the last selectable row on screen.
func (m *model) moveLogCursor(d, page int) {
	v := m.logv
	v.follow = false
	i := v.rowIndex(v.cursor)
	if i < 0 || d == 0 {
		end := len(v.rows) - v.scroll
		for j := end - 1; j >= 0; j-- {
			if v.rows[j].key != "" {
				v.cursor = v.rows[j].key
				return
			}
		}
		return
	}
	for j := i + d; j >= 0 && j < len(v.rows); j += d {
		if v.rows[j].key != "" {
			v.cursor = v.rows[j].key
			return
		}
	}
	if d < 0 {
		m.scrollLog(-page, page) // at the top: load earlier history
	}
}

// toggleLogRow opens or closes a group or call; to forces a state.
func (m *model) toggleLogRow(key string, to *bool) {
	v := m.logv
	i := v.rowIndex(key)
	if i < 0 {
		return
	}
	open := !v.rows[i].open
	if to != nil {
		open = *to
	}
	v.open[key] = open
	v.version++
	m.logLines(v.cacheW())
}

// keepCursorVisible scrolls so the cursor row is on screen.
func (m *model) keepCursorVisible(page int) {
	v := m.logv
	i := v.rowIndex(v.cursor)
	if i < 0 {
		return
	}
	rows := max(m.lay.procsBottom-m.lay.logDataY, 1)
	end := len(v.rows) - v.scroll
	start := end - rows
	switch {
	case i < start:
		v.scroll = len(v.rows) - (i + rows)
	case i >= end:
		v.scroll = len(v.rows) - i - 1
	}
	v.scroll = max(v.scroll, 0)
	v.follow = false
}

// clickLog selects and toggles the clicked tool group or call.
func (m *model) clickLog(y int) {
	v := m.logv
	i := m.lay.logStart + (y - m.lay.logDataY)
	if y < m.lay.logDataY || i < 0 || i >= len(v.rows) || v.rows[i].key == "" {
		return
	}
	v.cursor = v.rows[i].key
	v.follow = false
	m.toggleLogRow(v.cursor, nil)
}
