package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness"
	"github.com/inferal-oss/ainspect/internal/harness/all"
	"github.com/inferal-oss/ainspect/internal/theme"
	"github.com/inferal-oss/ainspect/internal/usage"
)

func usageCmd() *cobra.Command {
	var (
		asJSON bool
		agents []string
		top    int
	)
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Show usage limits and which chats are using them up",
		Long: `Shows each agent's usage limits (how much is used, how fast it goes, when it
runs out) and the chats that took the most of them this window, closed ones
included.

Each agent reports what it can: Codex its limits in its own logs, Claude
through the endpoint behind Claude Code's /usage (with Claude Code's
sign-in), plugins through their protocol. Without limits, chats are ranked
by their usage at list prices.

The first run reads the past week of transcripts, which can take a while;
later runs read only what was added.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t := usage.NewTracker(all.Default()).Only(agents...)
			r := t.Refresh(cmd.Context(), time.Now())
			ranked := map[string][]*usage.Session{}
			var all []*usage.Session
			for _, a := range r.Agents() {
				ss := r.Top(a)
				if top > 0 && len(ss) > top {
					ss = ss[:top]
				}
				ranked[a] = ss
				all = append(all, ss...)
			}
			names := t.Describe(cmd.Context(), all)
			if asJSON {
				return usageJSON(r, all, names)
			}
			for i, a := range r.Agents() {
				if i > 0 {
					lipgloss.Println()
				}
				printAgentUsage(r, a, ranked[a], names)
			}
			if len(r.Agents()) == 0 {
				lipgloss.Println(psDim.Render("no agent reports usage on this machine"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	cmd.Flags().StringSliceVarP(&agents, "agent", "a", nil, "only these agents (claude, codex, …); others are not read")
	cmd.Flags().IntVarP(&top, "top", "n", 10, "chats to list per agent (0 for all)")
	return cmd
}

func usageJSON(r *usage.Report, ss []*usage.Session, names map[string]harness.Session) error {
	type session struct {
		*usage.Session
		Title string `json:"title,omitempty"`
		CWD   string `json:"cwd,omitempty"`
	}
	out := struct {
		At       time.Time         `json:"at"`
		Meters   []usage.Meter     `json:"meters"`
		Sessions []session         `json:"sessions"`
		Errors   map[string]string `json:"errors,omitempty"`
	}{At: r.At, Meters: r.Meters, Errors: r.Errors}
	for _, s := range ss {
		d := names[s.Key]
		out.Sessions = append(out.Sessions, session{Session: s, Title: d.Title, CWD: d.CWD})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// printAgentUsage prints an agent's limits and the chats that took most.
func printAgentUsage(r *usage.Report, agent string, ranked []*usage.Session, names map[string]harness.Session) {
	lipgloss.Println(agentHead(agent))
	var b bytes.Buffer
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	n := 0
	for _, m := range r.Meters {
		if m.Agent != agent {
			continue
		}
		if n == 0 {
			fmt.Fprintln(w, "  LIMIT\tUSED\tPACE\tRUNS OUT\tRESETS")
		}
		n++
		used := format.Pct(m.UsedPct)
		if m.Estimated {
			used = "~" + used
		}
		pace, out := "-", "-"
		if m.Split() {
			pace = rate(m.Rate)
			if !m.Full.IsZero() {
				out = "in " + format.Until(m.Full, r.At)
			}
		}
		resets := "-"
		if !m.ResetsAt.IsZero() {
			resets = m.ResetsAt.Local().Format("Mon 15:04")
		}
		name := m.Name
		if m.Primary {
			name += " *"
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\n", name, used, pace, out, resets)
	}
	w.Flush()
	printTab(b.String())
	if e := r.Errors[agent]; e != "" {
		lipgloss.Println(psDim.Render("  limits " + e))
	}
	if len(ranked) == 0 {
		lipgloss.Println(psDim.Render("  no usage this week"))
		return
	}
	primary := r.Primary(agent)
	if n > 0 && primary != nil {
		lipgloss.Println(psDim.Render("  * chats below are measured against it"))
	}

	b.Reset()
	w = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	if primary != nil {
		fmt.Fprintln(w, "  CHAT\tUSED\tLAST HOUR\tLAST 10M\tACTIVE\tCWD")
	} else {
		fmt.Fprintln(w, "  CHAT\tAT LIST PRICE\tSHARE OF LAST HOUR\t\tACTIVE\tCWD")
	}
	for _, s := range ranked {
		d := names[s.Key]
		title := d.Title
		if title == "" {
			title = shortID(s.ID)
		}
		var used, hour, now string
		if p := s.Primary; p != nil {
			used, hour, now = format.Pct(p.Used), rate(p.Rate), rate(p.Now)
		} else if primary != nil {
			used, hour, now = "-", "-", "-"
		} else {
			// Nothing to measure against: list price is the yardstick.
			used, hour = fmt.Sprintf("$%.2f", s.Cost), "-"
			if s.Share > 0 {
				hour = format.Pct(100 * s.Share)
			}
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%s\n", truncate(title, 48), used, hour, now,
			format.Ago(s.Last, r.At), format.Path(d.CWD))
	}
	w.Flush()
	printTab(b.String())
}

func agentHead(agent string) string {
	return lipgloss.NewStyle().Bold(true).Foreground(theme.AgentColor(agent)).Render(agent)
}

// printTab prints tabwriter output with its first line as a header.
func printTab(s string) {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return
	}
	for i, l := range strings.Split(s, "\n") {
		if i == 0 {
			l = psHeader.Render(l)
		}
		lipgloss.Println(l)
	}
}

// rate renders percent per hour, "-" for none.
func rate(p float64) string {
	if p <= 0 {
		return "-"
	}
	return format.Pct(p) + "/h"
}
