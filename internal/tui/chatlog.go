package tui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/transcript"
)

// A chat log is shown as blocks: messages, and groups of consecutive tool
// calls between them. Groups collapse to one line, expand to one headline
// per call, and calls expand to their input and output.

// Expansion levels for the "expand all" toggle.
const (
	expandNone      = iota // groups collapsed
	expandHeadlines        // groups open, calls collapsed
	expandAll              // everything open
)

var expandNames = [...]string{"collapsed", "headlines", "expanded"}

type call struct {
	key    string
	tool   *transcript.Entry
	result *transcript.Entry
}

type groupItem struct {
	call  *call
	think *transcript.Entry
}

type toolGroup struct {
	key   string
	items []groupItem
}

func (g *toolGroup) calls() []*call {
	var out []*call
	for _, it := range g.items {
		if it.call != nil {
			out = append(out, it.call)
		}
	}
	return out
}

type logBlock struct {
	msg   *transcript.Entry
	group *toolGroup
}

// buildBlocks groups entries: user and assistant messages stand alone;
// everything between them (tool calls, results, reasoning) forms a group.
func buildBlocks(entries []transcript.Entry) []logBlock {
	var blocks []logBlock
	var cur *toolGroup
	byID := map[string]*call{}
	var pending []*call // calls without a result, for unpaired results
	for i := range entries {
		e := &entries[i]
		switch e.Kind {
		case transcript.User, transcript.Assistant:
			cur = nil
			blocks = append(blocks, logBlock{msg: e})
			continue
		}
		if e.Turn != "" {
			continue // a harness turn boundary: not for display
		}
		if cur == nil {
			cur = &toolGroup{key: fmt.Sprintf("g:%s:%d", e.Time.Format("150405.000"), i)}
			blocks = append(blocks, logBlock{group: cur})
		}
		switch e.Kind {
		case transcript.Reasoning:
			cur.items = append(cur.items, groupItem{think: e})
		case transcript.Tool:
			c := &call{key: callKey(e, i), tool: e}
			if e.CallID != "" {
				byID[e.CallID] = c
			}
			pending = append(pending, c)
			cur.items = append(cur.items, groupItem{call: c})
		case transcript.Result:
			c := byID[e.CallID]
			if c == nil && e.CallID == "" && len(pending) > 0 {
				c = pending[0] // unpaired: the oldest call still waiting
			}
			if c == nil || c.result != nil {
				// A result whose call we never saw (it predates the loaded
				// window): show it on its own.
				cur.items = append(cur.items, groupItem{call: &call{key: callKey(e, i), result: e}})
				continue
			}
			c.result = e
			for j, p := range pending {
				if p == c {
					pending = append(pending[:j], pending[j+1:]...)
					break
				}
			}
		}
	}
	// A group keeps the key of its first call so its expansion state
	// survives new calls being appended to it.
	for _, b := range blocks {
		if b.group != nil {
			if cs := b.group.calls(); len(cs) > 0 {
				b.group.key = "g:" + cs[0].key
			}
		}
	}
	return blocks
}

func callKey(e *transcript.Entry, i int) string {
	if e.CallID != "" {
		return "c:" + e.CallID
	}
	return fmt.Sprintf("c:%s:%d", e.Time.Format("150405.000"), i)
}

// logRow is one display line; rows with a key can be selected and toggled.
type logRow struct {
	text  string
	key   string
	group string // enclosing group's key, for ← on a call
	open  bool   // for selectable rows: currently expanded
}

func (v *logView) groupOpen(g *toolGroup) bool {
	if len(g.calls()) <= 1 {
		return true // a single call needs no group line
	}
	if o, ok := v.open[g.key]; ok {
		return o
	}
	return v.global >= expandHeadlines
}

func (v *logView) callOpen(c *call) bool {
	if o, ok := v.open[c.key]; ok {
		return o
	}
	return v.global >= expandAll
}

// chatRows renders the transcript at width w.
func (v *logView) chatRows(w int) []logRow {
	var out []logRow
	for _, b := range buildBlocks(v.tr.Entries()) {
		if b.msg != nil {
			for _, l := range renderMessage(b.msg, v.agent, w) {
				out = append(out, logRow{text: l})
			}
			continue
		}
		g := b.group
		calls := g.calls()
		if len(calls) == 0 {
			// Only reasoning between two messages.
			for _, it := range g.items {
				out = append(out, logRow{text: thinkHeadline(it.think, w, 0)})
			}
			continue
		}
		indent := 0
		if len(calls) > 1 {
			out = append(out, logRow{text: groupHeadline(g, v.groupOpen(g), w), key: g.key, group: g.key, open: v.groupOpen(g)})
			indent = 2
		}
		if !v.groupOpen(g) {
			continue
		}
		for _, it := range g.items {
			switch {
			case it.think != nil:
				out = append(out, logRow{text: thinkHeadline(it.think, w, indent+2), group: g.key})
			case it.call != nil:
				c := it.call
				open := v.callOpen(c)
				grp := g.key
				if len(calls) == 1 {
					grp = "" // no group line to jump back to
				}
				out = append(out, logRow{text: callHeadline(c, open, w, indent), key: c.key, group: grp, open: open})
				if open {
					for _, l := range callBody(c, w, indent+4) {
						out = append(out, logRow{text: l, group: g.key})
					}
				}
			}
		}
	}
	return out
}

var (
	styleTool  = lipgloss.NewStyle().Foreground(theme.Codex)
	styleError = lipgloss.NewStyle().Foreground(theme.Err)
	styleOKDim = lipgloss.NewStyle().Foreground(theme.OK)
)

func twisty(open bool) string {
	if open {
		return "▾ "
	}
	return "▸ "
}

func groupHeadline(g *toolGroup, open bool, w int) string {
	calls := g.calls()
	counts := map[string]int{}
	errs, running := 0, false
	for _, c := range calls {
		name := "result"
		if c.tool != nil {
			name = c.tool.Title
		}
		counts[name]++
		if c.result != nil && c.result.Error {
			errs++
		}
		if c.result == nil {
			running = true
		}
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	var tools []string
	for i, n := range names {
		if i == 3 {
			tools = append(tools, fmt.Sprintf("+%d", len(names)-3))
			break
		}
		if counts[n] > 1 {
			n += fmt.Sprintf("×%d", counts[n])
		}
		tools = append(tools, n)
	}
	first, last := groupSpan(g)
	line := styleDim.Render(twisty(open)) + styleTool.Bold(true).Render(fmt.Sprintf("⚙ %d tool calls", len(calls))) +
		"  " + styleText.Render(strings.Join(tools, " "))
	if errs > 0 {
		line += "  " + styleError.Render(fmt.Sprintf("✗%d", errs))
	}
	if running {
		line += "  " + lipgloss.NewStyle().Foreground(colWarn).Render("⋯ running")
	}
	line += styleDim.Render("  " + first + "–" + last)
	return fit(line, w)
}

func groupSpan(g *toolGroup) (string, string) {
	var first, last string
	for _, it := range g.items {
		e := it.think
		if it.call != nil {
			e = it.call.tool
			if e == nil {
				e = it.call.result
			}
		}
		if e == nil {
			continue
		}
		t := e.Time.Local().Format("15:04:05")
		if first == "" {
			first = t
		}
		last = t
	}
	return first, last
}

func callHeadline(c *call, open bool, w, indent int) string {
	e := c.tool
	name, input := "result", ""
	if e != nil {
		name, input = e.Title, firstLine(e.Text)
	} else {
		e = c.result
	}
	line := strings.Repeat(" ", indent) + styleDim.Render(twisty(open)+e.Time.Local().Format("15:04:05")+" ") +
		styleTool.Bold(true).Render(name) + "  " + styleText.Render(input)
	status := ""
	switch {
	case c.result == nil:
		status = lipgloss.NewStyle().Foreground(colWarn).Render("⋯")
	case c.result.Error:
		status = styleError.Render("✗")
	default:
		n := strings.Count(strings.TrimRight(c.result.Text, "\n"), "\n") + 1
		if strings.TrimSpace(c.result.Text) == "" {
			n = 0
		}
		status = styleOKDim.Render("✓") + styleDim.Render(" "+plural(n, "line"))
	}
	// Status right-aligned so headlines scan as a column.
	room := w - ansi.StringWidth(status) - 2
	return fit(line, room) + "  " + status
}

func thinkHeadline(e *transcript.Entry, w, indent int) string {
	return fit(strings.Repeat(" ", indent)+styleDim.Italic(true).Render("… "+firstLine(e.Text)), w)
}

// callBody is a call's full input and output, generously limited.
func callBody(c *call, w, indent int) []string {
	pad := strings.Repeat(" ", indent)
	textW := max(w-indent, 10)
	var out []string
	add := func(label string, style lipgloss.Style, text string, limit int) {
		out = append(out, pad+styleDim.Render(label))
		lines := wrapText(text, textW)
		more := 0
		if len(lines) > limit {
			more = len(lines) - limit
			lines = lines[:limit]
		}
		for _, l := range lines {
			out = append(out, pad+style.Render(l))
		}
		if more > 0 {
			out = append(out, pad+styleDim.Render(fmt.Sprintf("… %d more lines", more)))
		}
	}
	// The headline already shows a short single-line input in full.
	if c.tool != nil && (strings.Contains(strings.TrimSpace(c.tool.Text), "\n") || len(c.tool.Text) > w/2) {
		add("input", styleText, c.tool.Text, 40)
	}
	switch {
	case c.result == nil:
		out = append(out, pad+lipgloss.NewStyle().Foreground(colWarn).Render("⋯ still running"))
	case c.result.Error:
		add("error", styleError, c.result.Text, 200)
	default:
		add("output", styleDim, c.result.Text, 200)
	}
	return out
}

// renderMessage renders a user/assistant message (or lone reasoning).
func renderMessage(e *transcript.Entry, agent string, w int) []string {
	ts := styleDim.Render(e.Time.Local().Format("15:04:05") + "  ")
	head := styleKey.Render("▶ you")
	if e.Kind == transcript.Assistant {
		head = lipgloss.NewStyle().Foreground(theme.AgentColor(agent)).Bold(true).Render("◀ " + agent)
	}
	lines := wrapText(e.Text, max(w-4, 10))
	limit := entryLimits[e.Kind]
	more := 0
	if limit > 0 && len(lines) > limit {
		more = len(lines) - limit
		lines = lines[:limit]
	}
	if len(lines) == 1 && ansi.StringWidth(lines[0]) <= w-ansi.StringWidth(ts+head)-2 {
		return []string{ts + head + "  " + styleText.Render(lines[0])}
	}
	out := []string{ts + head}
	for _, l := range lines {
		out = append(out, "  "+styleText.Render(l))
	}
	if more > 0 {
		out = append(out, styleDim.Render(fmt.Sprintf("  … %d more lines", more)))
	}
	return out
}

func wrapText(s string, w int) []string {
	s = strings.TrimRight(ansi.Strip(strings.ReplaceAll(s, "\t", "    ")), "\n ")
	return strings.Split(ansi.Wrap(s, w, " "), "\n")
}

func firstLine(s string) string {
	s = strings.TrimSpace(ansi.Strip(s))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	return strings.Join(strings.Fields(s), " ")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
