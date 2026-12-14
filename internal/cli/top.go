package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/tui"
)

func topCmd() *cobra.Command {
	var opts tui.Options
	cmd := &cobra.Command{
		Use:   "top",
		Short: "Live view of agent chats and the resources they use",
		Long: `A btop-style live view of running Claude Code sessions and Codex threads.
Every process is attributed to the chat that spawned it, so builds, test
runs and dev servers count toward the conversation responsible for them.

Press enter on a chat to jump to it: the terminal tab it runs in, or the
conversation in Claude Desktop / Codex Desktop.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.Version = version()
			return tui.Run(cmd.Context(), opts)
		},
	}
	cmd.Flags().DurationVarP(&opts.Interval, "interval", "i", time.Second, "refresh interval")
	cmd.Flags().StringVarP(&opts.Sort, "sort", "s", "cpu", "initial sort: cpu, mem, disk, net, procs, recent, state, limit, context")
	cmd.Flags().BoolVar(&opts.ShowHosts, "hosts", true, "show shared hosts (codex app-server) and desktop apps")
	cmd.Flags().BoolVar(&opts.Projects, "projects", true, "group chats by project (toggle with P)")
	cmd.Flags().BoolVar(&opts.TakeOverARM, "take-over-arm", false, "have ARM's host guardian hold its steps while top runs (ARM acts again when top exits)")
	cmd.Flags().BoolVarP(&opts.Guardian, "guardian", "G", true, "guardian countermeasures armed (toggle with G; --guardian=false to start disarmed)")
	return cmd
}
