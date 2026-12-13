package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/jump"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func gotoCmd() *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:     "goto <session-id | thread-id | pid | title words>",
		Aliases: []string{"go", "focus"},
		Short:   "Focus the terminal tab or desktop window of a running chat",
		Long: `Finds a running chat by session/thread ID prefix, by the PID of any of its
processes, or by a case-insensitive substring of its title, then brings it to
the front: the exact tab in Ghostty, Terminal.app, iTerm2 or WezTerm (through
tmux, too), or the conversation in Claude Desktop / Codex Desktop.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			snap, err := monitor.NewSampler().Sample(cmd.Context())
			if err != nil {
				return err
			}
			g, err := findGroup(snap.Groups, strings.Join(args, " "))
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if dry {
				ctx = jump.DryRun(ctx)
			}
			msg, err := jump.Go(ctx, g)
			if err != nil {
				return err
			}
			fmt.Printf("%s: %s\n", g.Title, msg)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&dry, "dry-run", "n", false, "show what would be focused without doing it")
	return cmd
}

func findGroup(groups []*monitor.Group, q string) (*monitor.Group, error) {
	var matches []*monitor.Group
	add := func(g *monitor.Group) {
		for _, m := range matches {
			if m == g {
				return
			}
		}
		matches = append(matches, g)
	}
	if pid, err := strconv.Atoi(q); err == nil {
		for _, g := range groups {
			for _, p := range g.Procs {
				if p.PID == pid {
					return g, nil
				}
			}
		}
	}
	lq := strings.ToLower(q)
	for _, g := range groups {
		if g.Kind == monitor.KindChat && strings.HasPrefix(strings.ToLower(g.ID), lq) {
			add(g)
		}
	}
	if len(matches) == 0 {
		for _, g := range groups {
			if strings.Contains(strings.ToLower(g.Title), lq) {
				add(g)
			}
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no running chat matches %q", q)
	case 1:
		return matches[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q is ambiguous:", q)
	for _, g := range matches {
		fmt.Fprintf(&b, "\n  %s %s  %s", g.Agent, g.ID, g.Title)
	}
	return nil, fmt.Errorf("%s", b.String())
}
