package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/inferal-oss/ainspect/internal/jump"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func gotoCmd() *cobra.Command {
	var dry, yes bool
	cmd := &cobra.Command{
		Use:     "goto <session-id | thread-id | pid | title words>",
		Aliases: []string{"go", "focus"},
		Short:   "Focus the terminal tab or desktop window of a running chat",
		Long: `Finds a running chat by session/thread ID prefix, by the PID of any of its
processes, or by a case-insensitive substring of its title, then brings it to
the front: the exact tab in Ghostty, Terminal.app, iTerm2 or WezTerm (through
tmux, too), or the conversation in Claude Desktop / Codex Desktop. An ended
chat is reopened (claude --resume) in a new tab of the terminal you run this in,
after asking (-y to skip the question).`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Two samples: a chat is only known to have ended on the second.
			snap, err := sampleOnce(cmd.Context(), 200*time.Millisecond)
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
			} else if g.Ended && len(g.Resume) > 0 && !yes {
				ok, err := askYes(fmt.Sprintf("%q has ended. Resume it in a new tab (%s)?", g.Title, strings.Join(g.Resume, " ")))
				if err != nil || !ok {
					return err
				}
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
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "resume an ended chat without asking")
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

// askYes asks a yes/no question on the terminal; no is the default. Without
// a terminal to ask on it refuses rather than assume.
func askYes(q string) (bool, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false, errors.New(q + " (not asking without a terminal; pass -y)")
	}
	fmt.Print(q + " [y/N] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}
