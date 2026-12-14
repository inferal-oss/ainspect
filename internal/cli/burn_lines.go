package cli

import (
	"fmt"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/usage"
)

// The burn report and the burn browser draw the same lines; these build
// them, unindented.

// burnHead is an agent's headline: its limit, its pace, when it runs out.
func burnHead(a *usage.Analysis) string {
	head := agentHead(a.Agent) + "  "
	if m := a.Meter; m != nil {
		head += psDim.Render(m.Name+" ") + theme.Grad(m.UsedPct/100).Render(format.Pct(m.UsedPct)) + psDim.Render(" · ")
	}
	head += paceStyle(a, a.Pace).Render(rateOf(a, a.Pace))
	if a.Pace > 0 {
		head += psDim.Render(fmt.Sprintf(" (%s a day)", amount(a, a.Pace*24)))
	}
	if m := a.Meter; m != nil && !m.ResetsAt.IsZero() {
		switch {
		case !m.Full.IsZero():
			head += psDim.Render(" · ") + burnErr.Render("runs out in ~"+format.Until(m.Full, a.At)) +
				psDim.Render(", "+span(m.ResetsAt.Sub(m.Full))+" before it resets "+when(m.ResetsAt, a.At))
		case a.Pace > 0:
			head += psDim.Render(" · ") + burnOK.Render("lasts past its reset") + psDim.Render(" "+when(m.ResetsAt, a.At))
		}
	} else if a.Unit == "$" {
		head += psDim.Render(" at list price · no limit reported")
	}
	return head
}

// paceLines are the pace's change (or its steadiness) with the week as a
// sparkline sparkW wide, then the limit's windows, if any.
func paceLines(a *usage.Analysis, sparkW int) []string {
	var out []string
	if c := a.Change; c != nil {
		arrow := burnErr.Render("▲")
		if c.After < c.Before {
			arrow = burnOK.Render("▼")
		}
		out = append(out, arrow+" "+paceStyle(a, c.After).Render(rateOf(a, c.After))+
			psDim.Render(" since "+when(c.At, a.At)+" · was ")+paceStyle(a, c.Before).Render(rateOf(a, c.Before))+
			"   "+spark(a.Hourly, sparkW)+psDim.Render("  7 days"))
	} else {
		out = append(out, psDim.Render("steady this week   ")+spark(a.Hourly, sparkW)+psDim.Render("  7 days"))
	}
	if len(a.Windows) > 0 {
		var parts []string
		for _, w := range a.Windows {
			if w.Emptied {
				parts = append(parts, burnErr.Render("emptied")+psDim.Render(" "+when(w.At, a.At)))
			} else {
				parts = append(parts, psDim.Render("new window "+when(w.At, a.At)))
			}
		}
		out = append(out, strings.Join(parts, psDim.Render(" · ")))
	}
	return out
}

// metric is one line of where the burn goes: its share of all of it, and,
// where chats can be told apart, each chat's share of the metric.
type metric struct {
	key, label, note string
	share            float64
	of               func(*usage.Family) float64 // the share of a chat's burn; nil if not known per chat
}

func metrics(a *usage.Analysis) []metric {
	all := []metric{
		{"cache", "re-reading context", fmt.Sprintf("every step re-sends it: %s typical, so a step costs ~%s", tokensOf(a.Context), perStep(a)), a.CacheRead, nil},
		{"large", "above " + tokensOf(usage.LargeContext) + " context", "a step there costs several times one at 100k", a.Large,
			func(f *usage.Family) float64 { return f.Large }},
		{"wait", "waiting", "steps that only waited: sleep, polling a process or an agent", a.Kinds[harness.StepWait],
			func(f *usage.Family) float64 { return f.Waiting }},
		{"read", "only reading", "steps that only looked: cat, grep, sed -n, Read", a.Kinds[harness.StepRead],
			func(f *usage.Family) float64 { return f.Kinds[harness.StepRead] }},
		{"repeats", "repeats", "steps redoing a call made shortly before", a.Repeats,
			func(f *usage.Family) float64 { return f.Repeats }},
	}
	var out []metric
	for _, m := range all {
		if m.share >= 0.005 {
			out = append(out, m)
		}
	}
	return out
}

func metricLine(m metric) string {
	return psText.Render(fmt.Sprintf("%-20s", m.label)) + shareStyle(m.share).Render(fmt.Sprintf("%4.0f%%", 100*m.share)) +
		"  " + bar(m.share, 20) + "  " + psDim.Render(m.note)
}

// stepKinds are what steps did, in the order shown.
var stepKinds = []struct{ key, label string }{{harness.StepRun, "running"}, {harness.StepEdit, "editing"},
	{harness.StepRead, "reading"}, {harness.StepWait, "waiting"}, {harness.StepAgents, "agents"}, {harness.StepReply, "replying"}, {"other", "other"}}

func kindsLine(a *usage.Analysis) string {
	var kinds []string
	for _, k := range stepKinds {
		if f := a.Kinds[k.key]; f >= 0.005 {
			kinds = append(kinds, psText.Render(k.label)+" "+shareStyle(f).Render(fmt.Sprintf("%.0f%%", 100*f)))
		}
	}
	return psDim.Render(fmt.Sprintf("%-20s", "steps that were")) + strings.Join(kinds, psDim.Render(" · "))
}

var (
	chatCols   = []string{"PACE", "SHARE", "USED", "STEPS/H", "CONTEXT", "WAITING", "GOAL"}
	chatWidths = []int{9, 6, 7, 8, 8, 8, 0}
)

// chatHeader is the chats' column header after a name column nameW wide.
func chatHeader(a *usage.Analysis, nameW int) string {
	hdr := fmt.Sprintf("%-*s", nameW, "")
	for i, c := range chatCols {
		if i == 2 && a.Unit == "$" {
			c = "SPENT"
		}
		if chatWidths[i] > 0 {
			hdr += rpad(c, chatWidths[i])
		} else {
			hdr += "  " + c
		}
	}
	return psHeader.Render(hdr)
}

func chatLine(a *usage.Analysis, f *usage.Family, names map[string]harness.Session, nameW int) string {
	name := truncate(familyName(f, names), nameW-2)
	line := psText.Render(name) + strings.Repeat(" ", max(nameW-lipgloss.Width(name), 1))
	line += paceStyle(a, f.Pace).Render(rpad(rateOf(a, f.Pace), chatWidths[0]))
	line += shareStyle(f.Share).Render(rpad(fmt.Sprintf("%.0f%%", 100*f.Share), chatWidths[1]))
	line += psText.Render(rpad(amount(a, f.Used), chatWidths[2]))
	line += psText.Render(rpad(fmt.Sprintf("%.0f", f.StepsPerHour), chatWidths[3]))
	line += theme.Grad(float64(f.Context) / float64(2*usage.LargeContext)).Render(rpad(tokensOf(f.Context), chatWidths[4]))
	line += shareStyle(f.Waiting).Render(rpad(fmt.Sprintf("%.0f%%", 100*f.Waiting), chatWidths[5]))
	return line + "  " + goalText(f.Goal, a.At)
}

// membersLine sums up the agents a chat spawned; empty without any.
func membersLine(a *usage.Analysis, f *usage.Family) string {
	if f.Members == 0 {
		return ""
	}
	sub := fmt.Sprintf("↳ %d agents", f.Members)
	if c := a.Change; c != nil && f.NewMembers > 0 {
		sub += fmt.Sprintf(" · %d since %s", f.NewMembers, when(c.At, a.At))
	}
	if f.ActiveMembers > 0 {
		sub += fmt.Sprintf(" · %d active in the last hour", f.ActiveMembers)
	}
	return psDim.Render(sub + fmt.Sprintf(" · %.0f%% of its burn", 100*f.SubShare))
}

// keyedLine is a line about one chat.
type keyedLine struct {
	key, line string
}

// changedLines are the chats that grew when the pace changed, then those
// that made it up before.
func changedLines(a *usage.Analysis, names map[string]harness.Session, nameW int) []keyedLine {
	c := a.Change
	if c == nil {
		return nil
	}
	var out []keyedLine
	for _, f := range c.Up {
		note := ""
		if f.NewMembers > 0 {
			note = fmt.Sprintf(" · %d agents spawned since", f.NewMembers)
		}
		before := rateOf(a, f.Before)
		if f.Before <= 0 {
			before = "nothing"
		}
		out = append(out, keyedLine{f.Key, burnErr.Render("+ ") + psText.Render(truncate(familyName(f, names), nameW)) +
			psDim.Render(" "+before+" → ") + paceStyle(a, f.After).Render(rateOf(a, f.After)) + psDim.Render(note)})
	}
	for _, f := range c.Steady {
		if f.After-f.Before >= 0.1*math.Abs(c.After-c.Before) {
			continue // listed as growing
		}
		out = append(out, keyedLine{f.Key, psDim.Render("= ") + psText.Render(truncate(familyName(f, names), nameW)) +
			psDim.Render(" "+rateOf(a, f.Before)+" before, "+rateOf(a, f.After)+" after")})
	}
	return out
}

// familyTitle is a chat's name, agent and goal, and familyPace its pace,
// share and use.
func familyTitle(a *usage.Analysis, f *usage.Family, names map[string]harness.Session) string {
	return lipgloss.NewStyle().Bold(true).Foreground(theme.Title).Render(familyName(f, names)) +
		"   " + agentHead(a.Agent) + psDim.Render(" · ") + goalText(f.Goal, a.At)
}

func familyPace(a *usage.Analysis, f *usage.Family) string {
	line := paceStyle(a, f.Pace).Render(rateOf(a, f.Pace)) + psDim.Render(" now · ") +
		shareStyle(f.Share).Render(fmt.Sprintf("%.0f%%", 100*f.Share)) + psDim.Render(" of "+a.Agent+"'s pace · ")
	if m := a.Meter; m != nil {
		return line + psText.Render(amount(a, f.Used)) + psDim.Render(" of the "+m.Name+" limit since "+when(m.ResetsAt.Add(-m.Window), a.At))
	}
	return line + psText.Render(amount(a, f.Used)) + psDim.Render(" in the last "+span(a.Span))
}

// familyLines detail a chat: its pace over the span, its steps and what
// they did, its large contexts, repeats and spawned agents, and the hints
// about it.
func familyLines(a *usage.Analysis, f *usage.Family, names map[string]harness.Session, sparkW int) []string {
	label := func(s string) string { return psDim.Render(fmt.Sprintf("%-10s", s)) }
	share := func(v float64, note string) string {
		return shareStyle(v).Render(fmt.Sprintf("%4.0f%%", 100*v)) + "  " + bar(v, 24) + note
	}
	out := []string{label("pace") + spark(f.Hourly, sparkW) + psDim.Render("  last "+span(a.Span))}
	ctx := fmt.Sprintf("%.0f steps/h · context %s, peaks %s", f.StepsPerHour, tokensOf(f.Context), tokensOf(f.Peak))
	if f.Compactions > 0 {
		ctx += fmt.Sprintf(", compacted %d times", f.Compactions)
	}
	out = append(out, label("steps")+psText.Render(ctx))
	for _, k := range stepKinds {
		if v := f.Kinds[k.key]; v >= 0.005 {
			note := ""
			if k.key == harness.StepWait && f.WaitEvery > 0 {
				note = psDim.Render("  every ~" + f.WaitEvery.Round(time.Second).String() + " while active")
			}
			out = append(out, label(k.label)+share(v, note))
		}
	}
	if f.Large >= 0.005 {
		out = append(out, label("large")+share(f.Large, psDim.Render("  in steps above "+tokensOf(usage.LargeContext)+" of context")))
	}
	if f.Repeats >= 0.005 {
		out = append(out, label("repeats")+share(f.Repeats, psDim.Render("  redoing a recent call")))
	}
	if f.Members > 0 {
		out = append(out, label("spawned")+psText.Render(fmt.Sprintf("%d agents", f.Members))+
			psDim.Render(fmt.Sprintf(" · %d active in the last hour · %.0f%% of the burn", f.ActiveMembers, 100*f.SubShare)))
	}
	for _, h := range a.Hints {
		if h.Key == f.Key {
			out = append(out, burnWarn.Render("› ")+hintText(a, h, names))
		}
	}
	return out
}

// shownFamilies are the chats with burn in the span or now, at most top
// (0 for all).
func shownFamilies(a *usage.Analysis, top int) []*usage.Family {
	var out []*usage.Family
	for _, f := range a.Families {
		if f.Total <= 0 && f.Pace <= 0 {
			continue
		}
		if top > 0 && len(out) == top {
			break
		}
		out = append(out, f)
	}
	return out
}
