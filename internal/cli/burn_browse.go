package cli

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// The burn browser: an agent at a time (its tab, with its limit on top),
// its chats ranked by burn on the left, and the story of what is selected
// on the right: the whole agent (its pace, what to do, where the burn
// goes, what changed) or one chat.

// burnEvery is how often the browser refreshes the report by default;
// burnWatched how often when it is told the transcripts changed, as then
// only the limits fetched from the provider and the time pass between.
const (
	burnEvery   = time.Minute
	burnWatched = 5 * time.Minute
	burnGap     = 5 * time.Second // the least time between refreshes on changes
)

// burnChanged says the transcripts changed.
type burnChanged struct{}

// burnSpans are the spans + and - step through.
var burnSpans = []time.Duration{time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour,
	48 * time.Hour, 72 * time.Hour, 7 * 24 * time.Hour, usage.Keep}

type burnLoaded struct {
	as    []*usage.Analysis
	names map[string]harness.Session
	at    time.Time
	err   error
}

// burnTick is a timed refresh; one from an earlier load is stale.
type burnTick struct{ load int }

// burnSpin redraws the loading indicator.
type burnSpin struct{}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// burnItem is a line of the list: the whole agent (f nil), a chat, or a
// label between them.
type burnItem struct {
	f     *usage.Family
	label string
}

type burnModel struct {
	ctx     context.Context
	tracker *usage.Tracker
	since   format.Since // what the breakdown covers
	focus   string       // a chat to select on the first load (an ID or words of its title)

	as       []*usage.Analysis
	names    map[string]harness.Session
	at       time.Time
	every    time.Duration // between refreshes
	watching bool          // the transcripts: a change refreshes
	loading  bool
	again    bool         // load again when this one is done: the span changed
	loads    int          // loads finished, so only the latest refresh tick counts
	started  time.Time    // when the load began
	stage    atomic.Value // what the load is reading now, a string
	frame    int          // of the spinner
	status   string       // an error or a note, shown in the footer

	agent  int        // the tab
	items  []burnItem // the agent's list
	sel    int        // in items
	key    string     // the selected chat's key ("" for the agent), kept across refreshes
	offset int        // of the list
	scroll int        // of the detail
	width  int
	height int
}

// every is how often to refresh; 0 picks: as the transcripts change and
// every five minutes, or every minute when they can't all be watched.
func runBurnBrowser(ctx context.Context, t *usage.Tracker, since format.Since, focus string, every time.Duration) error {
	m := &burnModel{ctx: ctx, tracker: t, since: since, focus: focus, every: every, width: 100, height: 30}
	t.Progress = func(stage string) { m.stage.Store(stage) }
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := tea.NewProgram(m, tea.WithContext(ctx))
	if every == 0 { // a set interval is all the refreshing asked for
		m.watching = t.Watch(ctx, burnGap, func() { p.Send(burnChanged{}) })
	}
	_, err := p.Run()
	return err
}

func (m *burnModel) Init() tea.Cmd { return m.load() }

// load builds the report in the background: the first time reads a week of
// transcripts.
func (m *burnModel) load() tea.Cmd {
	if m.loading {
		m.again = true
		return nil
	}
	m.loading, m.started = true, time.Now()
	m.stage.Store("")
	return tea.Batch(m.spin(), m.fetch(m.since))
}

// fetch refreshes the report and analyzes it since the given time.
func (m *burnModel) fetch(since format.Since) tea.Cmd {
	t, ctx := m.tracker, m.ctx
	return func() tea.Msg {
		r := t.Refresh(ctx, time.Now())
		span, note := burnSpan(since, r.At)
		var as []*usage.Analysis
		for _, agent := range r.Agents() {
			as = append(as, r.Analyze(agent, span))
		}
		var err error
		if len(r.Errors) > 0 || note != "" {
			var parts []string
			if note != "" {
				parts = append(parts, note)
			}
			for agent, e := range r.Errors {
				parts = append(parts, agent+": "+e)
			}
			sort.Strings(parts)
			err = fmt.Errorf("%s", strings.Join(parts, "; "))
		}
		m.stage.Store("chat titles")
		return burnLoaded{as: as, names: t.Describe(ctx, named(as, 0, true)), at: r.At, err: err}
	}
}

func (m *burnModel) spin() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return burnSpin{} })
}

func (m *burnModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.list()
	case burnLoaded:
		m.loading = false
		var cur string
		if a := m.cur(); a != nil {
			cur = a.Agent
		}
		m.as, m.names, m.at = msg.as, msg.names, msg.at
		urgency(m.as)
		m.agent = max(slices.IndexFunc(m.as, func(a *usage.Analysis) bool { return a.Agent == cur }), 0)
		m.status = ""
		if msg.err != nil {
			m.status = msg.err.Error()
		}
		if m.focus != "" {
			if a, f, err := findFamily(m.as, m.names, m.focus); err != nil {
				m.status = err.Error()
			} else {
				m.agent = slices.Index(m.as, a)
				m.key = f.Key
			}
			m.focus = ""
		}
		m.list()
		if m.again {
			m.again = false
			return m, m.load()
		}
		m.loads++
		n := m.loads
		return m, tea.Tick(m.interval(), func(time.Time) tea.Msg { return burnTick{n} })
	case burnChanged:
		return m, m.load()
	case burnTick:
		if msg.load == m.loads {
			return m, m.load()
		}
	case burnSpin:
		if m.loading {
			m.frame++
			return m, m.spin()
		}
	case tea.KeyPressMsg:
		return m, m.press(msg.String())
	case tea.MouseWheelMsg:
		mo := msg.Mouse()
		d := 3
		if mo.Button == tea.MouseWheelUp {
			d = -3
		}
		if mo.X < m.listW() {
			m.move(d)
		} else {
			m.scroll = max(m.scroll+d, 0)
		}
	case tea.MouseClickMsg:
		mo := msg.Mouse()
		if mo.Button == tea.MouseLeft && mo.Y == 0 {
			if i := m.tabAt(mo.X); i >= 0 && i != m.agent {
				m.switchAgent(i - m.agent)
			}
			break
		}
		if i := m.offset + mo.Y - 2; mo.Button == tea.MouseLeft && mo.X < m.listW() && mo.Y >= 2 && mo.Y < 2+m.bodyH() && i < len(m.items) && m.items[i].label == "" {
			m.pick(i)
		}
	}
	return m, nil
}

func (m *burnModel) press(k string) tea.Cmd {
	switch k {
	case "q", "esc", "ctrl+c":
		return tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "home", "g":
		m.move(-len(m.items))
	case "end", "G":
		m.move(len(m.items))
	case "left", "h", "shift+tab":
		m.switchAgent(-1)
	case "right", "l", "tab":
		m.switchAgent(1)
	case "pgdown", "ctrl+f", " ", "J":
		m.scroll += max(m.bodyH()-2, 1)
	case "pgup", "ctrl+b", "K":
		m.scroll = max(m.scroll-max(m.bodyH()-2, 1), 0)
	case "+", "=":
		return m.setSpan(1)
	case "-", "_":
		return m.setSpan(-1)
	case "r":
		return m.load()
	}
	return nil
}

// setSpan steps the span the breakdown covers to the next longer or
// shorter one.
func (m *burnModel) setSpan(d int) tea.Cmd {
	cur := time.Since(m.since.From(time.Now()))
	i := slices.IndexFunc(burnSpans, func(s time.Duration) bool { return s >= cur-time.Minute })
	switch {
	case i < 0:
		i = len(burnSpans) - 1
	case d > 0 && burnSpans[i] <= cur+time.Minute:
		i++
	case d < 0:
		i--
	}
	if i < 0 || i >= len(burnSpans) {
		return nil
	}
	m.since = format.Since{Span: burnSpans[i]}
	return m.load()
}

func (m *burnModel) switchAgent(d int) {
	if len(m.as) < 2 {
		return
	}
	m.agent = (m.agent + d + len(m.as)) % len(m.as)
	m.key = ""
	m.list()
}

// tabAt is the agent whose tab is at column x, or -1.
func (m *burnModel) tabAt(x int) int {
	at := 0
	for i, a := range m.as {
		w := lipgloss.Width(burnTab.Render(a.Agent))
		if x >= at && x < at+w {
			return i
		}
		at += w + 1
	}
	return -1
}

// interval is how long the browser waits between refreshes.
func (m *burnModel) interval() time.Duration {
	switch {
	case m.every > 0:
	case m.watching:
		return burnWatched
	default:
		return burnEvery
	}
	return m.every
}

// cur is the agent shown.
func (m *burnModel) cur() *usage.Analysis {
	if m.agent < 0 || m.agent >= len(m.as) {
		return nil
	}
	return m.as[m.agent]
}

// list lays out the agent's list: the agent itself, then its chats
// burning now, then those that burned earlier in the span, each ranked
// by its share of the span's burn. The selection stays on its chat.
func (m *burnModel) list() {
	m.items = m.items[:0]
	a := m.cur()
	if a == nil {
		return
	}
	m.items = append(m.items, burnItem{})
	var now, earlier []*usage.Family
	for _, f := range shownFamilies(a, 0) {
		if f.Pace > 0 {
			now = append(now, f)
		} else {
			earlier = append(earlier, f)
		}
	}
	for _, part := range []struct {
		label string
		fs    []*usage.Family
	}{{"BURNING NOW", now}, {"EARLIER IN THE " + strings.ToUpper(span(a.Span)), earlier}} {
		if len(part.fs) == 0 {
			continue
		}
		sort.SliceStable(part.fs, func(i, j int) bool { return part.fs[i].Total > part.fs[j].Total })
		m.items = append(m.items, burnItem{label: part.label})
		for _, f := range part.fs {
			m.items = append(m.items, burnItem{f: f})
		}
	}
	m.sel = 0
	for i, it := range m.items {
		if it.f != nil && it.f.Key == m.key {
			m.sel = i
		}
	}
	m.key = m.selKey()
	m.keepInView()
}

func (m *burnModel) selKey() string {
	if m.sel < len(m.items) && m.items[m.sel].f != nil {
		return m.items[m.sel].f.Key
	}
	return ""
}

func (m *burnModel) pick(i int) {
	if i != m.sel {
		m.scroll = 0
	}
	m.sel = i
	m.key = m.selKey()
	m.keepInView()
}

// move steps the selection over the list, past its labels.
func (m *burnModel) move(d int) {
	if len(m.items) == 0 {
		return
	}
	i := min(max(m.sel+d, 0), len(m.items)-1)
	step := 1
	if d < 0 {
		step = -1
	}
	for i >= 0 && i < len(m.items) && m.items[i].label != "" {
		i += step
	}
	if i < 0 || i >= len(m.items) {
		return
	}
	m.pick(i)
}

func (m *burnModel) keepInView() {
	h := m.bodyH()
	if m.sel < m.offset {
		m.offset = m.sel
	}
	if m.sel >= m.offset+h {
		m.offset = m.sel - h + 1
	}
	m.offset = max(min(m.offset, len(m.items)-h), 0)
	if m.sel <= 1 {
		m.offset = 0
	}
}

// The screen: two header lines (the tabs and the limit, then a rule), the
// body, a rule and the footer's two lines.
func (m *burnModel) bodyH() int { return max(m.height-5, 3) }

func (m *burnModel) listW() int { return min(max(m.width/3, 28), 46) }

func (m *burnModel) detailW() int { return max(m.width-m.listW()-3, 20) }

// reading names what the load is reading now.
func (m *burnModel) reading() string {
	if s, _ := m.stage.Load().(string); s != "" {
		return s + "…"
	}
	return "usage…"
}

func (m *burnModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

var (
	burnTitle  = lipgloss.NewStyle().Foreground(theme.Title).Bold(true)
	burnCursor = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
	burnRule   = lipgloss.NewStyle().Foreground(theme.Border)
	burnTab    = lipgloss.NewStyle().Foreground(theme.Text).Background(theme.SelBg).Padding(0, 1)
	burnTabOn  = lipgloss.NewStyle().Foreground(lipgloss.Color("#1e222a")).Bold(true).Padding(0, 1)
	burnTop    = lipgloss.NewStyle().Foreground(theme.Text)
	burnSelBg  = lipgloss.NewStyle().Background(theme.SelBg)
)

func (m *burnModel) render() string {
	if m.as == nil {
		return m.renderLoading()
	}
	var b strings.Builder
	line := func(s string) { b.WriteString(ansi.Truncate(s, m.width, "…") + "\n") }

	// The tabs, then the shown agent's limit and how long it lasts.
	var tabs []string
	for i, a := range m.as {
		if i == m.agent {
			tabs = append(tabs, burnTabOn.Background(theme.AgentColor(a.Agent)).Render(a.Agent))
		} else {
			tabs = append(tabs, burnTab.Render(a.Agent))
		}
	}
	head := strings.Join(tabs, " ")
	if a := m.cur(); a != nil {
		head += "  " + limitSummary(a)
	}
	line(head)
	lw, dw := m.listW(), m.detailW()
	line(burnRule.Render(strings.Repeat("─", lw+1) + "┬" + strings.Repeat("─", max(m.width-lw-2, 0))))

	left := m.listLines(lw)
	right := m.detailLines(dw)
	m.scroll = min(m.scroll, max(len(right)-m.bodyH(), 0))
	for i := range m.bodyH() {
		l := ""
		if j := m.offset + i; j < len(left) {
			l = left[j]
		}
		r := ""
		if j := m.scroll + i; j < len(right) {
			r = right[j]
		}
		l = ansi.Truncate(l, lw, "…")
		line(l + strings.Repeat(" ", max(lw-lipgloss.Width(l), 0)) + burnRule.Render(" │ ") + r)
	}

	line(burnRule.Render(strings.Repeat("─", lw+1) + "┴" + strings.Repeat("─", max(m.width-lw-2, 0))))
	state := psDim.Render(m.since.String())
	if !m.at.IsZero() {
		state += psDim.Render(" · ") + burnOK.Render("live") + psDim.Render(" · updated "+m.at.Local().Format("15:04:05"))
		if m.watching {
			state += psDim.Render(" as transcripts change")
		} else {
			state += psDim.Render(", every " + format.Span(m.interval()))
		}
	}
	if m.loading {
		state += "  " + burnCursor.Render(spinFrames[m.frame%len(spinFrames)]) + psDim.Render(" refreshing "+m.reading())
	}
	if m.status != "" {
		state += "  " + burnWarn.Render(m.status)
	}
	line(" " + state)
	b.WriteString(ansi.Truncate(psDim.Render(" ↑↓ select · ←→ agent · pgup/pgdn scroll the detail · +/- span · r refresh · q quit"), m.width, "…"))
	return b.String()
}

// renderLoading says what the first load is doing: it can take a while.
func (m *burnModel) renderLoading() string {
	lines := []string{
		burnCursor.Render(spinFrames[m.frame%len(spinFrames)]) + " " + psText.Render("Reading "+m.reading()) +
			psDim.Render(fmt.Sprintf("  %ds", int(time.Since(m.started).Seconds()))),
		"",
		psDim.Render("The first run reads the past week of transcripts, which can take a minute;"),
		psDim.Render("later runs read only what was added."),
	}
	if !m.loading {
		lines = []string{psDim.Render("no agent reports usage on this machine")}
		if m.status != "" {
			lines = append(lines, "", burnErr.Render(m.status))
		}
	}
	var b strings.Builder
	b.WriteString(burnTitle.Render("ainspect burn") + psDim.Render("  "+m.since.String()) + "\n")
	top := max((m.height-2-len(lines))/2, 0)
	for i := range m.height - 2 {
		l := ""
		if j := i - top; j >= 0 && j < len(lines) {
			l = strings.Repeat(" ", max((m.width-lipgloss.Width(lines[j]))/2, 0)) + lines[j]
		}
		b.WriteString(ansi.Truncate(l, m.width, "…") + "\n")
	}
	b.WriteString(psDim.Render(" q quit"))
	return b.String()
}

// limitSummary is an agent's limit at a glance: how much is used, its
// pace now and when it runs out.
func limitSummary(a *usage.Analysis) string {
	var line string
	if mt := a.Meter; mt != nil {
		line = burnTop.Render(mt.Name+" ") + limitBar(mt.UsedPct, 20) + " " + theme.Grad(mt.UsedPct/100).Render(format.Pct(mt.UsedPct)) + psDim.Render(" · ")
	}
	line += paceStyle(a, a.Pace).Render(rateOf(a, a.Pace)) + burnTop.Render(" now")
	if mt := a.Meter; mt != nil && !mt.ResetsAt.IsZero() {
		switch {
		case !mt.Full.IsZero():
			line += psDim.Render(" · ") + burnErr.Render("runs out in ~"+format.Until(mt.Full, a.At)) +
				burnTop.Render(", "+span(mt.ResetsAt.Sub(mt.Full))+" before it resets "+when(mt.ResetsAt, a.At))
		case a.Pace > 0:
			line += psDim.Render(" · ") + burnOK.Render("lasts past its reset") + burnTop.Render(" "+when(mt.ResetsAt, a.At))
		default:
			line += burnTop.Render(" · resets " + when(mt.ResetsAt, a.At))
		}
	} else if a.Unit == "$" {
		line += burnTop.Render(" at list price · no limit reported")
	}
	return line
}

// listLines draws the list w wide: each chat's name, its share of the
// span's burn as a bar and a number.
func (m *burnModel) listLines(w int) []string {
	a := m.cur()
	out := make([]string, 0, len(m.items))
	// Bars are to the scale of the biggest chat, so the ranking shows.
	top := 0.0
	for _, it := range m.items {
		if it.f != nil && a.Total > 0 {
			top = max(top, it.f.Total/a.Total)
		}
	}
	for i, it := range m.items {
		if it.label != "" {
			out = append(out, " "+burnSection.Render(it.label))
			continue
		}
		name, share := "All of "+a.Agent, 1.0
		if it.f != nil {
			name = familyName(it.f, m.names)
			share = 0
			if a.Total > 0 {
				share = it.f.Total / a.Total
			}
		}
		pct := fmt.Sprintf("%4.0f%%", 100*share)
		const barW = 8
		nameW := w - barW - len(pct) - 4
		cell := fmt.Sprintf("%-*s", nameW, truncate(name, nameW))
		bars := ""
		if it.f != nil && top > 0 {
			n := min(max(int(share/top*barW+0.5), 0), barW)
			bars = shareStyle(share).Render(strings.Repeat("▬", n)) + strings.Repeat(" ", barW-n)
		}
		if it.f == nil {
			cell = burnTitle.Render(cell)
			bars = strings.Repeat(" ", barW)
			pct = strings.Repeat(" ", len(pct))
		} else {
			cell = psText.Render(cell)
			pct = shareStyle(share).Render(pct)
		}
		row := " " + cell + " " + bars + pct + " "
		if i == m.sel {
			row = burnCursor.Render("▌") + burnSelBg.Render(ansi.Strip(row[1:]))
			if it.f == nil {
				row = burnCursor.Render("▌") + burnSelBg.Bold(true).Render(ansi.Strip(" "+cell+" "))
			}
		}
		out = append(out, row)
	}
	return out
}

// detailLines tell the story of the selection, w wide.
func (m *burnModel) detailLines(w int) []string {
	a := m.cur()
	if a == nil {
		return nil
	}
	if m.sel < len(m.items) && m.items[m.sel].f != nil {
		return m.chatLines(a, m.items[m.sel].f, w)
	}
	return m.agentLines(a, w)
}

// wrap fits text to w cells, indenting the lines after the first.
func wrap(text string, w int, indent string) []string {
	ls := strings.Split(lipgloss.NewStyle().Width(max(w-len(indent), 10)).Render(text), "\n")
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], " ")
		if i > 0 {
			ls[i] = indent + ls[i]
		}
	}
	return ls
}

// agentLines: the agent's pace, what to do about it, where its burn goes
// and what changed.
func (m *burnModel) agentLines(a *usage.Analysis, w int) []string {
	var out []string
	add := func(ls ...string) { out = append(out, ls...) }
	sparkW := min(max(w-34, 12), 56)

	add(burnSection.Render("PACE"))
	add(paceLines(a, sparkW)...)
	if a.Total <= 0 {
		return append(out, "", psDim.Render("no usage in the "+span(a.Span)))
	}

	if len(a.Hints) > 0 {
		// The agent's own first, then each chat's, under its name.
		add("", burnSection.Render("WHAT TO DO"))
		for _, h := range a.Hints {
			if h.Key == "" {
				add(wrap(burnWarn.Render("! ")+psText.Render(h.Text), w, "  ")...)
			}
		}
		last := ""
		for _, h := range a.Hints {
			if h.Key == "" {
				continue
			}
			if h.Key != last {
				name := shortID(h.Key)
				for _, f := range a.Families {
					if f.Key == h.Key {
						name = familyName(f, m.names)
					}
				}
				add(burnWarn.Render("! ") + burnTitle.Render(truncate(name, w-4)))
				last = h.Key
			}
			add(wrap(psDim.Render("  · ")+psText.Render(hintBody(h)), w, "    ")...)
		}
	}

	add("", burnSection.Render("WHERE IT GOES")+psDim.Render(fmt.Sprintf("  %s steps in the %s, by share of the burn", format.Count(a.Steps), span(a.Span))))
	for _, mt := range metrics(a) {
		l := psText.Render(fmt.Sprintf("%-20s", mt.label)) + bar(mt.share, 16) + shareStyle(mt.share).Render(fmt.Sprintf("%5.0f%%", 100*mt.share))
		if mt.of != nil {
			if cs := behind(a, mt); len(cs) > 0 {
				l += psDim.Render(fmt.Sprintf("  most in %s (%.0f%%)", truncate(familyName(cs[0].f, m.names), 28), 100*cs[0].share))
			}
		}
		add(l)
		add(psDim.Render("  " + truncate(mt.note, w-4)))
	}
	add(kindsLine(a))

	if ls := changedLines(a, m.names, 36); len(ls) > 0 {
		add("", burnSection.Render("WHAT CHANGED")+psDim.Render(" when the pace stepped, "+when(a.Change.At, a.At)))
		for _, l := range ls {
			add(l.line)
		}
	}
	return out
}

// chatLines: one chat's pace, its steps and what they did, its agents and
// what to do about it.
func (m *burnModel) chatLines(a *usage.Analysis, f *usage.Family, w int) []string {
	out := []string{burnTitle.Render(truncate(familyName(f, m.names), w)), psDim.Render(shortID(f.ID)+" · ") + goalText(f.Goal, a.At), ""}
	out = append(out, wrap(familyPace(a, f), w, "")...)
	if l := membersLine(a, f); l != "" {
		out = append(out, l)
	}
	out = append(out, "")
	sparkW := min(max(w-26, 12), 48)
	for _, l := range familyLines(a, f, m.names, sparkW) {
		if !strings.Contains(ansi.Strip(l), "› ") { // the hints come below, without the chat's name
			out = append(out, l)
		}
	}
	first := true
	for _, h := range a.Hints {
		if h.Key != f.Key {
			continue
		}
		if first {
			out = append(out, "", burnSection.Render("WHAT TO DO"))
			first = false
		}
		out = append(out, wrap(burnWarn.Render("! ")+psText.Render(hintBody(h)), w, "  ")...)
	}
	return out
}

// hintBody is a hint about a chat without the chat's name.
func hintBody(h usage.Hint) string {
	return strings.TrimSpace(strings.Replace(h.Text, "%s", "", 1))
}

// limitBar draws how much of a limit is used.
func limitBar(pct float64, w int) string {
	n := int(min(max(pct, 0), 100) / 100 * float64(w))
	return theme.Grad(pct/100).Render(strings.Repeat("█", n)) + psDim.Render(strings.Repeat("░", w-n))
}

// urgency orders agents: a limit running out first, then a limit, then
// by pace.
func urgency(as []*usage.Analysis) {
	rank := func(a *usage.Analysis) int {
		switch {
		case a.Meter != nil && !a.Meter.Full.IsZero():
			return 0
		case a.Meter != nil:
			return 1
		}
		return 2
	}
	sort.SliceStable(as, func(i, j int) bool {
		if ri, rj := rank(as[i]), rank(as[j]); ri != rj {
			return ri < rj
		}
		return as[i].Pace > as[j].Pace
	})
}

// contributor is a chat's part in one line of where the burn goes.
type contributor struct {
	f     *usage.Family
	share float64 // of the line's burn
}

// behind lists the chats behind a line of where the burn goes, most first.
func behind(a *usage.Analysis, mt metric) []contributor {
	total := mt.share * a.Total
	if total <= 0 {
		return nil
	}
	var out []contributor
	for _, f := range a.Families {
		if s := mt.of(f) * f.Total / total; s >= 0.005 {
			out = append(out, contributor{f, s})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].share > out[j].share })
	return out[:min(len(out), 12)]
}
