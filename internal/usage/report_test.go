package usage

import (
	"math"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestReportCalibratesAgainstTheWeeklyLimit(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	start := now.Add(-48 * time.Hour)
	// Sonnet output costs $15 per million tokens: each event is $15.
	ev := func(session string, at time.Time) harness.UsageEvent {
		return harness.UsageEvent{Session: session, Time: at, Model: "claude-sonnet-4", Output: 1_000_000}
	}
	evs := []harness.UsageEvent{
		ev("a", start.Add(time.Hour)),     // $15 in the window
		ev("a", now.Add(-30*time.Minute)), // $15 in the last hour
		ev("b", start.Add(2*time.Hour)),   // $15 in the window
		ev("b", start.Add(-24*time.Hour)), // before the window: not counted
		{Session: "b", Time: now.Add(-5 * time.Minute), Model: "claude-sonnet-4", Context: 120_000},
	}
	weekly := harness.Limit{Account: "claude", Name: "weekly", Window: Weekly, ResetsAt: start.Add(Weekly),
		Points: []harness.LimitPoint{{Time: now.Add(-time.Hour), UsedPct: 6}}} // $30 so far: 0.2% per dollar
	five := harness.Limit{Account: "claude", Name: "5h", Window: 5 * time.Hour, ResetsAt: now.Add(time.Hour),
		Points: []harness.LimitPoint{{Time: now.Add(-time.Hour), UsedPct: 50}}}
	opus := harness.Limit{Account: "claude", Name: "weekly opus", Window: Weekly, ResetsAt: start.Add(Weekly), Model: "opus",
		Points: []harness.LimitPoint{{Time: now, UsedPct: 3}}}
	other := harness.Limit{Account: "claude", Name: "weekly other apps", Window: Weekly, ResetsAt: start.Add(Weekly), External: true,
		Points: []harness.LimitPoint{{Time: now, UsedPct: 40}}}

	r := Build("claude", evs, []harness.Limit{five, weekly, opus, other}, now)
	p := r.Primary("claude")
	if p == nil || p.Name != "weekly" {
		t.Fatalf("primary = %+v, want weekly", p)
	}
	if !near(p.PctPerDollar, 0.2) || !near(p.UsedPct, 9) || !near(p.Rate, 3) {
		t.Errorf("weekly: per dollar %v used %v rate %v, want 0.2, 9, 3", p.PctPerDollar, p.UsedPct, p.Rate)
	}
	if want := now.Add(time.Duration((100 - 9) / 3.0 * float64(time.Hour))); !p.Full.Equal(want) && p.Full.Before(p.ResetsAt) {
		t.Errorf("full at %v, want %v", p.Full, want)
	}
	for _, m := range r.Meters {
		switch m.Name {
		case "weekly opus", "weekly other apps":
			if m.Split() {
				t.Errorf("%s split by session; nothing local counts against it", m.Name)
			}
		}
	}

	a, b := r.Sessions["claude:a"], r.Sessions["claude:b"]
	if a.Primary == nil || !near(a.Primary.Used, 6) || !near(a.Primary.Rate, 3) {
		t.Errorf("a: %+v, want used 6 rate 3", a.Primary)
	}
	if b.Primary == nil || !near(b.Primary.Used, 3) || b.Primary.Rate != 0 {
		t.Errorf("b: %+v, want used 3 rate 0", b.Primary)
	}
	if !near(a.Share, 1) {
		t.Errorf("a's share of the last hour = %v, want 1", a.Share)
	}
	if b.Context != 120_000 {
		t.Errorf("b's context = %d, want 120000", b.Context)
	}
	if top := r.Top("claude"); top[0].ID != "a" {
		t.Errorf("top = %s, want a", top[0].ID)
	}
}

func TestReportRollsOverAReset(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	reset := now.Add(-2 * time.Hour)
	evs := []harness.UsageEvent{
		{Session: "a", Time: reset.Add(-time.Hour), Model: "sonnet", Output: 1_000_000}, // $15 before the reset
		{Session: "a", Time: now.Add(-time.Hour), Model: "sonnet", Output: 1_000_000},   // $15 after
	}
	lim := harness.Limit{Name: "weekly", Window: Weekly, ResetsAt: reset,
		Points: []harness.LimitPoint{{Time: reset.Add(-30 * time.Minute), UsedPct: 30}}}
	m := Build("x", evs, []harness.Limit{lim}, now).Primary("x")
	if m == nil || !m.Estimated || !near(m.UsedPct, 30) || !m.ResetsAt.Equal(reset.Add(Weekly)) {
		t.Fatalf("rolled meter = %+v, want estimated 30%% resetting a week after the last reset", m)
	}
}

func TestReportWithoutLimits(t *testing.T) {
	now := time.Now()
	r := Build("pi", []harness.UsageEvent{
		{Session: "a", Time: now.Add(-time.Minute), Model: "x", Output: 1000},
		{Session: "b", Time: now.Add(-time.Minute), Model: "x", Output: 3000},
	}, nil, now)
	if r.Primary("pi") != nil {
		t.Fatal("primary without limits")
	}
	if a := r.Sessions["pi:a"]; a.Primary != nil || !near(a.Share, 0.25) {
		t.Errorf("a = %+v, want a quarter of the hour and no limit", a)
	}
}

func TestWeight(t *testing.T) {
	e := harness.UsageEvent{Model: "claude-opus-5-5", Input: 1e6, CacheWrite: 1e6, CacheRead: 1e6, Output: 1e6}
	if w := Weight(e); !near(w, 5+6.25+0.5+25) {
		t.Errorf("opus weight = %v", w)
	}
	e.Cost = 2
	if w := Weight(e); w != 2 {
		t.Errorf("own cost ignored: %v", w)
	}
}

func TestContextHistory(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 30, 0, time.UTC)
	r := Build("x", []harness.UsageEvent{
		{Session: "a", Time: now.Add(-5 * time.Hour), Context: 50},     // before the span: carried in
		{Session: "a", Time: now.Add(-60 * time.Minute), Context: 900}, // grows
		{Session: "a", Time: now.Add(-30 * time.Minute), Context: 100}, // compacted
		{Session: "a", Time: now.Add(-30 * time.Minute), Output: 1},    // no context: ignored
	}, nil, now)
	h := r.Sessions["x:a"].ContextHistory
	if len(h) != ContextSpan || h[0] != 50 || h[ContextSpan-61] != 900 || h[ContextSpan-1] != 100 {
		t.Fatalf("history first %d, an hour ago %d, now %d", h[0], h[ContextSpan-61], h[ContextSpan-1])
	}
	if s := r.Sessions["x:a"]; s.Context != 100 {
		t.Errorf("context %d, want the latest, 100", s.Context)
	}
}

// Usage is kept per minute, stamped with the minute's start: the minute
// after a reading taken mid-minute is new usage, not part of the reading.
func TestReportCountsTheMinuteAfterAReading(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 5, 0, 0, time.UTC)
	reading := time.Date(2026, 12, 13, 12, 0, 30, 0, time.UTC)
	evs := []harness.UsageEvent{
		{Session: "a", Time: reading.Add(-time.Hour), Model: "sonnet", Output: 1_000_000},                        // $15: 10%
		{Session: "a", Time: reading.Truncate(time.Minute).Add(time.Minute), Model: "sonnet", Output: 1_000_000}, // 12:01
	}
	lim := harness.Limit{Name: "weekly", Window: Weekly, ResetsAt: now.Add(24 * time.Hour),
		Points: []harness.LimitPoint{{Time: reading, UsedPct: 10}}}
	if m := Build("x", evs, []harness.Limit{lim}, now).Primary("x"); m == nil || !near(m.UsedPct, 20) {
		t.Fatalf("used %+v, want 20%%", m)
	}
}

func TestAnalyzeWithoutASpan(t *testing.T) {
	now := time.Now()
	r := Build("x", []harness.UsageEvent{{Session: "a", Time: now.Add(-time.Minute), Model: "sonnet", Output: 1000}}, nil, now)
	for _, span := range []time.Duration{0, -time.Hour} {
		if a := r.Analyze("x", span); a.Span != time.Hour || len(a.Families) != 1 || math.IsNaN(a.Families[0].StepsPerHour) {
			t.Errorf("span %v: %+v", span, a)
		}
	}
}

// A window that has barely begun keeps the last window's calibration: a
// reading of 1% over a few cents says little about what a dollar takes.
func TestReportCalibratesAFreshWindowOnTheLastOne(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	start := now.Add(-time.Hour) // the window began an hour ago
	sonnet := func(at time.Time, out int64) harness.UsageEvent {
		return harness.UsageEvent{Session: "a", Time: at, Model: "sonnet", Output: out} // $15 a million
	}
	evs := []harness.UsageEvent{
		sonnet(start.Add(-40*time.Hour), 1_000_000), // the last window: 30% over $30
		sonnet(start.Add(-10*time.Hour), 1_000_000),
		sonnet(start.Add(10*time.Minute), 10_000), // this one: 1% over $0.15
	}
	lim := harness.Limit{Name: "weekly", Window: Weekly, ResetsAt: start.Add(Weekly), Points: []harness.LimitPoint{
		{Time: start.Add(-48 * time.Hour), UsedPct: 10}, {Time: start.Add(-time.Hour), UsedPct: 40},
		{Time: now.Add(-10 * time.Minute), UsedPct: 1}}}
	m := Build("x", evs, []harness.Limit{lim}, now).Primary("x")
	if m == nil || !near(m.PctPerDollar, 1) {
		t.Fatalf("per dollar %+v, want 1 (the last window's)", m)
	}
	// Once the window has enough of its own, it calibrates on that.
	lim.Points[2].UsedPct = 5
	evs[2].Output = 2_000_000 // $30: 5% over $30
	if m = Build("x", evs, []harness.Limit{lim}, now).Primary("x"); m == nil || !near(m.PctPerDollar, 5.0/30) {
		t.Fatalf("per dollar %+v, want %v", m, 5.0/30)
	}
}
