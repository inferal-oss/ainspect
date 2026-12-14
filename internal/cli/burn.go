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
	"golang.org/x/term"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/usage"
)

func burnCmd() *cobra.Command {
	var (
		asJSON bool
		report bool
		agents []string
		top    int
		since  string
		every  time.Duration
	)
	cmd := &cobra.Command{
		Use:   "burn [chat]",
		Short: "Explain what is using up your usage limits",
		Long: `Explains each agent's burn: how fast it uses up its limit and since when,
where it goes (re-reading context, waiting, large contexts, repeats), and
which chats take it, each with the agents it spawned and its goal.

Given a chat (an ID prefix or words of its title), explains that one.

On a terminal it opens a live browser, refreshed as the transcripts change
(or every minute where they can't be watched; --every sets how often):
a tab per agent, its chats ranked by burn on the left and the story of the
one selected on the right. --report prints the report once instead, as does
--json or output that isn't a terminal.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, err := burnSince(since)
			if err != nil {
				return err
			}
			t := usage.NewTracker(all.Default()).Only(agents...)
			if !asJSON && !report && term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stdin.Fd())) {
				if every != 0 && every < 5*time.Second {
					return fmt.Errorf("--every %v is too often; use 5s or more", every)
				}
				focus := ""
				if len(args) == 1 {
					focus = args[0]
				}
				return runBurnBrowser(cmd.Context(), t, from, focus, every)
			}
			r := t.Refresh(cmd.Context(), time.Now())
			span, note := burnSpan(from, r.At)
			if note != "" {
				fmt.Fprintln(os.Stderr, note)
			}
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
	cmd.Flags().BoolVar(&report, "report", false, "print the report instead of browsing it")
	cmd.Flags().StringSliceVarP(&agents, "agent", "a", nil, "only these agents (claude, codex, …); others are not read")
	cmd.Flags().DurationVar(&every, "every", 0, "refresh the browser on this schedule alone (at least 5s); by default it refreshes as transcripts change")
	cmd.Flags().IntVarP(&top, "top", "n", 8, "chats to list per agent (0 for all)")
	cmd.Flags().StringVar(&since, "since", "24h", "what the breakdown covers: 3h, 5 days, a few weeks, yesterday, monday, 9am, dec 10…")
	return cmd
}

// burnSince reads --since.
func burnSince(s string) (format.Since, error) {
	since, err := format.ParseSince(s, time.Now())
	if err != nil {
		return since, fmt.Errorf("--since: %w", err)
	}
	return since, nil
}

// burnSpan is the span since from, as of now, within the usage kept; note
// says when it was cut short.
func burnSpan(from format.Since, now time.Time) (time.Duration, string) {
	span := now.Sub(from.From(now))
	if span > usage.Keep {
		return usage.Keep, fmt.Sprintf("ainspect keeps %s of usage, so this covers the %s", format.Span(usage.Keep), format.Span(usage.Keep))
	}
	if span < time.Minute {
		return time.Minute, ""
	}
	return span, ""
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
	lipgloss.Println(burnHead(a))
	pad := strings.Repeat(" ", ansi.StringWidth(a.Agent)+2)
	for _, l := range paceLines(a, 56) {
		lipgloss.Println(pad + l)
	}
	if a.Total <= 0 {
		return
	}

	// Where it goes.
	lipgloss.Println()
	lipgloss.Println("  " + burnSection.Render("WHERE IT GOES") + psDim.Render(fmt.Sprintf("  last %s · %s steps · each line a share of all of it", span(a.Span), format.Count(a.Steps))))
	for _, m := range metrics(a) {
		lipgloss.Println("    " + metricLine(m))
	}
	lipgloss.Println("    " + kindsLine(a))

	// The chats, each with the agents it spawned.
	lipgloss.Println()
	lipgloss.Println("  " + burnSection.Render("CHATS") + psDim.Render(", with the agents they spawned"))
	const nameW = 44
	lipgloss.Println("    " + chatHeader(a, nameW))
	for _, f := range shownFamilies(a, top) {
		lipgloss.Println("    " + chatLine(a, f, names, nameW))
		if l := membersLine(a, f); l != "" {
			lipgloss.Println("      " + l)
		}
	}

	if ls := changedLines(a, names, 44); len(ls) > 0 {
		lipgloss.Println()
		lipgloss.Println("  " + burnSection.Render("WHAT CHANGED") + psDim.Render(" "+when(a.Change.At, a.At)))
		for _, l := range ls {
			lipgloss.Println("    " + l.line)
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
	lipgloss.Println(familyTitle(a, f, names))
	lipgloss.Println("  " + familyPace(a, f))
	for _, l := range familyLines(a, f, names, 48) {
		lipgloss.Println("  " + l)
	}
}
