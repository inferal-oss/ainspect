package main

import (
	"fmt"
	"time"

	"github.com/inferal-oss/ainspect/internal/cli"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/usage"
)

const (
	burnCols = 150
	burnRows = 32
)

// burnFrame renders `ainspect burn` over a synthetic week of Codex use: a
// steady pace until a chat starts spawning agents and waiting on them.
func burnFrame() string {
	time.Local = time.UTC // the same picture wherever it is made
	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	start := now.Add(-6 * 24 * time.Hour)
	change := now.Add(-9 * time.Hour)
	step := func(session, parent, kind string, at time.Time, ctx int64) harness.UsageEvent {
		return harness.UsageEvent{Session: session, Parent: parent, Time: at, Model: "gpt-5-codex",
			Input: 20_000, CacheRead: ctx, Output: 4_000, Steps: 1, Kind: kind, Context: ctx, Large: ctx > usage.LargeContext}
	}
	var evs []harness.UsageEvent
	for t := start; t.Before(now); t = t.Add(10 * time.Minute) {
		h := t.Hour()
		if h >= 9 && h < 19 { // a working day
			evs = append(evs,
				step("0193a", "", []string{harness.StepEdit, harness.StepRun, harness.StepRead}[t.Minute()/10%3], t, 90_000),
				step("0194c", "", harness.StepRun, t.Add(3*time.Minute), 60_000))
		}
		if t.After(now.Add(-30 * time.Hour)) {
			evs = append(evs, step("0195d", "", harness.StepRead, t.Add(5*time.Minute), 140_000))
		}
		if !t.Before(change) {
			// The release chat starts a benchmark per crate and polls them.
			for i := range 3 {
				evs = append(evs, step("0196e", "", harness.StepWait, t.Add(time.Duration(i)*time.Minute), 310_000))
			}
			evs = append(evs, step(fmt.Sprintf("0196e-%d", t.Unix()/1800), "0196e", harness.StepRun, t.Add(4*time.Minute), 40_000),
				step("0196e", "", harness.StepAgents, t.Add(6*time.Minute), 300_000))
		}
		if t.After(now.Add(-3*time.Hour)) && t.Minute() == 0 {
			evs = append(evs, step("0197f", "", harness.StepReply, t, 30_000))
		}
	}
	// The weekly limit, rising with the burn: 17% a day, faster since the
	// change.
	weekly := harness.Limit{Account: "a", Name: "weekly", Window: usage.Weekly, ResetsAt: now.Add(5*24*time.Hour + 6*time.Hour)}
	pct := 2.0
	for t := start; !t.After(now); t = t.Add(time.Hour) {
		weekly.Points = append(weekly.Points, harness.LimitPoint{Time: t, UsedPct: pct})
		switch {
		case !t.Before(change):
			pct += 1.6
		case t.Hour() >= 9 && t.Hour() < 19:
			pct += 0.85
		}
	}
	codex := usage.Build("codex", evs, []harness.Limit{weekly}, now).Analyze("codex", 24*time.Hour)

	var cevs []harness.UsageEvent
	for t := now.Add(-20 * time.Hour); t.Before(now); t = t.Add(15 * time.Minute) {
		cevs = append(cevs, harness.UsageEvent{Session: "c4f2", Time: t, Model: "claude-sonnet-4-5", Input: 3_000, CacheRead: 80_000, Output: 2_000, Steps: 1, Kind: harness.StepEdit, Context: 80_000})
	}
	claude := usage.Build("claude", cevs, nil, now).Analyze("claude", 24*time.Hour)

	names := map[string]harness.Session{
		"codex:0193a": {Title: "Speed up the release build"},
		"codex:0194c": {Title: "Fix the flaky upload test"},
		"codex:0195d": {Title: "Review the migration plan"},
		"codex:0196e": {Title: "Benchmark every crate before the release"},
		"codex:0197f": {Title: "Explain the payments retry logic"},
		"claude:c4f2": {Title: "Add dark mode to the settings page"},
	}
	return cli.RenderBurn([]*usage.Analysis{codex, claude}, names, now, 24*time.Hour, 0, burnCols, burnRows)
}
