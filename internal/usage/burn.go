package usage

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// Analysis explains an agent's burn: how fast it goes and since when,
// where it goes (what steps did, at what context), and which chats, with
// the agents they spawned, take it.
//
// Amounts are in the agent's unit: percent of its primary limit when it
// has one, else dollars at list price.
type Analysis struct {
	Agent string
	At    time.Time
	Meter *Meter // the primary limit; nil without one
	Unit  string // "%" or "$"

	Pace   float64   // per hour, over the last hour
	Hourly []float64 // per hour, the last week, oldest first
	Change *Change   // where the pace stepped, if it did
	// Windows are the limit's resets and exhaustions seen this week.
	Windows []WindowEvent

	// The breakdown covers Span up to At.
	Span      time.Duration
	Total     float64            // in the unit
	Steps     int64              //
	Kinds     map[string]float64 // share of Total by what steps did
	CacheRead float64            // share of Total spent re-reading cached context
	Large     float64            // share of Total in steps above LargeContext
	Repeats   float64            // share of Total in steps repeating a recent call
	PerStep   float64            // the typical step's cost
	Context   int64              // the typical step's context

	Families []*Family // ranked by pace, then by Total
	Hints    []Hint
}

// Change is a step in an agent's pace.
type Change struct {
	At            time.Time
	Before, After float64 // per hour
	// Up are the families that grew most; Steady those that made up most
	// of the pace before.
	Up, Steady []*Family
}

// WindowEvent is a limit window emptied, or a new one begun.
type WindowEvent struct {
	At      time.Time
	Emptied bool // otherwise a new window began
}

// Family is a chat with the agents it spawned, transitively.
type Family struct {
	Key, Agent, ID string
	Members        int // spawned agents with usage this week
	NewMembers     int // of them, first seen after the pace changed
	ActiveMembers  int // of them, with usage in the last hour

	Pace  float64 // per hour, over the last hour
	Share float64 // of the agent's pace (of its Total when idle)
	Used  float64 // since the limit's window began (in Span without one)

	Total        float64 // in Span
	StepsPerHour float64 // over Span
	Context      int64   // typical context over Span
	Peak         int64
	Compactions  int // context drops of more than 40% in Span
	Waiting      float64
	WaitEvery    time.Duration // typical time between waiting steps
	Large        float64
	Repeats      float64
	SubShare     float64 // share of Total spent by spawned agents
	Kinds        map[string]float64
	Hourly       []float64 // per hour over Span, oldest first
	Last         time.Time

	Before, After float64 // per hour around the agent's Change
	Goal          *harness.Goal

	week []float64 // per hour over the last week
}

// Hint is an observation worth acting on. Key names the family it is
// about (Text then has a %s for its name), or is empty for the agent.
type Hint struct {
	Key  string
	Text string
}

// Analyze explains an agent's burn over the last span. It needs the
// report to have been built from the agent's events (Refresh or Build).
func (r *Report) Analyze(agent string, span time.Duration) *Analysis {
	span = max(span, time.Hour)
	evs := r.events[agent]
	now := r.At
	a := &Analysis{Agent: agent, At: now, Unit: "$", Span: span, Kinds: map[string]float64{}, Meter: r.Primary(agent)}
	factor := 1.0
	if a.Meter != nil {
		factor, a.Unit = a.Meter.PctPerDollar, "%"
	}

	// Families: every session up to its root.
	parent := map[string]string{}
	for _, e := range evs {
		if e.Parent != "" {
			parent[e.Session] = e.Parent
		}
	}
	root := func(s string) string {
		for i := 0; i < 16 && parent[s] != ""; i++ {
			s = parent[s]
		}
		return s
	}

	// Hours on the clock, the last one still running.
	hours := int(Weekly / time.Hour)
	week := now.Truncate(time.Hour).Add(-time.Duration(hours-1) * time.Hour)
	a.Hourly = make([]float64, hours)
	from := now.Add(-span)
	spanHours := int(math.Ceil(span.Hours()))
	windowStart := from
	if a.Meter != nil {
		windowStart = a.Meter.ResetsAt.Add(-a.Meter.Window)
	}
	fams := map[string]*Family{}
	members := map[string]map[string]time.Time{} // family → member → first usage
	active := map[string]map[string]bool{}
	type ctxPoint struct {
		at  time.Time
		ctx int64
	}
	ctxs := map[string][]ctxPoint{} // root session's own context, for compactions
	waitSteps := map[string]int64{}
	activeMinutes := map[string]map[int64]bool{}
	var ctxTotal int64
	var cacheRead float64
	for _, e := range evs {
		w := Weight(e) * factor
		rt := root(e.Session)
		f := fams[rt]
		if f == nil {
			f = &Family{Key: agent + ":" + rt, Agent: agent, ID: rt, Kinds: map[string]float64{},
				Hourly: make([]float64, spanHours), week: make([]float64, hours)}
			fams[rt] = f
			members[rt], active[rt], activeMinutes[rt] = map[string]time.Time{}, map[string]bool{}, map[int64]bool{}
		}
		if e.Session != rt {
			if t, ok := members[rt][e.Session]; !ok || e.Time.Before(t) {
				members[rt][e.Session] = e.Time
			}
		}
		if e.Time.After(f.Last) {
			f.Last = e.Time
		}
		if !e.Time.Before(week) {
			if i := int(e.Time.Sub(week) / time.Hour); i >= 0 && i < hours {
				a.Hourly[i] += w
				f.week[i] += w
			}
		}
		if !e.Time.Before(windowStart) {
			f.Used += w
		}
		if !e.Time.Before(now.Add(-time.Hour)) {
			f.Pace += w
			a.Pace += w
			if e.Session != rt {
				active[rt][e.Session] = true
			}
		}
		if e.Time.Before(from) {
			continue
		}
		steps := max(e.Steps, 1)
		kind := e.Kind
		if kind == "" {
			kind = "other"
		}
		a.Total += w
		a.Steps += steps
		a.Kinds[kind] += w
		f.Total += w
		f.Kinds[kind] += w
		f.StepsPerHour += float64(steps)
		if e.Large {
			a.Large += w
			f.Large += w
		}
		if e.Repeats > 0 {
			r := w * float64(e.Repeats) / float64(steps)
			a.Repeats += r
			f.Repeats += r
		}
		if kind == harness.StepWait {
			f.Waiting += w
			waitSteps[rt] += steps
		}
		if e.Session != rt {
			f.SubShare += w
		} else if e.Context > 0 {
			ctxs[rt] = append(ctxs[rt], ctxPoint{e.Time, e.Context})
		}
		ctx := e.ContextTotal
		if ctx == 0 {
			ctx = e.Context * steps
		}
		ctxTotal += ctx
		f.Context += ctx // a sum until divided below
		f.Peak = max(f.Peak, e.Context)
		cacheRead += float64(e.CacheRead) * priceOf(e.Model).read / 1e6 * factor
		if i := int(e.Time.Sub(from) / time.Hour); i >= 0 && i < spanHours {
			f.Hourly[i] += w
		}
		activeMinutes[rt][e.Time.Unix()/60] = true
	}
	if a.Total > 0 {
		for k := range a.Kinds {
			a.Kinds[k] /= a.Total
		}
		a.CacheRead, a.Large, a.Repeats = cacheRead/a.Total, a.Large/a.Total, a.Repeats/a.Total
	}
	if a.Steps > 0 {
		a.PerStep, a.Context = a.Total/float64(a.Steps), ctxTotal/a.Steps
	}

	for rt, f := range fams {
		steps := f.StepsPerHour
		f.StepsPerHour = steps / span.Hours()
		if steps > 0 {
			f.Context = int64(float64(f.Context) / steps)
		}
		if f.Total > 0 {
			for k := range f.Kinds {
				f.Kinds[k] /= f.Total
			}
			f.Waiting, f.Large, f.Repeats, f.SubShare = f.Waiting/f.Total, f.Large/f.Total, f.Repeats/f.Total, f.SubShare/f.Total
		}
		if n := waitSteps[rt]; n > 0 {
			f.WaitEvery = time.Duration(float64(len(activeMinutes[rt])) * float64(time.Minute) / float64(n))
		}
		pts := ctxs[rt]
		sort.Slice(pts, func(i, j int) bool { return pts[i].at.Before(pts[j].at) })
		for i := 1; i < len(pts); i++ {
			if float64(pts[i].ctx) < 0.6*float64(pts[i-1].ctx) {
				f.Compactions++
			}
		}
		f.Members, f.ActiveMembers = len(members[rt]), len(active[rt])
		if g, ok := r.goals[agent][rt]; ok {
			f.Goal = &g
		}
		if a.Pace > 0 {
			f.Share = f.Pace / a.Pace
		} else if a.Total > 0 {
			f.Share = f.Total / a.Total
		}
		a.Families = append(a.Families, f)
	}
	sort.Slice(a.Families, func(i, j int) bool {
		x, y := a.Families[i], a.Families[j]
		if x.Pace != y.Pace {
			return x.Pace > y.Pace
		}
		if x.Total != y.Total {
			return x.Total > y.Total
		}
		return x.Key < y.Key
	})

	a.Change = a.change(week, members)
	if a.Meter != nil {
		a.Windows = windows(a.Meter.Points, week)
	}
	a.Hints = a.hints()
	return a
}

// change finds the hour where the pace stepped: the split of the week's
// hours (from the first active one) into two runs that best explains it,
// if the runs differ by at least 40% and last six hours each.
func (a *Analysis) change(week time.Time, members map[string]map[string]time.Time) *Change {
	h := a.Hourly
	first := slices.IndexFunc(h, func(v float64) bool { return v > 0 })
	if first < 0 || len(h)-first < 12 {
		return nil
	}
	h = h[first:]
	// Prefix sums for the two-run fit.
	sum, sq := make([]float64, len(h)+1), make([]float64, len(h)+1)
	for i, v := range h {
		sum[i+1], sq[i+1] = sum[i]+v, sq[i]+v*v
	}
	sse := func(i, j int) float64 { // squared error of h[i:j] around its mean
		n := float64(j - i)
		s := sum[j] - sum[i]
		return sq[j] - sq[i] - s*s/n
	}
	best, bestK := sse(0, len(h)), -1
	for k := 6; k <= len(h)-6; k++ {
		if e := sse(0, k) + sse(k, len(h)); e < best {
			best, bestK = e, k
		}
	}
	if bestK < 0 {
		return nil
	}
	before := (sum[bestK]) / float64(bestK)
	after := (sum[len(h)] - sum[bestK]) / float64(len(h)-bestK)
	if before <= 0 || (after/before < 1.4 && after/before > 1/1.4) {
		return nil
	}
	at := week.Add(time.Duration(first+bestK) * time.Hour)
	c := &Change{At: at, Before: before, After: after}

	// Each family's pace around the change.
	split := first + bestK
	var up, steady []*Family
	for _, f := range a.Families {
		for i, v := range f.week[first:] {
			if i+first < split {
				f.Before += v
			} else {
				f.After += v
			}
		}
		f.Before /= float64(bestK)
		f.After /= float64(len(h) - bestK)
		for _, t := range members[f.ID] {
			if !t.Before(at) {
				f.NewMembers++
			}
		}
		if f.After-f.Before >= 0.1*math.Abs(after-before) && after > before {
			up = append(up, f)
		}
		if f.Before >= 0.15*before {
			steady = append(steady, f)
		}
	}
	sort.Slice(up, func(i, j int) bool { return up[i].After-up[i].Before > up[j].After-up[j].Before })
	sort.Slice(steady, func(i, j int) bool { return steady[i].Before > steady[j].Before })
	c.Up, c.Steady = up[:min(len(up), 4)], steady[:min(len(steady), 4)]
	return c
}

// windows reads a limit's history for windows emptied and begun.
func windows(points []harness.LimitPoint, since time.Time) []WindowEvent {
	var out []WindowEvent
	for i := 1; i < len(points); i++ {
		p, q := points[i-1], points[i]
		if q.Time.Before(since) {
			continue
		}
		var ev WindowEvent
		switch {
		case q.UsedPct < p.UsedPct-5:
			ev = WindowEvent{At: q.Time}
		case q.UsedPct >= 100 && p.UsedPct < 100:
			ev = WindowEvent{At: q.Time, Emptied: true}
		default:
			continue
		}
		// Many logs report the same moment; keep its first report.
		if n := len(out); n > 0 && out[n-1].Emptied == ev.Emptied && ev.At.Sub(out[n-1].At) < 6*time.Hour {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// hints restate the numbers that suggest an action.
func (a *Analysis) hints() []Hint {
	var out []Hint
	for _, f := range a.Families {
		if f.Total < 0.05*a.Total {
			continue
		}
		if f.Waiting >= 0.25 {
			text := "%s spends " + pct(f.Waiting) + " of its burn waiting"
			if f.WaitEvery > 0 && f.WaitEvery < 10*time.Minute {
				text += ", checking every ~" + f.WaitEvery.Round(time.Second).String()
			}
			if f.Context > 0 {
				text += "; each check re-reads " + tokens(f.Context) + " of context"
			}
			out = append(out, Hint{Key: f.Key, Text: text})
		}
		if f.Repeats >= 0.1 {
			out = append(out, Hint{Key: f.Key, Text: "%s repeats itself: " + pct(f.Repeats) + " of its burn redoes a call it made shortly before"})
		}
		if f.NewMembers >= 50 || f.Members >= 100 {
			n := f.Members
			out = append(out, Hint{Key: f.Key, Text: "%s spawned " + itoa(n) + " agents, " + pct(f.SubShare) + " of its burn"})
		}
	}
	var unbudgeted []*Family
	for _, f := range a.Families {
		if f.Goal != nil && f.Goal.Budget == 0 && f.Total > 0 && f.Goal.Status != "complete" {
			unbudgeted = append(unbudgeted, f)
		}
	}
	if len(unbudgeted) > 0 {
		text := itoa(len(unbudgeted)) + " goals that ran in this span have no token budget; without one a goal runs until the window is gone"
		if len(unbudgeted) == 1 {
			out = append(out, Hint{Key: unbudgeted[0].Key, Text: "%s's goal has no token budget; without one it runs until the window is gone"})
		} else {
			out = append(out, Hint{Text: text})
		}
	}
	if a.Large >= 0.3 {
		out = append(out, Hint{Text: pct(a.Large) + " of the burn is in steps above " + tokens(LargeContext) +
			" of context, each costing several times one at 100k; compacting or starting fresh earlier cuts it"})
	}
	if a.Kinds[harness.StepRead] >= 0.2 {
		out = append(out, Hint{Text: pct(a.Kinds[harness.StepRead]) + " of the burn is steps that only read (cat, grep, sed -n…); " +
			"at " + tokens(a.Context) + " of context each costs as much as a build"})
	}
	return out
}

func pct(f float64) string { return strconv.Itoa(int(math.Round(100*f))) + "%" }

func itoa(n int) string { return strconv.Itoa(n) }

// tokens renders a token count briefly: "260k", "1.2M".
func tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 1000:
		return strconv.Itoa(int(math.Round(float64(n)/1000))) + "k"
	}
	return strconv.Itoa(int(n))
}
