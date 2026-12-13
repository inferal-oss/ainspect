// Package cli wires ainspect's subcommands together.
package cli

import (
	"github.com/spf13/cobra"
)

// Root builds the ainspect command tree. Each tool is a subcommand; running
// ainspect without one opens the live top view.
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:           "ainspect",
		Short:         "Inspect running AI coding agents (Claude Code, Codex)",
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	top := topCmd()
	root.AddCommand(top, psCmd(), gotoCmd(), pauseCmd(), resumeCmd(), pinCmd(), unpinCmd(), guardianCmd())
	root.RunE = top.RunE
	root.Flags().AddFlagSet(top.Flags())
	return root
}
