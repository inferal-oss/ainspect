package usage

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// Weekly is the window sessions are measured against when a harness has
// one: the longest limit up to a week.
const Weekly = 7 * 24 * time.Hour

// Report is how the harnesses' limits stand and what each session takes
// from them.
type Report struct {
	At       time.Time
	Meters   []Meter
	Sessions map[string]*Session // by group key, "<agent>:<session id>"
	Errors   map[string]string   // per agent: why its limits are unavailable

	events map[string][]harness.UsageEvent // per agent, for Analyze
	goals  map[string]map[string]harness.Goal
}

// Meter is one limit: how much is used and how fast it goes.
type Meter struct {
	Agent string
	harness.Limit
	// UsedPct is the share used now: the provider's last word, plus local
	// usage since.
	UsedPct float64
	// Estimated marks a limit whose window reset since the provider last
	// reported it: UsedPct is local usage only.
	Estimated bool
	// Primary is the limit sessions are measured against: the longest up
	// to a week, over every model.
	Primary bool
	// PctPerDollar converts weighted usage into a share of the limit. Zero
	// when the limit can't be split by session.
	PctPerDollar float64
	Rate         float64   // percent per hour over the last hour
	Full         time.Time // when it runs out at Rate, if before it resets
}

// Split reports whether the limit is attributed to sessions.
func (m Meter) Split() bool { return m.PctPerDollar > 0 }

// Session is what one session takes.
type Session struct {
	Key, Agent, ID string
	// Weighted usage (dollars at list price) since the primary limit's
	// window began (a week without one), over the last hour and over the
	// last ten minutes.
	Cost, CostHour, Cost10m float64
	// Share is the session's part of its agent's usage over the last hour.
	Share float64
	Last  time.Time // the session's latest usage
	// Context is the tokens in the session's context at its latest
	// request, and ContextWindow its model's limit (zero when unknown).
	Context, ContextWindow int64
	contextAt              time.Time
	// ContextHistory is the context size at the end of each of the last
	// ContextSpan minutes, oldest first; zero before the session's first
	// request in the span.
	ContextHistory []int64
	// Primary is the session's take of its agent's primary limit; Limits
	// has it for every limit that can be split by session, by name.
	Primary *Take
	Limits  map[string]Take
	// Family is Primary with the agents the session spawned added in,
	// and Members how many of them used anything this week.
	Family  *Take
	Members int
	Parent  string
}

// Take is a session's part of one limit, in percent of the limit.
type Take struct {
	Limit string
	Used  float64 // since the limit's window began
	Rate  float64 // per hour, over the last hour
	Now   float64 // per hour, over the last ten minutes
}

// ContextSpan is how many minutes of context history sessions carry.
const ContextSpan = 180

// Tracker builds reports from the harnesses that report usage or limits.
type Tracker struct {
	hs []harness.Harness
	// Progress, if set, is told what Refresh is reading, for a viewer
	// waiting on it: "codex usage", "claude limits".
	Progress func(stage string)
}

// NewTracker tracks the given harnesses; those reporting neither usage
// nor limits are skipped.
func NewTracker(hs []harness.Harness) *Tracker {
	t := &Tracker{}
	for _, h := range hs {
		_, u := h.(harness.UsageReporter)
		_, l := h.(harness.LimitReporter)
		if u || l {
			t.hs = append(t.hs, h)
		}
	}
	return t
}

// Only limits the tracker to the named agents (all when none are named),
// so that asking about one agent reads nothing of the others.
func (t *Tracker) Only(agents ...string) *Tracker {
	if len(agents) == 0 {
		return t
	}
	var hs []harness.Harness
	for _, h := range t.hs {
		if slices.Contains(agents, h.Name()) {
			hs = append(hs, h)
		}
	}
	t.hs = hs
	return t
}

// Refresh asks every harness for its usage and limits. The first refresh
// may read gigabytes of logs; later ones read only what was appended.
func (t *Tracker) Refresh(ctx context.Context, now time.Time) *Report {
	r := newReport(now)
	progress := func(string) {}
	if t.Progress != nil {
		progress = t.Progress
		SetProgress(t.Progress) // the logs say how far they have read
		defer SetProgress(nil)
	}
	for _, h := range t.hs {
		var lims []harness.Limit
		if lr, ok := h.(harness.LimitReporter); ok {
			stage := h.Name() + " limits"
			if h.Name() == "claude" {
				stage += " (macOS may ask to let ainspect read the keychain)"
			}
			progress(stage)
			l, err := lr.Limits(ctx)
			if err != nil {
				r.Errors[h.Name()] = err.Error()
			}
			lims = l
		}
		var evs []harness.UsageEvent
		if ur, ok := h.(harness.UsageReporter); ok {
			progress(h.Name() + " usage: checking for new transcripts")
			evs = ur.Usage(ctx, now.Add(-Keep))
		}
		if gr, ok := h.(harness.GoalReporter); ok {
			progress(h.Name() + " goals")
			r.goals[h.Name()] = gr.Goals(ctx)
		}
		r.add(h.Name(), evs, lims, now)
	}
	sort.SliceStable(r.Meters, func(i, j int) bool {
		a, b := r.Meters[i], r.Meters[j]
		if a.Agent != b.Agent {
			return a.Agent < b.Agent
		}
		if a.Primary != b.Primary {
			return a.Primary
		}
		return a.Window > b.Window
	})
	return r
}

// Build computes a report from usage and limits already gathered, for one
// agent; it is Refresh without the harnesses.
func Build(agent string, evs []harness.UsageEvent, lims []harness.Limit, now time.Time) *Report {
	r := newReport(now)
	r.add(agent, evs, lims, now)
	return r
}

func newReport(now time.Time) *Report {
	return &Report{At: now, Sessions: map[string]*Session{}, Errors: map[string]string{},
		events: map[string][]harness.UsageEvent{}, goals: map[string]map[string]harness.Goal{}}
}

func (r *Report) add(agent string, evs []harness.UsageEvent, lims []harness.Limit, now time.Time) {
	r.events[agent] = evs
	weights := make([]float64, len(evs))
	for i, e := range evs {
		weights[i] = Weight(e)
	}
	cost := func(model string, from, to time.Time) float64 {
		var sum float64
		for i, e := range evs {
			if !e.Time.Before(from) && !e.Time.After(to) && matchModel(model, e.Model) {
				sum += weights[i]
			}
		}
		return sum
	}

	var meters []Meter
	for _, lim := range lims {
		if len(lim.Points) == 0 {
			continue
		}
		meters = append(meters, meter(agent, lim, cost, now))
	}
	var primary *Meter
	for i := range meters {
		m := &meters[i]
		if !m.Split() || m.Model != "" {
			continue
		}
		better := primary == nil ||
			(m.Window <= Weekly+time.Hour) != (primary.Window <= Weekly+time.Hour) && m.Window <= Weekly+time.Hour ||
			(m.Window <= Weekly+time.Hour) == (primary.Window <= Weekly+time.Hour) && m.Window > primary.Window
		if better {
			primary = m
		}
	}
	if primary != nil {
		primary.Primary = true
	}

	from := now.Add(-Weekly)
	if primary != nil {
		from = primary.ResetsAt.Add(-primary.Window)
	}
	hour, tenMin := now.Add(-time.Hour), now.Add(-10*time.Minute)
	var agentHour float64
	for i, e := range evs {
		s := r.Sessions[agent+":"+e.Session]
		if s == nil {
			s = &Session{Key: agent + ":" + e.Session, Agent: agent, ID: e.Session, Limits: map[string]Take{}}
			r.Sessions[s.Key] = s
		}
		w := weights[i]
		if !e.Time.Before(from) {
			s.Cost += w
		}
		if !e.Time.Before(hour) {
			s.CostHour += w
			agentHour += w
		}
		if !e.Time.Before(tenMin) {
			s.Cost10m += w
		}
		if e.Time.After(s.Last) {
			s.Last = e.Time
		}
		if e.Parent != "" {
			s.Parent = e.Parent
		}
		if e.Context > 0 && !e.Time.Before(s.contextAt) {
			s.Context, s.ContextWindow, s.contextAt = e.Context, e.ContextWindow, e.Time
		}
		for _, m := range meters {
			if !m.Split() || !matchModel(m.Model, e.Model) {
				continue
			}
			t := s.Limits[m.Name]
			t.Limit = m.Name
			if !e.Time.Before(m.ResetsAt.Add(-m.Window)) {
				t.Used += w * m.PctPerDollar
			}
			if !e.Time.Before(hour) {
				t.Rate += w * m.PctPerDollar
			}
			if !e.Time.Before(tenMin) {
				t.Now += w * m.PctPerDollar * 6
			}
			s.Limits[m.Name] = t
		}
	}
	r.contextHistory(agent, evs, now)
	for _, s := range r.Sessions {
		if s.Agent != agent {
			continue
		}
		if agentHour > 0 {
			s.Share = s.CostHour / agentHour
		}
		if primary != nil {
			if t, ok := s.Limits[primary.Name]; ok {
				s.Primary = &t
			}
		}
	}
	r.families(agent)
	r.Meters = append(r.Meters, meters...)
}

// meter calibrates one limit against local usage: the share it last
// reported, over the weighted usage in its window up to then, is what a
// dollar of usage takes. It assumes the window's usage is all local; use
// on other machines or apps makes every session look a little costlier.
func meter(agent string, lim harness.Limit, cost func(model string, from, to time.Time) float64, now time.Time) Meter {
	m := Meter{Agent: agent, Limit: lim}
	last := lim.Points[len(lim.Points)-1]
	m.UsedPct = last.UsedPct
	windowed := lim.Window > 0 && !lim.ResetsAt.IsZero()
	if !windowed || lim.External {
		return m
	}
	start := lim.ResetsAt.Add(-lim.Window)
	if c := cost(lim.Model, start, last.Time); c > 0 && last.UsedPct > 0 {
		m.PctPerDollar = last.UsedPct / c
	}
	// A window that has barely begun calibrates on a few cents: what a
	// dollar takes is the account's, so the last window says it better.
	if last.UsedPct < calibrateMin {
		if prev := prevPctPerDollar(lim, start, cost); prev > 0 {
			m.PctPerDollar = prev
		}
	}
	rolled := false
	for !m.ResetsAt.After(now) {
		m.ResetsAt = m.ResetsAt.Add(m.Window)
		rolled = true
	}
	if rolled {
		m.Estimated = true
		m.UsedPct = cost(lim.Model, m.ResetsAt.Add(-m.Window), now) * m.PctPerDollar
	} else {
		// Usage is kept per minute, stamped with the minute's start: the
		// reading's own minute went into the calibration, and the next one
		// on is new.
		m.UsedPct += cost(lim.Model, last.Time.Truncate(time.Minute).Add(time.Minute), now) * m.PctPerDollar
	}
	m.UsedPct = min(m.UsedPct, 100)
	m.Rate = cost(lim.Model, now.Add(-time.Hour), now) * m.PctPerDollar
	if m.Rate > 0 && m.UsedPct < 100 {
		full := now.Add(time.Duration((100 - m.UsedPct) / m.Rate * float64(time.Hour)))
		if full.Before(m.ResetsAt) {
			m.Full = full
		}
	}
	return m
}

// calibrateMin is the share of a limit used before its window calibrates
// on its own usage.
const calibrateMin = 3.0

// prevPctPerDollar calibrates on the window before the one starting at
// start: the rise of its readings up to its end, over the usage in
// between. Windows don't always last their length (a limit can be reset
// early), so the rise is taken back to the window's last drop. It is 0
// without enough of a rise to go on.
func prevPctPerDollar(lim harness.Limit, start time.Time, cost func(model string, from, to time.Time) float64) float64 {
	ps := lim.Points
	j := sort.Search(len(ps), func(i int) bool { return !ps[i].Time.Before(start) }) - 1
	if j < 1 {
		return 0
	}
	i := j
	for i > 0 && !ps[i-1].Time.Before(start.Add(-lim.Window)) && ps[i-1].UsedPct <= ps[i].UsedPct {
		i--
	}
	rise := ps[j].UsedPct - ps[i].UsedPct
	if rise < calibrateMin {
		return 0
	}
	if c := cost(lim.Model, ps[i].Time, ps[j].Time); c > 0 {
		return rise / c
	}
	return 0
}

func matchModel(want, model string) bool {
	return want == "" || strings.Contains(strings.ToLower(model), strings.ToLower(want))
}

// Agents lists the agents in the report: those with usage or limits.
func (r *Report) Agents() []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, m := range r.Meters {
		add(m.Agent)
	}
	for _, s := range r.Sessions {
		add(s.Agent)
	}
	sort.Strings(out)
	return out
}

// Primary returns the agent's primary meter, if it has one.
func (r *Report) Primary(agent string) *Meter {
	for i := range r.Meters {
		if r.Meters[i].Agent == agent && r.Meters[i].Primary {
			return &r.Meters[i]
		}
	}
	return nil
}

// Top returns an agent's sessions ranked by what they took from its
// primary limit (by weighted usage where it has none).
func (r *Report) Top(agent string) []*Session {
	var out []*Session
	for _, s := range r.Sessions {
		if s.Agent == agent {
			out = append(out, s)
		}
	}
	key := func(s *Session) float64 {
		if s.Primary != nil {
			return s.Primary.Used
		}
		return -1 / (1 + s.Cost) // after every calibrated session, by cost
	}
	sort.Slice(out, func(i, j int) bool {
		if ki, kj := key(out[i]), key(out[j]); ki != kj {
			return ki > kj
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Describe names the given sessions: titles and directories from their
// harnesses, by group key.
func (t *Tracker) Describe(ctx context.Context, ss []*Session) map[string]harness.Session {
	ids := map[string][]string{}
	for _, s := range ss {
		ids[s.Agent] = append(ids[s.Agent], s.ID)
	}
	out := map[string]harness.Session{}
	for _, h := range t.hs {
		if len(ids[h.Name()]) == 0 {
			continue
		}
		for id, d := range h.Describe(ctx, ids[h.Name()]) {
			out[h.Name()+":"+id] = d
		}
	}
	return out
}

// contextHistory fills in each session's context size per minute over
// the last ContextSpan minutes, carrying a size forward until the next
// request changes it.
func (r *Report) contextHistory(agent string, evs []harness.UsageEvent, now time.Time) {
	type point struct {
		at  time.Time
		ctx int64
	}
	first := now.Truncate(time.Minute).Add(-(ContextSpan - 1) * time.Minute)
	perMinute := map[string]map[int]point{} // session → minute index → latest
	before := map[string]point{}            // session → latest before the span
	for _, e := range evs {
		if e.Context <= 0 {
			continue
		}
		key := agent + ":" + e.Session
		if e.Time.Before(first) {
			if e.Time.After(before[key].at) {
				before[key] = point{e.Time, e.Context}
			}
			continue
		}
		i := int(e.Time.Sub(first) / time.Minute)
		if i >= ContextSpan {
			i = ContextSpan - 1
		}
		if perMinute[key] == nil {
			perMinute[key] = map[int]point{}
		}
		if p, ok := perMinute[key][i]; !ok || !e.Time.Before(p.at) {
			perMinute[key][i] = point{e.Time, e.Context}
		}
	}
	for key, s := range r.Sessions {
		if s.Agent != agent || (perMinute[key] == nil && before[key].ctx == 0) {
			continue
		}
		hist := make([]int64, ContextSpan)
		cur := before[key].ctx
		for i := range hist {
			if p, ok := perMinute[key][i]; ok {
				cur = p.ctx
			}
			hist[i] = cur
		}
		s.ContextHistory = hist
	}
}

// families sums each session's take with those of the agents it spawned.
func (r *Report) families(agent string) {
	for _, s := range r.Sessions {
		if s.Agent != agent || s.Primary == nil {
			continue
		}
		cur := s
		for i := 0; i < 16; i++ {
			if cur.Family == nil {
				cur.Family = &Take{Limit: s.Primary.Limit}
			}
			cur.Family.Used += s.Primary.Used
			cur.Family.Rate += s.Primary.Rate
			cur.Family.Now += s.Primary.Now
			if cur != s {
				cur.Members++
			}
			if cur.Parent == "" {
				break
			}
			next := r.Sessions[agent+":"+cur.Parent]
			if next == nil {
				break
			}
			cur = next
		}
	}
}
