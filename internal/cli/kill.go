package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/control"
	"github.com/inferal-oss/ainspect/internal/format"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func killCmd() *cobra.Command {
	var (
		ended bool
		dry   bool
		grace time.Duration
	)
	cmd := &cobra.Command{
		Use:   "kill <session-id | pid | title words>",
		Short: "End the processes an ended chat left behind, or one tool run",
		Long: `Ends the processes still running from a chat whose agent has exited (shown
as "ended" in ps and top), or, given the PID of one of a chat's processes,
that process and its subtree. --ended ends the leftovers of every ended chat.

Processes get SIGTERM, then SIGKILL if they are still running after --grace.
Each PID is re-checked right before every signal, so a reused PID is never
hit; agents themselves, ainspect and the shell running it are never ended.
A running chat's tool runs are only ended by PID; to stop the whole chat,
pause it ("ainspect pause") or quit it.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if ended == (len(args) > 0) {
				return errors.New("name a chat or PID, or use --ended for every ended chat")
			}
			snap, err := sampleOnce(cmd.Context(), 200*time.Millisecond)
			if err != nil {
				return err
			}
			type job struct {
				g    *monitor.Group
				refs []control.Ref
				what string
			}
			var jobs []job
			if ended {
				for _, g := range snap.Groups {
					if g.Ended {
						jobs = append(jobs, job{g, control.TerminateTargets(g, 0), fmt.Sprintf("%q", g.Title)})
					}
				}
				if len(jobs) == 0 {
					fmt.Println("no ended chats with processes left")
					return nil
				}
			} else {
				q := strings.Join(args, " ")
				g, err := findGroup(snap.Groups, q)
				if err != nil {
					return err
				}
				pid, isPID := pidQuery(q)
				switch {
				case isPID && g.RootIsAgent && pid == g.RootPID:
					return fmt.Errorf("pid %d is the agent of %q; ainspect doesn't end agents", pid, g.Title)
				case isPID:
					jobs = append(jobs, job{g, control.TerminateTargets(g, pid), fmt.Sprintf("pid %d of %q", pid, g.Title)})
				case g.Ended:
					jobs = append(jobs, job{g, control.TerminateTargets(g, 0), fmt.Sprintf("%q", g.Title)})
				default:
					return fmt.Errorf("%q is still running; give the PID of the tool run to end (ainspect ps lists them), or pause the chat", g.Title)
				}
			}
			var errs []error
			for _, j := range jobs {
				if dry {
					fmt.Printf("would end %d processes of %s (%s)\n", len(j.refs), j.what, format.Bytes(float64(memOf(j.g, j.refs))))
					for _, p := range j.g.Procs {
						if containsRef(j.refs, p.PID) {
							fmt.Printf("  %7d  %s\n", p.PID, p.Cmd)
						}
					}
					continue
				}
				res, err := control.Terminate(j.refs, grace)
				fmt.Printf("ended %s: %s\n", j.what, describeTerminate(res))
				if err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&ended, "ended", false, "end the leftovers of every ended chat")
	cmd.Flags().BoolVarP(&dry, "dry-run", "n", false, "list what would be ended without doing it")
	cmd.Flags().DurationVar(&grace, "grace", 5*time.Second, "time to exit after SIGTERM before SIGKILL")
	return cmd
}

func describeTerminate(r control.TerminateResult) string {
	s := fmt.Sprintf("%d processes exited", r.Ended)
	if r.Killed > 0 {
		s += fmt.Sprintf(", %d killed after the grace period", r.Killed)
	}
	if r.Left > 0 {
		s += fmt.Sprintf(", %d still running", r.Left)
	}
	return s
}

func containsRef(refs []control.Ref, pid int) bool {
	for _, r := range refs {
		if r.PID == pid {
			return true
		}
	}
	return false
}

func memOf(g *monitor.Group, refs []control.Ref) uint64 {
	var n uint64
	for _, p := range g.Procs {
		if containsRef(refs, p.PID) {
			n += p.Mem
		}
	}
	return n
}
