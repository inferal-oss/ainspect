package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func pauseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pause <session-id | thread-id | pid | title words>",
		Short: "Suspend (SIGSTOP) a chat's processes, or one process and its children",
		Long: `Suspends every process of the matching chat, parents before children, so
nothing can spawn while the tree is being frozen. Given the PID of one of the
chat's processes, only that process and its subtree are suspended.

Resume with "ainspect resume". ainspect never suspends itself or the shell
it runs in.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pauseResume(cmd, strings.Join(args, " "), true)
		},
	}
}

func resumeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "resume <session-id | thread-id | pid | title words>",
		Short: "Resume (SIGCONT) processes suspended by pause",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pauseResume(cmd, strings.Join(args, " "), false)
		},
	}
}

func pauseResume(cmd *cobra.Command, q string, pause bool) error {
	snap, err := monitor.NewSampler().Sample(cmd.Context())
	if err != nil {
		return err
	}
	g, err := findGroup(snap.Groups, q)
	if err != nil {
		return err
	}
	pid := 0
	what := g.Title
	if n, ok := pidQuery(q); ok && n != g.RootPID {
		pid, what = n, fmt.Sprintf("pid %d of %s", n, g.Title)
	}
	targets := control.Targets(g, pid)
	verb := "resumed"
	var n int
	if pause {
		verb = "paused"
		n, err = control.Pause(targets)
	} else {
		n, err = control.Resume(targets)
	}
	fmt.Printf("%s %d processes: %s\n", verb, n, what)
	return err
}

func pidQuery(q string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(q))
	return n, err == nil
}
