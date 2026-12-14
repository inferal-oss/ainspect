// Package cli wires ainspect's subcommands together.
package cli

import (
	"runtime/debug"

	"github.com/spf13/cobra"
)

// Version is set at build time (make build); otherwise it comes from the
// module version recorded by go install.
var Version = ""

func version() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// Root builds the ainspect command tree. Each tool is a subcommand; running
// ainspect without one opens the live top view.
func Root() *cobra.Command {
	root := &cobra.Command{
		Use:           "ainspect",
		Short:         "Inspect running AI coding agents (Claude Code, Codex)",
		Version:       version(),
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	top := topCmd()
	root.AddCommand(top, psCmd(), gotoCmd(), pauseCmd(), resumeCmd(), killCmd(), usageCmd(), burnCmd(), pinCmd(), unpinCmd(), guardianCmd(), agentsCmd())
	root.RunE = top.RunE
	root.Flags().AddFlagSet(top.Flags())
	return root
}
