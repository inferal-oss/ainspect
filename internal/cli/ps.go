package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
	"github.com/inferal-oss/ainspect/internal/theme"
)

func psCmd() *cobra.Command {
	var (
		interval time.Duration
		asJSON   bool
		groups   bool
		sortBy   string
		all      bool
	)
	cmd := &cobra.Command{
		Use:   "ps",
		Short: "Print one snapshot of agent chats and their resource use",
		Long: `Samples twice, --interval apart, and prints per-chat CPU, memory, disk and
network rates. Suitable for scripts (--json) and quick checks.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			snap, err := sampleOnce(cmd.Context(), interval)
			if err != nil {
				return err
			}
			hidden := 0
			if !all {
				n := len(snap.Groups)
				snap.Groups = onlyChats(snap.Groups)
				hidden = n - len(snap.Groups)
			}
			if err := monitor.Sort(snap.Groups, sortBy); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(snap)
			}
			printTable(snap, !groups, hidden)
			return nil
		},
	}
	cmd.Flags().DurationVarP(&interval, "interval", "i", time.Second, "sampling interval")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	cmd.Flags().BoolVarP(&groups, "groups", "g", false, "one line per chat, without process trees")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include shared hosts (codex app-server) and desktop apps")
	cmd.Flags().StringVarP(&sortBy, "sort", "s", "cpu", "sort by: cpu, mem, disk, net, procs, recent, state, limit, context")
	return cmd
}

func sampleOnce(ctx context.Context, interval time.Duration) (*monitor.Snapshot, error) {
	s := monitor.NewSampler()
	if _, err := s.Sample(ctx); err != nil {
		return nil, err
	}
	select {
	case <-time.After(interval):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.Sample(ctx)
}

func onlyChats(gs []*monitor.Group) []*monitor.Group {
	out := gs[:0]
	for _, g := range gs {
		if g.Kind == monitor.KindChat {
			out = append(out, g)
		}
	}
	return out
}

var (
	psBold   = lipgloss.NewStyle().Bold(true)
	psDim    = lipgloss.NewStyle().Foreground(theme.Dim)
	psText   = lipgloss.NewStyle().Foreground(theme.Text)
	psHeader = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
)

// Process table columns, shared by every group so they line up.
const (
	wPID  = 7
	wCPU  = 7
	wMem  = 7
	wThr  = 5
	wRate = 15
)

func printTable(snap *monitor.Snapshot, tree bool, hidden int) {
	width := 0 // unlimited when not writing to a terminal
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		width = w
	}
	out := func(line string) {
		if width > 0 && ansi.StringWidth(line) > width {
			line = ansi.Truncate(line, width, "…")
		}
		lipgloss.Println(line)
	}

	if !tree {
		var lines bytes.Buffer
		w := tabwriter.NewWriter(&lines, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "AGENT\tKIND\tCHAT\tPROCS\tCPU%\tMEM\tDISK R/W\tNET ↓/↑\tSTATE\tSEEN\tCWD")
		for _, g := range snap.Groups {
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%.1f\t%s\t%s\t%s\t%s\t%s\t%s\n",
				g.Agent, g.Kind, truncate(g.Title, 48), len(g.Procs), g.CPUPct, format.Bytes(float64(g.Mem)),
				format.RatePair(g.DiskReadRate, g.DiskWriteRate), netCell(snap, g.NetInRate, g.NetOutRate),
				dash(g.Status), format.Ago(g.UpdatedAt, snap.Time), format.Path(g.CWD))
		}
		w.Flush()
		for i, l := range strings.Split(strings.TrimRight(lines.String(), "\n"), "\n") {
			if i == 0 {
				l = psHeader.Render(l)
			}
			out(l)
		}
	} else {
		out(psHeader.Render(rpad("PID", wPID) + rpad("CPU%", wCPU) + rpad("MEM", wMem) + rpad("THR", wThr) +
			rpad("DISK R/W", wRate) + rpad("NET ↓/↑", wRate) + "  COMMAND"))
		divided := false
		for _, g := range snap.Groups {
			out("")
			if g.Kind != monitor.KindChat && !divided {
				divided = true
				out(psDim.Render("── shared hosts & desktop apps " + strings.Repeat("─", 40)))
				out("")
			}
			agent := lipgloss.NewStyle().Foreground(theme.AgentColor(g.Agent)).Bold(true)
			mark := kindMark(g.Kind)
			if g.Inferred {
				mark = "◌"
			}
			title := agent.Render(mark+" "+g.Agent) + "  " + psBold.Render(g.Title)
			if g.Inferred {
				title += psDim.Render("  (inferred from working directory)")
			}
			if g.Stopped > 0 {
				title += "  " + lipgloss.NewStyle().Foreground(theme.Warn).Bold(true).Render(pausedLabel(g))
			}
			if g.Status != "" {
				title += "  " + stateStyle(g.Status).Render(g.Status)
			}
			out(title)

			var meta []string
			if g.Kind == monitor.KindChat {
				meta = append(meta, g.ID)
			}
			if g.CWD != "" {
				meta = append(meta, format.Path(g.CWD))
			}
			if g.Model != "" {
				meta = append(meta, g.Model)
			}
			if g.Tokens > 0 {
				meta = append(meta, format.Count(g.Tokens)+" tokens")
			}
			switch {
			case g.Ended && g.UpdatedAt.Unix() > 0:
				meta = append(meta, "agent exited · last active "+format.Ago(g.UpdatedAt, snap.Time)+" ago")
			case g.Ended:
				meta = append(meta, "agent exited")
			case g.UpdatedAt.Unix() > 0:
				meta = append(meta, "seen "+format.Ago(g.UpdatedAt, snap.Time)+" ago")
			}
			switch {
			case g.Kind == monitor.KindChat && g.Desktop:
				meta = append(meta, "desktop")
			case g.TTY != "":
				meta = append(meta, g.TTY)
			}
			if len(meta) > 0 {
				out("  " + psDim.Render(strings.Join(meta, " · ")))
			}
			if g.Ended {
				id := shortID(g.ID)
				hint := "left over: ainspect kill " + id + " ends them"
				if len(g.Resume) > 0 {
					hint += " · ainspect goto " + id + " resumes the chat"
				}
				out("  " + lipgloss.NewStyle().Foreground(theme.Warn).Render(hint))
			}

			sum := rpad("Σ", wPID) +
				theme.Grad(g.CPUPct/200).Render(rpad(fmt.Sprintf("%.1f", g.CPUPct), wCPU)) +
				theme.Grad(float64(g.Mem)/(4<<30)).Render(rpad(format.Bytes(float64(g.Mem)), wMem)) +
				rpad(fmt.Sprint(g.Threads), wThr) +
				rpad(format.RatePair(g.DiskReadRate, g.DiskWriteRate), wRate) +
				rpad(netCell(snap, g.NetInRate, g.NetOutRate), wRate) +
				"  " + fmt.Sprintf("%d procs", len(g.Procs))
			out(psBold.Render(sum))
			for _, p := range g.Procs {
				row := rpad(fmt.Sprint(p.PID), wPID) +
					theme.Grad(p.CPUPct/200).Render(rpad(fmt.Sprintf("%.1f", p.CPUPct), wCPU)) +
					rpad(format.Bytes(float64(p.Mem)), wMem) +
					rpad(fmt.Sprint(p.Threads), wThr) +
					rpad(format.RatePair(p.DiskReadRate, p.DiskWriteRate), wRate) +
					rpad(netCell(snap, p.NetInRate, p.NetOutRate), wRate) + "  "
				cmd := psDim.Render(p.Tree) + psText.Render(p.Name) + psDim.Render(p.Args())
				if p.Stopped {
					cmd = psDim.Render(p.Tree) + lipgloss.NewStyle().Foreground(theme.Warn).Render("⏸ "+p.Name) + psDim.Render(p.Args())
				}
				if len(p.Listen) > 0 {
					cmd += lipgloss.NewStyle().Foreground(theme.Warn).Render("  listening " + format.Ports(p.Listen))
				}
				if p.Idle() {
					row = psDim.Render(ansi.Strip(row))
				}
				out(row + cmd)
			}
		}
	}
	if hidden > 0 {
		out("")
		out(psDim.Render(fmt.Sprintf("%d hosts/desktop apps hidden; -a to show them", hidden)))
	}
	if snap.NetErr != nil {
		fmt.Fprintln(os.Stderr, "network:", snap.NetErr)
	}
}

func rpad(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return strings.Repeat(" ", w-n) + s
	}
	return s
}

func stateStyle(s string) lipgloss.Style {
	switch s {
	case "busy", "active", "working":
		return lipgloss.NewStyle().Foreground(theme.OK)
	case "orphaned", "waiting", "paused", "ended":
		return lipgloss.NewStyle().Foreground(theme.Warn)
	}
	return psDim
}

func kindMark(kind string) string {
	switch kind {
	case monitor.KindHost:
		return "⚙"
	case monitor.KindApp:
		return "▣"
	}
	return "●"
}

func netCell(snap *monitor.Snapshot, in, out float64) string {
	if !snap.NetEnabled {
		return "n/a"
	}
	return format.RatePair(in, out)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func pausedLabel(g *monitor.Group) string {
	if g.Paused() {
		return "⏸ paused"
	}
	return fmt.Sprintf("⏸ %d/%d paused", g.Stopped, len(g.Procs))
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
