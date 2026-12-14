// Package tui is ainspect's live, btop-style view of agent chats.
package tui

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/inferal-oss/ainspect/internal/arm"
	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/jump"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// Options configure the top view.
type Options struct {
	Interval  time.Duration
	Sort      string
	ShowHosts bool
	// Projects groups chats under their projects.
	Projects bool
	// Version is shown in the help screen.
	Version string
	// Guardian starts with countermeasures enabled.
	Guardian bool
	// TakeOverARM has ARM's host guardian hold its steps while top runs.
	TakeOverARM bool
}

const historyLen = 240

type focusArea int

const (
	focusChats focusArea = iota
	focusProcs
)

type model struct {
	ctx     context.Context
	sampler *monitor.Sampler
	opts    Options

	snap       *monitor.Snapshot
	err        error
	groups     []*monitor.Group     // filtered + sorted view of snap.Groups
	history    map[string][]float64 // per chat: CPU in cores
	memHistory map[string][]float64 // per chat: memory in bytes
	prevStates map[string]string    // per chat key: last snapshot's status, for waiting transitions
	lastNotify map[string]time.Time // per chat key: when it last notified, for the cooldown
	cpuHist    []float64            // agents' total CPU, in cores
	memHist    []float64            // agents' total memory, in bytes
	// pressHist is memory used (percent) over time, for the guardian view.
	pressHist []pressPoint
	// procHist is per-process CPU (fraction of a core) and memory history.
	procHist map[pinKey]*procHistory

	width, height int
	selKey        string
	sel, offset   int
	procSel       int
	procOffset    int
	focus         focusArea
	tree          bool // expand every chat's processes inline
	pinned        bool // the user picked a row; until then follow the top one

	// frozen keeps rows in their current order while values keep updating.
	frozen bool

	logv      *logView // bottom panel follows a chat log or process output
	sched     bool     // scheduling columns instead of I/O
	byProject bool     // group chats under their projects
	helpView  bool     // the key reference replaces chats and processes
	quitAsk   bool     // asking whether to undo interventions before quitting
	confirm   *confirm // a yes/no question in the footer
	// showEnded lists ended chats with nothing left running; hiddenEnded
	// counts those hidden otherwise.
	showEnded   bool
	hiddenEnded int

	// Usage limits and context size, read every usageEvery in the
	// background; showLimit and showContext toggle their columns.
	tracker     *usage.Tracker
	usage       *usage.Report
	families    map[string]*usage.Family // the last day's burn, by chat key
	usageBusy   bool
	showLimit   bool
	showContext bool
	endedSeen   map[string]bool
	pins        map[pinKey]bool
	prompt      *prompt // a one-line question in the footer (Linux CPU list)
	guard       *guardian.Guardian
	guardView   bool           // the guardian view replaces chats and processes
	arm         *arm.Peer      // ARM's host guardian
	ivSel       int            // selected intervention in the guardian view
	logOffset   int            // scroll position of the guardian event log
	order       map[string]int // row position by group key, from the last refresh
	resort      bool           // re-sort once even though frozen
	lay         layout

	lastClickKey string
	lastClickAt  time.Time

	paused    bool
	filtering bool
	filter    string

	status     string
	statusErr  bool
	statusHint string
	statusKind int
	statusAt   time.Time
	sampling   bool
}

type sampleMsg struct {
	snap *monitor.Snapshot
	err  error
}

type tickMsg struct{}

type jumpMsg struct {
	title, msg string
	err        error
}

type controlMsg struct {
	msg string
	err error
}

// Run starts the TUI and blocks until the user quits.
func Run(ctx context.Context, opts Options) error {
	if opts.Interval <= 0 {
		opts.Interval = time.Second
	}
	if !slices.Contains(monitor.SortKeys, opts.Sort) {
		return fmt.Errorf("unknown sort key %q (want one of %s)", opts.Sort, strings.Join(monitor.SortKeys, ", "))
	}
	m := &model{
		ctx:     ctx,
		sampler: monitor.NewSampler(),
		opts:    opts,
		history: map[string][]float64{},
		tracker: usage.NewTracker(all.Default()),
		guard:   guardian.New(guardian.DefaultPolicy(), guardian.System{}, guardian.OpenLog(guardian.DefaultLogPath())),
	}
	m.byProject = opts.Projects
	m.arm = arm.NewPeer()
	m.guard.Peer = m.arm
	if opts.Guardian {
		m.guard.SetAct(true)
	}
	if g, _ := m.arm.Status(); g.Acting() && m.guard.Act {
		if opts.TakeOverARM {
			m.armResult(armMsg{err: m.arm.TakeOver(), takeOver: true})
		} else {
			m.notify(msgInfo, "ARM's guardian is acting too", "Y lets ainspect's guardian take over until you quit")
		}
	}
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	// ARM takes over again by itself once this process exits; handing back
	// explicitly just makes it immediate.
	if g, _ := m.arm.Status(); g.YieldedToUs() {
		_ = m.arm.HandBack()
	}
	return err
}

// armMsg reports taking over from, or handing back to, ARM's guardian.
type armMsg struct {
	err      error
	takeOver bool
}

func (m *model) armCmd(takeOver bool) tea.Cmd {
	p := m.arm
	return func() tea.Msg {
		if takeOver {
			return armMsg{err: p.TakeOver(), takeOver: true}
		}
		return armMsg{err: p.HandBack()}
	}
}

func (m *model) armResult(msg armMsg) {
	switch {
	case msg.err != nil && msg.takeOver:
		m.notify(msgErr, "Couldn't take over from ARM", msg.err.Error())
	case msg.err != nil:
		m.notify(msgErr, "Couldn't hand back to ARM", msg.err.Error()+" · ARM takes over anyway when ainspect exits")
	case msg.takeOver:
		m.notify(msgOK, "Took over from ARM's guardian", "until you quit or disarm · Y hands back")
	default:
		m.notify(msgInfo, "ARM's guardian is acting again", "")
	}
}

// toggleARM takes over from ARM's guardian, or hands back to it.
func (m *model) toggleARM() tea.Cmd {
	g, found := m.arm.Status()
	switch {
	case !found:
		m.notify(msgInfo, "ARM isn't installed", "")
	case g.YieldedToUs():
		return m.armCmd(false)
	case g.YieldPID != 0:
		m.notify(msgInfo, fmt.Sprintf("ARM's guardian has yielded to %s (pid %d)", g.YieldedTo, g.YieldPID), "")
	case !g.Acting():
		m.notify(msgInfo, "ARM's guardian isn't acting", "nothing to take over")
	case !m.guard.Act:
		m.notify(msgWarn, "Arm ainspect's guardian first", "G arms it; then Y takes over from ARM")
	default:
		return m.armCmd(true)
	}
	return nil
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.sample(), m.refreshUsage()) }

func (m *model) sample() tea.Cmd {
	m.sampling = true
	return func() tea.Msg {
		snap, err := m.sampler.Sample(m.ctx)
		return sampleMsg{snap, err}
	}
}

func (m *model) tick() tea.Cmd {
	// The very first sample has no rates; follow it up quickly.
	d := m.opts.Interval
	if m.snap == nil || m.snap.Interval == 0 {
		d = 300 * time.Millisecond
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case armMsg:
		m.armResult(msg)
		return m, nil

	case sampleMsg:
		m.sampling = false
		m.err = msg.err
		if msg.snap != nil {
			m.ingest(msg.snap)
		}
		if m.usageDue() {
			return m, tea.Batch(m.tick(), m.refreshUsage())
		}
		return m, m.tick()

	case usageMsg:
		m.usageBusy = false
		m.usage = msg.r
		m.families = map[string]*usage.Family{}
		for _, agent := range msg.r.Agents() {
			for _, f := range msg.r.Analyze(agent, 24*time.Hour).Families {
				m.families[f.Key] = f
			}
		}
		m.refreshView()
		return m, nil

	case tickMsg:
		if m.paused || m.sampling {
			return m, m.tick()
		}
		return m, m.sample()

	case logTickMsg:
		if m.logv == nil {
			return m, nil
		}
		m.pollLog()
		return m, logTick()

	case controlMsg:
		m.setStatus(msg.msg, msg.err != nil)
		// Show the new state right away rather than at the next tick.
		if !m.sampling {
			return m, m.sample()
		}
		return m, nil

	case jumpMsg:
		if msg.err != nil {
			m.setStatus(fmt.Sprintf("goto %s: %v", msg.title, msg.err), true)
		} else {
			m.setStatus(msg.msg, false)
		}
		return m, nil

	case tea.KeyPressMsg:
		return m.key(msg)

	case tea.MouseWheelMsg:
		mo := msg.Mouse()
		d := 0
		switch mo.Button {
		case tea.MouseWheelUp:
			d = -1
		case tea.MouseWheelDown:
			d = 1
		}
		if m.guardView {
			if mo.Y >= m.lay.logTop {
				m.logOffset = max(m.logOffset+d, 0)
			} else {
				m.moveIntervention(d)
			}
			return m, nil
		}
		if m.logv != nil && m.inProcs(mo.Y) {
			m.focus = focusProcs
			m.scrollLog(3*d, max(m.height/2, 5))
			return m, nil
		}
		if m.inProcs(mo.Y) {
			m.focus = focusProcs
		} else if m.inChats(mo.Y) {
			m.focus = focusChats
		}
		m.move(d)
		return m, nil

	case tea.MouseClickMsg:
		mo := msg.Mouse()
		if mo.Button == tea.MouseLeft {
			return m, m.click(mo.X, mo.Y)
		}
		return m, nil
	}
	return m, nil
}

func (m *model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.prompt != nil {
		return m, m.promptKey(msg)
	}
	if m.filtering {
		switch k {
		case "enter", "esc":
			if k == "esc" {
				m.filter = ""
			}
			m.filtering = false
		case "backspace":
			if r := []rune(m.filter); len(r) > 0 {
				m.filter = string(r[:len(r)-1])
			}
		case "ctrl+c":
			return m, tea.Quit
		default:
			if t := msg.Key().Text; t != "" {
				m.filter += t
			}
		}
		m.refreshView()
		return m, nil
	}

	if m.confirm != nil {
		return m, m.confirmKey(k)
	}
	if m.quitAsk {
		switch k {
		case "r", "R":
			n := len(m.guard.RestoreAll("ainspect quit"))
			m.notify(msgOK, fmt.Sprintf("Restored %d interventions", n), "")
			return m, tea.Quit
		case "k", "K", "q", "ctrl+c":
			return m, tea.Quit
		default:
			m.quitAsk = false
		}
		return m, nil
	}
	if m.helpView {
		switch k {
		case "?", "esc":
			m.helpView = false
		case "q", "ctrl+c":
			return m, tea.Quit
		}
		return m, nil
	}
	if k == "?" {
		m.helpView = true
		return m, nil
	}
	if m.guardView {
		if handled := m.guardKey(k); handled {
			return m, nil
		}
	}
	if m.logv != nil && m.logKey(k) {
		return m, nil
	}
	switch k {
	case "q", "ctrl+c":
		if len(m.guard.Interventions()) > 0 {
			// Quitting stops the guardian; ask what to do with what it did.
			m.quitAsk = true
			return m, nil
		}
		return m, tea.Quit
	case "G":
		on := !m.guard.Act
		m.guard.SetAct(on)
		if on {
			m.notify(msgOK, "Guardian armed", "runaway tool runs get deprioritized, then paused · G to disarm · l to review")
		} else {
			m.notify(msgInfo, "Guardian disarmed", "watching only · G to arm")
			// Nobody would be guarding: let ARM act again.
			if g, _ := m.arm.Status(); g.YieldedToUs() {
				return m, m.armCmd(false)
			}
		}
	case "Y":
		return m, m.toggleARM()
	case "l":
		m.guardView = !m.guardView
		m.ivSel, m.logOffset = 0, 0
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-10)
	case "pgdown":
		m.move(10)
	case "home":
		m.move(-1 << 20)
	case "end":
		m.move(1 << 20)
	case "tab":
		if m.focus == focusChats {
			m.focus = focusProcs
		} else {
			m.focus = focusChats
		}
	case "esc":
		if m.filter != "" {
			m.filter = ""
			m.refreshView()
		} else {
			m.focus = focusChats
		}
	case "left", "<":
		m.cycleSort(-1)
	case "right", ">":
		m.cycleSort(1)
	case "c":
		m.setSort("cpu")
	case "m":
		m.setSort("mem")
	case "d":
		m.setSort("disk")
	case "n":
		m.setSort("net")
	case "p":
		m.setSort("procs")
	case "r":
		m.setSort("recent")
	case "h":
		m.opts.ShowHosts = !m.opts.ShowHosts
		m.refreshView()
	case "e":
		m.showEnded = !m.showEnded
		m.refreshView()
		if m.showEnded {
			m.notify(msgInfo, "Showing ended chats with nothing left running", "they stay listed for "+monitor.Linger.String()+" · e to hide")
		} else {
			m.notify(msgInfo, "Hiding ended chats with nothing left running", "e to show")
		}
	case "u":
		m.showLimit = !m.showLimit
		if m.showLimit {
			m.notify(msgInfo, "Limit column", "LIMIT/H: the chat's percent of its agent's weekly limit per hour, over the last hour · u to hide")
		}
	case "w":
		m.showContext = !m.showContext
		if m.showContext {
			m.notify(msgInfo, "Context column", "CONTEXT 3H: the chat's context size per minute, against its window where known · w to hide")
		}
	case "t":
		m.tree = !m.tree
		m.refreshView()
		if m.tree {
			m.notify(msgInfo, "Subagents shown under their chats", "t to hide")
		}
	case "P":
		m.byProject = !m.byProject
		m.refreshView()
		if m.byProject {
			m.notify(msgInfo, "Grouped by project", "chats under their repository (worktrees count as their repo) · P to ungroup")
		} else {
			m.notify(msgInfo, "Ungrouped", "P to group by project")
		}
	case "s":
		m.sched = !m.sched
		if m.sched {
			m.notify(msgInfo, "Scheduling columns", "WAIT% time waiting for a core · IPC instructions per cycle (low = memory stalls) · P% share on performance cores · s for I/O")
		} else {
			m.notify(msgInfo, "I/O columns", "s for scheduling")
		}
	case "a":
		return m, m.pinSelected()
	case "o":
		if g := m.selected(); g != nil {
			if m.focus == focusProcs && m.procSel < len(g.Procs) {
				return m, m.openStdio(g, g.Procs[m.procSel])
			}
			return m, m.openChatLog(g)
		}
	case "z":
		return m, m.togglePause()
	case "K":
		m.askKill()
	case "f":
		m.frozen = !m.frozen
		if m.frozen {
			m.notify(msgInfo, "Row order frozen", "values keep updating · f to unfreeze")
		} else {
			m.notify(msgInfo, "Row order follows the sort again", "f to freeze")
			m.refreshView()
		}
	case "/":
		m.filtering = true
	case " ":
		m.paused = !m.paused
	case "+", "=":
		m.opts.Interval = min(m.opts.Interval+500*time.Millisecond, 10*time.Second)
		m.notify(msgInfo, "Refreshing every "+m.opts.Interval.String(), "+ slower · - faster")
	case "-", "_":
		m.opts.Interval = max(m.opts.Interval-500*time.Millisecond, 500*time.Millisecond)
		m.notify(msgInfo, "Refreshing every "+m.opts.Interval.String(), "+ slower · - faster")
	case "enter", "g":
		if g := m.selected(); g != nil {
			return m, m.jump(g)
		}
	}
	return m, nil
}

func (m *model) jump(g *monitor.Group) tea.Cmd {
	if g.Ended && len(g.Resume) > 0 {
		m.askResume(g)
		return nil
	}
	return m.jumpNow(g)
}

func (m *model) jumpNow(g *monitor.Group) tea.Cmd {
	if g.Ended && len(g.Resume) > 0 {
		m.notify(msgInfo, "Resuming "+g.Title+" in a new tab…", "")
	} else {
		m.notify(msgInfo, "Going to "+g.Title+"…", "")
	}
	ctx := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		msg, err := jump.Go(ctx, g)
		return jumpMsg{title: g.Title, msg: msg, err: err}
	}
}

// Message kinds for the banner.
const (
	msgInfo = iota
	msgOK
	msgWarn
	msgErr
)

func (m *model) setStatus(s string, isErr bool) {
	kind := msgOK
	if isErr {
		kind = msgErr
	}
	m.notify(kind, s, "")
}

// notify shows a transient message in the banner: text in bold, hint (key
// help, detail) dimmed after it.
func (m *model) notify(kind int, text, hint string) {
	m.status, m.statusHint, m.statusKind, m.statusAt = text, hint, kind, time.Now()
	m.statusErr = kind == msgErr
}

func (m *model) setSort(k string) {
	m.opts.Sort = k
	m.resort = true
	m.refreshView()
}

func (m *model) cycleSort(d int) {
	i := slices.Index(monitor.SortKeys, m.opts.Sort)
	m.setSort(monitor.SortKeys[(i+d+len(monitor.SortKeys))%len(monitor.SortKeys)])
}

func (m *model) move(d int) {
	if m.focus == focusProcs {
		if g := m.selected(); g != nil {
			m.procSel = min(max(m.procSel+d, 0), max(len(g.Procs)-1, 0))
		}
		return
	}
	if len(m.groups) == 0 {
		return
	}
	m.sel = min(max(m.sel+d, 0), len(m.groups)-1)
	m.selKey = m.groups[m.sel].Key
	m.pinned = true
	m.procSel, m.procOffset = 0, 0
}

func (m *model) selected() *monitor.Group {
	if m.sel >= 0 && m.sel < len(m.groups) {
		return m.groups[m.sel]
	}
	return nil
}

func (m *model) ingest(s *monitor.Snapshot) {
	m.snap = s
	for _, g := range waitingTransitions(m.prevStates, s.Groups) {
		text := waitingText(g)
		if m.cooledDown(g.Key, s.Time) {
			m.notify(msgWarn, text, "")
			guardian.System{}.NotifyChat("ainspect", text)
		}
	}
	m.prevStates = statesOf(s.Groups)
	if s.Interval == 0 {
		m.refreshView()
		return
	}
	m.noticeEnded(s)
	for _, e := range m.guard.Observe(s) {
		switch e.Kind {
		case guardian.EventPause, guardian.EventDeprioritize:
			m.notify(msgWarn, "Guardian "+e.Message, "l to review · r to restore there")
		}
	}
	seen := map[string]bool{}
	var total float64
	for _, g := range s.Groups {
		seen[g.Key] = true
		total += g.CPUPct
		m.history[g.Key] = appendRing(m.history[g.Key], g.CPUPct/100)
		if m.memHistory == nil {
			m.memHistory = map[string][]float64{}
		}
		m.memHistory[g.Key] = appendRing(m.memHistory[g.Key], float64(g.Mem))
	}
	for k := range m.history {
		if !seen[k] {
			delete(m.history, k)
			delete(m.memHistory, k)
		}
	}
	m.cpuHist = appendRing(m.cpuHist, total/100)
	var mem float64
	if m.procHist == nil {
		m.procHist = map[pinKey]*procHistory{}
	}
	live := map[pinKey]bool{}
	for _, g := range s.Groups {
		mem += float64(g.Mem)
		for _, p := range g.Procs {
			k := keyOf(p)
			live[k] = true
			h := m.procHist[k]
			if h == nil {
				h = &procHistory{}
				m.procHist[k] = h
			}
			h.cpu = appendRingN(h.cpu, p.CPUPct/100, procHistoryLen)
			h.mem = appendRingN(h.mem, float64(p.Mem), procHistoryLen)
		}
	}
	for k := range m.procHist {
		if !live[k] {
			delete(m.procHist, k)
		}
	}
	m.memHist = appendRing(m.memHist, mem)
	m.pressHist = append(m.pressHist, pressPoint{t: s.Time, used: 100 - s.Pressure.FreePct})
	if len(m.pressHist) > pressHistoryLen {
		m.pressHist = m.pressHist[len(m.pressHist)-pressHistoryLen:]
	}
	m.refreshView()
}

func appendRing(xs []float64, v float64) []float64 {
	xs = append(xs, v)
	if len(xs) > historyLen {
		xs = xs[len(xs)-historyLen:]
	}
	return xs
}

// waitingTransitions returns the chats that newly entered the waiting
// state since the previous snapshot. A chat seen for the first time is not
// a transition: opening ainspect over already-idle sessions must not page
// the user.
func waitingTransitions(prev map[string]string, gs []*monitor.Group) []*monitor.Group {
	var out []*monitor.Group
	for _, g := range gs {
		if g.Status != "waiting" {
			continue
		}
		if p, ok := prev[g.Key]; ok && p != "waiting" {
			out = append(out, g)
		}
	}
	return out
}

// statesOf maps each chat's status this snapshot, for transition detection.
func statesOf(gs []*monitor.Group) map[string]string {
	m := make(map[string]string, len(gs))
	for _, g := range gs {
		if g.Status != "" {
			m[g.Key] = g.Status
		}
	}
	return m
}

// waitingText names a chat the way its owner does: the agent and its
// project directory.
func waitingText(g *monitor.Group) string {
	name := g.Agent
	if g.CWD != "" {
		if b := filepath.Base(g.CWD); b != "" && b != "." && b != string(filepath.Separator) {
			name += " · " + b
		}
	}
	return name + " is waiting for input"
}

// notifyCooldown is how long a chat may not notify again: one hovering
// around the waiting window flaps, and repeated pings train people to
// ignore the notification.
const notifyCooldown = 10 * time.Minute

// cooledDown reports whether a chat may notify again, and records the
// time it did.
func (m *model) cooledDown(key string, now time.Time) bool {
	if t, ok := m.lastNotify[key]; ok && now.Sub(t) < notifyCooldown {
		return false
	}
	if m.lastNotify == nil {
		m.lastNotify = map[string]time.Time{}
	}
	m.lastNotify[key] = now
	return true
}

// refreshView recomputes the filtered, sorted group list and restores the
// selection by key so it follows a chat as rows reorder.
func (m *model) refreshView() {
	if m.snap == nil {
		return
	}
	m.applyUsage()
	m.groups = m.groups[:0]
	m.hiddenEnded = 0
	f := strings.ToLower(m.filter)
	for _, g := range m.snap.Groups {
		if !m.opts.ShowHosts && g.Kind != monitor.KindChat {
			continue
		}
		if g.Idle && g.Status == "ended" && !m.showEnded {
			m.hiddenEnded++
			continue
		}
		if f != "" && !matches(g, f) {
			continue
		}
		m.groups = append(m.groups, g)
	}
	_ = monitor.Sort(m.groups, m.opts.Sort)
	if m.frozen && !m.resort && m.order != nil {
		// Known rows keep their place; new ones follow in sorted order
		// (Sort already put them in the right relative order).
		lastChat := -1
		for _, g := range m.groups {
			if p, ok := m.order[g.Key]; ok && g.Kind == monitor.KindChat {
				lastChat = max(lastChat, p)
			}
		}
		pos := func(g *monitor.Group) float64 {
			if p, ok := m.order[g.Key]; ok {
				return float64(p)
			}
			if g.Kind == monitor.KindChat {
				return float64(lastChat) + 0.5 // with the chats, above hosts
			}
			return float64(len(m.order))
		}
		slices.SortStableFunc(m.groups, func(a, b *monitor.Group) int { return cmp.Compare(pos(a), pos(b)) })
	}
	m.resort = false
	if m.byProject {
		// Projects in the order of their highest-ranked chat; chats keep
		// their order within a project. Hosts and apps stay last.
		rank := map[string]int{}
		for i, g := range m.groups {
			if _, ok := rank[g.Project.Key]; !ok && g.Kind == monitor.KindChat {
				rank[g.Project.Key] = i
			}
		}
		slices.SortStableFunc(m.groups, func(a, b *monitor.Group) int {
			ca, cb := a.Kind == monitor.KindChat, b.Kind == monitor.KindChat
			switch {
			case ca != cb:
				if ca {
					return -1
				}
				return 1
			case !ca:
				return 0
			}
			return rank[a.Project.Key] - rank[b.Project.Key]
		})
	}
	if m.tree {
		// Children directly after their parent so selection follows the
		// tree's display order.
		var top []*monitor.Group
		kids := map[string][]*monitor.Group{}
		for _, g := range m.groups {
			if g.ParentKey != "" && m.groupByKey(g.ParentKey) >= 0 {
				kids[g.ParentKey] = append(kids[g.ParentKey], g)
			} else {
				top = append(top, g)
			}
		}
		m.groups = m.groups[:0]
		for _, g := range top {
			m.groups = append(m.groups, g)
			m.groups = append(m.groups, kids[g.Key]...)
		}
	}
	m.order = make(map[string]int, len(m.groups))
	for i, g := range m.groups {
		m.order[g.Key] = i
	}

	m.sel = 0
	for i, g := range m.groups {
		if m.pinned && g.Key == m.selKey {
			m.sel = i
			break
		}
	}
	if len(m.groups) > 0 {
		m.selKey = m.groups[m.sel].Key
		m.procSel = min(m.procSel, max(len(m.groups[m.sel].Procs)-1, 0))
	}
}

func matches(g *monitor.Group, f string) bool {
	for _, s := range []string{g.Title, g.CWD, g.ID, g.Agent, g.Model} {
		if strings.Contains(strings.ToLower(s), f) {
			return true
		}
	}
	return false
}

func (m *model) inChats(y int) bool { return y >= m.lay.chatsTop && y <= m.lay.chatsBottom }

func (m *model) inProcs(y int) bool {
	return m.lay.procsBottom > 0 && y >= m.lay.procsTop && y <= m.lay.procsBottom
}

// click handles a left click: header cells sort, rows select, and a second
// click on the same chat goes to it.
func (m *model) click(x, y int) tea.Cmd {
	if m.logv != nil && !m.guardView && m.inProcs(y) {
		m.focus = focusProcs
		m.clickLog(y)
		return nil
	}
	if m.guardView {
		if i := y - m.lay.ivDataY; i >= 0 && i < m.lay.ivRows {
			m.ivSel = i + m.lay.ivOffset
		}
		return nil
	}
	switch {
	case y == m.lay.chatsHeaderY:
		for _, c := range m.lay.sortCols {
			if x >= c.x0 && x <= c.x1 {
				m.setSort(c.key)
				break
			}
		}
	case m.inChats(y):
		i := y - m.lay.chatsDataY
		if i < 0 || i >= len(m.lay.chatRows) {
			return nil
		}
		ref := m.lay.chatRows[i]
		if ref.group < 0 {
			return nil // divider
		}
		m.focus = focusChats
		m.sel = ref.group
		g := m.groups[ref.group]
		if g.Key != m.selKey {
			m.procSel, m.procOffset = 0, 0
		}
		m.selKey = g.Key
		m.pinned = true
		if ref.proc >= 0 {
			m.procSel = ref.proc
		}
		double := m.lastClickKey == g.Key && time.Since(m.lastClickAt) < 400*time.Millisecond
		m.lastClickKey, m.lastClickAt = g.Key, time.Now()
		if double {
			m.lastClickKey = ""
			return m.jump(g)
		}
	case m.inProcs(y):
		i := y - m.lay.procsDataY
		if i >= 0 && i < len(m.lay.procRows) {
			m.focus = focusProcs
			m.procSel = m.lay.procRows[i]
		}
	}
	return nil
}

// togglePause suspends or resumes the selection: the selected process and
// its subtree when the process pane has focus, otherwise the whole chat.
func (m *model) togglePause() tea.Cmd {
	g := m.selected()
	if g == nil {
		return nil
	}
	pid, what, paused := 0, g.Title, g.Paused()
	if m.focus == focusProcs && m.procSel < len(g.Procs) {
		p := g.Procs[m.procSel]
		pid, what, paused = p.PID, fmt.Sprintf("%s (pid %d)", p.Name, p.PID), p.Stopped
	}
	targets := control.Targets(g, pid)
	return func() tea.Msg {
		var n int
		var err error
		verb := "paused"
		if paused {
			verb = "resumed"
			n, err = control.Resume(targets)
		} else {
			n, err = control.Pause(targets)
		}
		msg := fmt.Sprintf("%s %d processes: %s", verb, n, what)
		if err != nil {
			msg += ": " + err.Error()
		}
		return controlMsg{msg: msg, err: err}
	}
}

type procHistory struct{ cpu, mem []float64 }

const procHistoryLen = 60

func appendRingN(xs []float64, v float64, n int) []float64 {
	xs = append(xs, v)
	if len(xs) > n {
		xs = xs[len(xs)-n:]
	}
	return xs
}
