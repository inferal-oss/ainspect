package usage

import (
	"strings"
	"testing"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// TestAnalyze: a steady chat all week, then a second one that starts
// halfway, waits a lot and spawns agents. The pace change is found where
// it started, the newcomer is named as the cause, families count their
// agents, and the hints say what to act on.
func TestAnalyze(t *testing.T) {
	now := time.Date(2026, 12, 13, 18, 30, 0, 0, time.UTC)
	start := now.Truncate(time.Hour).Add(-166 * time.Hour)
	change := start.Add(84 * time.Hour)
	// One Sonnet step with a million output tokens costs $15.
	step := func(session, parent, kind string, at time.Time, ctx int64) harness.UsageEvent {
		return harness.UsageEvent{Session: session, Parent: parent, Time: at, Model: "sonnet", Output: 1_000_000,
			Steps: 1, Kind: kind, Context: ctx, Large: ctx > LargeContext}
	}
	var evs []harness.UsageEvent
	for h := start; h.Before(now); h = h.Add(time.Hour) {
		evs = append(evs, step("steady", "", harness.StepRun, h.Add(time.Minute), 100_000))
		if !h.Before(change) {
			evs = append(evs, step("busy", "", harness.StepWait, h.Add(2*time.Minute), 350_000),
				step("busy", "", harness.StepWait, h.Add(3*time.Minute), 350_000),
				step("busy-"+h.Format("15"), "busy", harness.StepRun, h.Add(4*time.Minute), 50_000))
		}
	}
	weekly := harness.Limit{Name: "weekly", Window: Weekly, ResetsAt: now.Add(48 * time.Hour), Points: []harness.LimitPoint{
		{Time: now.Add(-101 * time.Hour), UsedPct: 90}, {Time: now.Add(-100 * time.Hour), UsedPct: 100}, {Time: now.Add(-99 * time.Hour), UsedPct: 1}, {Time: now, UsedPct: 50}}}
	r := Build("x", evs, []harness.Limit{weekly}, now)
	r.goals["x"] = map[string]harness.Goal{"busy": {Status: "active"}}
	a := r.Analyze("x", 24*time.Hour)

	if a.Unit != "%" || a.Meter == nil {
		t.Fatalf("not calibrated: %+v", a.Meter)
	}
	c := a.Change
	if c == nil || !c.At.Equal(change) || c.After < 3.5*c.Before {
		t.Fatalf("change %+v, want at %v with the pace quadrupled", c, change)
	}
	if len(c.Up) == 0 || c.Up[0].ID != "busy" || len(c.Steady) == 0 || c.Steady[0].ID != "steady" {
		t.Fatalf("up %v steady %v", ids(c.Up), ids(c.Steady))
	}
	busy := family(a, "busy")
	if busy == nil || busy.Members != 24 || busy.NewMembers != 24 || busy.Goal == nil {
		t.Fatalf("busy family %+v", busy)
	}
	if busy.Waiting < 0.66 || busy.Waiting > 0.67 || busy.Large < 0.66 || busy.SubShare < 0.33 || busy.SubShare > 0.34 {
		t.Errorf("busy: waiting %.2f large %.2f spawned %.2f", busy.Waiting, busy.Large, busy.SubShare)
	}
	if busy.Share < 0.74 || busy.Share > 0.76 {
		t.Errorf("busy's share of the pace %.2f, want 0.75", busy.Share)
	}
	var hints []string
	for _, h := range a.Hints {
		hints = append(hints, h.Key+" "+h.Text)
	}
	all := strings.Join(hints, "\n")
	for _, want := range []string{"x:busy %s spends 67% of its burn waiting", "x:busy %s's goal has no token budget", "above 300k"} {
		if !strings.Contains(all, want) {
			t.Errorf("hint %q missing:\n%s", want, all)
		}
	}
	if len(a.Windows) != 2 || !a.Windows[0].Emptied || a.Windows[1].Emptied {
		t.Errorf("windows %+v, want emptied then new", a.Windows)
	}
}

func family(a *Analysis, id string) *Family {
	for _, f := range a.Families {
		if f.ID == id {
			return f
		}
	}
	return nil
}

func ids(fs []*Family) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return out
}
