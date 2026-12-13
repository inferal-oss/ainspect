package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func pinCmd() *cobra.Command {
	var cpus string
	cmd := &cobra.Command{
		Use:   "pin <session-id | thread-id | pid | title words>",
		Short: "Pin a chat's processes (or one process and its children) to CPUs",
		Long: `On Linux, restricts every thread of the matching processes to --cpus.

On macOS there is no CPU affinity: the only steering available is moving
processes to the efficiency cores (the background policy, which also
throttles their I/O), which is what pin does there. Nothing can force a
process onto the performance cores; pin the noisy neighbours instead.

Undo with "ainspect unpin".`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var list []int
			if control.CanPinCPUs {
				if cpus == "" {
					return fmt.Errorf("--cpus is required on this platform, e.g. --cpus 0-3")
				}
				var err error
				if list, err = control.ParseCPUList(cpus); err != nil {
					return err
				}
			} else if cpus != "" {
				return fmt.Errorf("macOS has no CPU affinity; omit --cpus to pin to the efficiency cores")
			}
			return pinOrUnpin(cmd, strings.Join(args, " "), func(pids []int) (int, error) { return control.Pin(pids, list) },
				func() string {
					if list != nil {
						return "pinned to CPUs " + control.FormatCPUList(list)
					}
					return "pinned to the efficiency cores"
				}())
		},
	}
	cmd.Flags().StringVar(&cpus, "cpus", "", "CPU list, e.g. 0-3,6 (Linux)")
	return cmd
}

func unpinCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unpin <session-id | thread-id | pid | title words>",
		Short: "Let pinned processes run on any core again",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pinOrUnpin(cmd, strings.Join(args, " "), control.Unpin, "unpinned")
		},
	}
}

func pinOrUnpin(cmd *cobra.Command, q string, act func([]int) (int, error), verb string) error {
	snap, err := monitor.NewSampler().Sample(cmd.Context())
	if err != nil {
		return err
	}
	g, err := findGroup(snap.Groups, q)
	if err != nil {
		return err
	}
	pid, what := 0, g.Title
	if n, ok := pidQuery(q); ok && n != g.RootPID {
		pid, what = n, fmt.Sprintf("pid %d of %s", n, g.Title)
	}
	n, err := act(control.Targets(g, pid))
	fmt.Printf("%s %d processes: %s\n", verb, n, what)
	return err
}
