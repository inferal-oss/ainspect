package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/agents"
	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/plugin"
)

func agentsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "agents",
		Short: "List the agents ainspect understands, including plugins",
		Long: `Lists the built-in agents (Claude Code, Codex) and every agent plugin
found: executables named ` + plugin.Prefix + `<name> in $AINSPECT_PLUGIN_PATH,
$XDG_CONFIG_HOME/ainspect/agents (default ~/.config/ainspect/agents) or on
$PATH. Each plugin is asked to describe itself and list its sessions, so this
is also how to check a plugin you are writing. See docs/plugins.md.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "AGENT\tSOURCE\tSTATUS")
			fmt.Fprintf(w, "claude\tbuilt in\t%s\n", dirStatus(agents.ClaudeDir()))
			fmt.Fprintf(w, "codex\tbuilt in\t%s\n", dirStatus(agents.CodexDir()))
			reg := plugin.Default()
			for _, p := range reg.All {
				if p.Err != nil {
					fmt.Fprintf(w, "%s\t%s\terror: %v\n", p.Name(), p.Path, p.Err)
					continue
				}
				sessions, err := p.Sessions(cmd.Context(), time.Second)
				status := fmt.Sprintf("ok · %d sessions", len(sessions))
				if err != nil {
					status = "sessions failed: " + err.Error()
				}
				if env := p.Desc.SessionEnv; len(env) > 0 {
					status += " · env " + strings.Join(env, ",")
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", p.Name(), format.Path(p.Path), status)
			}
			w.Flush()
			if len(reg.All) == 0 {
				cfg := os.Getenv("XDG_CONFIG_HOME")
				if cfg == "" {
					cfg = filepath.Join("~", ".config")
				}
				fmt.Printf("\nNo plugins found. Put an executable named %s<name> on $PATH or in %s.\n",
					plugin.Prefix, filepath.Join(cfg, "ainspect", "agents"))
			}
			return nil
		},
	}
}

func dirStatus(dir string) string {
	if _, err := os.Stat(dir); err != nil {
		return "not installed (" + format.Path(dir) + ")"
	}
	return format.Path(dir)
}
