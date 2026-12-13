package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/harness/all"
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
			for _, h := range all.Default() {
				ph, ok := h.(*plugin.Harness)
				if !ok {
					fmt.Fprintf(w, "%s\tbuilt in\t%s\n", h.Name(), envNote(h.SessionEnv()))
					continue
				}
				p := ph.Plugin()
				sessions, err := p.Sessions(cmd.Context(), time.Second)
				status := fmt.Sprintf("ok · %d sessions", len(sessions))
				if err != nil {
					status = "sessions failed: " + err.Error()
				}
				if env := envNote(p.Desc.SessionEnv); env != "" {
					status += " · " + env
				}
				fmt.Fprintf(w, "%s\tplugin %s\t%s\n", p.Name(), format.Path(p.Path), status)
			}
			reg := plugin.Default()
			for _, p := range reg.All {
				if p.Err != nil {
					fmt.Fprintf(w, "%s\tplugin %s\terror: %v\n", p.Name(), format.Path(p.Path), p.Err)
				}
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

func envNote(env []string) string {
	if len(env) == 0 {
		return ""
	}
	return "env " + strings.Join(env, ",")
}
