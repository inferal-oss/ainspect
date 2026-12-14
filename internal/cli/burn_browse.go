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

// The burn browser shows the burn report as a tree: each agent, where its
// burn goes, its chats and what changed, folded open or shut. A line of
// where the burn goes opens onto the chats behind it; a chat opens onto
// its detail; a hint or a change jumps to its chat.

// burnEvery is how often the browser refreshes the report.
const burnEvery = time.Minute

// burnSpans are the spans + and - step through, in hours.
var burnSpans = []int{1, 3, 6, 12, 24, 48, 72, 168}

type burnRow struct {
	id, parent string
	depth      int
	text       string
	fold       bool   // opens onto rows below it
	jump       string // the chat (family key) it is about, for enter
}

type burnLoaded struct {
	as    []*usage.Analysis
	names map[string]harness.Session
	at    time.Time
	err   error
}

type burnTick struct{}

// burnSpin redraws the loading indicator.
type burnSpin struct{}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type burnModel struct {
	ctx     context.Context
	tracker *usage.Tracker
	hours   int
	focus   string // a chat to open on the first load (an ID or words of its title)

	as      []*usage.Analysis
	names   map[string]harness.Session
	at      time.Time
	loading bool
	started time.Time    // when the load began
	stage   atomic.Value // what the load is reading now, a string
	frame   int          // of the spinner
	status  string       // an error or a note, shown in the footer

	open   map[string]bool // folds the viewer opened or shut; others take their default
	rows   []burnRow
	sel    int
	offset int
	width  int
	height int
}

func runBurnBrowser(ctx context.Context, t *usage.Tracker, hours int, focus string) error {
	m := &burnModel{ctx: ctx, tracker: t, hours: hours, focus: focus, open: map[string]bool{}, width: 100, height: 30}
	t.Progress = func(stage string) { m.stage.Store(stage) }
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}

func (m *burnModel) Init() tea.Cmd { return m.load() }

// load builds the report in the background: the first time reads a week of
// transcripts.
func (m *burnModel) load() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading, m.started = true, time.Now()
	m.stage.Store("")
	t, ctx, span := m.tracker, m.ctx, time.Duration(m.hours)*time.Hour
	return tea.Batch(m.spin(), func() tea.Msg {
		r := t.Refresh(ctx, time.Now())
		var as []*usage.Analysis
		for _, agent := range r.Agents() {
			as = append(as, r.Analyze(agent, span))
		}
		var err error
		if len(r.Errors) > 0 {
			var parts []string
			for agent, e := range r.Errors {
				parts = append(parts, agent+": "+e)
			}
			sort.Strings(parts)
			err = fmt.Errorf("%s", strings.Join(parts, "; "))
		}
		m.stage.Store("chat titles")
		return burnLoaded{as: as, names: t.Describe(ctx, named(as, 0, true)), at: r.At, err: err}
	})
}

func (m *burnModel) spin() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return burnSpin{} })
}

func (m *burnModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.build()
	case burnLoaded:
		m.loading = false
		m.as, m.names, m.at = msg.as, msg.names, msg.at
		m.status = ""
		if msg.err != nil {
			m.status = msg.err.Error()
		}
		m.build()
		if m.focus != "" {
			if a, f, err := findFamily(m.as, m.names, m.focus); err != nil {
				m.status = err.Error()
			} else {
				m.jumpTo(a.Agent, f.Key)
			}
			m.focus = ""
		}
		return m, tea.Tick(burnEvery, func(time.Time) tea.Msg { return burnTick{} })
	case burnTick:
		return m, m.load()
	case burnSpin:
		if m.loading {
			m.frame++
			return m, m.spin()
		}
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	case tea.MouseWheelMsg:
		switch msg.Mouse().Button {
		case tea.MouseWheelUp:
			m.move(-3)
		case tea.MouseWheelDown:
			m.move(3)
		}
	case tea.MouseClickMsg:
		if mo := msg.Mouse(); mo.Button == tea.MouseLeft {
			if i := m.offset + mo.Y - 1; mo.Y >= 1 && i < len(m.rows) {
				if m.sel == i {
					m.activate()
				} else {
					m.sel = i
				}
			}
		}
	}
	return m, nil
}

func (m *burnModel) key(k string) tea.Cmd {
	switch k {
	case "q", "esc", "ctrl+c":
		return tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+b":
		m.move(-m.page())
	case "pgdown", "ctrl+f", " ":
		m.move(m.page())
	case "home", "g":
		m.move(-len(m.rows))
	case "end", "G":
		m.move(len(m.rows))
	case "enter", "tab":
		m.activate()
	case "right", "l":
		if r := m.cur(); r != nil && r.fold && !m.isOpen(r.id) {
			m.setOpen(r.id, true)
		} else {
			m.move(1)
		}
	case "left", "h":
		if r := m.cur(); r != nil && r.fold && m.isOpen(r.id) {
			m.setOpen(r.id, false)
		} else if r != nil && r.parent != "" {
			m.selectID(r.parent)
		}
	case "o": // open every chat in sight, or shut them all
		openAll := false
		for _, r := range m.rows {
			if strings.HasPrefix(r.id, "f:") && !m.isOpen(r.id) {
				openAll = true
			}
		}
		for _, r := range m.rows {
			if strings.HasPrefix(r.id, "f:") {
				m.open[r.id] = openAll
			}
		}
		m.build()
	case "+", "=":
		return m.setSpan(1)
	case "-", "_":
		return m.setSpan(-1)
	case "r":
		return m.load()
	}
	return nil
}

// setSpan steps the span the breakdown covers.
func (m *burnModel) setSpan(d int) tea.Cmd {
	i := slices.Index(burnSpans, m.hours)
	if i < 0 {
		i = slices.Index(burnSpans, 24)
	}
	i = min(max(i+d, 0), len(burnSpans)-1)
	if burnSpans[i] == m.hours {
		return nil
	}
	m.hours = burnSpans[i]
	return m.load()
}

// activate opens or shuts the selected fold, or goes to the chat the line
// is about.
func (m *burnModel) activate() {
	r := m.cur()
	switch {
	case r == nil:
	case r.jump != "" && !strings.HasPrefix(r.id, "f:"):
		for _, a := range m.as {
			if strings.HasPrefix(r.id, "a:"+a.Agent+"/") {
				m.jumpTo(a.Agent, r.jump)
			}
		}
	case r.fold:
		m.setOpen(r.id, !m.isOpen(r.id))
	}
}

// jumpTo opens a chat's agent, its chats and the chat, and selects it.
func (m *burnModel) jumpTo(agent, key string) {
	m.open["a:"+agent] = true
	m.open["a:"+agent+"/chats"] = true
	m.open["f:"+key] = true
	m.build()
	m.selectID("f:" + key)
	// Show as much of the chat's detail as fits.
	m.offset = min(m.sel, max(len(m.rows)-m.page(), 0))
}

func (m *burnModel) cur() *burnRow {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return nil
	}
	return &m.rows[m.sel]
}

func (m *burnModel) selectID(id string) {
	for i, r := range m.rows {
		if r.id == id {
			m.sel = i
			m.scroll()
			return
		}
	}
}

func (m *burnModel) move(d int) {
	m.sel = min(max(m.sel+d, 0), max(len(m.rows)-1, 0))
	m.scroll()
}

// page is the number of rows that fit between the title and the footer.
func (m *burnModel) page() int { return max(m.height-2, 1) }

func (m *burnModel) scroll() {
	if m.sel < m.offset {
		m.offset = m.sel
	}
	if m.sel >= m.offset+m.page() {
		m.offset = m.sel - m.page() + 1
	}
	m.offset = min(m.offset, max(len(m.rows)-m.page(), 0))
}

// isOpen says whether a fold is open: as the viewer left it, else agents
// and their sections are open and lines and chats are shut.
func (m *burnModel) isOpen(id string) bool {
	if v, ok := m.open[id]; ok {
		return v
	}
	return strings.HasPrefix(id, "a:") && !strings.Contains(id, "/m/")
}

func (m *burnModel) setOpen(id string, v bool) {
	m.open[id] = v
	m.build()
	m.selectID(id)
}

// build lays the report out as rows, keeping the selection on the same
// row.
func (m *burnModel) build() {
	var keep string
	if r := m.cur(); r != nil {
		keep = r.id
	}
	m.rows = m.rows[:0]
	add := func(r burnRow) { m.rows = append(m.rows, r) }
	sparkW := min(max(m.width-60, 12), 56)
	nameW := min(max(m.width-75, 20), 44)
	for _, a := range m.as {
		aid := "a:" + a.Agent
		add(burnRow{id: aid, text: burnHead(a), fold: true})
		if !m.isOpen(aid) {
			continue
		}
		for i, l := range paceLines(a, sparkW) {
			add(burnRow{id: fmt.Sprintf("%s/pace%d", aid, i), parent: aid, depth: 1, text: l})
		}
		if a.Total <= 0 {
			continue
		}

		// Where it goes, each line opening onto the chats behind it.
		wid := aid + "/where"
		add(burnRow{id: wid, parent: aid, depth: 1, fold: true, text: burnSection.Render("WHERE IT GOES") +
			psDim.Render(fmt.Sprintf("  last %s · %s steps · each line a share of all of it", span(a.Span), format.Count(a.Steps)))})
		if m.isOpen(wid) {
			for _, mt := range metrics(a) {
				mid := aid + "/m/" + mt.key
				add(burnRow{id: mid, parent: wid, depth: 2, text: metricLine(mt), fold: mt.of != nil})
				if mt.of != nil && m.isOpen(mid) {
					for _, c := range behind(a, mt) {
						add(burnRow{id: mid + "/" + c.f.Key, parent: mid, depth: 3, jump: c.f.Key,
							text: psText.Render(fmt.Sprintf("%-*s", nameW, truncate(familyName(c.f, m.names), nameW-2))) +
								shareStyle(c.share).Render(fmt.Sprintf("%4.0f%%", 100*c.share)) + "  " + bar(c.share, 16) +
								psDim.Render(fmt.Sprintf("  of it · %.0f%% of the chat's burn", 100*mt.of(c.f)))})
					}
				}
			}
			add(burnRow{id: aid + "/kinds", parent: wid, depth: 2, text: kindsLine(a)})
		}

		// The chats, each opening onto its detail.
		cid := aid + "/chats"
		fams := shownFamilies(a, 0)
		add(burnRow{id: cid, parent: aid, depth: 1, fold: true, text: burnSection.Render("CHATS") +
			psDim.Render(fmt.Sprintf(", with the agents they spawned · %d with burn", len(fams)))})
		if m.isOpen(cid) {
			add(burnRow{id: cid + "/header", parent: cid, depth: 2, text: chatHeader(a, nameW)})
			for _, f := range fams {
				fid := "f:" + f.Key
				add(burnRow{id: fid, parent: cid, depth: 2, fold: true, jump: f.Key, text: chatLine(a, f, m.names, nameW)})
				if !m.isOpen(fid) {
					continue
				}
				detail := []string{familyPace(a, f)}
				if l := membersLine(a, f); l != "" {
					detail = append(detail, l)
				}
				for i, l := range append(detail, familyLines(a, f, m.names, sparkW)...) {
					add(burnRow{id: fmt.Sprintf("%s/%d", fid, i), parent: fid, depth: 3, text: l})
				}
			}
		}

		if ls := changedLines(a, m.names, nameW); len(ls) > 0 {
			chid := aid + "/changed"
			add(burnRow{id: chid, parent: aid, depth: 1, fold: true, text: burnSection.Render("WHAT CHANGED") + psDim.Render(" "+when(a.Change.At, a.At))})
			if m.isOpen(chid) {
				for _, l := range ls {
					add(burnRow{id: chid + "/" + l.key, parent: chid, depth: 2, text: l.line, jump: l.key})
				}
			}
		}

		if len(a.Hints) > 0 {
			hid := aid + "/hints"
			add(burnRow{id: hid, parent: aid, depth: 1, fold: true, text: burnSection.Render("HINTS")})
			if m.isOpen(hid) {
				for i, h := range a.Hints {
					add(burnRow{id: fmt.Sprintf("%s/%d", hid, i), parent: hid, depth: 2, jump: h.Key,
						text: burnWarn.Render("› ") + hintText(a, h, m.names)})
				}
			}
		}
	}
	m.sel = min(m.sel, max(len(m.rows)-1, 0))
	if keep != "" {
		m.selectID(keep)
	}
	m.scroll()
}

// reading names what the load is reading now.
func (m *burnModel) reading() string {
	if s, _ := m.stage.Load().(string); s != "" {
		return s + "…"
	}
	return "usage…"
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

func (m *burnModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

var (
	burnTitle  = lipgloss.NewStyle().Foreground(theme.Title).Bold(true)
	burnCursor = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
)

func (m *burnModel) render() string {
	var b strings.Builder
	title := burnTitle.Render("ainspect burn") + psDim.Render(fmt.Sprintf("  last %s", span(time.Duration(m.hours)*time.Hour)))
	switch {
	case m.loading && m.as == nil:
	case m.loading:
		title += "  " + burnCursor.Render(spinFrames[m.frame%len(spinFrames)]) + psDim.Render(" refreshing "+m.reading())
	case !m.at.IsZero():
		title += psDim.Render(" · as of " + m.at.Local().Format("15:04:05"))
	}
	b.WriteString(ansi.Truncate(title, m.width, "…") + "\n")

	page := m.page()
	if m.loading && m.as == nil {
		// The first load can take a while: say what it is doing.
		lines := []string{
			burnCursor.Render(spinFrames[m.frame%len(spinFrames)]) + " " + psText.Render("Reading "+m.reading()) +
				psDim.Render(fmt.Sprintf("  %ds", int(time.Since(m.started).Seconds()))),
			"",
			psDim.Render("The first run reads the past week of transcripts, which can take a minute;"),
			psDim.Render("later runs read only what was added."),
		}
		top := max((page-len(lines))/2, 0)
		for i := range page {
			l := ""
			if j := i - top; j >= 0 && j < len(lines) {
				l = lines[j]
				l = strings.Repeat(" ", max((m.width-lipgloss.Width(l))/2, 0)) + l
			}
			b.WriteString(ansi.Truncate(l, m.width, "…") + "\n")
		}
		b.WriteString(ansi.Truncate(psDim.Render("q quit"), m.width, "…"))
		return b.String()
	}
	for i := m.offset; i < m.offset+page; i++ {
		if i >= len(m.rows) {
			b.WriteString("\n")
			continue
		}
		r := m.rows[i]
		mark := "  "
		if r.fold {
			mark = psDim.Render("▸ ")
			if m.isOpen(r.id) {
				mark = psDim.Render("▾ ")
			}
		} else if r.jump != "" {
			mark = psDim.Render("→ ")
		}
		cursor := " "
		if i == m.sel {
			cursor = burnCursor.Render("▌")
		}
		line := cursor + strings.Repeat("  ", r.depth) + mark + r.text
		b.WriteString(ansi.Truncate(line, m.width, "…") + "\n")
	}
	if !m.loading && len(m.as) == 0 && m.status == "" {
		m.status = "no agent reports usage on this machine"
	}
	foot := psDim.Render("↑↓ move · enter open/shut or go to the chat · ←→ fold · o all chats · +/- span · r refresh · q quit")
	if m.status != "" {
		foot = burnWarn.Render(m.status)
	}
	b.WriteString(ansi.Truncate(foot, m.width, "…"))
	return b.String()
}
