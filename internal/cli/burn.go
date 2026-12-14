package cli

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/usage"
)

func burnCmd() *cobra.Command {
	var (
		asJSON bool
		agents []string
		top    int
		hours  int
	)
	cmd := &cobra.Command{
		Use:   "burn [chat]",
		Short: "Explain what is using up your usage limits",
		Long: `Explains each agent's burn: how fast it uses up its limit and since when,
where it goes (re-reading context, waiting, large contexts, repeats), and
which chats take it, each with the agents it spawned and its goal.

Given a chat (an ID prefix or words of its title), explains that one.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if hours < 1 {
				return fmt.Errorf("--hours must be at least 1, not %d", hours)
			}
			t := usage.NewTracker(all.Default()).Only(agents...)
			r := t.Refresh(cmd.Context(), time.Now())
			span := time.Duration(hours) * time.Hour
			var as []*usage.Analysis
			for _, agent := range r.Agents() {
				as = append(as, r.Analyze(agent, span))
			}
			names := t.Describe(cmd.Context(), named(as, top, len(args) == 1))
			if len(args) == 1 {
				a, f, err := findFamily(as, names, args[0])
				if err != nil {
					return err
				}
				if asJSON {
					return writeJSON(f)
				}
				printFamily(a, f, names)
				return nil
			}
			if asJSON {
				return writeJSON(as)
			}
			for i, a := range as {
				if i > 0 {
					lipgloss.Println()
				}
				printBurn(a, names, top)
			}
			if len(as) == 0 {
				lipgloss.Println(psDim.Render("no agent reports usage on this machine"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	cmd.Flags().StringSliceVarP(&agents, "agent", "a", nil, "only these agents (claude, codex, …); others are not read")
	cmd.Flags().IntVarP(&top, "top", "n", 8, "chats to list per agent (0 for all)")
	cmd.Flags().IntVar(&hours, "hours", 24, "hours the breakdown covers")
	return cmd
}

// named lists the chats whose titles are shown: those listed, changed or
// hinted at, or all of them when looking one up. Titles can be slow to
// read (Claude's come from whole transcripts).
func named(as []*usage.Analysis, top int, all bool) []*usage.Session {
	var out []*usage.Session
	add := func(f *usage.Family) { out = append(out, &usage.Session{Key: f.Key, Agent: f.Agent, ID: f.ID}) }
	for _, a := range as {
		shown := 0
		for _, f := range a.Families {
			if all || ((f.Total > 0 || f.Pace > 0) && (top <= 0 || shown < top)) {
				add(f)
				shown++
			}
		}
		if c := a.Change; c != nil && !all {
			for _, f := range append(slices.Clone(c.Up), c.Steady...) {
				add(f)
			}
		}
	}
	return out
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

var (
	burnSection = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
	burnWarn    = lipgloss.NewStyle().Foreground(theme.Warn)
	burnOK      = lipgloss.NewStyle().Foreground(theme.OK)
	burnErr     = lipgloss.NewStyle().Foreground(theme.Err).Bold(true)
)

// amount renders a value in the analysis's unit; rate adds "/h".
func amount(a *usage.Analysis, v float64) string {
	if a.Unit == "%" {
		return format.Pct(v)
	}
	if v >= 100 {
		return fmt.Sprintf("$%.0f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func rateOf(a *usage.Analysis, v float64) string {
	if v <= 0 {
		return "-"
	}
	return amount(a, v) + "/h"
}

// paceStyle colours a pace by how soon it would use up a limit: a day's
// worth of limit per hour or more is red.
func paceStyle(a *usage.Analysis, v float64) lipgloss.Style {
	if a.Unit != "%" {
		return psText
	}
	return theme.Grad(v / 4) // 4%/h empties a limit in a day
}

// shareStyle colours a share of the burn.
func shareStyle(f float64) lipgloss.Style { return theme.Grad(f * 1.6) }

// spark draws values as a sparkline w cells wide, averaging runs of them,
// each cell coloured by its height.
func spark(vals []float64, w int) string {
	if len(vals) == 0 || w <= 0 {
		return ""
	}
	cells := make([]float64, min(w, len(vals)))
	per := float64(len(vals)) / float64(len(cells))
	peak := 0.0
	for i := range cells {
		lo, hi := int(float64(i)*per), max(int(float64(i+1)*per), int(float64(i)*per)+1)
		var s float64
		for _, v := range vals[lo:min(hi, len(vals))] {
			s += v
		}
		cells[i] = s / float64(hi-lo)
		peak = max(peak, cells[i])
	}
	const bars = "▁▂▃▄▅▆▇█"
	var b strings.Builder
	for _, v := range cells {
		f := 0.0
		if peak > 0 {
			f = v / peak
		}
		if v <= 0 {
			b.WriteString(psDim.Render("·"))
			continue
		}
		i := int(math.Round(f * 7))
		b.WriteString(theme.Grad(f).Render(string([]rune(bars)[i])))
	}
	return b.String()
}

// bar draws a share as a bar w cells wide.
func bar(f float64, w int) string {
	n := int(math.Round(theme.Clamp01(f) * float64(w)))
	return shareStyle(f).Render(strings.Repeat("█", n)) + psDim.Render(strings.Repeat("·", w-n))
}

// when renders a time briefly, in local time: "17:52" today, else
// "Tue 08 07:00".
func when(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if y, m, d := t.Date(); func() bool { y2, m2, d2 := now.Date(); return y == y2 && m == m2 && d == d2 }() {
		return t.Format("15:04")
	}
	return t.Format("Mon 02 15:04")
}

// perStep renders a step's cost with the precision a small amount needs.
func perStep(a *usage.Analysis) string {
	if a.Unit == "%" && a.PerStep < 0.01 {
		return fmt.Sprintf("%.4f%%", a.PerStep)
	}
	return amount(a, a.PerStep)
}

func span(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%.0f days", d.Hours()/24)
	case d >= 2*time.Hour:
		return fmt.Sprintf("%.0fh", d.Hours())
	}
	return fmt.Sprintf("%.0fm", d.Minutes())
}

func familyName(f *usage.Family, names map[string]harness.Session) string {
	if d, ok := names[f.Key]; ok && d.Title != "" {
		return d.Title
	}
	return shortID(f.ID)
}

func printBurn(a *usage.Analysis, names map[string]harness.Session, top int) {
	// The headline: the limit, its pace, when it runs out.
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
	lipgloss.Println(head)

	pad := strings.Repeat(" ", ansi.StringWidth(a.Agent)+2)
	if c := a.Change; c != nil {
		arrow := burnErr.Render("▲")
		if c.After < c.Before {
			arrow = burnOK.Render("▼")
		}
		lipgloss.Println(pad + arrow + " " + paceStyle(a, c.After).Render(rateOf(a, c.After)) +
			psDim.Render(" since "+when(c.At, a.At)+" · was ") + paceStyle(a, c.Before).Render(rateOf(a, c.Before)) +
			"   " + spark(a.Hourly, 56) + psDim.Render("  7 days"))
	} else {
		lipgloss.Println(pad + psDim.Render("steady this week   ") + spark(a.Hourly, 56) + psDim.Render("  7 days"))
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
		lipgloss.Println(pad + strings.Join(parts, psDim.Render(" · ")))
	}
	if a.Total <= 0 {
		return
	}

	// Where it goes.
	lipgloss.Println()
	lipgloss.Println("  " + burnSection.Render("WHERE IT GOES") + psDim.Render(fmt.Sprintf("  last %s · %s steps · each line a share of all of it", span(a.Span), format.Count(a.Steps))))
	row := func(label string, f float64, note string) {
		if f < 0.005 {
			return
		}
		lipgloss.Println("    " + psText.Render(fmt.Sprintf("%-20s", label)) + shareStyle(f).Render(fmt.Sprintf("%4.0f%%", 100*f)) +
			"  " + bar(f, 20) + "  " + psDim.Render(note))
	}
	row("re-reading context", a.CacheRead, fmt.Sprintf("every step re-sends it: %s typical, so a step costs ~%s", tokensOf(a.Context), perStep(a)))
	row("above "+tokensOf(usage.LargeContext)+" context", a.Large, "a step there costs several times one at 100k")
	row("waiting", a.Kinds[harness.StepWait], "steps that only waited: sleep, polling a process or an agent")
	row("only reading", a.Kinds[harness.StepRead], "steps that only looked: cat, grep, sed -n, Read")
	row("repeats", a.Repeats, "steps redoing a call made shortly before")
	var kinds []string
	for _, k := range []struct{ key, label string }{{harness.StepRun, "running"}, {harness.StepEdit, "editing"},
		{harness.StepRead, "reading"}, {harness.StepWait, "waiting"}, {harness.StepAgents, "agents"}, {harness.StepReply, "replying"}, {"other", "other"}} {
		if f := a.Kinds[k.key]; f >= 0.005 {
			kinds = append(kinds, psText.Render(k.label)+" "+shareStyle(f).Render(fmt.Sprintf("%.0f%%", 100*f)))
		}
	}
	lipgloss.Println("    " + psDim.Render(fmt.Sprintf("%-20s", "steps that were")) + strings.Join(kinds, psDim.Render(" · ")))

	// The chats, each with the agents it spawned.
	lipgloss.Println()
	lipgloss.Println("  " + burnSection.Render("CHATS") + psDim.Render(", with the agents they spawned"))
	cols := []string{"PACE", "SHARE", "USED", "STEPS/H", "CONTEXT", "WAITING", "GOAL"}
	if a.Unit == "$" {
		cols[2] = "SPENT"
	}
	widths := []int{9, 6, 7, 8, 8, 8, 0}
	nameW := 44
	hdr := "    " + fmt.Sprintf("%-*s", nameW, "")
	for i, c := range cols {
		if widths[i] > 0 {
			hdr += rpad(c, widths[i])
		} else {
			hdr += "  " + c
		}
	}
	lipgloss.Println(psHeader.Render(hdr))
	shown := 0
	for _, f := range a.Families {
		if f.Total <= 0 && f.Pace <= 0 {
			continue
		}
		if top > 0 && shown == top {
			break
		}
		shown++
		name := truncate(familyName(f, names), nameW-2)
		line := "    " + psText.Render(name) + strings.Repeat(" ", max(nameW-ansi.StringWidth(name), 1))
		line += paceStyle(a, f.Pace).Render(rpad(rateOf(a, f.Pace), widths[0]))
		line += shareStyle(f.Share).Render(rpad(fmt.Sprintf("%.0f%%", 100*f.Share), widths[1]))
		line += psText.Render(rpad(amount(a, f.Used), widths[2]))
		line += psText.Render(rpad(fmt.Sprintf("%.0f", f.StepsPerHour), widths[3]))
		line += theme.Grad(float64(f.Context) / float64(2*usage.LargeContext)).Render(rpad(tokensOf(f.Context), widths[4]))
		line += shareStyle(f.Waiting).Render(rpad(fmt.Sprintf("%.0f%%", 100*f.Waiting), widths[5]))
		line += "  " + goalText(f.Goal, a.At)
		lipgloss.Println(line)
		if f.Members > 0 {
			sub := fmt.Sprintf("↳ %d agents", f.Members)
			if c := a.Change; c != nil && f.NewMembers > 0 {
				sub += fmt.Sprintf(" · %d since %s", f.NewMembers, when(c.At, a.At))
			}
			if f.ActiveMembers > 0 {
				sub += fmt.Sprintf(" · %d active in the last hour", f.ActiveMembers)
			}
			sub += fmt.Sprintf(" · %.0f%% of its burn", 100*f.SubShare)
			lipgloss.Println("      " + psDim.Render(sub))
		}
	}

	if c := a.Change; c != nil && (len(c.Up) > 0 || len(c.Steady) > 0) {
		lipgloss.Println()
		lipgloss.Println("  " + burnSection.Render("WHAT CHANGED") + psDim.Render(" "+when(c.At, a.At)))
		for _, f := range c.Up {
			note := ""
			if f.NewMembers > 0 {
				note = fmt.Sprintf(" · %d agents spawned since", f.NewMembers)
			}
			before := rateOf(a, f.Before)
			if f.Before <= 0 {
				before = "nothing"
			}
			lipgloss.Println("    " + burnErr.Render("+ ") + psText.Render(truncate(familyName(f, names), 44)) +
				psDim.Render(" "+before+" → ") + paceStyle(a, f.After).Render(rateOf(a, f.After)) + psDim.Render(note))
		}
		for _, f := range c.Steady {
			if f.After-f.Before >= 0.1*math.Abs(c.After-c.Before) {
				continue // listed as growing
			}
			lipgloss.Println("    " + psDim.Render("= ") + psText.Render(truncate(familyName(f, names), 44)) +
				psDim.Render(" "+rateOf(a, f.Before)+" before, "+rateOf(a, f.After)+" after"))
		}
	}

	if len(a.Hints) > 0 {
		lipgloss.Println()
		lipgloss.Println("  " + burnSection.Render("HINTS"))
		for _, h := range a.Hints {
			lipgloss.Println("    " + burnWarn.Render("› ") + hintText(a, h, names))
		}
	}
}

func hintText(a *usage.Analysis, h usage.Hint, names map[string]harness.Session) string {
	if h.Key == "" {
		return psText.Render(h.Text)
	}
	name := shortID(h.Key)
	for _, f := range a.Families {
		if f.Key == h.Key {
			name = familyName(f, names)
		}
	}
	parts := strings.SplitN(h.Text, "%s", 2)
	if len(parts) < 2 {
		return psText.Render(h.Text)
	}
	return psText.Render(parts[0]) + lipgloss.NewStyle().Bold(true).Foreground(theme.Title).Render(truncate(name, 48)) + psText.Render(parts[1])
}

func goalText(g *harness.Goal, now time.Time) string {
	if g == nil {
		return psDim.Render("-")
	}
	status := g.Status
	st := psDim
	switch g.Status {
	case "active":
		st = burnWarn
	case "paused", "complete":
		status += " " + when(g.UpdatedAt, now)
	}
	out := st.Render(status)
	if g.Budget == 0 {
		out += psDim.Render(" · ") + burnWarn.Render("no budget")
	} else {
		out += psDim.Render(fmt.Sprintf(" · %.0f%% of %s budget", 100*float64(g.Used)/float64(g.Budget), tokensOf(g.Budget)))
	}
	if g.Running > 0 {
		out += psDim.Render(fmt.Sprintf(" · %.0fh run", g.Running.Hours()))
	}
	return out
}

// tokensOf renders a token count briefly: "260k", "1.2M".
func tokensOf(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.0fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// findFamily finds the chat a query names: an ID prefix, or words of
// its title.
func findFamily(as []*usage.Analysis, names map[string]harness.Session, q string) (*usage.Analysis, *usage.Family, error) {
	q = strings.ToLower(q)
	type hit struct {
		a *usage.Analysis
		f *usage.Family
	}
	// An exact ID wins; otherwise the query must name one chat, by ID
	// prefix or words of its title.
	var hits []hit
	for _, a := range as {
		for _, f := range a.Families {
			if strings.ToLower(f.ID) == q {
				return a, f, nil
			}
			title := strings.ToLower(familyName(f, names))
			if strings.HasPrefix(strings.ToLower(f.ID), q) || strings.Contains(title, q) {
				hits = append(hits, hit{a, f})
			}
		}
	}
	switch {
	case len(hits) == 0:
		return nil, nil, fmt.Errorf("no chat with usage matches %q", q)
	case len(hits) > 1:
		var opts []string
		for _, h := range hits[:min(len(hits), 5)] {
			opts = append(opts, shortID(h.f.ID)+" "+familyName(h.f, names))
		}
		return nil, nil, fmt.Errorf("%q matches %d chats: %s", q, len(hits), strings.Join(opts, "; "))
	}
	return hits[0].a, hits[0].f, nil
}

func printFamily(a *usage.Analysis, f *usage.Family, names map[string]harness.Session) {
	lipgloss.Println(lipgloss.NewStyle().Bold(true).Foreground(theme.Title).Render(familyName(f, names)) +
		"   " + agentHead(a.Agent) + psDim.Render(" · ") + goalText(f.Goal, a.At))
	line := "  " + paceStyle(a, f.Pace).Render(rateOf(a, f.Pace)) + psDim.Render(" now · ") +
		shareStyle(f.Share).Render(fmt.Sprintf("%.0f%%", 100*f.Share)) + psDim.Render(" of "+a.Agent+"'s pace · ")
	if m := a.Meter; m != nil {
		line += psText.Render(amount(a, f.Used)) + psDim.Render(" of the "+m.Name+" limit since "+when(m.ResetsAt.Add(-m.Window), a.At))
	} else {
		line += psText.Render(amount(a, f.Used)) + psDim.Render(" in the last "+span(a.Span))
	}
	lipgloss.Println(line)
	lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", "pace")) + spark(f.Hourly, 48) + psDim.Render("  last "+span(a.Span)))
	ctx := fmt.Sprintf("%.0f steps/h · context %s, peaks %s", f.StepsPerHour, tokensOf(f.Context), tokensOf(f.Peak))
	if f.Compactions > 0 {
		ctx += fmt.Sprintf(", compacted %d times", f.Compactions)
	}
	lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", "steps")) + psText.Render(ctx))
	for _, k := range []struct{ key, label string }{{harness.StepRun, "running"}, {harness.StepEdit, "editing"},
		{harness.StepRead, "reading"}, {harness.StepWait, "waiting"}, {harness.StepAgents, "agents"}, {harness.StepReply, "replying"}, {"other", "other"}} {
		if v := f.Kinds[k.key]; v >= 0.005 {
			note := ""
			if k.key == harness.StepWait && f.WaitEvery > 0 {
				note = psDim.Render("  every ~" + f.WaitEvery.Round(time.Second).String() + " while active")
			}
			lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", k.label)) + shareStyle(v).Render(fmt.Sprintf("%4.0f%%", 100*v)) + "  " + bar(v, 24) + note)
		}
	}
	if f.Large >= 0.005 {
		lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", "large")) + shareStyle(f.Large).Render(fmt.Sprintf("%4.0f%%", 100*f.Large)) +
			"  " + bar(f.Large, 24) + psDim.Render("  in steps above "+tokensOf(usage.LargeContext)+" of context"))
	}
	if f.Repeats >= 0.005 {
		lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", "repeats")) + shareStyle(f.Repeats).Render(fmt.Sprintf("%4.0f%%", 100*f.Repeats)) +
			"  " + bar(f.Repeats, 24) + psDim.Render("  redoing a recent call"))
	}
	if f.Members > 0 {
		lipgloss.Println("  " + psDim.Render(fmt.Sprintf("%-10s", "spawned")) + psText.Render(fmt.Sprintf("%d agents", f.Members)) +
			psDim.Render(fmt.Sprintf(" · %d active in the last hour · %.0f%% of the burn", f.ActiveMembers, 100*f.SubShare)))
	}
	for _, h := range a.Hints {
		if h.Key == f.Key {
			lipgloss.Println("  " + burnWarn.Render("› ") + hintText(a, h, names))
		}
	}
}
